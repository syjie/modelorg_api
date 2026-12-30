package entity

import (
	"testing"

	"modelorg-api/internal/model"
	"modelorg-api/internal/rules"
)

func TestVisibleRuntimeRulesKeepsTargetlessJumpForRestrictedUser(t *testing.T) {
	fields := []model.EntityField{
		{Field: "amount", Status: model.FieldStatusEnabled},
		{Field: "secret", Status: model.FieldStatusEnabled},
	}
	visibility := NewFieldVisibility(RuntimeFieldPolicy{
		Restricts: true,
		Access: map[string]string{
			"amount": FieldAccessRead,
			"secret": FieldAccessHidden,
		},
	}, fields)
	ruleList := []rules.Rule{
		{
			ID: "jump", Enabled: true,
			When: rules.Condition{Field: "amount", Op: "gt", Value: 1},
			Then: []rules.Action{{Action: rules.ActionJump, Value: "/detail"}},
		},
		{
			ID: "reveal_secret", Enabled: true,
			When: rules.Condition{Field: "amount", Op: "gt", Value: 1},
			Then: []rules.Action{
				{Target: "secret", Action: rules.ActionVisible, Value: true},
			},
		},
	}
	filtered := visibleRuntimeRules(ruleList, visibility)
	if len(filtered) != 1 || filtered[0].ID != "jump" {
		t.Fatalf("visible runtime rules = %+v, want only targetless jump", filtered)
	}
}
