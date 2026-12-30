package workflow

import (
	"errors"
	"fmt"
	"strings"

	"modelorg-api/internal/model"
	"modelorg-api/internal/service/entity"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// TemplateInput 是模板创建与带修订号的更新请求。
type TemplateInput struct {
	Name       string         `json:"name"`
	Kind       string         `json:"kind"`
	RoleIDs    []int64        `json:"role_ids_json"`
	Revision   int            `json:"revision"`
	Disabled   bool           `json:"disabled"`
	Definition map[string]any `json:"definition_json"`
}

// TemplateDetail 将当前授权与指定版本的独立片段一起返回。
type TemplateDetail struct {
	model.FlowTemplate
	Revisions []int                     `json:"revisions"`
	Version   model.FlowTemplateVersion `json:"version"`
}

func templateReadable(item model.FlowTemplate, uid int64, roles []int64) bool {
	if item.CreateUID == uid {
		return true
	}
	if item.Disabled {
		return false
	}
	for _, granted := range item.RoleIDsJSON {
		for _, role := range roles {
			if role == granted {
				return true
			}
		}
	}
	return false
}

func templateRoles(db *gorm.DB, uid int64) ([]int64, error) {
	ids, err := entity.UserRoleIDs(db, uid)
	if err != nil || len(ids) == 0 {
		return nil, err
	}
	var active []int64
	err = db.Model(&model.Role{}).Where("id IN ? AND status = ?", ids, 1).Pluck("id", &active).Error
	return active, err
}

// ListTemplates 仅列出自己的模板和已授权的启用模板。
func ListTemplates(db *gorm.DB, actor Actor) ([]model.FlowTemplate, error) {
	roles, err := templateRoles(db, actor.UID)
	if err != nil {
		return nil, err
	}
	var items []model.FlowTemplate
	if err := db.Where("create_uid = ? OR disabled = ?", actor.UID, false).Order("update_time DESC, id DESC").Find(&items).Error; err != nil {
		return nil, err
	}
	visible := make([]model.FlowTemplate, 0, len(items))
	for _, item := range items {
		if templateReadable(item, actor.UID, roles) {
			visible = append(visible, item)
		}
	}
	return visible, nil
}

// GetTemplate 按当前授权查看指定历史版本，0 表示最新版。
func GetTemplate(db *gorm.DB, actor Actor, id int64, revision int) (*TemplateDetail, error) {
	var item model.FlowTemplate
	if err := db.First(&item, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrDefinitionNotFound
		}
		return nil, err
	}
	roles, err := templateRoles(db, actor.UID)
	if err != nil {
		return nil, err
	}
	if !templateReadable(item, actor.UID, roles) {
		return nil, ErrNoPermission
	}
	if revision == 0 {
		revision = item.Revision
	}
	var version model.FlowTemplateVersion
	if err := db.Where("template_id = ? AND revision = ?", id, revision).First(&version).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrDefinitionVersionNotFound
		}
		return nil, err
	}
	var revisions []int
	if err := db.Model(&model.FlowTemplateVersion{}).
		Where("template_id = ? AND revision <= ?", id, item.Revision).
		Order("revision DESC").Pluck("revision", &revisions).Error; err != nil {
		return nil, err
	}
	return &TemplateDetail{FlowTemplate: item, Version: version, Revisions: revisions}, nil
}

func validateTemplateFragment(kind string, definition map[string]any) error {
	switch kind {
	case "fields", "layout", "nodes", "branch":
	default:
		return errors.New("不支持的模板类型")
	}
	items, ok := asSlice(definition["items"])
	if !ok || len(items) == 0 || len(items) > 500 || len(definition) != 1 {
		return errors.New("模板必须仅包含 1 到 500 个设计项")
	}
	seen := map[string]bool{}
	hasBranch := false
	fields := map[string]bool{}
	for _, raw := range items {
		item, ok := asMap(raw)
		if !ok {
			return errors.New("模板项必须为设计对象")
		}
		key := "field"
		if kind == "nodes" || kind == "branch" {
			key = "nodeId"
		}
		name := firstString(item, key)
		if name == "" || seen[name] {
			return fmt.Errorf("模板项标识为空或重复：%s", name)
		}
		seen[name] = true
		if key == "nodeId" {
			nodeType, err := normalizeNodeTypeValue(firstNonNil(item["nodeType"], item["type"]))
			if err != nil {
				return err
			}
			switch nodeType {
			case FlowNodeTypeNumCondition:
				hasBranch = true
			case FlowNodeTypeNumApproval, FlowNodeTypeNumHandle, FlowNodeTypeNumCC:
			default:
				return errors.New("模板只支持审批、抄送及条件节点")
			}
			item["type"] = nodeTypeStringFromNum(nodeType)
			item["nodeType"] = nodeType
			if item["nodeTo"] == nil {
				item["nodeTo"] = []any{}
			} else if _, ok := asSlice(item["nodeTo"]); !ok {
				return errors.New("模板节点出线应为数组")
			}
			if item["nodeProperty"] == nil {
				item["nodeProperty"] = map[string]any{}
			}
			if _, ok := asMap(item["nodeProperty"]); !ok {
				return errors.New("缺少模板节点属性")
			}
			continue
		}
		for property := range item {
			switch property {
			case "field", "fields", "layout", "rules", "formulas":
			default:
				return fmt.Errorf("不支持的模板属性 %s", property)
			}
		}
		if kind == "layout" {
			if _, ok := asMap(item["layout"]); !ok {
				return errors.New("缺少布局片段")
			}
		}
		for _, property := range []string{"fields", "rules", "formulas"} {
			if _, ok := asSlice(item[property]); !ok {
				return fmt.Errorf("缺少模板数组 %s", property)
			}
		}
		list, _ := asSlice(item["fields"])
		if len(list) == 0 && kind == "fields" {
			return errors.New("字段组不能为空")
		}
		if err := validateTemplateFields(list, fields); err != nil {
			return err
		}
	}
	if kind == "branch" && !hasBranch {
		return errors.New("分支模板需要条件节点")
	}
	return validateTemplateMetadata(definition)
}

func validateTemplateFields(list []any, seen map[string]bool) error {
	for _, raw := range list {
		field, ok := asMap(raw)
		name := firstString(field, "field")
		if !ok || name == "" || seen[name] {
			return errors.New("字段标识为空或重复")
		}
		seen[name] = true
		if _, exists := field["value"]; exists {
			return errors.New("模板字段不能携带实例值")
		}
		if children, ok := asSlice(field["children"]); ok {
			if err := validateTemplateFields(children, seen); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateTemplateMetadata(value any) error {
	if object, ok := asMap(value); ok {
		for key, child := range object {
			switch key {
			case "record_id", "instance_id", "sample", "sample_data", "records", "rows", "columns_restricted":
				return fmt.Errorf("模板不能携带运行数据 %s", key)
			}
			if err := validateTemplateMetadata(child); err != nil {
				return err
			}
		}
	} else if list, ok := asSlice(value); ok {
		for _, child := range list {
			if err := validateTemplateMetadata(child); err != nil {
				return err
			}
		}
	}
	return nil
}

// SaveTemplate 锁定目录并追加不可变版本，旧引用不会随模板更新。
func SaveTemplate(db *gorm.DB, actor Actor, id int64, in TemplateInput) (*model.FlowTemplate, error) {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len([]rune(in.Name)) > 128 {
		return nil, errors.New("模板名称应为 1 到 128 个字符")
	}
	if err := validateTemplateFragment(in.Kind, in.Definition); err != nil {
		return nil, err
	}
	if in.RoleIDs == nil {
		in.RoleIDs = []int64{}
	}
	var item model.FlowTemplate
	err := db.Transaction(func(tx *gorm.DB) error {
		if len(in.RoleIDs) > 0 {
			var count int64
			if err := tx.Model(&model.Role{}).Where("id IN ? AND status = ?", in.RoleIDs, 1).Count(&count).Error; err != nil {
				return err
			}
			if count != int64(len(in.RoleIDs)) {
				return errors.New("授权角色重复、停用或不存在")
			}
		}
		if id > 0 {
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&item, id).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrDefinitionNotFound
				}
				return err
			}
			if item.CreateUID != actor.UID {
				return ErrNoPermission
			}
			if item.Revision != in.Revision {
				return ErrStateConflict
			}
			if item.Kind != in.Kind {
				return errors.New("模板类型不可修改")
			}
		}
		old := item
		item.Name, item.Kind, item.RoleIDsJSON = in.Name, in.Kind, in.RoleIDs
		item.Disabled, item.CreateUID = in.Disabled, actor.UID
		item.Revision++
		if err := tx.Save(&item).Error; err != nil {
			return err
		}
		version := model.FlowTemplateVersion{TemplateID: item.ID, Revision: item.Revision, DefinitionJSON: in.Definition, CreateUID: actor.UID}
		if err := tx.Create(&version).Error; err != nil {
			return err
		}
		if err := auditAddTx(tx, version.TableName(), version.ID, actor.UID, "definition_json", valueText(in.Definition)); err != nil {
			return err
		}
		return auditUpdateTx(tx, item.TableName(), item.ID, actor.UID, []fieldChange{
			fieldChangeOf("name", old.Name, item.Name), fieldChangeOf("kind", old.Kind, item.Kind),
			fieldChangeOf("revision", old.Revision, item.Revision), fieldChangeOf("disabled", old.Disabled, item.Disabled),
			fieldChangeOf("role_ids_json", old.RoleIDsJSON, item.RoleIDsJSON),
		})
	})
	if err != nil {
		return nil, err
	}
	return &item, nil
}

// CopyTemplate 将可见版本复制为个人模板，不转移原授权。
func CopyTemplate(db *gorm.DB, actor Actor, id int64, revision int, name string) (*model.FlowTemplate, error) {
	detail, err := GetTemplate(db, actor, id, revision)
	if err != nil {
		return nil, err
	}
	return SaveTemplate(db, actor, 0, TemplateInput{Name: name, Kind: detail.Kind, Definition: detail.Version.DefinitionJSON})
}
