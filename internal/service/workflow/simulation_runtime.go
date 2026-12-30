package workflow

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"modelorg-api/internal/design"
	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/apptime"
	"modelorg-api/internal/rules"
	"modelorg-api/internal/service/entity"
	"modelorg-api/internal/service/system"

	"gorm.io/gorm"
)

var errSimulationReadOnly = errors.New("流程模拟会话禁止写入")

type simulationReadOnlyConnPool struct {
	inner gorm.ConnPool
}

func (pool simulationReadOnlyConnPool) PrepareContext(
	context.Context,
	string,
) (*sql.Stmt, error) {
	return nil, errSimulationReadOnly
}

func (pool simulationReadOnlyConnPool) ExecContext(
	context.Context,
	string,
	...any,
) (sql.Result, error) {
	return nil, errSimulationReadOnly
}

func (pool simulationReadOnlyConnPool) QueryContext(
	ctx context.Context,
	query string,
	args ...any,
) (*sql.Rows, error) {
	return pool.inner.QueryContext(ctx, query, args...)
}

func (pool simulationReadOnlyConnPool) QueryRowContext(
	ctx context.Context,
	query string,
	args ...any,
) *sql.Row {
	return pool.inner.QueryRowContext(ctx, query, args...)
}

func simulationReadOnlyDB(db *gorm.DB) *gorm.DB {
	if db == nil {
		return nil
	}
	ctx := context.Background()
	if db.Statement != nil && db.Statement.Context != nil {
		ctx = db.Statement.Context
	}
	result := db.Session(&gorm.Session{NewDB: true, Context: ctx})
	innerPool := result.Config.ConnPool
	if result.Statement != nil && result.Statement.ConnPool != nil {
		innerPool = result.Statement.ConnPool
	}
	pool := simulationReadOnlyConnPool{inner: innerPool}
	result.Config.ConnPool = pool
	if result.Statement != nil {
		result.Statement.ConnPool = pool
	}
	return result
}

func newFlowSimulationSession(
	db *gorm.DB,
	actor Actor,
	definitionID int64,
	input FlowSimulationInput,
) (*flowSimulationSession, design.Result, error) {
	snapshot, normalizeIssues, err := loadDesignSnapshot(
		db, actor, definitionID, input.SaveDefinitionDesignInput,
	)
	if err != nil {
		return nil, design.Result{}, err
	}
	validation, err := ValidateFlowDesign(db, actor, definitionID, input.DesignCheckInput)
	if err != nil {
		return nil, design.Result{}, err
	}
	issues := append([]design.Issue{}, validation.Issues...)
	for _, issue := range normalizeIssues {
		duplicate := false
		for _, existing := range issues {
			if existing.Rule == issue.Rule && existing.Path == issue.Path &&
				existing.NodeID == issue.NodeID && existing.Field == issue.Field &&
				existing.Message == issue.Message {
				duplicate = true
				break
			}
		}
		if !duplicate {
			issues = append(issues, issue)
		}
	}
	validation = normalizeSimulationValidation(issues)

	fixedTime, err := flowSimulationFixedTime(input.FixedTime)
	if err != nil {
		return nil, design.Result{}, err
	}
	identityUID := input.IdentityUID
	if identityUID <= 0 {
		identityUID = actor.UID
	}
	var user model.User
	if err := db.First(&user, identityUID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, design.Result{}, errors.New("模拟身份不存在")
		}
		return nil, design.Result{}, err
	}
	if user.Status != model.UserStatusEnabled {
		return nil, design.Result{}, errors.New("模拟身份已失效")
	}
	if user.ID == actor.UID {
		user.IsSuper = actor.IsSuper
	}
	applicantDeptID, err := simulationApplicantDeptID(
		user.DeptID, input.ApplicantDeptID,
	)
	if err != nil {
		return nil, design.Result{}, err
	}
	displayName := strings.TrimSpace(user.Nickname)
	if displayName == "" {
		displayName = strings.TrimSpace(user.Username)
	}
	session := &flowSimulationSession{
		db:       apptime.WithDB(simulationReadOnlyDB(db), fixedTime),
		actor:    actor,
		snapshot: snapshot,
		identity: FlowSimulationIdentity{
			UID:             user.ID,
			Name:            displayName,
			DeptID:          user.DeptID,
			ApplicantDeptID: applicantDeptID,
			IsSuper:         user.IsSuper,
		},
		identityUser: user,
		fixedTime:    fixedTime,
		resolver: dbApproverResolver{
			db: apptime.WithDB(simulationReadOnlyDB(db), fixedTime),
		},
		values:           cloneFormMap(input.FormData),
		normalizedForm:   cloneFormMap(snapshot.form),
		steps:            []FlowSimulationStep{},
		edges:            []FlowSimulationEdge{},
		requiredInputs:   []FlowSimulationRequiredInput{},
		assumptions:      []FlowSimulationAssumption{},
		version:          1,
		round:            1,
		startedAt:        time.Now(),
		validationIssues: append([]design.Issue{}, issues...),
	}
	if err := system.CheckRuntimeFlowMenuAccess(
		db,
		system.Actor{UID: user.ID, IsSuper: user.IsSuper},
		definitionID,
	); err != nil {
		if !errors.Is(err, system.ErrRuntimeForbidden) {
			return nil, design.Result{}, err
		}
		session.addIssue(
			"flow.permission_denied", "", "", "menu",
			"测试身份没有该流程的应用菜单权限",
		)
		session.stopReason = FlowSimulationStopPermissionDenied
	}
	if session.stopReason == "" && actor.UID > 0 && actor.UID != user.ID {
		if err := system.CheckRuntimeFlowMenuAccess(
			db,
			system.Actor{UID: actor.UID, IsSuper: actor.IsSuper},
			definitionID,
		); err != nil {
			if !errors.Is(err, system.ErrRuntimeForbidden) {
				return nil, design.Result{}, err
			}
			session.addIssue(
				"flow.permission_denied", "", "", "menu",
				"当前操作者没有该流程的应用菜单权限",
			)
			session.stopReason = FlowSimulationStopPermissionDenied
		}
	}
	session.stopAt = strings.TrimSpace(input.StopAt)
	if session.values == nil {
		session.values = map[string]any{}
	}
	if snapshot.definition.Type != model.FlowKindNormal && len(snapshot.flow) > 0 {
		nodes, nodeErr := flowNodeDTOsFromFlowJSON(snapshot.flow)
		if nodeErr != nil {
			session.addIssue("flow.structure_invalid", "", "", "flow_json", nodeErr.Error())
		} else {
			session.nodes = nodes
		}
	}
	fingerprint, err := session.contextFingerprintValue()
	if err != nil {
		return nil, design.Result{}, err
	}
	session.contextFingerprint = fingerprint
	return session, validation, nil
}

func simulationApplicantDeptID(userDeptID, requested int64) (int64, error) {
	if requested > 0 && requested != userDeptID {
		return 0, errors.New("applicant_dept_id 必须与模拟身份所属部门一致")
	}
	return userDeptID, nil
}

type simulationFingerprintActor struct {
	UID     int64 `json:"uid"`
	DeptID  int64 `json:"dept_id"`
	IsSuper bool  `json:"is_super"`
}

type simulationFingerprintUser struct {
	ID      int64 `json:"id"`
	DeptID  int64 `json:"dept_id"`
	Status  int   `json:"status"`
	IsSuper bool  `json:"is_super"`
}

type simulationFingerprintDept struct {
	ID        int64 `json:"id"`
	ParentID  int64 `json:"parent_id"`
	Status    int   `json:"status"`
	LeaderUID int64 `json:"leader_uid"`
}

type simulationFingerprintRole struct {
	ID     int64  `json:"id"`
	Code   string `json:"code"`
	Status int    `json:"status"`
}

type simulationFingerprintEntity struct {
	Entity    model.Entity           `json:"entity"`
	Fields    []model.EntityField    `json:"fields"`
	Acls      []model.EntityAcl      `json:"acls"`
	FieldAcls []model.EntityFieldAcl `json:"field_acls"`
}

type simulationFingerprintMenu struct {
	ID         int64  `json:"id"`
	ParentID   int64  `json:"parent_id"`
	TargetType string `json:"target_type"`
	TargetID   int64  `json:"target_id"`
	Status     int    `json:"status"`
}

type simulationFingerprintPayload struct {
	Definition struct {
		ID           int64  `json:"id"`
		Name         string `json:"name"`
		APIName      string `json:"api_name"`
		FormMode     string `json:"form_mode"`
		EntityID     int64  `json:"entity_id"`
		Status       int    `json:"status"`
		Version      int    `json:"version"`
		GroupID      int64  `json:"group_id"`
		Type         int    `json:"type"`
		BgColor      string `json:"bg_color"`
		Icon         string `json:"icon"`
		Description  string `json:"description"`
		SettingsJSON any    `json:"settings_json"`
		FormJSON     any    `json:"form_json"`
		FillJSON     any    `json:"fill_json"`
		FlowJSON     any    `json:"flow_json"`
	} `json:"definition"`
	Entity struct {
		Entity      *model.Entity                 `json:"entity"`
		Fields      []model.EntityField           `json:"fields"`
		Relations   []model.EntityRelation        `json:"relations"`
		Acls        []model.EntityAcl             `json:"acls"`
		FieldAcls   []model.EntityFieldAcl        `json:"field_acls"`
		Rules       []model.EntityRule            `json:"rules"`
		UniqueRules []model.EntityUniqueRule      `json:"unique_rules"`
		Related     []simulationFingerprintEntity `json:"related_entities"`
	} `json:"entity"`
	Organization struct {
		Users     []simulationFingerprintUser `json:"users"`
		Depts     []simulationFingerprintDept `json:"depts"`
		Roles     []simulationFingerprintRole `json:"roles"`
		UserRoles []model.UserRole            `json:"user_roles"`
	} `json:"organization"`
	Access struct {
		Menus     []simulationFingerprintMenu `json:"menus"`
		RoleMenus []model.RoleMenu            `json:"role_menus"`
	} `json:"access"`
	Actor    simulationFingerprintActor `json:"actor"`
	Identity simulationFingerprintActor `json:"identity"`
}

func (session *flowSimulationSession) contextFingerprintValue() (string, error) {
	var payload simulationFingerprintPayload
	definition := session.snapshot.definition
	payload.Definition.ID = definition.ID
	payload.Definition.Name = definition.Name
	payload.Definition.APIName = definition.APIName
	payload.Definition.FormMode = definition.FormMode
	payload.Definition.EntityID = definition.EntityID
	payload.Definition.Status = definition.Status
	payload.Definition.Version = definition.Version
	payload.Definition.GroupID = definition.GroupID
	payload.Definition.Type = definition.Type
	payload.Definition.BgColor = definition.BgColor
	payload.Definition.Icon = definition.Icon
	payload.Definition.Description = definition.Description
	payload.Definition.SettingsJSON = definition.SettingsJSON
	payload.Definition.FormJSON = session.snapshot.form
	payload.Definition.FillJSON = session.snapshot.fill
	payload.Definition.FlowJSON = session.snapshot.flow

	detail := session.snapshot.entity
	payload.Entity.Entity = detail.Entity
	payload.Entity.Fields = append([]model.EntityField{}, detail.Fields...)
	payload.Entity.Acls = append([]model.EntityAcl{}, detail.Acls...)
	if err := session.db.Where(
		"entity_id = ? OR target_entity_id = ?",
		detail.Entity.ID,
		detail.Entity.ID,
	).Order("id ASC").Find(&payload.Entity.Relations).Error; err != nil {
		return "", err
	}
	if err := session.db.Where("entity_id = ?", detail.Entity.ID).
		Order("id ASC").Find(&payload.Entity.FieldAcls).Error; err != nil {
		return "", err
	}
	if err := session.db.Where("entity_id = ?", detail.Entity.ID).
		Order("id ASC").Find(&payload.Entity.Rules).Error; err != nil {
		return "", err
	}
	if err := session.db.Where("entity_id = ?", detail.Entity.ID).
		Order("id ASC").Find(&payload.Entity.UniqueRules).Error; err != nil {
		return "", err
	}
	targetIDs := make([]int64, 0)
	targetSeen := make(map[int64]struct{})
	for _, relation := range payload.Entity.Relations {
		if relation.EntityID != detail.Entity.ID ||
			relation.TargetEntityID <= 0 ||
			relation.TargetEntityID == detail.Entity.ID {
			continue
		}
		if _, exists := targetSeen[relation.TargetEntityID]; exists {
			continue
		}
		targetSeen[relation.TargetEntityID] = struct{}{}
		targetIDs = append(targetIDs, relation.TargetEntityID)
	}
	sort.Slice(targetIDs, func(i, j int) bool { return targetIDs[i] < targetIDs[j] })
	for _, targetID := range targetIDs {
		var target model.Entity
		if err := session.db.First(&target, targetID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				continue
			}
			return "", err
		}
		related := simulationFingerprintEntity{Entity: target}
		if err := session.db.Where("entity_id = ?", target.ID).
			Order("id ASC").Find(&related.Fields).Error; err != nil {
			return "", err
		}
		if err := session.db.Where("entity_id = ?", target.ID).
			Order("id ASC").Find(&related.Acls).Error; err != nil {
			return "", err
		}
		if err := session.db.Where("entity_id = ?", target.ID).
			Order("id ASC").Find(&related.FieldAcls).Error; err != nil {
			return "", err
		}
		payload.Entity.Related = append(payload.Entity.Related, related)
	}
	if err := session.db.Model(&model.User{}).
		Select("id, dept_id, status, is_super").
		Order("id ASC").Scan(&payload.Organization.Users).Error; err != nil {
		return "", err
	}
	if err := session.db.Model(&model.Dept{}).
		Select("id, parent_id, status, leader_uid").
		Order("id ASC").Scan(&payload.Organization.Depts).Error; err != nil {
		return "", err
	}
	if err := session.db.Model(&model.Role{}).
		Select("id, code, status").
		Order("id ASC").Scan(&payload.Organization.Roles).Error; err != nil {
		return "", err
	}
	if err := session.db.Model(&model.UserRole{}).
		Select("id, user_id, role_id").
		Order("id ASC").Scan(&payload.Organization.UserRoles).Error; err != nil {
		return "", err
	}
	if err := session.db.Model(&model.Menu{}).
		Select("id, parent_id, target_type, target_id, status").
		Order("id ASC").Scan(&payload.Access.Menus).Error; err != nil {
		return "", err
	}
	if err := session.db.Model(&model.RoleMenu{}).
		Select("id, role_id, menu_id").
		Order("id ASC").Scan(&payload.Access.RoleMenus).Error; err != nil {
		return "", err
	}
	payload.Actor = simulationFingerprintActor{
		UID: session.actor.UID, DeptID: session.actor.DeptID,
		IsSuper: session.actor.IsSuper,
	}
	payload.Identity = simulationFingerprintActor{
		UID: session.identity.UID, DeptID: session.identity.ApplicantDeptID,
		IsSuper: session.identity.IsSuper,
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(encoded)
	return fmt.Sprintf("%x", sum), nil
}

func normalizeSimulationValidation(issues []design.Issue) design.Result {
	return design.NormalizeResult(issues)
}

func flowSimulationFixedTime(raw string) (time.Time, error) {
	if strings.TrimSpace(raw) == "" {
		return apptime.Now(), nil
	}
	fixed, err := time.Parse(time.RFC3339, strings.TrimSpace(raw))
	if err != nil {
		return time.Time{}, errors.New("fixed_time 必须是 RFC3339 时间")
	}
	return fixed.In(apptime.Location), nil
}

func (session *flowSimulationSession) addIssue(
	rule string,
	field string,
	nodeID string,
	path string,
	message string,
) {
	for _, issue := range session.validationIssues {
		if issue.Rule == rule && issue.Field == field && issue.NodeID == nodeID &&
			issue.Path == path && issue.Message == message {
			return
		}
	}
	session.validationIssues = append(session.validationIssues, design.Issue{
		Rule:     rule,
		Severity: design.SeverityError,
		Step:     "runtime",
		Field:    field,
		NodeID:   nodeID,
		Path:     path,
		Message:  message,
	})
}

func (session *flowSimulationSession) validationResult() design.Result {
	return normalizeSimulationValidation(session.validationIssues)
}

func (session *flowSimulationSession) operationAllowed(operation string) (bool, error) {
	return session.operationAllowedAs(session.applicantPrincipal(), operation)
}

func (session *flowSimulationSession) applicantPrincipal() simulationPrincipal {
	return simulationPrincipal{
		UID:     session.identity.UID,
		DeptID:  session.identity.ApplicantDeptID,
		IsSuper: session.identity.IsSuper,
		Name:    session.identity.Name,
	}
}

func (session *flowSimulationSession) actorLookupReadGuard() entity.LookupReadGuard {
	if session.actor.UID <= 0 || session.actor.IsSuper {
		return nil
	}
	rows := make(map[string]map[string]any)
	return func(
		target *model.Entity,
		recordID int64,
		sourceField string,
	) error {
		if target == nil || recordID <= 0 {
			return fmt.Errorf("%w：关联读取参数不完整", entity.ErrNoPermission)
		}
		key := fmt.Sprintf("%d:%d", target.ID, recordID)
		row, cached := rows[key]
		if !cached {
			detail, err := entity.GetEntity(session.db, target.ID)
			if err != nil {
				return err
			}
			row, err = entity.GetRecord(
				session.db,
				detail.Entity,
				detail.Fields,
				detail.Relations,
				recordID,
				session.actor.UID,
				session.actor.DeptID,
				session.actor.IsSuper,
			)
			if err != nil {
				if errors.Is(err, entity.ErrRecordNotFound) ||
					errors.Is(err, entity.ErrNoPermission) {
					return fmt.Errorf(
						"%w：当前操作者无权读取关联记录 %d",
						entity.ErrNoPermission, recordID,
					)
				}
				return err
			}
			rows[key] = row
		}
		if _, readable := row[sourceField]; !readable {
			return fmt.Errorf(
				"%w：当前操作者无权读取关联记录 %d 的来源字段 %s",
				entity.ErrNoPermission, recordID, sourceField,
			)
		}
		return nil
	}
}

func (session *flowSimulationSession) principalForUser(
	uid int64,
) (simulationPrincipal, error) {
	if uid == session.identity.UID {
		return session.applicantPrincipal(), nil
	}
	var user model.User
	if err := session.db.First(&user, uid).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return simulationPrincipal{}, fmt.Errorf(
				"%w：审批处理人 %d 不存在", ErrNoApproverResolved, uid,
			)
		}
		return simulationPrincipal{}, err
	}
	if user.Status != model.UserStatusEnabled {
		return simulationPrincipal{}, fmt.Errorf(
			"%w：审批处理人 %d 已失效", ErrNoApproverResolved, uid,
		)
	}
	if user.ID == session.actor.UID {
		user.IsSuper = session.actor.IsSuper
	}
	displayName := strings.TrimSpace(user.Nickname)
	if displayName == "" {
		displayName = strings.TrimSpace(user.Username)
	}
	return simulationPrincipal{
		UID: user.ID, DeptID: user.DeptID, IsSuper: user.IsSuper, Name: displayName,
	}, nil
}

func (session *flowSimulationSession) operationAllowedAs(
	principal simulationPrincipal,
	operation string,
) (bool, error) {
	identityErr := entity.CanAccessEntity(
		session.db,
		session.snapshot.entity.Entity,
		principal.UID,
		principal.IsSuper,
		operation,
	)
	if identityErr != nil && !errors.Is(identityErr, entity.ErrNoPermission) {
		return false, identityErr
	}
	allowed := identityErr == nil
	if session.actor.UID > 0 && session.actor.UID != principal.UID &&
		!session.actor.IsSuper {
		actorErr := entity.CanAccessEntity(
			session.db,
			session.snapshot.entity.Entity,
			session.actor.UID,
			false,
			operation,
		)
		if actorErr != nil && !errors.Is(actorErr, entity.ErrNoPermission) {
			return false, actorErr
		}
		allowed = allowed && actorErr == nil
	}
	return allowed, nil
}

func (session *flowSimulationSession) operationPolicy(
	operation string,
) (entity.RuntimeFieldPolicy, error) {
	return session.operationPolicyAs(session.applicantPrincipal(), operation)
}

func (session *flowSimulationSession) operationPolicyAs(
	principal simulationPrincipal,
	operation string,
) (entity.RuntimeFieldPolicy, error) {
	policy, err := entity.LoadRuntimeFieldPolicyForOperation(
		session.db,
		session.snapshot.entity.Entity,
		session.snapshot.entity.Fields,
		principal.UID,
		principal.IsSuper,
		operation,
	)
	if err != nil {
		return entity.RuntimeFieldPolicy{}, err
	}
	if session.actor.UID > 0 && session.actor.UID != principal.UID &&
		!session.actor.IsSuper {
		actorPolicy, policyErr := entity.LoadRuntimeFieldPolicyForOperation(
			session.db,
			session.snapshot.entity.Entity,
			session.snapshot.entity.Fields,
			session.actor.UID,
			false,
			operation,
		)
		if policyErr != nil {
			return entity.RuntimeFieldPolicy{}, policyErr
		}
		policy = restrictFlowSimulationPolicy(policy, actorPolicy)
	}
	return policy, nil
}

func (session *flowSimulationSession) principalCanAccessRecord(
	principal simulationPrincipal,
) (bool, string) {
	if allowed, message := session.principalRecordScopeAllowed(principal); !allowed {
		return false, message
	}
	if session.actor.UID > 0 && session.actor.UID != principal.UID &&
		!session.actor.IsSuper {
		operator := simulationPrincipal{
			UID: session.actor.UID, DeptID: session.actor.DeptID,
		}
		if allowed, message := session.principalRecordScopeAllowed(operator); !allowed {
			return false, "当前操作者超出记录归属范围：" + message
		}
	}
	return true, "记录归属满足处理人和当前操作者的可见范围"
}

func (session *flowSimulationSession) principalRecordScopeAllowed(
	principal simulationPrincipal,
) (bool, string) {
	if principal.IsSuper {
		return true, "超级管理员不受记录归属限制"
	}
	switch session.snapshot.entity.Entity.AclMode {
	case model.AclModePrivate:
		if principal.UID != session.identity.UID {
			return false, "实体按 private 模式限制，记录归属流程发起人"
		}
	case model.AclModeDept:
		if principal.DeptID != session.identity.ApplicantDeptID {
			return false, "实体按 dept 模式限制，记录归属发起人部门"
		}
	}
	return true, "记录归属满足处理人可见范围"
}

func simulationApproverBusinessError(err error) bool {
	return errors.Is(err, ErrNoApproverResolved) ||
		errors.Is(err, ErrDeptLeaderNotFound) ||
		errors.Is(err, ErrNodeApproverRequired) ||
		errors.Is(err, ErrNodeApproverTypeInvalid)
}

func restrictFlowSimulationPolicy(
	base entity.RuntimeFieldPolicy,
	cap entity.RuntimeFieldPolicy,
) entity.RuntimeFieldPolicy {
	if !base.Restricts && !cap.Restricts {
		return base
	}
	keys := make(map[string]struct{}, len(base.Access)+len(cap.Access))
	for key := range base.Access {
		keys[key] = struct{}{}
	}
	for key := range cap.Access {
		keys[key] = struct{}{}
	}
	result := entity.RuntimeFieldPolicy{
		Restricts: true,
		Access:    make(map[string]string, len(keys)),
	}
	rank := func(value string) int {
		switch value {
		case entity.FieldAccessEdit:
			return 2
		case entity.FieldAccessRead:
			return 1
		default:
			return 0
		}
	}
	normalized := func(value string) string {
		if rank(value) == 2 {
			return entity.FieldAccessEdit
		}
		if rank(value) == 1 {
			return entity.FieldAccessRead
		}
		return entity.FieldAccessHidden
	}
	for key := range keys {
		left, right := base.Access[key], cap.Access[key]
		if !base.Restricts {
			left = entity.FieldAccessEdit
		}
		if !cap.Restricts {
			right = entity.FieldAccessEdit
		}
		if rank(left) <= rank(right) {
			result.Access[key] = normalized(left)
		} else {
			result.Access[key] = normalized(right)
		}
	}
	return result
}

func nodePermissionStates(node *FlowNodeDTO) map[string]string {
	if node == nil {
		return nil
	}
	raw := nodeFieldPermissionMap(*node)
	if len(raw) == 0 {
		return nil
	}
	result := make(map[string]string, len(raw))
	for field, permission := range raw {
		result[field] = permission
	}
	return result
}

func (session *flowSimulationSession) nodeFieldPermissions(
	node *FlowNodeDTO,
	operation string,
) ([]FlowSimulationFieldPermission, map[string]rules.State, bool, error) {
	return session.nodeFieldPermissionsAs(
		session.applicantPrincipal(), node, operation,
	)
}

func (session *flowSimulationSession) nodeFieldPermissionsAs(
	principal simulationPrincipal,
	node *FlowNodeDTO,
	operation string,
) ([]FlowSimulationFieldPermission, map[string]rules.State, bool, error) {
	allowed, err := session.operationAllowedAs(principal, operation)
	if err != nil {
		return nil, nil, false, err
	}
	policy, err := session.operationPolicyAs(principal, operation)
	if err != nil {
		return nil, nil, false, err
	}
	viewPolicy, err := session.operationPolicyAs(principal, "can_view")
	if err != nil {
		return nil, nil, false, err
	}
	nodeAllowed := nodePermissionStates(node)
	nodeRequired := make(map[string]bool)
	if node != nil && node.Type == model.FlowNodeTypeHandle {
		for _, field := range normalizeNodeToValue(
			nodePropertyMap(*node)["requiredFields"],
		) {
			nodeRequired[field] = true
		}
	}
	base, err := formBaseStates(
		session.normalizedForm, session.snapshot.entity, policy, nodeAllowed,
	)
	if err != nil {
		return nil, nil, false, err
	}
	visibility := entity.NewFieldVisibility(viewPolicy, session.snapshot.entity.Fields)
	result := make([]FlowSimulationFieldPermission, 0, len(session.snapshot.entity.Fields))
	for _, field := range session.snapshot.entity.Fields {
		if field.Status != model.FieldStatusEnabled {
			continue
		}
		state, exists := base[field.Field]
		if !exists {
			state = rules.State{
				Visible:  visibility.CanRead(field.Field),
				Readonly: true,
				Required: isTruthy(field.ValidateJSON["required"]) ||
					isTruthy(field.ValidateJSON["require"]),
			}
		}
		if !visibility.CanRead(field.Field) {
			state.Visible = false
			state.Readonly = true
		}
		if !allowed {
			state.Readonly = true
		}
		if nodeRequired[field.Field] {
			state.Required = true
		}
		reasons := flowSimulationFieldReasons(
			field, state, visibility, nodeAllowed, allowed,
		)
		if nodeRequired[field.Field] {
			reasons = append(reasons, "办理节点要求完成前填写")
		}
		fieldState := FieldStateRead
		if !state.Visible {
			fieldState = FieldStateHidden
		} else if state.Visible && !state.Readonly {
			fieldState = FieldStateEdit
		}
		result = append(result, FlowSimulationFieldPermission{
			Field:     field.Field,
			Title:     field.Label,
			State:     fieldState,
			Visible:   state.Visible,
			Editable:  state.Visible && !state.Readonly,
			Required:  state.Required,
			Reasons:   reasons,
			Reference: simulationFieldReference(field),
		})
	}
	return result, base, allowed, nil
}

func flowSimulationFieldReasons(
	field model.EntityField,
	state rules.State,
	visibility entity.FieldVisibility,
	nodeAllowed map[string]string,
	operationAllowed bool,
) []string {
	reasons := make([]string, 0, 3)
	if !operationAllowed {
		reasons = append(reasons, "测试身份或当前操作者没有实体操作权限")
	}
	if !visibility.CanRead(field.Field) {
		reasons = append(reasons, "字段级权限或公式依赖不可见")
	}
	if permission, restricted := nodeAllowed[field.Field]; nodeAllowed != nil && restricted {
		switch permission {
		case "H":
			reasons = append(reasons, "节点字段权限为隐藏")
		case "R":
			reasons = append(reasons, "节点字段权限为只读")
		case "E":
			reasons = append(reasons, "节点字段权限可编辑，但仍受实体权限约束")
		}
	} else if nodeAllowed != nil && state.Visible {
		reasons = append(reasons, "节点未授权该字段，沿用只读上限")
	}
	if entity.IsComputedField(field) || field.Type == "serial" {
		reasons = append(reasons, "计算或流水号字段不可直接写入")
	}
	if len(reasons) == 0 {
		if state.Visible && !state.Readonly {
			reasons = append(reasons, "实体与节点权限允许编辑")
		} else if state.Visible {
			reasons = append(reasons, "字段当前只读")
		} else {
			reasons = append(reasons, "字段当前不可见")
		}
	}
	return reasons
}

func simulationFieldReference(field model.EntityField) string {
	if field.Type == "serial" {
		return "仅显示样例流水号，不占用真实序号"
	}
	if entity.IsComputedField(field) {
		return "按共享公式引擎重新计算"
	}
	return ""
}

func (session *flowSimulationSession) resolveNodeActors(
	node *FlowNodeDTO,
) ([]int64, FlowSimulationActorSource, error) {
	source := flowSimulationApproverSource(node)
	if node == nil {
		source.Resolved = false
		return nil, source, ErrNodeApproverRequired
	}
	ids, err := resolveNodeApprovers(
		node,
		session.identity.UID,
		session.identity.ApplicantDeptID,
		session.values,
		session.resolver,
	)
	if err != nil {
		source.Resolved = false
		source.Message = err.Error()
		return nil, source, err
	}
	source.Resolved = true
	return uniquePositiveIDs(ids), source, nil
}

func flowSimulationApproverSource(node *FlowNodeDTO) FlowSimulationActorSource {
	if node == nil {
		return FlowSimulationActorSource{
			Kind: "none", Label: "未配置节点", FixPath: "flow_json",
		}
	}
	prop := nodePropertyMap(*node)
	handlerType, hasHandlerType := intOf(prop["handlerType"])
	fixPath := "flow_json.node[" + node.NodeKey + "].nodeProperty.approver"
	if hasHandlerType {
		switch handlerType {
		case 1:
			return FlowSimulationActorSource{
				Kind: "initiator", Label: "流程发起人", FixPath: fixPath,
			}
		case 2:
			sourceType := 1
			if value, ok := intOf(prop["deptSourceType"]); ok && value >= 1 && value <= 4 {
				sourceType = value
			}
			switch sourceType {
			case 2:
				return FlowSimulationActorSource{
					Kind: "dept_list_leader", Label: "指定部门负责人", FixPath: fixPath + ".customDepts",
				}
			case 3:
				return FlowSimulationActorSource{
					Kind: "form_dept_leader", Label: "表单部门字段负责人", FixPath: fixPath + ".formDeptFieldId",
				}
			case 4:
				return FlowSimulationActorSource{
					Kind: "applicant_dept_leader", Label: "申请人部门负责人", FixPath: fixPath + ".deptSourceType",
				}
			default:
				return FlowSimulationActorSource{
					Kind: "applicant_dept_leader", Label: "发起人部门负责人", FixPath: fixPath + ".deptSourceType",
				}
			}
		case 3, 4:
			return FlowSimulationActorSource{
				Kind: "assignee_list", Label: "用户、角色或部门列表", FixPath: fixPath + ".assigneeList",
			}
		case 6:
			return FlowSimulationActorSource{
				Kind: "form_member", Label: "表单人员字段", FixPath: fixPath + ".formMemberFieldIds",
			}
		}
	}
	switch node.ApproverType {
	case model.ApproverTypeRole:
		return FlowSimulationActorSource{
			Kind: "role", Label: "角色成员", FixPath: fixPath + ".approver_ids_json",
		}
	case model.ApproverTypeDeptLeader:
		return FlowSimulationActorSource{
			Kind: "dept_leader", Label: "指定部门负责人", FixPath: fixPath + ".approver_ids_json",
		}
	case model.ApproverTypeInitiatorDeptLeader:
		return FlowSimulationActorSource{
			Kind: "applicant_dept_leader", Label: "发起人部门负责人", FixPath: fixPath,
		}
	case model.ApproverTypeInitiator:
		return FlowSimulationActorSource{
			Kind: "initiator", Label: "流程发起人", FixPath: fixPath,
		}
	case model.ApproverTypeUser, "":
		return FlowSimulationActorSource{
			Kind: "user", Label: "指定用户", FixPath: fixPath + ".approver_ids_json",
		}
	default:
		return FlowSimulationActorSource{
			Kind: node.ApproverType, Label: "未识别的审批人来源", FixPath: fixPath,
		}
	}
}

func simulationApproverErrorMessage(err error, node *FlowNodeDTO) string {
	if err == nil || node == nil {
		return ""
	}
	if errors.Is(err, ErrDeptLeaderNotFound) {
		return fmt.Sprintf("节点 %s 的部门负责人无法解析：%v", node.Name, err)
	}
	if errors.Is(err, ErrNoApproverResolved) || errors.Is(err, ErrNodeApproverRequired) {
		return fmt.Sprintf("节点 %s 的审批人为空：%v", node.Name, err)
	}
	return err.Error()
}
