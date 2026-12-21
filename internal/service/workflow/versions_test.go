package workflow

import (
	"testing"

	"modelorg-api/internal/model"
)

func TestShouldCreateDefinitionVersion(t *testing.T) {
	cases := []struct {
		name        string
		changeCount int
		source      string
		want        bool
	}{
		{name: "save without changes", changeCount: 0, source: model.FlowDesignVersionSourceSave, want: false},
		{name: "save with changes", changeCount: 1, source: model.FlowDesignVersionSourceSave, want: true},
		{name: "rollback without changes", changeCount: 0, source: model.FlowDesignVersionSourceRollback, want: true},
		{name: "rollback with changes", changeCount: 2, source: model.FlowDesignVersionSourceRollback, want: true},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			if got := shouldCreateDefinitionVersion(tt.changeCount, tt.source); got != tt.want {
				t.Fatalf("shouldCreateDefinitionVersion(%d, %q) = %v, want %v",
					tt.changeCount, tt.source, got, tt.want)
			}
		})
	}
}
