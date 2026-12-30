package entity

import "testing"

func TestMasterDetailRelationTypes(t *testing.T) {
	for _, relationType := range []string{
		"master_detail", "masterDetail", "subform",
	} {
		if !IsMasterDetailRelationType(relationType) {
			t.Fatalf("%q must be recognized as master-detail", relationType)
		}
		if normalizeRelationType(relationType) != RelationTypeMasterDetail {
			t.Fatalf("%q must normalize to %q", relationType, RelationTypeMasterDetail)
		}
	}
	for _, relationType := range []string{"lookup", "", "other"} {
		if IsMasterDetailRelationType(relationType) {
			t.Fatalf("%q must not be recognized as master-detail", relationType)
		}
	}
}
