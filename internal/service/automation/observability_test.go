package automation

import (
	"testing"

	"modelorg-api/internal/model"
	"modelorg-api/internal/service/entity"
)

func TestAutomationSampleValuesNormalizesSharedAliases(t *testing.T) {
	fields := []model.EntityField{
		{Field: "owner", Type: "lookup", Status: model.FieldStatusEnabled},
		{Field: "secret", Type: "lookup", Status: model.FieldStatusEnabled},
		{Field: "reviewer", Type: "member", Status: model.FieldStatusEnabled},
	}
	policy := entity.RuntimeFieldPolicy{
		Restricts: true,
		Access: map[string]string{
			"owner":    entity.FieldAccessRead,
			"secret":   entity.FieldAccessHidden,
			"reviewer": entity.FieldAccessRead,
		},
	}
	values := automationSampleValues(fields, policy, map[string]any{
		"owner_id":    5,
		"secret_id":   9,
		"reviewer":    7,
		"reviewer_id": 8,
	})
	if values["owner"] != int64(5) || values["owner_id"] != int64(5) {
		t.Fatalf("lookup aliases = %#v/%#v, want 5/5", values["owner"], values["owner_id"])
	}
	if values["reviewer"] != int64(7) || values["reviewer_id"] != int64(7) {
		t.Fatalf("member aliases = %#v/%#v, want 7/7", values["reviewer"], values["reviewer_id"])
	}
	for _, key := range []string{"secret", "secret_id"} {
		if _, exists := values[key]; exists {
			t.Fatalf("hidden lookup leaked through sample alias %q", key)
		}
	}
}
