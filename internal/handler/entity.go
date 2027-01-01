package handler

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"modelorg-api/internal/pkg/jsoncodec"
	"modelorg-api/internal/pkg/response"
	"modelorg-api/internal/service/entity"
	"modelorg-api/internal/service/system"
	"modelorg-api/internal/service/workflow"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// entityErr 统一业务错误映射（http 恒 200，code 区分语义）。
func entityErr(c *gin.Context, err error) {
	var draftConflict *entity.DraftConflict
	if errors.As(err, &draftConflict) {
		response.ErrorWithData(c, 409, err.Error(), draftConflict.Current)
		return
	}
	var versionConflict *entity.MasterDetailVersionConflict
	if errors.As(err, &versionConflict) {
		response.ErrorWithData(
			c, 409, err.Error(), versionConflict.Data(),
		)
		return
	}
	switch {
	case errors.Is(err, entity.ErrEntityNotFound),
		errors.Is(err, entity.ErrRecordNotFound),
		errors.Is(err, entity.ErrLayoutNotFound),
		errors.Is(err, entity.ErrViewNotFound),
		errors.Is(err, entity.ErrTemplateNotFound):
		response.Error(c, 404, err.Error())
	case errors.Is(err, entity.ErrNoPermission):
		response.Error(c, 403, err.Error())
	case errors.Is(err, system.ErrRuntimeForbidden):
		response.Error(c, 403, err.Error())
	case errors.Is(err, entity.ErrFieldInUse),
		errors.Is(err, entity.ErrEntityInUse),
		errors.Is(err, entity.ErrPermissionRevisionConflict),
		errors.Is(err, entity.ErrDesignRevisionConflict),
		errors.Is(err, entity.ErrUniqueConflict),
		errors.Is(err, entity.ErrVersionConflict),
		errors.Is(err, entity.ErrSignatureConflict),
		errors.Is(err, entity.ErrDesignDraftRequired),
		errors.Is(err, entity.ErrViewNameConflict),
		errors.Is(err, entity.ErrViewVersionConflict),
		errors.Is(err, entity.ErrViewUnavailable),
		errors.Is(err, entity.ErrTemplateNameConflict),
		errors.Is(err, entity.ErrMasterDetailOwnership),
		errors.Is(err, entity.ErrMasterDetailIdempotency):
		response.Error(c, 409, err.Error())
	case errors.Is(err, entity.ErrUniqueRuleNotFound),
		errors.Is(err, entity.ErrMaintenanceTaskNotFound),
		errors.Is(err, entity.ErrAutomationNotFound):
		response.Error(c, 404, err.Error())
	default:
		response.Error(c, 400, err.Error())
	}
}

func EntityCreate(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		u := cur(c)
		var req struct {
			ModuleID    int64   `json:"module_id"`
			DirectoryID int64   `json:"directory_id"`
			MenuVisible *bool   `json:"menu_visible"`
			Name        string  `json:"name"`
			APIName     string  `json:"api_name"`
			TitleField  string  `json:"title_field"`
			AclMode     string  `json:"acl_mode"`
			AclUIDJSON  []int64 `json:"acl_uid_json"`
			Remark      string  `json:"remark"`
			IsSystem    bool    `json:"is_system"`
		}
		if err := bindJSONUseNumber(c, &req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		e, err := entity.CreateEntity(db, u.UID, entity.CreateInput{
			ModuleID:    req.ModuleID,
			DirectoryID: req.DirectoryID,
			MenuVisible: req.MenuVisible,
			Name:        req.Name,
			APIName:     req.APIName,
			TitleField:  req.TitleField,
			AclMode:     req.AclMode,
			AclUIDJSON:  req.AclUIDJSON,
			Remark:      req.Remark,
			IsSystem:    req.IsSystem,
		})
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, e)
	}
}

// EntityNavigationUpdate 更新实体所属模块、目录及菜单显示状态。
func EntityNavigationUpdate(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var input entity.NavigationInput
		if err := bindJSONUseNumber(c, &input); err != nil {
			entityErr(c, err)
			return
		}
		if err := entity.UpdateEntityNavigation(db, cur(c).UID, pathID(c), input); err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, gin.H{"id": pathID(c)})
	}
}

func EntityList(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		u := cur(c)
		page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
		limit, _ := strconv.Atoi(c.DefaultQuery("limit", "20"))
		status, err := parseStatusQuery(c.Query("status"))
		if err != nil {
			response.Error(c, 400, "参数错误：status 必须是整数")
			return
		}
		roleIDs, err := entity.UserRoleIDs(db, u.UID)
		if err != nil {
			entityErr(c, err)
			return
		}
		moduleID, err := systemQueryOptionalID(c, "module_id")
		if err != nil {
			entityErr(c, err)
			return
		}
		directoryID, err := systemQueryOptionalID(c, "directory_id")
		if err != nil {
			entityErr(c, err)
			return
		}
		entityID, err := systemQueryOptionalID(c, "entity_id")
		if err != nil {
			entityErr(c, err)
			return
		}
		result, err := entity.ListEntitiesByNavigation(db, page, limit, c.Query("keyword"), status, roleIDs, u.IsSuper, moduleID, directoryID, entityID)
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// EntityNavigationList 返回完整实体管理目录所需的实体节点。
func EntityNavigationList(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		result, err := entity.ListEntityNavigation(db)
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// parseStatusQuery 解析实体列表 status 查询参数。
// 缺省（空串）表示不过滤（-1）；非整数返回错误，由调用方回 400——
// 避免 strconv.Atoi 失败落 0 时静默只返回草稿列表。
func parseStatusQuery(raw string) (int, error) {
	if raw == "" {
		return -1, nil
	}
	return strconv.Atoi(raw)
}

func EntityDetail(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		detail, err := entity.GetEntity(db, pathID(c))
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, detail)
	}
}

// EntityRuntimeDetail 应用端读取已发布实体表单元数据；普通用户需拥有实体菜单或绑定该实体的流程菜单。
func EntityRuntimeDetail(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		entityID := pathID(c)
		if err := entity.CheckRuntimeSchemaAccess(db, systemActor(c), entityID); err != nil {
			entityErr(c, err)
			return
		}
		u := cur(c)
		detail, err := entity.GetRuntimeEntity(db, entityID, u.UID, u.IsSuper)
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, detail)
	}
}

func EntityUpdate(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		u := cur(c)
		var req struct {
			Name       string         `json:"name"`
			TitleField string         `json:"title_field"`
			AclMode    string         `json:"acl_mode"`
			AclUIDJSON []int64        `json:"acl_uid_json"`
			Remark     string         `json:"remark"`
			LabelsJSON map[string]any `json:"labels_json"`
		}
		if err := bindJSONUseNumber(c, &req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		e, err := entity.UpdateEntity(db, u.UID, pathID(c), entity.UpdateInput{
			Name:       req.Name,
			TitleField: req.TitleField,
			AclMode:    req.AclMode,
			AclUIDJSON: req.AclUIDJSON,
			Remark:     req.Remark,
			LabelsJSON: req.LabelsJSON,
		})
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, e)
	}
}

func EntityPublish(db, ddlDB *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		u := cur(c)
		var req struct {
			DryRun      bool   `json:"dry_run"`
			Revision    int64  `json:"expected_revision"`
			Fingerprint string `json:"fingerprint"`
		}
		if err := bindOptionalJSONUseNumber(c, &req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		if req.Revision < 0 {
			response.Error(c, 400, "草稿修订号无效")
			return
		}
		if req.Revision > 0 {
			if err := entity.CheckDesignManager(db, pathID(c), u.UID, u.IsSuper); err != nil {
				entityErr(c, err)
				return
			}
			var result any
			var err error
			if req.DryRun {
				result, err = entity.PreviewDesignDraft(db, pathID(c), req.Revision)
			} else {
				result, err = workflow.PublishEntityWithOwner(db, flowActor(c), pathID(c), req.Revision, req.Fingerprint)
			}
			if err != nil {
				entityErr(c, err)
				return
			}
			response.OK(c, result)
			return
		}
		result, err := entity.PublishEntity(db, ddlDB, u.UID, pathID(c), req.DryRun)
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

func EntityOffline(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		u := cur(c)
		if err := entity.OfflineEntity(db, u.UID, pathID(c)); err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, gin.H{"status": "offline"})
	}
}

func FieldAdd(db, ddlDB *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		u := cur(c)
		var req entity.FieldInput
		if err := bindJSONUseNumber(c, &req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		f, err := entity.AddField(db, ddlDB, u.UID, pathID(c), req)
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, f)
	}
}

func FieldUpdate(db, ddlDB *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		u := cur(c)
		var req entity.FieldUpdateInput
		if err := bindJSONUseNumber(c, &req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		if err := entity.UpdateField(db, ddlDB, u.UID, pathFieldID(c), req); err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, gin.H{"status": "ok"})
	}
}

func FieldDisable(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		u := cur(c)
		if err := entity.DisableField(db, u.UID, pathFieldID(c)); err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, gin.H{"status": "disabled"})
	}
}

func EntityDataList(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		u := cur(c)
		entityID := pathID(c)
		if err := system.CheckRuntimeEntityAccess(db, systemActor(c), entityID); err != nil {
			entityErr(c, err)
			return
		}
		detail, err := entity.GetEntity(db, entityID)
		if err != nil {
			entityErr(c, err)
			return
		}
		page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
		limit, _ := strconv.Atoi(c.DefaultQuery("limit", "20"))
		var filters map[string]any
		if raw := c.Query("filters"); raw != "" {
			if err := decodeJSONStringUseNumber(raw, &filters); err != nil {
				response.Error(c, 400, "filters 不是合法 JSON")
				return
			}
		}
		result, err := entity.ListRecords(db, detail.Entity, detail.Fields, detail.Relations,
			u.UID, u.DeptID, u.IsSuper, page, limit, c.Query("keyword"), filters, c.Query("sort"))
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

func EntityDataCreate(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		u := cur(c)
		entityID := pathID(c)
		if err := system.CheckRuntimeEntityAccess(db, systemActor(c), entityID); err != nil {
			entityErr(c, err)
			return
		}
		detail, err := entity.GetEntity(db, entityID)
		if err != nil {
			entityErr(c, err)
			return
		}
		var req struct {
			Data      map[string]any  `json:"data"`
			Details   json.RawMessage `json:"details"`
			RequestID string          `json:"request_id"`
		}
		if err := bindJSONUseNumber(c, &req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		details, hasDetails, err := decodeMasterDetailChanges(req.Details)
		if err != nil {
			response.Error(c, 400, "参数错误：details "+err.Error())
			return
		}
		if hasDetails || req.RequestID != "" {
			result, err := entity.CreateRecordWithDetails(
				db,
				detail.Entity,
				detail.Fields,
				u.UID,
				u.DeptID,
				u.IsSuper,
				req.Data,
				details,
				req.RequestID,
			)
			if err != nil {
				entityErr(c, err)
				return
			}
			response.OK(c, result)
			return
		}
		id, err := entity.CreateRecord(db, detail.Entity, detail.Fields, u.UID, u.DeptID, u.IsSuper, req.Data)
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, gin.H{"id": id})
	}
}

func EntityDataGet(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		u := cur(c)
		entityID := pathID(c)
		if err := system.CheckRuntimeEntityAccess(db, systemActor(c), entityID); err != nil {
			entityErr(c, err)
			return
		}
		detail, err := entity.GetEntity(db, entityID)
		if err != nil {
			entityErr(c, err)
			return
		}
		row, err := entity.GetRecord(db, detail.Entity, detail.Fields, detail.Relations,
			pathDataID(c), u.UID, u.DeptID, u.IsSuper)
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, row)
	}
}

func EntityDataUpdate(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		u := cur(c)
		entityID := pathID(c)
		if err := system.CheckRuntimeEntityAccess(db, systemActor(c), entityID); err != nil {
			entityErr(c, err)
			return
		}
		detail, err := entity.GetEntity(db, entityID)
		if err != nil {
			entityErr(c, err)
			return
		}
		var req struct {
			Fields     map[string]any  `json:"fields"`
			UpdateTime any             `json:"update_time"`
			Details    json.RawMessage `json:"details"`
			RequestID  string          `json:"request_id"`
		}
		if err := bindJSONUseNumber(c, &req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		details, hasDetails, err := decodeMasterDetailChanges(req.Details)
		if err != nil {
			response.Error(c, 400, "参数错误：details "+err.Error())
			return
		}
		if hasDetails || req.RequestID != "" {
			result, err := entity.UpdateRecordWithDetails(
				db,
				detail.Entity,
				detail.Fields,
				u.UID,
				u.DeptID,
				u.IsSuper,
				pathDataID(c),
				req.Fields,
				req.UpdateTime,
				details,
				req.RequestID,
			)
			if err != nil {
				entityErr(c, err)
				return
			}
			response.OK(c, result)
			return
		}
		if err := entity.UpdateRecord(db, detail.Entity, detail.Fields, u.UID, u.DeptID, u.IsSuper,
			pathDataID(c), req.Fields, req.UpdateTime); err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, gin.H{"status": "ok"})
	}
}

func decodeMasterDetailChanges(
	raw json.RawMessage,
) ([]entity.MasterDetailChange, bool, error) {
	if len(raw) == 0 {
		return nil, false, nil
	}
	var changes []entity.MasterDetailChange
	if err := jsoncodec.Unmarshal(raw, &changes); err != nil {
		return nil, true, err
	}
	if changes == nil {
		changes = []entity.MasterDetailChange{}
	}
	return changes, true, nil
}

func EntityDataDelete(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		u := cur(c)
		entityID := pathID(c)
		if err := system.CheckRuntimeEntityAccess(db, systemActor(c), entityID); err != nil {
			entityErr(c, err)
			return
		}
		detail, err := entity.GetEntity(db, entityID)
		if err != nil {
			entityErr(c, err)
			return
		}
		if err := entity.DeleteRecord(db, detail.Entity, u.UID, u.DeptID, u.IsSuper, pathDataID(c)); err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, gin.H{"status": "deleted"})
	}
}

// EntityDataMasterDetails 返回主记录的相关明细列表，可按关系进入指定子表分页。
func EntityDataMasterDetails(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		u := cur(c)
		entityID := pathID(c)
		if err := entity.CheckRuntimeSchemaAccess(
			db, systemActor(c), entityID,
		); err != nil {
			entityErr(c, err)
			return
		}
		detail, err := entity.GetEntity(db, entityID)
		if err != nil {
			entityErr(c, err)
			return
		}
		relationID, err := queryOptionalPositiveInt64(
			c, "relation_id",
		)
		if err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		page, err := queryPositiveInt(c, "page", 1)
		if err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		limit, err := queryPositiveInt(c, "limit", 100)
		if err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		lists, err := entity.ListMasterDetailRows(
			db,
			detail.Entity,
			detail.Fields,
			detail.Relations,
			pathDataID(c),
			relationID,
			u.UID,
			u.DeptID,
			u.IsSuper,
			page,
			limit,
		)
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, gin.H{"details": lists})
	}
}

func queryOptionalPositiveInt64(
	c *gin.Context,
	key string,
) (int64, error) {
	raw := strings.TrimSpace(c.Query(key))
	if raw == "" {
		return 0, nil
	}
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || value <= 0 {
		return 0, errors.New(key + " 必须是正整数")
	}
	return value, nil
}

func queryPositiveInt(
	c *gin.Context,
	key string,
	fallback int,
) (int, error) {
	raw := strings.TrimSpace(c.Query(key))
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value <= 0 {
		return 0, errors.New(key + " 必须是正整数")
	}
	return value, nil
}

// EntityLookupCandidates 返回运行时查找关联在权限、过滤和排序交集后的候选记录。
func EntityLookupCandidates(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		u := cur(c)
		entityID := pathID(c)
		if err := entity.CheckRuntimeSchemaAccess(db, systemActor(c), entityID); err != nil {
			entityErr(c, err)
			return
		}
		relationID, err := strconv.ParseInt(c.Param("relationId"), 10, 64)
		if err != nil || relationID <= 0 {
			response.Error(c, 400, "参数错误：relationId 必须是正整数")
			return
		}
		page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
		limit, _ := strconv.Atoi(c.DefaultQuery("limit", "50"))
		result, err := entity.PreviewRelationCandidates(
			db, entityID, relationID, u.UID, u.DeptID, u.IsSuper,
			c.Query("keyword"), page, limit, strings.Split(c.Query("source_fields"), ",")...,
		)
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// RegisterEntityAdminRoutes 注册管理端实体设计、字段、布局与发布路由（期望已挂载超管中间件）。
func RegisterEntityAdminRoutes(admin *gin.RouterGroup, db, ddlDB *gorm.DB) {
	registerEntityDraftRoutes(admin, db)
	admin.POST("", EntityCreate(db))
	admin.GET("", EntityList(db))
	admin.GET("/navigation", EntityNavigationList(db))
	admin.GET("/import-template", EntityDefinitionImportTemplate())
	admin.POST("/import/preview", EntityDefinitionImportPreview(db))
	admin.POST("/import", EntityDefinitionImport(db))
	admin.GET("/:id", EntityDetail(db))
	admin.PUT("/:id", EntityUpdate(db))
	admin.PUT("/:id/navigation", EntityNavigationUpdate(db))
	admin.GET("/:id/references", EntityReferences(db))
	admin.POST("/:id/validate", EntityDesignValidate(db))
	admin.POST("/:id/simulate", EntitySimulate(db))
	RegisterEntityFlowSimulationRoutes(admin, db)
	admin.GET("/:id/permissions", EntityPermissionGet(db))
	admin.GET("/:id/permissions/effective", EntityPermissionEffective(db))
	admin.PUT("/:id/permissions", EntityPermissionSave(db))
	admin.GET("/:id/rules", EntityRulesGet(db))
	admin.PUT("/:id/rules", EntityRulesSave(db))
	admin.GET("/:id/automations", EntityAutomationsList(db))
	admin.POST("/:id/automations", EntityAutomationSave(db))
	admin.PUT("/:id/automations/:automationId", EntityAutomationSave(db))
	admin.GET("/:id/automations/:automationId/actions", EntityAutomationActionsList(db))
	admin.PUT("/:id/automations/:automationId/actions", EntityAutomationActionsSave(db))
	admin.POST("/:id/automations/:automationId/simulate", EntityAutomationSimulate(db))
	admin.GET("/:id/automations/:automationId/runs", EntityAutomationRuns(db))
	admin.POST("/:id/automations/:automationId/runs/:runId/retry", EntityAutomationRunRetry(db))
	admin.GET("/:id/dependencies", EntityDependencies(db))
	admin.GET("/:id/unique-rules", EntityUniqueRulesList(db))
	admin.POST("/:id/unique-rules/check", EntityUniqueRuleCheck(db))
	admin.POST("/:id/unique-rules", EntityUniqueRuleSave(db))
	admin.DELETE("/:id/unique-rules/:ruleId", EntityUniqueRuleDelete(db))
	admin.POST("/:id/fields/:fieldId/constraint-check", EntityFieldConstraintCheck(db))
	admin.POST("/:id/maintenance-tasks/preview", EntityMaintenanceTaskPreview(db))
	admin.GET("/:id/maintenance-tasks", EntityMaintenanceTaskList(db))
	admin.POST("/:id/maintenance-tasks", EntityMaintenanceTaskCreate(db))
	admin.POST("/:id/maintenance-tasks/:taskId/run", EntityMaintenanceTaskRun(db))
	admin.GET("/:id/relations/graph", EntityRelationGraph(db))
	admin.POST("/:id/relations/preview", EntityRelationPreview(db))
	admin.POST("/:id/publish", EntityPublish(db, ddlDB))
	admin.POST("/:id/offline", EntityOffline(db))
	admin.POST("/:id/enable", func(c *gin.Context) {
		if err := entity.EnableEntity(db, cur(c).UID, pathID(c)); err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, gin.H{"status": "published"})
	})

	admin.POST("/:id/fields/preview", FieldPreview(db))
	admin.POST("/:id/fields/batch", FieldBatchAdd(db))
	admin.POST("/:id/fields", FieldAdd(db, ddlDB))
	admin.PUT("/fields/:fieldId", FieldUpdate(db, ddlDB))
	admin.POST("/fields/:fieldId/disable", FieldDisable(db))
	admin.GET("/:id/layouts/:layoutType", EntityLayoutGet(db))
	admin.PUT("/:id/layouts/:layoutType", EntityLayoutSave(db))
	admin.GET("/:id/views", EntityAdminViewsList(db))
	admin.POST("/:id/views", EntityAdminViewCreate(db))
	admin.PUT("/:id/views/:viewId", EntityAdminViewUpdate(db))
	admin.DELETE("/:id/views/:viewId", EntityAdminViewDelete(db))
	admin.POST("/:id/views/:viewId/clone", EntityAdminViewClone(db))
	admin.POST("/:id/views/:viewId/default", EntityAdminViewDefault(db))
}

// RegisterEntityFlowSimulationRoutes 注册实体可见样例到关联流程的映射路由。
func RegisterEntityFlowSimulationRoutes(group *gin.RouterGroup, db *gorm.DB) {
	group.GET("/:id/simulate/flows", EntityFlowSimulationCandidates(db))
	group.POST("/:id/simulate/flows/:flowId/mapping", EntityFlowSimulationMapping(db))
}

// RegisterEntityLegacyAdminRoutes 保留旧实体配置路由作为超管兼容别名。
func RegisterEntityLegacyAdminRoutes(legacy *gin.RouterGroup, db, ddlDB *gorm.DB) {
	legacy.POST("/entity", EntityCreate(db))
	legacy.GET("/entity", EntityList(db))
	legacy.PUT("/entity/:id", EntityUpdate(db))
	legacy.POST("/entity/:id/publish", EntityPublish(db, ddlDB))
	legacy.POST("/entity/:id/offline", EntityOffline(db))
	legacy.POST("/entity/:id/fields", FieldAdd(db, ddlDB))
	legacy.PUT("/entity/fields/:fieldId", FieldUpdate(db, ddlDB))
	legacy.POST("/entity/fields/:fieldId/disable", FieldDisable(db))
	legacy.PUT("/entity/:id/layouts/:layoutType", EntityLayoutSave(db))
}

// RegisterEntityAppRoutes 注册应用端实体元数据、布局与记录运行路由。
func RegisterEntityAppRoutes(authed *gin.RouterGroup, db *gorm.DB) {
	authed.GET("/entity/:id/fields/:fieldId/organization-options", func(c *gin.Context) {
		fieldID, err := strconv.ParseInt(c.Param("fieldId"), 10, 64)
		if err != nil || fieldID <= 0 {
			response.Error(c, 400, "字段标识无效")
			return
		}
		result, err := entity.RuntimeOrganizationOptions(db, systemActor(c), pathID(c), fieldID, cur(c).DeptID)
		if err != nil {
			entityErr(c, err)
			return
		}
		response.OK(c, result)
	})
	authed.GET("/regions", func(c *gin.Context) { response.OK(c, entity.RegionOptions()) })
	authed.GET("/entity/:id", EntityRuntimeDetail(db))
	authed.GET("/entity/:id/layouts/:layoutType", EntityRuntimeLayoutGet(db))
	authed.GET("/entity/:id/views", EntityRuntimeViewsList(db))
	authed.POST("/entity/:id/views", EntityRuntimeViewCreate(db))
	authed.PUT("/entity/:id/views/:viewId", EntityRuntimeViewUpdate(db))
	authed.DELETE("/entity/:id/views/:viewId", EntityRuntimeViewDelete(db))
	authed.POST("/entity/:id/views/:viewId/clone", EntityRuntimeViewClone(db))
	authed.POST("/entity/:id/views/:viewId/default", EntityRuntimeViewDefault(db))
	authed.GET("/entity/:id/views/:viewId/data", EntityRuntimeViewData(db))
	authed.GET("/entity/:id/relations/:relationId/candidates", EntityLookupCandidates(db))
	authed.GET("/entity/:id/data", EntityDataList(db))
	authed.POST("/entity/:id/data", EntityDataCreate(db))
	authed.GET("/entity/:id/data/:dataId", EntityDataGet(db))
	authed.GET("/entity/:id/data/:dataId/details", EntityDataMasterDetails(db))
	authed.PUT("/entity/:id/data/:dataId", EntityDataUpdate(db))
	authed.DELETE("/entity/:id/data/:dataId", EntityDataDelete(db))
	authed.POST("/entity/:id/data/:dataId/restore", EntityDataRestore(db))
}
