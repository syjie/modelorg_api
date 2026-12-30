package workflow

import (
	"testing"

	"modelorg-api/internal/pkg/jsoncodec"
	"modelorg-api/internal/service/entity"
)

func TestFlowInstanceRequestDigestChangesWithPayload(t *testing.T) {
	actor := Actor{UID: 7, DeptID: 3}
	base := CreateInstanceInput{
		Data:      map[string]any{"name": "原值"},
		RequestID: "flow-req",
	}
	first, err := flowInstanceRequestDigest(11, actor, base)
	if err != nil {
		t.Fatalf("digest first: %v", err)
	}
	reordered := CreateInstanceInput{
		Data:      map[string]any{"name": "原值"},
		RequestID: "flow-req",
	}
	second, err := flowInstanceRequestDigest(11, actor, reordered)
	if err != nil {
		t.Fatalf("digest second: %v", err)
	}
	if first != second {
		t.Fatal("equivalent map insertion order must keep digest stable")
	}
	changed := CreateInstanceInput{
		Data:      map[string]any{"name": "新值"},
		RequestID: "flow-req",
		Details: MasterDetailChanges{
			Present: true,
			Items: []entity.MasterDetailChange{{
				RelationID: 9,
				Rows: []entity.MasterDetailRow{{
					Operation:   "create",
					ClientRowID: "tmp",
					Fields:      map[string]any{"amount": 10},
				}},
			}},
		},
	}
	third, err := flowInstanceRequestDigest(11, actor, changed)
	if err != nil {
		t.Fatalf("digest changed: %v", err)
	}
	if first == third {
		t.Fatal("changed details must change the flow request digest")
	}
}

func TestMasterDetailChangesTracksExplicitEmptyArray(t *testing.T) {
	var input ApproveInput
	if err := jsoncodec.Unmarshal(
		[]byte(`{"fields":{},"details":[]}`), &input,
	); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !input.Details.Present || input.Details.HasChanges() {
		t.Fatalf("details presence = %+v", input.Details)
	}
	if input.Details.Values() == nil {
		t.Fatal("explicit empty details must yield a non-nil slice")
	}
	var nullInput ApproveInput
	if err := jsoncodec.Unmarshal(
		[]byte(`{"fields":{},"details":null}`), &nullInput,
	); err != nil {
		t.Fatalf("decode null: %v", err)
	}
	if !nullInput.Details.Present || nullInput.Details.Values() == nil {
		t.Fatalf("null details must stay present: %+v", nullInput.Details)
	}
	var omitted ApproveInput
	if err := jsoncodec.Unmarshal(
		[]byte(`{"fields":{}}`), &omitted,
	); err != nil {
		t.Fatalf("decode omitted: %v", err)
	}
	if omitted.Details.Present {
		t.Fatalf("omitted details marked present: %+v", omitted.Details)
	}
	if omitted.Details.Values() != nil {
		t.Fatalf("omitted details must stay nil: %+v", omitted.Details)
	}
}

func TestFlowIdempotencyDigestsIgnoreMutableActorContext(t *testing.T) {
	input := CreateInstanceInput{
		Data:      map[string]any{"name": "同名"},
		RequestID: "same-request",
		Details: MasterDetailChanges{
			Present: true,
			Items:   []entity.MasterDetailChange{},
		},
	}
	first, err := flowInstanceRequestDigest(
		11, Actor{UID: 7, DeptID: 3, IsSuper: false}, input,
	)
	if err != nil {
		t.Fatalf("first digest: %v", err)
	}
	second, err := flowInstanceRequestDigest(
		11, Actor{UID: 7, DeptID: 99, IsSuper: true}, input,
	)
	if err != nil {
		t.Fatalf("second digest: %v", err)
	}
	if first != second {
		t.Fatal("summary must not depend on mutable department or super-admin state")
	}

	actionFirst, err := flowActionRequestDigest(
		"approve", 20, 30,
		Actor{UID: 7, DeptID: 3, IsSuper: false},
		ApproveInput{Comment: "同意"},
		true,
	)
	if err != nil {
		t.Fatalf("action first digest: %v", err)
	}
	actionSecond, err := flowActionRequestDigest(
		"approve", 20, 30,
		Actor{UID: 7, DeptID: 99, IsSuper: true},
		ApproveInput{Comment: "同意"},
		true,
	)
	if err != nil {
		t.Fatalf("action second digest: %v", err)
	}
	if actionFirst != actionSecond {
		t.Fatal("action summary must not depend on mutable actor context")
	}

	withoutPresent, err := flowInstanceRequestDigest(
		11, Actor{UID: 7}, CreateInstanceInput{
			Data:      map[string]any{"name": "同名"},
			RequestID: "same-request",
		},
	)
	if err != nil {
		t.Fatalf("digest without details presence: %v", err)
	}
	if first == withoutPresent {
		t.Fatal("explicit empty details must change the request digest")
	}
}
