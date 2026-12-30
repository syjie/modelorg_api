package workflow

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"gorm.io/gorm"

	"modelorg-api/internal/model"
	"modelorg-api/internal/service/entity"
)

func TestAdvancedNodeDesignIssuesExposeBrokenReferencesAgainstPostgres(t *testing.T) {
	db := openAdvancedFlowTestDB(t)
	rollback := errors.New("rollback advanced design test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		admin := model.User{
			Username: fmt.Sprintf("advanced_design_admin_%d", suffix),
			Nickname: "管理员",
			Status:   model.UserStatusEnabled,
			IsSuper:  true,
		}
		if err := tx.Create(&admin).Error; err != nil {
			return err
		}
		source, err := entity.CreateEntity(tx, admin.ID, entity.CreateInput{
			Name:    "高级节点检查来源",
			APIName: fmt.Sprintf("advanced_design_source_%d", suffix),
			AclMode: model.AclModeAll,
		})
		if err != nil {
			return err
		}
		if _, err := entity.AddField(tx, nil, admin.ID, source.ID, entity.FieldInput{
			Field: "memo", Type: "input", Label: "说明", Sort: 1,
		}); err != nil {
			return err
		}
		if _, err := entity.AddField(tx, nil, admin.ID, source.ID, entity.FieldInput{
			Field: "total", Type: "number", Label: "合计", Sort: 2,
			FormulaJSON: map[string]any{
				"expression": "1", "result_type": "number",
				"formula_version": 1, "scale": 2,
			},
		}); err != nil {
			return err
		}
		if _, err := entity.PublishEntity(tx, tx, admin.ID, source.ID, false); err != nil {
			return err
		}
		target, err := entity.CreateEntity(tx, admin.ID, entity.CreateInput{
			Name:    "尚未发布的目标",
			APIName: fmt.Sprintf("advanced_design_target_%d", suffix),
			AclMode: model.AclModeAll,
		})
		if err != nil {
			return err
		}

		nodes := []map[string]any{
			{
				"nodeId":   "missing_target",
				"nodeType": FlowNodeTypeNumUpdate,
				"nodeProperty": map[string]any{
					"updateConfig": map[string]any{
						"target_entity_id": int64(999999999),
						"record_ref":       "current",
						"mapping": []any{map[string]any{
							"target":  "memo",
							"source":  map[string]any{"kind": "literal", "value": "x"},
							"missing": "error",
						}},
					},
				},
			},
			{
				"nodeId":   "broken_refs",
				"nodeType": FlowNodeTypeNumUpdate,
				"nodeProperty": map[string]any{
					"updateConfig": map[string]any{
						"target_entity_id": target.ID,
						"record_ref":       "field:missing_lookup",
						"mapping": []any{map[string]any{
							"target": "missing_target_field",
							"type":   "input",
							"source": map[string]any{
								"kind": "field", "field": "missing_source_field",
							},
							"missing": "error",
						}},
					},
				},
			},
			{
				"nodeId":   "computed_write",
				"nodeType": FlowNodeTypeNumUpdate,
				"nodeProperty": map[string]any{
					"updateConfig": map[string]any{
						"target_entity_id": source.ID,
						"record_ref":       "current",
						"mapping": []any{map[string]any{
							"target": "total", "type": "number",
							"source":  map[string]any{"kind": "literal", "value": 1},
							"missing": "error",
						}},
					},
				},
			},
			{
				"nodeId":   "broken_handle",
				"nodeType": FlowNodeTypeNumHandle,
				"nodeProperty": map[string]any{
					"requiredFields": []string{"missing_required_field"},
				},
			},
			{
				"nodeId":   "fork",
				"nodeType": FlowNodeTypeNumFork,
				"nodeTo":   []string{"parallel_a", "parallel_b"},
				"nodeProperty": map[string]any{
					"joinMode": "all", "joinNodeId": "join",
				},
			},
			{
				"nodeId":       "parallel_a",
				"nodeType":     FlowNodeTypeNumApproval,
				"nodeTo":       []string{"join"},
				"nodeProperty": map[string]any{"handlerType": 1},
			},
			{
				"nodeId":       "parallel_b",
				"nodeType":     FlowNodeTypeNumApproval,
				"nodeTo":       []string{"join"},
				"nodeProperty": map[string]any{"handlerType": 1},
			},
			{
				"nodeId":   "join",
				"nodeType": FlowNodeTypeNumJoin,
				"nodeTo":   []string{"end"},
				"nodeProperty": map[string]any{
					"joinMode": "all", "forkNodeId": "fork",
				},
			},
			{
				"nodeId":   "end",
				"nodeType": FlowNodeTypeNumEnd,
			},
		}
		issues := collectAdvancedFlowIssues(tx, source.ID, nodes)
		rules := make(map[string]bool, len(issues))
		for _, issue := range issues {
			rules[issue.Rule] = true
		}
		for _, rule := range []string{
			"update.target_invalid",
			"update.target_unpublished",
			"update.mapping_target_invalid",
			"update.mapping_target_computed",
			"update.mapping_source_invalid",
			"update.record_ref_invalid",
			"handle.required_field_invalid",
			"parallel.field_conflict",
		} {
			if !rules[rule] {
				return fmt.Errorf("missing design issue %s in %+v", rule, issues)
			}
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("advanced design test: %v", err)
	}
}
