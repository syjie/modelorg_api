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

func TestSaveDefinitionDesignIdempotencyAgainstPostgres(t *testing.T) {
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
		actor := Actor{UID: 990001, DeptID: 990002, IsSuper: true}
		suffix := time.Now().UnixNano()
		e, err := entity.CreateEntity(tx, actor.UID, entity.CreateInput{
			Name:    "设计幂等测试实体",
			APIName: fmt.Sprintf("design_idem_%d", suffix),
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
			Name:     "设计幂等流程",
			APIName:  fmt.Sprintf("design_idem_flow_%d", suffix),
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
		nodeIDs := func(nodes []FlowNodeDTO) map[string]int64 {
			out := make(map[string]int64, len(nodes))
			for _, node := range nodes {
				out[node.NodeKey] = node.ID
			}
			return out
		}
		assertSameNodeIDs := func(label string, want map[string]int64, nodes []FlowNodeDTO) error {
			got := nodeIDs(nodes)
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
		payloadFromDetail := func(detail *DefinitionDetail) SaveDefinitionDesignInput {
			name := detail.Definition.Name
			icon := detail.Definition.Icon
			description := detail.Definition.Description
			groupID := detail.Definition.GroupID
			flowType := detail.Definition.Type
			bgColor := detail.Definition.BgColor
			return SaveDefinitionDesignInput{
				Name:        &name,
				Icon:        &icon,
				Description: &description,
				GroupID:     &groupID,
				Type:        &flowType,
				BgColor:     &bgColor,
				FormJSON:    JSONMap(cloneJSONValue(detail.FormJSON).(map[string]any)),
				FillJSON:    JSONMap(cloneJSONValue(detail.FillJSON).(map[string]any)),
				FlowJSON:    JSONList(cloneJSONValue(detail.FlowJSON).([]map[string]any)),
			}
		}

		detail, err := GetDefinitionDetail(tx, flowID)
		if err != nil {
			return err
		}
		if len(detail.Nodes) != 3 {
			return fmt.Errorf("initial nodes = %d, want 3", len(detail.Nodes))
		}
		initialIDs := nodeIDs(detail.Nodes)
		initialVersions, err := versionCount()
		if err != nil {
			return err
		}
		if initialVersions != 1 {
			return fmt.Errorf("initial versions = %d, want 1", initialVersions)
		}

		firstPayload := payloadFromDetail(detail)
		firstSaved, err := SaveDefinitionDesign(tx, actor, flowID, firstPayload)
		if err != nil {
			return err
		}
		afterFirstVersions, err := versionCount()
		if err != nil {
			return err
		}
		if afterFirstVersions != initialVersions {
			return fmt.Errorf("unchanged full payload versions = %d, want %d", afterFirstVersions, initialVersions)
		}
		if err := assertSameNodeIDs("unchanged full payload", initialIDs, firstSaved.Nodes); err != nil {
			return err
		}

		secondPayload := payloadFromDetail(firstSaved)
		secondSaved, err := SaveDefinitionDesign(tx, actor, flowID, secondPayload)
		if err != nil {
			return err
		}
		afterSecondVersions, err := versionCount()
		if err != nil {
			return err
		}
		if afterSecondVersions != initialVersions {
			return fmt.Errorf("repeated unchanged payload versions = %d, want %d", afterSecondVersions, initialVersions)
		}
		if err := assertSameNodeIDs("repeated unchanged payload", initialIDs, secondSaved.Nodes); err != nil {
			return err
		}

		changedFlow := JSONList(cloneJSONValue(secondSaved.FlowJSON).([]map[string]any))
		for _, node := range changedFlow {
			if firstString(node, "nodeId") == "approval" {
				node["nodeName"] = "审批-变更"
			}
		}
		changedPayload := payloadFromDetail(secondSaved)
		changedPayload.FlowJSON = changedFlow
		changedSaved, err := SaveDefinitionDesign(tx, actor, flowID, changedPayload)
		if err != nil {
			return err
		}
		afterChangedVersions, err := versionCount()
		if err != nil {
			return err
		}
		if afterChangedVersions != initialVersions+1 {
			return fmt.Errorf("changed flow versions = %d, want %d", afterChangedVersions, initialVersions+1)
		}
		changedNodeName := ""
		for _, node := range changedSaved.Nodes {
			if node.NodeKey == "approval" {
				changedNodeName = node.Name
			}
		}
		if changedNodeName != "审批-变更" {
			return fmt.Errorf("changed approval node name = %q, want 审批-变更", changedNodeName)
		}
		changedIDs := nodeIDs(changedSaved.Nodes)

		repeatChanged, err := SaveDefinitionDesign(tx, actor, flowID, payloadFromDetail(changedSaved))
		if err != nil {
			return err
		}
		afterRepeatChangedVersions, err := versionCount()
		if err != nil {
			return err
		}
		if afterRepeatChangedVersions != afterChangedVersions {
			return fmt.Errorf("repeated changed payload versions = %d, want %d", afterRepeatChangedVersions, afterChangedVersions)
		}
		if err := assertSameNodeIDs("repeated changed payload", changedIDs, repeatChanged.Nodes); err != nil {
			return err
		}
		return rollback
	})
	if err != nil && !errors.Is(err, rollback) {
		t.Fatalf("definition design idempotency test error = %v", err)
	}
}
