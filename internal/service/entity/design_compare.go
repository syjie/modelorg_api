package entity

import (
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"gorm.io/gorm"
	"modelorg-api/internal/model"
)

// DesignVersionRef 描述参与比较的版本或共享草稿及其修改信息。
type DesignVersionRef struct {
	Kind          string    `json:"kind"`
	VersionID     int64     `json:"version_id,omitempty"`
	VersionNo     int       `json:"version_no,omitempty"`
	Revision      int64     `json:"revision,omitempty"`
	ModifiedUID   int64     `json:"modified_uid"`
	ModifiedAt    time.Time `json:"modified_at"`
	Source        string    `json:"source"`
	PublishResult string    `json:"publish_result"`
}

// DesignCompareItem 是稳定标识下的一项设计差异及右侧版本的修改信息。
type DesignCompareItem struct {
	Category      string    `json:"category"`
	Key           string    `json:"key"`
	Label         string    `json:"label"`
	Before        any       `json:"before"`
	After         any       `json:"after"`
	ModifiedUID   int64     `json:"modified_uid"`
	ModifiedAt    time.Time `json:"modified_at"`
	Source        string    `json:"source"`
	PublishResult string    `json:"publish_result"`
}

// DesignComparison 返回任意两个版本或草稿之间的逐项比较。
type DesignComparison struct {
	Left  DesignVersionRef    `json:"left"`
	Right DesignVersionRef    `json:"right"`
	Items []DesignCompareItem `json:"items"`
}

func designPublishResult(source string, published bool) string {
	if !published {
		return "draft"
	}
	if source == "baseline" || source == "online" {
		return "baseline"
	}
	return "published"
}

// CompareDesignVersions 只读比较两个已存储版本；versionID 为 0 时读取当前共享草稿。
func CompareDesignVersions(db *gorm.DB, entityID, leftVersionID, rightVersionID int64) (*DesignComparison, error) {
	left, leftSnapshot, err := loadDesignComparisonSide(db, entityID, leftVersionID)
	if err != nil {
		return nil, err
	}
	right, rightSnapshot, err := loadDesignComparisonSide(db, entityID, rightVersionID)
	if err != nil {
		return nil, err
	}
	items := compareDesignSnapshots(leftSnapshot, rightSnapshot)
	for index := range items {
		items[index].ModifiedUID = right.ModifiedUID
		items[index].ModifiedAt = right.ModifiedAt
		items[index].Source = right.Source
		if edit, ok := rightSnapshot.Edits[items[index].Key]; ok {
			items[index].ModifiedUID = edit.UID
			items[index].ModifiedAt = edit.At
			items[index].Source = edit.Source
		}
		items[index].PublishResult = right.PublishResult
	}
	return &DesignComparison{Left: left, Right: right, Items: items}, nil
}

func loadDesignComparisonSide(db *gorm.DB, entityID, versionID int64) (DesignVersionRef, *DesignSnapshot, error) {
	if versionID > 0 {
		var version model.EntityDesignVersion
		if err := db.Where("entity_id = ? AND id = ?", entityID, versionID).First(&version).Error; err != nil {
			return DesignVersionRef{}, nil, err
		}
		snapshot, err := decodeDesignSnapshot(version.DesignJSON)
		if err != nil {
			return DesignVersionRef{}, nil, err
		}
		return DesignVersionRef{Kind: "version", VersionID: version.ID, VersionNo: version.VersionNo,
			ModifiedUID: version.CreateUID, ModifiedAt: version.CreateTime, Source: version.Source,
			PublishResult: designPublishResult(version.Source, true)}, snapshot, nil
	}
	var draft model.EntityDesignDraft
	if err := db.Where("entity_id = ?", entityID).First(&draft).Error; err != nil {
		return DesignVersionRef{}, nil, err
	}
	snapshot, err := decodeDesignSnapshot(draft.DesignJSON)
	if err != nil {
		return DesignVersionRef{}, nil, err
	}
	return DesignVersionRef{Kind: "draft", Revision: draft.Revision, ModifiedUID: draft.UpdateUID,
		ModifiedAt: draft.UpdateTime, Source: draft.Source, PublishResult: "draft"}, snapshot, nil
}

func compareDesignSnapshots(left, right *DesignSnapshot) []DesignCompareItem {
	result := make([]DesignCompareItem, 0)
	compareObjects(&result, "settings", "settings", "基础设置", snapshotObject(left.Entity), snapshotObject(right.Entity))
	compareCollections(&result, "field", "fields", "字段", snapshotList(left.Fields), snapshotList(right.Fields), func(item any) string {
		return stringProperty(item, "field")
	}, func(item any) string {
		return "字段 " + stringProperty(item, "field")
	})
	compareCollections(&result, "relation", "relations", "关系", snapshotList(left.Relations), snapshotList(right.Relations), func(item any) string {
		return fmt.Sprint(numberProperty(item, "id"))
	}, func(item any) string {
		return fmt.Sprintf("关系 %v → 实体 %v", numberProperty(item, "field_id"), numberProperty(item, "target_entity_id"))
	})
	compareCollections(&result, "layout", "layouts", "布局", snapshotList(left.Layouts), snapshotList(right.Layouts), func(item any) string {
		return fmt.Sprintf("%v#%v", stringProperty(item, "layout_type"), numberProperty(item, "id"))
	}, func(item any) string {
		return "布局 " + stringProperty(item, "layout_type")
	})
	compareCollections(&result, "rule", "rules", "规则", snapshotList(left.Rules), snapshotList(right.Rules), func(item any) string {
		return stringProperty(item, "id")
	}, func(item any) string {
		return "规则 " + stringProperty(item, "name")
	})
	compareCollections(&result, "permission", "roles", "角色授权", snapshotList(left.Acls), snapshotList(right.Acls), func(item any) string {
		return fmt.Sprint(numberProperty(item, "role_id"))
	}, func(item any) string {
		return fmt.Sprintf("角色 %v", numberProperty(item, "role_id"))
	})
	compareCollections(&result, "field_permission", "field_roles", "字段授权", snapshotList(left.FieldACLs), snapshotList(right.FieldACLs), func(item any) string {
		return fmt.Sprintf("%v:%v", numberProperty(item, "role_id"), numberProperty(item, "field_id"))
	}, func(item any) string {
		return fmt.Sprintf("角色 %v 字段 %v", numberProperty(item, "role_id"), numberProperty(item, "field_id"))
	})
	compareCollections(&result, "constraint", "unique_rules", "唯一约束", snapshotList(left.UniqueRules), snapshotList(right.UniqueRules), func(item any) string {
		return fmt.Sprint(numberProperty(item, "id"))
	}, func(item any) string {
		return "唯一约束"
	})
	return result
}

func snapshotObject(value any) map[string]any {
	raw, _ := json.Marshal(value)
	result := map[string]any{}
	_ = json.Unmarshal(raw, &result)
	return result
}

func snapshotList(value any) map[string]any {
	raw, _ := json.Marshal(value)
	var items []any
	_ = json.Unmarshal(raw, &items)
	result := map[string]any{}
	for _, item := range items {
		object, ok := item.(map[string]any)
		if ok {
			result[fmt.Sprint(len(result))+":"+snapshotCanonical(object)] = object
		}
	}
	return result
}

func compareCollections(result *[]DesignCompareItem, category, prefix, label string, left, right map[string]any, keyOf, labelOf func(any) string) {
	leftItems := map[string]any{}
	rightItems := map[string]any{}
	for _, item := range left {
		leftItems[keyOf(item)] = item
	}
	for _, item := range right {
		rightItems[keyOf(item)] = item
	}
	for _, key := range unionKeys(leftItems, rightItems) {
		before, existsBefore := leftItems[key]
		after, existsAfter := rightItems[key]
		itemLabel := label + " " + key
		if existsAfter {
			itemLabel = labelOf(after)
		} else if existsBefore {
			itemLabel = labelOf(before)
		}
		compareObjects(result, category, prefix+"."+key, itemLabel, mapOrEmpty(before), mapOrEmpty(after))
	}
}

func compareObjects(result *[]DesignCompareItem, category, key, label string, left, right map[string]any) {
	for _, property := range unionKeys(left, right) {
		if designCompareMetadata[property] {
			continue
		}
		before, existsBefore := left[property]
		after, existsAfter := right[property]
		if existsBefore == existsAfter && snapshotCanonical(before) == snapshotCanonical(after) {
			continue
		}
		if !existsBefore {
			before = nil
		}
		if !existsAfter {
			after = nil
		}
		itemKey := key + "." + property
		if key == "settings" {
			itemKey = "settings." + property
		}
		*result = append(*result, DesignCompareItem{Category: category, Key: itemKey,
			Label: label + " · " + property, Before: before, After: after})
	}
}

var designCompareMetadata = map[string]bool{
	"id": true, "entity_id": true, "api_name": true, "create_uid": true, "update_uid": true,
	"create_time": true, "update_time": true, "design_revision": true, "version": true,
	"published_version_id": true,
}

func mapOrEmpty(value any) map[string]any {
	if object, ok := value.(map[string]any); ok {
		return object
	}
	return map[string]any{}
}

func unionKeys(left, right map[string]any) []string {
	seen := map[string]bool{}
	keys := make([]string, 0, len(left)+len(right))
	for key := range left {
		if !seen[key] {
			seen[key] = true
			keys = append(keys, key)
		}
	}
	for key := range right {
		if !seen[key] {
			seen[key] = true
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	return keys
}

func snapshotCanonical(value any) string {
	raw, _ := json.Marshal(value)
	return string(raw)
}

func stringProperty(item any, key string) string {
	object, _ := item.(map[string]any)
	value, _ := object[key].(string)
	return value
}

func numberProperty(item any, key string) any {
	object, _ := item.(map[string]any)
	return object[key]
}
