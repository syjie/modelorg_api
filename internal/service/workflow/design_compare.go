package workflow

import (
	"fmt"
	"reflect"
	"sort"
	"strings"

	"modelorg-api/internal/model"
	"modelorg-api/internal/service/entity"

	"gorm.io/gorm"
)

// FlowDesignRef 指向线上、草稿或指定流程历史。
type FlowDesignRef struct {
	BaseVersionID int64  `json:"base_version_id"`
	Source        string `json:"source"`
	VersionID     int64  `json:"version_id"`
	Revision      int64  `json:"revision"`
}

// FlowDesignDiff 是稳定字段标识或节点标识下的变更。
type FlowDesignDiff struct {
	Group  string `json:"group"`
	Path   string `json:"path"`
	Kind   string `json:"kind"`
	Before any    `json:"before"`
	After  any    `json:"after"`
}

func indexedDesignList(items []any) (map[string]any, bool) {
	indexed := make(map[string]any, len(items))
	for _, item := range items {
		obj, ok := item.(map[string]any)
		if !ok {
			return nil, false
		}
		key := firstString(obj, "nodeId", "fieldId", "id", "groupId", "field", "target")
		if key == "" || indexed[key] != nil {
			return nil, false
		}
		indexed[key] = obj
	}
	return indexed, true
}

func compareFlowMetadata(left, right model.JSONObject) []FlowDesignDiff {
	changes := make([]FlowDesignDiff, 0)
	groups := map[string]string{
		"flow_json": "节点", "form_json": "表单字段", "fill_json": "填单",
		"layout": "布局", "layouts": "布局", "validate": "校验", "required": "校验",
		"rules": "联动", "formulas": "公式", "nodeTo": "连线", "nodeFrom": "连线",
		"edge": "连线", "groupConditions": "条件", "defaultTransitionNodeId": "条件",
		"fieldPrems": "权限",
	}
	var walk func(string, string, any, any)
	walk = func(path, group string, before, after any) {
		if reflect.DeepEqual(before, after) {
			return
		}
		oldMap, oldObject := before.(map[string]any)
		newMap, newObject := after.(map[string]any)
		if oldObject && newObject {
			keys := make(map[string]bool)
			for key := range oldMap {
				keys[key] = true
			}
			for key := range newMap {
				keys[key] = true
			}
			for key := range keys {
				if (key == "zoom" || key == "viewport") && (group == "节点" || group == "布局") {
					continue
				}
				next := group
				if groups[key] != "" {
					next = groups[key]
				}
				walk(strings.TrimPrefix(path+"."+key, "."), next, oldMap[key], newMap[key])
			}
			return
		}
		oldList, oldArray := before.([]any)
		newList, newArray := after.([]any)
		if oldArray && newArray {
			oldItems, oldOK := indexedDesignList(oldList)
			newItems, newOK := indexedDesignList(newList)
			if oldOK && newOK {
				order := make(map[string]int)
				for index, item := range oldList {
					key := firstString(item.(map[string]any), "nodeId", "fieldId", "id", "groupId", "field", "target")
					order[key] = index
					if newItems[key] == nil {
						walk(path+"["+key+"]", group, item, nil)
					}
				}
				for index, item := range newList {
					key := firstString(item.(map[string]any), "nodeId", "fieldId", "id", "groupId", "field", "target")
					entry := path + "[" + key + "]"
					if previous, found := order[key]; found && previous != index && group != "权限" {
						changes = append(changes, FlowDesignDiff{group, entry, "移动", previous + 1, index + 1})
					}
					walk(entry, group, oldItems[key], item)
				}
				return
			}
		}
		kind := "修改"
		switch {
		case before == nil:
			kind = "新增"
		case after == nil:
			kind = "删除"
		case strings.HasSuffix(path, ".title"), strings.HasSuffix(path, ".nodeName"), path == "name":
			kind = "改名"
		}
		changes = append(changes, FlowDesignDiff{group, path, kind, before, after})
	}
	walk("", "基础设置", map[string]any(left), map[string]any(right))
	sort.SliceStable(changes, func(first, second int) bool { return changes[first].Path < changes[second].Path })
	return changes
}

// CompareFlowDesigns 在同一流程的授权范围内比较两份设计。
func CompareFlowDesigns(db *gorm.DB, actor Actor, id int64, left, right FlowDesignRef) ([]FlowDesignDiff, error) {
	var result []FlowDesignDiff
	err := flowDraftTx(db, actor, id, nil, func(tx *gorm.DB, def *model.FlowDefinition, draft *model.FlowDesignDraft) error {
		resolve := func(ref FlowDesignRef) (model.JSONObject, error) {
			switch ref.Source {
			case "draft":
				if draft.FlowID == 0 || draft.Revision != ref.Revision ||
					(ref.BaseVersionID != 0 && ref.BaseVersionID != draft.BaseVersionID) {
					return nil, entity.ErrVersionConflict
				}
				return draft.DesignJSON, nil
			case "live":
				if def.PublishedVersionID == nil {
					return nil, ErrDefinitionNotPublished
				}
				ref.VersionID = *def.PublishedVersionID
			case "history":
			default:
				return nil, fmt.Errorf("版本来源无效")
			}
			value, _, err := versionDesign(tx, id, ref.VersionID)
			return value, err
		}
		before, err := resolve(left)
		if err != nil {
			return err
		}
		after, err := resolve(right)
		if err != nil {
			return err
		}
		result = compareFlowMetadata(before, after)
		return nil
	})
	return result, err
}
