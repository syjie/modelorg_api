package entity

import (
	"testing"
)

func TestMergeRelationWritebackPreservesExistingMappings(t *testing.T) {
	existing := map[string]any{
		"amount": map[string]any{
			"source_field": "source_amount",
			"overwrite":    true,
		},
	}
	incoming := map[string]any{
		"operations": []any{
			map[string]any{"source": "source_name", "target": "name"},
		},
	}
	merged := mergeRelationWriteback(existing, incoming)
	if _, ok := merged["amount"]; !ok {
		t.Fatalf("existing mapping was removed: %#v", merged)
	}
	if _, ok := merged["operations"]; !ok {
		t.Fatalf("incoming operations were not merged: %#v", merged)
	}
}
