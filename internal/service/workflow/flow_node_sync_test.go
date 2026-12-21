package workflow

import (
	"errors"
	"fmt"
	"os"
	"testing"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestFlowNodeNonAdjacentTargetSyncAgainstPostgres(t *testing.T) {
	dsn := os.Getenv("FLOW_TEST_DB_DSN")
	if dsn == "" {
		t.Skip("FLOW_TEST_DB_DSN not set")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}
	raw := []map[string]any{
		{"nodeId": "s", "nodeType": 1, "nodeName": "开始", "nodeTo": []string{"a"}},
		{
			"nodeId": "a", "nodeType": 4, "nodeName": "审批 A", "nodeTo": []string{"c"},
			"nodeProperty": map[string]any{"handlerType": 1},
		},
		{
			"nodeId": "b", "nodeType": 4, "nodeName": "审批 B", "nodeTo": []string{"e"},
			"nodeProperty": map[string]any{"handlerType": 1},
		},
		{
			"nodeId": "c", "nodeType": 4, "nodeName": "审批 C", "nodeTo": []string{"e"},
			"nodeProperty": map[string]any{"handlerType": 1},
		},
		{"nodeId": "e", "nodeType": 99, "nodeName": "结束"},
	}
	normalized, err := normalizeFlowJSON(raw)
	if err != nil {
		t.Fatalf("normalizeFlowJSON error = %v", err)
	}
	dtos, err := flowNodeDTOsFromFlowJSON(normalized)
	if err != nil {
		t.Fatalf("flowNodeDTOsFromFlowJSON error = %v", err)
	}

	rollback := errors.New("rollback test transaction")
	err = db.Transaction(func(tx *gorm.DB) error {
		const flowID int64 = 990012
		if _, err := replaceFlowNodesTx(tx, flowID, dtos); err != nil {
			return err
		}
		loaded, err := loadFlowNodes(tx, flowID)
		if err != nil {
			return err
		}
		var approvalA *FlowNodeDTO
		for i := range loaded {
			if loaded[i].NodeKey == "a" {
				approvalA = &loaded[i]
				break
			}
		}
		if approvalA == nil || approvalA.SettingsJSON == nil || approvalA.SettingsJSON.NextNodeKey != "c" {
			return fmt.Errorf("synced approval A settings = %+v, want next_node_key=c", approvalA)
		}
		if targets := nodeEdgeTargets(*approvalA); len(targets) != 1 || targets[0] != "c" {
			return fmt.Errorf("synced approval A edge nodeTo = %v, want [c]", targets)
		}
		plan, err := PlanAfterNode(loaded, "a", nil)
		if err != nil {
			return err
		}
		if plan.Approval == nil || plan.Approval.NodeKey != "c" {
			return fmt.Errorf("approval after A = %+v, want c (skip B)", plan.Approval)
		}
		return rollback
	})
	if err != nil && !errors.Is(err, rollback) {
		t.Fatalf("flow node sync test error = %v", err)
	}
}
