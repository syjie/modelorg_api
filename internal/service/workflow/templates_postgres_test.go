package workflow

import (
	"errors"
	"os"
	"testing"

	"modelorg-api/internal/model"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestFlowTemplateVersionsAndSharing(t *testing.T) {
	dsn := os.Getenv("FLOW_TEST_DB_DSN")
	if dsn == "" {
		t.Skip("FLOW_TEST_DB_DSN not set")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	tx := db.Begin()
	defer tx.Rollback()
	owner, reader := Actor{UID: 51001}, Actor{UID: 51002}
	role := model.Role{Name: "模板验收", Code: "template_review", Status: 1}
	if err := tx.Create(&role).Error; err != nil {
		t.Fatal(err)
	}
	if err := tx.Create(&model.UserRole{UserID: reader.UID, RoleID: role.ID}).Error; err != nil {
		t.Fatal(err)
	}
	input := TemplateInput{Name: "费用", Kind: "fields", Definition: templateTestFragment()}
	original, err := SaveTemplate(tx, owner, 0, input)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := GetTemplate(tx, reader, original.ID, 1); !errors.Is(err, ErrNoPermission) {
		t.Fatalf("private read: %v", err)
	}
	input.RoleIDs = []int64{role.ID}
	input.Revision = 1
	if _, err := SaveTemplate(tx, owner, original.ID, input); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveTemplate(tx, owner, original.ID, input); !errors.Is(err, ErrStateConflict) {
		t.Fatalf("stale write: %v", err)
	}
	if _, err := SaveTemplate(tx, reader, original.ID, input); !errors.Is(err, ErrNoPermission) {
		t.Fatalf("shared write: %v", err)
	}
	copied, err := CopyTemplate(tx, reader, original.ID, 1, "副本")
	if err != nil || copied.CreateUID != reader.UID || len(copied.RoleIDsJSON) != 0 || copied.ID == original.ID {
		t.Fatalf("copy: %+v %v", copied, err)
	}
	input.Revision = 2
	input.Disabled = true
	if _, err := SaveTemplate(tx, owner, original.ID, input); err != nil {
		t.Fatal(err)
	}
	if _, err := GetTemplate(tx, reader, original.ID, 1); !errors.Is(err, ErrNoPermission) {
		t.Fatalf("disabled read: %v", err)
	}
	if _, err := GetTemplate(tx, reader, copied.ID, 1); err != nil {
		t.Fatal(err)
	}
}

func templateTestFragment() map[string]any {
	return map[string]any{"items": []any{map[string]any{
		"field": "amount", "fields": []any{map[string]any{"field": "amount", "type": "number"}},
		"rules": []any{}, "formulas": []any{},
	}}}
}

func TestTemplateNumericNodeTypes(t *testing.T) {
	for kind, nodeType := range map[string]int{"nodes": FlowNodeTypeNumApproval, "branch": FlowNodeTypeNumCondition} {
		node := map[string]any{"nodeId": "review", "nodeType": nodeType, "nodeName": "审批"}
		if err := validateTemplateFragment(kind, map[string]any{"items": []any{node}}); err != nil {
			t.Fatal(err)
		}
		if node["type"] != nodeTypeStringFromNum(nodeType) || node["nodeTo"] == nil {
			t.Fatalf("incomplete template node: %+v", node)
		}
	}
}

func TestFlowTemplateRejectsRuntimeData(t *testing.T) {
	for _, key := range []string{"record_id", "instance_id", "sample_data", "records", "columns_restricted"} {
		fragment := templateTestFragment()
		item := fragment["items"].([]any)[0].(map[string]any)
		item["fields"].([]any)[0].(map[string]any)["props"] = map[string]any{key: 5}
		if err := validateTemplateFragment("fields", fragment); err == nil {
			t.Fatalf("accepted %s", key)
		}
	}
}
