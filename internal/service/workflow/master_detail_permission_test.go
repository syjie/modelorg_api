package workflow

import (
	"errors"
	"testing"

	"modelorg-api/internal/model"
	"modelorg-api/internal/service/entity"
)

func TestEnforceMasterDetailNodePermissions(t *testing.T) {
	detail := &entity.EntityDetail{
		Fields: []model.EntityField{{
			ID:     10,
			Field:  "items",
			Type:   "masterDetail",
			Status: model.FieldStatusEnabled,
		}},
		Relations: []model.EntityRelation{{
			ID:             20,
			Type:           "master_detail",
			FieldID:        10,
			TargetEntityID: 30,
		}},
	}
	changes := []entity.MasterDetailChange{{
		RelationID: 20,
		Rows: []entity.MasterDetailRow{
			{Operation: "create", ClientRowID: "tmp"},
		},
	}}
	readOnly := &FlowNodeDTO{
		NodeKey: "approve",
		NodePropertyJSON: map[string]any{
			"fieldPrems": []any{
				map[string]any{"fieldId": "items", "perm": "R"},
			},
		},
	}
	if err := enforceMasterDetailNodePermissions(
		readOnly, detail, changes,
	); !errors.Is(err, ErrFieldPermissionDenied) {
		t.Fatalf("read-only relation error = %v", err)
	}
	editable := &FlowNodeDTO{
		NodeKey: "approve",
		NodePropertyJSON: map[string]any{
			"fieldPrems": []any{
				map[string]any{"fieldId": "items", "perm": "E"},
			},
		},
	}
	if err := enforceMasterDetailNodePermissions(
		editable, detail, changes,
	); err != nil {
		t.Fatalf("editable relation error = %v", err)
	}
	noop := []entity.MasterDetailChange{{
		RelationID: 20,
		Rows:       []entity.MasterDetailRow{},
	}}
	if err := enforceMasterDetailNodePermissions(
		readOnly, detail, noop,
	); err != nil {
		t.Fatalf("empty rows should be a no-op: %v", err)
	}
	for _, legacyType := range []string{"masterDetail", "subform"} {
		legacy := *detail
		legacy.Relations = []model.EntityRelation{{
			ID:             20,
			Type:           legacyType,
			FieldID:        10,
			TargetEntityID: 30,
		}}
		if err := enforceMasterDetailNodePermissions(
			readOnly, &legacy, changes,
		); !errors.Is(err, ErrFieldPermissionDenied) {
			t.Fatalf(
				"legacy relation type %q must enforce node permission: %v",
				legacyType, err,
			)
		}
	}
}
