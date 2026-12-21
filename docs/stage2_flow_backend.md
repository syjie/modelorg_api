# 阶段 2 流程核心后端实现说明

> 对应接口契约：`docs/stage2_stage3_contract.md` 第一、二、六节。
> 代码位置：`internal/model/flow.go`、`internal/service/workflow/`、`internal/handler/flow.go`、`internal/database/migrations/004_flow.sql`。

## 数据与迁移

- `004_flow.sql` 新建 8 表：`ya_flow_definition`、`ya_flow_node`、`ya_flow_instance`、`ya_flow_task`、`ya_flow_comment`、`ya_flow_cc`、`ya_flow_log`、`ya_flow_writeback`。
- 追加 `ya_dept.leader_uid`，供 `dept_leader` / `initiator_dept_leader` 解析审批人。
- `ya_flow_writeback` 唯一约束 `(instance_id, event, version)`；写入使用 `ON CONFLICT DO NOTHING`，重复执行不报错、不重复回写。
- `ya_flow_task.version` / `ya_flow_cc.version` 记录所属实例轮次（重提后 version 递增），用于隔离历史轮次。

## 状态与流转口径

- 流程定义：`0 草稿 / 1 已发布 / 2 已下架`。
  - `reference`：只能绑定已发布实体；`self`：自动创建 `is_system=true` 私有实体（服务端内部生成 `flow_private_<随机串>`），加字段后发布。
  - 发布校验：唯一 start、至少一个 approval、至少一个 end；approval 审批人配置完整；condition 必须有合法 `condition_json`；`next_node_key/else_node_key` 指向必须存在。
  - 节点修改：草稿或下架态可全量替换，已发布态返回 409（先 offline）。
- 实例：`0 草稿 / 1 审批中 / 2 已通过 / 3 退审 / 4 已关闭`。
- 任务：`0 待处理 / 1 等待 / 2 通过 / 3 驳回 / 4 转办`。
- 推进：从 start 沿 `sort` 顺序走，经过 `cc` 写抄送继续；`condition` 按 `next_node_key` / `else_node_key` 分支（未配置回退 sort 下一节点）；到达 `approval` 生成同节点每人一条待处理任务；到达 `end` 置实例已通过并写 `finish_time`。
- 分支流程提示：若一个条件节点分出两条审批分支，审批节点需通过 `settings_json.next_node_key` 显式指向汇合节点（如 `end`），否则会按 `sort` 顺序落到下一个节点。
- 驳回：驳回任务 `status=3`、同节点其余待处理任务转等待（`status=1, is_current=false`）、实例 `status=3`；记录保留。
- 重提：仅发起人且 `status=3`；`version++`，重新从 start 推进并生成新轮次任务，旧任务保留历史。
- 暂停期间禁止审批/驳回/转办/催办；恢复后解除。
- 回写事件：`submit`（首次提交与重提）、`approve`（最终审批通过）、`reject`、`withdraw`、`close`；仅在实例状态变更事务内写入。

## 权限与审计

- 流程定义管理（改信息/改节点/发布/下架）：创建人或超管。
- 实例管理（提交草稿/撤回/暂停/恢复/催办/关闭）：发起人或超管；重提仅发起人。
- 审批/驳回/转办：仅当前节点、待处理、当前轮次任务的处理人（超管不越权审批）。
- 评论/详情/列表可见性：超管、发起人、任一任务处理人、抄送人。
- 记录读写走 `entity.CreateRecord / UpdateRecord / GetRecord`（实体 ACL、乐观锁、审计叠加生效）。
- 所有状态/任务/意见/抄送变更与 `audit.Record` 同事务；失败回滚。

## 审批人解析

- `user`：`approver_ids_json` 指定用户。
- `role`：`approver_ids_json` 为角色 ID 列表，取拥有角色且启用的用户。
- `dept_leader`：`approver_ids_json[0]` 为部门 ID，取 `ya_dept.leader_uid`（要求启用）；解析不到返回 `ErrDeptLeaderNotFound`。
- `initiator_dept_leader`：取发起人部门 `ya_dept.leader_uid`。

## 路由注册

`internal/router/router.go` 在 `/api/v1/admin/flows` 挂载 `handler.RegisterFlowAdminRoutes` 作为管理端流程配置规范入口；旧 `/api/v1/flow/definitions*` 配置路由（创建/更新/设计/节点/发布/下架/版本）与 `/api/v1/flow/reconcile` 由 `handler.RegisterFlowLegacyAdminRoutes` 保留为超管兼容别名；应用端流程列表/详情（`GET /api/v1/flow/definitions*`）与 `/api/v1/flow/instances*` 运行路由由 `handler.RegisterFlowAppRoutes` 在登录态下注册。

## 验证

- `go test ./...`：覆盖节点校验、条件判断、下一节点推进、审批人解析、回写幂等键、权限计算、错误映射、路由注册。
- 开发库冒烟：已验证迁移建表、self/reference 双入口、条件分支、抄送、审批、驳回重提、暂停/恢复/催办、转办、评论、撤回/关闭、列表 scope 与可见性（临时脚本在事务内执行并回滚，未入库）。
