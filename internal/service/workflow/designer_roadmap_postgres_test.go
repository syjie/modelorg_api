package workflow

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"modelorg-api/internal/model"
	"modelorg-api/internal/service/entity"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestStartDuringDraftReleaseAgainstPostgres(t *testing.T) {
	for _, commit := range []bool{false, true} {
		t.Run(fmt.Sprintf("commit_%t", commit), func(t *testing.T) {
			db, dsn := openIsolatedAdvancedFlowTestDB(t)
			starter := openAdvancedRegressionDB(t, dsn)
			_, actor := createAdvancedRegressionActor(t, db, "release_start")
			flow, err := CreateDefinition(db, actor, CreateDefinitionInput{
				Name: "发布同时发起", FormMode: model.FlowFormModeSelf, Type: model.FlowKindApproval,
				Fields: []entity.FieldInput{{Field: "memo", Label: "说明", Type: "input"}},
			})
			if err != nil {
				t.Fatal(err)
			}
			id := flow.Definition.ID
			if _, err := PublishDefinition(db, actor, id); err != nil {
				t.Fatal(err)
			}
			draft, err := GetFlowDraft(db, actor, id, true)
			if err != nil {
				t.Fatal(err)
			}
			input, err := draftInput(draft.DesignJSON)
			if err != nil {
				t.Fatal(err)
			}
			input.FormJSON = JSONMap{"rule": []any{
				map[string]any{"field": "memo", "type": "input", "title": "说明"},
				map[string]any{"field": "extra_note", "type": "input", "title": "额外备注"},
			}}
			revision := DraftRevision{draft.BaseVersionID, draft.Revision}
			next, err := SaveFlowDraft(db, actor, id, FlowDraftInput{DraftRevision: revision, Design: input}, 0)
			if err != nil {
				t.Fatal(err)
			}
			revision.Revision = next.Revision
			plan, err := PreviewFlowDraft(db, actor, id, revision)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			publisher := db.WithContext(ctx).Begin()
			if publisher.Error != nil {
				t.Fatal(publisher.Error)
			}
			defer publisher.Rollback()
			request := DraftReleaseInput{DraftRevision: revision, Fingerprint: plan.Fingerprint, RequestID: "publish-during-start"}
			release, err := PublishFlowDraft(publisher, actor, id, request)
			if err != nil {
				t.Fatal(err)
			}
			var pid int
			if err := publisher.Table("pg_stat_activity").Select("pid").Where("pid = pg_backend_pid()").Scan(&pid).Error; err != nil {
				t.Fatal(err)
			}
			type result struct {
				detail *FlowInstanceDetail
				err    error
			}
			done := make(chan result, 1)
			go func() {
				detail, err := CreateInstance(starter.WithContext(ctx), actor, id, CreateInstanceInput{Data: map[string]any{"memo": "并发申请"}})
				done <- result{detail, err}
			}()
			// 确认发起连接实际被发布事务阻塞，避免仅凭 goroutine 调度推断并发。
			for {
				var waiting int64
				if err := db.WithContext(ctx).Table("pg_stat_activity").Where("? = ANY(pg_blocking_pids(pid))", pid).Count(&waiting).Error; err != nil {
					t.Fatal(err)
				}
				if waiting > 0 {
					break
				}
				select {
				case early := <-done:
					t.Fatalf("start completed before release finished: %v", early.err)
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				case <-time.After(10 * time.Millisecond):
				}
			}
			wantVersion := draft.BaseVersionID
			if commit {
				err = publisher.Commit().Error
				wantVersion = release.VersionID
			} else {
				err = publisher.Rollback().Error
			}
			if err != nil {
				t.Fatal(err)
			}
			got := <-done
			if got.err != nil {
				t.Fatal(got.err)
			}
			var instance model.FlowInstance
			if err := db.First(&instance, got.detail.Instance.ID).Error; err != nil {
				t.Fatal(err)
			}
			table := entity.EntityTableName(flow.Entity.APIName)
			hasColumn := db.Migrator().HasColumn(table, "extra_note")
			hasBinding := strings.Contains(fmt.Sprint(instance.FormSnapshotJSON), "extra_note")
			if instance.FlowVersionID != wantVersion || hasColumn != commit || hasBinding != commit ||
				got.detail.Record["memo"] != "并发申请" || len(got.detail.CurrentTasks) != 1 {
				t.Fatalf("mixed release: version=%d want=%d column=%t binding=%t tasks=%d", instance.FlowVersionID, wantVersion, hasColumn, hasBinding, len(got.detail.CurrentTasks))
			}
			if commit {
				replayed, err := PublishFlowDraft(db, actor, id, request)
				if err != nil || replayed.ID != release.ID {
					t.Fatalf("release retry created another version: %+v %v", replayed, err)
				}
			} else if retained, err := GetFlowDraft(db, actor, id, false); err != nil || retained == nil || retained.Revision != revision.Revision {
				t.Fatalf("rollback lost draft: %+v %v", retained, err)
			}
		})
	}
}

func TestConcurrentDraftPublishAgainstPostgres(t *testing.T) {
	db, dsn := openIsolatedAdvancedFlowTestDB(t)
	other := openAdvancedRegressionDB(t, dsn)
	actor := Actor{UID: 101, IsSuper: true}
	flow, err := CreateDefinition(db, actor, CreateDefinitionInput{
		Name: "并发发布普通单", FormMode: model.FlowFormModeSelf, Type: model.FlowKindNormal,
		Fields: []entity.FieldInput{{Field: "memo", Label: "说明", Type: "input"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	id := flow.Definition.ID
	if _, err := PublishDefinition(db, actor, id); err != nil {
		t.Fatal(err)
	}
	draft, err := GetFlowDraft(db, actor, id, true)
	if err != nil {
		t.Fatal(err)
	}
	input, err := draftInput(draft.DesignJSON)
	if err != nil {
		t.Fatal(err)
	}
	name := "并发发布普通单二版"
	input.Name = &name
	revision := DraftRevision{draft.BaseVersionID, draft.Revision}
	next, err := SaveFlowDraft(db, actor, id, FlowDraftInput{DraftRevision: revision, Design: input, Milestone: true}, 0)
	if err != nil {
		t.Fatal(err)
	}
	revision.Revision = next.Revision
	diff, err := CompareFlowDesigns(db, actor, id, FlowDesignRef{Source: "live"},
		FlowDesignRef{Source: "draft", Revision: revision.Revision})
	if err != nil || len(diff) != 1 || diff[0].Kind != "改名" {
		t.Fatalf("unexpected design diff: %+v %v", diff, err)
	}
	plan, err := PreviewFlowDraft(db, actor, id, revision)
	if err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	for index, connection := range []*gorm.DB{db, other} {
		go func() {
			<-start
			_, err := PublishFlowDraft(connection, actor, id, DraftReleaseInput{
				DraftRevision: revision, Fingerprint: plan.Fingerprint, RequestID: fmt.Sprintf("release-%d", index),
			})
			results <- err
		}()
	}
	close(start)
	first, second := <-results, <-results
	if first != nil {
		first, second = second, first
	}
	if first != nil || !errors.Is(second, entity.ErrVersionConflict) {
		t.Fatalf("expected one success and one conflict: %v, %v", first, second)
	}
	current, err := GetDefinitionDetail(db, id)
	if err != nil || current.Definition.Version != 2 || current.Definition.Name != name {
		t.Fatalf("unexpected live version: %+v %v", current, err)
	}
	if _, err := GetFlowDraft(db, actor, id, true); err != nil {
		t.Fatal(err)
	}
	if _, err := CompareFlowDesigns(other, actor, id, FlowDesignRef{Source: "live"},
		FlowDesignRef{Source: "draft", BaseVersionID: draft.BaseVersionID, Revision: 1}); !errors.Is(err, entity.ErrVersionConflict) {
		t.Fatalf("comparison reused previous baseline: %v", err)
	}
	if _, err := SaveFlowDraft(other, actor, id, FlowDraftInput{
		DraftRevision: DraftRevision{draft.BaseVersionID, 1}, Design: input,
	}, 0); !errors.Is(err, entity.ErrVersionConflict) {
		t.Fatalf("previous draft revision reused: %v", err)
	}
}

func TestFlowDraftPrivateColumnAndRequiredSnapshotAgainstPostgres(t *testing.T) {
	dsn := os.Getenv("FLOW_TEST_DB_DSN")
	if dsn == "" {
		t.Skip("FLOW_TEST_DB_DSN not set")
	}
	db, err := gorm.Open(postgres.New(postgres.Config{DSN: dsn, PreferSimpleProtocol: true}), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatal(err)
	}
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()
	user := model.User{Username: fmt.Sprintf("private_%d", time.Now().UnixNano()), IsSuper: true, Status: model.UserStatusEnabled}
	if err := tx.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	actor := Actor{UID: user.ID, IsSuper: true}
	flow, err := CreateDefinition(tx, actor, CreateDefinitionInput{
		Name: "私有表单版本隔离", FormMode: model.FlowFormModeSelf, Type: model.FlowKindApproval,
		Fields: []entity.FieldInput{{Field: "memo", Type: "input", Label: "原说明"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	id := flow.Definition.ID
	if _, err := PublishDefinition(tx, actor, id); err != nil {
		t.Fatal(err)
	}
	old, err := CreateInstance(tx, actor, id, CreateInstanceInput{Data: map[string]any{"memo": "原值"}})
	if err != nil {
		t.Fatal(err)
	}
	draft, err := GetFlowDraft(tx, actor, id, true)
	if err != nil {
		t.Fatal(err)
	}
	input, err := draftInput(draft.DesignJSON)
	if err != nil {
		t.Fatal(err)
	}
	input.FormJSON = JSONMap{"rule": []any{map[string]any{
		"field": "reason", "type": "input", "title": "新原因",
		"validate": []any{map[string]any{"required": true}},
	}}}
	save := FlowDraftInput{DraftRevision: DraftRevision{draft.BaseVersionID, draft.Revision}, Design: input}
	table := entity.EntityTableName(flow.Entity.APIName)
	for _, invalid := range []bool{true, false} {
		name := "私有表单新版"
		if invalid {
			name = ""
		}
		save.Design.Name = &name
		next, err := SaveFlowDraft(tx, actor, id, save, 0)
		if err != nil {
			t.Fatal(err)
		}
		save.Revision = next.Revision
		plan, err := PreviewFlowDraft(tx, actor, id, save.DraftRevision)
		if err != nil || len(plan.Additions) != 1 || len(plan.Retained) != 1 {
			t.Fatalf("private plan: %+v %v", plan, err)
		}
		if tx.Migrator().HasColumn(table, "reason") {
			t.Fatal("draft or preview created column")
		}
		_, err = PublishFlowDraft(tx, actor, id, DraftReleaseInput{
			DraftRevision: save.DraftRevision, Fingerprint: plan.Fingerprint, RequestID: "private-v2",
		})
		if invalid {
			if !errors.Is(err, ErrDefinitionNameRequired) || tx.Migrator().HasColumn(table, "reason") {
				t.Fatalf("failed release did not roll back: %v", err)
			}
		} else if err != nil {
			t.Fatal(err)
		}
	}
	if !tx.Migrator().HasColumn(table, "memo") || !tx.Migrator().HasColumn(table, "reason") {
		t.Fatal("missing old or new physical column")
	}
	if _, err := CreateInstance(tx, actor, id, CreateInstanceInput{Data: map[string]any{}}); !errors.Is(err, entity.ErrValidateFailed) {
		t.Fatalf("missing V2 required field accepted: %v", err)
	}
	if _, err := CreateInstance(tx, actor, id, CreateInstanceInput{Data: map[string]any{"reason": "已填写"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := ApproveTask(tx, actor, old.Instance.ID, old.CurrentTasks[0].ID, ApproveInput{
		Fields: map[string]any{"memo": "旧单仍可修改"},
	}); err != nil {
		t.Fatal(err)
	}
}

func TestDesignerRoadmapAmountRoutesAgainstPostgres(t *testing.T) {
	tx := openAdvancedFlowTestDB(t).Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()
	suffix := time.Now().UnixNano()
	newActor := func(name string, super bool) Actor {
		t.Helper()
		user := model.User{
			Username: fmt.Sprintf("%s_%d", name, suffix), Nickname: name,
			Status: model.UserStatusEnabled, DeptID: 9101, IsSuper: super,
		}
		if err := tx.Create(&user).Error; err != nil {
			t.Fatal(err)
		}
		return Actor{UID: user.ID, DeptID: user.DeptID, IsSuper: super}
	}
	applicant := newActor("designer", true)
	first := newActor("initial", false)
	reviewer := newActor("reviewer", false)
	main, err := entity.CreateEntity(tx, applicant.UID, entity.CreateInput{
		Name: "验收主记录", APIName: fmt.Sprintf("designer_main_%d", suffix),
		AclMode: model.AclModeAll,
	})
	if err != nil {
		t.Fatal(err)
	}
	fields := []entity.FieldInput{
		{Field: "qty", Label: "数量", Type: "number"},
		{Field: "price", Label: "单价", Type: "number"},
		{Field: "total", Label: "合计", Type: "number", FormulaJSON: map[string]any{
			"expression": "qty * price", "formula_version": 1, "result_type": "number", "scale": 2,
		}},
		{Field: "reviewer", Label: "复核人", Type: "member"},
		{Field: "internal_note", Label: "内部意见", Type: "input"},
		{Field: "category", Label: "类型", Type: "input"},
		{Field: "memo", Label: "说明", Type: "input"},
	}
	var rules []any
	for index, field := range fields {
		field.Sort = index + 1
		if field.Type == "number" {
			field.PropsJSON = map[string]any{"precision": 16, "scale": 2}
		}
		if _, err := entity.AddField(tx, nil, applicant.UID, main.ID, field); err != nil {
			t.Fatal(err)
		}
		rules = append(rules, map[string]any{
			"field": field.Field, "type": field.Type, "title": field.Label, "props": field.PropsJSON,
		})
	}
	if _, err := entity.PublishEntity(tx, tx, applicant.UID, main.ID, false); err != nil {
		t.Fatal(err)
	}
	flow, err := CreateDefinition(tx, applicant, CreateDefinitionInput{
		Name: "设计器验收单", APIName: fmt.Sprintf("designer_flow_%d", suffix),
		FormMode: model.FlowFormModeReference, EntityID: main.ID, Type: model.FlowKindApproval,
	})
	if err != nil {
		t.Fatal(err)
	}
	flowID := flow.Definition.ID
	permissions := func(values ...string) []any {
		var entries []any
		for index, field := range fields {
			entries = append(entries, map[string]any{"fieldId": field.Field, "perm": values[index]})
		}
		return entries
	}
	design := SaveDefinitionDesignInput{
		FillJSON: JSONMap{},
		FormJSON: JSONMap{"rule": rules, "designer": map[string]any{"rules": []any{map[string]any{
			"id": "rule_note", "name": "特殊类型补充说明", "enabled": true, "priority": 10,
			"when": map[string]any{"all": []any{map[string]any{"field": "category", "op": "eq", "value": "special"}}},
			"then": []any{
				map[string]any{"target": "memo", "action": "visible", "value": true},
				map[string]any{"target": "memo", "action": "required", "value": true},
			},
			"else": []any{map[string]any{"target": "memo", "action": "visible", "value": false}},
		}}}},
		FlowJSON: JSONList{
			{"nodeId": "start", "nodeType": 1, "nodeName": "发起", "nodeTo": []string{"initial"},
				"nodeProperty": map[string]any{"fieldPrems": permissions("E", "E", "R", "E", "H", "E", "E")}},
			{"nodeId": "initial", "nodeType": 4, "nodeName": "初审", "nodeTo": []string{"amount"},
				"nodeProperty": map[string]any{
					"handlerType": 3, "assigneeList": []any{map[string]any{"type": 1, "targetId": first.UID}},
					"fieldPrems": permissions("R", "E", "R", "R", "E", "R", "R"),
				}},
			{"nodeId": "amount", "nodeType": 3, "nodeName": "金额判断", "nodeTo": []string{"review", "end"},
				"nodeProperty": map[string]any{
					"defaultTransitionNodeId": "end",
					"groupConditions": []any{map[string]any{
						"groupId": "high", "weight": 0, "condRelation": true, "targetNodeId": "review",
						"conditionList": []any{map[string]any{"field": "total", "op": "gt", "value": "5000"}},
					}},
				}},
			{"nodeId": "review", "nodeType": 4, "nodeName": "复核", "nodeTo": []string{"end"},
				"nodeProperty": map[string]any{
					"handlerType": 6, "formMemberFieldIds": []any{"reviewer"},
					"fieldPrems": permissions("R", "R", "R", "R", "R", "R", "R"),
				}},
			{"nodeId": "end", "nodeType": 99, "nodeName": "结束"},
		},
	}
	if _, err := SaveDefinitionDesign(tx, applicant, flowID, design); err != nil {
		t.Fatal(err)
	}
	if _, err := PublishDefinition(tx, applicant, flowID); err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"total", "internal_note"} {
		data := map[string]any{"qty": 2, "price": "2500", "reviewer": reviewer.UID, forbidden: "1"}
		if _, err := CreateInstance(tx, applicant, flowID, CreateInstanceInput{Data: data}); !errors.Is(err, entity.ErrNoPermission) {
			t.Fatalf("forged %s: %v", forbidden, err)
		}
	}
	special := map[string]any{"qty": 2, "price": "2500.01", "reviewer": reviewer.UID, "category": "special"}
	if _, err := CreateInstance(tx, applicant, flowID, CreateInstanceInput{Data: maps.Clone(special)}); !errors.Is(err, entity.ErrValidateFailed) {
		t.Fatalf("missing special memo: %v", err)
	}
	for _, category := range []string{"standard", "special"} {
		values := maps.Clone(special)
		values["category"] = category
		for range 2 {
			preview, err := PreviewFlowDesign(tx, applicant, flowID, PreviewInput{
				DesignCheckInput: DesignCheckInput{SaveDefinitionDesignInput: design},
				IdentityUID:      applicant.UID, TestData: values, NodeID: "start", Operation: "can_create",
			})
			if err != nil {
				t.Fatal(err)
			}
			found := map[string]PreviewField{}
			for _, field := range preview.Fields {
				found[field.Field] = field
			}
			if found["memo"].Required != (category == "special") || found["memo"].Visible != (category == "special") ||
				found["internal_note"].Visible || found["total"].Editable || fmt.Sprint(found["total"].Value) != "5000.02" ||
				preview.Validation.Valid != (category == "standard") {
				t.Fatalf("preview %s: %+v", category, preview)
			}
		}
	}
	for _, sample := range []struct {
		price, correction string
		review            bool
	}{
		{"2500", "", false},
		{"2500.01", "", true},
		{"2500", "2500.01", true},
		{"2500.01", "2500", false},
	} {
		data := map[string]any{"qty": 2, "price": sample.price, "reviewer": reviewer.UID, "category": "standard"}
		if sample.correction != "" {
			data["category"], data["memo"] = "special", "特殊采购"
		}
		patch := map[string]any{"internal_note": "初审同意"}
		if sample.correction != "" {
			patch["price"] = sample.correction
		}
		input := FlowSimulationInput{
			DesignCheckInput: DesignCheckInput{SaveDefinitionDesignInput: design},
			IdentityUID:      applicant.UID, FormData: maps.Clone(data),
		}
		before, err := simulationTableCounts(tx, main)
		if err != nil {
			t.Fatal(err)
		}
		waiting, err := SimulateFlow(tx, applicant, flowID, input)
		if err != nil {
			t.Fatal(err)
		}
		if waiting.ActiveNodeID != "initial" || len(waiting.Steps) == 0 ||
			len(waiting.Steps[len(waiting.Steps)-1].Tasks) != 1 {
			t.Fatalf("missing initial task: %+v", waiting)
		}
		input.Actions = []FlowSimulationAction{{
			Type: "approve", NodeID: "initial", AssigneeUID: first.UID, Data: maps.Clone(patch),
			TaskID: waiting.Steps[len(waiting.Steps)-1].Tasks[0].ID,
		}}
		if sample.review {
			missing := input
			missing.FormData = maps.Clone(data)
			delete(missing.FormData, "reviewer")
			unresolved, err := SimulateFlow(tx, applicant, flowID, missing)
			if err != nil {
				t.Fatal(err)
			}
			if unresolved.ActiveNodeID != "review" || unresolved.StopReason == FlowSimulationStopAwaitingAction {
				t.Fatalf("missing reviewer: %+v", unresolved)
			}
		}
		for range 2 {
			result, err := SimulateFlow(tx, applicant, flowID, input)
			if err != nil {
				t.Fatal(err)
			}
			if sample.review {
				if result.ActiveNodeID != "review" || result.StopReason != FlowSimulationStopAwaitingAction {
					t.Fatalf("%+v simulation: %+v", sample, result)
				}
				step := result.Steps[len(result.Steps)-1]
				if len(step.ActorIDs) != 1 || step.ActorIDs[0] != reviewer.UID {
					t.Fatalf("simulated reviewers: %+v", step.ActorIDs)
				}
			} else if result.StopReason != FlowSimulationStopCompleted {
				t.Fatalf("%+v simulation: %+v", sample, result)
			}
		}
		after, err := simulationTableCounts(tx, main)
		if err != nil || !maps.Equal(before, after) {
			t.Fatalf("simulation side effects: %v -> %v, err=%v", before, after, err)
		}
		created, err := CreateInstance(tx, applicant, flowID, CreateInstanceInput{Data: data})
		if err != nil {
			t.Fatal(err)
		}
		if len(created.CurrentTasks) != 1 || created.CurrentTasks[0].AssigneeUID != first.UID {
			t.Fatalf("initial tasks: %+v", created.CurrentTasks)
		}
		completed, err := ApproveTask(tx, first, created.Instance.ID, created.CurrentTasks[0].ID, ApproveInput{Fields: patch})
		if err != nil {
			t.Fatal(err)
		}
		record, err := entity.GetRecordForAutomation(tx, created.Entity, created.Fields,
			created.Instance.RecordID, applicant.UID, applicant.DeptID, applicant.IsSuper)
		if err != nil {
			t.Fatal(err)
		}
		want := 5000.0
		if sample.review {
			want = 5000.02
		}
		total, err := strconv.ParseFloat(fmt.Sprint(record["total"]), 64)
		if err != nil || total != want || record["internal_note"] != "初审同意" {
			t.Fatalf("%+v persisted values: %+v", sample, record)
		}
		if sample.review {
			if len(completed.CurrentTasks) != 1 || completed.CurrentTasks[0].AssigneeUID != reviewer.UID ||
				completed.Instance.CurrentNodeKey != "review" {
				t.Fatalf("%+v review tasks: %+v", sample, completed.CurrentTasks)
			}
		} else if completed.Instance.Status != model.FlowInstanceStatusApproved {
			t.Fatalf("%+v unexpected status %v", sample, completed.Instance.Status)
		}
	}
	// 缺少后续复核人时，审批失败必须原子回滚，不能留下已批准任务、意见或业务字段修改。
	missing, err := CreateInstance(tx, applicant, flowID, CreateInstanceInput{Data: map[string]any{
		"qty": 2, "price": "2500.01", "category": "standard",
	}})
	if err != nil {
		t.Fatal(err)
	}
	missingID, missingTaskID := missing.Instance.ID, missing.CurrentTasks[0].ID
	if _, err := GetInstanceDetail(tx, reviewer, missingID); !errors.Is(err, ErrNoPermission) {
		t.Fatalf("not-yet-assigned reviewer can read instance: %v", err)
	}
	if _, err := ApproveTask(tx, reviewer, missingID, missingTaskID, ApproveInput{}); !errors.Is(err, ErrTaskForbidden) {
		t.Fatalf("unassigned reviewer can approve initial task: %v", err)
	}
	beforeMissing, err := GetInstanceDetail(tx, first, missingID)
	if err != nil {
		t.Fatal(err)
	}
	beforeCounts, err := simulationTableCounts(tx, main)
	if err != nil {
		t.Fatal(err)
	}
	var requestCountBefore int64
	if err := tx.Model(&model.FlowActionRequest{}).Where("instance_id = ?", missingID).Count(&requestCountBefore).Error; err != nil {
		t.Fatal(err)
	}
	for range 2 {
		_, err := ApproveTask(tx, first, missingID, missingTaskID, ApproveInput{
			RequestID: "missing-reviewer-retry", Comment: "不应留下的意见", Fields: map[string]any{"internal_note": "不应写入"},
		})
		if !errors.Is(err, ErrNoApproverResolved) || !strings.Contains(err.Error(), "「复核」") {
			t.Fatalf("missing reviewer message: %v", err)
		}
	}
	afterMissing, err := GetInstanceDetail(tx, first, missingID)
	if err != nil {
		t.Fatal(err)
	}
	afterCounts, err := simulationTableCounts(tx, main)
	if err != nil || !maps.Equal(beforeCounts, afterCounts) {
		t.Fatalf("failed approval side effects: %v -> %v, err=%v", beforeCounts, afterCounts, err)
	}
	var requestCountAfter int64
	if err := tx.Model(&model.FlowActionRequest{}).Where("instance_id = ?", missingID).Count(&requestCountAfter).Error; err != nil {
		t.Fatal(err)
	}
	if requestCountAfter != requestCountBefore ||
		!reflect.DeepEqual(beforeMissing.Instance, afterMissing.Instance) ||
		!reflect.DeepEqual(beforeMissing.Tasks, afterMissing.Tasks) ||
		!reflect.DeepEqual(beforeMissing.Record, afterMissing.Record) ||
		!reflect.DeepEqual(beforeMissing.Comments, afterMissing.Comments) ||
		!reflect.DeepEqual(beforeMissing.Logs, afterMissing.Logs) {
		t.Fatalf("failed approval changed instance, task, record, comment, log or request")
	}
	// 等于阈值时未进入复核，无复核人也应能够正常办结。
	boundary, err := CreateInstance(tx, applicant, flowID, CreateInstanceInput{Data: map[string]any{
		"qty": 2, "price": "2500", "category": "standard",
	}})
	if err != nil {
		t.Fatal(err)
	}
	boundary, err = ApproveTask(tx, first, boundary.Instance.ID, boundary.CurrentTasks[0].ID, ApproveInput{})
	if err != nil || boundary.Instance.Status != model.FlowInstanceStatusApproved {
		t.Fatalf("boundary without reviewer: %v", err)
	}
	if !slices.ContainsFunc(boundary.Logs, func(log FlowLogDTO) bool {
		return log.Action == "condition" && log.NodeKey == "amount"
	}) {
		t.Fatal("missing condition decision log")
	}
	start := func() *FlowInstanceDetail {
		t.Helper()
		instance, err := CreateInstance(tx, applicant, flowID, CreateInstanceInput{Data: map[string]any{
			"qty": 2, "price": "2500.01", "reviewer": reviewer.UID,
		}})
		if err != nil {
			t.Fatal(err)
		}
		return instance
	}
	old := start()
	draft, err := GetFlowDraft(tx, applicant, flowID, true)
	if err != nil || draft.BaseVersionID == 0 || draft.BaseVersionID != old.Instance.FlowVersionID {
		t.Fatalf("open shared draft: %+v %v", draft, err)
	}
	if _, err := GetFlowDraft(tx, reviewer, flowID, false); !errors.Is(err, ErrNoPermission) {
		t.Fatalf("unauthorized access: %v", err)
	}
	before, err := simulationTableCounts(tx, main)
	if err != nil {
		t.Fatal(err)
	}
	design.FlowJSON[2]["nodeProperty"].(map[string]any)["groupConditions"].([]any)[0].(map[string]any)["conditionList"].([]any)[0].(map[string]any)["value"] = "6000"
	save := FlowDraftInput{DraftRevision: DraftRevision{draft.BaseVersionID, draft.Revision}, Design: design}
	saved, err := SaveFlowDraft(tx, applicant, flowID, save, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := SaveFlowDraft(tx, applicant, flowID, save, 0); !errors.Is(err, entity.ErrVersionConflict) {
		t.Fatalf("stale autosave: %v", err)
	}
	after, err := simulationTableCounts(tx, main)
	if err != nil || before["flow_design_version"] != after["flow_design_version"] {
		t.Fatalf("autosave created history: %+v %+v %v", before, after, err)
	}
	revision := DraftRevision{saved.BaseVersionID, saved.Revision}
	refs, err := entity.CollectEntityReferences(tx, main.ID, "total")
	if err != nil {
		t.Fatal(err)
	}
	states := map[entity.ReferenceState]bool{}
	for _, ref := range refs.References {
		if ref.Source != entity.ReferenceSourceFlow || ref.SourceID != flowID {
			continue
		}
		if ref.Blocking != (ref.State == entity.ReferenceStateOnline) {
			t.Fatalf("invalid lifecycle: %+v", ref)
		}
		if ref.State == entity.ReferenceStateDraft && int64(ref.Version) != saved.Revision {
			t.Fatalf("wrong draft revision: %+v", ref)
		}
		states[ref.State] = true
	}
	if !states[entity.ReferenceStateDraft] || !states[entity.ReferenceStateOnline] || !states[entity.ReferenceStateHistory] {
		t.Fatalf("missing reference lifecycle: %+v", states)
	}
	plan, err := PreviewFlowDraft(tx, applicant, flowID, revision)
	if err != nil || !plan.Validation.Valid || len(plan.Changes) == 0 || plan.Running == 0 {
		t.Fatalf("release plan: %+v %v", plan, err)
	}
	request := DraftReleaseInput{DraftRevision: revision, Fingerprint: plan.Fingerprint, RequestID: "release-v2"}
	during := start()
	if _, err := PublishFlowDraft(tx, applicant, flowID, request); !errors.Is(err, entity.ErrVersionConflict) {
		t.Fatalf("stale plan: %v", err)
	}
	plan, err = PreviewFlowDraft(tx, applicant, flowID, revision)
	if err != nil {
		t.Fatal(err)
	}
	request.Fingerprint = plan.Fingerprint
	release, err := PublishFlowDraft(tx, applicant, flowID, request)
	if err != nil {
		t.Fatal(err)
	}
	replay, err := PublishFlowDraft(tx, applicant, flowID, request)
	if err != nil || replay.ID != release.ID {
		t.Fatalf("replay: %+v %v", replay, err)
	}
	current := start()
	if current.Instance.FlowVersionID != release.VersionID || current.Instance.FlowVersionID == old.Instance.FlowVersionID ||
		during.Instance.FlowVersionID != old.Instance.FlowVersionID {
		t.Fatal("instance did not pin its published snapshot")
	}
	for _, instance := range []*FlowInstanceDetail{old, during, current} {
		result, err := ApproveTask(tx, first, instance.Instance.ID, instance.CurrentTasks[0].ID, ApproveInput{})
		if err != nil {
			t.Fatal(err)
		}
		if instance == current && result.Instance.Status != model.FlowInstanceStatusApproved ||
			instance != current && result.Instance.CurrentNodeKey != "review" {
			t.Fatalf("wrong route after release: %+v", result.Instance)
		}
	}
	next, err := GetFlowDraft(tx, applicant, flowID, true)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := SaveFlowDraft(tx, applicant, flowID, FlowDraftInput{
		DraftRevision: DraftRevision{next.BaseVersionID, next.Revision},
	}, old.Instance.FlowVersionID)
	if err != nil || restored.SourceVersionID != old.Instance.FlowVersionID || start().Instance.FlowVersionID != release.VersionID {
		t.Fatalf("restore: %+v %v", restored, err)
	}
	// V3 以恢复的 V1 为基础，在初审与金额判断之间加入两条办理分支。
	v3, err := draftInput(restored.DesignJSON)
	if err != nil {
		t.Fatal(err)
	}
	handle := func(key string, uid int64) map[string]any {
		return map[string]any{"nodeId": key, "nodeType": FlowNodeTypeNumHandle, "nodeName": key, "nodeTo": []string{"join"},
			"nodeProperty": map[string]any{"handlerType": 3, "assigneeList": []any{map[string]any{"type": 1, "targetId": uid}},
				"fieldPrems": permissions("R", "R", "R", "R", "H", "R", "R")}}
	}
	v3.FlowJSON[1]["nodeTo"] = []string{"fork"}
	v3.FlowJSON = slices.Insert(v3.FlowJSON, 2,
		map[string]any{"nodeId": "fork", "nodeName": "并行办理", "nodeType": FlowNodeTypeNumFork, "nodeTo": []string{"check_a", "check_b"},
			"nodeProperty": map[string]any{"joinMode": "all", "requiredCount": 2, "joinNodeId": "join"}},
		handle("check_a", first.UID), handle("check_b", reviewer.UID),
		map[string]any{"nodeId": "join", "nodeName": "办理汇合", "nodeType": FlowNodeTypeNumJoin, "nodeTo": []string{"amount"},
			"nodeProperty": map[string]any{"joinMode": "all", "requiredCount": 2, "forkNodeId": "fork"}},
	)
	draftV3, err := SaveFlowDraft(tx, applicant, flowID, FlowDraftInput{DraftRevision: DraftRevision{restored.BaseVersionID, restored.Revision}, Design: v3}, 0)
	if err != nil {
		t.Fatal(err)
	}
	revision = DraftRevision{draftV3.BaseVersionID, draftV3.Revision}
	plan, err = PreviewFlowDraft(tx, applicant, flowID, revision)
	if err != nil || !plan.Validation.Valid {
		t.Fatalf("V3 preview: %+v %v", plan, err)
	}
	_, err = PublishFlowDraft(tx, applicant, flowID, DraftReleaseInput{DraftRevision: revision, Fingerprint: plan.Fingerprint, RequestID: "release-v3"})
	if err != nil {
		t.Fatal(err)
	}
	simulation := FlowSimulationInput{DesignCheckInput: DesignCheckInput{SaveDefinitionDesignInput: v3}, IdentityUID: applicant.UID,
		FormData: map[string]any{"qty": 2, "price": "2500.01", "reviewer": reviewer.UID}}
	for _, key := range []string{"initial", "check_a", "check_b", "review"} {
		result, err := SimulateFlow(tx, applicant, flowID, simulation)
		if err != nil {
			t.Fatal(err)
		}
		if result.ActiveNodeID != key || result.StopReason != FlowSimulationStopAwaitingAction || len(result.Steps) == 0 {
			t.Fatalf("V3 simulation want %s, got %s %s %+v", key, result.ActiveNodeID, result.StopReason, result.Validation.Issues)
		}
		step := result.Steps[len(result.Steps)-1]
		if len(step.Tasks) != 1 {
			t.Fatalf("V3 task: %+v", step)
		}
		simulation.Actions = append(simulation.Actions, FlowSimulationAction{Type: "approve", NodeID: key, AssigneeUID: step.Tasks[0].AssigneeUID, TaskID: step.Tasks[0].ID})
	}
	instance := start()
	parallel, err := ApproveTask(tx, first, instance.Instance.ID, instance.CurrentTasks[0].ID, ApproveInput{})
	if err != nil || len(parallel.CurrentTasks) != 2 {
		t.Fatalf("parallel tasks: %+v %v", parallel, err)
	}
	for i, task := range parallel.CurrentTasks {
		worker := first
		if task.AssigneeUID == reviewer.UID {
			worker = reviewer
		}
		state, err := ApproveTask(tx, worker, instance.Instance.ID, task.ID, ApproveInput{})
		if err != nil {
			t.Fatal(err)
		}
		if task.BranchID == 0 || len(state.CurrentTasks) != 1 || (state.CurrentTasks[0].NodeKey == "review") != (i == 1) {
			t.Fatalf("after branch %d: %+v", i, state.CurrentTasks)
		}
	}
}
