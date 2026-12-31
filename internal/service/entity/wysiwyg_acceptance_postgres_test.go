package entity

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"modelorg-api/internal/model"

	"gorm.io/gorm"
)

func publishAcceptanceDraft(tx *gorm.DB, draft *model.EntityDesignDraft, uid int64) (*EntityDetail, error) {
	plan, err := PreviewDesignDraft(tx, draft.EntityID, draft.Revision)
	if err != nil {
		return nil, err
	}
	if plan.Allowed || len(plan.DDL) == 0 {
		return nil, errors.New("unprepared acceptance draft unexpectedly publishable")
	}
	for _, statement := range plan.DDL {
		if err := tx.Exec(statement).Error; err != nil {
			return nil, err
		}
	}
	plan, err = PreviewDesignDraft(tx, draft.EntityID, draft.Revision)
	if err != nil {
		return nil, err
	}
	if !plan.Allowed {
		return nil, fmt.Errorf("prepared acceptance draft blocked: %+v", plan)
	}
	if _, err := PublishDesignDraft(tx, draft.EntityID, uid, draft.Revision, plan.Fingerprint); err != nil {
		return nil, err
	}
	return GetEntity(tx, draft.EntityID)
}

func TestWYSIWYGIdentityLookupProjectionAndCopyAgainstPostgres(t *testing.T) {
	transaction := isolatedEntityTransactions(t)
	if err := transaction(func(tx *gorm.DB) error {
		owner := model.User{Username: "sales_test", Nickname: "销售", PasswordHash: "test", Status: 1}
		other := model.User{Username: "other_test", Nickname: "财务", PasswordHash: "test", Status: 1}
		role := model.Role{Name: "销售", Code: "sales_test", Status: 1}
		for _, item := range []any{&owner, &other, &role} {
			if err := tx.Create(item).Error; err != nil {
				return err
			}
		}
		if err := tx.Create(&model.UserRole{UserID: owner.ID, RoleID: role.ID}).Error; err != nil {
			return err
		}

		customer, err := CreateEntity(tx, 1, CreateInput{Name: "客户", APIName: "customer_acceptance", AclMode: model.AclModePrivate})
		if err != nil {
			return err
		}
		draft, err := OpenDesignDraft(tx, customer.ID, 1)
		if err != nil {
			return err
		}
		design, err := decodeDesignSnapshot(draft.DesignJSON)
		if err != nil {
			return err
		}
		design.Fields = []model.EntityField{
			{ID: -1, EntityID: customer.ID, Field: "customer_name", Label: "客户名称", Type: "input", Status: 1},
			{ID: -2, EntityID: customer.ID, Field: "phone", Label: "电话", Type: "input", Status: 1},
			{ID: -3, EntityID: customer.ID, Field: "address", Label: "地址", Type: "input", Status: 1},
		}
		design.Entity.TitleField = "customer_name"
		design.Entity.FieldAclEnabled = true
		design.Acls = []model.EntityAcl{{EntityID: customer.ID, RoleID: role.ID, CanView: true}}
		for _, field := range design.Fields {
			design.FieldACLs = append(design.FieldACLs, model.EntityFieldAcl{EntityID: customer.ID, RoleID: role.ID, FieldID: field.ID, Access: FieldAccessRead})
		}
		draft, err = SaveDesignDraft(tx, customer.ID, 1, draft.Revision, *design)
		if err != nil {
			return err
		}
		target, err := publishAcceptanceDraft(tx, draft, 1)
		if err != nil {
			return err
		}
		visible, err := CreateRecord(tx, target.Entity, target.Fields, owner.ID, 0, true, map[string]any{"customer_name": "同名客户", "phone": "021-12345678", "address": "甲地址"})
		if err != nil {
			return err
		}
		if _, err := CreateRecord(tx, target.Entity, target.Fields, other.ID, 0, true, map[string]any{"customer_name": "同名客户", "phone": "保密电话", "address": "乙地址"}); err != nil {
			return err
		}

		contract, err := CreateEntity(tx, 1, CreateInput{Name: "销售合同", APIName: "contract_acceptance", AclMode: model.AclModePrivate})
		if err != nil {
			return err
		}
		draft, err = OpenDesignDraft(tx, contract.ID, 1)
		if err != nil {
			return err
		}
		design, err = decodeDesignSnapshot(draft.DesignJSON)
		if err != nil {
			return err
		}
		design.Fields = []model.EntityField{
			{ID: -1, EntityID: contract.ID, Field: "customer_id", Label: "签约客户", Type: "lookup", Status: 1, PropsJSON: model.JSONObject{"designer_component": "lookup", "reference_fields": []string{"phone"}}},
			{ID: -2, EntityID: contract.ID, Field: "address", Label: "合同地址", Type: "input", Status: 1},
			{ID: -3, EntityID: contract.ID, Field: "secret", Label: "内部字段", Type: "input", Status: 1},
		}
		design.Relations = []model.EntityRelation{{ID: -1, EntityID: contract.ID, FieldID: -1, Type: "lookup", TargetEntityID: customer.ID, RelationName: "客户", InverseRelationName: "合同", TitleField: "customer_name",
			WritebackJSON: model.JSONObject{"address": map[string]any{"source": "address", "protect_manual": true}}}}
		design.Entity.FieldAclEnabled = true
		design.Acls = []model.EntityAcl{{EntityID: contract.ID, RoleID: role.ID, CanCreate: true, CanEdit: true, CanView: true}}
		design.FieldACLs = []model.EntityFieldAcl{
			{EntityID: contract.ID, FieldID: -1, RoleID: role.ID, Access: FieldAccessEdit},
			{EntityID: contract.ID, FieldID: -2, RoleID: role.ID, Access: FieldAccessEdit},
		}
		draft, err = SaveDesignDraft(tx, contract.ID, 1, draft.Revision, *design)
		if err != nil {
			return err
		}
		policy, err := SimulateDesignDraft(tx, contract.ID, SimulationActor{UID: 900001, IsSuper: true}, DraftSimulationInput{ExpectedRevision: draft.Revision, IdentityUID: owner.ID, PermissionsOnly: true})
		if err != nil {
			return err
		}
		if !policy.CanCreate || policy.FieldAccess["secret"] != FieldAccessHidden || policy.FieldAccess["address"] != FieldAccessEdit {
			return fmt.Errorf("wrong preview policy: %+v", policy)
		}
		saved, err := decodeDesignSnapshot(draft.DesignJSON)
		if err != nil {
			return err
		}
		page, err := PreviewDraftRelationCandidatesAs(tx, contract.ID, saved.Relations[0].ID, draft.Revision, RelationPreviewPrincipal{UID: 900001, IsSuper: true}, owner.ID, "同名", 1, 50)
		if err != nil {
			return err
		}
		if len(page.Records.List) != 1 || fmt.Sprint(page.Records.List[0]["phone"]) != "021-12345678" {
			return fmt.Errorf("unfiltered preview candidates: %+v", page.Records)
		}
		trial, err := SimulateDesignDraft(tx, contract.ID, SimulationActor{UID: 900001, IsSuper: true}, DraftSimulationInput{ExpectedRevision: draft.Revision, IdentityUID: owner.ID, Sample: map[string]any{"customer_id": visible, "address": "手工合同地址"}})
		if err != nil || trial.Values["address"] != "手工合同地址" {
			return fmt.Errorf("manual address overwritten: %+v %v", trial, err)
		}
		if _, err := SimulateDesignDraft(tx, contract.ID, SimulationActor{UID: 900001, IsSuper: true}, DraftSimulationInput{ExpectedRevision: draft.Revision, IdentityUID: owner.ID, Sample: map[string]any{"secret": "越权"}}); !errors.Is(err, ErrNoPermission) {
			return fmt.Errorf("hidden field submitted: %v", err)
		}
		live, err := publishAcceptanceDraft(tx, draft, 1)
		if err != nil {
			return err
		}
		recordID, err := CreateRecord(tx, live.Entity, live.Fields, owner.ID, 0, false, map[string]any{"customer_id": visible, "address": "手工合同地址"})
		if err != nil {
			return err
		}
		row, err := GetRecord(tx, live.Entity, live.Fields, live.Relations, recordID, owner.ID, 0, false)
		if err != nil {
			return err
		}
		if row["address"] != "手工合同地址" || !stringsContains(fmt.Sprint(row["__lookup_references"]), "021-12345678") {
			return fmt.Errorf("incorrect live reference: %+v", row)
		}
		phone := fieldIndex(target.Fields)["phone"]
		if err := tx.Model(&model.EntityFieldAcl{}).Where("entity_id = ? AND field_id = ?", customer.ID, phone.ID).Update("access", FieldAccessHidden).Error; err != nil {
			return err
		}
		row, err = GetRecord(tx, live.Entity, live.Fields, live.Relations, recordID, owner.ID, 0, false)
		if err != nil || stringsContains(fmt.Sprint(row["__lookup_references"]), "021-12345678") || row["address"] != "手工合同地址" {
			return fmt.Errorf("revoked reference leaked: %+v %v", row, err)
		}
		copy, err := CopySavedDesign(tx, contract.ID, 1, true, "合同副本", "contract_acceptance_copy")
		if err != nil {
			return err
		}
		copied, err := GetDesignDraft(tx, copy.ID)
		if err != nil {
			return err
		}
		copiedDesign, err := decodeDesignSnapshot(copied.DesignJSON)
		if err != nil {
			return err
		}
		if copied.BaseVersionID != 0 || len(copiedDesign.Fields) != 3 || len(copiedDesign.Acls) != 0 || copiedDesign.Entity.FieldAclEnabled || tx.Migrator().HasTable(EntityTableName(copy.APIName)) {
			return errors.New("copy carried business state")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func stringsContains(text, part string) bool { return len(part) > 0 && strings.Contains(text, part) }

func TestManagedComponentValidation(t *testing.T) {
	field := model.EntityField{Type: "select", Label: "选项", OptionsJSON: model.JSONArray{{"value": "old", "label": "历史", "disabled": true}, {"value": "new", "label": "新"}}}
	if validateNewChoices(&field, "old", nil) == nil || validateNewChoices(&field, "old", "old") != nil {
		t.Fatal("disabled option compatibility")
	}
	if _, _, err := inspectRichText("<p><strong>安全</strong><a href=\"https://example.com\">链接</a></p>"); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{"<script>alert(1)</script>", "<img src=\"https://example.com/image.png\">", "<a href=\"javascript:alert(1)\">X</a>"} {
		if _, _, err := inspectRichText(raw); err == nil {
			t.Fatalf("unsafe rich text accepted: %s", raw)
		}
	}
	if !validRegionCode("110101", 3) || validRegionCode("999999", 3) || !validRegionCode("110000", 2) {
		t.Fatal("administrative area precision mismatch")
	}
	date := model.EntityField{Type: "date", PropsJSON: model.JSONObject{"designer_component": "date", "date_precision": "month"}}
	value, err := normalizeManagedTemporal(date, "2026-12")
	if err != nil || value != "2026-12-01" {
		t.Fatalf("month storage anchor: %v %v", value, err)
	}
	if display, _ := FormatTemporalValue(date, value); display != "2026-12" {
		t.Fatalf("month display %s", display)
	}
	rangeField := model.EntityField{Type: "datetimerange", PropsJSON: model.JSONObject{"designer_component": "datetimerange", "range_mode": "date"}}
	rangeValue, err := normalizeManagedTemporal(rangeField, []string{"2026-12-01", "2026-12-03"})
	if err != nil {
		t.Fatal(err)
	}
	if display, _ := FormatTemporalValue(rangeField, rangeValue); display != "2026-12-01 ~ 2026-12-03" {
		t.Fatalf("range display %s", display)
	}
	now := time.Date(2026, 12, 31, 17, 0, 0, 0, time.UTC)
	date.DefaultSource = "date"
	if got := ComputeDefaultAt(&date, 1, 1, now); got != "2027-01-01" {
		t.Fatalf("Beijing month default %v", got)
	}
}

func TestWYSIWYGManagedListAndRangeAgainstPostgres(t *testing.T) {
	transaction := isolatedEntityTransactions(t)
	if err := transaction(func(tx *gorm.DB) error {
		entity, err := CreateEntity(tx, 1, CreateInput{Name: "工时", APIName: "work_range_acceptance"})
		if err != nil {
			return err
		}
		draft, err := OpenDesignDraft(tx, entity.ID, 1)
		if err != nil {
			return err
		}
		snapshot, err := decodeDesignSnapshot(draft.DesignJSON)
		if err != nil {
			return err
		}
		snapshot.Fields = []model.EntityField{
			{ID: -1, EntityID: entity.ID, Field: "name", Type: "input", Label: "名称", Status: 1},
			{ID: -2, EntityID: entity.ID, Field: "note", Type: "input", Label: "备注", Status: 1},
			{ID: -3, EntityID: entity.ID, Field: "period", Type: "datetimerange", Label: "时间范围", Status: 1, PropsJSON: model.JSONObject{"designer_component": "datetimerange", "range_mode": "datetime"}},
			{ID: -4, EntityID: entity.ID, Field: "hours", Type: "number", Label: "时长", Status: 1, FormulaJSON: model.JSONObject{"expression": "RANGE_DURATION(period, 'hour')", "result_type": "number"}},
		}
		snapshot.Entity.TitleField = "name"
		snapshot.Layouts = []model.EntityLayout{{EntityID: entity.ID, LayoutType: "list", IsDefault: true, Name: "列表", SchemaJSON: model.JSONObject{"search_fields": []string{"note", "name"}}}}
		draft, err = SaveDesignDraft(tx, entity.ID, 1, draft.Revision, *snapshot)
		if err != nil {
			return err
		}
		live, err := publishAcceptanceDraft(tx, draft, 1)
		if err != nil {
			return err
		}
		first, err := CreateRecord(tx, live.Entity, live.Fields, 1, 0, true, map[string]any{"name": "甲", "note": "检索样例", "period": []string{"2026-12-31T22:00:00+08:00", "2027-01-01T02:00:00+08:00"}})
		if err != nil {
			return err
		}
		second, err := CreateRecord(tx, live.Entity, live.Fields, 1, 0, true, map[string]any{"name": "乙", "note": "检索样例", "period": []string{"2026-12-31T22:00:00+08:00", "2027-01-01T03:00:00+08:00"}})
		if err != nil {
			return err
		}
		page, err := ListRecords(tx, live.Entity, live.Fields, live.Relations, 1, 0, true, 1, 10, "检索样例", nil, "-hours,name")
		if err != nil {
			return err
		}
		if page.Total != 2 || len(page.List) != 2 || fmt.Sprint(page.List[0]["id"]) != fmt.Sprint(second) || fmt.Sprint(page.List[1]["id"]) != fmt.Sprint(first) {
			return fmt.Errorf("list search or multi-column order: %+v", page)
		}
		if got := fmt.Sprint(page.List[1]["hours"]); got != "4" && got != "4.00" {
			return fmt.Errorf("wrong range duration: %s", got)
		}
		page, err = ListRecords(tx, live.Entity, live.Fields, live.Relations, 1, 0, true, 1, 10, "not-present", nil, "name")
		if err != nil || page.Total != 0 {
			return fmt.Errorf("unexpected list match: %+v %v", page, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestDesignerAttachmentMimeUsesDetectedContent(t *testing.T) {
	if designerAttachmentMimeAllowed([]string{".pdf"}, "application/x-dosexec") {
		t.Fatal("disguised executable accepted")
	}
	if !designerAttachmentMimeAllowed([]string{".pdf"}, "application/pdf") || !designerAttachmentMimeAllowed([]string{"image/*"}, "image/png") {
		t.Fatal("valid MIME rejected")
	}
}

func TestWYSIWYGOrganizationScopeAndHistoryAgainstPostgres(t *testing.T) {
	transaction := isolatedEntityTransactions(t)
	if err := transaction(func(tx *gorm.DB) error {
		root := model.Dept{Name: "销售部", Status: 1}
		if err := tx.Create(&root).Error; err != nil {
			return err
		}
		branch := model.Dept{Name: "销售一组", ParentID: root.ID, Status: 1}
		outside := model.Dept{Name: "财务部", Status: 1}
		for _, dept := range []*model.Dept{&branch, &outside} {
			if err := tx.Create(dept).Error; err != nil {
				return err
			}
		}
		active := model.User{Username: "active_sales", Nickname: "销售员", DeptID: branch.ID, Status: 1}
		former := model.User{Username: "former_sales", Nickname: "离职员工", DeptID: branch.ID, Status: 0}
		other := model.User{Username: "finance", Nickname: "财务", DeptID: outside.ID, Status: 1}
		for _, user := range []*model.User{&active, &former, &other} {
			if err := tx.Create(user).Error; err != nil {
				return err
			}
		}
		if err := tx.Model(&model.User{}).Where("id = ?", former.ID).Update("status", 0).Error; err != nil {
			return err
		}
		field := model.EntityField{ID: 1, Field: "sales_owner", Type: "member", Status: 1, PropsJSON: model.JSONObject{"designer_component": "member", "org_scope": "department_tree"}}
		options, err := organizationFieldOptions(tx, field, root.ID)
		if err != nil {
			return err
		}
		if len(options) != 1 || options[0].Value != fmt.Sprint(active.ID) || len(options[0].Path) != 2 {
			return fmt.Errorf("incorrect scoped organization tree: %+v", options)
		}
		if err := validateOrganizationValues(tx, []model.EntityField{field}, map[string]any{field.Field: other.ID}, nil, root.ID); err == nil {
			return errors.New("out-of-scope user accepted")
		}
		if err := validateOrganizationValues(tx, []model.EntityField{field}, map[string]any{field.Field: former.ID}, nil, root.ID); err == nil {
			return errors.New("inactive user accepted")
		}
		row := map[string]any{field.Field: former.ID}
		if err := validateOrganizationValues(tx, []model.EntityField{field}, row, row, root.ID); err != nil {
			return err
		}
		if err := resolveOrganizationLabels(tx, []model.EntityField{field}, []map[string]any{row}); err != nil {
			return err
		}
		if !strings.Contains(fmt.Sprint(row["__organization_labels"]), "离职员工") || !strings.Contains(fmt.Sprint(row["__organization_labels"]), "已停用") {
			return fmt.Errorf("history label absent: %+v", row)
		}
		removeRestrictedFields(RuntimeFieldPolicy{Restricts: true}, []model.EntityField{field}, row)
		if strings.Contains(fmt.Sprint(row), "离职员工") {
			return errors.New("hidden organization label leaked")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
