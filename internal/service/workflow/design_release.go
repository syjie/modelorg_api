package workflow

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"

	"modelorg-api/internal/design"
	"modelorg-api/internal/model"
	"modelorg-api/internal/service/entity"

	"gorm.io/gorm"
)

// DraftReleaseInput 将发布绑定到已核对的草稿、依赖与请求标识。
type DraftReleaseInput struct {
	DraftRevision
	Fingerprint string `json:"fingerprint"`
	RequestID   string `json:"request_id"`
}

// DraftReleasePlan 描述发布影响，不执行设计写入或结构变更。
type DraftReleasePlan struct {
	DraftRevision
	Fingerprint          string             `json:"fingerprint"`
	Validation           design.Result      `json:"validation"`
	Changes              []FlowDesignDiff   `json:"changes"`
	Additions            []string           `json:"additions"`
	Retained             []string           `json:"retained"`
	Blockers             []string           `json:"blockers"`
	Consumers            []string           `json:"consumers"`
	PermissionExpansions []string           `json:"permission_expansions"`
	EntityPlan           *entity.DesignPlan `json:"entity_plan,omitempty"`
	Running              int64              `json:"running"`
	newFields            []entity.FieldSyncSpec
}

func draftPlanTx(tx *gorm.DB, actor Actor, def *model.FlowDefinition, draft *model.FlowDesignDraft) (*DraftReleasePlan, error) {
	if err := entity.LockEntityDesign(tx, def.EntityID); err != nil {
		return nil, err
	}
	detail, err := entity.GetEntity(tx, def.EntityID)
	if err != nil {
		return nil, err
	}
	input, err := draftInput(draft.DesignJSON)
	if err != nil {
		return nil, err
	}
	validation, err := ValidateFlowDesign(tx, actor, def.ID, DesignCheckInput{SaveDefinitionDesignInput: input})
	if err != nil {
		return nil, err
	}
	base, _, err := versionDesign(tx, def.ID, draft.BaseVersionID)
	if err != nil {
		return nil, err
	}
	plan := DraftReleasePlan{
		DraftRevision: DraftRevision{draft.BaseVersionID, draft.Revision},
		Changes:       compareFlowMetadata(base, draft.DesignJSON), Validation: validation,
		Additions: []string{}, Retained: []string{}, Blockers: []string{}, Consumers: []string{},
	}
	if err := tx.Model(&model.FlowInstance{}).Where("flow_id = ? AND status IN ?", def.ID,
		[]int{model.FlowInstanceStatusRunning, model.FlowInstanceStatusDraft, model.FlowInstanceStatusRejected}).
		Count(&plan.Running).Error; err != nil {
		return nil, err
	}
	var consumers []model.FlowDefinition
	if err := tx.Select("id", "version", "name", "published_version_id").
		Where("entity_id = ? AND status = ? AND id <> ?", def.EntityID, model.FlowStatusPublished, def.ID).
		Order("id").Find(&consumers).Error; err != nil {
		return nil, err
	}
	for _, consumer := range consumers {
		plan.Consumers = append(plan.Consumers, fmt.Sprintf("%s v%d", consumer.Name, consumer.Version))
	}
	if detail.Entity.Status != model.EntityStatusPublished {
		plan.Blockers = append(plan.Blockers, "绑定实体未发布")
	}
	if input.Type != nil && *input.Type != def.Type && plan.Running != 0 {
		plan.Blockers = append(plan.Blockers, "存在在途实例，不能切换流程类型")
	}
	fields := make(map[string]model.EntityField)
	for _, field := range detail.Fields {
		fields[field.Field] = field
	}
	specs, _, err := buildFormFieldSpecsForEntity(tx, def.EntityID, input.FormJSON)
	if err != nil {
		return nil, err
	}
	bound := make(map[string]bool)
	previous, err := draftInput(base)
	if err != nil {
		return nil, err
	}
	plan.PermissionExpansions = permissionExpansions(previous.FlowJSON, input.FlowJSON, specs)
	var existing []entity.FieldSyncSpec
	entityDraft, err := entity.GetDesignDraft(tx, def.EntityID)
	if err != nil {
		return nil, err
	}
	managedPrivate := def.FormMode == model.FlowFormModeSelf && entityDraft != nil && entityDraft.Source == entity.FlowPrivateDraftSource
	if managedPrivate {
		plan.EntityPlan, err = entity.PreviewDesignDraft(tx, def.EntityID, entityDraft.Revision)
		if err != nil {
			return nil, err
		}
		for _, change := range plan.EntityPlan.Changes {
			if change.Blocked {
				plan.Blockers = append(plan.Blockers, change.Message)
			}
		}
		if !plan.EntityPlan.Validation.Valid {
			for _, issue := range plan.EntityPlan.Validation.Issues {
				if issue.Severity == design.SeverityError {
					plan.Blockers = append(plan.Blockers, issue.Message)
				}
			}
		}
	}
	for _, spec := range entitySyncSpecs(specs) {
		bound[spec.Field] = true
		if _, found := fields[spec.Field]; found {
			existing = append(existing, spec)
			continue
		}
		if managedPrivate {
			plan.Additions = append(plan.Additions, spec.Field)
			continue
		}
		if def.FormMode != model.FlowFormModeSelf || detail.Entity.PublishedVersionID != nil || spec.Type == "signature" {
			plan.Blockers = append(plan.Blockers, spec.Field+" 请先在实体设计草稿中发布兼容列")
			continue
		}
		plan.newFields = append(plan.newFields, spec)
		plan.Additions = append(plan.Additions, spec.Field)
	}
	if err := entity.ValidateFlowBindings(tx, def.EntityID, existing); err != nil {
		plan.Blockers = append(plan.Blockers, err.Error())
	}
	oldSpecs, _, err := buildFormFieldSpecsForEntity(tx, def.EntityID, base["form_json"])
	if err != nil {
		return nil, err
	}
	for _, old := range entitySyncSpecs(oldSpecs) {
		if !bound[old.Field] {
			plan.Retained = append(plan.Retained, old.Field)
		}
	}
	var policies []model.EntityFieldAcl
	if err := tx.Where("entity_id = ?", def.EntityID).Order("id").Find(&policies).Error; err != nil {
		return nil, err
	}
	raw, err := json.Marshal([]any{def.ID, def.Version, def.Status, draft.DesignJSON, detail, consumers, policies, plan})
	if err != nil {
		return nil, err
	}
	plan.Fingerprint = fmt.Sprintf("%x", sha256.Sum256(raw))
	return &plan, nil
}

func permissionExpansions(before, after JSONList, specs []FormFieldSpec) []string {
	prior := make(map[string]map[string]string)
	for _, node := range before {
		prior[flowNodeIDOf(node)] = nodeFieldPermissionMap(FlowNodeDTO{NodePropertyJSON: flowNodePropertyOf(node)})
	}
	resolve := func(perms map[string]string, field string) string {
		if len(perms) == 0 {
			return "E"
		}
		if value := perms[field]; value != "" {
			return value
		}
		return "R"
	}
	rank := map[string]int{"H": 0, "R": 1, "E": 2}
	expanded := []string{}
	for _, node := range after {
		id := flowNodeIDOf(node)
		old, found := prior[id]
		if !found {
			continue
		}
		current := nodeFieldPermissionMap(FlowNodeDTO{NodePropertyJSON: flowNodePropertyOf(node)})
		for _, spec := range specs {
			from, to := resolve(old, spec.Field), resolve(current, spec.Field)
			if rank[to] > rank[from] {
				expanded = append(expanded, fmt.Sprintf("%s · %s (%s → %s)", id, spec.Field, from, to))
			}
		}
	}
	return expanded
}

// PreviewFlowDraft 检查当前修订并计算依赖指纹。
func PreviewFlowDraft(db *gorm.DB, actor Actor, id int64, revision DraftRevision) (*DraftReleasePlan, error) {
	var plan *DraftReleasePlan
	err := flowDraftTx(db, actor, id, &revision, func(tx *gorm.DB, def *model.FlowDefinition, draft *model.FlowDesignDraft) error {
		var err error
		plan, err = draftPlanTx(tx, actor, def, draft)
		return err
	})
	return plan, err
}

// PublishFlowDraft 原子切换线上设计，重放相同请求时返回原发布记录。
func PublishFlowDraft(db *gorm.DB, actor Actor, id int64, input DraftReleaseInput) (*model.FlowDesignRelease, error) {
	if strings.TrimSpace(input.RequestID) == "" || len(input.RequestID) > 128 || input.Fingerprint == "" {
		return nil, fmt.Errorf("发布需要请求标识和预演指纹")
	}
	var release model.FlowDesignRelease
	err := flowDraftTx(db, actor, id, nil, func(tx *gorm.DB, def *model.FlowDefinition, draft *model.FlowDesignDraft) error {
		if err := tx.Where("flow_id = ? AND request_id = ?", id, input.RequestID).Limit(1).Find(&release).Error; err != nil {
			return err
		}
		if release.ID != 0 {
			if release.CreateUID != actor.UID || release.Fingerprint != input.Fingerprint ||
				release.Revision != input.Revision || release.BaseVersionID != input.BaseVersionID {
				return entity.ErrVersionConflict
			}
			return nil
		}
		if draft.FlowID == 0 || draft.Revision != input.Revision || draft.BaseVersionID != input.BaseVersionID ||
			def.PublishedVersionID == nil || *def.PublishedVersionID != input.BaseVersionID {
			return entity.ErrVersionConflict
		}
		plan, err := draftPlanTx(tx, actor, def, draft)
		if err != nil {
			return err
		}
		if plan.Fingerprint != input.Fingerprint {
			return fmt.Errorf("%w：发布依赖已变化，请重新预演", entity.ErrVersionConflict)
		}
		if len(plan.Blockers) > 0 {
			return fmt.Errorf("%w：%s", entity.ErrValidateFailed, strings.Join(plan.Blockers, "；"))
		}
		if !plan.Validation.Valid {
			return flowDesignPublishError(plan.Validation)
		}
		for _, field := range plan.newFields {
			_, err := entity.AddField(tx, tx, actor.UID, def.EntityID, entity.FieldInput{
				Field: field.Field, Type: field.Type, Label: field.Label, Sort: field.Sort,
				PropsJSON: field.PropsJSON, OptionsJSON: field.OptionsJSON,
				DefaultSource: field.DefaultSource, Relation: field.Relation,
			})
			if err != nil {
				return err
			}
		}
		payload, err := draftInput(draft.DesignJSON)
		if err != nil {
			return err
		}
		var published *PublishResult
		publish := func(inner *gorm.DB) error {
			if _, err := saveDefinitionDesign(inner, actor, id, payload, draftReleaseSource, 0); err != nil {
				return err
			}
			var err error
			published, err = publishDefinition(inner, actor, id, true)
			return err
		}
		if plan.EntityPlan != nil {
			if _, err := entity.PublishWithOwner(tx, def.EntityID, actor.UID, plan.EntityPlan.Revision, plan.EntityPlan.Fingerprint, def.ID, publish); err != nil {
				return err
			}
		} else if err := publish(tx); err != nil {
			return err
		}
		current, err := loadDefinitionByID(tx, id)
		if err != nil {
			return err
		}
		release = model.FlowDesignRelease{
			FlowID: id, RequestID: input.RequestID, BaseVersionID: draft.BaseVersionID,
			Revision: draft.Revision, Fingerprint: plan.Fingerprint, VersionID: *current.PublishedVersionID,
			Version: published.Version, CreateUID: actor.UID,
		}
		if err := tx.Create(&release).Error; err != nil {
			return err
		}
		if err := tx.Delete(draft).Error; err != nil {
			return err
		}
		return auditAddTx(tx, release.TableName(), release.ID, actor.UID, "version_id", valueText(release.VersionID))
	})
	if err != nil {
		return nil, err
	}
	return &release, nil
}
