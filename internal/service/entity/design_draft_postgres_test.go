package entity

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"modelorg-api/internal/database"
	"modelorg-api/internal/model"
	"modelorg-api/internal/rules"

	"gorm.io/gorm"
)

func isolatedEntityTransactions(t *testing.T) func(func(*gorm.DB) error) error {
	t.Helper()
	db := openEntityTestDB(t)
	schema := fmt.Sprintf("draft_race_%d", time.Now().UnixNano())
	if err := db.Exec("CREATE SCHEMA " + schema).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Exec("DROP SCHEMA " + schema + " CASCADE").Error; err != nil {
			t.Error(err)
		}
	})
	transaction := func(work func(*gorm.DB) error) error {
		return db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec("SET LOCAL search_path TO " + schema).Error; err != nil {
				return err
			}
			return work(tx)
		})
	}
	if err := transaction(database.Migrate); err != nil {
		t.Fatal(err)
	}
	return transaction
}

func TestDesignDraftConcurrentWriters(t *testing.T) {
	transaction := isolatedEntityTransactions(t)
	var draft *model.EntityDesignDraft
	if err := transaction(func(tx *gorm.DB) error {
		current := model.Entity{APIName: "race", Name: "并发", Status: model.EntityStatusPublished, Version: 1}
		if err := tx.Create(&current).Error; err != nil {
			return err
		}
		var err error
		draft, err = OpenDesignDraft(tx, current.ID, 1)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 2)
	for _, uid := range []int64{1, 2} {
		go func(writer int64) {
			results <- transaction(func(tx *gorm.DB) error {
				next, err := decodeDesignSnapshot(draft.DesignJSON)
				if err != nil {
					return err
				}
				next.Entity.Name = fmt.Sprint(writer)
				_, err = SaveDesignDraft(tx, draft.EntityID, writer, draft.Revision, *next)
				return err
			})
		}(uid)
	}
	first, second := <-results, <-results
	if first != nil {
		first, second = second, first
	}
	var conflict *DraftConflict
	if first != nil || !errors.As(second, &conflict) || conflict.Current.Revision != 2 {
		t.Fatalf("concurrent writers: %v, %v", first, second)
	}
}

func TestEntityDesignDraftIsolationAgainstPostgres(t *testing.T) {
	tx := openEntityTestDB(t).Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()
	current, err := CreateEntity(tx, 1, CreateInput{Name: "设计隔离", APIName: fmt.Sprintf("draft_%d", time.Now().UnixNano()), AclMode: model.AclModeAll})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := AddField(tx, nil, 1, current.ID, FieldInput{Field: "reason", Label: "原因", Type: "input"}); err != nil {
		t.Fatal(err)
	}
	if _, err := PublishEntity(tx, tx, 1, current.ID, false); err != nil {
		t.Fatal(err)
	}
	first, err := OpenDesignDraft(tx, current.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	other, err := OpenDesignDraft(tx, current.ID, 2)
	if err != nil || other.Revision != first.Revision || first.BaseVersionID != other.BaseVersionID {
		t.Fatalf("duplicate draft: %v %v", other, err)
	}
	snapshot, err := currentDesignSnapshot(tx, current.ID)
	if err != nil {
		t.Fatal(err)
	}
	snapshot.Entity.Name = "尚未发布"
	snapshot.Fields = append(snapshot.Fields, model.EntityField{ID: -1, EntityID: current.ID, Field: "amount", Type: "number", Label: "金额", Status: 1})
	saved, err := SaveDesignDraft(tx, current.ID, 1, first.Revision, *snapshot)
	if err != nil || saved.Revision != 2 {
		t.Fatalf("save: %+v %v", saved, err)
	}
	var conflict *DraftConflict
	if _, err := SaveDesignDraft(tx, current.ID, 2, other.Revision, *snapshot); !errors.As(err, &conflict) || conflict.Current.Revision != 2 {
		t.Fatalf("stale revision: %v", err)
	}
	if _, err := AddField(tx, nil, 2, current.ID, FieldInput{Field: "amount", Type: "number", Label: "金额"}); !errors.Is(err, ErrDesignDraftRequired) {
		t.Fatalf("direct add: %v", err)
	}
	if err := SyncFields(tx, 2, current.ID, nil); !errors.Is(err, ErrDesignDraftRequired) {
		t.Fatalf("direct sync: %v", err)
	}
	if _, err := SaveLayout(tx, 2, current.ID, "new", SaveLayoutInput{SchemaJSON: map[string]any{}}); !errors.Is(err, ErrDesignDraftRequired) {
		t.Fatalf("direct layout: %v", err)
	}
	live, err := GetEntity(tx, current.ID)
	if err != nil || live.Entity.Name != "设计隔离" || len(live.Fields) != 1 || tx.Migrator().HasColumn(EntityTableName(current.APIName), "amount") {
		t.Fatalf("draft mutated live entity: %+v %v", live, err)
	}
	versions, err := ListDesignVersions(tx, current.ID)
	if err != nil || len(versions) != 1 || versions[0].ID != first.BaseVersionID {
		t.Fatalf("baseline: %+v %v", versions, err)
	}
	snapshot.Entity.Name = "第二人改名"
	saved, err = SaveDesignDraft(tx, current.ID, 2, saved.Revision, *snapshot)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := PreviewDesignDraft(tx, current.ID, saved.Revision)
	if err != nil || plan.Allowed || len(plan.DDL) != 1 {
		t.Fatalf("preview: %+v %v", plan, err)
	}
	for _, statement := range plan.DDL {
		if err := tx.Exec(statement).Error; err != nil {
			t.Fatal(err)
		}
	}
	plan, err = PreviewDesignDraft(tx, current.ID, saved.Revision)
	if err != nil || !plan.Allowed {
		t.Fatalf("prepared preview: %+v %v", plan, err)
	}
	for _, change := range plan.Changes {
		if change.Field == "amount" && change.ModifiedUID != 1 {
			t.Errorf("field author overwritten by later save: %+v", change)
		}
	}
	if _, err := PublishDesignDraft(tx, current.ID, 1, saved.Revision, "stale"); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("stale plan: %v", err)
	}
	released, err := PublishDesignDraft(tx, current.ID, 1, saved.Revision, plan.Fingerprint)
	if err != nil || released.BaseVersionID == first.BaseVersionID || !tx.Migrator().HasColumn(EntityTableName(current.APIName), "amount") {
		t.Fatalf("publish: %+v %v", released, err)
	}
	comparison, err := CompareDesignVersions(tx, current.ID, first.BaseVersionID, released.BaseVersionID)
	if err != nil || comparison.Right.PublishResult != "published" || len(comparison.Items) == 0 {
		t.Fatalf("version comparison: %+v %v", comparison, err)
	}
	authors := map[string]int64{}
	for _, item := range comparison.Items {
		authors[item.Key] = item.ModifiedUID
	}
	if authors["settings.name"] != 2 || authors["fields.amount.label"] != 1 {
		t.Errorf("wrong published authors: %+v", authors)
	}
	versions, err = ListDesignVersions(tx, current.ID)
	if err != nil || len(versions) != 2 || versions[1].ID != first.BaseVersionID {
		t.Fatalf("published versions: %+v %v", versions, err)
	}
	csv := strings.Join([]string{
		",对象,设计隔离", ",API 名称," + current.APIName, ",,,",
		"No,字段名称,字段ApiName,字段类型,是否必填,选项值,关联对象ApiName,字段提示信息",
		"1,附注,note,单行文本,否,,,",
	}, "\n")
	imported, err := ImportDesignDraft(tx, current.ID, 1, released.Revision, "fields.csv", strings.NewReader(csv))
	if err != nil || imported.Revision != released.Revision+1 || tx.Migrator().HasColumn(EntityTableName(current.APIName), "note") {
		t.Fatalf("imported draft: %+v %v", imported, err)
	}
	next, err := decodeDesignSnapshot(imported.DesignJSON)
	if err != nil {
		t.Fatal(err)
	}
	next.Fields[0].Field = "renamed"
	invalid, err := SaveDesignDraft(tx, current.ID, 1, imported.Revision, *next)
	if err != nil {
		t.Fatal(err)
	}
	blocked, err := PreviewDesignDraft(tx, current.ID, invalid.Revision)
	if err != nil || blocked.Allowed {
		t.Fatalf("physical rename: %+v %v", blocked, err)
	}
	if _, err := RestoreDesignVersion(tx, current.ID, first.BaseVersionID, 2, imported.Revision); !errors.As(err, &conflict) {
		t.Fatalf("stale restore: %v", err)
	}
	if err := tx.Model(&model.Entity{}).Where("id = ?", current.ID).Update("acl_mode", model.AclModePrivate).Error; err != nil {
		t.Fatal(err)
	}
	restored, err := RestoreDesignVersion(tx, current.ID, first.BaseVersionID, 2, invalid.Revision)
	if err != nil {
		t.Fatal(err)
	}
	view, err := decodeDesignSnapshot(restored.DesignJSON)
	if err != nil {
		t.Fatal(err)
	}
	if view.Entity.Name != "设计隔离" || view.Entity.AclMode != model.AclModePrivate || len(view.Fields) != 2 || restored.Revision != invalid.Revision+1 || !strings.HasPrefix(restored.Source, "restore:") {
		t.Fatalf("restore: %+v %+v", restored, view)
	}
	online, err := GetEntity(tx, current.ID)
	if err != nil || online.Entity.Name != "第二人改名" || *online.Entity.PublishedVersionID != released.BaseVersionID {
		t.Fatalf("published state changed: %+v %v", online, err)
	}
	review, err := CompareDesignVersions(tx, current.ID, released.BaseVersionID, 0)
	if err != nil || review.Right.PublishResult != "draft" || review.Right.Source != restored.Source || len(review.Items) == 0 || restored.Review == nil {
		t.Fatalf("restore review: %+v %+v %v", review, restored.Review, err)
	}
}

func TestMaintenancePersistsAllFormulasAgainstPostgres(t *testing.T) {
	tx := openEntityTestDB(t).Begin()
	defer tx.Rollback()
	e, err := CreateEntity(tx, 1, CreateInput{Name: "回填", APIName: fmt.Sprintf("calc_%d", time.Now().UnixNano()), AclMode: model.AclModeAll})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []FieldInput{
		{Field: "quantity", Type: "number", Label: "数量"},
		{Field: "double_qty", Type: "number", Label: "两倍", FormulaJSON: model.JSONObject{"expression": "quantity * 2", "result_type": "number"}},
		{Field: "quad_qty", Type: "number", Label: "四倍", FormulaJSON: model.JSONObject{"expression": "double_qty * 2", "result_type": "number"}},
	} {
		if _, err := AddField(tx, nil, 1, e.ID, f); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := PublishEntity(tx, tx, 1, e.ID, false); err != nil {
		t.Fatal(err)
	}
	detail, err := GetEntity(tx, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	table := EntityTableName(e.APIName)
	id, err := rawInsertReturningID(tx, table, map[string]any{"quantity": 3, "update_time": time.Now().Add(-time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	in := MaintenanceTaskInput{TaskType: "recalculate_formula", FieldID: fieldIndex(detail.Fields)["double_qty"].ID}
	task, err := CreateMaintenanceTask(tx, 1, e.ID, in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := RunMaintenanceTask(tx, 1, 1, e.ID, task.ID, 10); err != nil {
		t.Fatal(err)
	}
	var count int64
	if err := tx.Table(table).Where("id = ? AND double_qty = 6 AND quad_qty = 12", id).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("dependent formula not persisted: %d %v", count, err)
	}
}

func TestColumnMappingPreservesExistingValuesAgainstPostgres(t *testing.T) {
	tx := openEntityTestDB(t).Begin()
	defer tx.Rollback()
	e, err := CreateEntity(tx, 1, CreateInput{Name: "迁移", APIName: fmt.Sprintf("mapping_%d", time.Now().UnixNano()), AclMode: model.AclModeAll})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []FieldInput{{Field: "old_name", Label: "原名", Type: "input"}, {Field: "new_name", Label: "新名", Type: "textarea"}, {Field: "old_num", Label: "原数", Type: "number"}, {Field: "new_num", Label: "新数", Type: "number"}} {
		if _, err := AddField(tx, nil, 1, e.ID, f); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := PublishEntity(tx, tx, 1, e.ID, false); err != nil {
		t.Fatal(err)
	}
	d, err := GetEntity(tx, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, values := range []map[string]any{{"old_name": "原值", "old_num": "13.20"}, {"old_name": "已有", "new_name": "保留", "old_num": "4.50", "new_num": "9.00"}} {
		if _, err := CreateRecord(tx, d.Entity, d.Fields, 1, 1, true, values); err != nil {
			t.Fatal(err)
		}
	}
	in := MaintenanceTaskInput{TaskType: "map_column", ConfigJSON: map[string]any{"source_field": "old_name"}}
	for _, f := range d.Fields {
		if f.Field == "new_name" {
			in.FieldID = f.ID
		}
	}
	check := func(total int64) {
		t.Helper()
		p, err := PreviewMaintenanceTask(tx, d.Entity, d.Fields, in)
		if err != nil || p.Total != total || p.Mismatched != 1 {
			t.Fatalf("mapping preview: %+v %v", p, err)
		}
	}
	check(1)
	task, err := CreateMaintenanceTask(tx, 1, e.ID, in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := RunMaintenanceTask(tx, 1, 1, e.ID, task.ID, 1); err != nil {
		t.Fatal(err)
	}
	check(0)
	in.ConfigJSON["source_field"] = "old_num"
	for _, f := range d.Fields {
		if f.Field == "new_num" {
			in.FieldID = f.ID
			f.PropsJSON = model.JSONObject{"scale": 3}
			if _, err := mappingSource(d.Fields, f, in.ConfigJSON); err == nil {
				t.Fatal("different scales accepted")
			}
			f.PropsJSON = model.JSONObject{"precision": 18, "scale": 2}
			if _, err := mappingSource(d.Fields, f, in.ConfigJSON); err == nil {
				t.Fatal("different precision accepted")
			}
		}
	}
	check(1)
	task, err = CreateMaintenanceTask(tx, 1, e.ID, in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := RunMaintenanceTask(tx, 1, 1, e.ID, task.ID, 1); err != nil {
		t.Fatal(err)
	}
	check(0)
	flow := model.FlowDefinition{EntityID: e.ID, Name: "引用", APIName: e.APIName, FormMode: model.FlowFormModeReference, Status: model.FlowStatusPublished, Version: 3, FormJSON: model.JSONObject{"rule": []any{map[string]any{"field": "old_name", "type": "input"}}}}
	if err := tx.Create(&flow).Error; err != nil {
		t.Fatal(err)
	}
	for _, status := range []int{model.FlowInstanceStatusDraft, model.FlowInstanceStatusRejected} {
		instance := model.FlowInstance{FlowID: flow.ID, EntityID: e.ID, Status: status, FormSnapshotJSON: flow.FormJSON}
		if err := tx.Create(&instance).Error; err != nil {
			t.Fatal(err)
		}
	}
	existingNumber := fieldIndex(d.Fields)["new_num"]
	aggregate := model.JSONObject{"aggregate": map[string]any{"relation_field": "items", "function": "count"}}
	if err := UpdateField(tx, nil, 1, existingNumber.ID, FieldUpdateInput{
		Label: existingNumber.Label, PropsJSON: aggregate,
	}); !errors.Is(err, ErrValidateFailed) || !strings.Contains(err.Error(), "迁移引用") {
		t.Fatalf("legacy aggregate change did not hit the live writer guard: %v", err)
	}
	if err := UpdateField(tx, nil, 1, existingNumber.ID, FieldUpdateInput{
		Label: existingNumber.Label, FormulaJSON: model.JSONObject{"expression": "old_num * 2", "result_type": "number"},
	}); !errors.Is(err, ErrValidateFailed) {
		t.Fatalf("legacy field edit changed the writer of a live column: %v", err)
	}
	required := rules.Rule{ID: "must", Name: "必填", Enabled: true, Trigger: rules.TriggerSubmit,
		When: rules.Condition{Field: "old_name", Op: "eq", Value: "A"},
		Then: []rules.Action{{Target: "new_name", Action: rules.ActionRequired, Value: true}}}
	if _, err := SaveEntityRules(tx, 1, e.ID, SaveEntityRulesInput{ExpectedRevision: e.DesignRevision, Rules: []rules.Rule{required}}); !errors.Is(err, ErrValidateFailed) {
		t.Errorf("live rule change not blocked: %v", err)
	}
	first, err := OpenDesignDraft(tx, e.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	candidate, err := decodeDesignSnapshot(first.DesignJSON)
	if err != nil {
		t.Fatal(err)
	}
	candidate.Entity.Name = "新展示名"
	candidate.Entity.FieldAclEnabled = true
	for i, f := range candidate.Fields {
		if f.Field == "old_name" {
			candidate.Fields[i].Status = 0
		}
		if f.Field == "new_name" {
			candidate.Fields[i].ValidateJSON = model.JSONObject{"max_length": 1}
		}
	}
	candidate.Fields = append(candidate.Fields, model.EntityField{ID: -1, EntityID: e.ID, Field: "added", Label: "新增", Type: "input", Status: 1})
	saved, err := SaveDesignDraft(tx, e.ID, 1, first.Revision, *candidate)
	if err != nil {
		t.Fatal(err)
	}
	p, err := PreviewDesignDraft(tx, e.ID, saved.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if p.Allowed || p.Running != 2 || len(p.References) < 3 || len(p.Consumers) != 1 || p.Consumers[0].Version != 3 || len(p.DDL) != 1 || !strings.Contains(p.DDL[0], "added") {
		t.Fatalf("impact: %+v", p)
	}
	kinds := map[string]bool{}
	wantBlocked := map[string]bool{"display": false, "permission": false, "add": false, "constraint": true, "disable": true, "structure": true}
	for _, c := range p.Changes {
		if blocked, known := wantBlocked[c.Kind]; !known || blocked != c.Blocked {
			t.Fatalf("unexpected risk classification: %+v", c)
		}
		if c.Kind == "constraint" && (c.Impact == nil || c.Impact.OverLengthCount != 2) {
			continue
		}
		if c.Kind == "disable" && !c.Blocked {
			t.Fatal("referenced field can be disabled")
		}
		kinds[c.Kind] = true
	}
	for kind := range wantBlocked {
		if !kinds[kind] {
			t.Fatalf("missing %s: %+v", kind, p)
		}
	}
	for index, field := range candidate.Fields {
		if field.Field == "new_num" {
			candidate.Fields[index].FormulaJSON = model.JSONObject{"expression": "old_num * 2", "result_type": "number"}
		}
	}
	candidate.Rules = []rules.Rule{required}
	saved, err = SaveDesignDraft(tx, e.ID, 1, saved.Revision, *candidate)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := PreviewDesignDraft(tx, e.ID, saved.Revision)
	if err != nil {
		t.Fatal(err)
	}
	blockedRules := false
	for _, change := range plan.Changes {
		if change.Kind == "rules" && change.Blocked {
			blockedRules = true
		}
	}
	if !blockedRules {
		t.Error("unversioned rule change allowed")
	}
	for _, change := range plan.Changes {
		if change.Kind == "formula" && change.Field == "new_num" && change.Blocked {
			return
		}
	}
	t.Fatal("published consumer can inherit a new writer for an existing field")
}

func TestInitialDesignDraftPreparedRelease(t *testing.T) {
	transaction := isolatedEntityTransactions(t)
	if err := transaction(func(tx *gorm.DB) error {
		current, err := CreateEntity(tx, 1, CreateInput{Name: "客户", APIName: "customer"})
		if err != nil {
			return err
		}
		draft, err := OpenDesignDraft(tx, current.ID, 1)
		if err != nil {
			return err
		}
		if draft.BaseVersionID != 0 || draft.Revision != 1 {
			return fmt.Errorf("unexpected initial draft: %+v", draft)
		}
		snapshot, err := decodeDesignSnapshot(draft.DesignJSON)
		if err != nil {
			return err
		}
		snapshot.Fields = append(snapshot.Fields, model.EntityField{ID: -1, EntityID: current.ID, Field: "customer_name", Label: "客户名称", Type: "input", Status: 1})
		snapshot.Entity.TitleField = "customer_name"
		saved, err := SaveDesignDraft(tx, current.ID, 1, draft.Revision, *snapshot)
		if err != nil {
			return err
		}
		if _, err := SaveDesignDraft(tx, current.ID, 2, draft.Revision, *snapshot); err == nil {
			return errors.New("stale first draft write accepted")
		}
		if tx.Migrator().HasTable(EntityTableName(current.APIName)) {
			return errors.New("saving a draft created a table")
		}
		plan, err := PreviewDesignDraft(tx, current.ID, saved.Revision)
		if err != nil {
			return err
		}
		if plan.Allowed || len(plan.DDL) == 0 {
			return fmt.Errorf("missing migration was not blocked: %+v", plan)
		}
		if _, err := PublishDesignDraft(tx, current.ID, 1, saved.Revision, plan.Fingerprint); err == nil {
			return errors.New("unprepared design published")
		}
		// 模拟已审核的追加迁移，只在隔离测试模式执行。
		for _, statement := range plan.DDL {
			if err := tx.Exec(statement).Error; err != nil {
				return err
			}
		}
		prepared, err := PreviewDesignDraft(tx, current.ID, saved.Revision)
		if err != nil {
			return err
		}
		if !prepared.Allowed {
			return fmt.Errorf("prepared design unexpectedly blocked: %+v", prepared)
		}
		released, err := PublishDesignDraft(tx, current.ID, 1, saved.Revision, prepared.Fingerprint)
		if err != nil {
			return err
		}
		if released.BaseVersionID < 1 {
			return errors.New("first published version missing")
		}
		live, err := GetEntity(tx, current.ID)
		if err != nil {
			return err
		}
		if live.Entity.Status != model.EntityStatusPublished || live.Entity.Version != 1 || len(live.Fields) != 1 || live.Fields[0].ID <= 0 {
			return fmt.Errorf("unexpected live design: %+v", live)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestDesignDraftTrialDetailAggregate(t *testing.T) {
	transaction := isolatedEntityTransactions(t)
	if err := transaction(func(tx *gorm.DB) error {
		child, err := CreateEntity(tx, 1, CreateInput{Name: "商品明细", APIName: "trial_items"})
		if err != nil {
			return err
		}
		for _, input := range []FieldInput{
			{Field: "quantity", Type: "number", Label: "数量"},
			{Field: "price", Type: "number", Label: "单价"},
			{Field: "line_amount", Type: "number", Label: "金额", FormulaJSON: model.JSONObject{"expression": "quantity * price", "result_type": "number"}},
		} {
			if _, err := AddField(tx, nil, 1, child.ID, input); err != nil {
				return err
			}
		}
		if _, err := PublishEntity(tx, tx, 1, child.ID, false); err != nil {
			return err
		}
		parent, err := CreateEntity(tx, 1, CreateInput{Name: "销售合同", APIName: "trial_contract"})
		if err != nil {
			return err
		}
		draft, err := OpenDesignDraft(tx, parent.ID, 1)
		if err != nil {
			return err
		}
		snapshot, err := decodeDesignSnapshot(draft.DesignJSON)
		if err != nil {
			return err
		}
		snapshot.Fields = []model.EntityField{
			{ID: -1, EntityID: parent.ID, Field: "items", Type: "masterDetail", Label: "产品明细", Status: 1},
			{ID: -2, EntityID: parent.ID, Field: "total_amount", Type: "number", Label: "合同总金额", Status: 1, PropsJSON: model.JSONObject{"aggregate": map[string]any{"relation_field": "items", "source_field": "line_amount", "function": "sum"}}},
			{ID: -3, EntityID: parent.ID, Field: "tax_rate", Type: "number", Label: "税率", Status: 1, PropsJSON: model.JSONObject{"precision": 28, "scale": 10}},
			{ID: -4, EntityID: parent.ID, Field: "tax_amount", Type: "number", Label: "税额", Status: 1, FormulaJSON: model.JSONObject{"expression": "total_amount * tax_rate", "result_type": "number"}},
			{ID: -5, EntityID: parent.ID, Field: "contract_no", Type: "serial", Label: "编号", Status: 1},
		}
		snapshot.Relations = []model.EntityRelation{{ID: -1, EntityID: parent.ID, FieldID: -1, Type: "master_detail", TargetEntityID: child.ID, RelationName: "产品明细", TitleField: "title"}}
		saved, err := SaveDesignDraft(tx, parent.ID, 1, draft.Revision, *snapshot)
		if err != nil {
			return err
		}
		input := DraftSimulationInput{ExpectedRevision: saved.Revision, Sample: map[string]any{"tax_rate": "0.13"}, Details: []MasterDetailChange{{RelationID: -1, Rows: []MasterDetailRow{
			{Operation: "create", ClientRowID: "a", Fields: map[string]any{"quantity": 2, "price": 6800}},
			{Operation: "create", ClientRowID: "b", Fields: map[string]any{"quantity": 1, "price": 2400}},
		}}}}
		result, err := SimulateDesignDraft(tx, parent.ID, SimulationActor{UID: 1, IsSuper: true}, input)
		if err != nil {
			return err
		}
		if !result.Validation.Valid || fmt.Sprint(result.Values["total_amount"]) != "16000" || fmt.Sprint(result.Values["tax_amount"]) != "2080" {
			return fmt.Errorf("incorrect trial values: %+v", result)
		}
		if tx.Migrator().HasTable(EntityTableName(parent.APIName)) {
			return errors.New("trial created physical table")
		}
		var count int64
		if err := tx.Model(&model.EntitySerial{}).Where("entity_id = ?", parent.ID).Count(&count).Error; err != nil {
			return err
		}
		if count != 0 {
			return errors.New("trial allocated serial")
		}
		if err := tx.Table(EntityTableName(child.APIName)).Count(&count).Error; err != nil {
			return err
		}
		if count != 0 {
			return errors.New("trial wrote child rows")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestInitialDraftRenameDeleteAndOfflineRevision(t *testing.T) {
	transaction := isolatedEntityTransactions(t)
	if err := transaction(func(tx *gorm.DB) error {
		first, err := CreateEntity(tx, 1, CreateInput{Name: "首版", APIName: "first_name"})
		if err != nil {
			return err
		}
		draft, err := OpenDesignDraft(tx, first.ID, 1)
		if err != nil {
			return err
		}
		snapshot, err := decodeDesignSnapshot(draft.DesignJSON)
		if err != nil {
			return err
		}
		snapshot.Entity.APIName = "new_name"
		saved, err := SaveDesignDraft(tx, first.ID, 1, draft.Revision, *snapshot)
		if err != nil {
			return err
		}
		renamed, err := GetEntity(tx, first.ID)
		if err != nil || renamed.Entity.APIName != "new_name" {
			return fmt.Errorf("rename: %+v %v", renamed, err)
		}
		if err := DeleteInitialDesign(tx, 1, first.ID, draft.Revision); err == nil {
			return errors.New("stale draft deleted")
		}
		if err := DeleteInitialDesign(tx, 1, first.ID, saved.Revision); err != nil {
			return err
		}
		current, err := CreateEntity(tx, 1, CreateInput{Name: "线上实体", APIName: "online_name"})
		if err != nil {
			return err
		}
		if _, err := PublishEntity(tx, tx, 1, current.ID, false); err != nil {
			return err
		}
		online, err := OpenDesignDraft(tx, current.ID, 1)
		if err != nil {
			return err
		}
		snapshot, err = decodeDesignSnapshot(online.DesignJSON)
		if err != nil {
			return err
		}
		snapshot.Entity.Name = "待发布改名"
		edited, err := SaveDesignDraft(tx, current.ID, 1, online.Revision, *snapshot)
		if err != nil {
			return err
		}
		if err := OfflineEntity(tx, 1, current.ID); err != nil {
			return err
		}
		if err := EnableEntity(tx, 1, current.ID); err != nil {
			return err
		}
		live, err := GetEntity(tx, current.ID)
		if err != nil || live.Entity.Name != "线上实体" || live.Entity.Status != model.EntityStatusPublished {
			return fmt.Errorf("enable: %+v %v", live, err)
		}
		discarded, err := DiscardDesignRevision(tx, 1, current.ID, edited.Revision)
		if err != nil {
			return err
		}
		if discarded.Source != "online" || discarded.Revision != edited.Revision+1 || discarded.BaseVersionID != online.BaseVersionID {
			return fmt.Errorf("discard: %+v", discarded)
		}
		if err := DeleteInitialDesign(tx, 1, current.ID, discarded.Revision); err == nil {
			return errors.New("published entity deleted")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestOwnedSubtableJointDraftRelease(t *testing.T) {
	transaction := isolatedEntityTransactions(t)
	if err := transaction(func(tx *gorm.DB) error {
		parent, err := CreateEntity(tx, 1, CreateInput{Name: "销售合同", APIName: "contract_owned"})
		if err != nil {
			return err
		}
		draft, err := OpenDesignDraft(tx, parent.ID, 1)
		if err != nil {
			return err
		}
		snapshot, err := decodeDesignSnapshot(draft.DesignJSON)
		if err != nil {
			return err
		}
		snapshot.Fields = []model.EntityField{
			{ID: -1, EntityID: parent.ID, Field: "items", Type: "masterDetail", Label: "产品明细", Status: 1},
			{ID: -2, EntityID: parent.ID, Field: "total_amount", Type: "number", Label: "总金额", Status: 1,
				PropsJSON: model.JSONObject{"aggregate": map[string]any{"relation_field": "items", "source_field": "line_amount", "function": "sum"}}},
		}
		snapshot.OwnedSubtables = []OwnedSubtableDesign{{FieldID: -1, Design: &DesignSnapshot{
			EntityDetail: EntityDetail{Fields: []model.EntityField{
				{ID: -1, Field: "quantity", Type: "number", Label: "数量", Status: 1},
				{ID: -2, Field: "price", Type: "number", Label: "单价", Status: 1},
				{ID: -3, Field: "line_amount", Type: "number", Label: "金额", Status: 1, FormulaJSON: model.JSONObject{"expression": "quantity * price", "result_type": "number"}},
			}},
		}}}
		saved, err := SaveDesignDraft(tx, parent.ID, 1, draft.Revision, *snapshot)
		if err != nil {
			return err
		}
		next, err := decodeDesignSnapshot(saved.DesignJSON)
		if err != nil {
			return err
		}
		if len(next.OwnedSubtables) != 1 || next.OwnedSubtables[0].EntityID <= 0 || len(next.Relations) != 1 {
			return errors.New("owned subtable not created in draft")
		}
		child := next.OwnedSubtables[0]
		if tx.Migrator().HasTable(EntityTableName(child.Design.Entity.APIName)) {
			return errors.New("saving owned subtable created physical table")
		}
		list, err := ListEntities(tx, 1, 20, "", -1, 1, nil, true)
		if err != nil || list.Total != 1 {
			return fmt.Errorf("owned entity escaped list: %+v %v", list, err)
		}
		if _, err := OpenManagedDesignDraft(tx, child.EntityID, 1, true); !errors.Is(err, ErrNoPermission) {
			return fmt.Errorf("direct child design opened: %v", err)
		}
		simulation, err := SimulateDesignDraft(tx, parent.ID, SimulationActor{UID: 1, IsSuper: true}, DraftSimulationInput{
			ExpectedRevision: saved.Revision,
			Details: []MasterDetailChange{{RelationID: next.Relations[0].ID, Rows: []MasterDetailRow{
				{Operation: "create", ClientRowID: "a", Fields: map[string]any{"quantity": 2, "price": 6800}},
				{Operation: "create", ClientRowID: "b", Fields: map[string]any{"quantity": 1, "price": 2400}},
			}}},
		})
		if err != nil || fmt.Sprint(simulation.Values["total_amount"]) != "16000" {
			return fmt.Errorf("owned simulation: %+v %v", simulation, err)
		}
		plan, err := PreviewDesignDraft(tx, parent.ID, saved.Revision)
		if err != nil {
			return err
		}
		if plan.Allowed || len(plan.OwnedSubtables) != 1 || len(plan.DDL) < 2 {
			return fmt.Errorf("joint plan should require migrations: %+v", plan)
		}
		for _, sql := range plan.DDL {
			if err := tx.Exec(sql).Error; err != nil {
				return err
			}
		}
		plan, err = PreviewDesignDraft(tx, parent.ID, saved.Revision)
		if err != nil || !plan.Allowed {
			if err == nil && len(plan.OwnedSubtables) > 0 {
				return fmt.Errorf("prepared plan: %+v child: %+v", plan, plan.OwnedSubtables[0].Plan)
			}
			return fmt.Errorf("prepared plan: %+v %v", plan, err)
		}
		released, err := PublishDesignDraft(tx, parent.ID, 1, saved.Revision, plan.Fingerprint)
		if err != nil {
			return err
		}
		if released.BaseVersionID <= 0 {
			return errors.New("parent version missing")
		}
		childLive, err := GetEntity(tx, child.EntityID)
		if err != nil || childLive.Entity.Status != model.EntityStatusPublished || len(childLive.Fields) != 3 {
			return fmt.Errorf("owned version not released: %+v %v", childLive, err)
		}
		parentLive, err := GetEntity(tx, parent.ID)
		if err != nil || parentLive.Entity.Status != model.EntityStatusPublished || len(parentLive.Relations) != 1 || !parentLive.Relations[0].CascadeDelete {
			return fmt.Errorf("parent version not released: %+v %v", parentLive, err)
		}
		// A pure second preview sees both rebased versions, with no artificial changes.
		review, err := PreviewDesignDraft(tx, parent.ID, released.Revision)
		if err != nil || !review.Allowed || len(review.Changes) != 0 {
			return fmt.Errorf("reopened release: %+v %v", review, err)
		}
		// Formal record writes must produce the same total in a transaction.
		data := []MasterDetailChange{{RelationID: parentLive.Relations[0].ID, Rows: []MasterDetailRow{
			{Operation: "create", ClientRowID: "a", Fields: map[string]any{"quantity": 2, "price": 6800}},
			{Operation: "create", ClientRowID: "b", Fields: map[string]any{"quantity": 1, "price": 2400}},
		}}}
		record, err := CreateRecordWithDetails(tx, parentLive.Entity, parentLive.Fields, 1, 0, true, map[string]any{"title": "客户合同"}, data, "owned-1")
		if err != nil {
			return err
		}
		row, err := GetRecord(tx, parentLive.Entity, parentLive.Fields, parentLive.Relations, record.ID, 1, 0, true)
		if err != nil {
			return err
		}
		if fmt.Sprint(row["total_amount"]) != "16000.00" && fmt.Sprint(row["total_amount"]) != "16000" {
			return fmt.Errorf("formal total: %+v", row)
		}
		if _, err := CreateRecord(tx, childLive.Entity, childLive.Fields, 1, 0, true, map[string]any{"quantity": 1}); !errors.Is(err, ErrMasterDetailOwnership) {
			return fmt.Errorf("orphan detail creation: %v", err)
		}
		copiedEntity, err := CopySavedDesign(tx, parent.ID, 1, true, "销售合同副本", "contract_owned_copy")
		if err != nil {
			return err
		}
		copiedDraft, err := GetDesignDraft(tx, copiedEntity.ID)
		if err != nil {
			return err
		}
		copied, err := decodeDesignSnapshot(copiedDraft.DesignJSON)
		if err != nil {
			return err
		}
		if len(copied.OwnedSubtables) != 1 || copied.OwnedSubtables[0].EntityID == child.EntityID ||
			copiedDraft.BaseVersionID != 0 || tx.Migrator().HasTable(EntityTableName(copied.OwnedSubtables[0].Design.Entity.APIName)) {
			return errors.New("copy reused owned child or physical business records")
		}
		// A later joint revision can change a child label without changing the physical table.
		edit, err := decodeDesignSnapshot(released.DesignJSON)
		if err != nil {
			return err
		}
		edit.OwnedSubtables[0].Design.Fields[0].Label = "订购数量"
		revision, err := SaveDesignDraft(tx, parent.ID, 1, released.Revision, *edit)
		if err != nil {
			return err
		}
		review, err = PreviewDesignDraft(tx, parent.ID, revision.Revision)
		if err != nil || !review.Allowed || len(review.DDL) != 0 || len(review.OwnedSubtables[0].Plan.Changes) == 0 {
			return fmt.Errorf("child revision: %+v %v", review, err)
		}
		releasedAgain, err := PublishDesignDraft(tx, parent.ID, 1, revision.Revision, review.Fingerprint)
		if err != nil {
			return err
		}
		restored, err := RestoreDesignVersion(tx, parent.ID, released.BaseVersionID, 1, releasedAgain.Revision)
		if err != nil {
			return err
		}
		current, err := decodeDesignSnapshot(restored.DesignJSON)
		if err != nil || current.OwnedSubtables[0].Design.Fields[0].Label == "订购数量" {
			return fmt.Errorf("child restore: %+v %v", current, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestPreparedDraftUniqueIndex(t *testing.T) {
	transaction := isolatedEntityTransactions(t)
	if err := transaction(func(tx *gorm.DB) error {
		current, err := CreateEntity(tx, 1, CreateInput{Name: "唯一客户", APIName: "unique_client"})
		if err != nil {
			return err
		}
		draft, err := OpenDesignDraft(tx, current.ID, 1)
		if err != nil {
			return err
		}
		snapshot, err := decodeDesignSnapshot(draft.DesignJSON)
		if err != nil {
			return err
		}
		snapshot.Fields = []model.EntityField{{ID: -1, EntityID: current.ID, Field: "customer_no", Label: "客户编号", Type: "input", Status: 1}}
		snapshot.UniqueRules = []model.EntityUniqueRule{{ID: -1, EntityID: current.ID, RuleKey: "uq_customer_no", Name: "客户编号唯一", FieldsJSON: []string{"customer_no"}, IgnoreEmpty: true, Enabled: true}}
		saved, err := SaveDesignDraft(tx, current.ID, 1, draft.Revision, *snapshot)
		if err != nil {
			return err
		}
		plan, err := PreviewDesignDraft(tx, current.ID, saved.Revision)
		if err != nil || plan.Allowed || len(plan.DDL) != 2 {
			return fmt.Errorf("unique plan: %+v %v", plan, err)
		}
		if err := tx.Exec(plan.DDL[0]).Error; err != nil {
			return err
		}
		// Existing index with the same name but wrong definition must not be accepted.
		name := uniqueRuleIndexName(current.ID, "uq_customer_no")
		if err := tx.Exec(fmt.Sprintf("CREATE UNIQUE INDEX %s ON %s (id)", name, EntityTableName(current.APIName))).Error; err != nil {
			return err
		}
		bad, err := PreviewDesignDraft(tx, current.ID, saved.Revision)
		if err != nil || bad.Allowed {
			return fmt.Errorf("wrong index accepted: %+v %v", bad, err)
		}
		if err := tx.Exec("DROP INDEX " + name).Error; err != nil {
			return err
		}
		if err := tx.Exec(plan.DDL[1]).Error; err != nil {
			return err
		}
		plan, err = PreviewDesignDraft(tx, current.ID, saved.Revision)
		if err != nil || !plan.Allowed {
			return fmt.Errorf("prepared unique plan: %+v %v", plan, err)
		}
		if _, err := PublishDesignDraft(tx, current.ID, 1, saved.Revision, plan.Fingerprint); err != nil {
			return err
		}
		detail, err := GetEntity(tx, current.ID)
		if err != nil {
			return err
		}
		if _, err := CreateRecord(tx, detail.Entity, detail.Fields, 1, 0, true, map[string]any{"customer_no": "AC01"}); err != nil {
			return err
		}
		if _, err := CreateRecord(tx, detail.Entity, detail.Fields, 1, 0, true, map[string]any{"customer_no": "AC01"}); !errors.Is(err, ErrUniqueConflict) {
			return fmt.Errorf("unique rule not enforced: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
