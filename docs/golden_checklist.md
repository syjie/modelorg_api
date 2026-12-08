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
| A2 | 19 种字段类型列映射（number 默认 NUMERIC(16,2)、region 叶子 code、lookup 落 `{field}_id`、多值 PG 数组） | 实施方案第七节映射表 | ✅ 已实现 |
| A3 | schema 变更只增不删：停用保留列、改名/类型变更 = 新列 + 搬迁 + 停用 | 实施方案「schema 变更纪律」 | ✅ 已实现（改名/类型变更拒绝并提示；搬迁脚本流程待工具化） |
| A4 | publish 单事务 DDL+元数据、dry-run 预览、advisory lock、独立 DDL 账号可配 | 实施方案第七节 | ✅ 已实现 |
| A5 | 系统标准列：id/title/owner/owner_dept/status/is_deleted/master_id/create_uid/update_uid/create_time/update_time | 实施方案第七节 | ✅ 已实现 |
| A6 | `validate` 语义：required / max_length / min_length / min / max / pattern，与参考项目 validate_json 兼容 | `FlowFormService::validateFormData` | 🟡 已实现基础子集；参考错误文案「表单内容<标题>必填！」待对齐 |
| A7 | 默认值来源语义（fixed/user/dept/date/datetime；参考 `DEFAULT_VALUE_SOURCE_*`） | `FlowFormService` props.defaultValueSource | 🟡 已实现；命名映射待与参考用例逐一核对 |

## B. 流程实例状态机（阶段 2 落地，先行登记口径）

| 编号 | 口径 | 参考位置 | 状态 |
| --- | --- | --- | --- |
| B1 | instance：0 草稿 / 1 审批中 / 2 已通过 / 3 退审 / 4 已关闭 | `FlowInstanceModel` | ⏳ 待阶段 2 |
| B2 | task：0 待处理 / 1 等待 / 2 通过 / 3 驳回（APPLYING/WAIT/PASS/REJECT） | `FlowInstanceTaskModel` | ⏳ 待阶段 2 |
| B3 | 节点流转：同节点多人任务通过/驳回语义、驳回重提回退逻辑 | `FlowInstanceEngineService` | ⏳ 待阶段 2 |
| B4 | 实例不再存 JSON 表单数据；数据统一落实体表 + `entity_id/record_id` 引用 | 实施方案第八节 | ⏳ 阶段 2 采用新存储 |
| B5 | 审批回写幂等（instance_id + 事件 + version）+ 可重试 + 对账任务 | 实施方案第八节 | ⏳ 阶段 2 |

## C. 流水号口径

| 编号 | 口径 | 参考位置 | 状态 |
| --- | --- | --- | --- |
| C1 | 默认 digits=4、范围 1-14；autoFillDigits 默认 true；溢出自然变长 | `FlowInstanceSerialNoService::formatSeqText` | 🟡 新系统默认 5，与参考默认 4 不一致，待按参考默认对齐（用户拍板后改） |
| C2 | 段式模板：text 段 + 日期 token + 序号 token（submitter/submitter_dept 二期） | `renderSegment` | 🟡 新系统为 prefix+date_format+digits 简化模板；如需段式模板二期补齐 |

## D. 权限口径

| 编号 | 口径 | 参考位置 | 状态 |
| --- | --- | --- | --- |
| D1 | 实体 ACL 无行 = 不限角色；有行按 can_view/can_create/can_edit/can_delete | 实施方案第七节 | ✅ 已实现 |
| D2 | 记录级：private 仅 owner / dept 本部门 / all 不限 | 实施方案第七节 | ✅ 已实现 |
| D3 | 字段级：服务端白名单过滤（防导出/手写绕过） | 实施方案第七节 | ✅ 已实现（未知字段拒绝写入） |
| D4 | 流程动作走节点权限、数据读写走实体 ACL，叠加取严 | 实施方案第八节 | ⏳ 阶段 2 |
| D5 | JWT 不与参考项目互认；用户体系全新初始化 | 实施方案第十节 | ✅ 已实现 |

## E. 响应契约与异常文案

| 编号 | 口径 | 参考位置 | 状态 |
| --- | --- | --- | --- |
| E1 | 响应体 `{code, msg, data}`，http 恒 200 | 实施方案第三节 | ✅ 已实现 |
| E2 | 登录错误：用户名或密码错误 / 用户已停用 | 参考 Login 口径 | ✅ 已实现 |
| E3 | 审计：写操作字段级 `ya_system_log`（add/update/delete） | 参考 LogService | ✅ 已实现（实体元数据与记录写操作） |

## 用法
- 状态标记：✅ 已实现并冒烟验证 / 🟡 已实现未全量对齐 / ⏳ 后续阶段 / 🔴 缺陷待修。
- 每完成一个阶段，按上表逐条回归；diff 入库按缺陷管理（判定「新系统改」还是「参考口径本身需调整」）。
