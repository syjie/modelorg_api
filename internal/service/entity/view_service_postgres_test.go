package entity

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"modelorg-api/internal/model"

	"gorm.io/gorm"
)

func TestEntityViewPermissionsFiltersAndPersistenceAgainstPostgres(t *testing.T) {
	db := openEntityTestDB(t)
	rollback := errors.New("rollback view test")
	err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		apiName := fmt.Sprintf("entity_view_%d", suffix)
		table := EntityTableName(apiName)
		if err := tx.Exec(fmt.Sprintf(`CREATE TABLE %s (
			id bigserial PRIMARY KEY,
			title varchar(255) NOT NULL DEFAULT '',
			name varchar(255),
			secret varchar(255),
			state varchar(32),
			category varchar(255),
			owner bigint NOT NULL DEFAULT 0,
			owner_dept bigint NOT NULL DEFAULT 0,
			is_deleted smallint NOT NULL DEFAULT 0,
			create_uid bigint NOT NULL DEFAULT 0,
			update_uid bigint NOT NULL DEFAULT 0,
			create_time timestamptz NOT NULL DEFAULT now(),
			update_time timestamptz NOT NULL DEFAULT now()
		)`, table)).Error; err != nil {
			return err
		}
		e := &model.Entity{
			Name: "视图权限测试", APIName: apiName, TitleField: "title",
			AclMode: model.AclModeAll, FieldAclEnabled: true,
			Status: model.EntityStatusPublished,
		}
		if err := tx.Create(e).Error; err != nil {
			return err
		}
		fields := []model.EntityField{
			{EntityID: e.ID, Field: "name", Type: "input", Label: "名称", Status: model.FieldStatusEnabled},
			{EntityID: e.ID, Field: "secret", Type: "input", Label: "密级", Status: model.FieldStatusEnabled},
			{EntityID: e.ID, Field: "state", Type: "select", Label: "状态", Status: model.FieldStatusEnabled},
			{EntityID: e.ID, Field: "category", Type: "input", Label: "分类", Status: model.FieldStatusEnabled},
		}
		if err := tx.Create(&fields).Error; err != nil {
			return err
		}
		role := &model.Role{
			Name: "视图角色", Code: fmt.Sprintf("view_role_%d", suffix), Status: 1,
		}
		if err := tx.Create(role).Error; err != nil {
			return err
		}
		inRoleUser := int64(900000 + suffix%100000)
		outRoleUser := inRoleUser + 1
		if err := tx.Table("ya_user_role").Create([]map[string]any{
			{"user_id": inRoleUser, "role_id": role.ID},
		}).Error; err != nil {
			return err
		}
		outRole := &model.Role{
			Name: "视图只读旁观角色", Code: fmt.Sprintf("view_out_role_%d", suffix), Status: 1,
		}
		if err := tx.Create(outRole).Error; err != nil {
			return err
		}
		if err := tx.Table("ya_user_role").Create([]map[string]any{
			{"user_id": outRoleUser, "role_id": outRole.ID},
		}).Error; err != nil {
			return err
		}
		if err := tx.Create(&model.EntityFieldAcl{
			EntityID: e.ID, RoleID: role.ID, FieldID: fields[0].ID, Access: FieldAccessRead,
		}).Error; err != nil {
			return err
		}
		if err := tx.Create(&model.EntityFieldAcl{
			EntityID: e.ID, RoleID: role.ID, FieldID: fields[2].ID, Access: FieldAccessRead,
		}).Error; err != nil {
			return err
		}
		if err := tx.Create(&model.EntityAcl{
			EntityID: e.ID, RoleID: role.ID, CanView: true, CanEdit: false,
		}).Error; err != nil {
			return err
		}
		if err := tx.Create(&model.EntityAcl{
			EntityID: e.ID, RoleID: outRole.ID, CanView: true, CanEdit: false,
		}).Error; err != nil {
			return err
		}
		if err := tx.Table(table).Create([]map[string]any{
			{
				"title": "待处理记录", "name": "A", "secret": "hidden-a", "state": "open",
				"owner": inRoleUser, "create_uid": inRoleUser, "update_uid": inRoleUser,
			},
			{
				"title": "完成记录", "name": "B", "secret": "hidden-b", "state": "done",
				"owner": inRoleUser, "create_uid": inRoleUser, "update_uid": inRoleUser,
			},
		}).Error; err != nil {
			return err
		}

		view, err := CreateEntityView(tx, e.ID, 1, true, true, EntityViewInput{
			Name:     "打开中的记录",
			ViewType: ViewTypeList,
			Config: EntityViewConfig{
				Fields: []string{"title", "name", "state"},
				FilterGroups: []EntityViewFilterGroup{{
					Logic: "and",
					Filters: []EntityViewFilter{{
						Field: "state", Operator: "eq", Value: "open",
					}},
				}},
				Sorts: []EntityViewSort{{Field: "name", Direction: "desc"}},
			},
			RoleIDs: []int64{role.ID},
		})
		if err != nil {
			return fmt.Errorf("create shared view: %w", err)
		}

		catalog, err := ListEntityViews(tx, e.ID, inRoleUser, false, false)
		if err != nil {
			return fmt.Errorf("list authorized catalog: %w", err)
		}
		if len(catalog.Views) != 1 || catalog.Views[0].ID != view.ID {
			return fmt.Errorf("authorized user catalog views = %+v", catalog.Views)
		}
		if catalog.DefaultView.FieldAccess["name"] != FieldAccessRead ||
			catalog.DefaultView.FieldAccess["state"] != FieldAccessRead {
			return fmt.Errorf("readonly field access = %+v", catalog.DefaultView.FieldAccess)
		}
		if _, leaked := catalog.DefaultView.FieldAccess["secret"]; leaked {
			return fmt.Errorf("readonly field access leaked hidden field: %+v", catalog.DefaultView.FieldAccess)
		}
		if !containsString(catalog.DefaultView.Config.Fields, "name") ||
			!containsString(catalog.DefaultView.Config.Fields, "state") {
			return fmt.Errorf("readonly default view fields = %v", catalog.DefaultView.Config.Fields)
		}
		if catalog.Views[0].FieldAccess["name"] != FieldAccessRead ||
			catalog.Views[0].FieldAccess["state"] != FieldAccessRead {
			return fmt.Errorf("shared view readonly access = %+v", catalog.Views[0].FieldAccess)
		}
		var addLogs []model.SystemLog
		if err := tx.Model(&model.SystemLog{}).
			Where(
				"table_name = ? AND pk_id = ? AND event = ?",
				model.EntityView{}.TableName(), view.ID, model.LogEventAdd,
			).
			Find(&addLogs).Error; err != nil {
			return err
		}
		addFields := make(map[string]model.SystemLog, len(addLogs))
		for _, item := range addLogs {
			addFields[item.Field] = item
		}
		for _, field := range []string{"view_type", "is_default", "role_ids", "config_json"} {
			if _, ok := addFields[field]; !ok {
				return fmt.Errorf("create view audit missing field %s: %+v", field, addLogs)
			}
		}
		if addFields["view_type"].NewValue != ViewTypeList ||
			addFields["role_ids"].NewValue != fmt.Sprint(role.ID) {
			return fmt.Errorf("create view audit values = %+v", addLogs)
		}
		nameRefs, err := CollectEntityReferences(tx, e.ID, "name")
		if err != nil {
			return fmt.Errorf("collect view field references: %w", err)
		}
		viewReferenced := false
		for _, ref := range nameRefs.References {
			if ref.Source == ReferenceSourceView &&
				ref.SourceID == view.ID && ref.Field == "name" {
				viewReferenced = true
				if ref.Blocking {
					return fmt.Errorf("view reference should not block disable: %+v", ref)
				}
				if !strings.Contains(ref.JumpURL, fmt.Sprintf("view=%d", view.ID)) {
					return fmt.Errorf("view reference jump url = %s", ref.JumpURL)
				}
			}
		}
		if !viewReferenced {
			return fmt.Errorf("field references missing view %d: %+v", view.ID, nameRefs.References)
		}
		outsiderCatalog, err := ListEntityViews(tx, e.ID, outRoleUser, false, false)
		if err != nil {
			return fmt.Errorf("list outsider catalog: %w", err)
		}
		if len(outsiderCatalog.Views) != 0 {
			return fmt.Errorf("ungranted user saw shared views: %+v", outsiderCatalog.Views)
		}
		cloned, err := CloneEntityView(
			tx, e.ID, view.ID, 1, true, true, EntityViewInput{Name: "复制视图"},
		)
		if err != nil {
			return fmt.Errorf("clone shared view: %w", err)
		}
		if len(cloned.RoleIDs) != 0 {
			return fmt.Errorf("cloned view inherited role grants: %v", cloned.RoleIDs)
		}

		page, err := ListEntityViewRecords(
			tx, e.ID, view.ID, inRoleUser, 0, false, 1, 20, "",
		)
		if err != nil {
			return fmt.Errorf("list view records: %w", err)
		}
		if page.Total != 1 || len(page.List) != 1 || page.List[0]["name"] != "A" {
			return fmt.Errorf("filtered view records = %+v", page)
		}
		if _, leaked := page.List[0]["secret"]; leaked {
			return fmt.Errorf("view record leaked hidden field: %+v", page.List[0])
		}

		badView, err := CreateEntityView(tx, e.ID, 1, true, true, EntityViewInput{
			Name:      "隐藏条件视图",
			ViewType:  ViewTypeList,
			IsDefault: true,
			Config: EntityViewConfig{
				Fields: []string{"title", "name"},
				FilterGroups: []EntityViewFilterGroup{{
					Logic: "and",
					Filters: []EntityViewFilter{{
						Field: "secret", Operator: "eq", Value: "hidden-a",
					}},
				}},
			},
			RoleIDs: []int64{role.ID},
		})
		if err != nil {
			return err
		}
		if _, err := ListEntityViewRecords(
			tx, e.ID, badView.ID, inRoleUser, 0, false, 1, 20, "",
		); !errors.Is(err, ErrViewUnavailable) {
			return fmt.Errorf("hidden filter error = %v, want ErrViewUnavailable", err)
		}
		secretRefs, err := CollectEntityReferences(tx, e.ID, "secret")
		if err != nil {
			return fmt.Errorf("collect hidden filter view references: %w", err)
		}
		hiddenFilterReferenced := false
		for _, ref := range secretRefs.References {
			if ref.Source == ReferenceSourceView &&
				ref.SourceID == badView.ID && ref.Field == "secret" {
				hiddenFilterReferenced = true
			}
		}
		if !hiddenFilterReferenced {
			return fmt.Errorf(
				"field references missing hidden filter view %d: %+v",
				badView.ID, secretRefs.References,
			)
		}
		if _, unavailableErr := ListEntityViewRecords(
			tx, e.ID, badView.ID, inRoleUser, 0, false, 1, 20, "",
		); unavailableErr == nil ||
			strings.Contains(unavailableErr.Error(), "secret") ||
			strings.Contains(unavailableErr.Error(), "hidden-a") {
			return fmt.Errorf("unavailable view error leaked hidden config: %v", unavailableErr)
		}
		unavailableCatalog, err := ListEntityViews(tx, e.ID, inRoleUser, false, false)
		if err != nil {
			return fmt.Errorf("list catalog with unavailable default: %w", err)
		}
		if unavailableCatalog.PreferredViewID != badView.ID {
			return fmt.Errorf(
				"unavailable default preferred_view_id = %d, want %d",
				unavailableCatalog.PreferredViewID, badView.ID,
			)
		}
		var unavailable *EntityViewDTO
		for index := range unavailableCatalog.Views {
			if unavailableCatalog.Views[index].ID == badView.ID {
				unavailable = &unavailableCatalog.Views[index]
				break
			}
		}
		if unavailable == nil {
			return fmt.Errorf("unavailable default view was dropped from catalog: %+v", unavailableCatalog.Views)
		}
		if unavailable.Available || len(unavailable.Issues) == 0 {
			return fmt.Errorf("unavailable default view state = %+v", *unavailable)
		}
		issueText := strings.Join(unavailable.Issues, "；")
		if strings.Contains(issueText, "secret") || strings.Contains(issueText, "hidden-a") {
			return fmt.Errorf("restricted view issues leaked hidden field: %v", unavailable.Issues)
		}
		configText, marshalErr := json.Marshal(unavailable.Config)
		if marshalErr != nil {
			return marshalErr
		}
		if strings.Contains(string(configText), "secret") ||
			strings.Contains(string(configText), "hidden-a") {
			return fmt.Errorf("restricted view config leaked hidden field: %s", configText)
		}
		if _, err := CreateEntityView(tx, e.ID, 1, true, true, EntityViewInput{
			Name:     "空筛选组视图",
			ViewType: ViewTypeList,
			Config: EntityViewConfig{
				Fields: []string{"title", "name"},
				FilterGroups: []EntityViewFilterGroup{{
					Logic: "and", Filters: []EntityViewFilter{},
				}},
			},
			RoleIDs: []int64{role.ID},
		}); !errors.Is(err, ErrViewInvalid) {
			return fmt.Errorf("empty filter group create error = %v, want ErrViewInvalid", err)
		}
		legacyEmpty, err := CreateEntityView(tx, e.ID, 1, true, true, EntityViewInput{
			Name:     "历史空筛选组",
			ViewType: ViewTypeList,
			Config: EntityViewConfig{
				Fields: []string{"title", "name"},
				FilterGroups: []EntityViewFilterGroup{{
					Logic: "and",
					Filters: []EntityViewFilter{{
						Field: "state", Operator: "eq", Value: "open",
					}},
				}},
			},
			RoleIDs: []int64{role.ID},
		})
		if err != nil {
			return err
		}
		storedEmpty, err := encodeViewConfig(EntityViewConfig{
			Fields:       []string{"title", "name"},
			FilterLogic:  "and",
			FilterGroups: []EntityViewFilterGroup{{Logic: "and", Filters: []EntityViewFilter{}}},
			Sorts:        []EntityViewSort{},
			GroupBy:      []string{},
		})
		if err != nil {
			return err
		}
		if err := tx.Model(&model.EntityView{}).
			Where("id = ?", legacyEmpty.ID).
			Update("config_json", storedEmpty).Error; err != nil {
			return err
		}
		if _, err := ListEntityViewRecords(
			tx, e.ID, legacyEmpty.ID, inRoleUser, 0, false, 1, 20, "",
		); !errors.Is(err, ErrViewUnavailable) {
			return fmt.Errorf("legacy empty filter group error = %v, want ErrViewUnavailable", err)
		}
		adminViews, err := ListEntityViews(tx, e.ID, 1, true, true)
		if err != nil {
			return fmt.Errorf("list admin catalog with unavailable view: %w", err)
		}
		var adminUnavailable *EntityViewDTO
		for index := range adminViews.Views {
			if adminViews.Views[index].ID == legacyEmpty.ID {
				adminUnavailable = &adminViews.Views[index]
				break
			}
		}
		if adminUnavailable == nil || adminUnavailable.Available ||
			len(adminUnavailable.Issues) == 0 {
			return fmt.Errorf("admin catalog unavailable view state = %+v", adminViews.Views)
		}

		deletable, err := CreateEntityView(tx, e.ID, 1, true, true, EntityViewInput{
			Name:     "待删除共享视图",
			ViewType: ViewTypeList,
			Config: EntityViewConfig{
				Fields: []string{"title", "name"},
			},
			RoleIDs: []int64{role.ID},
		})
		if err != nil {
			return err
		}
		if err := DeleteEntityView(tx, e.ID, deletable.ID, 1, true, true); err != nil {
			return err
		}
		var deleteLogs []model.SystemLog
		if err := tx.Model(&model.SystemLog{}).
			Where(
				"table_name = ? AND pk_id = ? AND event = ?",
				model.EntityView{}.TableName(), deletable.ID, model.LogEventDelete,
			).
			Find(&deleteLogs).Error; err != nil {
			return err
		}
		deleteFields := make(map[string]model.SystemLog, len(deleteLogs))
		for _, item := range deleteLogs {
			deleteFields[item.Field] = item
		}
		if _, ok := deleteFields["role_ids"]; !ok ||
			!strings.Contains(deleteFields["role_ids"].OldValue, fmt.Sprint(role.ID)) ||
			deleteFields["view_type"].OldValue != ViewTypeList {
			return fmt.Errorf("delete view audit = %+v", deleteLogs)
		}

		fieldDependentView, err := CreateEntityView(tx, e.ID, 1, true, true, EntityViewInput{
			Name:     "字段停用测试视图",
			ViewType: ViewTypeList,
			Config: EntityViewConfig{
				Fields: []string{"title", "category"},
				FilterGroups: []EntityViewFilterGroup{{
					Logic: "and",
					Filters: []EntityViewFilter{{
						Field: "category", Operator: "eq", Value: "A",
					}},
				}},
			},
		})
		if err != nil {
			return fmt.Errorf("create field dependent view: %w", err)
		}
		if err := DisableField(tx, 1, fields[3].ID); err != nil {
			return fmt.Errorf("disable field referenced by view: %w", err)
		}
		afterDisable, err := ListEntityViews(tx, e.ID, 1, true, true)
		if err != nil {
			return fmt.Errorf("list views after disable: %w", err)
		}
		var disabledView *EntityViewDTO
		for index := range afterDisable.Views {
			if afterDisable.Views[index].ID == fieldDependentView.ID {
				disabledView = &afterDisable.Views[index]
				break
			}
		}
		if disabledView == nil || disabledView.Available ||
			!strings.Contains(strings.Join(disabledView.Issues, "；"), "category") {
			return fmt.Errorf("view after field disable = %+v", disabledView)
		}
		if _, err := ListEntityViewRecords(
			tx, e.ID, fieldDependentView.ID, 1, 0, true, 1, 20, "",
		); !errors.Is(err, ErrViewUnavailable) {
			return fmt.Errorf("disabled field view error = %v, want ErrViewUnavailable", err)
		}
		return rollback
	})
	if err != nil && !errors.Is(err, rollback) {
		t.Fatalf("entity view postgres test error = %v", err)
	}
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
