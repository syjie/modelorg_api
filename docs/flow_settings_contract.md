# 流程设置接口契约（参考口径重做）

> 2026-12-16 定稿。前后端按本契约并行开发。
> 统一响应 `{code, msg, data}`，HTTP 恒为 200；流程模块路由前缀 `/api/v1`，均需登录态。
> 本契约只描述元数据：`form_json` / `fill_json` / `flow_json` 均为流程设计元数据，业务单据数据仍写入实体物理表，禁止写入 JSON。
> 管理端流程配置规范路径为 `/admin/flows/definitions*`；旧 `/flow/definitions*` 配置接口保留为超管兼容别名（`GET /flow/definitions` 与 `GET /flow/definitions/:id` 是应用端只读运行接口）。

## 一、总体原则

- 流程设计三步与参考项目一致：表单设计（`form_json`）→ 填单设置（`fill_json`）→ 流程设计（`flow_json`）。
- 保存设计统一走 `PUT /admin/flows/definitions/:id/design`，三份 JSON 一次事务保存；草稿/下架可保存，已发布不可改设计（先下架）。
- 兼容旧接口与旧数据：`nodes`、`settings_json`、`POST /flow/definitions`、`PUT /flow/definitions/:id`、`PUT /flow/definitions/:id/nodes` 均作为超管兼容别名保留；历史流程没有 `flow_json` 时由 `nodes` 自动合成，没有 `form_json` 时由实体字段自动合成。
- 字段引用一律使用稳定 `field`，禁止用数组下标或显示标题代替。
- 节点字段权限使用 `E`（可编辑）/ `R`（只读）/ `H`（隐藏），不允许简化为布尔值。
- 条件、字段权限引用的字段必须存在于 `form_json.rule`（系统字段 `submitter` / `submitter_dept` / `submitter_post` 除外）。

## 二、流程定义 DTO

`GET /admin/flows/definitions` 列表项与 `GET /admin/flows/definitions/:id` 的 `definition`（应用端 `GET /flow/definitions`、`GET /flow/definitions/:id` 仅返回已发布且菜单可见流程，DTO 同构）：

```ts
type FlowDefinitionDTO = {
  id: number
  name: string
  api_name: string // 服务端内部生成的唯一标识，创建流程时无需传入
  form_mode: 'reference' | 'self'
  entity_id: number
  status: 0 | 1 | 2 // 草稿 / 已发布 / 已下架
  version: number
  group_id: number // 0 表示未分组
  type: 1 | 2 // 1 普通单 / 2 审批单
  bg_color: string // 如 "#1677ff"
  icon: string
  description: string
  settings_json?: Record<string, unknown> // 兼容旧字段
  // 以下三项详情接口必返；列表接口按 omitempty 省略
  form_json?: FormJSON
  fill_json?: FillConfig
  flow_json?: FlowJSONNode[]
  create_uid: number
  update_uid: number
  create_time: string
  update_time: string
}
```

`GET /admin/flows/definitions/:id` 返回：

```ts
type FlowDefinitionDetail = {
  definition: FlowDefinitionDTO
  form_json: FormJSON
  fill_json: FillConfig
  flow_json: FlowJSONNode[]
  entity: EntityDTO
  fields: EntityFieldDTO[]
  nodes: FlowNodeDTO[] // 旧版运行态节点，继续返回用于兼容
  layouts: EntityLayoutDTO[]
}
```

## 三、基础信息与设计保存接口

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| POST | `/admin/flows/definitions` | 创建草稿；在原入参上新增可选 `group_id, type, bg_color, form_json, fill_json, flow_json` |
| GET | `/admin/flows/definitions` | 管理端分页列表（`page,limit,keyword,status`） |
| GET | `/admin/flows/definitions/:id` | 详情；顶层与 `definition` 均返回三份 JSON |
| PUT | `/admin/flows/definitions/:id` | 仅改基础信息：`name?, icon?, description?/desc?, group_id?, type?, bg_color?, settings_json?` |
| PUT | `/admin/flows/definitions/:id/design` | 事务保存设计：`name?, icon?, description?, group_id?, type?, bg_color?, settings_json?, form_json?, fill_json?, flow_json?` |
| PUT | `/admin/flows/definitions/:id/nodes` | 兼容旧接口，全量替换 `FlowNodeDTO[]`；同时回写 `flow_json` |
| POST | `/admin/flows/definitions/:id/publish` | 发布当前设计（校验完整流程与引用） |
| POST | `/admin/flows/definitions/:id/offline` | 下架 |

> 旧 `/flow/definitions*` 配置接口（除应用端只读 `GET /flow/definitions`、`GET /flow/definitions/:id` 外）为超管兼容别名。

`PUT /admin/flows/definitions/:id/design`：

```ts
type SaveFlowDesignPayload = {
  name?: string
  icon?: string
  description?: string
  group_id?: number
  type?: 1 | 2
  bg_color?: string
  settings_json?: Record<string, unknown>
  form_json?: FormJSON
  fill_json?: FillConfig
  flow_json?: FlowJSONNode[]
}
```

- 未传的 JSON 块保持原值；传入则整体归一化、校验并落库。
- 返回 `FlowDefinitionDetail`（与 `GET /admin/flows/definitions/:id` 同构）。
- 事务内同步：`form_json` ↔ 实体字段；`flow_json` ↔ `ya_flow_node`（运行节点）；`fill_json` 归一化落库；写入字段级审计。
- 每次成功保存都会刷新 `update_uid` / `update_time`（包括内容未变化的幂等保存）。
- 设计保存先做规范化幂等比较（忽略运行态 `id/flow_id/create_time/update_time`）：业务内容未变化时不重建 `ya_flow_node`（节点 ID 保持不变）、不写实际变更审计、不新增版本；仅实际变化时才替换运行节点、写字段级审计并生成版本。
- 已发布状态返回 `409`，提示先下架。
- 已发布状态禁止通过 `PUT /admin/flows/definitions/:id` 修改 `type`（返回 `409`）；`PUT /admin/flows/definitions/:id/nodes` 同样返回 `409`。
- 字段类型、字段名属于实体列签名，已发布实体不允许改类型/字段名；改名用标题 `title` 修改（同步 `entity_field.label`），删除字段走停用（列保留），新增字段走加列。违反实体列约束时返回 `400`/`409`，整次设计保存回滚。

### 版本历史与恢复

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/admin/flows/definitions/:id/versions` | 分页查询设计版本（`page,limit`） |
| GET | `/admin/flows/definitions/:id/versions/:versionId` | 读取基础信息、`settings_json`、`form_json`、`fill_json`、`flow_json` 完整快照 |
| POST | `/admin/flows/definitions/:id/versions/:versionId/rollback` | 将流程恢复到指定历史版本并生成一条新的 `rollback` 版本记录 |

- 新建、保存（内容有变化）、发布、恢复时自动写入版本快照，快照包含基础信息、`settings_json`、`form_json`、`fill_json`、`flow_json`，旧版本不覆盖。
- 恢复仅允许草稿或下架状态；已发布状态返回 `409`，避免运行中流程被静默改写。
- 恢复会重新同步表单字段和运行节点；即使目标内容与当前完全一致，也会生成独立恢复记录用于审计追溯。
- 旧 `/flow/definitions/:id/versions*` 为超管兼容别名。

## 四、`form_json` 表单设计协议

```ts
type FormJSON = {
  rule: Array<Record<string, unknown>>
  options: Record<string, unknown>
  designer?: {
    schemaVersion?: number
    layout?: FormContainerLayout // 仅在启用容器布局时存在
    [key: string]: unknown
  }
}
```

旧扁平表单可不携带 `designer.layout`，始终按 `rule` 原顺序渲染。新容器布局只保存节点关系，不复制字段定义，也不生成实体列：

```ts
type FormContainerLayout = {
  version: 1
  nodes: LayoutNode[]
  desktop?: {
    gap?: number                 // 0–48，缺省 12
    labelPosition?: 'left' | 'right' | 'top'
    labelWidth?: number          // 60–240
  }
  mobile?: {
    columns?: number             // 1–4，缺省 1
    gap?: number                 // 0–48；缺省沿用桌面
    labelPosition?: 'left' | 'right' | 'top'
    labelWidth?: number          // 60–240；缺省沿用桌面
  }
}

type LayoutNode =
  | { id: string; type: 'field'; field: string; span?: number; mobileSpan?: number }
  | { id: string; type: 'grid'; span?: number; mobileSpan?: number; children: LayoutNode[] }
  | { id: string; type: 'group'; title: string; span?: number; mobileSpan?: number; children: LayoutNode[] }
  | { id: string; type: 'collapse'; title: string; defaultOpen: boolean; span?: number; mobileSpan?: number; children: LayoutNode[] }
  | { id: string; type: 'tabs'; span?: number; mobileSpan?: number; sections: LayoutSection[] }
  | { id: string; type: 'steps'; span?: number; mobileSpan?: number; sections: LayoutSection[] }
  | { id: string; type: 'table'; span?: number; mobileSpan?: number; columns: LayoutTableColumn[] }

type LayoutSection = { id: string; title: string; children: LayoutNode[] }
type LayoutTableColumn = { id: string; title: string; width: number; children: LayoutNode[] }
```

- 节点、分区和表格列 `id` 在整份布局中唯一；桌面 `span` 为 1–24 的整数，缺省 24；手机 `mobileSpan` 为 1–`mobile.columns` 的整数，缺省占满手机列数；表格列宽为 80–800；最多 32 层、2000 个节点。
- 桌面按 24 栅格读取 `span`；手机缺省为单列，未显式配置 `mobile.columns` 时不得覆写列宽。显式配置 1–4 列后，`mobileSpan` 可在该列数内覆写节点宽度，但两端字段值、隐藏与字段权限仍共用同一份运行态数据。
- 折叠面板、标签页、分步骤内的字段即使被隐藏也必须保持表单注册；校验失败时自动展开包含错误的折叠面板、切换到错误所在标签页或步骤并滚动定位。分步骤返回上一步不得清空输入，最终提交仍校验全部步骤。
- `field` 节点只引用 `form_json.rule`（含 `children` 递归字段）中已存在的稳定字段编码，同一字段整份布局只能绑定一次。布局节点不是字段定义，不能借布局新增实体列。
- `tabs/steps` 至少一个分区，`table` 至少一列；容器可空。旧版不含 `version/nodes` 的未知 `designer.layout` 扩展保持原样，不按容器布局解释。
- 前后端使用同一结构解析；非法结构、未知类型、重复标识、重复字段绑定、缺失字段均返回 `400`，不得静默丢节点。无布局或布局版本不兼容时，前端按旧扁平表单显示，不执行布局节点。
- 运行态递归收集布局字段并渲染栅格、分组、折叠面板、标签页、分步骤和表格；隐藏、停用或无权限字段仍按字段层规则过滤。节点权限、公式、规则和数据收集继续以 `rule` 字段编码为准。

每个字段节点至少包含：

```ts
{
  field: string          // 稳定字段标识，小写字母开头，仅小写字母/数字/下划线，2-64 位
  type: string           // 控件类型，见下
  title: string          // 中文标题
  validate?: unknown     // 校验规则（form-create 数组或对象）
  props?: Record<string, unknown>
  options?: Array<{ label: string; value: unknown }>
  children?: Array<Record<string, unknown>> // 子表单/容器子节点，递归同步
  [key: string]: unknown // 其它设计器扩展属性原样保留
}
```

类型映射到实体字段：

| form type / props.formFieldType | entity field type |
| --- | --- |
| `input`、`email`、`phone`、`telephone`、`scan` | `input`；`email` 自动补 `validate.format=email`，`phone/telephone` 自动补 `validate.format=phone`；设计态保留原控件类型 |
| `textarea` | `textarea` |
| `richtext`、`richText` | `richtext` |
| `number`、`inputNumber`、`rate`、`stat`、`calculate`、`formula` | `number`；设计态保留评分、统计、计算式控件类型 |
| `select`、`elSelect` | `select` |
| `radio`、`elRadioGroup`、`imageRadio`、`image_radio` | `radio`；图片单选保留设计态类型和图片选项配置 |
| `checkbox`、`elCheckboxGroup`、`imageCheckbox`、`image_checkbox` | `checkbox`；图片多选保留设计态类型和图片选项配置 |
| `cascader`、`cascade` | `cascader`，落 `VARCHAR(64)[]` 两级路径 |
| `switch`、`elSwitch` | `switch` |
| `date`、`datePicker`、`elDatePicker` | `date` |
| `datetime`、`dateTimePicker` | `datetime` |
| `datetimerange` | `datetimerange`，落 `{field}_start` / `{field}_end` 两个 `TIMESTAMPTZ` 列 |
| `time`、`timePicker` | `time` |
| `member` | `member` |
| `department` | `department` |
| `dataSource` | `dataSource`；默认落 `VARCHAR(64)`，`props.multiple=true` 落 `VARCHAR(64)[]` |
| `region`、`location`、`serial`、`masterDetail` | 同名实体类型 |
| `upload`、`attachment`、`file`、`signature`、`electronicSignature`、`electronic_signature` | `attachment`；设计态保留附件、手写签名、电子签署类型 |
| `lookup`、`formLink` | `lookup`（必须配置关联目标实体）；设计态保留表单关联类型 |
| `subform`、`masterDetail` | `masterDetail`；`children` 仅作展示布局，不重复写入父实体，必须配置关联目标实体 |
| `divider`、`desc` | 不做实体列同步，按元数据保留 |

`subform/masterDetail` 节点可通过 `props.subtable_config` 配置子表运行行为；保存流程时同步到主从关系的 `subtable_json`，由实体详情反向合成表单时原样回写：

```ts
type SubtableConfig = {
  min_rows?: number             // 0–2000，缺省 0
  max_rows?: number             // 0 表示不限制；非 0 时不得小于 min_rows，最大 2000
  allow_add?: boolean           // 缺省 true
  allow_delete?: boolean        // 缺省 true
  allow_copy?: boolean          // 缺省 true
  allow_sort?: boolean          // 缺省 true
  columns?: Array<{
    field: string               // 关联子实体启用字段；columns 非空时未列出的列隐藏
    permission: 'edit' | 'read' | 'hidden'
  }>
  summary_position?: 'none' | 'top' | 'bottom' // 缺省 bottom
}
```

- `columns` 顺序同时是运行端子表展示顺序；配置必须引用目标子实体已启用字段，不能引用主从字段继续嵌套。行数、操作与列权限由服务端写入时再次校验，客户端隐藏按钮不能替代服务端授权。
- 运行端列表按真实 `sort_no` 排序并返回 `subtable` 配置；新增、更新、删除、复制和排序提交协议见主从明细接口契约。汇总区域按 `summary_position` 定位，`summaries` 返回当前账号可见的主表已保存聚合值。保存时使用全部有效明细重算，不在客户端按当前页推算。

设计器完整控件清单（普通控件）：`input`、`textarea`、`radio`、`checkbox`、`imageRadio`、`imageCheckbox`、`select`、`cascader`、`number`、`email`、`phone`、`telephone`、`location`、`region`、`date`、`time`、`datetime`、`datetimerange`、`rate`、`scan`、`desc`、`upload`、`stat`、`calculate`、`divider`、`serial`、`signature`、`subform`；关联控件：`dataSource`、`electronicSignature`、`formLink`、`department`、`member`。

`lookup` / `formLink` 关联目标解析：

- 从 `props.related_entity_id`（兼容 `relatedEntityId` / `target_entity_id` / `targetEntityId` / `entity_id`）读取目标实体 ID；
- 或从 `props.formLinkConfig.relatedForm.entity_id/id`（以及 `formLinkConfig.relatedEntityId/entityId/targetEntityId`）读取；其中 `id` 若指向流程定义，会自动换算为该流程绑定实体的 `entity_id`；
- 无法解析目标实体时返回 `400`；关联自身实体同样拒绝。

同步规则：

- 按 `rule` 树深度优先展平，`sort` 从 1 递增；同名字段报错。
- `title` → `label`；`options`/`props.options` → `options_json`；`props` → `props_json`；`validate` → `validate_json`（数组规则展平并保留全部键，支持 `required/min_length/max_length/pattern/min/max/format` 等；`message` 归一化为 `custom_tip/custom_tip_text`）。
- `validate.pattern` 在表单设计保存同步实体字段时即编译校验，非法正则返回 `400`；记录创建/更新时对非空标量值再次按白名单规则校验，非法配置不会静默忽略。
- 邮箱校验严格对齐参考 `FILTER_VALIDATE_EMAIL` 口径：要求合法域名（至少两级 label、label 首尾不得为连字符、无连续点）、合法 local 部分（含引号 local 与 IP 字面量规则），拒绝非 ASCII 字符、换行与多地址输入。
- 必填校验在记录创建与更新清空时均生效：缺省、空白字符串、空数组以及显式清空必填字段都会返回 `校验不通过：表单内容<标题>必填！`；非必填字段显式清空会写入对应列类型空值（字符串 `''`、数值/日期 `NULL`、多值空数组等）。
- 默认值来源（`props.defaultValueSource`，兼容 `props.default_source`）归一化写入实体字段 `default_source`：
  - `固定值`/`自定义`/`特定日期` → `fixed`；固定值依次读取 `props.customDefaultValue` → `props.default_value` → `props.defaultValue` → `rule.value`；
  - `当前用户`/`填单人` → `user`；`当前部门` → `dept`；`填单人部门` → `filler_dept`；
  - `填写当天` → `date`；`填写前一天` → `date_prev`；`填写后一天` → `date_next`；
  - `当天时间` → `time`；`填写当时`/`提单时间` → `datetime`；`无` → 空。
- 实体字段 `default_source` 与 `props_json` 随表单保存同步；`CreateRecord` 对缺省、`null`、空串或空数组字段按 `ComputeDefault` 计算默认值（多选人员/部门输出 ID 数组，日期/时间/日期时间输出可校验、可入库值），未显式指定来源的历史表单若携带固定值则按 `fixed` 兼容。
- `title`、`submitter`、`submitter_dept`、`submitter_post` 属于流程系统字段，保留在 `form_json` 中供字段权限/条件引用，不写入实体物理列。
- `self` 模式：新增字段写入 `ya_entity_field`，已发布实体立即加列；已有字段更新标题、校验、选项、属性、排序；删除字段将对应实体字段置为停用（`status=0`），不删除物理列。
- `reference` 模式：只允许引用实体中已有且启用的非系统字段，禁止新增字段、停用字段或修改字段类型，不新增物理列；表单中省略某个既有字段时不会停用该实体字段。
- 已有字段：更新标题、校验、选项、属性、排序；若类型变化，按实体列不可变规则拒绝。
- 历史数据没有 `form_json`：由实体启用字段合成 `{ rule: [...], options: {} }`。

## 五、`fill_json` 填单设置协议

完整结构（字段名与参考项目前端一致，服务端落库前归一化补齐默认值）：

```ts
type FillConfig = {
  personnel: {
    scope: 'all' | 'specific'
    scopeUserIds: number[]
    scopeDepartmentIds: number[]
    scopeAssigneeList: FillAssignee[]
    enableRelevant: boolean
    allowFreeSelectRelevant: boolean
    defaultRelevantUserIds: number[]
    defaultRelevantDepartmentIds: number[]
    defaultRelevantAssigneeList: FillAssignee[]
    detailView: 'disabled' | 'all' | 'specific'
    detailViewUserIds: number[]
    detailViewDepartmentIds: number[]
    detailViewAssigneeList: FillAssignee[]
    appDetailDownload: boolean
    appDetailDownloadScope: 'all' | 'specific'
    appDetailDownloadUserIds: number[]
    appDetailDownloadDepartmentIds: number[]
    appDetailDownloadAssigneeList: FillAssignee[]
    appDataReport: boolean
  }
  fillSettings: {
    effectiveTime: [string, string] | null
    fillTimeLimit: 'none' | 'day' | 'week' | 'month'
    totalCount: number
    perUserLimit: number
    dailyLimit: number
    dailyLimitUnit: string // 默认 day
    restrictions: {
      allowDraft: boolean
      allowAlbumUpload: boolean
      imageWatermark: boolean
      allowDeleteSubmitted: boolean
      allowAnonymous: boolean
    }
  }
  submitSettings: {
    redirectType: 'system' | 'url'
    systemPage: 'home' | 'todo' | 'submitted' | 'quickStart' | 'fillPage' | 'formDetail'
    redirectUrl: string
  }
  printSettings: {
    enableAppDetailPrint: boolean
  }
  remindSettings: {
    notifyRelevantOnSubmit: boolean
    notifyRelevantOnApproved: boolean
    notificationMethods: Array<'site' | 'wecom' | 'email'>
  }
  advancedSettings: {
    allowMentionToAddRelevant: boolean
    showReadRecords: boolean
    allowSubmitterClosePending: boolean
    allowSubmitterCopyForm: boolean
  }
}

type FillAssignee = { type: 1 | 2 | 4; targetId: number; name?: string }
```

默认值与参考 `defaultFillConfig` 一致：

- `personnel.scope='all'`，`enableRelevant=true`，`detailView='disabled'`，`appDetailDownload=false`，`appDetailDownloadScope='all'`，`appDataReport=false`。
- `fillSettings.effectiveTime=null`，`fillTimeLimit='none'`，`totalCount/perUserLimit/dailyLimit=0`，`dailyLimitUnit='day'`，`restrictions.allowDraft=true`、`allowAlbumUpload=true`、`imageWatermark=false`、`allowDeleteSubmitted=false`、`allowAnonymous=false`。
- `submitSettings={redirectType:'system', systemPage:'submitted', redirectUrl:''}`。
- `printSettings.enableAppDetailPrint=true`。
- `remindSettings.notifyRelevantOnSubmit=true`、`notifyRelevantOnApproved=true`、`notificationMethods=['site','wecom']`。
- `advancedSettings` 四项默认均为 `true`（`showReadRecords=false`）。

服务端校验：

- 枚举值必须在上述范围；`notificationMethods` 去重且仅允许 `site/wecom/email`，空数组合法。
- `scope='specific'` 时必须有用户或部门；`detailView='specific'` 时必须有用户或部门；`appDetailDownload&&appDetailDownloadScope='specific'` 时必须有用户或部门。
- `totalCount/perUserLimit/dailyLimit >= 0`；`redirectType='url'` 时 `redirectUrl` 必填。
- 兼容参考旧键 `appDetailView*` → `appDetailDownload*`，`allowMobileAlbum` → `allowAlbumUpload`。
- 运行时：`allowDraft=false` 时禁止新建草稿；`personnel.scope='specific'` 时发起人（或其部门）不在范围内返回 `403`。

## 六、`flow_json` 流程设计协议

```ts
type FlowJSONNode = {
  nodeId: string // 唯一，对应旧 node_key
  nodeType: 1 | 3 | 4 | 6 | 99 // 发起 / 条件 / 审批 / 抄送 / 结束
  nodeName: string
  nodeTo?: string[] // 出边目标 nodeId；为空时运行态按节点顺序回退
  nodeFrom?: string
  nodeWeight?: number
  nodeX?: number
  nodeY?: number
  nodeWidth?: number
  nodeHeight?: number
  nodeProperty?: Record<string, unknown> // 兼容历史 JSON 字符串，服务端会解码为对象
  nodeEndConfig?: Record<string, unknown>
  [key: string]: unknown
}
```

节点类型映射（参考 `NodeType` 枚举）：

- `1` 发起人（旧 `start`）
- `3` 条件（旧 `condition`）
- `4` 审批人（旧 `approval`）
- `6` 抄送人（旧 `cc`/copy）
- `99` 结束（旧 `end`）
- 兼容字符串旧值：`start/condition/approval/cc/end` 会规范化为对应数字。
- `2` 网关、`5/7` 并行节点本期不提供运行态并行引擎；如传入返回 `400`（前端请输出扁平的条件/审批节点）。
- 画布连线形状保存在 `nodeProperty.transitionLineShape`、`nodeProperty.defaultTransitionLineShape` 或条件组 `lineShape`，取值为 `curve | straight`，缺省为 `curve`；仅影响画布展示，不影响运行流转。
- 当前设计器不再提供新增抄送节点入口；历史 `nodeType=6` 数据仍按兼容口径读取与运行。

### 1. 审批节点 `nodeProperty`

```ts
type ApprovalNodeProperty = {
  handlerType?: 1 | 2 | 3 | 4 | 6 // 1 提单人 / 2 部门负责人 / 3 自由选择 / 4 指定人员或角色 / 6 表单人员控件
  assigneeList?: FillAssignee[] // handlerType=4（及兼容 3）时使用；type: 1 用户 / 2 角色 / 4 部门
  handlerTagRoleList?: FillAssignee[] // 参考旧键，作为 assigneeList 的兼容别名
  fieldPrems?: FieldPermission[] // 标准字段权限，禁止布尔化
  enableCountersign?: boolean // 会签：同节点多人全部通过
  timeoutHours?: number // 超时小时数；兼容旧 settings_json.timeout_hours
  allowReject?: boolean // 默认 true；兼容旧 settings_json.allow_reject
  timeoutReminder?: boolean
  timeoutReminders?: unknown[]
  timeoutHandling?: boolean
  timeoutHandlingConfig?: Record<string, unknown>
  approveOperation?: Record<string, unknown>
  copyerAssigneeList?: FillAssignee[]
  copyerConditionConfig?: Record<string, unknown>
  [key: string]: unknown
}

type FieldPermission = {
  fieldId: string
  fieldName?: string
  perm: 'E' | 'R' | 'H' // E 可编辑 / R 只读 / H 隐藏
  allowCreate?: boolean // formLink 字段的“可新增”
}
```

审批人策略到运行态的映射：

| handlerType | 运行态 approver_type | 说明 |
| --- | --- | --- |
| 1 提单人 | `initiator` | 解析为流程发起人 |
| 2 部门负责人 | `initiator_dept_leader` 或 `dept_leader` | `deptSourceType=1`（默认）取发起人部门；`=2` 取 `customDepts`/`deptList` 或 `assigneeList` 中 `type=4` 的指定部门；`=3` 取 `formDeptFieldId` 指定的表单部门字段，字段为空时回退发起人部门；`=4` 当前回退为发起人部门负责人 |
| 3 自由选择 | 有 `assigneeList` 时按用户处理 | 无具体人员时草稿可保存，发布校验不通过 |
| 4 指定人员/角色/部门 | `user` / `role` / `dept_leader` | `assigneeList` 每项按 `type`（1 用户 / 2 角色 / 4 部门负责人）解析并去重；兼容 `handlerTagRoleList` |
| 6 表单人员控件 | 运行态按记录值解析 | `formMemberFieldIds` 保存于 `nodeProperty`，发布校验要求至少选择一个 `member` 控件；记录值支持 ID、ID 数组、`{id/targetId/value}` 对象及嵌套 JSON 字符串，过滤 `type=4` 部门项 |

`handlerType=2` 的 `deptSourceType=2/3` 还需在发布前通过配置校验（指定部门或表单部门字段必填且字段类型必须为 `department`）；审批人运行态解析不到时返回 `409`。

`fieldPrems` 校验：

- 每项必须有 `fieldId` 且 `perm` 只能是 `E/R/H`（兼容旧 `hidden/editable` 自动换算为 `H/R/E`，缺省节点：发起 `E`、其它 `R`）。
- 字段必须存在于 `form_json.rule`（含 `children`）；不存在返回 `400`。
- 输出时补齐 `perm`、`hidden`、`editable`，保留 `allowCreate`。
- 运行态执行：节点配置了非空 `fieldPrems` 时，审批提交的 `fields` 只允许修改 `perm='E'` 字段；修改 `R/H` 字段返回 `403`。旧节点未配置 `fieldPrems` 时保持历史放行。

### 2. 条件节点 `nodeProperty`

推荐结构：

```ts
type ConditionNodeProperty = {
  groupRelation?: boolean // 兼容字段
  defaultTransitionNodeId?: string // 默认（else）分支目标
  groupConditions?: Array<{
    groupId: string
    groupName?: string
    condRelation?: boolean // true=组内 AND，false=组内 OR，默认 true
    weight?: number // 非负整数，越小优先级越高；相同按数组顺序
    targetNodeId: string
    conditionList: Array<{
      field: string
      op: 'eq' | 'neq' | 'gt' | 'gte' | 'lt' | 'lte' | 'contains' | 'not_contains' | 'in' | 'empty' | 'not_empty'
      value?: unknown
    }>
  }>
}
```

- 兼容参考旧键：`conditionList[]` 中 `key/columnDbName` → `field`，`optType`（`= != > >= < <= 包含 不包含 属于 为空 不为空`）→ `op`，`zdy1` → `value`。
- 运行态：按 `weight asc`、再按数组顺序匹配条件组，首个命中组走 `targetNodeId`；均不命中时依次回退 `defaultTransitionNodeId` → 旧 `settings_json.else_node_key` → 排序下一节点（不再错误取 `nodeTo` 第一项）。旧版无 `groupConditions` 时仍按 `condition_json` 的 `next_node_key` / `else_node_key` 兼容执行。
- 条件字段必须是 `form_json` 字段或系统字段 `submitter` / `submitter_dept` / `submitter_post`；运算符非法或缺少必填目标返回 `400`。
- 发布校验要求条件节点至少有一个条件组、每组至少一条条件且配置 `targetNodeId`，并配置 `defaultTransitionNodeId`；缺失时返回结构化校验错误。

### 3. 发起/抄送/结束节点

- 发起节点：`nodeProperty.fieldPrems` 控制填单字段权限，`allowWithdrawOneNode` / `allowWithdrawMultipleNodes` / `allowPromoterUrge` 等参考属性原样保存。
- 抄送节点：`nodeProperty.assigneeList` 或 `copyerAssigneeList` 解析抄送人；发布时至少配置一个抄送对象。
- 结束节点：`nodeType=99`；缺失时服务端自动补一个 `{ nodeId: 'end', nodeType: 99, nodeName: '结束' }` 节点，保证运行态可办结。

## 七、兼容与运行语义

- `flow_json` 与 `ya_flow_node` 双向同步：
  - `PUT /design`：以 `flow_json` 为设计主来源，归一化后推导运行节点并做规范化内容比较；内容有变化时按 `flow_json` 重建 `ya_flow_node`（事务）并写字段级审计；内容未变化时保持现有节点 ID 与版本不变；每次保存刷新 `update_uid` / `update_time`。`fieldPrems`（E/R/H）、条件分支、审批人类型、节点位置/显示名与 edge/transition 配置原样保留。
  - `PUT /nodes`：节点业务内容规范化后完全一致则直接返回现有节点与旧 `flow_json`（保留 `nodeDisplayName/nodeX/nodeY` 等画布元数据），不增版本、节点 ID 不变；仅节点实际变化时替换运行节点、合成 `flow_json` 回写定义并记录 `nodes` / `flow_json` 审计、生成版本；已发布返回 `409`。合成 `flow_json` 时按 `nodeId` 合并旧 `flow_json` 的节点级画布设计态字段，不得因节点改名或业务配置变化丢失 `nodeDisplayName/nodeX/nodeY/nodeFrom` 等元数据。
  - `PUT /nodes` 的重复字段采用基于旧节点基线的三方协调（禁止固定单侧永远优先）：
    - 审批设置：`settings_json.allow_reject` ↔ `node_property_json.allowReject/allow_reject`，`settings_json.timeout_hours` ↔ `node_property_json.timeoutHours/timeout_hours`。
    - 审批人：`approver_type/approver_ids_json` ↔ `node_property_json.handlerType/deptSourceType/customDepts/assigneeList/handlerTagRoleList/formDeptFieldId/formMemberFieldIds`；抄送节点同时同步 `assigneeList/copyerAssigneeList`；动态表单审批（`handlerType=6`）与表单部门来源（`deptSourceType=3/4`）在未变化时保持原有细粒度配置。
    - 条件与流转：`settings_json.next_node_key/else_node_key` ↔ `edge_json.nodeTo` ↔ `node_property_json.groupConditions[].targetNodeId/defaultTransitionNodeId`；`condition_json` ↔ `groupConditions[].conditionList[0]`；协调时保留多分支条件组、权重、`lineShape/defaultTransitionLineShape`、`fieldPrems` 与 `nodeEdgeTypes/nodeEdgeConfigs/nodeEndConfig/nodeFrom`。
    - 协调规则：仅一侧相对旧值变化时，该变化侧胜出并回写另一侧；两侧均未变则保留旧值；两侧都变化且规范化取值一致则取该一致值；两侧都变化且不一致返回业务码 `400`（`ErrNodeConfigConflict`），整次事务回滚、不落库、不增版本。
  - 发布：复用与 `/nodes` 相同的节点规范化与协调口径；`flow_json` 推导的运行节点与现有 `ya_flow_node` 业务内容规范化一致时复用现有节点（不删除重建、节点 ID 不变），仅实际变化时替换；发布后 `allow_reject/timeout_hours/审批人/条件/边/字段权限` 等配置不得回退到旧值；发布状态与定义版本递增逻辑不变。
  - 历史流程：`flow_json` 为空时按 `ya_flow_node` 合成；`form_json` 为空时按实体字段合成；`fill_json` 为空时返回完整默认配置。
- 节点表新增元数据列 `node_type_num`、`node_property_json`、`edge_json`，用于完整保留参考节点属性；旧字段继续保持可运行。
- 普通单 `type=1` 不要求流程节点：允许 `flow_json=[]` 且不生成 `ya_flow_node`；发布跳过流程节点校验；提交（非草稿创建或提交草稿）直接办结（`status=2`、`current_node_key=end`、写 `finish_time`，不生成审批任务，写 `submit`/`approve` 回写）。若显式传入非空 `flow_json`，仅作为元数据保留。
- 发布严格校验：唯一开始节点、至少一个审批节点、至少一个结束节点、审批人配置（handlerType 1/2/3/4/6 与指定部门/表单字段）、抄送对象、条件组与默认分支、字段权限/条件字段引用、`nodeTo` 目标存在、从开始节点可达、无环；失败返回 `FlowValidationError`，HTTP 200 + 业务码 `400`，`data` 为 `{ error_type, error_nodes: [{ node_id, node_name, node_type }] }`（无错误节点时 `error_nodes=[]`）。`error_type` 取值：`duplicate_node`、`node_type_invalid`、`invalid_edge`、`field_permission`、`condition_config`、`approval_config`、`unreachable`、`cycle`。
- 实例快照：新建实例（草稿或直接提交）时固化 `form_snapshot_json`、`fill_snapshot_json`、`flow_snapshot_json`、`nodes_snapshot_json`；提交/审批/驳回/重提/条件分支/审批人解析/字段权限均读取实例快照节点与配置，后续修改流程设计不影响已发起实例（新实例使用新设计）。历史实例无快照时回落实时流程设计与节点，保持兼容。
- 流程发布/下架、实例创建/审批/驳回/重提/撤回/关闭、超时提醒、回写对账逻辑保持原语义，不回退。

## 八、错误码

- `400`：参数/结构/字段引用/条件/填单设置校验失败，字段类型不支持等。
- `403`：无管理权限、字段只读/隐藏被修改、发起人不在填单范围。
- `404`：流程定义/实例/任务/实体/字段不存在。
- `409`：已发布不可改设计、状态冲突、实体列不可变、审批人无法解析等。
- 保存/发布流程时的结构化校验错误统一在 `data` 返回 `error_type` 与 `error_nodes`。

## 九、流程片段模板

管理端资源 `/api/v1/admin/flows/templates` 沿用流程管理入口授权。个人模板仅创建者可见。授权角色中的其他管理者可查看和复制启用版本，不能修改原模板。停用后只对创建者可见。

- `GET /` 返回可见目录；`GET /:id?revision=N` 返回目录、实际版本号降序列表 `revisions` 及 `version.definition_json`，省略版本号读取最新版。历史版本按当前授权检查。
- `POST /` 创建，传入 `name`、`kind`、`role_ids_json`、`definition_json`。类型为 `fields/layout/nodes/branch`，角色数组为空表示个人。片段只包含 `items`，字段组或布局项保存字段定义、规则、公式及可选布局节点，流程片段保存画布节点。不携带业务样例、实例值或记录。
- `PUT /:id` 提交完整设计及当前 `revision` 和 `disabled`。锁定后比对版本，过期返回业务码 409。修订或停用追加新版本，历史版本不可变。
- `POST /:id/copy` 传入 `name` 和 `revision`，生成独立个人模板。插入时生成新标识并重映射片段内部引用，未绑定的外部字段、人员、部门、角色阻止插入。插入结果按普通设计检查、保存和发布，不跟随后续模板修订。
- 插入是设计器的本地编辑操作。设计器读取指定版本后，在尚未提交的画布内重建标识、收集外部绑定、连接原后继。字段组中的字段定义属于内部声明，公式及条件引用的组外字段才需要重新选择。保存和发布仍通过流程设计接口校验实际设计。模板复制接口仅创建目录副本，不写流程。节点支持数字 `nodeType`，省略 `nodeTo` 的节点作为出口。画布以各节点出线及条件目标为完整边集合，`nodeFrom` 仅表示首个前驱。
