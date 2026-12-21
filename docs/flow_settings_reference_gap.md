# 流程设置参考差异核对（Gap Audit）

> 核对日期：2026-12-16
> 核对范围：参考项目 `modelorg_oa_web` / `modelorg_oa_api`、当前前端 `modelorg_web`、当前后端 `modelorg_api`。
> 配套目标契约：`docs/flow_settings_contract.md`（前后端实现与验收以该契约为准，本文件补充参考字段级口径、内部不一致风险与架构映射）。
> 快照说明：本文件记录 2026-12-16 18:30 左右的实现基线。当时 `internal/database/migrations/010_flow_settings.sql` 与 `internal/model/flow.go` 已补充设计态字段，但 DTO、Service、Handler、路由、运行态和前端 `/flows/:id` 仍主要是旧实现；如同一仓库正在并发开发，以最终契约实现为准，并用本文第 6、8 节做验收对照。

## 1. 结论摘要

1. 参考项目的“流程设置”不是节点列表编辑器，而是与参考项目一致的三步式设计器：**表单设计 → 填单设置 → 流程设定**，顶部统一保存 `form_json`、`fill_json`、`flow_json`。
2. 参考协议是三份独立的设计态元数据：
   - `form_json`：表单控件树与表单样式/属性；
   - `fill_json`：人员权限、填写限制、提交后跳转、打印、提醒、高级设置；
   - `flow_json`：节点数组、连线、节点 `nodeProperty`、字段权限 `fieldPrems`、条件组、结束配置。
3. 参考后端不在 `ya_flow` 直接存三份 JSON，而是把 `form_json` 拆到 `ya_flow_form` / `ya_flow_form_field`，把 `flow_json` 拆到 `ya_flow_node`，`fill_json` 原样落库；运行时再把分表拼回设计态 JSON，并在发起实例时固化快照。
4. 当前项目的业务表单数据已经落实体物理表（`ya_entity_field` + `ya_<entity>_data`），**不能照搬参考的 `ya_flow_form_field` 作为第二套业务数据源**；应把 `form_json` 作为设计文档，事务性同步实体字段元数据与物理列。
5. 当前基线（本次核对时）与目标的差距不是补几个字段，而是四层同时缺失：API DTO/路由、事务保存与校验、运行态字段权限/条件/快照、前端三步式页面与画布/表单/填单设计器。
6. 参考项目本身存在多处设计态字段与后端运行态映射不一致，重做时不能机械抄字段。最典型的是：`allowAlbumUpload` ↔ `allowMobileAlbum`、`effectiveTime/totalCount/perUserLimit` ↔ `validStartTime/formTotalCount/maxSubmitPerUser`、`enableAppDetailPrint` ↔ `print.enabled`、`notifyRelevantOnSubmit` 实际不生效、条件 `between` 未映射到运行态。
7. 新实现必须保留现有动态实体、流程实例、审批回写、超时提醒、菜单/角色/审计能力，不允许为了对齐参考页面破坏已有流程运行链路。
8. P0 验收目标：三步式 `/flows/:id`、三份 JSON 设计保存/回显、字段权限 E/R/H 双端校验、填单设置六区完整回显与最小运行态、审批处理人策略、多条件组与默认分支、实例快照隔离、历史流程兼容。

## 2. 三步式入口与保存回显

### 2.1 参考页面结构

参考文件：`modelorg_oa_web/src/views/flow/process-design.vue`、`ProcessDesignerHeader.vue`、`ProcessSettingDialog.vue`。

- 顶部固定三步，步骤索引 `0/1/2`：
  - `表单设计`
  - `填单设置`
  - `流程设定`
- 顶部左侧：
  - 流程标题编辑器；
  - 基础设置弹窗入口。
- 顶部右侧：
  - `取消`
  - `保存`
  - `保存并退出`
- 面板使用 `v-show` 保持已挂载；填单设置、流程设计按需懒挂载，避免首次进入加载全部重型设计器。
- 普通单 `type=1` 不显示流程设计器，提示“审批单才支持设置流程”；审批单 `type=2` 显示流程设定。
- 进入流程设定前会先同步表单字段到工作流，确保条件/字段权限使用最新字段列表。

### 2.2 统一保存与错误回显

保存请求：

```json
{
  "id": 1,
  "name": "流程名称",
  "form_json": { "rule": [], "options": {} },
  "fill_json": {},
  "flow_json": []
}
```

保存前顺序：

1. 校验表单设计器 `validateForm()`；
2. 校验流程设计器 `validateFlow()`（普通单跳过）；
3. 归一化 `fill_json`，并做前拦截校验（如应用端明细下载选择“特定成员”时必须选择人员/部门）；
4. 调设计保存接口；
5. 保存失败且返回 `data.error_nodes` 时，自动切到流程设定步骤并高亮对应节点；
6. 保存成功后同步流程标题/基础信息；`保存并退出` 退出设计页。

参考保存接口：

- 详情：`GET /admin/flow.Flow/designInfo`
- 保存设计：`POST /admin/flow.Flow/editDesign`
- 基础信息：`add` / `edit` / `baseInfo`

### 2.3 基础设置弹窗

参考字段：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `type` | `1 | 2` | 1 普通单，2 审批单；必填 |
| `icon` | string | 流程图标 |
| `bg_color` | string | 流程背景色 |
| `name` | string | 流程名称；必填 |
| `group_id` | number | 流程分组；参考项目必填 |
| `desc` | string | 流程描述 |

当前项目契约使用 `description`，并兼容 `desc`；`group_id=0` 表示未分组（当前项目暂未落地独立分组表，重做时可先以 `0` 为默认分组）。

### 2.4 当前基线差距

- 当前 `/flows/:id`（`modelorg_web/src/pages/Flow/Design.tsx`）是单页节点链 + inspector（`节点配置 / 基本信息 / 绑定表单`），没有三步式入口。
- 当前顶部只有“保存节点 / 发布流程 / 发起流程 / 下架”，没有统一“保存 / 保存并退出”。
- 当前没有基础设置弹窗，也没有 `group_id / type / bg_color` 编辑入口。
- 当前 `FlowDesign` 保存节点走 `PUT /flow/definitions/:id/nodes`，没有 `form_json / fill_json / flow_json` 统一保存。
- 当前没有 `data.error_nodes` 错误高亮链路。

## 3. `form_json` 字段级协议

### 3.1 根结构

```ts
type FormJSON = {
  rule: Array<Record<string, unknown>>
  options: {
    form?: {
      labelWidth?: number
      labelPosition?: string
    }
    formTitleStyle?: Record<string, unknown>
    fieldTitleStyle?: Record<string, unknown>
    formTitle?: unknown
    formTitleAdvanced?: { segments?: unknown[] }
    description?: string
    submitValidations?: unknown[]
    richTextHtml?: string
    attachments?: unknown[]
    attachmentFileIds?: unknown[]
    [key: string]: unknown
  }
}
```

参考查看与规范化：

- `modelorg_oa_web/src/types/process.ts`：`ProcessFormJson`
- `modelorg_oa_web/src/utils/process/formJson.js`：`normalizeFormJson` 兼容对象及最多两层 JSON 字符串，缺失 `rule/options` 时回落空结构
- `modelorg_oa_web/src/views/flow/components/form-designer.vue`
- `modelorg_oa_web/src/utils/process/formFieldBridge.ts`

### 3.2 字段节点结构

```ts
{
  field: string          // 稳定字段标识，小写字母开头，仅小写字母/数字/下划线，2-64 位
  type: string           // 控件类型或 form-create 渲染类型
  title: string          // 字段标题
  validate?: Array<Record<string, unknown>> | Record<string, unknown>
  value?: unknown        // 默认值
  props?: Record<string, unknown> // 包含 formFieldType、校验/布局/联动配置等
  options?: Array<{ label: string; value: unknown }> | unknown[]
  children?: Array<Record<string, unknown>> // 子表单/容器子节点
  [key: string]: unknown
}
```

关键口径：

- `field` 才是稳定字段标识；禁止用数组下标、显示标题或数据库自增 ID 代替。
- 真实控件类型优先取 `props.formFieldType`，其次取外层 `type`；`formFieldBridge` 读取条件/字段权限时按此规则。
- 布局节点 `fcRow`、`col`、`elCard`、`div` 不是业务字段，不应进入字段权限/条件字段列表；但可递归遍历其 `children`。
- `dataSource` 若数据源指向部门列表，可被 `formFieldBridge.isDepartmentFormField()` 识别为部门字段，用于部门负责人/条件配置。
- `formLink` 关联表单以 `props.formLinkConfig` 为权威，参考 `FlowFormService.isFormLinkNode` / `normalizeFormLinkNode` 会统一 `type=formLink`。

### 3.3 设计器控件清单

参考 `form-designer.vue` 当前约 30 个控件，分为两组：

- 普通控件：`input`、`textarea`、`radio`、`checkbox`、`imageRadio`、`imageCheckbox`、`select`、`cascader`、`number`、`email`、`phone`、`telephone`、`location`、`region`、`date`、`time`、`datetime`、`datetimerange`、`rate`、`scan`、`desc`、`upload`、`stat`、`calculate`、`divider`、`serial`、`signature`、`subform`。
- 关联/组织控件：`dataSource`、`electronicSignature`、`formLink`、`department`、`member`。
- 参考还定义了但当前隐藏/注释的控件：`qrcode`、`crm`、`cost`，不作为 P0 范围。

### 3.4 右侧三 Tab 与属性配置

右侧 Tab：

1. `字段属性`
2. `表单样式`
3. `表单属性`

参考 `PROPERTY_CONFIG` 按字段类型控制可见属性，主要能力：

- 基础：`title`、`help`、默认值、上次值回填 `loadLastValue`；
- 校验：`required`、`readonly`、`unique`、`idCard`、`length`、`numberRange`、`checkRange`、`maxCheckRange`、`phoneValidate`、`dateRange`、`customValidateMessage`；
- 逻辑：`logic`（显示逻辑）、`advancedFunction`（高级函数）、`dataLink`（数据联动）；
- 选项：`options`、图片选项、`layout`、`optionsCascaderHint`；
- 数值/日期/评比：`numberFormat`、`regionFormat`、`rateMax`；
- 子表单：`subformLayout`、`subformMaxRows`；
- 流水号：`serialRule`；
- 手写签名：`signatureSettings`；
- 关联表单：`formLinkSettings`（底层 `props.formLinkConfig`）；
- 数据源：`dataSourceType`、`dataSource`；
- 组织：`departmentDisplay`、`fixedDataSource`。

表单样式配置：

- 表单标题：字体、字号、加粗、颜色、对齐；
- 字段标题：字体、字号、加粗、颜色、间距；
- 布局：`options.form.labelWidth`、`options.form.labelPosition`。

表单属性：

- 描述 `options.description`；
- 多条提交校验公式 `options.submitValidations`；
- 富文本说明、附件等 `options` 扩展字段。

### 3.5 设计态校验与引用联动

参考 `formDesigner.validateForm` 重点检查：

- 高级函数循环引用；
- 数据联动配置完整性；
- `formLink` 是否选择关联表单、展示字段；
- 部门/成员字段标题等必填项。

字段删除、复制、重排、改类型时，参考项目会联动维护：

- 显示逻辑引用；
- 高级函数/公式引用；
- 条件分支引用（`conditionGroupModel.syncGroupConditionOptionSnapshots`）；
- `formLink` 展示字段/子字段引用（`fieldPermissionSync`）；
- 节点字段权限 `fieldPrems` 引用。

当前重做必须在保存时由后端再次校验字段引用，不能只依赖前端。

### 3.6 当前项目的实体化映射

当前项目已有 `ya_entity_field` 与实体物理表，重做时推荐：

- `form_json` 是流程设计态的表单文档权威；
- 保存设计时，事务内深度优先遍历 `form_json.rule`（含 `children`）：
  - 按 `field` 稳定匹配 `ya_entity_field`；
  - 新字段：`self` 模式在已发布实体上加列并写 `ya_entity_field`；`reference` 模式只允许映射既有字段，不随意改物理列；
  - 已有字段：同步 `title -> label`、`validate -> validate_json`、`options -> options_json`、`props -> props_json`、`sort`；
  - 类型/字段名变化：已发布实体按既有列签名不可变规则拒绝；
  - 删除字段：`status=0` 停用，不删除物理列，保留历史数据；
  - `formLink`、`electronicSignature` 等暂不直接映射为实体物理列的控件，作为流程表单元数据保留，发布时给出校验/提示；
- 历史流程无 `form_json` 时，由启用状态的 `ya_entity_field` 合成 `{ rule, options: {} }`；
- 发布时校验 `form_json` 字段引用与实体字段一致性，避免双源漂移。

当前基线中 `FormDesigner` 完全缺失：`modelorg_web/src/pages/Flow/Design.tsx` 只展示实体字段预览 `EntityPreview`，没有表单设计器。

## 4. `fill_json` 全字段矩阵

参考类型与默认值：`modelorg_oa_web/src/types/process.ts`。
参考界面：`modelorg_oa_web/src/views/flow/components/fill-designer.vue` 与 `fill/*`。

### 4.1 `personnel`（人员权限）

| 字段 | 类型 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `scope` | `'all' \| 'specific'` | `'all'` | 填单范围 |
| `scopeUserIds` | `number[]` | `[]` | 特定填单用户 ID |
| `scopeDepartmentIds` | `number[]` | `[]` | 特定填单部门 ID |
| `scopeAssigneeList` | `FillAssignee[]` | `[]` | 范围人员/标签/部门完整对象 |
| `enableRelevant` | `boolean` | `true` | 启用相关人 |
| `allowFreeSelectRelevant` | `boolean` | `false` | 填单人可自由选择相关人 |
| `defaultRelevantUserIds` | `number[]` | `[]` | 默认相关人用户 |
| `defaultRelevantDepartmentIds` | `number[]` | `[]` | 默认相关人部门 |
| `defaultRelevantAssigneeList` | `FillAssignee[]` | `[]` | 默认相关人完整对象 |
| `detailView` | `'disabled' \| 'all' \| 'specific'` | `'disabled'` | 明细查看权限 |
| `detailViewUserIds` | `number[]` | `[]` | 明细查看用户 |
| `detailViewDepartmentIds` | `number[]` | `[]` | 明细查看部门 |
| `detailViewAssigneeList` | `FillAssignee[]` | `[]` | 明细查看完整对象 |
| `appDetailDownload` | `boolean` | `false` | 应用端明细下载 |
| `appDetailDownloadScope` | `'all' \| 'specific'` | `'all'` | 下载范围 |
| `appDetailDownloadUserIds` | `number[]` | `[]` | 下载用户 |
| `appDetailDownloadDepartmentIds` | `number[]` | `[]` | 下载部门 |
| `appDetailDownloadAssigneeList` | `FillAssignee[]` | `[]` | 下载完整对象 |
| `appDataReport` | `boolean` | `false` | 应用端数据报表开关 |

`FillAssignee`：

```ts
type FillAssignee = {
  type: 1 | 2 | 4 // 1 成员 / 2 标签 / 4 部门
  targetId: number | string
  name: string
  avatarUrl?: string
  pathNames?: string[] // 部门路径等扩展
}
```

参考 `normalizeFillConfig` 兼容旧键：

- `appDetailView*` → `appDetailDownload*`；
- 当 `*UserIds/*DepartmentIds` 缺失时，由对应 `*AssigneeList` 按 `type=1/4` 展开；
- `notificationMethods` 缺失时回落默认值，非法值会被过滤。

### 4.2 `fillSettings`（填写设置）

```ts
{
  effectiveTime: [string, string] | null
  fillTimeLimit: 'none' | 'day' | 'week' | 'month'
  totalCount: number
  perUserLimit: number
  dailyLimit: number
  dailyLimitUnit: string
  restrictions: {
    allowDraft: boolean
    allowAlbumUpload: boolean
    imageWatermark: boolean
    allowDeleteSubmitted: boolean
    allowAnonymous: boolean
  }
}
```

默认：

```ts
{
  effectiveTime: null,
  fillTimeLimit: 'none',
  totalCount: 0,
  perUserLimit: 0,
  dailyLimit: 0,
  dailyLimitUnit: 'day',
  restrictions: {
    allowDraft: true,
    allowAlbumUpload: true,
    imageWatermark: false,
    allowDeleteSubmitted: false,
    allowAnonymous: false
  }
}
```

参考实际 UI（`FormFillSettings.vue`）只展示三项：允许保存草稿、允许手机相册上传、图片添加水印；其余字段存在于类型和默认值中。

### 4.3 `submitSettings`（数据提交）

```ts
{
  redirectType: 'system' | 'url'
  systemPage: 'home' | 'todo' | 'submitted' | 'quickStart' | 'fillPage' | 'formDetail'
  redirectUrl: string
}
```

默认：

```ts
{ redirectType: 'system', systemPage: 'submitted', redirectUrl: '' }
```

参考后端 `result_page.type` 支持 `system/custom/url`，默认 `system_page=my_submit`，并保留 `custom_page` 结构；前端类型/UI 当前只暴露系统页面和 URL。

### 4.4 `printSettings`（打印设置）

```ts
{ enableAppDetailPrint: boolean }
```

默认 `true`。参考 UI 有“应用端明细打印”开关和“自定义打印设置”抽屉（打印模板）。

参考后端兼容历史键：`enabled`、`custom_print/customPrint`、`template_id/templateId`、`printable_node_ids/printableNodeIds`、`hidden_field_keys/hiddenFieldKeys`。

### 4.5 `remindSettings`（提醒设置）

```ts
{
  notifyRelevantOnSubmit: boolean
  notifyRelevantOnApproved: boolean
  notificationMethods: Array<'site' | 'wecom' | 'email'>
}
```

默认：

```ts
{
  notifyRelevantOnSubmit: true,
  notifyRelevantOnApproved: true,
  notificationMethods: ['site', 'wecom']
}
```

### 4.6 `advancedSettings`（高级设置）

```ts
{
  allowMentionToAddRelevant: boolean
  showReadRecords: boolean
  allowSubmitterClosePending: boolean
  allowSubmitterCopyForm: boolean
}
```

默认：

```ts
{
  allowMentionToAddRelevant: true,
  showReadRecords: false,
  allowSubmitterClosePending: true,
  allowSubmitterCopyForm: true
}
```

### 4.7 参考项目内部不一致（重做时必须选权威口径）

| 序号 | 参考前端/设计态 | 参考后端/运行态 | 风险与建议 |
| --- | --- | --- | --- |
| 1 | `restrictions.allowAlbumUpload` | `FlowFillSettingsService` 映射 `allowMobileAlbum`；snake 键 `allow_mobile_album` | 字段名未对齐；当前项目以契约为准统一 `allowAlbumUpload`，并兼容 `allowMobileAlbum` 入参 |
| 2 | `effectiveTime`、`totalCount`、`perUserLimit`、`dailyLimit`、`dailyLimitUnit` | 后端读取 `validStartTime/validEndTime`、`formTotalCount`、`maxSubmitPerUser`、`periodSubmit` | 设计态字段未映射到运行态；当前项目应显式双向归一化 |
| 3 | UI 未暴露 `fillTimeLimit` 时间限制选择 | 后端支持 `none/day/week/month` | 前端补齐或 P0 明确只保留值；不能出现保存丢失 |
| 4 | 类型含 `allowDeleteSubmitted`、`allowAnonymous` | 运行态暂未见完整执行链路 | 可保存元数据，但验收不能声称已执行 |
| 5 | `printSettings.enableAppDetailPrint` | `mapPrintSettingsCamelCase` 只映射 `printSettings.enabled`；`FlowPrintValidate` 检查快照里的 `enableAppDetailPrint` | 内部不一致；当前项目统一用 `enableAppDetailPrint` 并映射到内部开关 |
| 6 | UI 有 `notifyRelevantOnSubmit`（填单时通知相关人） | 后端强制 `related_notify_on_fill=false`，只映射 `notifyRelevantOnApproved` | P0 以契约为准决定是否执行；若执行需补齐事件；否则 UI 标注不生效 |
| 7 | `submitSettings.systemPage='submitted'` | 后端默认 `result_page.system_page='my_submit'`，另有 `custom_page` | 需要映射表/别名，避免回显漂移 |
| 8 | `appDetailDownload*` | 兼容旧 `appDetailView*` | 当前项目按契约收口到 `appDetailDownload*`，旧键转换不丢 |
| 9 | `checkSubmitRules` 仅实际执行 `max_submit_per_user` | 总量、周期、有效时间未在该函数完整执行 | 当前项目 P0 至少落地 `allowDraft`、填单范围、每人上限；其余列为 P1 或明确状态 |

### 4.8 当前基线差距

- 当前后端 `FlowDefinition` 虽已新增 `fill_json` 字段，但 `FlowDefinitionDTO`、`CreateDefinitionInput`、`UpdateDefinitionInput`、`GetDefinitionDetail` 均未暴露/接收/返回 `fill_json`。
- 当前没有 `fill_json` 默认值归一化、枚举校验、引用校验。
- 当前 `CreateInstance` 不读取 `fill_json`：
  - 不拦截 `allowDraft=false` 的草稿创建；
  - 不校验 `personnel.scope`；
  - 不保存默认相关人；
  - 不处理提交后跳转/通知方式/高级设置。
- 当前前端没有填单设置页签与六项侧栏。

## 5. `flow_json` 节点与属性协议

### 5.1 节点数组结构

参考设计器 `flowDesign/index.vue` 的 `getData()` 输出扁平节点数组；结束节点不放在普通节点数组中，而是挂在终节点 `nodeEndConfig` 上，由后端转换时自动生成引擎结束节点。

典型持久化节点：

```json
{
  "nodeId": "uuid",
  "nodeName": "审批人",
  "nodeDisplayName": "部门负责人",
  "nodeType": 4,
  "nodeFrom": "上游节点ID",
  "nodeTo": ["下游节点ID"],
  "nodeX": 0,
  "nodeY": 0,
  "nodeWidth": 0,
  "nodeHeight": 0,
  "nodeWeight": 0,
  "nodeProperty": {},
  "nodeEdgeTypes": {},
  "nodeEdgeConfigs": {},
  "nodeEndConfig": {
    "nodeId": "end-id",
    "nodeX": 0,
    "nodeY": 0,
    "edgeConfig": {},
    "afterEvents": []
  }
}
```

关键字段：

- `nodeId`：稳定唯一 ID（参考设计器通常使用 UUID）；
- `nodeType`：数字类型，见下表；
- `nodeProperty`：节点业务配置对象；后端兼容 JSON 字符串并解码为对象；
- `nodeTo`：出边目标数组；`nodeFrom` 由上游回填；
- `nodeEdgeTypes` / `nodeEdgeConfigs`：每条出边的类型与路径锚点/坐标配置；
- `nodeEndConfig`：挂在终节点上，可携带 `edgeConfig` 与 `afterEvents`；
- `nodeDisplayName`：节点摘要/展示名，不等于 `nodeName`；
- `nodeWeight`：节点权重/默认分支标记等兼容用途，条件组权重在 `nodeProperty.groupConditions[].weight`。

### 5.2 节点类型与运行态支持边界

参考 `constant.js` 定义 1–7：

| nodeType | 含义 | 当前主设计器 palette | 参考后端运行态映射 |
| --- | --- | --- | --- |
| `1` | 发起人 | 提供 | `start` |
| `2` | 条件网关（legacy） | 不提供 | 未作为主设计器持久化类型 |
| `3` | 条件分支 | 提供（diamond） | `exclusive_gateway` |
| `4` | 审批人 | 提供 | `approval` |
| `5` | 并行审核网关（legacy） | 不提供 | 未完整支持 |
| `6` | 抄送人 | 当前 palette 不提供 | `frontendFlowJsonToWorkflow` 默认落入 `approval`，当前主设计器改为审批节点内抄送配置 |
| `7` | 并行审核人（legacy） | 不提供 | 未完整支持 |
| `99` | 结束（前端虚拟类型） | 提供 | 自动生成引擎 `end` 节点 |

当前项目契约进一步收口：

- 设计态支持 `1 / 3 / 4 / 6 / 99`；
- 兼容历史字符串 `start/condition/approval/cc/end`；
- `2 / 5 / 7` 本期不提供并行运行引擎，传入返回 `400`。

### 5.3 发起节点 `nodeType=1`

参考 `nodeUtils.js` + `promoterSettings.ts` + `promoterDrawer.vue`：

```ts
{
  allowWithdrawOneNode: true,
  allowWithdrawMultipleNodes: false,
  allowPromoterUrge: true,
  fieldPrems: [],
  allowArchivedSignature: false,
  requireHandwrittenSignature: false,
  documentSignatureFields: [],
  approveOperation: {}
}
```

- 发起节点处理人固定为提单人；
- 默认字段权限为 `E`（可编辑）；
- 运行态：发起人查看时使用发起节点可见性但强制只读；待办审批人使用当前审批节点权限；旁观者使用当前节点可见性并强制只读；无任何 `field_permissions` 时回落全量表单。

### 5.4 审批节点 `nodeType=4`

参考 `approverDrawer.vue` 默认 `nodeProperty` 覆盖 `nodePropertyFieldKeys`：

```ts
{
  nodeDesc: '',
  handlerType: 1,
  hierarchicalApproval: false,
  deptDivisionLeader: false,
  deptDirectLeader: false,
  deptPreviousDirectLeader: false,
  hierarchicalDirectLeader: false,
  hierarchicalPreviousDirectLeader: false,
  hierarchicalStartType: 1,
  hierarchicalCustomDepts: [],
  hierarchicalFormDeptFieldId: '',
  endApprovalDepts: [],
  endApprovalLevelCount: 0,
  endApprovalTargetLevel: 0,
  skipDepts: [],
  deptSourceType: 1,
  customDepts: [],
  formDeptFieldId: '',
  formMemberFieldIds: [],
  freeChoiceType: 1,
  freeChoiceNodeId: '',
  freeChoiceNodeName: '',
  handlerTagRoleList: [],
  conditionalAssignees: [],
  copyerConditionConfig: undefined,
  copyerAssigneeList: [],
  ccFlag: 0,
  enableApprovalComment: true,
  enableCountersign: false,
  requireHandwrittenSignature: false,
  allowArchivedSignature: false,
  documentSignatureFields: [],
  autoApprove: true,
  autoApproveType: 1,
  batchApprove: false,
  handleEmptyAssignee: false,
  allowPrevNodeAssign: false,
  defaultSelectAll: false,
  timeoutReminder: false,
  timeoutReminders: [],
  timeoutHandling: false,
  timeoutHandlingConfig: null,
  approvalBeforeEvent: '',
  approveOperation: defaultApproveOperation()
}
```

处理人 `handlerType`：

| handlerType | 含义 | 运行态映射/说明 |
| --- | --- | --- |
| `1` | 提单人 | `approver_type=initiator` |
| `2` | 部门负责人 | `deptSourceType` 决定来源；逐级审批见下 |
| `3` | 自由选择 | 运行态由上一节点/提单人/特定节点操作人选择 |
| `4` | 指定人员/标签角色 | `assigneeList` / `handlerTagRoleList` |
| `6` | 表单人员控件 | `formMemberFieldIds` 指定表单 `member` 字段 |

部门负责人配置：

- 普通模式 `deptSourceType`：
  - `1` 提单人当前部门（`deptDirectLeader` 可加直属领导）；
  - `2` 自定义部门 `customDepts`；
  - `3` 表单部门字段 `formDeptFieldId`；
  - `4` 上一节点处理人部门（`deptPreviousDirectLeader`）。
- 逐级审批 `hierarchicalApproval=true`：
  - 起点 `hierarchicalStartType`：`1` 提单人部门 / `2` 上一节点处理人部门 / `3` 自定义部门 / `4` 表单部门字段；
  - 可选 `hierarchicalDirectLeader`、`hierarchicalPreviousDirectLeader`；
  - 结束条件：`endApprovalDepts`、`endApprovalLevelCount`、`endApprovalTargetLevel`；
  - 跳过部门 `skipDepts`。
- 自由选择 `freeChoiceType`：
  - `1` 上一节点选择；
  - `2` 提单人节点选择；
  - `3` 特定节点选择（`freeChoiceNodeId` / `freeChoiceNodeName`）。
- 表单人员：`formMemberFieldIds` 仅接受顶层 `member` 控件，发布校验要求非空。

审批节点其他规则：

- 会签只认 `enableCountersign`，不认旧 `signType`；
- `autoApprove` + `autoApproveType`：`1` 上一节点审批过的成员自动审批；`2` 前面任一节点审批过的成员自动审批；
- `ccFlag`：`0` 到达节点抄送，`1` 审批后抄送；
- `copyerAssigneeList` 为固定抄送人；`copyerConditionConfig` 为条件抄送；
- `timeoutReminder/timeoutReminders` 超时提醒；
- `timeoutHandling/timeoutHandlingConfig` 超时处理；
- `approvalBeforeEvent`：`electronicSignature` 可用，旧 `signature` 选项当前禁用并由后端归一为空；
- `approveOperation` 见 5.5；
- `approveTriggerEvents` 结构透传；当前前端“审批后事件”按钮点击后提示“功能暂未开发”；
- `conditionalAssignees` 存在于默认对象/状态中，但当前 UI 触发入口不明确，不应作为 P0 承诺。

### 5.5 `approveOperation` 操作配置

参考 `utils/workflow/approveOperation.ts` 默认值：

```ts
{
  approve: {
    enabled: true,
    label: '审批',
    defaultComment: '同意。'
  },
  repulse: {
    enabled: true,
    label: '退审',
    defaultReturnToNode: { nodeId: 'previous', nodeName: '上一节点' },
    resubmitTargetNode: { nodeId: 'sequential', nodeName: '逐级审批' },
    defaultComment: '不同意。'
  },
  addSign: {
    enabled: false,
    label: '加签',
    defaultComment: '请协助处理。'
  },
  withdrawApproval: {
    enabled: false,
    label: '审批撤回',
    defaultComment: '撤回。'
  },
  endProcess: {
    enabled: false,
    label: '结束流程',
    defaultComment: '同意并结束流程。'
  },
  closeProcess: {
    enabled: false,
    label: '关闭流程',
    defaultComment: '不同意并关闭流程。'
  }
}
```

退审目标 `defaultReturnToNode.nodeId`：

- `previous` → 上一节点；
- `start` → 提单人节点；
- 具体上游节点 UUID → 指定节点。

重提目标 `resubmitTargetNode.nodeId`：

- `sequential` → 逐级审批；
- `current` → 直达本节点。

参考运行态映射：

- `reject_mode`: `back_to_previous` / `back_to_start` / `back_to_node`；
- `reject_to_node_key`: 回退指定节点 UUID；
- `resubmit_mode`: `step_by_step` / `direct_to_rejector`。

### 5.6 字段权限 `fieldPrems`

设计态标准结构：

```ts
type FieldPermission = {
  fieldId: string
  fieldName?: string
  perm: 'E' | 'R' | 'H' // E 可编辑 / R 只读 / H 隐藏
  hidden?: boolean
  editable?: boolean
  allowCreate?: boolean // 仅 formLink 普通单可新增
}
```

参考 `fieldPerm/index.vue`：

- 内部以 `hidden` + `editable` 两个布尔列驱动 UI；
- `perm` 由 `hidden/editable` 换算：`hidden→H`，`editable→E`，其余 `R`；
- 父字段隐藏/可编辑变更会向下级联到 `children`；
- 父字段根据子字段聚合状态（全隐藏才隐藏、任一可编辑则可编辑）；
- `formLink` 显示“可新增”开关，但关联审批单时禁用；
- 发起节点默认权限 `E`，其他节点默认 `R`。

参考后端 `mapFieldPermissions` 归一为：

```json
{
  "field_key": "字段 field",
  "permission": "editable | readonly | hidden",
  "editable": true,
  "visible": true,
  "allow_create": false
}
```

运行态：

- `applyFieldPermissionsToFormJson` 将隐藏字段从展示规则移除；
- 可见字段保留，只读/可编辑由返回的 `field_permissions` 控制；
- 审批更新字段时按 `editableFieldKeyMap` 限制可写字段；修改只读/隐藏字段应返回 `403`；
- 旧节点未配置字段权限时保持历史放行。

当前项目契约要求 `fieldPrems` 必须是 `E/R/H`，不允许简化为布尔值；保存时校验 `fieldId` 必须存在于 `form_json.rule`（含 `children`）。

### 5.7 条件节点 `nodeType=3`

参考设计态结构：

```json
{
  "groupRelation": false,
  "defaultTransitionNodeId": "target-default",
  "defaultTransitionNodeName": "默认审批",
  "groupConditions": [
    {
      "groupId": "group-1",
      "groupName": "条件组1",
      "weight": 1,
      "condRelation": true,
      "conditionList": [
        {
          "id": "condition-1",
          "key": "amount",
          "label": "金额",
          "type": "number",
          "optType": ">",
          "zdy1": 100,
          "zdy2": null,
          "columnDbName": "amount",
          "columnDbType": "Int",
          "fixedDownBoxValue": "[]"
        }
      ],
      "targetNodeId": "target-node-id",
      "targetNodeName": "高额审批"
    }
  ]
}
```

条件组语义：

- `groupRelation`：组间关系，参考前端按布尔表示且/或；
- `condRelation`：组内关系，`true` 为且，`false` 为或；
- `weight`：非负整数，默认 `1`；仅相同条件签名多分支同时命中时按权重最小优先；
- `isDefault=1`：旧版默认分支，不允许配置条件；新版用 `defaultTransitionNodeId`；
- 每个条件组必须至少有一个有效条件并选择流转目标（默认分支除外）。

系统固定条件字段（`conditionFieldBridge.js`）：

| key | 标签 | 类型 | 默认运算符 |
| --- | --- | --- | --- |
| `submitter` | 提单人 | `member` | `contains` |
| `submitter_dept` | 提单人部门 | `department` | `=` |
| `submitter_post` | 职位 | `post` | `=` |

设计器运算符：

- 数值：`=`、`>`、`<`、`<=`、`>=`、`between`；
- 等值：`=`、`!=`；
- 包含：`contains`；
- 成员/多选：`contains`；
- 部门：`=`、`contains`；
- 职位：`=`、`!=`、`contains`。

人员/部门/职位条件值使用 `selectedItems`：

```ts
{ type: 1 | 3 | 4, targetId: number | string, name: string, pathNames?: string[] }
```

同时将 `targetId` 数组写入 `zdy1`。

参考后端运行时：

- 运算符归一：`eq`、`neq`、`gt`、`gte`、`lt`、`lte`、`contains`、`not_contains`、`in`、`empty`、`not_empty`；
- `condition_logic`：`all` / `any`；
- 条件边顺序：按设计顺序取首条命中；相同条件签名时按 `weight` 最小；
- 默认分支无条件兜底；
- 部门 `contains` 按部门及其祖先路径匹配；
- checkbox `contains` 使用“实际选中集合是允许集合子集”的语义；
- 条件字段不存在、运算符非法、默认目标不存在、不可达、成环均校验失败。

**已知风险**：参考前端支持 `between` + `zdy2`，但 `FlowWorkflowNormalizeService.mapCondition()` 不识别 `between`，非法运算符默认落成 `eq`，且只读取 `zdy1`。当前项目重做时必须在契约层明确：

- P0 可只支持 `eq/neq/gt/gte/lt/lte/contains/not_contains/in/empty/not_empty` 并禁止 `between` UI 输出；
- 若 P0 支持 `between`，后端必须新增对应运算符与 `zdy2/upper` 映射，不能静默退化为 `eq`。

### 5.8 抄送节点与条件抄送

参考 `NodeUtils.createCopyNode` / `copyerDrawer.vue`：

```ts
{
  assigneeType: 1,
  ccFlag: 0, // 0 到达节点抄送 / 1 审批后抄送
  fieldPrems: [],
  assigneeList: []
}
```

当前主设计器不提供独立抄送节点 palette，抄送能力主要放在审批节点 `nodeProperty`：

```ts
copyerConditionConfig: {
  groupRelation: boolean,
  groupConditions: Array<{
    groupId: string,
    groupName?: string,
    weight: number,
    condRelation: boolean,
    conditionList: Array<Record<string, unknown>>,
    assigneeList: FillAssignee[],
    ccFlag: 0 | 1
  }>,
  defaultAssigneeList: FillAssignee[],
  defaultCcFlag: 0 | 1
}
```

当前项目契约要求 `nodeType=6` 也能保存/运行固定抄送人；条件抄送可放 P1，但如果保存 `copyerConditionConfig`，需要至少保留结构并在运行态解析。

### 5.9 结束节点与审批后事件

- 设计态结束节点为 `nodeType=99`，通常不放在普通节点数组，而是通过终节点 `nodeEndConfig` 指向该结束节点；
- 参考后端转换时若未提供结束节点，会自动生成 `end_auto`（冲突时递增）；
- `nodeEndConfig.afterEvents` 支持：
  - `relationCreate`：关联新增；
  - `relationUpdate`：关联更新，含 `updateOperations: ['statusUpdate', 'fieldUpdate']`；
- 参考后端 `normalizeRelationEvents` 保留结构；运行时字段/状态更新已有部分支持，条件事件首期仅保留结构；
- 审批节点 `approveTriggerEvents` 结构透传，前端按钮目前提示“功能暂未开发”。

### 5.10 当前基线差距

- `internal/service/workflow/nodes.go` 仅支持字符串节点类型 `start/approval/cc/condition/end`；
- 审批人类型仅 `user/role/dept_leader/initiator_dept_leader`，缺少 `initiator`、自由选择、表单人员、部门来源细分、逐级审批；
- 条件仅支持单条件 `field/op/value`，运算符仅 `eq/ne/gt/gte/lt/lte/in/contains`；无条件组、组内/组间逻辑、默认分支、`nodeTo` 边、系统字段；
- 字段权限 `fieldPrems`、会签、超时处理、自动审批、批量审批、条件抄送、结束事件均未接入 DTO 与运行态；
- `FlowNode` 模型虽新增 `node_type_num / node_property_json / edge_json`，但 `FlowNodeDTO`、`nodeDTOFromModel`、`nodeModelFromDTO` 未读写这些列；
- 运行推进按 `sort` 顺序寻找下一节点（`PlanAfterNode`），不是按 `nodeTo` 图或条件目标；
- 当前前端节点链无画布、无连线、无节点属性抽屉，只有基础表单字段与单条件编辑。

## 6. 参考后端拆装、校验与运行时

### 6.1 参考表结构

- `ya_flow`：基础字段、`type`、`status`、`fill_json`、`form_id`、`version_no`；不直接存 `form_json`/`flow_json` 列；
- `ya_flow_form`：`options_json`；
- `ya_flow_form_field`：`field`、`type`、`title`、`validate_json`、`value`、`props_json`、`parent_id`、`flow_id`、`related_flow_id`、`sort`；
- `ya_flow_node`：`node_key`、`node_type`、`node_name`、`node_display_name`、`node_from`、`node_x/node_y/node_width/node_height`、`node_weight`、`sort`、`property_json`、`edge_json`、`extra_json`。

### 6.2 保存与回显

`FlowService::designInfo`：

- 返回 `form_json` / `fill_json` / `flow_json`，与 `editDesign` 同构，带 `version_no`；
- `fill_json` 库中原样（前端驼峰）；
- `form_json` 从 `ya_flow_form` / `ya_flow_form_field` 组装；
- `flow_json` 从 `ya_flow_node` 组装，并按节点图 BFS 排序（同层按 `nodeY`、`nodeX`）。

`FlowService::editDesign` 事务：

1. 锁定流程；
2. 保护附件；
3. 比较旧设计并必要时建版本快照；
4. `form_json` 拆到 `ya_flow_form` / `ya_flow_form_field`；
5. `flow_json` 拆到 `ya_flow_node`；
6. `fill_json` 原样写入 `ya_flow.fill_json`；
7. 保存设计版本号。

参考 `FlowNodeService.buildFlowJson` 的 BFS 排序：

- 从发起节点沿 `nodeTo`、`groupConditions[].targetNodeId`、`defaultTransitionNodeId` 展开；
- 同层按 `nodeY`、`nodeX`；
- 不可达节点保持原相对顺序追加末尾。

### 6.3 校验

`FlowValidate` 校验：

- `form_json.rule` 节点格式、缺少 `field/type/title`、重复 `field`、`formLink` 关联配置、`children`；
- 数据联动设计校验；
- `fill_json.remindSettings.notificationMethods` 仅允许 `site/wecom/email`；
- `fill_json.personnel` 存在时走 `FlowFillSettingsService.validate`；
- `flow_json`：
  - 唯一发起节点；
  - `nodeTo` 目标存在；
  - 条件组 `weight` 必须非负整数；
  - 条件目标/默认目标存在；
  - 审批节点处理人配置（指定人员、表单部门/人员控件等）；
  - 条件抄送配置；
  - 超时处理配置（截止类型、时长、日期字段、目标节点、意见、不能循环）。

参考 `FlowWorkflowService.validate` 进一步检查：

- 唯一开始、至少一个结束；
- 并行分叉/汇聚数量匹配；
- 审批节点配置与字段权限引用；
- 抄送条件字段引用；
- 边 source/target 存在、条件字段/运算符合法；
- 环检测；
- 从开始节点可达性；失败时返回结构化 `error_nodes`。

### 6.4 实例快照与运行时

发起时参考项目把以下内容固化进实例 `workflow_snapshot.settings`：

- `form_snapshot`：发起时表单设计；
- `fill_snapshot`：发起时填单设置；
- `advanced_settings`：发起时高级设置；
- `related_uids`：最终相关人；
- `workflow` 节点/边。

后续修改流程设计不影响已发起实例。

运行时填单：

- `FlowFillSettingsService.canFill`：校验 `personnel.scope`（用户或用户部门路径）；
- `allowDraft`：决定草稿是否允许保存；
- `checkSubmitRules`：当前只完整执行 `max_submit_per_user`（以及旧 `submit.lock_after_submit`）；
- `notificationMethods`：缺失/空数组/非法值时不发送审批通知；合法值仅 `site/wecom/email`；
- `resolveDefaultRelatedUids`：默认相关人按用户/部门展开；
- 高级设置 `showReadRecords`、`allowSubmitterClosePending`、`allowMentionToAddRelevant` 从实例快照读取。

运行时字段权限：

- 发起/审批时分按角色裁剪 `form_json` 与 `field_permissions`；
- 审批提交时用 `editableFieldKeyMap` 拦截不可编辑字段；
- 无 `field_permissions` 的历史节点保持全量放行。

## 7. 当前实现差异矩阵

> 基线快照：2026-12-16 18:30。并发开发可能已开始修改，以下作为验收查漏清单。

| 模块 | 参考与目标契约 | 当前基线 | 优先级 | 验收要点 |
| --- | --- | --- | --- | --- |
| 迁移/模型骨架 | `ya_flow_definition` 含 `group_id/type/bg_color/form_json/fill_json/flow_json`；`ya_flow_node` 含 `node_type_num/node_property_json/edge_json` | `010_flow_settings.sql` 与 `model/flow.go` 已出现新增列/字段 | P0 | 启动自动迁移；历史数据不报错 |
| 流程定义 DTO | 列表/详情/创建/更新均覆盖新基础字段与三份 JSON | `FlowDefinitionDTO` 缺 `group_id/type/bg_color/form_json/fill_json/flow_json`；Create/Update 入参未扩展 | P0 | 详情接口顶层与 `definition` 均返回新字段 |
| 设计保存接口 | `PUT /flow/definitions/:id/design` 事务保存三份 JSON + 基础信息 | 路由缺失；只有 `PUT /nodes` | P0 | 保存/刷新回显同构；已发布返回 409 |
| 设计保存事务 | `form_json ↔ 实体字段`、`flow_json ↔ ya_flow_node`、`fill_json` 归一化、字段级审计 | 未实现 | P0 | 任一步失败整体回滚；审计记录差异 |
| 表单设计器 | 30 控件、字段属性/样式/表单属性、校验、联动维护 | 前端无表单设计器，只有实体字段预览 | P0/P1 | 添加/编辑/排序/删除字段并保存回显 |
| 表单/实体同步 | 稳定 `field` 同步实体字段；新增/更新/停用；已发布列签名保护 | 无 `form_json` 同步 | P0 | self 模式加列；reference 模式不破坏已有列 |
| 填单设置 UI | 六区侧栏完整保存/回显 | 无填单设置页签 | P0 | 六区修改后刷新保持 |
| 填单配置校验/归一 | 默认值、枚举、`specific` 范围、URL、通知方式合法性 | 无 `fill_json` 处理 | P0 | 非法值返回 400；旧键兼容 |
| 填单运行态 | `allowDraft`、填单范围、默认相关人、跳转/通知/高级开关 | `CreateInstance` 不读 `fill_json`；不校验范围/草稿开关 | P0 | 不在范围返回 403；`allowDraft=false` 禁草稿 |
| 流程画布 | 可视化节点/连线、拖拽、节点设置抽屉、错误高亮 | 旧左节点链 + 上下移 | P0 | 节点/连线保存后刷新布局与配置不丢 |
| 节点类型 | 1/3/4/6/99 + 旧字符串兼容 | 仅字符串 start/approval/cc/condition/end | P0 | 数字与字符串双向兼容，非法 2/5/7 返回 400 |
| 审批处理人 | 提单人/部门负责人/自由选择/指定人/表单人员 | 仅 user/role/dept_leader/initiator_dept_leader | P0 | 五种策略可保存并按策略建任务 |
| 字段权限 | 发起/审批 E/R/H，`allowCreate`，运行态拦截 | 无 `fieldPrems` 字段与运行态校验 | P0 | 修改只读/隐藏字段返回 403；隐藏字段不展示 |
| 条件分支 | 多条件组、组内/组间且或、权重、默认分支、系统字段 | 单条件、8 个运算符、按 `sort` 推进 | P0 | 命中/默认分支/无命中回退可验证 |
| 抄送节点/条件抄送 | 固定抄送 + 审批节点条件抄送 | 仅有旧 `cc` 节点审批人字段 | P1 | 固定抄送可建记录；条件抄送结构保留/解析 |
| 结束节点/事件 | 99 虚拟结束、`nodeEndConfig.afterEvents` | 显式 `end` 节点 | P0/P1 | 缺结束自动补；事件结构保存不丢 |
| 实例快照 | 发起固化 workflow/form/fill 快照 | `FlowInstance` 无快照字段；运行读当前节点 | P0 | 改流程设计后历史实例行为不变 |
| 发布校验 | 开始/审批/结束、审批人、条件/字段引用、可达性/环 | 现有简单 `ValidateForPublish` | P0 | 失败返回 400 且可带 `error_nodes` |
| 旧接口兼容 | 保留 `/nodes`、`form_mode`、`settings_json` | 旧接口存在但未与 `flow_json` 双向同步 | P0 | 旧接口保存后新详情可见，反之亦然 |
| 超时提醒/处理 | 节点级超时提醒与超时处理 | 仅 `settings_json.timeout_hours` 后台提醒 | P1 | 旧超时提醒不回退；新结构保存 |
| 自动/批量/会签 | `autoApprove`、`batchApprove`、`enableCountersign` | 无对应配置 | P1 | 至少结构透传，逐步运行 |
| 电子签章/手写签 | `electronicSignature`/`signature` 节点与字段 | 无 | P1 | 设计态可保存，运行态按阶段推进 |
| 打印模板/PDF | 打印开关、自定义打印模板 | 无 | P1 | 开关回显，模板入口可后续接入 |
| 版本历史/回滚 | 设计版本快照、回滚 | 无 | P1 | 保存可版本化，不阻塞 P0 |
| 并行网关 | 2/5/7 运行引擎 | 无 | P1 | 本期明确返回 400，不伪装支持 |
| 审计 | 写操作字段级审计 | 已有旧节点/定义审计 | P0 | 保存三份 JSON 产生字段级审计 |
| 测试 | 前后端新增设计配置与运行态测试 | 仅有旧流程节点/实例测试 | P0 | 新增覆盖并保持现有测试通过 |

## 8. 目标架构映射方案（当前项目）

### 8.1 数据归属原则

- `form_json`、`fill_json`、`flow_json` 均是流程设计元数据，可用 JSONB 存储；
- 业务单据字段值仍写实体物理表，禁止写入流程 JSON；
- 当前已有 `ya_entity_field` 与动态实体物理列，**不要新增第二套 `ya_flow_form_field` 作为业务表**；
- 如需分表投影，只能做设计/运行索引，且必须明确唯一权威源与同步方向。

### 8.2 `form_json` 与实体字段

推荐单一权威源：`form_json` 是表单设计态的权威文档，实体字段表是运行态元数据/物理列投影。

- 保存设计时事务同步；
- `self` 模式允许新增字段并在已发布实体上立即加列；
- `reference` 模式只允许已有字段的标题、校验、选项、属性、排序、布局映射，不得随意增删物理列；
- 已发布实体的字段名/类型/多值/精度属于列签名，变化必须拒绝；
- 删除字段走停用而非物理删列；
- 历史流程无 `form_json` 时从启用实体字段合成，不强制回写。

### 8.3 `flow_json` 与 `ya_flow_node`

契约口径：

- `flow_json` 为设计态权威；
- `PUT /design` 保存时按 `flow_json` 在事务中重建 `ya_flow_node` 运行投影；
- `PUT /nodes` 兼容旧接口：写运行投影并回写合成 `flow_json`；
- `ya_flow_node` 扩展列 `node_type_num / node_property_json / edge_json` 完整保留参考节点属性；
- 运行态仍使用 `start/approval/cc/condition/end` 及现有审批人解析，逐步升级为按 `nodeTo`/条件组推进；
- 历史流程 `flow_json` 为空时由旧 `ya_flow_node` 合成。

### 8.4 `fill_json`

- 落库保留前端驼峰结构，便于 `designInfo` 原样回显；
- Service 层统一 `NormalizeFillConfig` 补齐默认值、兼容旧键、校验枚举；
- 运行时在 Service 内部映射为显式语义结构，不在前端散落判断；
- 已确认参考字段与后端不一致的键，由当前项目契约统一收口，不留双键漂移。

### 8.5 实例快照

建议在 `ya_flow_instance` 增加快照列（或 `workflow_snapshot` JSONB 中固化）：

```json
{
  "nodes": [],
  "edges": [],
  "settings": {
    "form_snapshot": {},
    "fill_snapshot": {},
    "advanced_settings": {},
    "related_uids": []
  }
}
```

- 快照属于运行配置元数据，不是业务单据数据；
- 发起实例时在事务内写入，审批/驳回/重提/撤回/关闭/催办读取快照；
- 历史实例无快照时回落实时流程设计，保持兼容。

### 8.6 历史兼容

- 无 `form_json` → 由实体启用字段合成 `{ rule, options: {} }`；
- 无 `fill_json` → 返回完整默认配置；
- 无 `flow_json` → 由旧 `ya_flow_node` 合成扁平节点；
- 旧节点字符串类型与数字类型双向映射；
- 保留 `form_mode`、`entity_id`、`settings_json`，新页面弱化但不得删除旧能力；
- 旧 `PUT /nodes` 保存后与 `flow_json` 保持一致。

## 9. P0 / P1 与验收用例

### 9.1 P0 必做

1. 三步式 `/flows/:id`：表单设计 / 填单设置 / 流程设定；顶部保存、保存并退出、基础设置弹窗。
2. 设计接口：`GET /flow/definitions/:id` 返回三份 JSON；`PUT /flow/definitions/:id/design` 事务保存；保留 `/nodes` 兼容。
3. 表单设计：至少覆盖常用控件、稳定 `field`、字段属性/校验、排序/删除、保存回显；`form_json ↔ 实体字段` 同步。
4. 填单设置：六区 UI 与默认值/校验/回显；最小运行态（`allowDraft`、填单范围、默认相关人、通知方式、提交后跳转、关闭/复制权限）。
5. 流程设定：节点画布/连线（或等价可视化编排）、发起/审批/条件/抄送/结束节点、基础审批处理人策略、`fieldPrems` E/R/H。
6. 条件分支升级：多条件组、组内/组间且或、权重、默认分支、系统字段 `submitter/submitter_dept/submitter_post`。
7. 运行态：字段隐藏/只读/可编辑双端校验；审批更新只允许可编辑字段；发起范围与草稿开关。
8. 实例快照：发起时固化 workflow/form/fill，后续流程设计修改不影响已发起实例。
9. 发布校验：唯一发起、审批节点、结束、审批人策略、条件/字段引用、可达性/成环；失败保留输入并高亮 `data.error_nodes`。
10. 旧接口与历史流程兼容；所有写操作字段级审计；保持现有超时提醒、回写对账、动态菜单、实体/实例功能不回退。

### 9.2 P1 后续

- 完整 30 控件与图片选项、级联、子表单、关联表单/数据联动、高级函数/显示逻辑；
- 条件抄送完整运行态、超时提醒/超时处理、自动审批、批量审批、会签；
- 退审到指定节点、退审后逐级/直达本节点重提；
- 结束节点 `afterEvents` 完整执行（关联新增/更新、状态/字段更新）；
- 电子签章、手写签名、存档签名；
- 打印模板/PDF/应用端明细下载与报表；
- 设计版本历史/回滚；
- 并行网关/并行审批运行引擎；
- 审批后事件配置 UI（当前参考项目也是占位）。

### 9.3 P0 验收用例

| 用例 | 操作 | 期望 |
| --- | --- | --- |
| 设计回显 | 启动后端迁移，打开 `/flows/:id` | 三步步骤可见；`form_json/fill_json/flow_json` 正确回显，无旧页面残留 |
| 统一保存 | 修改名称、表单字段、填单配置、节点后点保存 | 一次事务保存；刷新后全部保持；审计有字段差异 |
| 已发布保护 | 对已发布流程调 `PUT /design` | 返回 409 并提示先下架；数据不变 |
| 表单同步 | self 流程加字段并保存 | `ya_entity_field` 新增，已发布实体物理表加列；旧记录不丢 |
| 填单默认值 | 历史流程无 `fill_json` 读取详情 | 返回完整默认配置，不返回 `null` |
| 填单校验 | `scope=specific` 无人员/部门；`redirectType=url` 无 URL | 返回 400，保存回滚 |
| 填单范围运行 | 非范围内用户发起流程 | 返回 403 |
| 草稿开关 | `allowDraft=false` 创建草稿 | 返回 400/403，不创建实例 |
| 字段权限保存 | 审批节点配置某字段 `R/H` | 详情回显 `perm` 与 `hidden/editable`；字段引用不存在返回 400 |
| 字段权限运行 | 审批人提交修改只读/隐藏字段 | 返回 403；仅编辑字段能落库 |
| 条件组保存 | 创建两组条件 + 默认分支 | 保存后 group/weight/condRelation/target 完整回显 |
| 条件运行 | 记录命中第一组、命中第二组、均不命中 | 分别流转到对应目标与默认目标；无死循环 |
| 节点错误高亮 | 保存缺失目标/无审批人的流程 | 返回 `data.error_nodes`，前端切流程设定并高亮 |
| 旧接口兼容 | 用 `PUT /nodes` 保存旧节点 | 详情 `flow_json` 同步变化；再次保存 `/design` 不丢配置 |
| 实例快照隔离 | 发起实例后修改流程节点/填单设置 | 已发起实例仍按发起时节点和设置运行 |
| 历史流程 | 打开历史无 `form_json/flow_json` 流程 | 自动合成可展示，能继续编辑保存 |

### 9.4 回归命令

后端：

```bash
gofmt -w internal/service/workflow internal/handler/flow.go internal/model/flow.go
go vet ./...
go test ./...
```

前端：

```bash
npm run typecheck
npm test
npm run build
```

运行验收：

1. 重启后端执行新迁移；
2. `curl` 登录并验证 `GET /api/v1/flow/definitions/:id`、`PUT /api/v1/flow/definitions/:id/design`、`POST /publish`、`POST /instances`；
3. 浏览器打开 `http://127.0.0.1:5180/flows/3`，检查三步保存、刷新回显、发布校验、发起与审批权限控制；
4. 检查既有动态菜单、工作台真实数据、审计日志、用户导入、流程超时提醒、回写对账 worker 不回退。

## 10. 参考源码索引

### 前端参考（`modelorg_oa_web`）

- `src/views/flow/process-design.vue`：三步入口、保存编排、错误节点高亮
- `src/views/flow/components/ProcessDesignerHeader.vue`：顶部步骤与操作
- `src/views/flow/components/ProcessSettingDialog.vue`：基础设置
- `src/views/flow/components/form-designer.vue`：表单设计器、控件、属性/样式/表单属性
- `src/views/flow/components/fill-designer.vue`：填单设置外壳
- `src/views/flow/components/fill/*`：人员权限、填写设置、提交、打印、提醒、高级设置
- `src/types/process.ts`：Form/Fill/Process 类型与默认配置
- `src/utils/process/formJson.js`、`formFieldBridge.ts`：表单归一与字段桥接
- `src/components/workflow/flowDesign/index.vue`：LogicFlow 主流程设计器、节点/边导出、错误高亮
- `src/components/workflow/flowDesign/drawer/approverDrawer.vue`：审批节点完整属性
- `src/components/workflow/flowDesign/drawer/promoterDrawer.vue`：发起节点
- `src/components/workflow/flowDesign/drawer/conditionDrawer.vue`、`conditionGroupModel.js`、`conditionFieldBridge.js`：条件组与字段
- `src/components/workflow/flowDesign/drawer/copyerDrawer.vue`、`copyerConditionSettings.js`：抄送与条件抄送
- `src/components/workflow/flowDesign/drawer/fieldPerm/index.vue`、`fieldPermissionSync`：字段权限 E/R/H 与 formLink
- `src/components/workflow/flowDesign/drawer/endDrawer.vue`：结束节点审批后事件
- `src/utils/workflow/approveOperation.ts`：审批操作默认结构与退审/重提目标
- `src/utils/workflow/nodeUtils.js`、`constant.js`：节点类型枚举与旧树形节点构造
- `src/utils/workflow/promoterSettings.ts`：发起节点默认设置

### 后端参考（`modelorg_oa_api`）

- `app/common/service/flow/FlowService.php`：`designInfo` / `editDesign` / 版本
- `app/common/service/flow/FlowFormService.php`：`form_json` 与 form/field 分表拆装、字段权限过滤
- `app/common/service/flow/FlowNodeService.php`：`flow_json` 与节点表拆装、BFS 排序
- `app/common/service/flow/FlowFillSettingsService.php`：填单设置默认值、归一化、校验、运行判断
- `app/common/service/flow/FlowInstanceFillSettingsService.php`：实例快照、相关人、通知
- `app/common/service/flow/FlowWorkflowNormalizeService.php`：设计态 `flow_json` → 引擎 workflow、字段权限/条件/审批人映射
- `app/common/service/flow/FlowWorkflowService.php`：DAG 校验、可达性、环检测、结构化 `error_nodes`
- `app/common/service/flow/FlowInstanceService.php`：实例创建/审批/快照/运行时权限与应用端信息
- `app/admin/controller/flow/Flow.php`：设计接口与注释契约
- `app/common/validate/flow/FlowValidate.php`、`FlowPrintValidate.php`：保存校验
- `app/common/model/flow/FlowNodeModel.php`：节点类型常量 1/3/4

### 当前项目

- `docs/flow_settings_contract.md`：当前项目前后端实现与验收权威契约
- `internal/database/migrations/010_flow_settings.sql`：流程设计元数据迁移
- `internal/model/flow.go`：流程定义/节点/实例模型
- `internal/service/workflow/*`：流程定义、节点、实例、运行与后台任务
- `internal/handler/flow.go`：流程 API Handler 与路由
- `modelorg_web/src/api/workflow.ts`：前端流程 API 类型与请求
- `modelorg_web/src/pages/Flow/*`：流程列表、设计、发起页面

## 11. 重做时禁止照搬的参考点（风险清单）

1. 不复制 `ya_flow_form` / `ya_flow_form_field` 作为当前项目业务表单数据源；当前项目已有实体物理表。
2. 不复制参考前后端字段名不一致的旧映射；必须按 `docs/flow_settings_contract.md` 统一。
3. 不允许条件 `between` 静默退化成 `eq`；要么实现，要么设计器不输出。
4. 不把 `nodeType=2/5/6/7` 声明为已支持并行/抄送运行态；当前主设计器只真正支持有限类型，本期 2/5/7 返回 400。
5. 不把 `conditionalAssignees`、审批后事件按钮等参考占位能力当作已完成功能承诺。
6. 不把 `notifyRelevantOnSubmit`、`allowDeleteSubmitted`、`allowAnonymous` 写成“已执行”除非补齐运行态。
7. 不删除现有 `form_mode`、`entity_id`、`settings_json`、`/nodes` 兼容接口和历史能力。
8. 不把业务数据写入 JSON 列；JSON 仅用于设计/配置元数据。
