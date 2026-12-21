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

func TestSaveDefinitionNodesAndPublishIdempotencyAgainstPostgres(t *testing.T) {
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
		actor := Actor{UID: 990011, DeptID: 990012, IsSuper: true}
		suffix := time.Now().UnixNano()
		e, err := entity.CreateEntity(tx, actor.UID, entity.CreateInput{
			Name:    "节点幂等测试实体",
			APIName: fmt.Sprintf("node_idem_%d", suffix),
			AclMode: model.AclModeAll,
		})
		if err != nil {
			return err
		}
		if _, err := entity.AddField(tx, nil, actor.UID, e.ID, entity.FieldInput{
			Field: "reason", Type: "input", Label: "事由", Sort: 1,
		}); err != nil {
			return err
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
				"nodeDisplayName": "发起人", "nodeFrom": "", "nodeTo": []any{"approval"},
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
				"nodeDisplayName": "审批", "nodeFrom": "start", "nodeTo": []any{"end"},
				"nodeX": 56, "nodeY": 196,
				"nodeProperty": map[string]any{
					"handlerType":       1,
					"enableCountersign": false,
					"allowReject":       true,
					"fieldPrems":        []any{},
				},
			},
			{
				"nodeId": "end", "nodeType": 99, "nodeName": "结束",
				"nodeDisplayName": "结束", "nodeFrom": "approval", "nodeTo": []any{},
				"nodeX": 56, "nodeY": 356, "nodeProperty": map[string]any{},
			},
		}
		created, err := CreateDefinition(tx, actor, CreateDefinitionInput{
			Name:     "节点幂等流程",
			APIName:  fmt.Sprintf("node_idem_flow_%d", suffix),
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
		nodeIDMap := func(nodes []FlowNodeDTO) map[string]int64 {
			out := make(map[string]int64, len(nodes))
			for _, node := range nodes {
				out[node.NodeKey] = node.ID
			}
			return out
		}
		assertSameNodeIDs := func(label string, want, got map[string]int64) error {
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
		assertCanvasMetadata := func(label string) error {
			var def model.FlowDefinition
			if err := tx.First(&def, flowID).Error; err != nil {
				return err
			}
			byID := make(map[string]map[string]any, len(def.FlowJSON))
			for _, node := range def.FlowJSON {
				byID[firstString(node, "nodeId")] = node
			}
			expected := []struct {
				id          string
				displayName string
				x           int
				y           int
			}{
				{id: "start", displayName: "发起人", x: 56, y: 36},
				{id: "approval", displayName: "审批", x: 56, y: 196},
				{id: "end", displayName: "结束", x: 56, y: 356},
			}
			for _, want := range expected {
				node := byID[want.id]
				if node == nil {
					return fmt.Errorf("%s missing flow_json node %s", label, want.id)
				}
				if got := firstString(node, "nodeDisplayName"); got != want.displayName {
					return fmt.Errorf("%s node %s nodeDisplayName = %q, want %q", label, want.id, got, want.displayName)
				}
				if got, ok := intOf(node["nodeX"]); !ok || got != want.x {
					return fmt.Errorf("%s node %s nodeX = %v, want %d", label, want.id, node["nodeX"], want.x)
				}
				if got, ok := intOf(node["nodeY"]); !ok || got != want.y {
					return fmt.Errorf("%s node %s nodeY = %v, want %d", label, want.id, node["nodeY"], want.y)
				}
			}
			return nil
		}
		assertVersionCount := func(label string, want int64) error {
			got, err := versionCount()
			if err != nil {
				return err
			}
			if got != want {
				return fmt.Errorf("%s version count = %d, want %d", label, got, want)
			}
			return nil
		}

		initialDetail, err := GetDefinitionDetail(tx, flowID)
		if err != nil {
			return err
		}
		if len(initialDetail.Nodes) != 3 {
			return fmt.Errorf("initial nodes = %d, want 3", len(initialDetail.Nodes))
		}
		initialIDs := nodeIDMap(initialDetail.Nodes)
		if err := assertVersionCount("initial", 1); err != nil {
			return err
		}
		if err := assertCanvasMetadata("initial"); err != nil {
			return err
		}

		unchanged, err := SaveDefinitionNodes(tx, actor, flowID, initialDetail.Nodes)
		if err != nil {
			return err
		}
		if err := assertVersionCount("unchanged PUT /nodes", 1); err != nil {
			return err
		}
		if err := assertSameNodeIDs("unchanged PUT /nodes", initialIDs, nodeIDMap(unchanged)); err != nil {
			return err
		}
		if err := assertCanvasMetadata("unchanged PUT /nodes"); err != nil {
			return err
		}

		repeatedUnchanged, err := SaveDefinitionNodes(tx, actor, flowID, unchanged)
		if err != nil {
			return err
		}
		if err := assertVersionCount("repeated unchanged PUT /nodes", 1); err != nil {
			return err
		}
		if err := assertSameNodeIDs("repeated unchanged PUT /nodes", initialIDs, nodeIDMap(repeatedUnchanged)); err != nil {
			return err
		}
		if err := assertCanvasMetadata("repeated unchanged PUT /nodes"); err != nil {
			return err
		}

		changedNodes := make([]FlowNodeDTO, len(repeatedUnchanged))
		copy(changedNodes, repeatedUnchanged)
		for i := range changedNodes {
			if changedNodes[i].NodeKey == "approval" {
				changedNodes[i].Name = "审批-变更"
			}
		}
		changedSaved, err := SaveDefinitionNodes(tx, actor, flowID, changedNodes)
		if err != nil {
			return err
		}
		if err := assertVersionCount("changed PUT /nodes", 2); err != nil {
			return err
		}
		changedApprovalName := ""
		for _, node := range changedSaved {
			if node.NodeKey == "approval" {
				changedApprovalName = node.Name
			}
		}
		if changedApprovalName != "审批-变更" {
			return fmt.Errorf("changed PUT /nodes approval name = %q, want 审批-变更", changedApprovalName)
		}
		var changedDef model.FlowDefinition
		if err := tx.First(&changedDef, flowID).Error; err != nil {
			return err
		}
		flowApprovalName := ""
		for _, node := range changedDef.FlowJSON {
			if firstString(node, "nodeId") == "approval" {
				flowApprovalName = firstString(node, "nodeName")
			}
		}
		if flowApprovalName != "审批-变更" {
			return fmt.Errorf("changed PUT /nodes flow_json approval name = %q, want 审批-变更", flowApprovalName)
		}
		changedIDs := nodeIDMap(changedSaved)

		repeatedChanged, err := SaveDefinitionNodes(tx, actor, flowID, changedSaved)
		if err != nil {
			return err
		}
		if err := assertVersionCount("repeated changed PUT /nodes", 2); err != nil {
			return err
		}
		if err := assertSameNodeIDs("repeated changed PUT /nodes", changedIDs, nodeIDMap(repeatedChanged)); err != nil {
			return err
		}

		published, err := PublishDefinition(tx, actor, flowID)
		if err != nil {
			return err
		}
		if published.Status != model.FlowStatusPublished || published.Version != 1 {
			return fmt.Errorf("publish result = %+v, want status=1 version=1", published)
		}
		afterPublishNodes, err := loadFlowNodes(tx, flowID)
		if err != nil {
			return err
		}
		if err := assertSameNodeIDs("publish with unchanged nodes", changedIDs, nodeIDMap(afterPublishNodes)); err != nil {
			return err
		}
		return rollback
	})
	if err != nil && !errors.Is(err, rollback) {
		t.Fatalf("node publish idempotency test error = %v", err)
	}
}
