# Golden 口径清单（阶段 0/1 验收基线）

> 依据实施方案 B6：阶段 0 起按参考项目域文档抽口径清单（限一期功能），diff 按缺陷管理。
> 参考项目仅作口径来源（`modelorg_oa_api`），新系统行为与下列口径不一致即缺陷。

## 范围
- 一期功能：系统权限 / 实体模组 / 流程设计运行（阶段 2 逐步落地）/ 附件 / 导入导出 / 站内消息。
- 二期不做：打印 PDF、电子签章、企业微信、ES 检索。

## A. 字段类型与实体存储口径

| 编号 | 口径 | 参考位置 | 状态 |
| --- | --- | --- | --- |
| A1 | 业务数据一实体一物理表、真实列，JSON 仅元数据 | 实施方案第七节 | ✅ 已实现 |
| A2 | 22 种实体字段类型列映射，包含表单设计器全部 33 个控件（number 默认 NUMERIC(16,2)、region 叶子 code、lookup 落 `{field}_id`、多值 PG 数组） | 实施方案第七节映射表 | ✅ 已实现 |
| A3 | schema 变更只增不删：停用保留列、改名/类型变更 = 新列 + 搬迁 + 停用 | 实施方案「schema 变更纪律」 | ✅ 已实现（改名/类型变更拒绝并提示；搬迁脚本流程待工具化） |
| A4 | publish 单事务 DDL+元数据、dry-run 预览、advisory lock、独立 DDL 账号可配 | 实施方案第七节 | ✅ 已实现 |
| A5 | 系统标准列：id/title/owner/owner_dept/status/is_deleted/master_id/create_uid/update_uid/create_time/update_time | 实施方案第七节 | ✅ 已实现 |
| A6 | `validate` 语义：required / max_length / min_length / min / max / pattern，与参考项目 validate_json 兼容 | `FlowFormService::validateFormData` | ✅ 已实现并对齐：必填统一「表单内容<标题>必填！」，创建缺失/空白与更新清空必填均拦截；支持长度、数值区间、数字/日期/日期时间/时间（含空格时区）、邮箱/手机号（`email`/`phone`/`telephone` 归一化为 `input` 并保留 `validate.format`）和正则校验；非法 `pattern` 在字段/表单保存时拒绝，运行时不再静默忽略；邮箱严格对齐参考 `FILTER_VALIDATE_EMAIL` 口径，拒绝单标签域名、域名 label 首尾连字符、连续点、非法/非 ASCII local 部分、多地址与换行，保持 `a@b.com`、`first.last+tag@sub.example.co.uk` 等合法地址通过（表驱动单测 + PG 实测） |
| A7 | 默认值来源语义（fixed/user/dept/filler_dept/date/date_prev/date_next/time/datetime；参考 `DEFAULT_VALUE_SOURCE_*`） | `FlowFormService` props.defaultValueSource | ✅ 已实现并对齐：`form_json` 的 `props.defaultValueSource` 经 `FormFieldSpec → SyncSpec → ya_entity_field.default_source/props_json` 贯通至记录创建；创建时缺省或显式空值（`null`/空串/空数组）均回退默认值，避免前端空值覆盖；兼容固定值/自定义/特定日期、当前用户/填单人、当前部门、填单人部门、填写当天/前一天/后一天、当天时间、填写当时/提单时间及内部编码；固定值读取 `customDefaultValue`/`default_value`/`defaultValue`/`rule.value`；多选人员/部门输出 ID 数组（单测 + 流程设计→实体同步→发起实例 PG 实测） |

## B. 流程实例状态机（阶段 2 已落地）

| 编号 | 口径 | 参考位置 | 状态 |
| --- | --- | --- | --- |
| B1 | instance：0 草稿 / 1 审批中 / 2 已通过 / 3 退审 / 4 已关闭 | `FlowInstanceModel` | ✅ 已实现并 PG 冒烟 |
| B2 | task：0 待处理 / 1 等待 / 2 通过 / 3 驳回（APPLYING/WAIT/PASS/REJECT） | `FlowInstanceTaskModel` | ✅ 已实现（新增 4 转办） |
| B3 | 节点流转：同节点多人任务通过/驳回语义、驳回重提回退逻辑 | `FlowInstanceEngineService` | ✅ 已实现（重提从首个审批节点重走） |
| B4 | 实例不再存 JSON 表单数据；数据统一落实体表 + `entity_id/record_id` 引用 | 实施方案第八节 | ✅ 已实现 |
| B5 | 审批回写幂等（instance_id + 事件 + version）+ 可重试 + 对账任务 | 实施方案第八节 | ✅ 已实现（后台周期对账 + `POST /flow/reconcile` 手动补漏，PG 冒烟验证） |

## C. 流水号口径

| 编号 | 口径 | 参考位置 | 状态 |
| --- | --- | --- | --- |
| C1 | 默认 digits=4、范围 1-14；autoFillDigits 默认 true；溢出自然变长 | `FlowInstanceSerialNoService::formatSeqText` | ✅ 已实现并对齐：默认 4 位；`digits` 越界不报错，小于 1 回退默认 4、大于 14 截断为 14；支持 `autoFillDigits`（默认 true），按位数自动补零且序号超出位数时自然变长（单测覆盖） |
| C2 | 段式模板：text 段 + 日期 token + 序号 token（submitter/submitter_dept 二期） | `renderSegment` | ✅ 已支持 `props.template`（{YYYY}/{YY}/{MM}/{DD}/{seq}/{SEQ}）；submitter/submitter_dept 占位符保留待二期取值 |

## D. 权限口径

| 编号 | 口径 | 参考位置 | 状态 |
| --- | --- | --- | --- |
| D1 | 实体 ACL 无行 = 不限角色；有行按 can_view/can_create/can_edit/can_delete | 实施方案第七节 | ✅ 已实现 |
| D2 | 记录级：private 仅 owner / dept 本部门 / all 不限 | 实施方案第七节 | ✅ 已实现 |
| D3 | 字段级：服务端白名单过滤（防导出/手写绕过） | 实施方案第七节 | ✅ 已实现（未知字段拒绝写入） |
| D4 | 流程动作走节点权限、数据读写走实体 ACL，叠加取严 | 实施方案第八节 | ✅ 已实现 |
| D5 | JWT 不与参考项目互认；用户体系全新初始化 | 实施方案第十节 | ✅ 已实现 |

## E. 响应契约与异常文案

| 编号 | 口径 | 参考位置 | 状态 |
| --- | --- | --- | --- |
| E1 | 响应体 `{code, msg, data}`，http 恒 200 | 实施方案第三节 | ✅ 已实现 |
| E2 | 登录错误：用户名或密码错误 / 用户已停用 | 参考 Login 口径 | ✅ 已实现 |
| E3 | 审计：写操作字段级 `ya_system_log`（add/update/delete） | 参考 LogService | ✅ 已实现（实体元数据与记录写操作） |

## F. 阶段 3 支撑能力（附件 / 消息 / 导入导出）

| 编号 | 口径 | 参考位置 | 状态 |
| --- | --- | --- | --- |
| F1 | 附件本地存储、上传/下载/列表/软删、审计 | 实施方案第九节 | ✅ 已实现并 PG 冒烟 |
| F2 | 站内消息发送/分页/未读数/已读/删除 | 实施方案第九节 | ✅ 已实现并 PG 冒烟 |
| F3 | 实体导入导出（字段白名单、逐行校验、失败行汇总、xlsx 模板） | 实施方案第七节 | ✅ 已实现并 PG 冒烟 |

## G. 阶段 0 系统管理收口（用户 / 部门 / 角色 / 菜单）

| 编号 | 口径 | 参考位置 | 状态 |
| --- | --- | --- | --- |
| G1 | 用户 CRUD、重置密码、停用保护（自己/最后一个超管）、角色绑定 | 参考用户管理口径 | ✅ 已实现并 PG 冒烟 |
| G2 | 部门 CRUD、负责人 leader_uid、删除拦截（子部门/用户） | 参考部门管理口径 | ✅ 已实现并 PG 冒烟 |
| G3 | 角色 CRUD、菜单授权、删除拦截（已绑定用户） | 参考角色管理口径 | ✅ 已实现并 PG 冒烟 |
| G4 | 菜单树 CRUD、父级环检测、普通用户按角色菜单过滤 + 父级闭包 | 参考菜单权限口径 | ✅ 已实现并 PG 冒烟 |
| G5 | 写操作仅超管、审计落 `ya_system_log`、密码 bcrypt 且不回传 | AGENTS.md 硬规则 | ✅ 已实现 |

## H. 后台治理与流程保障（收口）

| 编号 | 口径 | 参考位置 | 状态 |
| --- | --- | --- | --- |
| H1 | 审计日志查询：仅超管，按表/事件/操作人/记录/关键词/日期筛选分页，补齐操作人名称 | `ya_system_log` / LogService | ✅ 已实现并 PG + 浏览器验收 |
| H2 | 用户 Excel 批量导入：模板下载、默认密码、部门/角色编码校验、失败行汇总、首次登录强制改密 | 实施方案 B4 | ✅ 已实现并 PG + 浏览器验收 |
| H3 | 流程超时提醒：已超时当前待办只提醒一次（站内消息 + 流程日志 + 审计）；后台周期扫描 | 实施方案第八节 | ✅ 已实现并 PG 实测 |
| H4 | 回写对账：按实例状态补写缺失 submit/approve/reject/close 回写记录（幂等），支持后台与手动触发 | 实施方案第八节 | ✅ 已实现并 PG 实测 |

## I. 流程设计版本历史

| 编号 | 口径 | 参考位置 | 状态 |
| --- | --- | --- | --- |
| I1 | 新建、保存（有变化）、发布、回滚时固化完整设计快照；分页查询与详情回显；草稿/下架可回滚，已发布只读；回滚生成新 `rollback` 记录 | 流程设置版本历史 | ✅ 已实现并 PG 实测：快照包含基础信息、`settings_json`、`form_json`、`fill_json`、`flow_json`；重复恢复同一版本仍新增记录；`/design` 以 `flow_json` 为主来源并保留 E/R/H 字段权限、条件分支、审批人类型、节点位置/显示名与 edge/transition 配置，按规范化内容幂等比较（忽略节点运行态 `id/flow_id/create_time/update_time`），内容未变化时不重建运行节点、节点 ID 不变、不新增版本，实际变化才替换节点并生成版本；`PUT /nodes` 以旧节点为基线做三方协调（单侧变化胜出并同步另一侧，两侧未变保留旧值，两侧变化冲突返回 `ErrNodeConfigConflict` 并回滚），`settings_json.allow_reject/timeout_hours`、`node_property_json.allowReject/timeoutHours`、`approver_type/approver_ids_json`、`condition_json`、`settings_json.next_node_key/else_node_key`、`edge_json.nodeTo` 与 `groupConditions/defaultTransitionNodeId` 均等价同步，原样提交保留旧节点与旧 `flow_json`（含 `nodeDisplayName/nodeX/nodeY` 画布元数据）、不增版本、节点 ID 不变，实际变化才替换并合并画布元数据回写 `flow_json`/新版本；发布时 `flow_json` 推导节点与现有 `ya_flow_node` 走同一规范化比较，等价则复用现有节点、不删除重建、ID 不变且配置不回退（均补真实 PG 集成测试） |

## 用法
- 状态标记：✅ 已实现并冒烟验证 / 🟡 已实现未全量对齐 / ⏳ 后续阶段 / 🔴 缺陷待修。
- 每完成一个阶段，按上表逐条回归；diff 入库按缺陷管理（判定「新系统改」还是「参考口径本身需调整」）。
