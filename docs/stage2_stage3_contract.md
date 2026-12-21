# 阶段 2 / 3 接口契约（流程核心 + 附件 / 消息 / 导入导出）

> 2026-12-16 定稿。前后端按本契约并行开发。统一响应 `{code,msg,data}`（HTTP 恒 200，文件流接口除外）。
> 所有业务路由都在登录态下，前缀 `/api/v1`。

## 约定

- 路由注册：各模块提供 `RegisterXxxRoutes(authed *gin.RouterGroup, db *gorm.DB)`，由 `internal/router/router.go` 统一调用；子模块不要直接改 `router.go`。
- 权限：实体读写继续走 `entity.CanAccessEntity` / `entity.CreateRecord` / `entity.UpdateRecord`；流程动作走节点 `assignee_uid`，流程管理动作走发起人 / 超管。
- 错误码：`400` 参数错误、`403` 无权限、`404` 不存在、`409` 状态冲突。Service 返回 error，Handler 负责映射。
- 写操作审计：流程定义 / 实例 / 任务状态变更、附件删除、消息删除都调用 `audit.Record`（与业务同事务）。
- 时间字段 JSON 为 RFC3339 字符串。

---

## 一、流程定义 `/admin/flows/definitions`（管理端）与 `/flow/definitions`（应用端只读）

状态：`status` 0 草稿 / 1 已发布 / 2 已下架。
表单来源：`form_mode` `reference`（引用已有已发布实体）/ `self`（自建表单，自动生成 `is_system=true` 私有实体并发布）。
管理端配置统一走 `/admin/flows/definitions*`；旧 `/flow/definitions*` 配置接口（POST/PUT/nodes/publish/offline）保留为超管兼容别名。应用端 `GET /flow/definitions`、`GET /flow/definitions/:id` 仅返回已发布且当前用户菜单可见的流程，供发起页只读使用。

### DTO

```ts
interface FlowDefinitionDTO {
  id: number
  name: string
  api_name: string
  form_mode: 'reference' | 'self'
  entity_id: number
  status: 0 | 1 | 2
  version: number
  icon: string
  description: string
  settings_json?: Record<string, any>
  create_uid: number
  update_uid: number
  create_time: string
  update_time: string
}

interface FlowNodeDTO {
  id?: number
  flow_id?: number
  node_key: string          // 流程内唯一
  name: string
  type: 'start' | 'approval' | 'cc' | 'condition' | 'end'
  sort: number
  approver_type?: 'user' | 'role' | 'dept_leader' | 'initiator_dept_leader'
  approver_ids_json?: number[]
  condition_json?: { field: string; op: 'eq'|'ne'|'gt'|'gte'|'lt'|'lte'|'in'|'contains'; value: any }
  settings_json?: { timeout_hours?: number; allow_reject?: boolean; next_node_key?: string; else_node_key?: string }
}
```

### 接口

| 方法 | 路径 | 入参 | 返回 |
| --- | --- | --- | --- |
| POST | `/admin/flows/definitions` | `{name, form_mode, entity_id?, fields?, icon?, description?, settings_json?, form_json?, fill_json?, flow_json?}` | `{definition, entity, fields, nodes}` |
| GET | `/admin/flows/definitions` | query `page,limit,keyword,status` | `{total, list: (FlowDefinitionDTO & {entity_name, node_count})[]}` |
| GET | `/admin/flows/definitions/:id` | - | `{definition, entity, fields, nodes, layouts, form_json, fill_json, flow_json}` |
| PUT | `/admin/flows/definitions/:id` | `{name?, icon?, description?, settings_json?}` | `FlowDefinitionDTO` |
| PUT | `/admin/flows/definitions/:id/design` | `{name?, icon?, description?, group_id?, type?, bg_color?, settings_json?, form_json?, fill_json?, flow_json?}` | `FlowDefinitionDetail` |
| PUT | `/admin/flows/definitions/:id/nodes` | `{nodes: FlowNodeDTO[]}`（全量替换，仅草稿态） | `{nodes: FlowNodeDTO[]}` |
| POST | `/admin/flows/definitions/:id/publish` | - | `{version, status}` |
| POST | `/admin/flows/definitions/:id/offline` | - | `{status}` |
| GET | `/admin/flows/definitions/:id/versions` | query `page,limit` | `{total, list: DefinitionVersionDTO[]}` |
| GET | `/admin/flows/definitions/:id/versions/:versionId` | - | 包含 `settings_json/form_json/fill_json/flow_json` 的完整快照 |
| POST | `/admin/flows/definitions/:id/versions/:versionId/rollback` | - | 恢复历史版本并生成新 `rollback` 记录 |
| GET | `/flow/definitions` | query `page,limit,keyword,status` | 应用端已发布流程列表 |
| GET | `/flow/definitions/:id` | - | 应用端已发布流程详情 |
| POST | `/flow/definitions/:id/instances` | `{record_id?, data?, title?, draft?}` | `FlowInstanceDetail` |

规则：
- 创建：`reference` 校验 `entity_id` 存在且已发布；`self` 用 `entity.CreateEntity(IsSystem=true)` + `AddField` + `PublishEntity` 生成私有实体，私有实体 `api_name` 由服务端自动生成（`flow_private_<随机串>`），无需用户填写。
- 流程定义 `api_name` 为内部唯一标识，创建时可不传，由服务端自动生成（`flow_<随机串>`）；前端流程创建表单不暴露该字段。
- 未传 `nodes` 时默认生成 `start / approval(审批人=创建人) / end` 三个节点。
- 发布校验：必须有 `start`、至少一个 `approval`、`end`；`approval` 节点 `approver_type=user` 时 `approver_ids_json` 非空；`condition` 节点必须有 `condition_json`；已发布后节点不可改（先 offline）。
- `approver_type` 解析：`user` → 指定用户；`role` → 拥有该角色的启用用户；`dept_leader` → 节点指定部门（`approver_ids_json` 第 0 项）负责人或发起人部门负责人（`initiator_dept_leader`）。
- 设计三件套 `form_json/fill_json/flow_json` 协议、表单字段校验/默认值口径与版本历史细节以 `flow_settings_contract.md` 为准；版本快照包含 `settings_json` 且恢复仅允许草稿/下架状态。
- 设计保存幂等：`PUT /design` 以 `flow_json` 为主来源，`PUT /nodes` 以旧节点为基线做三方协调，两者最终都按规范化业务内容比较（忽略节点运行态 `id/flow_id/create_time/update_time`）；内容未变化时保留原节点 ID 与旧 `flow_json`、不重建运行节点、不新增版本，实际变化时才替换节点并生成版本。
- `/nodes` 重复字段协调：`settings_json.allow_reject/timeout_hours`、`settings_json.next_node_key/else_node_key` 分别与 `node_property_json.allowReject/timeoutHours`、`edge_json.nodeTo`、`groupConditions/defaultTransitionNodeId` 等价同步；`approver_type/approver_ids_json` 与 `handlerType/assigneeList/customDepts` 等价同步；`condition_json` 与条件组首条条件等价同步；保留 `fieldPrems`、多条件分支、`lineShape` 与 edge 扩展配置。单侧相对旧值变化则变化侧胜出并回写另一侧，两侧未变保留旧值，两侧同时变化且不一致返回 `400`（`ErrNodeConfigConflict`）并回滚。
- 发布：`flow_json` 推导节点与现有 `ya_flow_node` 走同一套规范化比较，业务内容等价则复用现有节点（不删除重建、节点 ID 不变），仅实际变化时替换；发布不得使已保存的 `allow_reject/timeout_hours`、审批人、条件分支、字段权限与 edge 配置回退。

---

## 二、流程实例 `/flow/instances`

实例状态：`status` 0 草稿 / 1 审批中 / 2 已通过 / 3 退审 / 4 已关闭。
任务状态：`status` 0 待处理 / 1 等待 / 2 通过 / 3 驳回 / 4 转办。

### DTO

```ts
interface FlowInstanceDTO {
  id: number
  flow_id: number
  flow_name?: string
  entity_id: number
  record_id: number
  title: string
  status: 0 | 1 | 2 | 3 | 4
  current_node_key: string
  current_node_name?: string
  applicant_uid: number
  applicant_name?: string
  applicant_dept_id: number
  paused: boolean
  pause_reason: string
  version: number
  create_time: string
  update_time: string
  finish_time?: string | null
}

interface FlowTaskDTO {
  id: number
  instance_id: number
  node_key: string
  node_name: string
  assignee_uid: number
  assignee_name?: string
  status: 0 | 1 | 2 | 3 | 4
  comment: string
  due_time?: string | null
  urged_count: number
  is_current: boolean
  handle_time?: string | null
  create_time: string
  update_time: string
}

interface FlowCommentDTO {
  id: number
  instance_id: number
  task_id: number
  node_key: string
  uid: number
  user_name?: string
  action: 'approve' | 'reject' | 'comment' | 'transfer' | 'resubmit' | 'withdraw' | 'close'
  content: string
  create_time: string
}

interface FlowCcDTO {
  id: number
  instance_id: number
  node_key: string
  uid: number
  user_name?: string
  is_read: boolean
  read_time?: string | null
  create_time: string
}

interface FlowLogDTO {
  id: number
  instance_id: number
  action: string
  node_key: string
  uid: number
  user_name?: string
  content: string
  create_time: string
}
```

### 接口

| 方法 | 路径 | 入参 | 返回 |
| --- | --- | --- | --- |
| GET | `/flow/instances` | query `page,limit,status,flow_id,scope=all|todo|done|started|cc,keyword` | `{total, list: FlowInstanceDTO[]}` |
| GET | `/flow/instances/:id` | - | `FlowInstanceDetail` |
| POST | `/flow/instances/:id/submit` | - | `FlowInstanceDetail` |
| POST | `/flow/instances/:id/tasks/:taskId/approve` | `{comment?, fields?}` | `FlowInstanceDetail` |
| POST | `/flow/instances/:id/tasks/:taskId/reject` | `{comment?}` | `FlowInstanceDetail` |
| POST | `/flow/instances/:id/resubmit` | `{fields?, comment?}` | `FlowInstanceDetail` |
| POST | `/flow/instances/:id/withdraw` | `{comment?}` | `FlowInstanceDetail` |
| POST | `/flow/instances/:id/pause` | `{reason}` | `FlowInstanceDetail` |
| POST | `/flow/instances/:id/resume` | - | `FlowInstanceDetail` |
| POST | `/flow/instances/:id/urge` | - | `{urged: number}` |
| POST | `/flow/instances/:id/close` | `{reason}` | `FlowInstanceDetail` |
| POST | `/flow/instances/:id/comments` | `{content}` | `FlowCommentDTO` |
| POST | `/flow/instances/:id/transfer` | `{task_id, to_uid, comment?}` | `FlowInstanceDetail` |
| POST | `/flow/instances/:id/ccs/:ccId/read` | - | `{id}` |

`FlowInstanceDetail`：

```ts
{
  instance: FlowInstanceDTO
  flow: FlowDefinitionDTO
  nodes: FlowNodeDTO[]
  entity: EntityDTO
  fields: EntityFieldDTO[]
  relations: EntityRelationDTO[]
  record: Record<string, any> | null
  tasks: FlowTaskDTO[]
  comments: FlowCommentDTO[]
  ccs: FlowCcDTO[]
  logs: FlowLogDTO[]
  current_tasks: FlowTaskDTO[]
  permissions: {
    can_handle: boolean
    can_approve: boolean
    can_reject: boolean
    can_withdraw: boolean
    can_resubmit: boolean
    can_pause: boolean
    can_urge: boolean
    can_close: boolean
  }
}
```

### 流转规则

- 新建：`record_id>0` 直接绑定已有记录（校验存在）；否则用 `data` 调 `entity.CreateRecord`（走实体 ACL 和审计）。`draft=true` 落草稿不生成任务。
- 提交（含新建非草稿）：从第一个 `approval` 节点生成任务（同节点多人各一条，`is_current=true`），实例 `status=1`、`current_node_key` 指向该节点；`cc` 节点写抄送并继续；`condition` 节点按 `condition_json` 对记录取值判断，走 `settings_json.next_node_key` / `else_node_key`，未配置则走 `sort` 下一个节点。`due_time = now + settings.timeout_hours`。
- 审批：仅当前节点的待处理任务处理人可操作；实例需 `status=1 && !paused`。可选 `fields` 先调 `entity.UpdateRecord` 更新记录（走实体 ACL/乐观锁/审计）。同节点全部任务通过后推进到下一节点；到达 `end` 则 `status=2`、`finish_time=now`。
- 驳回：任务 `status=3`，实例 `status=3`，不推进；记录保留。
- 重提：仅发起人且 `status=3`；可选 `fields` 更新记录；重新从第一个审批节点生成任务，实例 `status=1`，`version++`。
- 撤回 / 关闭：`status=1/3 → 4`，`finish_time=now`，当前待处理任务 `is_current=false`。
- 暂停：`paused=true`，`pause_reason` 落库；暂停期间禁止审批/驳回/催办；恢复后 `paused=false`。
- 催办：仅 `status=1 && !paused`；当前待办任务 `urged_count++`，写日志。
- 转办：仅当前任务处理人；旧任务 `status=4`，新任务 `assignee_uid=to_uid`、`status=0`、`is_current=true`。
- 可见性：超管、发起人、任务处理人、抄送人可见；`scope=todo` 仅当前用户待处理任务；`scope=done` 仅当前用户已处理；`scope=started` 仅发起；`scope=cc` 仅抄送。
- 回写幂等：新增 `ya_flow_writeback`（`UNIQUE(instance_id, event, version)`），在实例状态变更同事务内写入 `event`（submit/approve/reject/withdraw/close），已存在则跳过，保证重试不重复回写。

---

## 三、附件 `/attachments`

```ts
interface AttachmentDTO {
  id: number
  name: string
  original_name: string
  mime: string
  ext: string
  size: number
  entity_id: number
  record_id: number
  upload_uid: number
  create_time: string
}
```

| 方法 | 路径 | 入参 | 返回 |
| --- | --- | --- | --- |
| POST | `/attachments` | multipart `file` + 可选 `entity_id,record_id` | `AttachmentDTO` |
| GET | `/attachments/:id` | - | 文件流（`Content-Disposition: attachment`） |
| GET | `/attachments/:id/meta` | - | `AttachmentDTO` |
| GET | `/attachments` | query `ids=1,2,3` 或 `entity_id&record_id` | `{list: AttachmentDTO[]}` |
| DELETE | `/attachments/:id` | - | `{id}`（仅上传者/超管，软删，保留文件） |

- 存储目录：`ATTACHMENT_DIR`，默认 `./uploads`；文件名用 UUID/随机串，保留原文件名在 DB；单文件上限 50MB。
- 表 `ya_attachment`：id,name,original_name,mime,ext,size,storage_path,entity_id,record_id,upload_uid,is_deleted,create_time。

---

## 四、站内消息 `/messages`

```ts
interface MessageDTO {
  id: number
  title: string
  content: string
  type: 'system' | 'todo' | 'audit'
  sender_uid: number
  receiver_uid: number
  biz_type: string
  biz_id: number
  is_read: boolean
  read_time?: string | null
  create_time: string
}
```

| 方法 | 路径 | 入参 | 返回 |
| --- | --- | --- | --- |
| GET | `/messages` | query `page,limit,unread=1` | `{total, unread_count, list: MessageDTO[]}` |
| GET | `/messages/unread-count` | - | `{count}` |
| POST | `/messages` | `{title, content, type?, receiver_uids: number[], biz_type?, biz_id?}` | `{ids: number[]}` |
| POST | `/messages/:id/read` | - | `{id}` |
| POST | `/messages/read-all` | - | `{updated}` |
| DELETE | `/messages/:id` | - | `{id}`（仅接收者，软删） |

- 表 `ya_message`：id,title,content,type,sender_uid,receiver_uid,biz_type,biz_id,is_read,read_time,is_deleted,create_time。
- 普通用户可给自己发送或向同部门用户发送；超管可发给任意用户。

---

## 五、实体导入导出

| 方法 | 路径 | 入参 | 返回 |
| --- | --- | --- | --- |
| GET | `/entity/:id/export` | query `keyword,filters,sort,format=xlsx` | xlsx 文件流 |
| GET | `/entity/:id/import-template` | query `format=xlsx` | xlsx 模板文件流 |
| POST | `/entity/:id/import` | multipart `file`（xlsx/csv） | `{total, success, failed: [{row, error}], record_ids: number[]}` |

- 导出列：`标题` + 启用字段按 `sort` 排序（用 `label` 作表头）+ `创建人` + `创建时间` + `更新时间`；导出走字段白名单与 `can_view`。
- 模板列同导出（不含系统列数据），必填字段在表头后加 `*`。
- 导入按表头匹配 `label` 或 `field`（忽略结尾 `*`），逐行 `entity.CreateRecord`（走校验/ACL/审计），失败行汇总不中断；空行跳过。
- 依赖 `github.com/xuri/excelize/v2`（xlsx）；csv 用标准库。

---

## 六、迁移与文件归属

- `004_flow.sql`：`ya_flow_definition`、`ya_flow_node`、`ya_flow_instance`、`ya_flow_task`、`ya_flow_comment`、`ya_flow_cc`、`ya_flow_log`、`ya_flow_writeback`。
- `005_support.sql`：`ya_attachment`、`ya_message`。
- 流程模块归属：`internal/model/flow.go`、`internal/service/workflow/`、`internal/handler/flow.go`。
- 支撑模块归属：`internal/model/support.go`、`internal/service/support/`、`internal/handler/support.go`、`internal/config/config.go`。
