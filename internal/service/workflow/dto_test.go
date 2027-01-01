package workflow

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"modelorg-api/internal/model"
)

func flowTaskForTest(instanceID int64, version int, nodeKey string, assignee int64, status int, current bool) model.FlowTask {
	return model.FlowTask{
		ID:          1,
		InstanceID:  instanceID,
		NodeKey:     nodeKey,
		AssigneeUID: assignee,
		Status:      status,
		IsCurrent:   current,
		Version:     version,
	}
}

func TestComputePermissions(t *testing.T) {
	nodes := []FlowNodeDTO{
		{NodeKey: "approval", Name: "审批", Type: model.FlowNodeTypeApproval},
		{NodeKey: "handle", Name: "办理", Type: model.FlowNodeTypeHandle},
		{NodeKey: "strict", Name: "不可驳回", Type: model.FlowNodeTypeApproval, SettingsJSON: &NodeSettings{AllowReject: boolPtr(false)}},
	}

	t.Run("draft applicant", func(t *testing.T) {
		inst := &model.FlowInstance{ID: 1, Status: model.FlowInstanceStatusDraft, ApplicantUID: 10, Version: 1}
		p := ComputePermissions(inst, nodes, nil, 10, false)
		if p.CanHandle || p.CanApprove || p.CanReject || p.CanWithdraw || p.CanResubmit || p.CanPause || p.CanUrge || p.CanClose {
			t.Fatalf("draft permissions should be all false: %+v", p)
		}
	})

	t.Run("running applicant can manage but not approve", func(t *testing.T) {
		inst := &model.FlowInstance{
			ID: 1, Status: model.FlowInstanceStatusRunning, CurrentNodeKey: "approval",
			ApplicantUID: 10, Version: 1,
		}
		tasks := []model.FlowTask{flowTaskForTest(1, 1, "approval", 20, model.FlowTaskStatusPending, true)}
		p := ComputePermissions(inst, nodes, tasks, 10, false)
		if p.CanHandle || p.CanApprove || p.CanReject {
			t.Fatalf("applicant is not assignee and must not approve: %+v", p)
		}
		if !p.CanWithdraw || !p.CanPause || !p.CanUrge || !p.CanClose {
			t.Fatalf("applicant management permissions missing: %+v", p)
		}
		if p.CanResubmit {
			t.Fatalf("running instance cannot resubmit: %+v", p)
		}
	})

	t.Run("super can manage but not approve unassigned", func(t *testing.T) {
		inst := &model.FlowInstance{
			ID: 1, Status: model.FlowInstanceStatusRunning, CurrentNodeKey: "approval",
			ApplicantUID: 10, Version: 1,
		}
		tasks := []model.FlowTask{flowTaskForTest(1, 1, "approval", 20, model.FlowTaskStatusPending, true)}
		p := ComputePermissions(inst, nodes, tasks, 99, true)
		if p.CanHandle || p.CanApprove || p.CanReject {
			t.Fatalf("super must not approve unassigned task: %+v", p)
		}
		if !p.CanWithdraw || !p.CanPause || !p.CanUrge || !p.CanClose {
			t.Fatalf("super management permissions missing: %+v", p)
		}
	})

	t.Run("assignee can approve and reject", func(t *testing.T) {
		inst := &model.FlowInstance{
			ID: 1, Status: model.FlowInstanceStatusRunning, CurrentNodeKey: "approval",
			ApplicantUID: 10, Version: 2,
		}
		tasks := []model.FlowTask{flowTaskForTest(1, 2, "approval", 20, model.FlowTaskStatusPending, true)}
		p := ComputePermissions(inst, nodes, tasks, 20, false)
		if !p.CanHandle || !p.CanApprove || !p.CanReject {
			t.Fatalf("assignee permissions missing: %+v", p)
		}
		if p.CanWithdraw || p.CanClose || p.CanPause || p.CanUrge || p.CanResubmit {
			t.Fatalf("assignee should not manage instance: %+v", p)
		}
	})

	t.Run("allow_reject false blocks reject", func(t *testing.T) {
		inst := &model.FlowInstance{
			ID: 1, Status: model.FlowInstanceStatusRunning, CurrentNodeKey: "strict",
			ApplicantUID: 10, Version: 1,
		}
		tasks := []model.FlowTask{flowTaskForTest(1, 1, "strict", 20, model.FlowTaskStatusPending, true)}
		p := ComputePermissions(inst, nodes, tasks, 20, false)
		if !p.CanHandle || !p.CanApprove || p.CanReject {
			t.Fatalf("strict node permissions = %+v", p)
		}
	})

	t.Run("handle node can complete but cannot approve or reject", func(t *testing.T) {
		inst := &model.FlowInstance{
			ID: 1, Status: model.FlowInstanceStatusRunning, CurrentNodeKey: "handle",
			ApplicantUID: 10, Version: 1,
		}
		tasks := []model.FlowTask{flowTaskForTest(1, 1, "handle", 20, model.FlowTaskStatusPending, true)}
		p := ComputePermissions(inst, nodes, tasks, 20, false)
		if !p.CanHandle || p.CanApprove || p.CanReject {
			t.Fatalf("handle node permissions = %+v", p)
		}
	})

	t.Run("paused blocks handle and manage actions", func(t *testing.T) {
		inst := &model.FlowInstance{
			ID: 1, Status: model.FlowInstanceStatusRunning, CurrentNodeKey: "approval",
			ApplicantUID: 10, Version: 1, Paused: true,
		}
		tasks := []model.FlowTask{flowTaskForTest(1, 1, "approval", 20, model.FlowTaskStatusPending, true)}
		assignee := ComputePermissions(inst, nodes, tasks, 20, false)
		if assignee.CanHandle || assignee.CanApprove || assignee.CanReject {
			t.Fatalf("paused assignee permissions = %+v", assignee)
		}
		applicant := ComputePermissions(inst, nodes, tasks, 10, false)
		if applicant.CanPause || applicant.CanUrge || applicant.CanHandle {
			t.Fatalf("paused applicant permissions = %+v", applicant)
		}
		if !applicant.CanWithdraw || !applicant.CanClose {
			t.Fatalf("paused applicant should still withdraw/close: %+v", applicant)
		}
	})

	t.Run("rejected applicant can resubmit/withdraw/close", func(t *testing.T) {
		inst := &model.FlowInstance{ID: 1, Status: model.FlowInstanceStatusRejected, ApplicantUID: 10, Version: 1}
		p := ComputePermissions(inst, nodes, nil, 10, false)
		if !p.CanResubmit || !p.CanWithdraw || !p.CanClose {
			t.Fatalf("rejected applicant permissions = %+v", p)
		}
		if p.CanHandle || p.CanPause || p.CanUrge {
			t.Fatalf("rejected permissions should not handle/pause/urge: %+v", p)
		}
		other := ComputePermissions(inst, nodes, nil, 20, false)
		if other.CanResubmit {
			t.Fatalf("non-applicant must not resubmit: %+v", other)
		}
		super := ComputePermissions(inst, nodes, nil, 99, true)
		if super.CanResubmit {
			t.Fatalf("super must not resubmit: %+v", super)
		}
	})

	t.Run("closed has no permissions", func(t *testing.T) {
		inst := &model.FlowInstance{ID: 1, Status: model.FlowInstanceStatusClosed, ApplicantUID: 10, Version: 1}
		p := ComputePermissions(inst, nodes, nil, 10, true)
		if p != (FlowPermissions{}) {
			t.Fatalf("closed permissions = %+v, want zero", p)
		}
	})

	t.Run("stale version or waiting task cannot handle", func(t *testing.T) {
		inst := &model.FlowInstance{
			ID: 1, Status: model.FlowInstanceStatusRunning, CurrentNodeKey: "approval",
			ApplicantUID: 10, Version: 2,
		}
		tasks := []model.FlowTask{
			flowTaskForTest(1, 1, "approval", 20, model.FlowTaskStatusPending, true),
			flowTaskForTest(1, 2, "approval", 20, model.FlowTaskStatusWaiting, true),
		}
		p := ComputePermissions(inst, nodes, tasks, 20, false)
		if p.CanHandle {
			t.Fatalf("stale/waiting task must not allow handle: %+v", p)
		}
	})
}

func boolPtr(v bool) *bool { return &v }

func TestCanViewInstance(t *testing.T) {
	inst := &model.FlowInstance{ID: 1, ApplicantUID: 10}
	tasks := []model.FlowTask{{InstanceID: 1, AssigneeUID: 20}}
	ccs := []model.FlowCc{{InstanceID: 1, UID: 30}}
	cases := []struct {
		name    string
		uid     int64
		isSuper bool
		want    bool
	}{
		{name: "super", uid: 99, isSuper: true, want: true},
		{name: "applicant", uid: 10, want: true},
		{name: "assignee", uid: 20, want: true},
		{name: "cc", uid: 30, want: true},
		{name: "other", uid: 40, want: false},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			if got := CanViewInstance(inst, tasks, ccs, tt.uid, tt.isSuper); got != tt.want {
				t.Fatalf("CanViewInstance = %v, want %v", got, tt.want)
			}
		})
	}
	if CanViewInstance(nil, nil, nil, 1, true) {
		t.Fatal("nil instance must not be visible")
	}
}

func TestWritebackKeyAndEvent(t *testing.T) {
	key, err := NewWritebackKey(12, model.FlowWritebackSubmit, 1)
	if err != nil {
		t.Fatalf("NewWritebackKey error = %v", err)
	}
	if key.String() != "12:submit:1" {
		t.Fatalf("key.String() = %q", key.String())
	}
	if _, err := NewWritebackKey(0, model.FlowWritebackSubmit, 1); !errors.Is(err, ErrWritebackInvalid) {
		t.Fatalf("instance 0 error = %v", err)
	}
	if _, err := NewWritebackKey(1, model.FlowWritebackSubmit, 0); !errors.Is(err, ErrWritebackInvalid) {
		t.Fatalf("version 0 error = %v", err)
	}
	if _, err := NewWritebackKey(1, "resubmit", 1); !errors.Is(err, ErrWritebackInvalid) {
		t.Fatalf("unknown event error = %v", err)
	}

	deduper := NewWritebackDeduper()
	if !deduper.Insert(key) {
		t.Fatal("first insert should succeed")
	}
	if deduper.Insert(key) {
		t.Fatal("duplicate insert should be skipped")
	}
	nextRound, _ := NewWritebackKey(12, model.FlowWritebackSubmit, 2)
	if !deduper.Insert(nextRound) {
		t.Fatal("new version should be a distinct key")
	}
	approveKey, _ := NewWritebackKey(12, model.FlowWritebackApprove, 1)
	if !deduper.Insert(approveKey) {
		t.Fatal("different event should be a distinct key")
	}

	mapping := map[string]string{
		"submit":   model.FlowWritebackSubmit,
		"resubmit": model.FlowWritebackSubmit,
		"approve":  model.FlowWritebackApprove,
		"reject":   model.FlowWritebackReject,
		"withdraw": model.FlowWritebackWithdraw,
		"close":    model.FlowWritebackClose,
	}
	for action, want := range mapping {
		got, ok := WritebackEventForAction(action)
		if !ok || got != want {
			t.Fatalf("WritebackEventForAction(%q) = %q,%v want %q", action, got, ok, want)
		}
	}
	for _, action := range []string{"pause", "resume", "urge", "comment", "transfer", "cc"} {
		if event, ok := WritebackEventForAction(action); ok {
			t.Fatalf("action %q should not writeback, got %q", action, event)
		}
	}
}

func TestFlowDefinitionDTOMarshalFlowJSON(t *testing.T) {
	base := FlowDefinitionDTO{ID: 1, Name: "测试流程", Type: model.FlowKindApproval}

	raw, err := json.Marshal(base)
	if err != nil {
		t.Fatalf("marshal without flow_json error = %v", err)
	}
	var without map[string]any
	if err := json.Unmarshal(raw, &without); err != nil {
		t.Fatalf("unmarshal without flow_json error = %v", err)
	}
	if _, exists := without["flow_json"]; exists {
		t.Fatalf("nil flow_json should be omitted: %s", raw)
	}

	withEmpty := base
	withEmpty.FlowJSON = []map[string]any{}
	raw, err = json.Marshal(withEmpty)
	if err != nil {
		t.Fatalf("marshal empty flow_json error = %v", err)
	}
	var decoded map[string]json.RawMessage
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal empty flow_json error = %v", err)
	}
	flowRaw, exists := decoded["flow_json"]
	if !exists || string(flowRaw) != "[]" {
		t.Fatalf("empty flow_json = %s (exists=%v), want []", flowRaw, exists)
	}
	if _, exists := decoded["form_json"]; exists {
		t.Fatalf("nil form_json should stay omitted: %s", raw)
	}

	withNodes := base
	withNodes.FlowJSON = []map[string]any{{"nodeId": "n1", "nodeType": 4, "nodeName": "审批"}}
	raw, err = json.Marshal(withNodes)
	if err != nil {
		t.Fatalf("marshal nodes flow_json error = %v", err)
	}
	decoded = nil
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal nodes flow_json error = %v", err)
	}
	var nodes []map[string]any
	if err := json.Unmarshal(decoded["flow_json"], &nodes); err != nil {
		t.Fatalf("decode nodes flow_json error = %v", err)
	}
	if len(nodes) != 1 || nodes[0]["nodeId"] != "n1" {
		t.Fatalf("nodes flow_json = %+v", nodes)
	}
}

func TestFlowDefinitionListItemMarshalIncludesListFields(t *testing.T) {
	for _, count := range []int64{0, 3} {
		item := FlowDefinitionListItem{
			FlowDefinitionDTO: FlowDefinitionDTO{ID: 42, Name: "测试"},
			EntityName:        "申请单", NodeCount: count,
		}
		raw, err := json.Marshal(item)
		if err != nil {
			t.Fatal(err)
		}
		var decoded map[string]json.RawMessage
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatal(err)
		}
		if string(decoded["id"]) != "42" || string(decoded["entity_name"]) != `"申请单"` ||
			string(decoded["node_count"]) != fmt.Sprint(count) {
			t.Fatalf("incorrect list row: %s", raw)
		}
		if _, exists := decoded["flow_json"]; exists {
			t.Fatalf("nil flow_json should be omitted: %s", raw)
		}
	}
}
