package handler

import (
	"errors"
	"fmt"
	"log"
	"strconv"

	"modelorg-api/internal/pkg/response"
	"modelorg-api/internal/service/entity"
	"modelorg-api/internal/service/system"
	"modelorg-api/internal/service/workflow"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// flowErrCode 把流程业务错误映射为契约错误码（400/403/404/409）。
func flowErrCode(err error) int {
	switch {
	case errors.Is(err, workflow.ErrDefinitionNotFound),
		errors.Is(err, workflow.ErrDefinitionVersionNotFound),
		errors.Is(err, workflow.ErrInstanceNotFound),
		errors.Is(err, workflow.ErrTaskNotFound),
		errors.Is(err, workflow.ErrCcNotFound),
		errors.Is(err, entity.ErrEntityNotFound),
		errors.Is(err, entity.ErrRecordNotFound),
		errors.Is(err, entity.ErrFieldNotFound):
		return 404
	case errors.Is(err, workflow.ErrNoPermission),
		errors.Is(err, workflow.ErrNotApplicant),
		errors.Is(err, workflow.ErrTaskForbidden),
		errors.Is(err, workflow.ErrRejectNotAllowed),
		errors.Is(err, workflow.ErrFieldPermissionDenied),
		errors.Is(err, workflow.ErrFillScopeDenied),
		errors.Is(err, workflow.ErrFillDraftDisabled),
		errors.Is(err, entity.ErrNoPermission):
		return 403
	case errors.Is(err, system.ErrRuntimeForbidden):
		return 403
	case errors.Is(err, workflow.ErrDefinitionAlreadyPublished),
		errors.Is(err, workflow.ErrDefinitionNotPublished),
		errors.Is(err, workflow.ErrDefinitionNodesImmutable),
		errors.Is(err, workflow.ErrDefinitionDesignImmutable),
		errors.Is(err, workflow.ErrDefinitionStatusConflict),
		errors.Is(err, workflow.ErrStateConflict),
		errors.Is(err, workflow.ErrInstancePaused),
		errors.Is(err, workflow.ErrNodeExecutionRequiresRetry),
		errors.Is(err, workflow.ErrTaskNotCurrent),
		errors.Is(err, workflow.ErrNoApproverResolved),
		errors.Is(err, workflow.ErrDeptLeaderNotFound),
		errors.Is(err, workflow.ErrFlowNoNextNode),
		errors.Is(err, workflow.ErrFlowLoop),
		errors.Is(err, workflow.ErrInstanceRequestConflict),
		errors.Is(err, workflow.ErrActionRequestConflict),
		errors.Is(err, entity.ErrVersionConflict),
		errors.Is(err, entity.ErrDesignDraftRequired),
		errors.Is(err, entity.ErrMasterDetailOwnership),
		errors.Is(err, entity.ErrMasterDetailIdempotency),
		errors.Is(err, entity.ErrUniqueConflict),
		errors.Is(err, entity.ErrTypeImmutable),
		errors.Is(err, entity.ErrFieldNameImmutable),
		errors.Is(err, entity.ErrEntityNotPublished),
		errors.Is(err, entity.ErrFieldInUse),
		errors.Is(err, entity.ErrEntityInUse):
		return 409
	default:
		return 400
	}
}

func flowErr(c *gin.Context, err error) {
	var versionConflict *entity.MasterDetailVersionConflict
	if errors.As(err, &versionConflict) {
		response.ErrorWithData(
			c, 409, err.Error(), versionConflict.Data(),
		)
		return
	}
	var validationErr *workflow.FlowValidationError
	if errors.As(err, &validationErr) {
		response.ErrorWithData(c, flowErrCode(err), err.Error(), validationErr.Data())
		return
	}
	response.Error(c, flowErrCode(err), err.Error())
}

func bindOptionalFlowJSON(c *gin.Context, dst any) error {
	return bindOptionalJSONUseNumber(c, dst)
}

func flowPathInt64(c *gin.Context, name string) (int64, error) {
	id, err := strconv.ParseInt(c.Param(name), 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("参数错误：%s 不合法", name)
	}
	return id, nil
}

func flowQueryInt(c *gin.Context, key string, def int) (int, error) {
	raw := c.Query(key)
	if raw == "" {
		return def, nil
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("参数错误：%s 必须是整数", key)
	}
	return v, nil
}

func flowActor(c *gin.Context) workflow.Actor {
	u := cur(c)
	return workflow.Actor{UID: u.UID, DeptID: u.DeptID, IsSuper: u.IsSuper}
}

// FlowDefinitionCreate 创建流程定义。
func FlowDefinitionCreate(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req workflow.CreateDefinitionInput
		if err := bindJSONUseNumber(c, &req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		result, err := workflow.CreateDefinition(db, flowActor(c), req)
		if err != nil {
			flowErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// FlowDefinitionList 流程定义分页列表。
func FlowDefinitionList(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		page, err := flowQueryInt(c, "page", 1)
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		limit, err := flowQueryInt(c, "limit", 20)
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		status, err := flowQueryInt(c, "status", -1)
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		result, err := workflow.ListDefinitions(db, workflow.DefinitionListQuery{
			Page: page, Limit: limit, Keyword: c.Query("keyword"), Status: status,
		})
		if err != nil {
			flowErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// FlowRuntimeDefinitionList 应用端可发起流程列表；始终仅返回已发布流程，普通用户再受菜单授权限制。
func FlowRuntimeDefinitionList(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		page, err := flowQueryInt(c, "page", 1)
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		limit, err := flowQueryInt(c, "limit", 20)
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		status, err := flowQueryInt(c, "status", -1)
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		allowedIDs, restricted, err := system.RuntimeFlowAccessIDs(db, systemActor(c))
		if err != nil {
			flowErr(c, err)
			return
		}
		query := workflow.DefinitionListQuery{
			Page: page, Limit: limit, Keyword: c.Query("keyword"), Status: status,
			RestrictIDs: restricted, AllowedIDs: allowedIDs, PublishedOnly: true,
		}
		result, err := workflow.ListDefinitions(db, query)
		if err != nil {
			flowErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// FlowDefinitionDetail 流程定义详情。
func FlowDefinitionDetail(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := flowPathInt64(c, "id")
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		result, err := workflow.GetDefinitionDetail(db, id)
		if err != nil {
			flowErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// FlowRuntimeDefinitionDetail 应用端读取已发布流程定义；普通用户还需有指向该流程的启用菜单。
func FlowRuntimeDefinitionDetail(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := flowPathInt64(c, "id")
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		if err := system.CheckRuntimeFlowAccess(db, systemActor(c), id); err != nil {
			flowErr(c, err)
			return
		}
		result, err := workflow.GetRuntimeDefinitionDetail(db, flowActor(c), id)
		if err != nil {
			flowErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// FlowDefinitionVersionList 流程设计版本历史。
func FlowDefinitionVersionList(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := flowPathInt64(c, "id")
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		page, err := flowQueryInt(c, "page", 1)
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		limit, err := flowQueryInt(c, "limit", 20)
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		result, err := workflow.ListDefinitionVersions(db, id, page, limit)
		if err != nil {
			flowErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// FlowDefinitionVersionDetail 读取指定流程设计版本的完整快照。
func FlowDefinitionVersionDetail(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := flowPathInt64(c, "id")
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		versionID, err := flowPathInt64(c, "versionId")
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		result, err := workflow.GetDefinitionVersion(db, id, versionID)
		if err != nil {
			flowErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// FlowDefinitionVersionRollback 将流程设计恢复到指定历史版本。
func FlowDefinitionVersionRollback(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := flowPathInt64(c, "id")
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		versionID, err := flowPathInt64(c, "versionId")
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		result, err := workflow.RollbackDefinitionVersion(db, flowActor(c), id, versionID)
		if err != nil {
			flowErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// FlowDefinitionUpdate 更新流程基础信息。
func FlowDefinitionUpdate(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := flowPathInt64(c, "id")
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		var req workflow.UpdateDefinitionInput
		if err := bindJSONUseNumber(c, &req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		result, err := workflow.UpdateDefinition(db, flowActor(c), id, req)
		if err != nil {
			flowErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// FlowDefinitionSaveDesign 统一保存流程基础信息与三份设计 JSON。
func FlowDefinitionSaveDesign(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := flowPathInt64(c, "id")
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		var req workflow.SaveDefinitionDesignInput
		if err := bindJSONUseNumber(c, &req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		result, err := workflow.SaveDefinitionDesign(db, flowActor(c), id, req)
		if err != nil {
			flowErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// FlowDefinitionSaveNodes 全量替换流程节点。
func FlowDefinitionSaveNodes(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := flowPathInt64(c, "id")
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		var req struct {
			Nodes []workflow.FlowNodeDTO `json:"nodes"`
		}
		if err := bindJSONUseNumber(c, &req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		nodes, err := workflow.SaveDefinitionNodes(db, flowActor(c), id, req.Nodes)
		if err != nil {
			flowErr(c, err)
			return
		}
		response.OK(c, gin.H{"nodes": nodes})
	}
}

// FlowDefinitionPublish 发布流程定义。
func FlowDefinitionPublish(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := flowPathInt64(c, "id")
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		var request workflow.DraftReleaseInput
		if err := bindOptionalFlowJSON(c, &request); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		if request != (workflow.DraftReleaseInput{}) {
			release, err := workflow.PublishFlowDraft(db, flowActor(c), id, request)
			if err != nil {
				flowErr(c, err)
				return
			}
			response.OK(c, release)
			return
		}
		result, err := workflow.PublishDefinition(db, flowActor(c), id)
		if err != nil {
			flowErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// FlowDefinitionOffline 下架流程定义。
func FlowDefinitionOffline(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := flowPathInt64(c, "id")
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		result, err := workflow.OfflineDefinition(db, flowActor(c), id)
		if err != nil {
			flowErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// FlowInstanceCreate 新建流程实例（绑定已有记录或新建记录，可草稿）。
func FlowInstanceCreate(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := flowPathInt64(c, "id")
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		var req workflow.CreateInstanceInput
		if err := bindOptionalFlowJSON(c, &req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		result, err := workflow.CreateInstance(db, flowActor(c), id, req)
		if err != nil {
			flowErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// FlowInstanceList 流程实例分页列表。
func FlowInstanceList(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		page, err := flowQueryInt(c, "page", 1)
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		limit, err := flowQueryInt(c, "limit", 20)
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		status, err := flowQueryInt(c, "status", -1)
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		var flowID int64
		if raw := c.Query("flow_id"); raw != "" {
			flowID, err = strconv.ParseInt(raw, 10, 64)
			if err != nil || flowID < 0 {
				response.Error(c, 400, "参数错误：flow_id 必须是整数")
				return
			}
		}
		result, err := workflow.ListInstances(db, flowActor(c), workflow.InstanceListQuery{
			Page: page, Limit: limit, Status: status, FlowID: flowID,
			Scope: c.Query("scope"), Keyword: c.Query("keyword"),
		})
		if err != nil {
			flowErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// FlowInstanceDetail 流程实例详情。
func FlowInstanceDetail(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := flowPathInt64(c, "id")
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		result, err := workflow.GetInstanceDetail(db, flowActor(c), id)
		if err != nil {
			flowErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// FlowInstanceSubmit 提交草稿实例。
func FlowInstanceSubmit(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := flowPathInt64(c, "id")
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		var input struct {
			Signatures map[string]any `json:"signatures"`
		}
		if err := bindOptionalFlowJSON(c, &input); err != nil {
			response.Error(c, 400, "签名提交参数错误")
			return
		}
		result, err := workflow.SubmitInstance(db, flowActor(c), id, input.Signatures)
		if err != nil {
			flowErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// FlowTaskApprove 审批通过当前任务。
func FlowTaskApprove(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		instanceID, err := flowPathInt64(c, "id")
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		taskID, err := flowPathInt64(c, "taskId")
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		var req workflow.ApproveInput
		if err := bindOptionalFlowJSON(c, &req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		result, err := workflow.ApproveTask(db, flowActor(c), instanceID, taskID, req)
		if err != nil {
			flowErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// FlowTaskReject 驳回当前任务。
func FlowTaskReject(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		instanceID, err := flowPathInt64(c, "id")
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		taskID, err := flowPathInt64(c, "taskId")
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		var req workflow.RejectInput
		if err := bindOptionalFlowJSON(c, &req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		result, err := workflow.RejectTask(db, flowActor(c), instanceID, taskID, req)
		if err != nil {
			flowErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// FlowInstanceResubmit 发起人重提退审实例。
func FlowInstanceResubmit(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := flowPathInt64(c, "id")
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		var req workflow.ResubmitInput
		if err := bindOptionalFlowJSON(c, &req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		result, err := workflow.ResubmitInstance(db, flowActor(c), id, req)
		if err != nil {
			flowErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// FlowInstanceWithdraw 撤回实例。
func FlowInstanceWithdraw(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := flowPathInt64(c, "id")
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		var req workflow.WithdrawInput
		if err := bindOptionalFlowJSON(c, &req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		result, err := workflow.WithdrawInstance(db, flowActor(c), id, req)
		if err != nil {
			flowErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// FlowInstancePause 暂停实例。
func FlowInstancePause(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := flowPathInt64(c, "id")
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		var req workflow.PauseInput
		if err := bindOptionalFlowJSON(c, &req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		result, err := workflow.PauseInstance(db, flowActor(c), id, req)
		if err != nil {
			flowErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// FlowInstanceResume 恢复实例。
func FlowInstanceResume(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := flowPathInt64(c, "id")
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		result, err := workflow.ResumeInstance(db, flowActor(c), id)
		if err != nil {
			flowErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// FlowNodeExecutionRetry 安全重试失败的异步节点或确认外部结果对账。
func FlowNodeExecutionRetry(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		instanceID, err := flowPathInt64(c, "id")
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		executionID, err := flowPathInt64(c, "executionId")
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		var req workflow.RetryNodeExecutionInput
		if err := bindOptionalFlowJSON(c, &req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		result, err := workflow.RetryFlowNodeExecution(
			db, flowActor(c), instanceID, executionID, req,
		)
		if err != nil {
			flowErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// FlowInstanceUrge 催办当前待办任务。
func FlowInstanceUrge(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := flowPathInt64(c, "id")
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		result, err := workflow.UrgeInstance(db, flowActor(c), id)
		if err != nil {
			flowErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// FlowInstanceClose 关闭实例。
func FlowInstanceClose(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := flowPathInt64(c, "id")
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		var req workflow.CloseInput
		if err := bindOptionalFlowJSON(c, &req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		result, err := workflow.CloseInstance(db, flowActor(c), id, req)
		if err != nil {
			flowErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// FlowInstanceComment 发表评论。
func FlowInstanceComment(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := flowPathInt64(c, "id")
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		var req workflow.CommentInput
		if err := bindOptionalFlowJSON(c, &req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		result, err := workflow.AddComment(db, flowActor(c), id, req)
		if err != nil {
			flowErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// FlowInstanceTransfer 转办当前任务。
func FlowInstanceTransfer(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := flowPathInt64(c, "id")
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		var req workflow.TransferInput
		if err := bindOptionalFlowJSON(c, &req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		result, err := workflow.TransferTask(db, flowActor(c), id, req)
		if err != nil {
			flowErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// FlowCcRead 标记抄送已读。
func FlowCcRead(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		instanceID, err := flowPathInt64(c, "id")
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		ccID, err := flowPathInt64(c, "ccId")
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		result, err := workflow.ReadCc(db, flowActor(c), instanceID, ccID)
		if err != nil {
			flowErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// FlowReconcile 手动触发审批回写对账（仅超级管理员）。
func FlowReconcile(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !cur(c).IsSuper {
			response.Error(c, 403, "无权限操作")
			return
		}
		repaired, err := workflow.ReconcileWritebacks(db)
		if err != nil {
			log.Printf("flow reconcile failed: %v", err)
			response.Error(c, 500, "回写对账失败，请稍后重试")
			return
		}
		response.OK(c, gin.H{"repaired": repaired})
	}
}

// FlowDefinitionValidate 对未保存设计副本执行服务端全量检查。
func FlowDefinitionValidate(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := flowPathInt64(c, "id")
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		var req workflow.DesignCheckInput
		if err := bindJSONUseNumber(c, &req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		result, err := workflow.ValidateFlowDesign(db, flowActor(c), id, req)
		if err != nil {
			flowErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// FlowDefinitionPreview 基于未保存设计返回权限过滤后的试填预览。
func FlowDefinitionPreview(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := flowPathInt64(c, "id")
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		var req workflow.PreviewInput
		if err := bindJSONUseNumber(c, &req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		result, err := workflow.PreviewFlowDesign(db, flowActor(c), id, req)
		if err != nil {
			flowErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// FlowDefinitionPreviewLookupCandidates 返回预览身份与当前操作者权限交集的查找候选。
func FlowDefinitionPreviewLookupCandidates(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := flowPathInt64(c, "id")
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		var req workflow.PreviewLookupInput
		if err := bindOptionalFlowJSON(c, &req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		result, err := workflow.PreviewFlowLookupCandidates(
			db, flowActor(c), id, req,
		)
		if err != nil {
			flowErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// FlowDefinitionSimulate 基于未保存设计副本执行只读流程推演。
func FlowDefinitionSimulate(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := flowPathInt64(c, "id")
		if err != nil {
			response.Error(c, 400, err.Error())
			return
		}
		var req workflow.FlowSimulationInput
		if err := bindJSONUseNumber(c, &req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		result, err := workflow.SimulateFlow(db, flowActor(c), id, req)
		if err != nil {
			flowErr(c, err)
			return
		}
		response.OK(c, result)
	}
}

// FlowFormulaEvaluate 使用受限引擎试算未保存的表单公式。
func FlowFormulaEvaluate() gin.HandlerFunc {
	return func(c *gin.Context) {
		var req workflow.FormulaEvaluateInput
		if err := bindJSONUseNumber(c, &req); err != nil {
			response.Error(c, 400, "参数错误："+err.Error())
			return
		}
		response.OK(c, workflow.EvaluateFormulaPreview(req))
	}
}

// RegisterFlowAdminRoutes 注册管理端流程配置路由（期望已挂载超管中间件）。
func RegisterFlowAdminRoutes(admin *gin.RouterGroup, db *gorm.DB) {
	registerFlowDraftRoutes(admin.Group("/definitions/:id"), db)
	registerFlowTemplates(admin.Group("/templates"), db)
	admin.POST("/reconcile", FlowReconcile(db))
	admin.POST("/definitions", FlowDefinitionCreate(db))
	admin.GET("/definitions", FlowDefinitionList(db))
	admin.GET("/definitions/:id", FlowDefinitionDetail(db))
	admin.GET("/definitions/:id/versions", FlowDefinitionVersionList(db))
	admin.GET("/definitions/:id/versions/:versionId", FlowDefinitionVersionDetail(db))
	admin.POST("/definitions/:id/versions/:versionId/rollback", FlowDefinitionVersionRollback(db))
	admin.PUT("/definitions/:id", FlowDefinitionUpdate(db))
	admin.PUT("/definitions/:id/design", FlowDefinitionSaveDesign(db))
	admin.PUT("/definitions/:id/nodes", FlowDefinitionSaveNodes(db))
	admin.POST("/definitions/:id/validate", FlowDefinitionValidate(db))
	admin.POST("/definitions/:id/preview", FlowDefinitionPreview(db))
	admin.POST("/definitions/:id/preview/lookup", FlowDefinitionPreviewLookupCandidates(db))
	admin.POST("/definitions/:id/simulate", FlowDefinitionSimulate(db))
	admin.POST("/definitions/:id/formulas/evaluate", FlowFormulaEvaluate())
	admin.POST("/definitions/:id/publish", FlowDefinitionPublish(db))
	admin.POST("/definitions/:id/offline", FlowDefinitionOffline(db))
}

// RegisterFlowLegacyAdminRoutes 保留旧流程配置路由作为超管兼容别名。
func RegisterFlowLegacyAdminRoutes(legacy *gin.RouterGroup, db *gorm.DB) {
	legacy.POST("/flow/reconcile", FlowReconcile(db))
	legacy.POST("/flow/definitions", FlowDefinitionCreate(db))
	legacy.GET("/flow/definitions/:id/versions", FlowDefinitionVersionList(db))
	legacy.GET("/flow/definitions/:id/versions/:versionId", FlowDefinitionVersionDetail(db))
	legacy.POST("/flow/definitions/:id/versions/:versionId/rollback", FlowDefinitionVersionRollback(db))
	legacy.PUT("/flow/definitions/:id", FlowDefinitionUpdate(db))
	legacy.PUT("/flow/definitions/:id/design", FlowDefinitionSaveDesign(db))
	legacy.PUT("/flow/definitions/:id/nodes", FlowDefinitionSaveNodes(db))
	legacy.POST("/flow/definitions/:id/validate", FlowDefinitionValidate(db))
	legacy.POST("/flow/definitions/:id/preview", FlowDefinitionPreview(db))
	legacy.POST("/flow/definitions/:id/publish", FlowDefinitionPublish(db))
	legacy.POST("/flow/definitions/:id/offline", FlowDefinitionOffline(db))
}

// RegisterFlowAppRoutes 注册应用端流程运行路由（发起、待办、实例处理）。
func RegisterFlowAppRoutes(authed *gin.RouterGroup, db *gorm.DB) {
	authed.GET("/flow/definitions", FlowRuntimeDefinitionList(db))
	authed.GET("/flow/definitions/:id", FlowRuntimeDefinitionDetail(db))
	authed.POST("/flow/definitions/:id/instances", FlowInstanceCreate(db))

	authed.GET("/flow/instances", FlowInstanceList(db))
	authed.GET("/flow/instances/:id", FlowInstanceDetail(db))
	authed.POST("/flow/instances/:id/submit", FlowInstanceSubmit(db))
	authed.POST("/flow/instances/:id/tasks/:taskId/approve", FlowTaskApprove(db))
	authed.POST("/flow/instances/:id/tasks/:taskId/reject", FlowTaskReject(db))
	authed.POST("/flow/instances/:id/resubmit", FlowInstanceResubmit(db))
	authed.POST("/flow/instances/:id/withdraw", FlowInstanceWithdraw(db))
	authed.POST("/flow/instances/:id/pause", FlowInstancePause(db))
	authed.POST("/flow/instances/:id/resume", FlowInstanceResume(db))
	authed.POST("/flow/instances/:id/executions/:executionId/retry", FlowNodeExecutionRetry(db))
	authed.POST("/flow/instances/:id/urge", FlowInstanceUrge(db))
	authed.POST("/flow/instances/:id/close", FlowInstanceClose(db))
	authed.POST("/flow/instances/:id/comments", FlowInstanceComment(db))
	authed.POST("/flow/instances/:id/transfer", FlowInstanceTransfer(db))
	authed.POST("/flow/instances/:id/ccs/:ccId/read", FlowCcRead(db))
}
