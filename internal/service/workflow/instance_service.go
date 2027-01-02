package workflow

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/apptime"
	"modelorg-api/internal/service/entity"
	"modelorg-api/internal/service/system"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// UrgeResult 催办结果。
type UrgeResult struct {
	Urged int `json:"urged"`
}

// CcReadResult 抄送已读结果。
type CcReadResult struct {
	ID int64 `json:"id"`
}

func loadInstanceByID(db *gorm.DB, id int64) (*model.FlowInstance, error) {
	var inst model.FlowInstance
	if err := db.First(&inst, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrInstanceNotFound
		}
		return nil, err
	}
	return &inst, nil
}

func loadInstanceTitleAccess(
	db *gorm.DB,
	actor Actor,
	entityIDs []int64,
) (map[int64]bool, error) {
	access := make(map[int64]bool, len(entityIDs))
	for _, entityID := range entityIDs {
		if _, exists := access[entityID]; exists {
			continue
		}
		readable, err := entity.CanViewEntityTitle(
			db, entityID, actor.UID, actor.IsSuper,
		)
		if err != nil {
			return nil, err
		}
		access[entityID] = readable
	}
	return access, nil
}

func lockTaskByID(tx *gorm.DB, instanceID, taskID int64) (*model.FlowTask, error) {
	var task model.FlowTask
	if err := tx.Session(&gorm.Session{NewDB: true}).
		Clauses(lockForUpdate()).
		Where("id = ? AND instance_id = ?", taskID, instanceID).
		Take(&task).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrTaskNotFound
		}
		return nil, err
	}
	return &task, nil
}

// CreateInstance 新建流程实例（绑定已有记录或用 data 新建记录；draft 不生成任务）。
func CreateInstance(db *gorm.DB, actor Actor, flowID int64, in CreateInstanceInput) (*FlowInstanceDetail, error) {
	in.RequestID = strings.TrimSpace(in.RequestID)
	if in.Details.Present && in.RequestID == "" {
		return nil, fmt.Errorf(
			"%w：携带 details 时必须提供 request_id",
			entity.ErrMasterDetailRequest,
		)
	}
	var instanceID int64
	var masterDetail *entity.MasterDetailSaveResult
	err := db.Transaction(func(tx *gorm.DB) error {
		tx = apptime.WithDB(tx, apptime.FromDB(tx))
		var requestClaim *model.FlowInstanceRequest
		if in.RequestID != "" {
			digest, err := flowInstanceRequestDigest(flowID, actor, in)
			if err != nil {
				return err
			}
			claim, duplicate, err := claimFlowInstanceRequest(
				tx, flowID, actor, in.RequestID, digest,
			)
			if err != nil {
				return err
			}
			if duplicate {
				saved, err := loadFlowMasterDetailResult(
					tx, claim.InstanceID, actor.UID, in.RequestID,
					flowMasterDetailOperationCreate,
					flowInstanceMasterDetailScope(flowID),
				)
				if err != nil {
					return err
				}
				masterDetail = saved
				instanceID = claim.InstanceID
				return nil
			}
			requestClaim = claim
		}
		if err := system.CheckRuntimeFlowAccess(
			tx,
			system.Actor{UID: actor.UID, IsSuper: actor.IsSuper},
			flowID,
		); err != nil {
			return err
		}
		def, err := lockDefinitionByID(tx, flowID)
		if err != nil {
			return err
		}
		if def.Status != model.FlowStatusPublished {
			return ErrDefinitionNotPublished
		}
		if err := ensureFlowBaselineTx(tx, def); err != nil {
			return err
		}
		nodes, err := loadFlowNodes(tx, def.ID)
		if err != nil {
			return err
		}
		ed, err := entity.GetEntity(tx, def.EntityID)
		if err != nil {
			return err
		}
		if in.Draft && ed.Entity.PublishedVersionID != nil {
			tx = entity.WithDeferredSerials(tx)
		}
		if err := enforceFillCreatePolicy(def, actor, in.Draft); err != nil {
			return err
		}
		snap, err := buildInstanceSnapshot(def, nodes, ed)
		if err != nil {
			return err
		}
		runtimeNodes := nodes
		if snapshotNodes, err := snapshotMapsToNodes(snap.Nodes); err == nil && len(snapshotNodes) > 0 {
			runtimeNodes = snapshotNodes
		}

		var record map[string]any
		var recordID int64
		title := strings.TrimSpace(in.Title)

		if in.RecordID > 0 {
			if in.Details.HasChanges() {
				return fmt.Errorf(
					"%w：绑定已有记录时不能携带新建明细协议",
					entity.ErrMasterDetailRequest,
				)
			}
			row, err := entity.GetRecordForAutomation(tx, ed.Entity, ed.Fields,
				in.RecordID, actor.UID, actor.DeptID, actor.IsSuper)
			if err != nil {
				return err
			}
			record = row
			recordID = in.RecordID
			if title == "" {
				title = strings.TrimSpace(toStrValue(row["title"]))
			}
		} else {
			var startNode *FlowNodeDTO
			if def.Type != model.FlowKindNormal {
				start, err := FindStartNode(runtimeNodes)
				if err != nil {
					return err
				}
				startNode = &start
			}
			if in.Details.HasChanges() {
				if err := enforceMasterDetailNodePermissions(
					startNode, ed, in.Details.Values(),
				); err != nil {
					return err
				}
			}
			effectiveData, err := evaluateFormRulesForCreate(
				tx, snap.Form, ed, actor.UID, actor.DeptID, actor.IsSuper, in.Data, startNode,
			)
			if err != nil {
				return err
			}
			targets, err := formFormulaTargets(snap.Form)
			if err != nil {
				return err
			}
			recordTx := entity.WithWorkflowCalculatedFields(tx, ed.Entity.ID, targets)
			var newID int64
			if in.Details.Present || in.RequestID != "" {
				result, createErr := entity.CreateRecordWithDetailsScoped(
					recordTx,
					ed.Entity,
					ed.Fields,
					actor.UID,
					actor.DeptID,
					actor.IsSuper,
					effectiveData,
					in.Details.Values(),
					in.RequestID,
					flowInstanceMasterDetailScope(flowID),
				)
				if createErr != nil {
					return createErr
				}
				masterDetail = &result
				newID = result.ID
			} else {
				newID, err = entity.CreateRecord(
					recordTx,
					ed.Entity,
					ed.Fields,
					actor.UID,
					actor.DeptID,
					actor.IsSuper,
					effectiveData,
				)
				if err != nil {
					return err
				}
			}
			recordID = newID
			if title == "" {
				if v, ok := effectiveData["title"]; ok {
					title = strings.TrimSpace(toStrValue(v))
				}
			}
			if title == "" && ed.Entity.TitleField != "" && ed.Entity.TitleField != "title" {
				if v, ok := effectiveData[ed.Entity.TitleField]; ok {
					title = strings.TrimSpace(toStrValue(v))
				}
			}
			row, err := entity.GetRecordForAutomation(tx, ed.Entity, ed.Fields,
				recordID, actor.UID, actor.DeptID, actor.IsSuper)
			if err != nil {
				return err
			}
			record = row
			if title == "" {
				title = strings.TrimSpace(toStrValue(row["title"]))
			}
		}
		// 自定义主字段是流程申请名称的来源，系统标题模式保留独立标题。
		if ed.Entity.TitleField != "" && ed.Entity.TitleField != "title" {
			title = strings.TrimSpace(toStrValue(record["title"]))
		}
		if title == "" {
			title = def.Name
		}
		title = truncateRunes(title, 255)

		inst := model.FlowInstance{
			FlowID:          def.ID,
			FlowVersionID:   *def.PublishedVersionID,
			EntityID:        def.EntityID,
			RecordID:        recordID,
			Title:           title,
			Status:          model.FlowInstanceStatusDraft,
			CurrentNodeKey:  "",
			ApplicantUID:    actor.UID,
			ApplicantDeptID: actor.DeptID,
			Version:         1,
		}
		applyInstanceSnapshot(&inst, snap)
		if err := tx.Create(&inst).Error; err != nil {
			return err
		}
		if err := auditAddTx(tx, model.FlowInstance{}.TableName(), inst.ID, actor.UID, "instance", inst.Title); err != nil {
			return err
		}
		if !in.Draft {
			if def.Type == model.FlowKindNormal {
				if err := completeNormalFlowTx(tx, actor, &inst, "submit", "submit", ""); err != nil {
					return err
				}
			} else if err := startFlowTx(tx, actor, &inst, runtimeNodes, record, "submit", "submit", ""); err != nil {
				return err
			}
		}
		instanceID = inst.ID
		return finishFlowInstanceRequest(tx, requestClaim, inst.ID)
	})
	if err != nil {
		return nil, err
	}
	detail, err := GetInstanceDetail(db, actor, instanceID)
	if err != nil {
		return nil, err
	}
	detail.MasterDetail = masterDetail
	return detail, nil
}

// ListInstances 流程实例分页列表（按可见性、scope、状态、流程、关键字过滤）。
func ListInstances(db *gorm.DB, actor Actor, query InstanceListQuery) (FlowInstancePage, error) {
	page := query.Page
	limit := query.Limit
	if page < 1 {
		page = 1
	}
	if limit < 1 || limit > 100 {
		limit = 20
	}
	if query.Status < -1 || query.Status > model.FlowInstanceStatusClosed {
		return FlowInstancePage{}, ErrInvalidQuery
	}
	scope := strings.TrimSpace(query.Scope)
	if scope == "" {
		scope = "all"
	}
	switch scope {
	case "all", "todo", "done", "started", "cc":
	default:
		return FlowInstancePage{}, fmt.Errorf("%w：scope 不合法", ErrInvalidQuery)
	}

	q := db.Model(&model.FlowInstance{})
	if !actor.IsSuper {
		taskSub := db.Model(&model.FlowTask{}).Select("instance_id").Where("assignee_uid = ?", actor.UID)
		ccSub := db.Model(&model.FlowCc{}).Select("instance_id").Where("uid = ?", actor.UID)
		q = q.Where("(applicant_uid = ? OR id IN (?) OR id IN (?))", actor.UID, taskSub, ccSub)
	}
	switch scope {
	case "todo":
		taskSub := db.Model(&model.FlowTask{}).
			Select("instance_id").
			Where("assignee_uid = ? AND is_current = ? AND status = ?",
				actor.UID, true, model.FlowTaskStatusPending)
		q = q.Where("id IN (?)", taskSub)
	case "done":
		taskSub := db.Model(&model.FlowTask{}).
			Select("instance_id").
			Where("assignee_uid = ? AND status IN ?", actor.UID, []int{
				model.FlowTaskStatusApproved,
				model.FlowTaskStatusRejected,
				model.FlowTaskStatusTransferred,
			})
		q = q.Where("id IN (?)", taskSub)
	case "started":
		q = q.Where("applicant_uid = ?", actor.UID)
	case "cc":
		ccSub := db.Model(&model.FlowCc{}).Select("instance_id").Where("uid = ?", actor.UID)
		q = q.Where("id IN (?)", ccSub)
	}
	if query.Status >= 0 {
		q = q.Where("status = ?", query.Status)
	}
	if query.FlowID > 0 {
		q = q.Where("flow_id = ?", query.FlowID)
	}
	if kw := strings.TrimSpace(query.Keyword); kw != "" {
		var entityIDs []int64
		if err := q.Session(&gorm.Session{}).
			Distinct("entity_id").
			Pluck("entity_id", &entityIDs).Error; err != nil {
			return FlowInstancePage{}, err
		}
		titleAccess, err := loadInstanceTitleAccess(db, actor, entityIDs)
		if err != nil {
			return FlowInstancePage{}, err
		}
		readableEntityIDs := make([]int64, 0, len(titleAccess))
		for entityID, readable := range titleAccess {
			if readable {
				readableEntityIDs = append(readableEntityIDs, entityID)
			}
		}
		if len(readableEntityIDs) == 0 {
			return FlowInstancePage{}, entity.ErrNoPermission
		}
		q = q.Where("entity_id IN ?", readableEntityIDs)
		q = q.Where("title ILIKE ?", "%"+kw+"%")
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return FlowInstancePage{}, err
	}
	var rows []model.FlowInstance
	if err := q.Order("update_time desc, id desc").
		Offset((page - 1) * limit).Limit(limit).Find(&rows).Error; err != nil {
		return FlowInstancePage{}, err
	}
	list := make([]FlowInstanceDTO, 0, len(rows))
	if len(rows) == 0 {
		return FlowInstancePage{Total: total, List: list}, nil
	}

	flowIDs := make([]int64, 0, len(rows))
	userIDs := make([]int64, 0, len(rows))
	seenFlow := make(map[int64]struct{}, len(rows))
	seenUser := make(map[int64]struct{}, len(rows))
	for _, r := range rows {
		if _, ok := seenFlow[r.FlowID]; !ok {
			seenFlow[r.FlowID] = struct{}{}
			flowIDs = append(flowIDs, r.FlowID)
		}
		if _, ok := seenUser[r.ApplicantUID]; !ok {
			seenUser[r.ApplicantUID] = struct{}{}
			userIDs = append(userIDs, r.ApplicantUID)
		}
	}
	var flows []model.FlowDefinition
	if err := db.Model(&model.FlowDefinition{}).Where("id IN ?", flowIDs).Find(&flows).Error; err != nil {
		return FlowInstancePage{}, err
	}
	flowNames := make(map[int64]string, len(flows))
	for _, f := range flows {
		flowNames[f.ID] = f.Name
	}

	var nodeRows []model.FlowNode
	if err := db.Model(&model.FlowNode{}).Where("flow_id IN ?", flowIDs).Find(&nodeRows).Error; err != nil {
		return FlowInstancePage{}, err
	}
	nodeNames := make(map[int64]map[string]string, len(flowIDs))
	for _, n := range nodeRows {
		m := nodeNames[n.FlowID]
		if m == nil {
			m = make(map[string]string)
			nodeNames[n.FlowID] = m
		}
		m[n.NodeKey] = n.Name
	}
	userNames, err := loadUserNames(db, userIDs)
	if err != nil {
		return FlowInstancePage{}, err
	}
	entityIDs := make([]int64, 0, len(rows))
	for _, row := range rows {
		entityIDs = append(entityIDs, row.EntityID)
	}
	titleAccess, err := loadInstanceTitleAccess(db, actor, entityIDs)
	if err != nil {
		return FlowInstancePage{}, err
	}

	for _, r := range rows {
		dto := flowInstanceDTOFromModel(&r)
		if !titleAccess[r.EntityID] {
			dto.Title = ""
		}
		dto.FlowName = flowNames[r.FlowID]
		dto.CurrentNodeName = nodeNames[r.FlowID][r.CurrentNodeKey]
		dto.ApplicantName = userNames[r.ApplicantUID]
		list = append(list, dto)
	}
	return FlowInstancePage{Total: total, List: list}, nil
}

func flowInstanceDTOFromModel(inst *model.FlowInstance) FlowInstanceDTO {
	return FlowInstanceDTO{
		ID:                inst.ID,
		FlowID:            inst.FlowID,
		FlowVersionID:     inst.FlowVersionID,
		EntityID:          inst.EntityID,
		RecordID:          inst.RecordID,
		ParentInstanceID:  inst.ParentInstanceID,
		ParentBranchID:    inst.ParentBranchID,
		ParentExecutionID: inst.ParentExecutionID,
		NestingDepth:      inst.NestingDepth,
		Title:             inst.Title,
		Status:            inst.Status,
		CurrentNodeKey:    inst.CurrentNodeKey,
		ApplicantUID:      inst.ApplicantUID,
		ApplicantDeptID:   inst.ApplicantDeptID,
		Paused:            inst.Paused,
		PauseReason:       inst.PauseReason,
		PausedAt:          inst.PausedAt,
		Version:           inst.Version,
		CreateTime:        inst.CreateTime,
		UpdateTime:        inst.UpdateTime,
		FinishTime:        inst.FinishTime,
	}
}

// GetInstanceDetail 流程实例详情（含表单元数据、记录、任务、意见、抄送、日志、权限）。
func GetInstanceDetail(db *gorm.DB, actor Actor, id int64) (*FlowInstanceDetail, error) {
	inst, err := loadInstanceByID(db, id)
	if err != nil {
		return nil, err
	}
	tasks, err := loadTaskModels(db, id)
	if err != nil {
		return nil, err
	}
	var branches []model.FlowBranch
	if err := db.Where("instance_id = ?", id).Order("id asc").Find(&branches).Error; err != nil {
		return nil, err
	}
	if branches == nil {
		branches = []model.FlowBranch{}
	}
	var forkBatches []model.FlowForkBatch
	if err := db.Where("instance_id = ?", id).Order("id asc").
		Find(&forkBatches).Error; err != nil {
		return nil, err
	}
	if forkBatches == nil {
		forkBatches = []model.FlowForkBatch{}
	}
	var joinArrivals []model.FlowJoinArrival
	if err := db.Where("instance_id = ?", id).Order("id asc").
		Find(&joinArrivals).Error; err != nil {
		return nil, err
	}
	if joinArrivals == nil {
		joinArrivals = []model.FlowJoinArrival{}
	}
	ccs, err := loadCcModels(db, id)
	if err != nil {
		return nil, err
	}
	if !CanViewInstance(inst, tasks, ccs, actor.UID, actor.IsSuper) {
		return nil, ErrNoPermission
	}
	var nodeExecutions []model.FlowNodeExecution
	if err := db.Where("instance_id = ?", id).Order("id asc").Find(&nodeExecutions).Error; err != nil {
		return nil, err
	}
	if nodeExecutions == nil {
		nodeExecutions = []model.FlowNodeExecution{}
	}
	for index := range nodeExecutions {
		execution := &nodeExecutions[index]
		if execution.TargetEntityID <= 0 {
			continue
		}
		var target model.Entity
		targetErr := db.First(&target, execution.TargetEntityID).Error
		if errors.Is(targetErr, gorm.ErrRecordNotFound) {
			hideNodeExecutionTarget(execution)
			continue
		}
		if targetErr != nil {
			return nil, targetErr
		}
		accessErr := entity.CanAccessRecord(
			db, &target, execution.TargetRecordID,
			actor.UID, actor.DeptID, actor.IsSuper,
		)
		switch {
		case accessErr == nil:
		case errors.Is(accessErr, entity.ErrNoPermission),
			errors.Is(accessErr, entity.ErrRecordNotFound),
			errors.Is(accessErr, entity.ErrEntityNotPublished):
			hideNodeExecutionTarget(execution)
		default:
			return nil, accessErr
		}
	}
	flow, err := loadDefinitionByID(db, inst.FlowID)
	if err != nil {
		return nil, err
	}
	nodes, err := loadFlowNodes(db, inst.FlowID)
	if err != nil {
		return nil, err
	}
	ed, err := entity.GetEntity(db, inst.EntityID)
	if err != nil {
		return nil, err
	}
	if err := entity.CanAccessEntity(db, ed.Entity, actor.UID, actor.IsSuper, "can_view"); err != nil {
		return nil, err
	}
	runtimeEntity, err := entity.GetRuntimeEntity(db, inst.EntityID, actor.UID, actor.IsSuper)
	if err != nil {
		return nil, err
	}
	policy, err := entity.LoadRuntimeFieldPolicyForOperation(
		db,
		runtimeEntity.Entity,
		runtimeEntity.Fields,
		actor.UID,
		actor.IsSuper,
		"can_view",
	)
	if err != nil {
		return nil, err
	}
	formSnapshot, fillSnapshot, flowSnapshot, runtimeNodes := instanceDesignForDetail(inst, flow, ed, nodes)
	policy = instanceParticipantFieldPolicy(policy, ed.Fields, inst, tasks, runtimeNodes, actor)
	visibility := entity.NewFieldVisibility(policy, ed.Fields)
	runtimeEntity.Fields = visibility.ReadableFields(runtimeEntity.Fields)
	visibleIDs := map[int64]bool{}
	for _, field := range runtimeEntity.Fields {
		visibleIDs[field.ID] = true
	}
	visibleRelations := runtimeEntity.Relations[:0]
	for _, relation := range runtimeEntity.Relations {
		if visibleIDs[relation.FieldID] {
			visibleRelations = append(visibleRelations, relation)
		}
	}
	runtimeEntity.Relations = visibleRelations
	lookupPolicies, err := runtimeLookupFieldPolicies(
		db, ed, actor.UID, actor.IsSuper,
	)
	if err != nil {
		return nil, err
	}
	formSnapshot = asMapOrEmpty(runtimeFilteredValueWithVisibility(
		formSnapshot, visibility, lookupPolicies,
	))
	fillSnapshot = asMapOrEmpty(runtimeFilteredValueWithVisibility(
		fillSnapshot, visibility, lookupPolicies,
	))
	flowSnapshot = filterRuntimeFlow(flowSnapshot, visibility, lookupPolicies)
	runtimeNodes = filterRuntimeNodes(runtimeNodes, visibility, lookupPolicies)

	var record map[string]any
	if inst.RecordID > 0 {
		row, err := entity.GetRecord(db, ed.Entity, ed.Fields, ed.Relations,
			inst.RecordID, actor.UID, actor.DeptID, actor.IsSuper)
		if err != nil {
			if !errors.Is(err, entity.ErrRecordNotFound) {
				return nil, err
			}
		} else {
			record = row
			for _, field := range ed.Fields {
				if visibility.CanRead(field.Field) {
					continue
				}
				delete(record, field.Field)
				delete(record, field.Field+"_id")
				delete(record, field.Field+"_title")
				if columns, err := entity.ColumnSpecs(&field); err == nil {
					for _, column := range columns {
						delete(record, column.Name)
					}
				}
				if labels, ok := record["__organization_labels"].(map[string]any); ok {
					delete(labels, field.Field)
				}
				if refs, ok := record["__lookup_references"].(map[string]any); ok {
					delete(refs, field.Field)
				}
			}
			if !entity.EntityTitleReadable(policy, ed.Entity, ed.Fields) {
				delete(record, "title")
			}
		}
	}

	comments, err := loadCommentModels(db, id)
	if err != nil {
		return nil, err
	}
	logs, err := loadLogModels(db, id)
	if err != nil {
		return nil, err
	}

	userIDs := []int64{inst.ApplicantUID}
	for _, t := range tasks {
		userIDs = append(userIDs, t.AssigneeUID)
	}
	for _, c := range comments {
		userIDs = append(userIDs, c.UID)
	}
	for _, c := range ccs {
		userIDs = append(userIDs, c.UID)
	}
	for _, l := range logs {
		userIDs = append(userIDs, l.UID)
	}
	userNames, err := loadUserNames(db, userIDs)
	if err != nil {
		return nil, err
	}

	taskNameMap := make(map[string]string, len(runtimeNodes))
	for _, n := range runtimeNodes {
		taskNameMap[n.NodeKey] = n.Name
	}
	taskDTOs := make([]FlowTaskDTO, 0, len(tasks))
	currentTasks := make([]FlowTaskDTO, 0)
	activeNodeKeys := make([]string, 0)
	activeSeen := make(map[string]struct{})
	for _, t := range tasks {
		dto := FlowTaskDTO{
			ID:           t.ID,
			InstanceID:   t.InstanceID,
			NodeKey:      t.NodeKey,
			NodeName:     t.NodeName,
			AssigneeUID:  t.AssigneeUID,
			AssigneeName: userNames[t.AssigneeUID],
			Status:       t.Status,
			Comment:      t.Comment,
			DueTime:      t.DueTime,
			UrgedCount:   t.UrgedCount,
			IsCurrent:    t.IsCurrent,
			Round:        t.Version,
			BranchID:     t.BranchID,
			HandleTime:   t.HandleTime,
			CreateTime:   t.CreateTime,
			UpdateTime:   t.UpdateTime,
		}
		taskDTOs = append(taskDTOs, dto)
		if t.IsCurrent && t.Status == model.FlowTaskStatusPending && t.Version == inst.Version {
			currentTasks = append(currentTasks, dto)
			if _, exists := activeSeen[t.NodeKey]; !exists {
				activeSeen[t.NodeKey] = struct{}{}
				activeNodeKeys = append(activeNodeKeys, t.NodeKey)
			}
		}
	}
	runningBatchSources := make(map[int64]struct{}, len(forkBatches))
	for _, batch := range forkBatches {
		if batch.Status == "running" && batch.SourceBranchID > 0 {
			runningBatchSources[batch.SourceBranchID] = struct{}{}
		}
	}
	for _, branch := range branches {
		if branch.Status != model.FlowBranchStatusActive &&
			branch.Status != model.FlowBranchStatusWaiting {
			continue
		}
		if _, parent := runningBatchSources[branch.ID]; parent {
			continue
		}
		if _, exists := activeSeen[branch.NodeKey]; exists ||
			branch.NodeKey == "" {
			continue
		}
		activeSeen[branch.NodeKey] = struct{}{}
		activeNodeKeys = append(activeNodeKeys, branch.NodeKey)
	}
	commentDTOs := make([]FlowCommentDTO, 0, len(comments))
	for _, c := range comments {
		commentDTOs = append(commentDTOs, FlowCommentDTO{
			ID:         c.ID,
			InstanceID: c.InstanceID,
			TaskID:     c.TaskID,
			NodeKey:    c.NodeKey,
			UID:        c.UID,
			UserName:   userNames[c.UID],
			Action:     c.Action,
			Content:    c.Content,
			CreateTime: c.CreateTime,
		})
	}
	ccDTOs := make([]FlowCcDTO, 0, len(ccs))
	for _, c := range ccs {
		ccDTOs = append(ccDTOs, FlowCcDTO{
			ID:         c.ID,
			InstanceID: c.InstanceID,
			NodeKey:    c.NodeKey,
			UID:        c.UID,
			UserName:   userNames[c.UID],
			IsRead:     c.IsRead,
			ReadTime:   c.ReadTime,
			CreateTime: c.CreateTime,
		})
	}
	logDTOs := make([]FlowLogDTO, 0, len(logs))
	for _, l := range logs {
		logDTOs = append(logDTOs, FlowLogDTO{
			ID:         l.ID,
			InstanceID: l.InstanceID,
			Action:     l.Action,
			NodeKey:    l.NodeKey,
			UID:        l.UID,
			UserName:   userNames[l.UID],
			Content:    l.Content,
			CreateTime: l.CreateTime,
		})
	}

	instDTO := flowInstanceDTOFromModel(inst)
	if !entity.EntityTitleReadable(policy, runtimeEntity.Entity, ed.Fields) {
		instDTO.Title = ""
	}
	instDTO.FlowName = flow.Name
	instDTO.CurrentNodeName = taskNameMap[inst.CurrentNodeKey]
	instDTO.ApplicantName = userNames[inst.ApplicantUID]

	flowDTO := definitionDTOFromModel(flow)
	flowDTO.FormJSON = JSONMap(formSnapshot)
	flowDTO.FillJSON = JSONMap(fillSnapshot)
	flowDTO.FlowJSON = flowSnapshot
	return &FlowInstanceDetail{
		Instance:       instDTO,
		Flow:           flowDTO,
		Nodes:          runtimeNodes,
		Entity:         runtimeEntity.Entity,
		Fields:         nonNilFields(runtimeEntity.Fields),
		Relations:      nonNilRelations(runtimeEntity.Relations),
		Record:         record,
		Tasks:          taskDTOs,
		Comments:       commentDTOs,
		Ccs:            ccDTOs,
		Logs:           logDTOs,
		CurrentTasks:   currentTasks,
		Branches:       branches,
		ForkBatches:    forkBatches,
		JoinArrivals:   joinArrivals,
		ActiveNodeKeys: activeNodeKeys,
		NodeExecutions: nodeExecutions,
		Permissions:    ComputePermissions(inst, runtimeNodes, tasks, actor.UID, actor.IsSuper),
	}, nil
}

func hideNodeExecutionTarget(execution *model.FlowNodeExecution) {
	execution.TargetEntityID = 0
	execution.TargetRecordID = 0
	if execution.ResultSummary != "" {
		execution.ResultSummary = "目标记录信息已隐藏"
	}
	if execution.ErrorSummary != "" {
		execution.ErrorSummary = "目标记录错误信息已隐藏"
	}
	if execution.ReconciliationNote != "" {
		execution.ReconciliationNote = "目标记录对账信息已隐藏"
	}
}

func loadTaskModels(db *gorm.DB, instanceID int64) ([]model.FlowTask, error) {
	var rows []model.FlowTask
	if err := db.Where("instance_id = ?", instanceID).Order("id asc").Find(&rows).Error; err != nil {
		return nil, err
	}
	if rows == nil {
		rows = []model.FlowTask{}
	}
	return rows, nil
}

func loadCcModels(db *gorm.DB, instanceID int64) ([]model.FlowCc, error) {
	var rows []model.FlowCc
	if err := db.Where("instance_id = ?", instanceID).Order("id asc").Find(&rows).Error; err != nil {
		return nil, err
	}
	if rows == nil {
		rows = []model.FlowCc{}
	}
	return rows, nil
}

func loadCommentModels(db *gorm.DB, instanceID int64) ([]model.FlowComment, error) {
	var rows []model.FlowComment
	if err := db.Where("instance_id = ?", instanceID).Order("id asc").Find(&rows).Error; err != nil {
		return nil, err
	}
	if rows == nil {
		rows = []model.FlowComment{}
	}
	return rows, nil
}

func loadLogModels(db *gorm.DB, instanceID int64) ([]model.FlowLog, error) {
	var rows []model.FlowLog
	if err := db.Where("instance_id = ?", instanceID).Order("id asc").Find(&rows).Error; err != nil {
		return nil, err
	}
	if rows == nil {
		rows = []model.FlowLog{}
	}
	return rows, nil
}

func loadUserNames(db *gorm.DB, ids []int64) (map[int64]string, error) {
	unique := make([]int64, 0, len(ids))
	seen := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		unique = append(unique, id)
	}
	out := make(map[int64]string, len(unique))
	if len(unique) == 0 {
		return out, nil
	}
	var users []model.User
	if err := db.Model(&model.User{}).Where("id IN ?", unique).Find(&users).Error; err != nil {
		return nil, err
	}
	for _, u := range users {
		name := strings.TrimSpace(u.Nickname)
		if name == "" {
			name = u.Username
		}
		out[u.ID] = name
	}
	return out, nil
}

// startFlowTx 从开始节点启动/重提流程：处理抄送/条件，生成首个审批任务或直接通过。
func startFlowTx(
	tx *gorm.DB,
	actor Actor,
	inst *model.FlowInstance,
	nodes []FlowNodeDTO,
	record map[string]any,
	writebackAction string,
	logAction string,
	content string,
) error {
	record = withFlowSystemFields(record, inst)
	if hasAdvancedFlowNodes(nodes) {
		return startAdvancedFlowTx(
			tx, actor, inst, nodes, record,
			writebackAction, logAction, content,
		)
	}
	traversal, err := planFromStartWithTransitions(nodes, record)
	if err != nil {
		return err
	}
	if err := appendConditionLogsTx(tx, inst.ID, actor.UID, traversal.Transitions); err != nil {
		return err
	}
	plan := traversal.Result
	if err := createCCNodesTx(tx, actor, inst, plan.CCs, record); err != nil {
		return err
	}
	now := apptime.FromDB(tx)
	oldStatus := inst.Status
	oldNode := inst.CurrentNodeKey
	updates := map[string]any{
		"paused":       false,
		"pause_reason": "",
	}
	var changes []fieldChange

	if plan.End != nil {
		updates["status"] = model.FlowInstanceStatusApproved
		updates["current_node_key"] = plan.End.NodeKey
		updates["finish_time"] = now
		inst.Status = model.FlowInstanceStatusApproved
		inst.CurrentNodeKey = plan.End.NodeKey
		inst.FinishTime = &now
		changes = append(changes,
			fieldChangeOf("status", oldStatus, model.FlowInstanceStatusApproved),
			fieldChangeOf("current_node_key", oldNode, plan.End.NodeKey),
			fieldChangeOf("finish_time", "", now),
		)
	} else if plan.Approval != nil {
		if _, err := createApprovalTasksTx(tx, actor, inst, plan.Approval, record, 0); err != nil {
			return err
		}
		updates["status"] = model.FlowInstanceStatusRunning
		updates["current_node_key"] = plan.Approval.NodeKey
		updates["finish_time"] = nil
		inst.Status = model.FlowInstanceStatusRunning
		inst.CurrentNodeKey = plan.Approval.NodeKey
		inst.FinishTime = nil
		changes = append(changes,
			fieldChangeOf("status", oldStatus, model.FlowInstanceStatusRunning),
			fieldChangeOf("current_node_key", oldNode, plan.Approval.NodeKey),
		)
	} else {
		return ErrFlowNoNextNode
	}
	inst.Paused = false
	inst.PauseReason = ""
	inst.UpdateTime = now

	if err := updateInstanceTx(tx, inst, actor, updates, changes); err != nil {
		return err
	}
	if err := writeInstanceWritebackTx(tx, inst, writebackAction); err != nil {
		return err
	}
	if inst.Status == model.FlowInstanceStatusApproved {
		if err := writeInstanceWritebackTx(tx, inst, model.FlowCommentActionApprove); err != nil {
			return err
		}
	}
	return appendLogTx(tx, inst.ID, logAction, inst.CurrentNodeKey, actor.UID, content)
}

func updateInstanceTx(tx *gorm.DB, inst *model.FlowInstance, actor Actor, updates map[string]any, changes []fieldChange) error {
	updates["update_time"] = apptime.FromDB(tx)
	if err := tx.Model(&model.FlowInstance{}).Where("id = ?", inst.ID).Updates(updates).Error; err != nil {
		return err
	}
	return auditUpdateTx(tx, model.FlowInstance{}.TableName(), inst.ID, actor.UID, changes)
}

func completeNormalFlowTx(
	tx *gorm.DB,
	actor Actor,
	inst *model.FlowInstance,
	writebackAction string,
	logAction string,
	content string,
) error {
	now := apptime.FromDB(tx)
	oldStatus := inst.Status
	oldNode := inst.CurrentNodeKey
	inst.Status = model.FlowInstanceStatusApproved
	inst.CurrentNodeKey = "end"
	inst.FinishTime = &now
	inst.Paused = false
	inst.PauseReason = ""
	inst.UpdateTime = now
	updates := map[string]any{
		"status":           inst.Status,
		"current_node_key": inst.CurrentNodeKey,
		"finish_time":      now,
		"paused":           false,
		"pause_reason":     "",
	}
	changes := []fieldChange{
		fieldChangeOf("status", oldStatus, inst.Status),
		fieldChangeOf("current_node_key", oldNode, inst.CurrentNodeKey),
		fieldChangeOf("finish_time", "", now),
	}
	if err := updateInstanceTx(tx, inst, actor, updates, changes); err != nil {
		return err
	}
	if err := writeInstanceWritebackTx(tx, inst, writebackAction); err != nil {
		return err
	}
	if writebackAction != model.FlowCommentActionApprove {
		if err := writeInstanceWritebackTx(tx, inst, model.FlowCommentActionApprove); err != nil {
			return err
		}
	}
	if err := appendLogTx(tx, inst.ID, logAction, inst.CurrentNodeKey, actor.UID, content); err != nil {
		return err
	}
	return settleParentSubflowForTerminalChildTx(tx, actor, inst)
}

func createCCNodesTx(
	tx *gorm.DB,
	actor Actor,
	inst *model.FlowInstance,
	ccNodes []FlowNodeDTO,
	record map[string]any,
) error {
	if len(ccNodes) == 0 {
		return nil
	}
	resolver := dbApproverResolver{db: tx}
	now := apptime.FromDB(tx)
	for i := range ccNodes {
		node := ccNodes[i]
		if node.ApproverType == "" && len(node.ApproverIDsJSON) == 0 &&
			len(nodePropertyAssigneeList(nodePropertyMap(node))) == 0 {
			continue
		}
		userIDs, err := resolveNodeApprovers(&node, inst.ApplicantUID, inst.ApplicantDeptID, record, resolver)
		if err != nil {
			return err
		}
		for _, uid := range userIDs {
			cc := model.FlowCc{
				InstanceID: inst.ID,
				NodeKey:    node.NodeKey,
				UID:        uid,
				IsRead:     false,
				Version:    inst.Version,
				CreateTime: now,
			}
			res := tx.Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "instance_id"}, {Name: "node_key"}, {Name: "uid"}, {Name: "version"}},
				DoNothing: true,
			}).Create(&cc)
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected > 0 {
				if err := auditAddTx(tx, model.FlowCc{}.TableName(), cc.ID, actor.UID, "cc", node.NodeKey); err != nil {
					return err
				}
				if err := notifyFlowMessageTx(tx, actor.UID, uid, model.MessageTypeSystem,
					"抄送待查看", fmt.Sprintf("您收到一条新的抄送「%s」，请在流程中心查看", node.Name), inst.ID); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func createApprovalTasksTx(
	tx *gorm.DB,
	actor Actor,
	inst *model.FlowInstance,
	node *FlowNodeDTO,
	record map[string]any,
	branchID int64,
) ([]model.FlowTask, error) {
	if node == nil {
		return nil, ErrFlowNoNextNode
	}
	resolver := dbApproverResolver{db: tx}
	userIDs, err := resolveNodeApprovers(node, inst.ApplicantUID, inst.ApplicantDeptID, record, resolver)
	if err != nil {
		return nil, err
	}
	now := apptime.FromDB(tx)
	due := computeDueTime(node.SettingsJSON, now)
	tasks := make([]model.FlowTask, 0, len(userIDs))
	for _, uid := range userIDs {
		tasks = append(tasks, model.FlowTask{
			InstanceID:  inst.ID,
			NodeKey:     node.NodeKey,
			NodeName:    node.Name,
			AssigneeUID: uid,
			Status:      model.FlowTaskStatusPending,
			IsCurrent:   true,
			DueTime:     due,
			Version:     inst.Version,
			BranchID:    branchID,
			CreateTime:  now,
			UpdateTime:  now,
		})
	}
	if len(tasks) > 0 {
		if err := tx.Create(&tasks).Error; err != nil {
			return nil, err
		}
		for i := range tasks {
			if err := auditAddTx(tx, model.FlowTask{}.TableName(), tasks[i].ID, actor.UID, "assignee_uid", fmt.Sprintf("%d", tasks[i].AssigneeUID)); err != nil {
				return nil, err
			}
			if err := notifyFlowMessageTx(tx, actor.UID, tasks[i].AssigneeUID, model.MessageTypeTodo,
				"新的审批任务", fmt.Sprintf("您有新的审批任务「%s」，请在流程中心查看", node.Name), inst.ID); err != nil {
				return nil, err
			}
		}
	}
	return tasks, nil
}

func computeDueTime(settings *NodeSettings, now time.Time) *time.Time {
	if settings == nil || settings.TimeoutHours <= 0 {
		return nil
	}
	t := now.Add(time.Duration(settings.TimeoutHours) * time.Hour)
	return &t
}

func writeInstanceWritebackTx(tx *gorm.DB, inst *model.FlowInstance, action string) error {
	event, ok := WritebackEventForAction(action)
	if !ok {
		return nil
	}
	key, err := NewWritebackKey(inst.ID, event, inst.Version)
	if err != nil {
		return err
	}
	wb := model.FlowWriteback{
		InstanceID: key.InstanceID,
		EntityID:   inst.EntityID,
		RecordID:   inst.RecordID,
		Event:      key.Event,
		Version:    key.Version,
		Status:     inst.Status,
		CreateTime: apptime.FromDB(tx),
	}
	return tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "instance_id"}, {Name: "event"}, {Name: "version"}},
		DoNothing: true,
	}).Create(&wb).Error
}

func advanceAfterApprovalTx(
	tx *gorm.DB,
	actor Actor,
	inst *model.FlowInstance,
	nodes []FlowNodeDTO,
	fromNodeKey string,
	record map[string]any,
) error {
	record = withFlowSystemFields(record, inst)
	traversal, err := planAfterNodeWithTransitions(nodes, fromNodeKey, record)
	if err != nil {
		return err
	}
	if err := appendConditionLogsTx(tx, inst.ID, actor.UID, traversal.Transitions); err != nil {
		return err
	}
	plan := traversal.Result
	if err := createCCNodesTx(tx, actor, inst, plan.CCs, record); err != nil {
		return err
	}
	now := apptime.FromDB(tx)
	if plan.End != nil {
		oldStatus := inst.Status
		oldNode := inst.CurrentNodeKey
		inst.Status = model.FlowInstanceStatusApproved
		inst.CurrentNodeKey = plan.End.NodeKey
		inst.FinishTime = &now
		inst.UpdateTime = now
		updates := map[string]any{
			"status":           inst.Status,
			"current_node_key": inst.CurrentNodeKey,
			"finish_time":      now,
		}
		changes := []fieldChange{
			fieldChangeOf("status", oldStatus, inst.Status),
			fieldChangeOf("current_node_key", oldNode, inst.CurrentNodeKey),
			fieldChangeOf("finish_time", "", now),
		}
		if err := updateInstanceTx(tx, inst, actor, updates, changes); err != nil {
			return err
		}
		if err := writeInstanceWritebackTx(tx, inst, model.FlowCommentActionApprove); err != nil {
			return err
		}
		if err := notifyFlowMessageTx(tx, actor.UID, inst.ApplicantUID, model.MessageTypeAudit,
			"审批通过", "您的申请已全部审批通过", inst.ID); err != nil {
			return err
		}
		if err := appendLogTx(
			tx, inst.ID, "finish", inst.CurrentNodeKey, actor.UID, "流程审批通过",
		); err != nil {
			return err
		}
		return settleParentSubflowForTerminalChildTx(tx, actor, inst)
	}
	if plan.Approval == nil {
		return ErrFlowNoNextNode
	}
	if _, err := createApprovalTasksTx(tx, actor, inst, plan.Approval, record, 0); err != nil {
		return err
	}
	oldNode := inst.CurrentNodeKey
	inst.CurrentNodeKey = plan.Approval.NodeKey
	inst.UpdateTime = now
	updates := map[string]any{"current_node_key": inst.CurrentNodeKey}
	changes := []fieldChange{fieldChangeOf("current_node_key", oldNode, inst.CurrentNodeKey)}
	return updateInstanceTx(tx, inst, actor, updates, changes)
}

// ReadInstanceSignature checks the instance participant and current node field
// policy using the same redacted record returned by instance detail.
func ReadInstanceSignature(db *gorm.DB, actor Actor, instanceID, signatureID int64) (*model.RecordSignature, error) {
	detail, err := GetInstanceDetail(db, actor, instanceID)
	if err != nil {
		return nil, err
	}
	for _, field := range detail.Fields {
		if field.Type != "signature" {
			continue
		}
		if fmt.Sprint(detail.Record[field.Field]) == fmt.Sprint(signatureID) {
			return entity.ReadSignatureSnapshotForAuthorizedRecord(db, signatureID, detail.Entity.ID, detail.Instance.RecordID, field.ID)
		}
	}
	return nil, entity.ErrNoPermission
}

func instanceParticipantFieldPolicy(base entity.RuntimeFieldPolicy, fields []model.EntityField, instance *model.FlowInstance, tasks []model.FlowTask, nodes []FlowNodeDTO, actor Actor) entity.RuntimeFieldPolicy {
	if actor.IsSuper {
		return base
	}
	keys, historical := map[string]bool{}, map[string]bool{}
	for _, task := range tasks {
		if task.AssigneeUID != actor.UID {
			continue
		}
		historical[task.NodeKey] = true
		if task.IsCurrent && task.Status == model.FlowTaskStatusPending {
			keys[task.NodeKey] = true
		}
	}
	if len(keys) == 0 && actor.UID == instance.ApplicantUID {
		if start, err := FindStartNode(nodes); err == nil {
			keys[start.NodeKey] = true
		}
	}
	if len(keys) == 0 {
		keys = historical
	}
	if len(keys) == 0 {
		return base
	}
	permissionMaps := []map[string]string{}
	for _, node := range nodes {
		if !keys[node.NodeKey] {
			continue
		}
		permissions := nodeFieldPermissionMap(node)
		if len(permissions) == 0 {
			return base
		}
		permissionMaps = append(permissionMaps, permissions)
	}
	if len(permissionMaps) == 0 {
		return base
	}
	policy := entity.RuntimeFieldPolicy{Restricts: true, Access: map[string]string{}}
	for _, field := range fields {
		access := entity.FieldAccessHidden
		if base.CanRead(field.Field) {
			for _, permissions := range permissionMaps {
				if permissions[field.Field] == "H" {
					continue
				}
				access = entity.FieldAccessRead
				if permissions[field.Field] == "E" && base.CanWrite(field.Field) {
					access = entity.FieldAccessEdit
					break
				}
			}
		}
		policy.Access[field.Field] = access
	}
	return policy
}

// CheckInstanceAttachmentAccess permits only files referenced by a visible
// field of the instance's authorized record.
func CheckInstanceAttachmentAccess(db *gorm.DB, actor Actor, instanceID, entityID, recordID, attachmentID int64) error {
	detail, err := GetInstanceDetail(db, actor, instanceID)
	if err != nil {
		return err
	}
	if detail.Entity.ID == entityID && detail.Instance.RecordID == recordID {
		if entity.RecordReferencesAttachment(detail.Fields, detail.Record, attachmentID) {
			return nil
		}
		return entity.ErrNoPermission
	}
	for _, relation := range detail.Relations {
		if !entity.IsMasterDetailRelationType(relation.Type) || relation.TargetEntityID != entityID {
			continue
		}
		child, err := entity.GetEntity(db, entityID)
		if err != nil {
			return err
		}
		row, err := entity.GetRecord(db, child.Entity, child.Fields, child.Relations, recordID, actor.UID, actor.DeptID, actor.IsSuper)
		if err != nil {
			return err
		}
		if fmt.Sprint(row["master_id"]) != fmt.Sprint(detail.Instance.RecordID) {
			return entity.ErrNoPermission
		}
		config, err := entity.MasterDetailSubtableConfigOf(relation)
		if err != nil {
			return err
		}
		visible := []model.EntityField{}
		for _, field := range child.Fields {
			allowed := len(config.Columns) == 0 && !config.ColumnsRestricted
			for _, column := range config.Columns {
				if column.Field == field.Field && column.Permission != entity.MasterDetailColumnHidden {
					allowed = true
				}
			}
			if allowed {
				visible = append(visible, field)
			}
		}
		if entity.RecordReferencesAttachment(visible, row, attachmentID) {
			return nil
		}
	}
	return entity.ErrNoPermission
}
