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
- 发布校验：必须有 `start`、至少一个 `approval` 或 `handle`、`end`；`approval` 节点 `approver_type=user` 时 `approver_ids_json` 非空；`condition` 节点必须有 `condition_json`；已发布后节点不可改（先 offline）。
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
| GET | `/admin/entities/import-template` | - | xlsx 实体定义模板文件流 |
| POST | `/admin/entities/import/preview` | multipart `file`（xls/xlsx/csv） | `{entity_name, entity_api_name, fields: [{row, field, label, type, type_label, required, options, target_api_name, hint}]}` |
| POST | `/admin/entities/import` | multipart `file`（xls/xlsx/csv），可选 `definition` JSON（预览修改）、`module_id`、`directory_id` | `{entity_id, entity_name, entity_api_name, field_count}` |

- 导出列：`标题` + 启用字段按 `sort` 排序（用 `label` 作表头）+ `创建人` + `创建时间` + `更新时间`；导出走字段白名单与 `can_view`。
- 模板列同导出（不含系统列数据），必填字段在表头后加 `*`。
- 导入按表头匹配 `label` 或 `field`（忽略结尾 `*`），逐行 `entity.CreateRecord`（走校验/ACL/审计），失败行汇总不中断；空行跳过。
- 实体定义模板第 1、2 行填写实体名称和 API 名称，第 4 行为字段表头，第 5 行起填写字段；实体 API 名称导入时规范化为小写字母/数字/下划线口径，查找关联和主从关系可引用已有实体的 API 名称。解析同时兼容旧 CRM 模板中的“对象”字样。
- 实体定义文件支持 xls/xlsx/csv，大小不超过 5MB；Excel 工作表不能包含合并单元格。预览接口执行完整解析与引用校验但不写库，确认导入时重新校验并在事务内执行。
- 实体定义导入在一个事务内创建草稿实体、默认布局、字段、关系和审计；任一行校验失败或关联实体不存在时整体回滚。
- 依赖 `github.com/xuri/excelize/v2`（xlsx）和 `github.com/extrame/xls`（xls）；csv 用标准库。

---

## 六、V1.2 设计检查、试填与字段权限

统一问题结构：

```ts
interface DesignIssue {
  rule: string
  severity: 'error' | 'warning' | 'suggestion'
  step: string
  entity_id?: number
  field_id?: number
  field?: string
  layout_type?: 'new' | 'detail' | 'list' | 'mobile'
  relation_id?: number
  node_id?: string
  path?: string
  message: string
  suggestion?: string
}

interface DesignCheckResult {
  valid: boolean
  issues: DesignIssue[]
  counts: { error: number; warning: number; suggestion: number }
}
```

| 方法 | 路径 | 入参 | 返回 |
| --- | --- | --- | --- |
| POST | `/admin/entities/:id/validate` | 可选候选 `entity/fields/relations/layouts/acls/field_permissions`；空对象检查当前配置 | `DesignCheckResult`，含 `entity_id,field_id,layout_type,relation_id` 定位字段 |
| GET | `/admin/entities/:id/references` | 可选 `field` 字段编码 | `{entity_id,field?,references,counts,blocking}`，无引用时 `references` 为空数组 |
| POST | `/admin/entities/:id/fields/preview` | 单个字段配置或 `{fields: [...]}` | `{entity_id,valid,rows,issues,can_commit,mode}`，仅检查，不建列。逐行读取 `will_add_column`，主从关系不在主表建列 |
| POST | `/admin/entities/:id/fields/batch` | `{fields: [...]}` | 仅草稿实体，事务内复检和创建。成功返回 `{fields,count}`，预检失败返回 `data.issues` |
| GET | `/admin/entities/:id/permissions` | - | `{entity_id,design_revision,field_acl_enabled,roles,acls,fields,field_permissions,impact}` |
| PUT | `/admin/entities/:id/permissions` | `{expected_revision,field_acl_enabled,acls,field_permissions,dry_run?}` | 预演返回影响，正式保存返回新修订与配置；旧修订返回 code 409 |
| GET | `/admin/entities/:id/permissions/effective` | `uid` 或 `role_id`，可选 `operation=can_view|can_create|can_edit`、`scope=own|dept|all` | `{entity_id,target_type,user_id,user_name,role_id?,role_name?,operation,allowed,record_scope,requested_scope,scope_options,scope_allowed,visible_records,total_records,fields,explanation}`；用户视角按所选归属范围实际统计可见记录 |
| POST | `/admin/flows/definitions/:id/validate` | 当前未保存的 `form_json/fill_json/flow_json`、基础信息与 `client_revision` | `DesignCheckResult`；检查完成即 code 0 |
| POST | `/admin/flows/definitions/:id/preview` | 设计副本、`identity_uid,node_id,test_data,details?,device` | `{client_revision,device,identity_uid,node_id,fields,validation}` |

- 字段引用的 `state` 区分线上、草稿和历史。共享流程草稿的 `version` 表示当前修订号。自动化动作的来源字段按触发实体解析，目标字段按写入实体或被发起流程的绑定实体解析。外部参数名和常量不作为目标字段。停用以服务端复检的 `blocking` 为准。

- 权限预演只返回差异，不改库；正式保存事务内替换角色 ACL 与字段授权并写字段级审计。未启用字段策略保持旧口径；启用后未授权字段默认隐藏。
- 有效权限视角同时支持用户和角色；角色视角解释字段状态和操作授权但不伪造记录条数，实际归属范围统计只在用户视角执行，切换归属范围后重新查询。
- 实体运行时元数据、记录列表/详情、筛选、排序、导出和导入模板均先按字段策略裁剪；对隐藏字段发起筛选或排序返回 code 403，不静默忽略。
- 流程预览按所选身份的实体操作权限、实体字段策略和节点权限取交集。隐藏字段不返回试填值、不参与校验；身份不存在时返回明确错误。
- 检查接口始终收集可独立确定的问题，警告和建议不阻断；发布事务仍重新执行实际发布内容校验，不信任检查结果标记。

---

## 七、V1.3 关系、规则与动态联动

| 方法 | 路径 | 入参 | 返回 |
| --- | --- | --- | --- |
| GET | `/admin/entities/:id/relations/graph` | - | `{entity_id,entity_name,outgoing_count,incoming_count,edges}`；边包含方向、类型、字段、基数、标题字段、级联删除和引用数 |
| POST | `/admin/entities/:id/relations/preview` | `{relation_id,keyword?,page?,limit?}` | 目标实体权限与过滤条件交集后的 `{relation_id,target_entity_id,target_entity_name,title_field,title_field_label,filters,records}` |
| GET | `/entity/:id/relations/:relationId/candidates` | `keyword?,page?,limit?,source_fields?` | 返回 ID、标题、展示列和有权读取的带出来源。动态规则用逗号分隔的字段编码请求额外单值来源 |
| GET | `/admin/entities/:id/rules` | - | `{entity_id,design_revision,rules,validation}` |
| PUT | `/admin/entities/:id/rules` | `{expected_revision,rules}` | 保存后返回新修订、规则和检查结果；旧修订返回 code 409 |

- 关系图只展示持久化关系；点击连线进入原字段配置，确认保存前不改变模型。查找候选同时应用目标实体/记录权限、软删除状态、字段可读性和 `field_filters_json`，隐藏过滤字段不能用于扩大结果或泄露候选。
- 查找值在新增、局部更新、导入和流程写入的同一服务中重新校验：目标实体必须已发布、目标记录必须在当前账号归属范围内、必须满足过滤条件且未删除。旧记录的关联目标失去权限时标题返回受限占位，不返回原目标标题。
- 主从关系禁止环路，也禁止多个父关系复用同一个 `master_id`。存在明细且未启用级联删除时删除父记录返回 code 409；启用级联时逐层校验每条明细的删除权限，并在同一事务中软删除和审计。
- 实体规则以稳定 `id`、启用状态、优先级、触发入口、嵌套全部/任一组条件和有限动作保存。服务端拒绝不存在字段、越权写入、同优先级重复写入和完整依赖环路；新增、更新、导入和流程回写执行提交类规则及动态必填。
- 表单联动写入 `form_json.designer.rules`，随设计保存和实例快照保留。条件左右操作数支持字段、常量和系统变量，系统变量支持当前用户/部门、当天、当前时间和提交时间；false、数字 0 不是空值。动作支持显隐、必填、只读、提示、赋值、清空、选项交集和关联带出。求值按依赖拓扑执行，同一字段写入由优先级数字较小者胜出；`page_load/field_change/submit` 与 `button_click` 分入口执行。
- 试填按实体操作权限、字段策略、节点权限和动态规则重新求值，返回 `rule_trace`；规则不能越过隐藏/只读上限，隐藏字段值不返回浏览器，只读目标写入直接报错。正式发起和审批更新使用同一规则求值器再写入。
- 运行时表单元数据同时返回经字段策略裁剪后的实体规则；关系过滤、排序、标题、展示和回写配置引用隐藏字段时整体移除关系或对应映射。选择关联记录时按 `writeback_json` 将授权来源字段复制到本实体真实列，服务端在写入事务内重新校验来源权限、目标可写性和字段类型。

- 流程试填的 `preview/lookup` 接收 `source_fields` 字符串数组。源查找字段必须启用且所有参与身份可见。候选和带出都复核目标记录启用状态和过滤条件。空集合和未知操作符在设计检查中报错，存量无效条件不匹配任何记录。
- `display_fields_json` 随查找标题按当前权限实时解析，`writeback_json` 只在选择时复制。试填字段的 `allowed_options` 缺省表示没有附加约束，空数组表示没有可选值。

---

## 八、V1.4 计算字段、唯一性与数据质量

计算公式配置为元数据，实体字段保存在 `formula_json`，表单公式保存在 `form_json.designer.formulas`。配置口径：

```ts
interface FormulaConfig {
  target?: string
  expression: string
  result_type: 'number' | 'string' | 'boolean' | 'date' | 'datetime'
  scale?: number | null
  null_policy: 'propagate' | 'zero'
  formula_version: number
  activated_at?: string
}
```

`activated_at` 由服务端维护，记录当前公式语义最近一次启用或变更的时间。仅修改名称、标题等非计算语义不刷新；表达式、结果类型、精度、空值策略或公式版本变化时刷新；移除公式时清除。该时间用于判定尚未执行历史回填的记录，不替代公式版本。

| 方法 | 路径 | 入参 | 返回 |
| --- | --- | --- | --- |
| GET | `/admin/entities/:id/dependencies` | - | `{entity_id,nodes,edges,cycles,conflicts}`；覆盖实体公式、表单公式、规则、关联回写与分支引用 |
| GET | `/admin/entities/:id/unique-rules` | - | 唯一规则列表 |
| POST | `/admin/entities/:id/unique-rules/check` | `{rule_key,name,fields,ignore_empty,ignore_case,include_deleted,sample_limit?}` | `{conflict_count,record_count,samples,normalized_fields}`；只读检查授权字段样例 |
| POST | `/admin/entities/:id/unique-rules` | 同上但不含 `sample_limit`，可带已有规则 `id` | 创建或更新规则；发布实体启用前在事务内复检并建立 PostgreSQL 部分唯一索引 |
| DELETE | `/admin/entities/:id/unique-rules/:ruleId` | - | `{status:"deleted"}`，同步移除唯一索引并审计 |
| POST | `/admin/entities/:id/fields/:fieldId/constraint-check` | 候选 `validate_json/options_json/props_json` | 空值、超长、非法选项和精度不兼容计数及有限样例 |
| POST | `/admin/entities/:id/maintenance-tasks/preview` | `{field_id,task_type,config_json}` | 只读预览 `{total,samples}` |
| POST | `/admin/entities/:id/maintenance-tasks` | 同预览 | 创建 `pending` 任务，任务创建与审计同事务 |
| GET | `/admin/entities/:id/maintenance-tasks` | - | 最近 100 条维护任务及断点进度 |
| POST | `/admin/entities/:id/maintenance-tasks/:taskId/run` | query `max_batches=1..20` | 按每批 200 条提交并返回新断点；重复调用可续跑 |
| POST | `/admin/flows/definitions/:id/formulas/evaluate` | `{fields:[{field,type}],config,values?,variables?,now?,location?}` | `{valid,issues[],result?}`；只试算未保存公式，不写业务数据 |
| POST | `/entity/:id/data/:dataId/restore` | - | 恢复软删除记录并重新触发唯一索引校验 |

- 受限公式语法支持四则、比较、`IF`、`SUM/AVG/MAX/MIN/COUNT`、文本、日期和系统变量；未知函数、除零、溢出、类型不兼容和语法错误返回可定位区间，不执行任意脚本。解析和求值设有深度、节点、参数及计算量上限。
- 实体公式由新增、修改、导入和流程回写共用服务端求值器写入真实类型列，手写请求不能覆盖计算字段；表单公式只能写入可见且可编辑的字段，同一目标不能同时存在实体公式和表单公式。字段依赖存在环路或多写入者时阻断规则保存与流程发布。
- 唯一规则先只读检查存量冲突；启用时复检并以数据库唯一索引保障并发，写入命中 `23505` 时映射为业务冲突 code 409。文本、查找、成员和部门字段的空值分别按 `NULL/''`、`NULL/0` 归一；`ignore_empty=true` 时排除任一空分量，`ignore_empty=false` 时把空值也作为唯一键的一部分。`ignore_case=true` 仅对文本表达式使用 `LOWER`；`include_deleted=false` 仅约束未删除记录，`true` 时软删除记录也参与唯一索引。
- 约束收紧默认不改历史数据，预检样例与计数按同一收紧条件生成。维护任务支持 `fill_empty`、`truncate_text`、`fix_precision` 和计算字段专用的 `recalculate_formula`；计算字段必须走公式统一重算，不能由维护任务直接写入。`recalculate_formula` 只扫描 `update_time < formula_json.activated_at` 的旧记录。每批业务记录修改、字段值审计与断点进度同事务提交；失败时回滚该批并另行同事务记录失败状态和审计，可安全重试。
- 维护任务运行按当前登录用户与部门构造规则及公式系统变量；命中唯一索引冲突、权限失效或数据类型错误时不跳过失败行，也不留下半批业务变更。公式试算使用受限引擎和固定时区/时钟，未知函数、语法、类型、除零和溢出均以可定位问题返回。

- 未填写的开关按物理默认值 `false` 参与模拟和正式唯一性检查。并发冲突与恢复冲突返回规则名和字段标签。维护任务更新行版本前同步计算明细聚合和依赖公式，按实际变动列写审计。
- 公式试算的 `now` 接收 RFC3339 时间，非法值返回 `formula.time_invalid`。单值查找、成员和部门引用按数值类型求值，流水号作为文本来源，不能作为实体持久化公式目标。

---

## 九、V1.5 只读模拟与逐步调试

模拟接口均只读，不写业务表、设计版本、草稿、实例、任务、评论、抄送、附件、消息、序号、队列或审计记录。模拟结果不是提交凭证；正式执行仍重新校验权限、版本、唯一性、关联归属和审批人。

### 9.1 实体模拟

| 方法 | 路径 | 入参 | 返回 |
| --- | --- | --- | --- |
| POST | `/admin/entities/:id/simulate` | `{identity_uid,operation,record_id?,sample?,record_scope?,fixed_time?}`；`operation=view|create|edit|delete|import` | `{entity_id,operation,identity,allowed,record_scope,checks,fields,relations,delete_impact,validation,preview_only}` |

- `fixed_time` 为用户提交的 RFC3339 时间；缺省取服务端当前时间。默认值、规则和公式均使用这一个固定时间。
- `record_scope` 可为 `own|dept|all`，只用于解释所选归属样例；真实记录以数据库中的 `owner/owner_dept` 为准，提交样例不能伪造真实归属。
- `checks[]` 固定包含 `entity_status/menu/role/record_scope/relation`，每项返回 `allowed,code,message`。真实登录操作者的权限与测试身份权限取交集，模拟结果不得大于操作者本人可执行范围。
- `fields[]` 返回字段标题、类型、可见/可编辑状态及原因，并分别给出授权可见的 `input/default/rule/formula/final/diff/validation`。隐藏字段即使参与服务端规则计算也不返回值；只读或计算字段的输入尝试写入校验错误。
- 新增和导入模拟返回拟生成标题及流水号占位说明，不调用流水号服务；编辑模拟比较原值与最终值；删除模拟以只读查询返回受影响关系及引用记录数，不执行级联删除。唯一性只读预检不占用或创建唯一键。
- 关联选择逐项校验目标发布状态、操作权限、记录归属和关系过滤条件。错误关联作为可定位校验项返回，不生成拟写入结果。

### 9.2 关联流程映射

| 方法 | 路径 | 入参 | 返回 |
| --- | --- | --- | --- |
| GET | `/entity/:id/simulate/flows` | - | `{entity_id,total,list}`；列表项为引用该实体的 `{flow_id,name,api_name,form_mode,status,version,type,description,update_time}` |
| POST | `/entity/:id/simulate/flows/:flowId/mapping` | 同实体模拟请求体，另可传 `field` 表示当前点击的实体字段 | `{entity_id,flow_id,flow_name,flow_status,flow_version,form_mode,identity,fixed_time,focus_field?,entity_allowed,form_data,mapped_fields,missing_mappings,unmapped_entity_fields,affected_paths,preview_only}` |

- 应用端路由沿用登录态 JWT。管理端 `/admin/entities/:id/simulate/flows` 与 `/admin/entities/:id/simulate/flows/:flowId/mapping` 保留为同能力超管别名，便于设计器调用。
- 候选列表只返回 `entity_id` 引用该实体的流程，并与当前操作者权限取交集：超管可为设计验证选择草稿、已发布或下线流程；普通操作者只返回已有启用流程菜单、流程与绑定实体均处于已发布状态的流程。普通操作者查询候选不要求实体菜单；缺少实体菜单只会令后续实体模拟返回 `entity_allowed=false`，不会泄露字段值。
- 映射接口重新执行实体只读模拟，不使用请求中的原始 `sample` 直接组装流程表单。`form_data` 只接收 `fields[].visible=true` 的 `final`；没有 `final` 时回退到其可见 `input`。隐藏字段即使参与实体公式或规则计算也不返回值。
- `mapped_fields[]` 按流程表单顺序返回 `{entity_field,entity_title,flow_field,flow_title}`。`missing_mappings[]` 返回 `{flow_field,flow_title,entity_field?,reason,message}`，其中 `reason` 为 `entity_simulation_denied/hidden_by_field_policy/no_visible_value/missing_entity_field`。`unmapped_entity_fields[]` 返回有可见样例但未被当前流程表单使用的实体字段，`reason` 为 `not_in_flow_form`。
- `affected_paths[]` 同时覆盖当前 `field` 和全部缺失映射字段，按流程节点顺序返回 `{field,kind,node_id,node_name,node_type,permissions?,branch_targets?,path_node_ids}`。`kind=condition` 定位条件判断、命中分支目标和从开始节点到该节点的路径；`kind=field_permission` 定位节点级字段权限。
- 映射结果只提供下一次 V1.5 流程模拟所需的 `form_data` 与诊断，不代替流程模拟。缺少映射时仍可显式补充或假设；实体未被任何流程引用时候选列表为空，不影响原实体模拟入口。

### 9.3 流程模拟

发起和审批改值都执行实体关联及唯一性校验。即使指定 `stop_at=start`，校验失败仍显示失败，模拟不创建正式记录。

| 方法 | 路径 | 入参 | 返回 |
| --- | --- | --- | --- |
| POST | `/admin/flows/definitions/:id/simulate` | `{...design,client_revision,identity_uid,applicant_dept_id?,fixed_time?,form_data,details?,actions[],stop_at?}` | `{design_revision,identity,started_at,validation,steps,edges,active_node_id?,stop_reason,required_inputs,assumptions,parallel_regions,hypothetical,limits,context_fingerprint}` |

发起视角试填和流程模拟支持顶层 `details: [{relation_id, rows: [{op: "create", client_row_id, fields}]}]`。仅接收本次新增的样例行，不需要幂等键，不接受真实行 ID 或主表归属。后端按节点、主从关系、子表列和双方身份权限校验，在内存中求值并聚合。明细不进入主表 `test_data` 或 `form_data`，每次重新模拟均需携带。审批动作不支持追加样例行。

```ts
type FlowSimulationAction =
  | { type: 'approve'; node_id: string; task_id: string; data?: Record<string, unknown>; assignee_uid?: number }
  | { type: 'reject'; node_id: string; task_id: string; reason?: string }
  | { type: 'resubmit'; node_id: string; task_id: string; data?: Record<string, unknown> }
```

- 请求每次携带完整未保存设计副本、固定身份/部门/时间、初始表单和已选择动作序列。`node_id/task_id` 只用于校验用户选择的是服务端已推演出的对应步骤；客户端不能直接指定下一节点或候选处理人。
- 服务端从开始节点重新推演，条件、候选人、字段权限、实体规则、表单规则和公式复用正式运行语义。条件组按 `weight` 升序、同权重按设计稳定顺序、仅首个命中执行；其余组返回“未执行”，默认出口说明未命中原因。
- `steps[]` 按执行顺序返回 `seq,node_id,node_key,node_type,status,actor_ids,actor_source,condition_trace,field_permissions,reason,assumption`，并行区内可附 `branch_id`；`edges[]` 同样可附分支归属。路径状态使用 `passed/current/not_taken/uncertain`；无法确定的分支不猜路由。
- 下一步遇到缺少未来人工输入、审批人为空或无法从组织结构确定分支时停止并返回 `required_inputs[]` 及修复入口。只有动作显式标记 `assume:true` 才能越过，相关步骤及全局 `hypothetical` 必须标记为假设。
- 驳回、撤回、重提和办结沿用正式流程语义；普通单只返回提交校验与办结。单次请求限制设计节点、操作步数、分支展开数、执行时间和响应大小，超限以明确业务错误返回。
- 返回 `context_fingerprint`，用于提示模拟期间组织结构、流程或关联元数据已变化。样例数据只存在于本次无状态请求和当前前端会话，不持久化。

### 9.4 V1.8 办理与数据更新节点

`flow_json.nodeType=8` 表示办理节点（`type=handle`），`nodeType=9` 表示数据更新节点（`type=update_data`）。旧流程没有这两种节点时保持原有单链运行语义。

- 办理节点沿用审批节点的处理人解析方式，另可配置 `requiredFields[]`（可为空）与 `timeoutHours`；办理动作只有完成，不接受驳回。完成后服务端按节点字段权限与物理字段空值语义校验必填字段（关联看 `_id`，单选人员/部门看正整数，日期范围、定位和集合按空态判断），再继续流转；前端同时展示必填标记。真实实例、模拟和时间线均使用“完成”语义。任务截止时间沿用 `timeout_hours`，后台超时扫描只提醒一次。
- 数据更新节点配置 `updateConfig.target_entity_id`、`record_ref` 与 `mapping[]`，首批只更新单条记录。`record_ref` 支持 `current`、`id:<正整数>`、`field:<来源字段>`；映射来源支持 `field/system/literal`，缺值策略支持 `error/default/skip`。配置只保存字段映射元数据，目标记录业务值写入目标实体真实列。
- 更新节点在执行身份实体权限、字段权限、实体规则、唯一约束和引用校验下写入目标记录。空目标、权限失败、取值或业务校验失败时实例暂停，`paused_at/pause_reason` 与节点执行记录给出原因；授权或修正后可重试。
- 实例详情新增 `branches[]`、`node_executions[]`，任务新增 `branch_id`。执行记录持久化 `status/attempts/target_entity_id/target_record_id/result_summary/error_summary/due_at` 等运行元数据，不保存业务值。创建、开始、失败、完成、重试、对账均写字段级审计。
- 重试接口：`POST /flow/instances/:id/executions/:executionId/retry`，入参为 `{confirm_uncertain?,reconciliation_note?,resolution?:retry|completed}`。失败节点可直接重试；`uncertain` 必须先填写对账说明，再选择重新执行或确认已完成。执行记录使用实例、分支、节点和轮次生成幂等键，业务写入与执行完成标记在同一事务内提交，已完成节点拒绝再次执行。
- 节点执行失败或结果不确定导致系统暂停时，普通恢复接口和按钮不得绕过处理，必须先经重试/对账。发布检查覆盖目标实体不存在或未发布、映射目标/来源/定位字段不存在或已停用、办理必填字段不存在和处理人缺失。模拟可经过办理与更新节点：办理节点按推演任务完成并返回可补充的必填输入，更新节点复用实跑的目标定位、执行身份权限、记录范围和可写字段校验；`record_ref=current` 将当前内存模拟记录作为目标，只校验实体与字段权限并带入后续分支上下文；其他目标校验真实记录范围但不修改模拟上下文，所有模拟均不得修改业务表。

### 9.5 V1.8 并行分叉与汇合

`flow_json.nodeType=10` 表示并行分叉（`type=parallel_fork`），`nodeType=11` 表示并行汇合（`type=parallel_join`）。分叉与汇合首版必须成对使用，只支持全部分支完成后继续。

- 分叉节点 `nodeTo[]` 是至少两个分支入口，可选 `joinNodeId`；汇合节点可选 `forkNodeId`。两者可配置 `joinMode="all"` 与 `requiredCount`，`requiredCount` 缺省或为 `0` 时按实际分支数，非零时必须等于分支数。发布检查阻断非 `all` 模式、少于两个出口、未闭合或提前结束的分支、孤立/重复配对汇合、嵌套或交叉并行区、汇合前提前合并、并行区外节点跳入分支或汇合、循环以及并行区多个分支写入同一字段；审批/办理节点未配置或配置空 `fieldPrems` 时沿用历史运行态默认放行语义，以全部启用来源字段参与冲突集合。
- 发布后的运行语义固定为“全部到达才继续”。汇合后从汇合节点的唯一出口继续，并基于当前记录重新计算结果/条件流转。并行区内的多个分支是独立执行上下文，但继续共享实例主记录与既有字段权限、规则、公式和唯一约束。
- 分叉在实例锁保护的事务中一次创建运行批次、源分支和各子分支，并为各分支入口生成绑定 `branch_id` 的任务。任务转办保留原 `branch_id`。每个分叉批次、分支槽位和分支到达记录分别由唯一索引防止重复创建或重复计数。
- 分支配偶完成时先校验实例状态、任务版本、当前标记和处理人，再锁定批次并登记该分支的汇合到达；重复或迟到的已处理请求不得增加到达数。未达到全部分支数时仅记录到达，达到阈值时同事务完成批次、放行源分支且最多生成一次后续任务。携带 `request_id` 的重复审批继续按既有动作幂等协议返回首次成功后的可见详情。
- 任一并行分支驳回时结束本次实例并撤销同批次其他待办、运行批次和尚未完成的执行意图；重提递增实例版本并创建新源分支和新批次，旧批次保留为已取消供审计。撤回和关闭同样取消活动分支、运行批次、当前待办与待执行节点记录；已经完成且不可安全撤销的外部动作保持完成记录，后续由对账处理。
- 实例详情增加 `fork_batches[]`、`join_arrivals[]`、`active_node_keys[]`，任务和节点执行继续返回 `branch_id`；`active_node_keys` 合并当前待办节点与所有活动/等待叶子分支并去重，运行中批次的父分支只作容器不重复标记。模拟结果增加 `parallel_regions[]`，列出 `fork_node_id/join_node_id/join_mode/required_count` 及每个分支的目标、节点序列和 `pending/in_progress/waiting/completed` 状态；模拟按分支顺序无副作用推演，全部到达后才继续汇合后的节点。前端画布、节点配置、摘要、发布检查、模拟抽屉、实例进度及执行面板使用同一组并行配置与状态。

### 9.6 V1.8 延时与子流程

`flow_json.nodeType=12` 表示延时（`type=delay`），`nodeType=13` 表示同步等待子流程（`type=subflow`）。

- 延时配置位于 `nodeProperty.delayConfig`：`timingMode=duration` 时使用 `durationSeconds`；`timingMode=absolute` 时使用带时区的 RFC3339 `dueAt`。执行记录持久化 `due_at`、`remaining_seconds`、`timing_mode` 和 `pause_started_at`。手动暂停或节点失败导致实例暂停时，相对时长冻结剩余秒数，恢复后从剩余时长继续；绝对时刻保持不变，恢复时若已过期则由后台扫描立即推进。重复扫描同一到期记录只推进一次。
- 子流程配置位于 `nodeProperty.subflowConfig`：`flowId` 与固定发布快照 `flowVersionId` 必填；`inputMapping[]` 将父流程字段、系统值或固定值写入子流程创建字段，`outputMapping[]` 仅在子流程审批通过后按配置写回父流程真实列。支持 `error/default/skip` 缺值策略。子流程首版同步等待，实例关联父实例、父分支、父执行、固定版本和嵌套深度；运行时拒绝当前调用链中的直接或间接递归，嵌套上限为 5 层。
- 子流程驳回、关闭和超时分别读取 `rejectNextNodeId`、`closeNextNodeId`、`timeoutNextNodeId`；未配置对应走向时父流程暂停并记录原因，等待人工处理后重试。`timeoutSeconds=0` 表示不设超时。父流程撤回、关闭或并行驳回撤销时同步关闭关联子流程、活动子任务、等待延时和其他未完成执行；迟到的子流程动作不得恢复已终止父流程。
- 发布检查覆盖延时配置、子流程固定版本存在且属于发布快照且目标为审批流程、输入输出字段存在且启用、异常走向存在且非自循环或回指开始节点，以及直接自调用。子流程异常走向同时参与可达性和环路检查。实例详情返回 `flow_version_id`、父实例关联和节点执行字段；模拟在延时节点以 `awaiting_timer` 返回 `scheduled_at`，在子流程节点以 `awaiting_subflow` 返回 `child_flow_id/child_version_id`，不创建任务、子实例或真实延时。

### 流程共享草稿与不停用发布（V1.7）

实体历史比较按属性保留服务端记录的修改人、时间和来源，发布时重映射布局、关系、字段授权的正式标识。依赖检查纳入草稿、运行中和驳回可重提的实例。存在已发布流程或未结束实例时，阻断改变既有计算方式或实体规则写入行为的变更。

路径均相对 `/api/v1/admin/flows/definitions/:id`。须具备管理权限。流程发布号 `version`、历史主键 `published_version_id` 和共享草稿 `revision` 分开使用。

| 方法与路径 | 请求 | 结果 |
|---|---|---|
| GET `/draft` | 无 | 已有草稿或 null，不创建记录 |
| POST `/draft/open` | 无 | 复用共享草稿，首次从线上快照复制。旧流程没有可核实的发布快照时先按有效设计建立基线 |
| PUT `/draft` | `base_version_id, revision, design, milestone` | 设计内含完整的 `form_json, fill_json, flow_json` 和基础信息。返回新修订、来源历史 ID、编辑人和时间。自动保存用 false，显式保存用 true 并记历史 |
| POST `/compare` | `left, right` 各为 `{source:live}`、`{source:history,version_id}` 或 `{source:draft,revision}` | 分组差异，含路径、种类与前后值 |
| POST `/versions/:versionId/restore-draft` | `base_version_id, revision` | 保留当前草稿里程碑，历史恢复到新修订，线上不变 |
| POST `/publish-preview` | `base_version_id, revision` | 返回 `validation, blockers, changes, running, consumers, additions, retained, permission_expansions, fingerprint` |
| POST `/publish` | `base_version_id, revision, fingerprint, request_id` | 原子提交，返回发布号、历史 ID、时间和来源修订。相同用户与参数重放同一请求标识得到原结果 |

修订、基线或依赖冲突返回业务码 409，重新读取后对比并人工合并。无请求体的发布入口仅用于未启用共享草稿的旧流程。已发布流程不允许直接修改基础信息、设计、节点或原地恢复。引用实体只校验绑定。私有实体允许在同一事务内兼容加列，移除绑定保留原列；已纳入实体版本管理的结构先走实体草稿联合发布，已有流程草稿同步递增修订并保留编辑内容。新发起固定记录线上历史 ID，已发起实例仍按各自的设计快照处理。

### 9.7 V1.8 外部请求

只有 `failed` 和 `uncertain` 可由重试接口处理。人工暂停后的 `pending` 记录须先恢复实例，不能通过重试直接外呼。

每次领取外呼任务时递增并保存 `attempts`。成功、确定失败和结果不明的回调均在事务中锁定执行记录并核对领取次数。旧请求不能改写新一次执行的状态、租约、摘要或业务字段，也不能推进流程。人工对账后等待重新领取的 `pending` 记录同样忽略旧回调。

`flow_json.nodeType=14` 表示外部请求（`type=external_request`），复用 `internal/service/external` 的外部连接与操作能力。

- 节点配置位于 `nodeProperty.externalRequestConfig`：`connectionId`、`operationId`、`timeoutSeconds`（1–60 秒）、`requestMapping[]`、`responseMapping[]`、`failureMode`（`pause` 或 `route`）和 `failureNextNodeId`。流程设计仅保存管理员已批准连接和操作的 ID，以及字段映射元数据；凭证继续由连接上的服务端引用（如 `env:`）解析，流程 JSON、浏览器和日志均不保存凭证明文、请求业务报文或响应业务报文。节点配置只能在发布快照中固定，运行时会再次校验连接与操作已启用且归属一致。
- `requestMapping[]` 复用数据更新的映射结构，从当前流程记录真实列、系统值或固定值生成请求 JSON；支持 `error/default/skip` 缺值策略。`responseMapping[]` 使用点号路径（如 `result.invoice_no`）从成功响应中取值，按 `error/default/skip` 策略写回当前流程实体的真实列，写入与字段级审计沿用实体更新服务。失败时不写回业务响应。
- 业务事务内只登记 `pending` 节点执行意图，提交后由后台 worker 在事务外真实外呼。执行记录复用 `ya_flow_node_execution` 的 `attempts`、`lease_until`、`idempotency_key`、`result_summary`、`error_summary` 和对账字段，不新增迁移。每次调用携带该执行记录稳定的 `Idempotency-Key`；重试与重提不改变已登记执行记录的幂等键。领取期限过期的执行只能进入 `uncertain`，不得自动重发。
- 超时、断连、响应读取失败、超过响应大小限制，以及无幂等保障操作的异常响应，均记录为 `uncertain` 并暂停实例，等待人工对账；明确未发送或幂等操作的确定性失败按 `failureMode` 暂停或流转到 `failureNextNodeId`。`uncertain` 执行必须先通过重试接口提交 `confirm_uncertain=true`、`reconciliation_note` 和 `resolution=retry|completed`：`retry` 复用同一幂等键重新执行，`completed` 仅确认节点完成并继续后续流程。父流程撤回、关闭或并行驳回撤销时取消未完成的外部执行；已发出请求的迟到成功结果只记录执行摘要，不回写已终止流程。
- 发布检查覆盖连接和操作存在、启用、归属一致，超时范围，请求与响应映射目标、来源字段存在且启用、缺值策略，以及失败走向存在且非自循环或回指开始节点。失败走向同时参与可达性、环路和并行区边界检查，运行时也会阻止外部失败走向跨出当前并行分支；外部响应写字段与并行分支其他节点的可编辑字段冲突时发布阻断。
- 模拟只读取管理员维护的 `ExternalOperation.SampleResponse` 推演请求映射、响应映射和拟写字段，步骤返回 `external_request` 预览（连接、操作、方法路径、超时、幂等标记、请求、样例响应和拟写字段），不产生真实外呼、不写业务记录；页面明确标注只读样例模拟。

---

## 十、V1.6 主从明细写入与读取

```ts
interface MasterDetailChange {
  relation_id: number
  rows: Array<
    | { op: 'create'; client_row_id: string; sort_no?: number; fields: Record<string, unknown> }
    | { op: 'update'; id: number; update_time: string; sort_no?: number; fields?: Record<string, unknown> }
    | { op: 'delete'; id: number; update_time: string }
  >
}

interface MasterDetailSubtableConfig {
  min_rows: number
  max_rows: number
  allow_add: boolean
  allow_delete: boolean
  allow_copy: boolean
  allow_sort: boolean
  columns: Array<{ field: string; permission: 'edit' | 'read' | 'hidden' }>
  summary_position: 'none' | 'top' | 'bottom'
  columns_restricted?: boolean
}
```

| 方法 | 路径 | 入参 | 返回 |
| --- | --- | --- | --- |
| POST | `/entity/:id/data` | `{data,request_id?,details?:MasterDetailChange[]}` | 普通新建返回 `{id}`；带 `request_id/details` 时返回 `{id,update_time,details:[{relation_id,created:[{client_row_id,id}]}]}` |
| PUT | `/entity/:id/data/:dataId` | `{fields,update_time,request_id?,details?:MasterDetailChange[]}` | 普通更新返回 `{status:"ok"}`；带 `request_id/details` 时返回最新 `{id,update_time,details}` |
| GET | `/entity/:id/data/:dataId/details` | query `relation_id?,page?,limit?` | `{details:[{relation_id,field,target_entity_id,target_entity_name,title_field,fields,field_access,rows,total,page,limit,row_version_field,subtable}]}` |
| POST | `/flow/definitions/:id/instances` | 原入参可增加 `request_id,details` | 沿用实例详情；实际执行主从写入并携带 `request_id` 或 `details` 时额外返回 `master_detail`；新建实体时在同一事务写入主从 |
| POST | `/flow/instances/:id/tasks/:taskId/approve` | 原入参可增加 `request_id,details` | 沿用实例详情并额外返回 `master_detail`；审批字段与明细在同一事务保存 |
| POST | `/flow/instances/:id/resubmit` | 原入参可增加 `request_id,details` | 沿用实例详情并额外返回 `master_detail`；重提字段与明细在同一事务保存 |

- `details` 按主从关系标识传递。未出现的关系保持不变，`rows=[]` 是明确无操作，不能解释为清空；删除必须通过 `op=delete` 逐行携带真实 ID 和版本。
- 新增行用 `client_row_id` 临时定位，保存后返回真实 ID；更新和删除用真实 `id`，主记录与明细行均用 `update_time` 做乐观锁。冲突返回 code 409，并在 `data` 中返回 `scope/relation_id/row_id/client_row_id/current_update_time` 定位信息，前端保留本地输入并按最新列表展示差异。
- 携带 `details` 时必须提供非空 `request_id`（最多 128 字符）；`details: []` 与 `details: null` 同样视为携带，不得走普通写入快速路径，更新接口同时必须携带 `update_time`。直接调用实体写入接口时，同一实体、用户和请求标识的成功结果持久化重放，重复提交不会重复插入；同一标识携带不同内容返回 code 409。失败事务不保留幂等记录，可修正后重试。
- 流程发起携带 `request_id` 时，先登记 `(flow_id, applicant_uid, request_id)` 幂等键，再校验流程授权、发布状态、节点与填写策略；同一键在同一事务中只创建一个流程实例。重放返回该实例详情，不再次校验流程授权与发布状态等可变条件，也不再次创建实例、主记录或明细；相同标识但请求内容不同返回 code 409。摘要只依赖发起人 ID 和业务请求，不包含部门、超管状态等可变身份上下文，显式空 `details` 也参与摘要。
- 流程发起、审批与重提实际进入主从写入协议时，实例详情额外包含 `master_detail`，结构与实体主从写入结果一致：`{id,update_time,details:[{relation_id,created:[{client_row_id,id}]}]}`。该映射来自实体写入幂等记录，幂等重放返回首次保存的真实行标识映射，不随实例后续状态或记录变化。`master_detail` 是“本次是否实际执行主从写入并保留映射”的结果，不是单纯由 `request_id` 是否存在决定：绑定已有记录且只用于流程发起幂等、没有提交明细写入时省略该字段。
- 实体主从幂等键为 `(scope_type, scope_id, scope_ref, entity_id, request_uid, request_id)`。普通实体写入使用空作用域；流程发起按流程 ID 隔离，审批按实例与任务隔离，重提按实例隔离，同一用户在同一实体复用相同 `request_id` 时，不同流程、不同任务或后续重提之间互不碰撞。
- 流程审批与重提携带 `request_id` 时，以 `(instance_id, actor_uid, action_type, request_id)` 为幂等键，并在任务/实例状态校验之前登记，保证成功提交后的重放不因状态已流转而失败。同一动作标识对应不同任务或请求内容返回 code 409；审批与重提使用不同动作命名空间，可安全复用同一请求标识。重放返回当前账号可见的实例详情与首次保存的 `master_detail` 映射，不重复写字段、明细、审批或流转；失败事务不保留幂等记录。
- 服务端在同一事务内锁定主记录，重新校验主/子实体操作权限、字段策略、字段校验、规则、公式、关联引用和 `master_id` 归属。客户端直接提交 `master_id` 返回 400；伪造或移动其他主记录的明细返回 409；任意一行失败都会回滚主记录、全部明细、幂等记录和审计。
- 明细查询重新应用子实体操作权、记录归属范围和字段可读性。隐藏字段不返回元数据和值；无权限的关系不进入详情列表，指定 `relation_id` 访问无权限关系返回 code 403。`relation_id` 加 `page/limit` 用于从主记录进入对应子表。
- 明细列表的 `field_access` 按列字段名给出 `read` 或 `edit`：受字段策略只读授权、计算字段或不可写字段返回 `read`，其余可读且可写列返回 `edit`。隐藏列及其元数据不返回；该映射用于前端禁用只读列，服务端仍在写入事务内重新校验。
- 关系配置落在 `ya_entity_relation.subtable_json`，表单设计节点通过 `props.subtable_config` 往返。未配置时默认最少/最多行均为 `0`（分别表示不限制下限、不限制上限），增删复制排序全部允许，列配置为空表示子实体可见且可写列全部可编辑，汇总位置为 `bottom`。行数硬上限为 `2000`。
- `columns` 非空时是严格的可见列白名单，顺序即展示顺序；未列出的字段、`hidden` 列均不返回元数据和值，`read` 列覆盖字段策略为只读，`edit` 列仍受子实体字段策略约束，最终权限取两者较严值。响应中的 `subtable.columns` 只包含当前账号可见列及生效权限。
- `columns_restricted` 仅用于运行态元数据：原配置是白名单但裁剪后没有可见列时，配合空 `columns` 表示“全部隐藏”，前端不得把它解释为“全部可编辑”。保存配置时不持久化该运行态标记。
- 明细使用子实体真实列和 `master_id` 归属，新增行默认写入 `MAX(sort_no)+1`，列表固定按 `sort_no ASC, id ASC` 返回。新增或更新显式携带 `sort_no` 时受 `allow_sort` 约束；服务端分别校验 `allow_add/allow_delete/allow_sort`，复制仍以带新 `client_row_id` 的新增行提交。`master_id/sort_no` 禁止作为普通 `fields` 写入。
- 每次携带明细的写入在事务提交前校验所有主从关系的最少行数和最多行数，任意关系不满足或超过硬上限时整笔主记录与明细写入回滚。最少行数只约束保存后的完整明细集合，未携带的关系保持原样但同样参与校验。
- 主从明细当前只支持一级：目标实体已有主从归属、父实体自身已是其他关系的明细、目标为本实体、或关系形成环路时均拒绝保存。设计检查和表单同步复用相同校验，指向停用/不存在字段或嵌套主从字段的列配置返回业务错误。
- 新建、更新、删除明细沿用实体的字段级审计；主记录额外记录 `master_detail.<relation_id>` 的本次聚合操作摘要。流程入口还要求对应主从字段在当前审批节点可编辑，明细列权限继续取子实体字段策略。
- `masterDetail/master_detail/subform` 在关系元数据中统一落为 `master_detail`，读取兼容历史三种写法。父实体数值字段可在 `props_json.aggregate` 配置 `{relation_field, source_field, function}`：`relation_field` 指向启用的主从字段，`source_field` 指向子实体启用的真实列，`function` 支持 `sum/avg/max/min/count`。`count` 可省略 `source_field` 按明细行数计数，提供时只统计非空值；其余函数要求来源字段可解析为数值。聚合字段必须为 `number`，且不能同时是系统字段或配置计算公式。
- 聚合目标字段、关系字段和子实体来源字段进入实体引用保护：停用来源、改变来源数值能力或修改聚合所用的主从关系目标会被阻断；字段新增、字段更新、统一设计校验和表单同步使用同一聚合兼容性检查。
- 明细列表的 `summaries` 同时要求父聚合字段可读、子实体来源字段启用且可读、子表列可见，并且当前账号可以查看全部参与计算的有效明细。无来源字段的 `count` 同样要求父字段可读且全部有效明细可见。
- 每次主从写入后在同一事务内按数据库内全部有效明细（`is_deleted=0 AND status=1`）重算聚合，不受客户端分页影响。结果写入父实体真实数值列，再参与实体规则与公式求值；多轮迭代仍不稳定返回校验错误并整体回滚。无合格明细时 `sum` 与 `count` 为 0，`avg/max/min` 为空；结果按目标字段精度四舍五入。
- 新建主记录携带明细时，先在同一事务内写入父记录并落库全部明细，再基于完整明细执行最终聚合、规则、公式、关联引用与字段校验并写回父记录；不得以尚未写入明细时的空聚合状态阻断合法提交。

### 10.1 实体模板与结构复制

| 方法 | 路径 | 入参 | 返回 |
| --- | --- | --- | --- |
| POST | `/admin/entities/:id/templates` | `{name,description,selection}` | 模板详情；`selection` 可选择 `field_ids/options/relation_ids/layout_ids/rule_keys/unique_rule_ids/view_ids` |
| GET | `/admin/entity-templates` | 无 | 模板汇总列表，含来源实体、修订和各类配置数量 |
| GET | `/admin/entity-templates/:templateId` | 无 | 模板汇总与完整 `definition` 设计元数据 |
| DELETE | `/admin/entity-templates/:templateId` | 无 | 删除模板，不删除已经生成的实体 |
| POST | `/admin/entity-templates/:templateId/instantiate/preview` | `{name,api_name,relation_targets}` | `{valid,issues,counts,relation_targets}`，只读检查目标与依赖 |
| POST | `/admin/entity-templates/:templateId/instantiate` | 同上 | 新草稿实体的 `entity_id/entity_name/entity_api_name/status` 与六类配置数量 |
| POST | `/admin/entities/:id/copy/preview` | `{name,api_name,relation_targets}` | 与模板实例化相同的预览结构 |
| POST | `/admin/entities/:id/copy` | 同上 | 按源实体当前完整结构生成新草稿实体 |

- 保存模板、复制结构和导入实体定义是三条独立链路。模板只保存设计元数据，不保存业务记录、运行或实例 ID、内部对象 ID、发布状态、实体 ACL、字段 ACL 或视图角色授权；导入定义只创建新实体，不覆盖已有实体。
- `relation_targets` 以源关系的 `target_api_name` 为键、当前目标实体 API 名称为值。未绑定关系、绑定自身、目标不存在、目标展示/过滤/排序/回写字段缺失、主从目标已有归属或目标重复、聚合来源字段缺失/停用/类型不兼容、API 编码冲突均进入预览 `issues` 并阻断实例化；直接调用实例化接口会在事务内重新检查，不能信任预览通过标记。
- 关系目标使用历史 `masterDetail/subform` 写法时按主从关系处理。新实体不存在既有入向关系，因此实例化只能形成从新实体到已存在目标的有向边。同一目标不得被多个主从字段复用，目标已有主从归属或子表时阻断。`subtable_json.columns[].field` 缺失、停用或指向嵌套主从时在预览报告具体路径，配置列进入目标字段引用保护。
- 聚合字段的 `props_json.aggregate.relation_field` 必须随模板选择且为启用的主从字段；实例化按公式和聚合依赖拓扑创建字段，不依赖原 `sort` 先后。公式中的 `today/now/submit_time/current_user*` 等系统变量不属于需选择字段。
- 模板实例化和结构复制在同一事务内创建新草稿及所选配置。新实体不继承原发布状态、记录和角色授权，共享视图只复制查询配置而清空角色授权，默认不向应用开放；同一模板实例化两次后，字段、布局、关系、规则、唯一约束和视图均独立存在。
- 实例化结果的 `field_count/relation_count/layout_count/rule_count/unique_rule_count/view_count` 是本次从模板或结构快照复制的配置数量，与预览 `counts` 同口径；`layout_count` 不包含新实体自带的 `new/detail/list` 默认布局。
- 保存模板和复制结构读取源实体设计时持有实体设计锁并处于事务中，避免字段、关系、布局和规则并发修改拼出不完整快照。每次写入按字段记录模板或实体审计。

---

## 十一、迁移与文件归属

- `004_flow.sql`：`ya_flow_definition`、`ya_flow_node`、`ya_flow_instance`、`ya_flow_task`、`ya_flow_comment`、`ya_flow_cc`、`ya_flow_log`、`ya_flow_writeback`。
- `005_support.sql`：`ya_attachment`、`ya_message`。
- `018_entity_formula_quality.sql`：实体字段 `formula_json`、`ya_entity_unique_rule`、`ya_entity_maintenance_task`。
- `019_entity_master_detail_write.sql`：主从聚合写入幂等操作、临时行到真实行的映射。
- `020_flow_instance_request.sql`：流程发起的请求级幂等实例映射。
- `021_flow_action_request.sql`：流程审批、重提的操作级请求幂等记录。
- `022_normalize_master_detail_relation_type.sql`：将历史关系类型统一为 `master_detail`。
- `023_entity_master_detail_scope.sql`：实体主从幂等记录增加流程、任务作用域。
- `024_flow_action_request_action_scope.sql`：流程动作幂等键增加动作类型作用域。
- `025_entity_view.sql`：实体自定义个人/共享视图、查询配置与授权。
- `026_entity_template.sql`：实体模板及可移植设计定义。
- `027_entity_relation_subtable.sql`：主从关系子表行数、操作、列权限与汇总位置配置。
- `028_entity_table_sort_no.sql`：现有实体数据表补充真实明细排序列 `sort_no`。
- `039_flow_advanced_runtime.sql`：流程分支、分叉批次、汇合到达、节点执行记录及任务分支归属。
- `040_flow_fork_batch_unique.sql`：同一实例源分支和分叉节点只允许一个运行批次。
- `041_flow_branch_slot_unique.sql`：同一分叉批次的非零分支序号唯一。
- `042_flow_delay_subflow.sql`：流程实例增加固定发布版本、父实例/分支/执行关联和嵌套深度，并为版本、父实例及父执行建立索引。
- `043_flow_nesting_detail_indexes.sql`：补充父分支与嵌套深度索引。
- `044_flow_design_draft.sql`：共享草稿、线上历史引用、草稿发布幂等记录，仅回填设计内容相符的发布快照。
- 流程模块归属：`internal/model/flow.go`、`internal/service/workflow/`、`internal/handler/flow.go`。
- 支撑模块归属：`internal/model/support.go`、`internal/service/support/`、`internal/handler/support.go`、`internal/config/config.go`。

## 所见即所得实体设计器

### 设计草稿与发布

实体创建仍使用 `POST /api/v1/admin/entities`。新建实体的 `status=0`，首次打开草稿时 `base_version_id=0`（数据库为 NULL）。实体列表仅查询独立实体。专属明细实体通过 `owner_entity_id` 和 `owner_field_code` 维护归属，不允许独立发布或直接新增明细记录。

| 方法 | 路径（`/api/v1` 下） | 契约 |
|---|---|---|
| POST | `/admin/entities/:id/draft` | 打开首版或线上版本修订，返回 `revision`、`base_version_id`、`source`、`design_json` |
| PUT | `/admin/entities/:id/draft` | `expected_revision` 与完整设计快照，事务处理主表及 `owned_subtables`，冲突响应 code 409 并带当前草稿 |
| POST | `/admin/entities/:id/draft/simulate` | `expected_revision`、`sample`、`details`、可选 `identity_uid`、`fixed_time`、`permissions_only`。返回可读值、验证、固定时钟、字段和明细授权 |
| GET | `/admin/entities/:id/draft/relations/:relationId/candidates` | `expected_revision`、`keyword`、`page`、`limit`、可选 `identity_uid`、`owned_child_id`，按交集权限返回候选 |
| GET | `/admin/entities/:id/draft/fields/:fieldId/organization-options` | `expected_revision`、可选 `identity_uid`、`child_id`，按草稿及身份返回组织树候选 |
| POST | `/admin/entities/:id/publish` | `dry_run=true` 预演返回 `allowed`、`changes`、`ddl`、`fingerprint`、`owned_subtables`。正式发布必须携带相同修订和最新可发布指纹 |
| POST | `/admin/entities/:id/versions/:versionID/restore` | 将历史版本恢复为新的可编辑草稿；归属明细按历史联合快照恢复 |
| POST | `/admin/entities/:id/draft/discard` | `expected_revision`，放弃已发布实体的设计修订 |
| POST | `/admin/entities/:id/draft/copy` | `name`、`api_name`，复制最后保存的设计并生成独立首版草稿，重新分配专属子表身份、清理版本和授权 |
| DELETE | `/admin/entities/:id/draft` | `expected_revision`，仅删除符合依赖和结构检查的未发布首版草稿 |

新建及详情布局保存 `schema_json.form_layout`，同时保留平铺投影与旧版移动布局。树中实时引用节点 `reference` 使用 `lookup_field`、`source_field`，记录读取通过 `__lookup_references` 返回获授权的实时值。`writeback_json` 中复制映射支持 `protect_manual`，正式保存保留提交的手工值。列表布局 `search_fields` 为可搜索字段名数组，查询按字段可读权限取交集；`sort` 支持逗号分隔的正序字段及 `-字段` 倒序。

### 组件数据约定

- `props_json.designer_component` 标识新组件的语义。旧版字段继续按原元数据解析。百分比用比例存储，显示精度与存储精度分设。币种仅用于显示和同币种计算。下拉选项的 `value` 是稳定标识，`disabled` 表示不可新选；历史保留值允许继续存在。
- 日期范围使用 `_start` 和 `_end` 真实列，纯日期返回 `YYYY-MM-DD`，时分秒和日期时间以北京时间为准。公式支持 `RANGE_START(range)`、`RANGE_END(range)`、`RANGE_DURATION(range, 'day'|'hour'|'minute')`；`day` 首尾均计，`hour`、`minute` 计算经过时长。计算结果可通过现有字段参与审批条件。
- `/entity/:id/fields/:fieldId/organization-options` 返回当前有效候选、完整部门路径及稳定 ID。正式记录中 `__organization_labels` 为可读组织字段的显示标签，包括历史已停用人员或部门；字段或审批节点隐藏时同步去除该元数据。实体字段依然保存 ID。
- `GET /regions` 返回行政区划字典。省市区字段存稳定代码。附件和图片存附件 ID 数组，正式绑定在业务事务内校验上传者、归属、文件数、实际大小和内容 MIME。富文本 `html_v1` 使用受限安全标签和受保护附件图片；历史富文本按原纯文本展示。试填文件仅保存在浏览器内存，不请求正式附件上传。
- `GET /auth/signature`、`PUT /auth/signature`、`DELETE /auth/signature?expected_revision=…` 操作会话本人签名存档，使用草稿修订号保护更新。手写或明确选用本人存档后正式提交生成不变的记录级签名快照，`GET /signatures/:id` 支持 `instance_id` 以流程权限校验读取。签名字段存快照 ID，业务流程草稿中的签署和编号延迟到首次正式提交。
- 专属和共享明细均通过既有主从请求 `request_id`、`details`、`client_row_id` 与 `update_time` 保存显式变化。分页读取保留所有已加载编辑，汇总由服务器按完整授权范围计算；行版本冲突保留输入，未出现在请求的记录不会被删除。

### 迁移与发布顺序

045 首版可空基线、046 专属明细归属、047 个人签名、048 记录签名按现有迁移器执行。业务设计预演返回的 `ddl` 是生成数据库迁移的依据。按一个变更一个迁移文件加入 `internal/database/migrations`，在隔离或开发库执行并核验列、真实类型、索引后，重新预演并发布。正式设计发布事务不执行动态 DDL。已发布历史业务列不通过设计恢复删除。旧设计入口仍可通过 `/admin/entities/:id?legacy=1` 进入。
