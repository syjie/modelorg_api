package workflow

import (
	"bytes"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"modelorg-api/internal/model"
	"modelorg-api/internal/service/entity"

	"github.com/xuri/excelize/v2"
)

func TestDesignerFieldImportAndReferencesAgainstPostgres(t *testing.T) {
	tx := openAdvancedFlowTestDB(t).Begin()
	defer tx.Rollback()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(tx.Error)
	suffix := time.Now().UnixNano()
	user := model.User{Username: fmt.Sprintf("field_%d", suffix), Nickname: "字段工作台", Status: model.UserStatusEnabled, DeptID: 1, IsSuper: true}
	check(tx.Create(&user).Error)
	actor := Actor{UID: user.ID, DeptID: 1, IsSuper: true}
	template, err := entity.BuildDefinitionImportTemplate()
	check(err)
	book, err := excelize.OpenReader(bytes.NewReader(template.Data))
	check(err)
	const sheet = "实体定义"
	for i := 29; i >= 6; i-- {
		check(book.RemoveRow(sheet, i))
	}
	check(book.SetCellStr(sheet, "C2", fmt.Sprintf("approval_import_%d", suffix)))
	data, err := book.WriteToBuffer()
	check(err)
	check(book.Close())
	preview, err := entity.PreviewDefinition(tx, template.Filename, bytes.NewReader(data.Bytes()))
	check(err)
	if len(preview.Fields) != 1 {
		t.Fatalf("unexpected preview: %+v", preview)
	}
	edits := &entity.DefinitionImportEdits{Fields: []entity.DefinitionImportFieldEdits{{Row: preview.Fields[0].Row, Field: "amount", Label: "金额", TypeLabel: "数字"}}}
	imported, err := entity.ImportDefinition(tx, user.ID, template.Filename, bytes.NewReader(data.Bytes()), edits)
	check(err)
	id := imported.EntityID
	if _, err = entity.ImportDefinition(tx, user.ID, template.Filename, bytes.NewReader(data.Bytes()), edits); !errors.Is(err, entity.ErrAPINameExists) {
		t.Fatalf("duplicate import: %v", err)
	}
	detail, err := entity.GetEntity(tx, id)
	check(err)
	if detail.Entity.Status != model.EntityStatusDraft || len(detail.Fields) != 1 || detail.Fields[0].Field != "amount" || detail.Fields[0].Type != "number" {
		t.Fatalf("unexpected imported definition: %+v", detail)
	}
	original := detail.Fields[0]
	copyInput := entity.FieldInput{Field: original.Field, Label: "备用金额", Type: original.Type, PropsJSON: original.PropsJSON}
	batch, err := entity.PreviewFields(tx, id, []entity.FieldInput{copyInput})
	check(err)
	if batch.Valid {
		t.Fatal("duplicate accepted")
	}
	copyInput.Field = "other_amount"
	copied, err := entity.BatchAddFields(tx, user.ID, id, []entity.FieldInput{copyInput})
	check(err)
	if len(copied) != 1 || copied[0].ID == original.ID {
		t.Fatal("field ID reused")
	}
	_, err = entity.SaveLayout(tx, user.ID, id, "detail", entity.SaveLayoutInput{Name: "金额详情", SchemaJSON: map[string]any{"fields": []any{
		map[string]any{"field": "title", "visible": true, "width": "full"},
		map[string]any{"field": "other_amount", "visible": true, "width": "full"},
		map[string]any{"field": "amount", "visible": true, "width": "full"},
	}}})
	check(err)
	result, err := entity.ValidateEntityDesign(tx, id, nil)
	check(err)
	if !result.Valid {
		t.Fatalf("layout with built-in title should pass preflight: %+v", result.Issues)
	}
	_, err = entity.PublishEntity(tx, tx, user.ID, id, false)
	check(err)
	expected := map[int64]string{}
	for i := 0; i < 2; i++ {
		flow, err := CreateDefinition(tx, actor, CreateDefinitionInput{Name: fmt.Sprintf("金额引用%d", i), APIName: fmt.Sprintf("ref_%d_%d", suffix, i), FormMode: model.FlowFormModeReference, EntityID: id, Type: model.FlowKindApproval})
		check(err)
		flowID := flow.Definition.ID
		review := map[string]any{"handlerType": 3, "assigneeList": []any{map[string]any{"type": 1, "targetId": user.ID}}}
		nodes := JSONList{{"nodeId": "start", "nodeType": 1, "nodeName": "发起", "nodeTo": []string{"review"}}}
		if i == 0 {
			nodes[0]["nodeTo"] = []string{"gate"}
			nodes = append(nodes, map[string]any{"nodeId": "gate", "nodeType": 3, "nodeName": "金额判断", "nodeTo": []string{"review", "end"},
				"nodeProperty": map[string]any{"defaultTransitionNodeId": "end", "groupConditions": []any{map[string]any{"groupId": "high", "weight": 0, "condRelation": true, "targetNodeId": "review", "conditionList": []any{map[string]any{"field": "amount", "op": "gt", "value": "5000"}}}}}})
			expected[flowID] = "gate"
		} else {
			review["fieldPrems"] = []any{map[string]any{"fieldId": "amount", "perm": "R"}}
			expected[flowID] = "review"
		}
		nodes = append(nodes, map[string]any{"nodeId": "review", "nodeType": 4, "nodeName": "审批", "nodeTo": []string{"end"}, "nodeProperty": review}, map[string]any{"nodeId": "end", "nodeType": 99, "nodeName": "结束"})
		_, err = SaveDefinitionDesign(tx, actor, flowID, SaveDefinitionDesignInput{FormJSON: JSONMap{"rule": []any{map[string]any{"type": "number", "field": "amount", "title": "金额"}}}, FillJSON: JSONMap{}, FlowJSON: nodes})
		check(err)
		_, err = PublishDefinition(tx, actor, flowID)
		check(err)
	}
	refs, err := entity.CollectEntityReferences(tx, id, "amount")
	check(err)
	layout := false
	for _, ref := range refs.References {
		if !ref.Blocking || ref.FieldID != original.ID {
			continue
		}
		if ref.Source == entity.ReferenceSourceLayout {
			layout = true
		}
		if ref.Source != entity.ReferenceSourceFlow || !strings.HasPrefix(ref.Path, "flow_json[") {
			continue
		}
		jump, err := url.Parse(ref.JumpURL)
		check(err)
		node, ok := expected[ref.SourceID]
		if ok && jump.Query().Get("node") == node && jump.Query().Get("property") == ref.Path && jump.Query().Get("field") == "amount" {
			delete(expected, ref.SourceID)
		}
	}
	if !layout || len(expected) > 0 {
		t.Fatalf("missing layout=%v flow nodes=%v references=%+v", !layout, expected, refs.References)
	}
	// 移除布局引用，确认流程自身就足以阻止直接停用。
	_, err = entity.SaveLayout(tx, user.ID, id, "detail", entity.SaveLayoutInput{Name: "精简详情", SchemaJSON: map[string]any{
		"fields": []any{map[string]any{"field": "other_amount", "visible": true, "width": "full"}},
	}})
	check(err)
	refs, err = entity.CollectEntityReferences(tx, id, "amount")
	check(err)
	if !refs.Blocking["amount"] {
		t.Fatal("workflow dependencies were lost after layout removal")
	}
	for _, ref := range refs.References {
		if ref.Blocking && ref.Source != entity.ReferenceSourceFlow {
			t.Fatalf("unrelated blocker after layout removal: %+v", ref)
		}
	}
	if err := entity.DisableField(tx, user.ID, original.ID); !errors.Is(err, entity.ErrFieldInUse) {
		t.Fatalf("disable was not blocked: %v", err)
	}
	if err := entity.OfflineEntity(tx, user.ID, id); !errors.Is(err, entity.ErrEntityInUse) {
		t.Fatalf("offline was not blocked: %v", err)
	}
	detail, err = entity.GetEntity(tx, id)
	check(err)
	if detail.Entity.Status != model.EntityStatusPublished || detail.Fields[0].Status != model.FieldStatusEnabled {
		t.Fatal("rejected write changed the live definition")
	}
}
