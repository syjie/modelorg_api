package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"modelorg-api/internal/middleware"
	"modelorg-api/internal/model"
	"modelorg-api/internal/service/entity"

	"github.com/gin-gonic/gin"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestFlowMenuUserReadsMasterDetailsAndLookupCandidatesAgainstPostgres(
	t *testing.T,
) {
	dsn := os.Getenv("FLOW_TEST_DB_DSN")
	if dsn == "" {
		t.Skip("FLOW_TEST_DB_DSN not set")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}

	rollback := errors.New("rollback flow menu master detail access test")
	err = db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		user := model.User{
			Username: fmt.Sprintf("flow_menu_user_%d", suffix),
			Nickname: "流程菜单用户",
			DeptID:   31,
			Status:   model.UserStatusEnabled,
		}
		if err := tx.Create(&user).Error; err != nil {
			return err
		}
		role := model.Role{
			Name:   "流程菜单角色",
			Code:   fmt.Sprintf("flow_menu_%d", suffix),
			Status: 1,
		}
		if err := tx.Create(&role).Error; err != nil {
			return err
		}
		if err := tx.Create(&model.UserRole{
			UserID: user.ID,
			RoleID: role.ID,
		}).Error; err != nil {
			return err
		}

		parent := model.Entity{
			Name:       "流程主表",
			APIName:    fmt.Sprintf("flow_menu_parent_%d", suffix),
			TitleField: "name",
			AclMode:    model.AclModePrivate,
			LabelsJSON: model.JSONObject{},
			Status:     model.EntityStatusPublished,
			Version:    1,
		}
		child := model.Entity{
			Name:       "流程明细",
			APIName:    fmt.Sprintf("flow_menu_child_%d", suffix),
			TitleField: "item",
			AclMode:    model.AclModePrivate,
			LabelsJSON: model.JSONObject{},
			Status:     model.EntityStatusPublished,
			Version:    1,
		}
		target := model.Entity{
			Name:       "查找目标",
			APIName:    fmt.Sprintf("flow_menu_target_%d", suffix),
			TitleField: "name",
			AclMode:    model.AclModePrivate,
			LabelsJSON: model.JSONObject{},
			Status:     model.EntityStatusPublished,
			Version:    1,
		}
		if err := tx.Create(&parent).Error; err != nil {
			return err
		}
		if err := tx.Create(&child).Error; err != nil {
			return err
		}
		if err := tx.Create(&target).Error; err != nil {
			return err
		}

		parentName := model.EntityField{
			EntityID:     parent.ID,
			Field:        "name",
			Type:         "input",
			Label:        "名称",
			ValidateJSON: model.JSONObject{},
			OptionsJSON:  model.JSONArray{},
			PropsJSON:    model.JSONObject{},
			FormulaJSON:  model.JSONObject{},
			LabelsJSON:   model.JSONObject{},
			Status:       model.FieldStatusEnabled,
			Sort:         1,
		}
		parentItems := model.EntityField{
			EntityID:     parent.ID,
			Field:        "items",
			Type:         "masterDetail",
			Label:        "明细",
			ValidateJSON: model.JSONObject{},
			OptionsJSON:  model.JSONArray{},
			PropsJSON:    model.JSONObject{},
			FormulaJSON:  model.JSONObject{},
			LabelsJSON:   model.JSONObject{},
			Status:       model.FieldStatusEnabled,
			Sort:         2,
		}
		parentCategory := model.EntityField{
			EntityID:     parent.ID,
			Field:        "category",
			Type:         "lookup",
			Label:        "分类",
			ValidateJSON: model.JSONObject{},
			OptionsJSON:  model.JSONArray{},
			PropsJSON:    model.JSONObject{},
			FormulaJSON:  model.JSONObject{},
			LabelsJSON:   model.JSONObject{},
			Status:       model.FieldStatusEnabled,
			Sort:         3,
		}
		childItem := model.EntityField{
			EntityID:     child.ID,
			Field:        "item",
			Type:         "input",
			Label:        "项目",
			ValidateJSON: model.JSONObject{},
			OptionsJSON:  model.JSONArray{},
			PropsJSON:    model.JSONObject{},
			FormulaJSON:  model.JSONObject{},
			LabelsJSON:   model.JSONObject{},
			Status:       model.FieldStatusEnabled,
			Sort:         1,
		}
		childType := model.EntityField{
			EntityID:     child.ID,
			Field:        "item_type",
			Type:         "lookup",
			Label:        "类型",
			ValidateJSON: model.JSONObject{},
			OptionsJSON:  model.JSONArray{},
			PropsJSON:    model.JSONObject{},
			FormulaJSON:  model.JSONObject{},
			LabelsJSON:   model.JSONObject{},
			Status:       model.FieldStatusEnabled,
			Sort:         2,
		}
		targetName := model.EntityField{
			EntityID:     target.ID,
			Field:        "name",
			Type:         "input",
			Label:        "名称",
			ValidateJSON: model.JSONObject{},
			OptionsJSON:  model.JSONArray{},
			PropsJSON:    model.JSONObject{},
			FormulaJSON:  model.JSONObject{},
			LabelsJSON:   model.JSONObject{},
			Status:       model.FieldStatusEnabled,
			Sort:         1,
		}
		fields := []model.EntityField{
			parentName,
			parentItems,
			parentCategory,
			childItem,
			childType,
			targetName,
		}
		if err := tx.Create(&fields).Error; err != nil {
			return err
		}
		parentName = fields[0]
		parentItems = fields[1]
		parentCategory = fields[2]
		childItem = fields[3]
		childType = fields[4]
		targetName = fields[5]
		_ = parentName
		_ = targetName

		masterDetailRelation := model.EntityRelation{
			EntityID:            parent.ID,
			Type:                modelMasterDetailRelationType,
			FieldID:             parentItems.ID,
			TargetEntityID:      child.ID,
			RelationName:        "明细",
			InverseRelationName: "主表",
			FieldFiltersJSON:    model.JSONObject{},
			DisplayFieldsJSON:   []string{},
			TitleField:          "item",
			SortJSON:            model.JSONObject{},
			WritebackJSON:       model.JSONObject{},
		}
		parentLookupRelation := model.EntityRelation{
			EntityID:         parent.ID,
			Type:             "lookup",
			FieldID:          parentCategory.ID,
			TargetEntityID:   target.ID,
			RelationName:     "分类",
			FieldFiltersJSON: model.JSONObject{},
			TitleField:       "name",
			DisplayFieldsJSON: []string{
				"name",
			},
			SortJSON:      model.JSONObject{},
			WritebackJSON: model.JSONObject{},
		}
		childLookupRelation := model.EntityRelation{
			EntityID:         child.ID,
			Type:             "lookup",
			FieldID:          childType.ID,
			TargetEntityID:   target.ID,
			RelationName:     "类型",
			FieldFiltersJSON: model.JSONObject{},
			TitleField:       "name",
			DisplayFieldsJSON: []string{
				"name",
			},
			SortJSON:      model.JSONObject{},
			WritebackJSON: model.JSONObject{},
		}
		if err := tx.Create(&masterDetailRelation).Error; err != nil {
			return err
		}
		if err := tx.Create(&parentLookupRelation).Error; err != nil {
			return err
		}
		if err := tx.Create(&childLookupRelation).Error; err != nil {
			return err
		}

		parentTable := entity.EntityTableName(parent.APIName)
		childTable := entity.EntityTableName(child.APIName)
		targetTable := entity.EntityTableName(target.APIName)
		for _, statement := range []string{
			fmt.Sprintf(`
				CREATE TABLE %s (
					id bigserial PRIMARY KEY,
					title varchar(255) NOT NULL DEFAULT '',
					owner bigint NOT NULL DEFAULT 0,
					owner_dept bigint NOT NULL DEFAULT 0,
					status int NOT NULL DEFAULT 1,
					is_deleted smallint NOT NULL DEFAULT 0,
					master_id bigint NOT NULL DEFAULT 0,
					sort_no bigint NOT NULL DEFAULT 0,
					create_uid bigint NOT NULL DEFAULT 0,
					update_uid bigint NOT NULL DEFAULT 0,
					create_time timestamptz NOT NULL DEFAULT now(),
					update_time timestamptz NOT NULL DEFAULT now(),
					name varchar(255) NOT NULL DEFAULT '',
					category_id bigint NOT NULL DEFAULT 0
				)
			`, parentTable),
			fmt.Sprintf(`
				CREATE TABLE %s (
					id bigserial PRIMARY KEY,
					title varchar(255) NOT NULL DEFAULT '',
					owner bigint NOT NULL DEFAULT 0,
					owner_dept bigint NOT NULL DEFAULT 0,
					status int NOT NULL DEFAULT 1,
					is_deleted smallint NOT NULL DEFAULT 0,
					master_id bigint NOT NULL DEFAULT 0,
					sort_no bigint NOT NULL DEFAULT 0,
					create_uid bigint NOT NULL DEFAULT 0,
					update_uid bigint NOT NULL DEFAULT 0,
					create_time timestamptz NOT NULL DEFAULT now(),
					update_time timestamptz NOT NULL DEFAULT now(),
					item varchar(255) NOT NULL DEFAULT '',
					item_type_id bigint NOT NULL DEFAULT 0
				)
			`, childTable),
			fmt.Sprintf(`
				CREATE TABLE %s (
					id bigserial PRIMARY KEY,
					title varchar(255) NOT NULL DEFAULT '',
					owner bigint NOT NULL DEFAULT 0,
					owner_dept bigint NOT NULL DEFAULT 0,
					status int NOT NULL DEFAULT 1,
					is_deleted smallint NOT NULL DEFAULT 0,
					master_id bigint NOT NULL DEFAULT 0,
					sort_no bigint NOT NULL DEFAULT 0,
					create_uid bigint NOT NULL DEFAULT 0,
					update_uid bigint NOT NULL DEFAULT 0,
					create_time timestamptz NOT NULL DEFAULT now(),
					update_time timestamptz NOT NULL DEFAULT now(),
					name varchar(255) NOT NULL DEFAULT ''
				)
			`, targetTable),
		} {
			if err := tx.Exec(statement).Error; err != nil {
				return err
			}
		}

		var targetID int64
		if err := tx.Raw(
			fmt.Sprintf(
				"INSERT INTO %s (title, owner, owner_dept, name) VALUES (?, ?, ?, ?) RETURNING id",
				targetTable,
			),
			"查找目标一",
			user.ID,
			user.DeptID,
			"查找目标一",
		).Scan(&targetID).Error; err != nil {
			return err
		}
		var parentID int64
		if err := tx.Raw(
			fmt.Sprintf(
				"INSERT INTO %s (title, owner, owner_dept, name, category_id) VALUES (?, ?, ?, ?, ?) RETURNING id",
				parentTable,
			),
			"流程主记录",
			user.ID,
			user.DeptID,
			"流程主记录",
			targetID,
		).Scan(&parentID).Error; err != nil {
			return err
		}
		if err := tx.Exec(
			fmt.Sprintf(
				"INSERT INTO %s (title, owner, owner_dept, master_id, item, item_type_id) VALUES (?, ?, ?, ?, ?, ?)",
				childTable,
			),
			"明细一",
			user.ID,
			user.DeptID,
			parentID,
			"明细一",
			targetID,
		).Error; err != nil {
			return err
		}

		for _, entityID := range []int64{parent.ID, child.ID, target.ID} {
			if err := tx.Create(&model.EntityAcl{
				EntityID:  entityID,
				RoleID:    role.ID,
				CanView:   true,
				CanCreate: true,
				CanEdit:   true,
				CanDelete: true,
			}).Error; err != nil {
				return err
			}
		}

		flow := model.FlowDefinition{
			Name:         "流程菜单主从流程",
			APIName:      fmt.Sprintf("flow_menu_flow_%d", suffix),
			FormMode:     model.FlowFormModeReference,
			EntityID:     parent.ID,
			Status:       model.FlowStatusPublished,
			Version:      1,
			Type:         model.FlowKindNormal,
			SettingsJSON: model.JSONObject{},
			FormJSON:     model.JSONObject{},
			FillJSON:     model.JSONObject{},
			FlowJSON:     model.JSONArray{},
			CreateUID:    user.ID,
			UpdateUID:    user.ID,
		}
		if err := tx.Create(&flow).Error; err != nil {
			return err
		}
		menu := model.Menu{
			Title:      "流程发起",
			Path:       fmt.Sprintf("/app/flows/%d/start", flow.ID),
			TargetType: model.MenuTargetTypeFlow,
			TargetID:   flow.ID,
			Status:     1,
		}
		if err := tx.Create(&menu).Error; err != nil {
			return err
		}
		if err := tx.Create(&model.RoleMenu{
			RoleID: role.ID,
			MenuID: menu.ID,
		}).Error; err != nil {
			return err
		}
		blockedUser := model.User{
			Username: fmt.Sprintf("flow_menu_blocked_%d", suffix),
			Nickname: "无实体权限用户",
			DeptID:   31,
			Status:   model.UserStatusEnabled,
		}
		if err := tx.Create(&blockedUser).Error; err != nil {
			return err
		}
		blockedRole := model.Role{
			Name:   "仅流程菜单无实体权限角色",
			Code:   fmt.Sprintf("flow_blocked_%d", suffix),
			Status: 1,
		}
		if err := tx.Create(&blockedRole).Error; err != nil {
			return err
		}
		if err := tx.Create(&model.UserRole{
			UserID: blockedUser.ID,
			RoleID: blockedRole.ID,
		}).Error; err != nil {
			return err
		}
		if err := tx.Create(&model.RoleMenu{
			RoleID: blockedRole.ID,
			MenuID: menu.ID,
		}).Error; err != nil {
			return err
		}

		router := newEntityMasterDetailAccessTestRouter(
			tx, user.ID, user.DeptID,
		)
		details := performEntityAccessRequest(
			t,
			router,
			fmt.Sprintf(
				"/api/v1/entity/%d/data/%d/details?relation_id=%d&page=1&limit=50",
				parent.ID,
				parentID,
				masterDetailRelation.ID,
			),
		)
		if details.Code != 0 {
			return fmt.Errorf("master details response = %+v", details)
		}
		var masterDetails struct {
			Details []struct {
				RelationID     int64            `json:"relation_id"`
				TargetEntityID int64            `json:"target_entity_id"`
				Rows           []map[string]any `json:"rows"`
			} `json:"details"`
		}
		if err := json.Unmarshal(details.Data, &masterDetails); err != nil {
			return err
		}
		if len(masterDetails.Details) != 1 ||
			masterDetails.Details[0].RelationID != masterDetailRelation.ID ||
			masterDetails.Details[0].TargetEntityID != child.ID ||
			len(masterDetails.Details[0].Rows) != 1 ||
			masterDetails.Details[0].Rows[0]["item"] != "明细一" {
			return fmt.Errorf("master details data = %+v", masterDetails)
		}

		childSchema := performEntityAccessRequest(
			t,
			router,
			fmt.Sprintf("/api/v1/entity/%d", child.ID),
		)
		if childSchema.Code != 0 {
			return fmt.Errorf("child runtime schema response = %+v", childSchema)
		}

		candidates := performEntityAccessRequest(
			t,
			router,
			fmt.Sprintf(
				"/api/v1/entity/%d/relations/%d/candidates?page=1&limit=50",
				child.ID,
				childLookupRelation.ID,
			),
		)
		if candidates.Code != 0 {
			return fmt.Errorf("lookup candidates response = %+v", candidates)
		}
		var page struct {
			Records struct {
				Total int64            `json:"total"`
				List  []map[string]any `json:"list"`
			} `json:"records"`
		}
		if err := json.Unmarshal(candidates.Data, &page); err != nil {
			return err
		}
		if page.Records.Total != 1 ||
			len(page.Records.List) != 1 ||
			page.Records.List[0]["id"] == nil ||
			page.Records.List[0]["name"] != "查找目标一" {
			return fmt.Errorf("lookup candidates data = %+v", page)
		}

		blockedRouter := newEntityMasterDetailAccessTestRouter(
			tx, blockedUser.ID, blockedUser.DeptID,
		)
		for _, check := range []struct {
			name string
			path string
		}{
			{
				name: "parent runtime schema",
				path: fmt.Sprintf("/api/v1/entity/%d", parent.ID),
			},
			{
				name: "child runtime schema",
				path: fmt.Sprintf("/api/v1/entity/%d", child.ID),
			},
			{
				name: "runtime layout",
				path: fmt.Sprintf(
					"/api/v1/entity/%d/layouts/detail",
					parent.ID,
				),
			},
			{
				name: "master details",
				path: fmt.Sprintf(
					"/api/v1/entity/%d/data/%d/details?relation_id=%d",
					parent.ID,
					parentID,
					masterDetailRelation.ID,
				),
			},
			{
				name: "lookup candidates",
				path: fmt.Sprintf(
					"/api/v1/entity/%d/relations/%d/candidates",
					child.ID,
					childLookupRelation.ID,
				),
			},
		} {
			blocked := performEntityAccessRequest(
				t, blockedRouter, check.path,
			)
			if blocked.Code != 403 {
				return fmt.Errorf(
					"%s should be denied by entity ACL: %+v",
					check.name,
					blocked,
				)
			}
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("flow menu master detail access transaction: %v", err)
	}
}

const modelMasterDetailRelationType = "master_detail"

func newEntityMasterDetailAccessTestRouter(
	db *gorm.DB,
	uid, deptID int64,
) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	group := router.Group("/api/v1")
	group.Use(func(c *gin.Context) {
		c.Set(middleware.CtxUID, uid)
		c.Set(middleware.CtxDeptID, deptID)
		c.Set(middleware.CtxIsSuper, false)
		c.Next()
	})
	group.GET("/entity/:id", EntityRuntimeDetail(db))
	group.GET(
		"/entity/:id/layouts/:layoutType",
		EntityRuntimeLayoutGet(db),
	)
	group.GET(
		"/entity/:id/data/:dataId/details",
		EntityDataMasterDetails(db),
	)
	group.GET(
		"/entity/:id/relations/:relationId/candidates",
		EntityLookupCandidates(db),
	)
	return router
}

func performEntityAccessRequest(
	t *testing.T,
	router *gin.Engine,
	path string,
) flowTestResponse {
	t.Helper()
	request := httptest.NewRequest(http.MethodGet, path, nil)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("%s http status = %d, want 200", path, recorder.Code)
	}
	var response flowTestResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("%s response = %q: %v", path, recorder.Body.String(), err)
	}
	return response
}
