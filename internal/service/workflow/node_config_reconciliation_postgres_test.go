package workflow

import (
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"modelorg-api/internal/model"
	"modelorg-api/internal/service/entity"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestNodeConfigThreeWayReconciliationAgainstPostgres(t *testing.T) {
	dsn := os.Getenv("FLOW_TEST_DB_DSN")
	if dsn == "" {
		t.Skip("FLOW_TEST_DB_DSN not set")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}

	rollback := errors.New("rollback test transaction")
	err = db.Transaction(func(tx *gorm.DB) error {
		actor := Actor{UID: 990021, DeptID: 990022, IsSuper: true}
		suffix := time.Now().UnixNano()
		e, err := entity.CreateEntity(tx, actor.UID, entity.CreateInput{
			Name:    "节点协调测试实体",
			APIName: fmt.Sprintf("node_reconcile_%d", suffix),
			AclMode: model.AclModeAll,
		})
		if err != nil {
			return err
		}
		for _, field := range []entity.FieldInput{
			{Field: "reason", Type: "input", Label: "事由", Sort: 1},
			{Field: "amount", Type: "number", Label: "金额", Sort: 2},
		} {
			if _, err := entity.AddField(tx, nil, actor.UID, e.ID, field); err != nil {
				return err
			}
		}
		if _, err := entity.PublishEntity(tx, tx, actor.UID, e.ID, false); err != nil {
			return err
		}

		fillMap, err := fillConfigToMap(DefaultFillConfig())
		if err != nil {
			return err
		}
		flowJSON := JSONList{
			{
				"nodeId": "start", "nodeType": 1, "nodeName": "发起人",
				"nodeDisplayName": "发起人-画布", "nodeFrom": "", "nodeTo": []any{"approval"},
				"nodeX": 56, "nodeY": 36,
				"nodeProperty": map[string]any{
					"allowWithdrawOneNode":       true,
					"allowWithdrawMultipleNodes": false,
					"allowPromoterUrge":          true,
					"fieldPrems":                 []any{},
				},
			},
			{
				"nodeId": "approval", "nodeType": 4, "nodeName": "审批",
				"nodeDisplayName": "审批-画布", "nodeFrom": "start", "nodeTo": []any{"cond"},
				"nodeX": 56, "nodeY": 196,
				"nodeProperty": map[string]any{
					"handlerType":         1,
					"enableCountersign":   false,
					"allowReject":         true,
					"transitionLineShape": "straight",
					"fieldPrems": []any{
						map[string]any{"fieldId": "reason", "perm": "E"},
						map[string]any{"fieldId": "amount", "perm": "R"},
					},
				},
			},
			{
				"nodeId": "cond", "nodeType": 3, "nodeName": "金额判断",
				"nodeDisplayName": "金额判断-画布", "nodeFrom": "approval", "nodeTo": []any{"approval2", "end"},
				"nodeX": 56, "nodeY": 356,
				"nodeProperty": map[string]any{
					"defaultTransitionNodeId":    "end",
					"defaultTransitionLineShape": "curve",
					"groupConditions": []any{
						map[string]any{
							"groupId": "g1", "weight": 0, "condRelation": true, "targetNodeId": "approval2",
							"lineShape": "straight",
							"conditionList": []any{
								map[string]any{"field": "amount", "op": "gt", "value": 100},
							},
						},
					},
				},
			},
			{
				"nodeId": "approval2", "nodeType": 4, "nodeName": "复审",
				"nodeDisplayName": "复审-画布", "nodeFrom": "cond", "nodeTo": []any{"end"},
				"nodeX": 56, "nodeY": 516,
				"nodeProperty": map[string]any{
					"handlerType":       1,
					"allowReject":       true,
					"enableCountersign": false,
					"fieldPrems":        []any{},
				},
			},
			{
				"nodeId": "end", "nodeType": 99, "nodeName": "结束",
				"nodeDisplayName": "结束-画布", "nodeFrom": "approval2", "nodeTo": []any{},
				"nodeX": 56, "nodeY": 676, "nodeProperty": map[string]any{},
			},
		}
		created, err := CreateDefinition(tx, actor, CreateDefinitionInput{
			Name:     "节点协调流程",
			APIName:  fmt.Sprintf("node_reconcile_flow_%d", suffix),
			FormMode: model.FlowFormModeReference,
			EntityID: e.ID,
			Type:     model.FlowKindApproval,
			FormJSON: JSONMap{
				"rule": []any{
					map[string]any{
						"field": "reason", "type": "input", "title": "事由",
						"validate": []any{},
						"props":    map[string]any{"formFieldType": "input"},
					},
					map[string]any{
						"field": "amount", "type": "number", "title": "金额",
						"validate": []any{},
						"props":    map[string]any{"formFieldType": "number"},
					},
				},
				"options": map[string]any{},
			},
			FillJSON: JSONMap(fillMap),
			FlowJSON: flowJSON,
		})
		if err != nil {
			return err
		}
		flowID := created.Definition.ID

		versionCount := func() (int64, error) {
			var count int64
			err := tx.Model(&model.FlowDesignVersion{}).Where("flow_id = ?", flowID).Count(&count).Error
			return count, err
		}
		assertVersions := func(label string, want int64) error {
			got, err := versionCount()
			if err != nil {
				return err
			}
			if got != want {
				return fmt.Errorf("%s version count = %d, want %d", label, got, want)
			}
			return nil
		}
		nodeIDMap := func(nodes []FlowNodeDTO) map[string]int64 {
			out := make(map[string]int64, len(nodes))
			for _, node := range nodes {
				out[node.NodeKey] = node.ID
			}
			return out
		}
		assertSameNodeIDs := func(label string, want map[string]int64, nodes []FlowNodeDTO) error {
			got := nodeIDMap(nodes)
			if len(got) != len(want) {
				return fmt.Errorf("%s node count = %d, want %d", label, len(got), len(want))
			}
			for key, id := range want {
				if got[key] != id {
					return fmt.Errorf("%s node %s id = %d, want %d", label, key, got[key], id)
				}
			}
			return nil
		}
		findNode := func(nodes []FlowNodeDTO, key string) *FlowNodeDTO {
			for i := range nodes {
				if nodes[i].NodeKey == key {
					return &nodes[i]
				}
			}
			return nil
		}
		cloneNodes := func(nodes []FlowNodeDTO) []FlowNodeDTO {
			out := make([]FlowNodeDTO, len(nodes))
			for i := range nodes {
				out[i] = cloneFlowNodeForTest(nodes[i])
			}
			return out
		}
		loadDef := func() (*model.FlowDefinition, error) {
			var def model.FlowDefinition
			if err := tx.First(&def, flowID).Error; err != nil {
				return nil, err
			}
			return &def, nil
		}
		flowNodeByID := func(def *model.FlowDefinition, nodeID string) map[string]any {
			for _, node := range def.FlowJSON {
				if firstString(node, "nodeId", "nodeKey") == nodeID {
					return node
				}
			}
			return nil
		}
		assertCanvasMeta := func(label, nodeID, displayName string, x, y int) error {
			def, err := loadDef()
			if err != nil {
				return err
			}
			node := flowNodeByID(def, nodeID)
			if node == nil {
				return fmt.Errorf("%s missing flow_json node %s", label, nodeID)
			}
			if got := firstString(node, "nodeDisplayName"); got != displayName {
				return fmt.Errorf("%s node %s nodeDisplayName = %q, want %q", label, nodeID, got, displayName)
			}
			if got, ok := intOf(node["nodeX"]); !ok || got != x {
				return fmt.Errorf("%s node %s nodeX = %v, want %d", label, nodeID, node["nodeX"], x)
			}
			if got, ok := intOf(node["nodeY"]); !ok || got != y {
				return fmt.Errorf("%s node %s nodeY = %v, want %d", label, nodeID, node["nodeY"], y)
			}
			return nil
		}
		assertApprovalConfig := func(label string, wantAllowReject bool, wantTimeout int) error {
			nodes, err := loadFlowNodes(tx, flowID)
			if err != nil {
				return err
			}
			approval := findNode(nodes, "approval")
			if approval == nil {
				return fmt.Errorf("%s approval node missing", label)
			}
			if approval.SettingsJSON == nil || approval.SettingsJSON.AllowReject == nil ||
				*approval.SettingsJSON.AllowReject != wantAllowReject {
				return fmt.Errorf("%s db settings allow_reject = %+v, want %v", label, approval.SettingsJSON, wantAllowReject)
			}
			if approval.SettingsJSON.TimeoutHours != wantTimeout {
				return fmt.Errorf("%s db settings timeout_hours = %d, want %d", label, approval.SettingsJSON.TimeoutHours, wantTimeout)
			}
			if allow, ok := boolOf(approval.NodePropertyJSON["allowReject"]); !ok || allow != wantAllowReject {
				return fmt.Errorf("%s db prop allowReject = %v, want %v", label, approval.NodePropertyJSON["allowReject"], wantAllowReject)
			}
			if timeout, ok := intOf(approval.NodePropertyJSON["timeoutHours"]); wantTimeout > 0 && (!ok || timeout != wantTimeout) {
				return fmt.Errorf("%s db prop timeoutHours = %v, want %d", label, approval.NodePropertyJSON["timeoutHours"], wantTimeout)
			}
			if wantTimeout == 0 {
				if _, exists := approval.NodePropertyJSON["timeoutHours"]; exists {
					return fmt.Errorf("%s db prop timeoutHours = %v, want absent", label, approval.NodePropertyJSON["timeoutHours"])
				}
			}
			def, err := loadDef()
			if err != nil {
				return err
			}
			flowApproval := flowNodeByID(def, "approval")
			if flowApproval == nil {
				return fmt.Errorf("%s flow_json approval missing", label)
			}
			prop := flowNodePropertyOf(flowApproval)
			if allow, ok := boolOf(prop["allowReject"]); !ok || allow != wantAllowReject {
				return fmt.Errorf("%s flow_json allowReject = %v, want %v", label, prop["allowReject"], wantAllowReject)
			}
			if wantTimeout > 0 {
				if timeout, ok := intOf(prop["timeoutHours"]); !ok || timeout != wantTimeout {
					return fmt.Errorf("%s flow_json timeoutHours = %v, want %d", label, prop["timeoutHours"], wantTimeout)
				}
			} else if _, exists := prop["timeoutHours"]; exists {
				return fmt.Errorf("%s flow_json timeoutHours = %v, want absent", label, prop["timeoutHours"])
			}
			perms := normalizeGroupsSafe(prop["fieldPrems"])
			if len(perms) != 2 {
				return fmt.Errorf("%s flow_json fieldPrems len = %d, want 2", label, len(perms))
			}
			cond := flowNodeByID(def, "cond")
			if cond == nil {
				return fmt.Errorf("%s flow_json cond missing", label)
			}
			condProp := flowNodePropertyOf(cond)
			if firstString(condProp, "defaultTransitionNodeId") != "end" ||
				condProp["defaultTransitionLineShape"] != "curve" {
				return fmt.Errorf("%s cond config regressed: %+v", label, condProp)
			}
			groups := sortedConditionGroups(condProp)
			if len(groups) != 1 || firstString(groups[0], "targetNodeId") != "approval2" ||
				groups[0]["lineShape"] != "straight" {
				return fmt.Errorf("%s cond groups regressed: %+v", label, groups)
			}
			return nil
		}

		initialDetail, err := GetDefinitionDetail(tx, flowID)
		if err != nil {
			return err
		}
		initialIDs := nodeIDMap(initialDetail.Nodes)
		if err := assertVersions("initial", 1); err != nil {
			return err
		}
		if err := assertApprovalConfig("initial", true, 0); err != nil {
			return err
		}

		unchanged, err := SaveDefinitionNodes(tx, actor, flowID, cloneNodes(initialDetail.Nodes))
		if err != nil {
			return err
		}
		if err := assertVersions("unchanged PUT /nodes", 1); err != nil {
			return err
		}
		if err := assertSameNodeIDs("unchanged PUT /nodes", initialIDs, unchanged); err != nil {
			return err
		}
		if err := assertCanvasMeta("unchanged PUT /nodes", "approval", "审批-画布", 56, 196); err != nil {
			return err
		}

		changedAllow := cloneNodes(unchanged)
		approval := findNode(changedAllow, "approval")
		approval.SettingsJSON.AllowReject = boolPtr(false)
		allowSaved, err := SaveDefinitionNodes(tx, actor, flowID, changedAllow)
		if err != nil {
			return err
		}
		if err := assertVersions("settings allow_reject change", 2); err != nil {
			return err
		}
		if err := assertApprovalConfig("settings allow_reject change", false, 0); err != nil {
			return err
		}
		if err := assertCanvasMeta("settings allow_reject change", "approval", "审批-画布", 56, 196); err != nil {
			return err
		}
		allowIDs := nodeIDMap(allowSaved)
		repeatedAllow, err := SaveDefinitionNodes(tx, actor, flowID, cloneNodes(allowSaved))
		if err != nil {
			return err
		}
		if err := assertVersions("repeated allow_reject change", 2); err != nil {
			return err
		}
		if err := assertSameNodeIDs("repeated allow_reject change", allowIDs, repeatedAllow); err != nil {
			return err
		}

		changedTimeout := cloneNodes(repeatedAllow)
		findNode(changedTimeout, "approval").SettingsJSON.TimeoutHours = 12
		timeoutSaved, err := SaveDefinitionNodes(tx, actor, flowID, changedTimeout)
		if err != nil {
			return err
		}
		if err := assertVersions("settings timeout_hours change", 3); err != nil {
			return err
		}
		if err := assertApprovalConfig("settings timeout_hours change", false, 12); err != nil {
			return err
		}
		timeoutIDs := nodeIDMap(timeoutSaved)
		repeatedTimeout, err := SaveDefinitionNodes(tx, actor, flowID, cloneNodes(timeoutSaved))
		if err != nil {
			return err
		}
		if err := assertVersions("repeated settings timeout_hours change", 3); err != nil {
			return err
		}
		if err := assertSameNodeIDs("repeated settings timeout_hours change", timeoutIDs, repeatedTimeout); err != nil {
			return err
		}

		changedPropTimeout := cloneNodes(repeatedTimeout)
		findNode(changedPropTimeout, "approval").NodePropertyJSON["timeoutHours"] = 24
		propTimeoutSaved, err := SaveDefinitionNodes(tx, actor, flowID, changedPropTimeout)
		if err != nil {
			return err
		}
		if err := assertVersions("node_property_json timeoutHours change", 4); err != nil {
			return err
		}
		if err := assertApprovalConfig("node_property_json timeoutHours change", false, 24); err != nil {
			return err
		}
		propTimeoutIDs := nodeIDMap(propTimeoutSaved)
		repeatedPropTimeout, err := SaveDefinitionNodes(tx, actor, flowID, cloneNodes(propTimeoutSaved))
		if err != nil {
			return err
		}
		if err := assertVersions("repeated node_property_json timeoutHours change", 4); err != nil {
			return err
		}
		if err := assertSameNodeIDs("repeated node_property_json timeoutHours change", propTimeoutIDs, repeatedPropTimeout); err != nil {
			return err
		}

		renamed := cloneNodes(repeatedPropTimeout)
		findNode(renamed, "approval").Name = "审批-改名"
		renamedSaved, err := SaveDefinitionNodes(tx, actor, flowID, renamed)
		if err != nil {
			return err
		}
		if err := assertVersions("node rename", 5); err != nil {
			return err
		}
		if err := assertApprovalConfig("node rename", false, 24); err != nil {
			return err
		}
		if err := assertCanvasMeta("node rename", "approval", "审批-画布", 56, 196); err != nil {
			return err
		}
		renamedIDs := nodeIDMap(renamedSaved)
		unchangedAgain, err := SaveDefinitionNodes(tx, actor, flowID, cloneNodes(renamedSaved))
		if err != nil {
			return err
		}
		if err := assertVersions("unchanged after rename", 5); err != nil {
			return err
		}
		if err := assertSameNodeIDs("unchanged after rename", renamedIDs, unchangedAgain); err != nil {
			return err
		}

		conflictNodes := cloneNodes(unchangedAgain)
		conflictApproval := findNode(conflictNodes, "approval")
		conflictApproval.SettingsJSON.TimeoutHours = 6
		conflictApproval.NodePropertyJSON["timeoutHours"] = 8
		if _, err := SaveDefinitionNodes(tx, actor, flowID, conflictNodes); !errors.Is(err, ErrNodeConfigConflict) {
			return fmt.Errorf("conflicting PUT /nodes error = %v, want ErrNodeConfigConflict", err)
		}
		if err := assertVersions("conflicting PUT /nodes rolled back", 5); err != nil {
			return err
		}
		if err := assertApprovalConfig("conflicting PUT /nodes rolled back", false, 24); err != nil {
			return err
		}

		published, err := PublishDefinition(tx, actor, flowID)
		if err != nil {
			return err
		}
		if published.Status != model.FlowStatusPublished || published.Version != 1 {
			return fmt.Errorf("publish result = %+v", published)
		}
		publishedNodes, err := loadFlowNodes(tx, flowID)
		if err != nil {
			return err
		}
		if err := assertSameNodeIDs("publish reuses equivalent node IDs", renamedIDs, publishedNodes); err != nil {
			return err
		}
		if err := assertApprovalConfig("publish does not revert config", false, 24); err != nil {
			return err
		}
		if _, err := PublishDefinition(tx, actor, flowID); !errors.Is(err, ErrDefinitionAlreadyPublished) {
			return fmt.Errorf("repeat publish error = %v, want ErrDefinitionAlreadyPublished", err)
		}
		return rollback
	})
	if err != nil && !errors.Is(err, rollback) {
		t.Fatalf("node config reconciliation test error = %v", err)
	}
}
