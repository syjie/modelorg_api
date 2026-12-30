package workflow

import (
	"errors"
	"strings"
)

// FlowValidationNode 流程校验失败时返回给前端的节点定位信息。
type FlowValidationNode struct {
	NodeID   string `json:"node_id"`
	NodeName string `json:"node_name,omitempty"`
	NodeType any    `json:"node_type,omitempty"`
}

// FlowValidationError 携带 error_type 与 error_nodes 的结构化流程校验错误。
type FlowValidationError struct {
	ErrorType string
	Nodes     []FlowValidationNode
	Message   string
	Cause     error
}

// Error 返回面向用户的错误消息。
func (e *FlowValidationError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return e.Message
	}
	if e.Cause != nil {
		return e.Cause.Error()
	}
	return "流程校验失败"
}

// Unwrap 保留底层业务错误，供 errors.Is 判定错误码。
func (e *FlowValidationError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// Data 返回统一响应 data 中的结构化错误数据。
func (e *FlowValidationError) Data() map[string]any {
	nodes := []FlowValidationNode{}
	if e != nil && len(e.Nodes) > 0 {
		nodes = e.Nodes
	}
	errType := ""
	if e != nil {
		errType = e.ErrorType
	}
	return map[string]any{
		"error_type":  errType,
		"error_nodes": nodes,
	}
}

func newFlowValidationError(cause error, errType string, nodes ...FlowValidationNode) error {
	if cause == nil {
		return nil
	}
	var existing *FlowValidationError
	if errors.As(cause, &existing) {
		if existing.ErrorType == "" {
			existing.ErrorType = errType
		}
		if len(existing.Nodes) == 0 && len(nodes) > 0 {
			existing.Nodes = compactValidationNodes(nodes)
		}
		return cause
	}
	return &FlowValidationError{
		ErrorType: errType,
		Nodes:     compactValidationNodes(nodes),
		Message:   cause.Error(),
		Cause:     cause,
	}
}

func compactValidationNodes(nodes []FlowValidationNode) []FlowValidationNode {
	out := make([]FlowValidationNode, 0, len(nodes))
	seen := make(map[string]struct{}, len(nodes))
	for _, node := range nodes {
		node.NodeID = strings.TrimSpace(node.NodeID)
		if node.NodeID == "" {
			continue
		}
		if _, exists := seen[node.NodeID]; exists {
			continue
		}
		seen[node.NodeID] = struct{}{}
		out = append(out, node)
	}
	return out
}

var (
	// ErrDefinitionNotFound 流程定义不存在。
	ErrDefinitionNotFound = errors.New("流程定义不存在")
	// ErrDefinitionVersionNotFound 流程设计版本不存在。
	ErrDefinitionVersionNotFound = errors.New("流程设计版本不存在")
	// ErrDefinitionNameRequired 流程名称不能为空。
	ErrDefinitionNameRequired = errors.New("流程名称不能为空")
	// ErrDefinitionNameTooLong 流程名称超过长度限制。
	ErrDefinitionNameTooLong = errors.New("流程名称不能超过 64 个字符")
	// ErrDefinitionAPINameInvalid 流程 API 名称不合法。
	ErrDefinitionAPINameInvalid = errors.New("流程 API 名称不合法：小写字母开头，仅允许小写字母/数字/下划线，2-64 位")
	// ErrDefinitionAPINameExists 流程 API 名称已存在。
	ErrDefinitionAPINameExists = errors.New("流程 API 名称已存在")
	// ErrDefinitionAPINameGenerationFailed 流程 API 名称生成失败。
	ErrDefinitionAPINameGenerationFailed = errors.New("流程 API 名称生成失败")
	// ErrDefinitionFormModeInvalid 表单来源不合法。
	ErrDefinitionFormModeInvalid = errors.New("form_mode 不合法：reference | self")
	// ErrDefinitionEntityRequired 引用模式缺少实体 ID。
	ErrDefinitionEntityRequired = errors.New("reference 模式必须指定 entity_id")
	// ErrDefinitionAlreadyPublished 流程已发布。
	ErrDefinitionAlreadyPublished = errors.New("流程已发布，请勿重复发布")
	// ErrDefinitionNotPublished 流程未发布。
	ErrDefinitionNotPublished = errors.New("流程未发布，无法发起实例")
	// ErrDefinitionNodesImmutable 已发布流程节点不可修改。
	ErrDefinitionNodesImmutable = errors.New("已发布流程不可修改节点，请先下架")
	// ErrDefinitionStatusConflict 流程状态不允许该操作。
	ErrDefinitionStatusConflict = errors.New("流程当前状态不允许该操作")
	// ErrDefinitionDesignImmutable 已发布流程禁止修改设计元数据。
	ErrDefinitionDesignImmutable = errors.New("已发布流程不可修改设计，请先下架")
	// ErrDefinitionDesignInvalid 流程设计检查未通过。
	ErrDefinitionDesignInvalid = errors.New("流程设计检查未通过")
	// ErrInstanceRequestConflict 同一发起请求标识对应了不同内容。
	ErrInstanceRequestConflict = errors.New("同一请求标识对应了不同的流程提交内容")
	// ErrActionRequestConflict 同一办理请求标识对应了不同内容。
	ErrActionRequestConflict = errors.New("同一请求标识对应了不同的流程办理内容")
	// ErrDefinitionKindInvalid 流程类型不合法。
	ErrDefinitionKindInvalid = errors.New("流程类型不合法：1 普通单 | 2 审批单")
	// ErrDefinitionGroupInvalid 流程分组不合法。
	ErrDefinitionGroupInvalid = errors.New("流程分组 ID 不能为负数")
	// ErrDefinitionBgColorInvalid 流程背景色不合法。
	ErrDefinitionBgColorInvalid = errors.New("流程背景色不能超过 32 个字符")

	// ErrNodeKeyRequired 节点 key 不能为空。
	ErrNodeKeyRequired = errors.New("节点 key 不能为空")
	// ErrNodeKeyTooLong 节点 key 超过长度限制。
	ErrNodeKeyTooLong = errors.New("节点 key 不能超过 64 个字符")
	// ErrNodeKeyDuplicate 节点 key 重复。
	ErrNodeKeyDuplicate = errors.New("节点 key 重复")
	// ErrNodeNameRequired 节点名称不能为空。
	ErrNodeNameRequired = errors.New("节点名称不能为空")
	// ErrNodeNameTooLong 节点名称超过长度限制。
	ErrNodeNameTooLong = errors.New("节点名称不能超过 128 个字符")
	// ErrNodeTypeInvalid 节点类型不合法。
	ErrNodeTypeInvalid = errors.New("节点类型不合法：1 | 3 | 4 | 6 | 8 | 9 | 10 | 11 | 12 | 13 | 14 | 99")
	// ErrNodeTypeUnsupported 节点类型超出当前运行引擎支持范围。
	ErrNodeTypeUnsupported = errors.New("当前不支持并行/网关节点类型")
	// ErrNodeApproverTypeInvalid 审批人类型不合法。
	ErrNodeApproverTypeInvalid = errors.New("审批人类型不合法：user | role | initiator | dept_leader | initiator_dept_leader")
	// ErrNodeApproverRequired 节点审批人配置不完整。
	ErrNodeApproverRequired = errors.New("节点审批人配置不完整")
	// ErrNodeConditionInvalid 条件节点配置不合法。
	ErrNodeConditionInvalid = errors.New("条件节点配置不合法")
	// ErrNodeReferenceInvalid 节点跳转目标不存在。
	ErrNodeReferenceInvalid = errors.New("节点跳转目标不存在")
	// ErrNodeTimeoutInvalid 节点超时时间不合法。
	ErrNodeTimeoutInvalid = errors.New("节点超时时间不能为负数")
	// ErrNodeConfigConflict 节点同一配置在多个兼容字段中的取值冲突。
	ErrNodeConfigConflict = errors.New("节点配置存在冲突")
	// ErrFlowMissingStart 流程缺少开始节点。
	ErrFlowMissingStart = errors.New("流程缺少开始节点")
	// ErrFlowMissingApproval 流程缺少审批节点。
	ErrFlowMissingApproval = errors.New("流程至少需要一个审批节点")
	// ErrFlowMissingEnd 流程缺少结束节点。
	ErrFlowMissingEnd = errors.New("流程缺少结束节点")
	// ErrFlowMultipleStarts 流程存在多个开始节点。
	ErrFlowMultipleStarts = errors.New("流程只能有一个开始节点")
	// ErrFlowNoNextNode 流程无后续节点。
	ErrFlowNoNextNode = errors.New("流程无后续节点")
	// ErrFlowLoop 流程节点存在循环。
	ErrFlowLoop = errors.New("流程节点存在循环")
	// ErrParallelStructureInvalid 并行分叉与汇合未形成成对、闭合且独立的分支区。
	ErrParallelStructureInvalid = errors.New("并行分叉与汇合结构不合法")
	// ErrParallelJoinModeUnsupported 当前版本仅支持全部完成后汇合。
	ErrParallelJoinModeUnsupported = errors.New("当前仅支持全部完成后汇合")
	// ErrNoApproverResolved 未解析到可用审批人。
	ErrNoApproverResolved = errors.New("未解析到可用审批人")
	// ErrDeptLeaderNotFound 部门未配置负责人或负责人不可用。
	ErrDeptLeaderNotFound = errors.New("部门未配置可用负责人")

	// ErrInstanceNotFound 流程实例不存在。
	ErrInstanceNotFound = errors.New("流程实例不存在")
	// ErrTaskNotFound 流程任务不存在。
	ErrTaskNotFound = errors.New("流程任务不存在")
	// ErrCcNotFound 抄送记录不存在。
	ErrCcNotFound = errors.New("抄送记录不存在")
	// ErrNoPermission 无权限操作该流程。
	ErrNoPermission = errors.New("无权限操作该流程")
	// ErrFieldPermissionDenied 当前节点不允许修改该字段。
	ErrFieldPermissionDenied = errors.New("当前节点无权修改该字段")
	// ErrFillScopeDenied 当前发起人不在填单范围内。
	ErrFillScopeDenied = errors.New("当前用户不在填单范围内")
	// ErrFillDraftDisabled 当前流程禁止保存草稿。
	ErrFillDraftDisabled = errors.New("当前流程不允许保存草稿")
	// ErrFormJSONInvalid 表单设计结构不合法。
	ErrFormJSONInvalid = errors.New("表单设计结构不合法")
	// ErrFormFieldRelationRequired 关联控件缺少关联实体配置。
	ErrFormFieldRelationRequired = errors.New("关联控件必须配置关联实体")
	// ErrFillJSONInvalid 填单设置结构不合法。
	ErrFillJSONInvalid = errors.New("填单设置不合法")
	// ErrFlowJSONInvalid 流程设计结构不合法。
	ErrFlowJSONInvalid = errors.New("流程设计结构不合法")
	// ErrNotApplicant 仅流程发起人可操作。
	ErrNotApplicant = errors.New("仅流程发起人可操作")
	// ErrTaskForbidden 仅当前任务处理人可操作。
	ErrTaskForbidden = errors.New("仅当前任务处理人可操作")
	// ErrRejectNotAllowed 当前节点不允许驳回。
	ErrRejectNotAllowed = errors.New("当前节点不允许驳回")
	// ErrStateConflict 流程状态不允许该操作。
	ErrStateConflict = errors.New("流程当前状态不允许该操作")
	// ErrInstancePaused 流程已暂停。
	ErrInstancePaused = errors.New("流程已暂停，禁止该操作")
	// ErrNodeExecutionRequiresRetry 节点执行失败或结果不确定，必须经重试/对账处理。
	ErrNodeExecutionRequiresRetry = errors.New("当前节点执行失败或结果不确定，请先在节点执行区处理")
	// ErrTaskNotCurrent 任务不是当前待处理任务。
	ErrTaskNotCurrent = errors.New("任务不是当前待处理任务")
	// ErrTransferTargetInvalid 转办目标用户不存在或已停用。
	ErrTransferTargetInvalid = errors.New("转办目标用户不存在或已停用")
	// ErrTransferSelf 不能转办给自己。
	ErrTransferSelf = errors.New("不能转办给自己")
	// ErrReasonRequired 操作原因不能为空。
	ErrReasonRequired = errors.New("原因不能为空")
	// ErrCommentRequired 评论内容不能为空。
	ErrCommentRequired = errors.New("评论内容不能为空")
	// ErrWritebackInvalid 回写事件或幂等键不合法。
	ErrWritebackInvalid = errors.New("回写事件或幂等键不合法")
	// ErrInvalidQuery 列表查询参数不合法。
	ErrInvalidQuery = errors.New("查询参数不合法")
)
