package entity

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"gorm.io/gorm"
	"modelorg-api/internal/model"
)

// System columns remain physical record metadata even when placed in a published layout.
func TestSystemDisplayFieldsAgainstPostgres(t *testing.T) {
	transaction := isolatedEntityTransactions(t)
	if err := transaction(func(tx *gorm.DB) error {
		owner := model.User{Username: "audit_owner_test", Nickname: "测试创建人", Status: 1, PasswordHash: "test"}
		other := model.User{Username: "audit_other_test", Nickname: "无关用户", Status: 1, PasswordHash: "test"}
		role := model.Role{Name: "系统字段查看", Code: "audit_display_test", Status: 1}
		for _, item := range []any{&owner, &other, &role} {
			if err := tx.Create(item).Error; err != nil {
				return err
			}
		}
		for _, user := range []model.User{owner, other} {
			if err := tx.Create(&model.UserRole{UserID: user.ID, RoleID: role.ID}).Error; err != nil {
				return err
			}
		}
		e, err := CreateEntity(tx, owner.ID, CreateInput{Name: "系统字段验收", APIName: "audit_display_acceptance", AclMode: model.AclModePrivate})
		if err != nil {
			return err
		}
		draft, err := OpenDesignDraft(tx, e.ID, owner.ID)
		if err != nil {
			return err
		}
		snapshot, err := decodeDesignSnapshot(draft.DesignJSON)
		if err != nil {
			return err
		}
		snapshot.Fields = []model.EntityField{
			{ID: -1, EntityID: e.ID, Label: "名称", Field: "name", Type: "input", Status: 1},
			{ID: -2, EntityID: e.ID, Label: "秘密", Field: "secret", Type: "input", Status: 1},
		}
		snapshot.Entity.TitleField = "name"
		snapshot.Entity.FieldAclEnabled = true
		snapshot.Acls = []model.EntityAcl{{EntityID: e.ID, RoleID: role.ID, CanView: true, CanEdit: true}}
		snapshot.FieldACLs = []model.EntityFieldAcl{{EntityID: e.ID, RoleID: role.ID, FieldID: -1, Access: FieldAccessEdit}}
		codes := []string{"name", "secret", "id", "create_uid", "create_time", "update_uid", "update_time"}
		flat, nodes := []any{}, []any{}
		for _, code := range codes {
			flat = append(flat, map[string]any{"field": code, "visible": true, "width": "full"})
			nodes = append(nodes, map[string]any{"id": "node_" + code, "type": "field", "field": code, "span": 24})
		}
		list := model.JSONObject{"fields": flat, "system_fields_configured": true}
		tree := model.JSONObject{"fields": flat, "form_layout": map[string]any{"version": 1, "nodes": nodes, "mobile": map[string]any{"columns": 1}}}
		snapshot.Layouts = []model.EntityLayout{
			{EntityID: e.ID, LayoutType: "list", Name: "列表", IsDefault: true, SchemaJSON: list},
			{EntityID: e.ID, LayoutType: "new", Name: "表单", IsDefault: true, SchemaJSON: tree},
			{EntityID: e.ID, LayoutType: "detail", Name: "详情", IsDefault: true, SchemaJSON: tree},
		}
		draft, err = SaveDesignDraft(tx, e.ID, owner.ID, draft.Revision, *snapshot)
		if err != nil {
			return err
		}
		live, err := publishAcceptanceDraft(tx, draft, owner.ID)
		if err != nil {
			return err
		}
		if len(live.Fields) != 2 {
			return fmt.Errorf("system metadata persisted as business fields: %v", live.Fields)
		}
		for _, key := range append(append([]string{}, displaySystemColumns...), "is_deleted", "owner") {
			if !errors.Is(IsValidFieldName(key), ErrReservedField) {
				return fmt.Errorf("system name not reserved: %s", key)
			}
		}
		if _, err := normalizeLayoutSchema(map[string]any{"fields": []any{map[string]any{"field": "is_deleted"}}}, map[string]struct{}{"title": {}}); !errors.Is(err, ErrLayoutFieldInvalid) {
			return fmt.Errorf("internal column was accepted in layout: %v", err)
		}
		for _, key := range displaySystemColumns {
			if _, err := CreateRecord(tx, live.Entity, live.Fields, owner.ID, 0, true, map[string]any{"name": "伪造", key: 42}); !errors.Is(err, ErrNoPermission) {
				return fmt.Errorf("forged create field %s: %v", key, err)
			}
		}
		first, err := CreateRecord(tx, live.Entity, live.Fields, owner.ID, 0, true, map[string]any{"name": "第一条", "secret": "不可见"})
		if err != nil {
			return err
		}
		second, err := CreateRecord(tx, live.Entity, live.Fields, owner.ID, 0, true, map[string]any{"name": "第二条"})
		if err != nil {
			return err
		}
		before, err := GetRecord(tx, live.Entity, live.Fields, live.Relations, first, owner.ID, 0, false)
		if err != nil {
			return err
		}
		if _, ok := before["secret"]; ok {
			return fmt.Errorf("secret exposed")
		}
		if fmt.Sprint(before["create_uid"]) != fmt.Sprint(owner.ID) || fmt.Sprint(before["__record_system_labels"]) != "map[create_uid:测试创建人 update_uid:测试创建人]" {
			return fmt.Errorf("audit metadata display wrong: %v", before)
		}
		for _, key := range displaySystemColumns {
			if err := UpdateRecord(tx, live.Entity, live.Fields, owner.ID, 0, true, first, map[string]any{key: 42}, before["update_time"]); !errors.Is(err, ErrNoPermission) {
				return fmt.Errorf("forged update %s: %v", key, err)
			}
		}
		if _, err := GetRecord(tx, live.Entity, live.Fields, live.Relations, first, other.ID, 0, false); !errors.Is(err, ErrRecordNotFound) {
			return fmt.Errorf("unauthorized record read: %v", err)
		}
		layout, err := GetRuntimeLayout(tx, e.ID, "detail", owner.ID, false)
		if err != nil {
			return err
		}
		for _, key := range displaySystemColumns {
			if !slices.ContainsFunc(layout.SchemaJSON["fields"].([]any), func(raw any) bool { item, ok := raw.(map[string]any); return ok && item["field"] == key }) {
				return fmt.Errorf("readonly layout reference filtered: %s", key)
			}
		}
		catalog, err := ListEntityViews(tx, e.ID, owner.ID, false, false)
		if err != nil {
			return err
		}
		for _, key := range displaySystemColumns {
			if catalog.DefaultView.FieldAccess[key] != FieldAccessRead || !slices.Contains(catalog.DefaultView.Config.Fields, key) {
				return fmt.Errorf("system display config missing or writable: %s", key)
			}
		}
		page, err := ListRecords(tx, live.Entity, live.Fields, live.Relations, owner.ID, 0, false, 1, 20, "", nil, "-id")
		if err != nil || page.Total != 2 || fmt.Sprint(page.List[0]["id"]) != fmt.Sprint(second) {
			return fmt.Errorf("sorting by system field: %v %v", page, err)
		}
		view, err := CreateEntityView(tx, e.ID, owner.ID, false, false, EntityViewInput{Name: "系统字段视图", Scope: ViewScopePersonal, ViewType: ViewTypeList,
			Config: EntityViewConfig{Fields: []string{"id", "create_uid", "update_time"}, Sorts: []EntityViewSort{{Field: "id", Direction: "desc"}}}})
		if err != nil {
			return err
		}
		page, err = ListEntityViewRecords(tx, e.ID, view.ID, owner.ID, 0, false, 1, 20, "")
		if err != nil || page.Total != 2 || fmt.Sprint(page.List[0]["id"]) != fmt.Sprint(second) {
			return fmt.Errorf("saved view system sorting: %v %v", page, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
