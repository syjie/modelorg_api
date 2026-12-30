package entity

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"
	"modelorg-api/internal/design"
	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/jsoncodec"
)

func guardLiveWriterChange(tx *gorm.DB, entityID int64) error {
	var count int64
	if err := unfinishedInstances(tx, entityID).Count(&count).Error; err != nil {
		return err
	}
	if count == 0 {
		if err := tx.Model(&model.FlowDefinition{}).Where("entity_id = ? AND status = ?", entityID, model.FlowStatusPublished).Count(&count).Error; err != nil {
			return err
		}
	}
	if count > 0 {
		return fmt.Errorf("%w：已有流程或未结束实例依赖当前计算方式或实体规则，请先迁移引用", ErrValidateFailed)
	}
	return nil
}

func fieldWriterChanged(old, next model.EntityField) bool {
	return formulaMetadataSignature(old.FormulaJSON) != formulaMetadataSignature(next.FormulaJSON) ||
		!sameJSONValue(old.PropsJSON["aggregate"], next.PropsJSON["aggregate"])
}

// DesignChange 描述单项设计调整和现有数据影响。
type DesignChange struct {
	Kind          string                     `json:"kind"`
	Field         string                     `json:"field,omitempty"`
	Message       string                     `json:"message"`
	Blocked       bool                       `json:"blocked"`
	Impact        *ConstraintTighteningCheck `json:"impact,omitempty"`
	ModifiedUID   int64                      `json:"modified_uid"`
	ModifiedAt    time.Time                  `json:"modified_at"`
	Source        string                     `json:"source"`
	PublishResult string                     `json:"publish_result"`
}

// DesignConsumer 记录引用实体的流程版本。
type DesignConsumer struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Version int    `json:"version"`
	Status  int    `json:"status"`
}

// DesignPlan 将变更与本次检查的版本和依赖绑定。
type DesignPlan struct {
	Source        string            `json:"source"`
	OwnerFlowID   int64             `json:"owner_flow_id"`
	Running       int64             `json:"running"`
	Consumers     []DesignConsumer  `json:"consumers"`
	Revision      int64             `json:"revision"`
	BaseVersionID int64             `json:"base_version_id"`
	Fingerprint   string            `json:"fingerprint"`
	Rows          int64             `json:"rows"`
	Changes       []DesignChange    `json:"changes"`
	References    []EntityReference `json:"references"`
	DDL           []string          `json:"ddl"`
	Validation    design.Result     `json:"validation"`
	Allowed       bool              `json:"allowed"`
}

func decodeDesignSnapshot(metadata model.JSONObject) (*DesignSnapshot, error) {
	raw, err := json.Marshal(metadata)
	if err != nil {
		return nil, err
	}
	var snapshot DesignSnapshot
	if err := jsoncodec.Unmarshal(raw, &snapshot); err != nil {
		return nil, err
	}
	if snapshot.Entity == nil {
		return nil, errors.New("草稿缺少实体信息")
	}
	return &snapshot, nil
}

func designRequired(field model.EntityField) bool {
	return ruleBool(field.ValidateJSON, "required") || ruleBool(field.ValidateJSON, "require")
}

func (plan *DesignPlan) add(kind, field, reason string, blocked bool) {
	plan.Changes = append(plan.Changes, DesignChange{Kind: kind, Field: field, Message: reason, Blocked: blocked})
	if blocked {
		plan.Allowed = false
	}
}

func lockDesignDependencies(tx *gorm.DB, id int64) error {
	draft, err := GetDesignDraft(tx, id)
	if err != nil {
		return err
	}
	if draft == nil {
		return errors.New("草稿不存在")
	}
	next, err := decodeDesignSnapshot(draft.DesignJSON)
	if err != nil {
		return err
	}
	ids := []int64{id}
	for _, r := range next.Relations {
		if r.TargetEntityID > 0 {
			ids = append(ids, r.TargetEntityID)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for i, key := range ids {
		if i > 0 && ids[i-1] == key {
			continue
		}
		if err := LockEntityDesign(tx, key); err != nil {
			return err
		}
	}
	current, err := GetDesignDraft(tx, id)
	if err != nil {
		return err
	}
	if current == nil {
		return ErrVersionConflict
	}
	if current.Revision != draft.Revision {
		return &DraftConflict{Current: *current}
	}
	return nil
}

// PreviewDesignDraft 在设计锁内生成发布计划，不写元数据或执行 DDL。
func PreviewDesignDraft(db *gorm.DB, id, expected int64) (*DesignPlan, error) {
	var plan *DesignPlan
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := lockDesignDependencies(tx, id); err != nil {
			return err
		}
		result, _, err := prepareDesignPlan(tx, id, expected)
		plan = result
		return err
	})
	return plan, err
}

func prepareDesignPlan(tx *gorm.DB, id, expected int64) (*DesignPlan, *DesignSnapshot, error) {
	draft, err := GetDesignDraft(tx, id)
	if err != nil {
		return nil, nil, err
	}
	if draft == nil {
		return nil, nil, errors.New("草稿不存在")
	}
	if draft.Revision != expected {
		return nil, nil, &DraftConflict{Current: *draft}
	}
	live, err := currentDesignSnapshot(tx, id)
	if err != nil {
		return nil, nil, err
	}
	next, err := decodeDesignSnapshot(draft.DesignJSON)
	if err != nil {
		return nil, nil, err
	}
	if live.Entity.PublishedVersionID == nil || *live.Entity.PublishedVersionID != draft.BaseVersionID || next.Entity.ID != id || live.Entity.APIName != next.Entity.APIName {
		return nil, nil, ErrVersionConflict
	}
	validation, err := ValidateEntityDesign(tx, id, &EntityDesignCandidate{Entity: next.Entity, Fields: &next.Fields, Relations: &next.Relations, Layouts: &next.Layouts, ACLs: &next.Acls, FieldPermissions: &next.FieldACLs, Rules: &next.Rules})
	if err != nil {
		return nil, nil, err
	}
	refs, err := CollectEntityReferences(tx, id, "")
	if err != nil {
		return nil, nil, err
	}
	plan := &DesignPlan{Revision: expected, BaseVersionID: draft.BaseVersionID, References: refs.References, Validation: validation, Allowed: validation.Valid, Changes: []DesignChange{}, DDL: []string{}}
	plan.Source = draft.Source
	if err := tx.Table(EntityTableName(live.Entity.APIName)).Where("is_deleted = 0").Count(&plan.Rows).Error; err != nil {
		return nil, nil, err
	}
	if live.Entity.Name != next.Entity.Name || live.Entity.TitleField != next.Entity.TitleField || live.Entity.Remark != next.Entity.Remark || !sameJSONValue(live.Entity.LabelsJSON, next.Entity.LabelsJSON) || !sameJSONValue(live.Layouts, next.Layouts) {
		plan.add("display", "", "基础信息、标题或布局调整", false)
	}
	if live.Entity.AclMode != next.Entity.AclMode || live.Entity.FieldAclEnabled != next.Entity.FieldAclEnabled || !sameJSONValue(live.Entity.AclUIDJSON, next.Entity.AclUIDJSON) || !sameJSONValue(live.Acls, next.Acls) || !sameJSONValue(live.FieldACLs, next.FieldACLs) {
		plan.add("permission", "", "角色、数据范围或字段权限变更", false)
	}
	if (len(live.Rules) != 0 || len(next.Rules) != 0) && !sameJSONValue(live.Rules, next.Rules) {
		plan.add("rules", "", "实体联动规则变更", false)
	}
	if !sameJSONValue(live.Relations, next.Relations) {
		plan.add("relation", "", "关系配置变更", false)
	}
	if !sameJSONValue(live.UniqueRules, next.UniqueRules) {
		plan.add("constraint", "", "唯一约束需单独检查旧数据", true)
	}
	byID := map[int64]model.EntityField{}
	for _, field := range live.Fields {
		byID[field.ID] = field
	}
	seen := map[int64]bool{}
	for _, field := range next.Fields {
		old, exists := byID[field.ID]
		if seen[field.ID] || field.EntityID != id || field.ID == 0 || (!exists && (field.ID > 0 || field.IsSystem)) || field.Status < 0 || field.Status > 1 {
			plan.add("incompatible", field.Field, "字段归属、标识或状态无效", true)
			continue
		}
		seen[field.ID] = true
		if !exists {
			if field.Status == 0 {
				continue
			}
			if err := IsValidFieldName(field.Field); err != nil {
				plan.add("incompatible", field.Field, err.Error(), true)
				continue
			}
			stmts, err := buildFieldDDL(live.Entity, &field)
			if err != nil {
				plan.add("incompatible", field.Field, err.Error(), true)
				continue
			}
			plan.DDL = append(plan.DDL, stmts...)
			plan.add("add", field.Field, "新增兼容字段，保留所有旧列", false)
			if designRequired(field) && plan.Rows > 0 {
				plan.add("constraint", field.Field, "新增必填约束前须完成旧值回填", true)
			}
			continue
		}
		if old.Field != field.Field || old.Type != field.Type || old.IsSystem != field.IsSystem || propsBool(old.PropsJSON, "multiple") != propsBool(field.PropsJSON, "multiple") || ColumnSignature(&old) != ColumnSignature(&field) {
			plan.add("incompatible", old.Field, "禁止原地改名、改型或更改列签名，请新增列、映射回填并核对，再切换引用和停用旧列", true)
			continue
		}
		if old.Status != field.Status {
			if field.Status == 0 {
				plan.add("disable", field.Field, "停用字段，保留物理列", refs.Blocking[field.Field] || old.IsSystem)
			} else {
				plan.add("enable", field.Field, "重新启用已有字段", false)
			}
		}
		if old.Label != field.Label || old.Sort != field.Sort || old.DefaultSource != field.DefaultSource || !sameJSONValue(old.PropsJSON, field.PropsJSON) {
			plan.add("display", field.Field, "显示名称、顺序、默认值或属性调整", false)
		}
		if fieldWriterChanged(old, field) {
			plan.add("formula", field.Field, "计算公式变更，历史行不自动回填", false)
		}
		if !sameJSONValue(old.ValidateJSON, field.ValidateJSON) || !sameJSONValue(old.OptionsJSON, field.OptionsJSON) {
			impact, err := CheckFieldConstraintTightening(tx, live.Entity, live.Fields, old.ID, ConstraintCandidate{ValidateJSON: field.ValidateJSON, OptionsJSON: field.OptionsJSON, PropsJSON: field.PropsJSON})
			if err != nil {
				return nil, nil, err
			}
			impact.Samples = nil
			blocked := impact.InvalidOptionCount+impact.PrecisionIncompatibleCount+impact.OverLengthCount > 0 || (designRequired(field) && impact.NullCount > 0)
			plan.add("constraint", field.Field, "校验或选项变化，检查历史数据", blocked)
			plan.Changes[len(plan.Changes)-1].Impact = impact
		}
	}
	for _, field := range live.Fields {
		if !seen[field.ID] {
			plan.add("incompatible", field.Field, "禁止删除已有字段，请显式停用", true)
		}
	}
	sort.SliceStable(plan.References, func(left, right int) bool {
		return valueForDesignOrder(plan.References[left]) < valueForDesignOrder(plan.References[right])
	})
	var consumers []model.FlowDefinition
	if err := tx.Select("id", "name", "version", "status", "update_time", "form_mode").Where("entity_id = ?", id).Order("id").Find(&consumers).Error; err != nil {
		return nil, nil, err
	}
	if err := unfinishedInstances(tx, id).Count(&plan.Running).Error; err != nil {
		return nil, nil, err
	}
	shared := false
	for _, flow := range consumers {
		if flow.FormMode == model.FlowFormModeSelf {
			if plan.OwnerFlowID != 0 || flow.Status != model.FlowStatusPublished {
				plan.add("incompatible", "", "私有实体需要唯一且在线的所属流程联合发布", true)
			}
			plan.OwnerFlowID = flow.ID
		} else if flow.Status == model.FlowStatusPublished {
			shared = true
		}
		plan.Consumers = append(plan.Consumers, DesignConsumer{ID: flow.ID, Name: flow.Name, Version: flow.Version, Status: flow.Status})
	}
	if shared || plan.Running > 0 || plan.OwnerFlowID != 0 {
		for index := range plan.Changes {
			change := &plan.Changes[index]
			if change.Kind == "rules" && ruleBehaviorChanged(live.Rules, next.Rules) {
				change.Blocked = true
				change.Message = "已有流程或未结束实例依赖当前实体规则，请先迁移引用"
				plan.Allowed = false
			}
			if change.Kind == "formula" {
				change.Blocked = true
				change.Message = "已有流程依赖原字段计算方式，请先新增计算列并迁移引用"
				plan.Allowed = false
			}
		}
		for _, field := range next.Fields {
			old, exists := byID[field.ID]
			if field.Status == 0 {
				continue
			}
			if (!exists && designRequired(field)) || (exists && (!sameJSONValue(old.ValidateJSON, field.ValidateJSON) || !sameJSONValue(old.OptionsJSON, field.OptionsJSON))) {
				plan.add("constraint", field.Field, "已发布流程或在途实例依赖原约束，请保留兼容列并先升级引用", true)
			}
		}
	}
	targets := map[int64]*EntityDetail{}
	for _, r := range next.Relations {
		if r.TargetEntityID <= 0 || targets[r.TargetEntityID] != nil {
			continue
		}
		target, err := GetEntity(tx, r.TargetEntityID)
		if err != nil {
			return nil, nil, err
		}
		targets[r.TargetEntityID] = target
	}
	properties := compareDesignSnapshots(live, next)
	for index := range plan.Changes {
		change := &plan.Changes[index]
		var latest designEdit
		for _, property := range properties {
			if edit, ok := next.Edits[property.Key]; ok && edit.At.After(latest.At) && change.includes(property) {
				latest = edit
			}
		}
		if latest.UID == 0 {
			latest = designEdit{UID: draft.UpdateUID, At: draft.UpdateTime, Source: draft.Source}
		}
		change.ModifiedUID, change.ModifiedAt, change.Source = latest.UID, latest.At, latest.Source
		change.PublishResult = "draft"
	}
	payload, err := json.Marshal([]any{draft, live, plan, consumers, targets})
	if err != nil {
		return nil, nil, err
	}
	plan.Fingerprint = fmt.Sprintf("%x", sha256.Sum256(payload))
	return plan, next, nil
}

func (change DesignChange) includes(property DesignCompareItem) bool {
	if change.Field != "" {
		suffix, found := strings.CutPrefix(property.Key, "fields."+change.Field+".")
		if !found {
			return false
		}
		switch change.Kind {
		case "formula":
			return suffix == "formula_json"
		case "constraint":
			return suffix == "validate_json" || suffix == "options_json"
		case "enable", "disable":
			return suffix == "status"
		case "display":
			return suffix == "label" || suffix == "sort" || suffix == "props_json" || suffix == "default_source"
		}
		return true
	}
	permission := property.Category == "permission" || property.Category == "field_permission" ||
		strings.HasPrefix(property.Key, "settings.acl") || property.Key == "settings.field_acl_enabled"
	switch change.Kind {
	case "permission":
		return permission
	case "display":
		return !permission && (property.Category == "settings" || property.Category == "layout")
	case "rules":
		return property.Category == "rule"
	}
	return change.Kind == property.Category
}

func valueForDesignOrder(ref EntityReference) string {
	return fmt.Sprintf("%s/%d/%s/%s", ref.Source, ref.SourceID, ref.Field, ref.Path)
}
