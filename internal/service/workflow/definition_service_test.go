package workflow

import (
	"strings"
	"testing"
)

func TestGenerateRandomAPIName(t *testing.T) {
	first, err := generateRandomAPIName("flow_private_")
	if err != nil {
		t.Fatalf("generateRandomAPIName: %v", err)
	}
	second, err := generateRandomAPIName("flow_private_")
	if err != nil {
		t.Fatalf("generateRandomAPIName: %v", err)
	}
	if !strings.HasPrefix(first, "flow_private_") {
		t.Fatalf("expected private prefix, got %q", first)
	}
	if !flowAPINameRE.MatchString(first) {
		t.Fatalf("generated name %q does not match API name pattern", first)
	}
	if first == second {
		t.Fatalf("expected distinct generated names, got %q twice", first)
	}
}
