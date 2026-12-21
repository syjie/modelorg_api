# Go + React 全栈重构实施方案

> 本文件为**权威版本**（原 `drag-form-admin` 仓库已废弃，不再维护）。
> 修订记录：2026-12-16（十七）。**阶段 2 流程核心与阶段 3 支撑能力已落地**：`modelorg_api`（流程定义/节点/实例/任务/意见/抄送/日志/回写幂等，附件、站内消息、实体导入导出，迁移 004/005）+ `modelorg_web`（流程列表/设计器/发起、任务工作台、实例详情审批、消息中心、实体导入导出、布局配置持久化），已在 PG 18 实测全链路冒烟通过；接口契约见 `modelorg_api/docs/stage2_stage3_contract.md`。
> 修订记录：2026-12-16（十八）。**系统管理收口完成**：用户/部门/角色/菜单 CRUD、角色菜单授权与普通用户菜单过滤（迁移 006），前后端页面 `/system/*` 与超管菜单可见性落地；接口契约见 `modelorg_api/docs/system_contract.md`。
> 修订记录：2026-12-07（十六）。**阶段 1 实体模组已落地**：`modelorg_api`（元数据 5 表 + 字段类型映射 + publish DDL 引擎 + 记录 CRUD/乐观锁/ACL + 单测）+ `modelorg_web`（实体列表/设计器/字段编辑/数据行内编辑 + 共用字段渲染器），已在 PG 18 实测全链路冒烟通过；golden 口径清单见 `modelorg_api/docs/golden_checklist.md`。
> 修订记录：2026-12-07。用户拍板：**整个系统（后端 + 前端 + 移动 H5）迁移到 Go + React**，原因：团队方向 / 性能 / 纯偏好。
> 修订记录：2026-12-07（二）。交付模式定为「**全新构建 → 完全测试 → 上线切换**」：新系统全量重建、独立环境完整测试，测试通过前老系统继续承担生产；放弃模块级渐进切流。
> 修订记录：2026-12-07（三）。定位确认：**全新产品**，老项目（PHP+Vue）仅作**参考**——其流程设计等能力将复刻到新系统；无迁移、无数据、无并行切换。
> 修订记录：2026-12-07（四）。概念命名定为「**实体 Entity**」（弃用「对象」）；存储采用**配置驱动建表、一实体一物理表、业务数据真实列**；**JSON 仅用于元数据**（字段定义、关联关系配置、中文翻译）。
> 修订记录：2026-12-07（五）。流程表单定为**双入口单存储**：自建表单 = 流程私有实体（隐藏），引用实体表单 = 绑定已有实体；数据统一落实体表，实例不再存 JSON 表单数据；实体生命周期与流程审批状态解耦；审批回写幂等一期做。
> 修订记录：2026-12-07（六）。A 组决策：一期范围（本地账号登录、打印/电子签章/企业微信二期）、设计器**自研（dnd-kit）**、运行时渲染器与设计器共用组件库。
> 修订记录：2026-12-07（七）。A 组决策：字段类型与存储规则定稿——多值一律 PG 数组列；number 默认 NUMERIC(16,2) 字段级可配；region 存叶子 code；定位/富文本/附件/流水号一期，公式/评分/统计二期。
> 修订记录：2026-12-07（八）。A 组决策：实体表 schema 变更——publish 自动执行（PG 事务性 DDL，事务内 DDL + 元数据，dry-run 预览，advisory lock 防并发，独立 DDL 账号）；只增不删，改名/类型变更 = 新列 + 搬迁 + 停用旧列。
> 修订记录：2026-12-07（九）。B 组决策：仓库形态两新仓 `modelorg_api`(Go) + `modelorg_web`(React)；迁移文件随 Go 仓，deploy/ 各仓维护。
> 修订记录：2026-12-07（十）。B 组决策：上线方式为**一次性上线**（完全测试 + 回滚预案 + 上线演练兜底）。
> 修订记录：2026-12-07（十一）。B 组决策：**移动端 H5 与 admin 同批建设**（React 仓路由分流、响应式复用渲染器；企微端二期嵌工作台）。
> 修订记录：2026-12-07（十二）。B 组决策：用户来源**自建用户体系（手工 + Excel 批量导入）**，默认密码 + 首次登录改密，用户表预留多登录来源（本地/企微/SSO）。
> 修订记录：2026-12-07（十三）。B 组决策：文件存储用**七牛云 Kodo**（现有账号）；Go 侧 Storage 抽象（七牛 / MinIO / 本地），开发测试用本地或 MinIO。
> 修订记录：2026-12-07（十四）。B 组决策：**建 golden 测试基线**——阶段 0 起按参考项目域文档抽口径清单（限一期功能），diff 按缺陷管理。
> 修订记录：2026-12-07（十五）。B 组决策：规模指标——用户 ≤1000、峰值并发约 100、年新增约 1000 万行；PG 单实例 8C16G 起步，压测目标 TP95<1s，归档保留策略一期立项。
> 修订记录：2026-12-16（十九）。落地后台治理与流程保障：审计日志查询（`/system/logs`，仅超管）、用户 Excel 批量导入（模板 + 默认密码 + 首次登录强制改密）、流程超时提醒与审批回写周期对账（`POST /flow/reconcile` 手动补漏）。
> 本文整合 2026-12-06 实体化评审结论与 2026-12-07 技术栈决定，作为新系统（Go + React）的主方案；实体模组是其中的第一阶段能力。

## 一、背景与目标

参考项目：后端 ThinkPHP 8（`modelorg_oa_api`），前端 Vue 3（`modelorg_oa_web`），能力面完整——流程引擎（实例/节点/任务/意见/抄送/日志/超时/暂停/催办）、表单设计器、关联审批单、子表单、流水号、签名、数据联动、打印、签章、导入导出、PDF 签名、CRM 同步、SOP、会议、档案、门户、队列与定时任务。**仅作参考，不迁移其代码与数据。**

目标：全新构建一个 **Go（后端）+ React（前端）** 的新系统，把参考项目的**流程设计能力**（表单设计器、流程设计器、发起/审批运行等）在新栈上复刻实现，并叠加实体化低代码能力：
- 新系统可持续演进，实体化（实体模组）成为第一能力，流程设计与运行是其核心产品能力。
- 交付模式：**全新构建 → 完全测试 → 首次上线**；无存量数据、无迁移、无与参考项目的并行切换。
- 数据层：主库 **PostgreSQL**（零数据迁移）+ Redis；表名/字段命名沿用 `ya_` 小写下划线惯例（自建表，不复用参考项目表）。

**原则**
- **复刻不搬运**：老项目仅作口径参考（`AGENTS.md`、`agent-memory/` 域文档、Controller 注释即文档），流程设计等能力在 Go/React 上全新实现；不搬 PHP/Vue 代码、不迁数据。
- **独立交付**：新系统是独立产品——独立开发、独立测试、独立上线；参考项目不进新系统的发布依赖。
- **schema 契约沿用参考口径**：表单 `rule/options`、`formLinkConfig`、`validate/props/options`、`_fcTop` 语义照搬，保证设计器产出与接口契约与参考项目一致（老设计器产物心智模型可直接沿用）。
- **不重造轮子但也不继承包袱**：Gin/GORM 等成熟选型；form-create 属 Vue 专用不迁，React 侧另行选型（见第三节）。

## 二、参考项目能力盘点（参考面）

### 后端 `modelorg_oa_api`
| 类别 | 内容 | 规模 |
| --- | --- | --- |
| 控制器 | `app/admin/controller/`：archive / cell / common / content / crm / file / flow / meeting / message / pdx / portal / seal / setting / sop / system / task | 18 个业务包 |
| 流程引擎 | `app/common/service/flow/*`：实例引擎、节点事件、任务、意见、抄送、超时、暂停、催办、附件（多服务）、打印（多服务）、签章、导入导出、数据联动、字段级 KV 与变更审计 | 50+ Service |
| 业务域 | CRM 同步（含 `ya_sync_run` 水位/锁纪律）、SOP、会议、档案、门户、消息、签章、文件 | 多包 |
| 队列 | `app/job/*`：AccountTemporaryPassword / BestSignCallback / DeliverySms / EsignStart / FileExport / FlowExport / QueueJob | 7 个 Job（think-queue） |
| 定时任务 | `app/command/*` | 若干 |
| 事件/监听 | `app/event` / `app/listener` | 若干 |
| 通用基建 | JWT 鉴权、`ya_system_menu` 菜单/角色权限、`LogService` 字段级审计、通用列表筛选协议、IP 限流 | 复用标准 |

### 前端 `modelorg_oa_web`
| 类别 | 内容 |
| --- | --- |
| 业务视图 | archive / cell / crm / file / flow / meeting / message / pdx / portal / seal / setting / sop / system |
| 设计器 | LogicFlow 流程设计器（`src/components/workflow/flowDesign/index.vue`）、form-create 三栏表单设计器 |
| 运行端 | 填单/审批工作台、详情页、打印预览、签章工作台、统计（echarts）、移动 H5 / 企业微信（@wecom/jssdk） |
| 基建 | Vue 3 + Vite + Pinia + Element Plus + axios + TS/JS 混合 |

## 三、目标技术栈

### 后端（Go）
| 项 | 选型 | 说明 |
| --- | --- | --- |
| 语言/框架 | Go 1.22+ / Gin | 单体优先，按 domain 分包（flow/object/system/crm/...），二期再拆微服务 |
| ORM | GORM（静态表）+ 自研 schema/DDL 生成（实体动态表） | 动态表不依赖 GORM Migrator，自研类型映射（沿用已评审映射） |
| 迁移 | golang-migrate | 沿用 `database/*.sql` 每变更一文件的纪律 |
| 数据库 | PostgreSQL 17/18（pgx 驱动，GORM postgres 方言） | 新系统唯一主库；pg_trgm 模糊检索、非阻塞 ADD COLUMN、复杂报表 SQL |
| 队列 | Asynq（Redis） | 替代 think-queue，7 个 Job 逐一移植 |
| 缓存 | go-redis | 元数据缓存 + 锁（CRM 同步锁纪律照搬） |
| 认证 | JWT（新系统自建） | 新系统独立签发与校验，用户体系全新初始化；不与参考项目互认（见第十节） |
| 导入导出 | excelize | 替代 phpspreadsheet/openspout |
| 文件存储 | 七牛云 Kodo（Go SDK） | `Storage` 抽象接口：七牛 / MinIO / 本地三实现；附件、导入导出临时文件、打印产物（二期） |
| 日志/审计 | zap + 自研审计写入 | 对齐 `ya_system_log` 字段级审计口径 |
| 测试 | testify / sqlmock | 各自 `test/` 隔离目录，纪律对齐现有 AGENTS.md |
| PDF/打印 | 二期 | 一期不做；二期启动前选型（A3），tcpdf/fpdi 模板复刻成本高，需 PoC |
| 检索 | Elasticsearch 二期 | 一期列表查询走 PG 索引（pg_trgm 支持 LIKE/模糊） |

**自建 PostgreSQL（一期单实例，主备二期）**
- 一期：单实例自建（沿用现有 `deploy/` Docker Compose 方式交付），不引入 Patroni/etcd/流复制/PgBouncer，控制复杂度；规格 **8C16G + SSD 起步**（≤1000 用户、峰值并发约 100、年新增约 1000 万行；3 年容量规划磁盘预留）。
- 数据生命周期：年新增 1000 万行级别，**归档/保留策略一期立项**（日志、消息、历史流程实例按保留期归档），防止大表无限膨胀。
- 备份：**系统内不开发备份功能**，由部署层工具承担——pg_dump/pgBackRest 经系统 cron 或运维平台定时执行 + WAL 归档（`archive_mode=on`）支持 PITR；恢复步骤文档化并演练一次，作为单点风险的对冲。
- 监控：pg_exporter（或自写采集 pg_stat_activity / pg_stat_statements）+ 基础告警；慢查询巡检脚本。
- 二期再评估：业务量上来或对可用性有要求时，加流复制备机 + Patroni 自动切换 + PgBouncer；切换对应用无感的方案届时再补。
- 安全：PG 只绑内网，业务账号最小权限，禁止超级用户跑业务连接。

### 前端（React）
| 项 | 选型 | 说明 |
| --- | --- | --- |
| 脚手架 | Vite + React 18 + TypeScript | 新代码统一 TS |
| UI | antd + @ant-design/pro-components | ProTable 可编辑表格支持行内编辑（用户核心诉求） |
| 状态/请求 | Zustand + TanStack Query + axios | 对齐现有响应契约 `{code,msg,data}` |
| 流程设计器 | LogicFlow | 框架无关、官方支持 React；schema 契约沿用参考项目口径 |
| 表单/实体设计器 | **自研（已定）** | dnd-kit 三栏设计器 + 共用运行时渲染器；保底点选式 v1 |
| 行内编辑 | ProTable 可编辑表格 v1；数据量大评估 AG Grid React | 单格 patch + 乐观锁 |
| 统计 | echarts（React 版） | 二期跨实体报表 |
| 关系/组织图 | 自绘 SVG（现有 org-chart 思路）或 react-flow | 实体关系图 |
| 移动 H5 | 同一 React 仓按路由分流 | @wecom/jssdk 有 React 用法，与 admin 同批构建 |

## 四、目标架构

```
浏览器（React SPA：admin + H5 路由分流）
        │ HTTPS / 同域子路径或独立子域（过渡期与老 Vue 仓共存）
        ▼
Go 单体服务（Gin）
   ├─ middleware：JWT / 菜单权限 / 限流 / 审计
   ├─ domain：system │ object │ flow │ crm │ sop │ meeting │ archive │ ...
   │            ├─ handler（等价 Controller：收参/校验/组装 field_options/返回）
   │            ├─ service（等价业务 Service：事务/鉴权/审计）
   │            └─ schema（实体动态表 DDL 生成）
   └─ infra：postgres │ redis │ asynq │ oss │ es(二期)
        │
        ▼
PostgreSQL（新系统唯一数据源；无存量数据、零迁移）＋ Redis（共享）
```

- 开发/测试期：新系统独立部署、独立 PG 库；无存量数据迁移，上线即首次投产。
- 手写复杂业务：直接读写物理表，不绕元数据（与实体方案一致）。

## 五、交付模式（关键决策）

1. **全新构建**：在独立仓库以 Go + React 构建新系统全部能力（系统权限、实体模组、流程设计/运行、业务功能），老项目仅作口径参考，开发/测试期间完全隔离。
2. **环境隔离**：新系统使用独立开发/测试/生产环境与 PG 库（测试数据）；测试环境与生产同构（规模可缩小）。
3. **完全测试前置**：上线唯一门槛是「完全测试矩阵」（见第六节）全部通过；以参考项目流程/表单口径建立 golden 用例，行为差异即缺陷。
4. **首次上线**：无切换、无数据迁移；上线内容 = 基础数据初始化（用户/部门/菜单/权限）→ 发布 → 观察。
5. **回退预案**：新系统自身版本回滚（应用回滚 + PG 备份恢复，备份由部署层工具承担）；不依赖参考项目。
6. **参考项目不随新系统维护**：只作为口径与产品参考，不进入新系统的发布依赖。

## 六、完全测试矩阵（上线前置条件）

| 层 | 手段 | 覆盖重点 |
| --- | --- | --- |
| 单元/集成 | Go：testify + sqlmock；React：vitest | Service 分支：流程状态机、DDL 发布、权限过滤（记录级/字段级）、乐观锁、选值回写、**审批回写幂等与对账** |
| 接口契约 | Go httptest + 契约用例 | 响应体 `{code,msg,data}`、错误码与文案对齐参考项目口径、field_options 组装 |
| E2E | Playwright | 设计器（表单/实体/流程）、填单、审批全链路、行内编辑、打印、签章工作台 |
| 回归对照 | 参考项目口径 golden 基线 | 流程/表单每条口径一条用例；复刻行为 diff 即缺陷，入库管理 |
| 数据一致性 | 对账任务 | 初始化/导入数据校验；KV 与 change 审计口径一致；并发场景无脏写 |
| 性能 | 压测（并发发起/审批/列表/导入导出） | 峰值并发约 100，列表/审批 **TP95 < 1s**、导入导出分钟级；慢查询核对、索引生效 |
| 安全 | 越权用例 | 字段白名单、记录级可见范围、JWT 互认、回调验签、导出脱敏 |
| 演练 | 上线演练 | 发布与回滚脚本预演（含基础数据初始化计时） |
| UAT | 业务方场景验收 | 按业务流程走查并签字确认 |

- 测试用例入库：Go `test/` + React `test/`（按各自 AGENTS.md 隔离目录纪律）。
- 缺陷闭环：golden 对照差异按缺陷管理，判定「新系统改」还是「参考口径本身需调整」，口径修正同步更新参考文档。

## 七、实体模组（新栈第一能力）

**命名**：概念「实体 Entity」（弃用「对象/DataObject」）；Go 侧 `app/admin/controller/entity/`（`Entity.php` / `Field.php` / `Relation.php` / `Layout.php` / `Data.php` / `Acl.php`）、`EntityService`（元数据与发布）、`EntityDataService`（记录读写）；元数据表 `ya_entity*`，动态数据表 `ya_entity_{api_name}`。

**元数据 5 表**（PG；JSON 只用于配置，不用于业务数据）
- `ya_entity`：name（中文名）/ api_name（唯一、发布后不可改、软删后不复用同名）/ title_field / acl_mode（private|dept|all）/ acl_uid_json / status（0 草稿/1 已发布/2 已下架）/ version / **labels_json（中文翻译与多语言文案）** / **is_system（0 普通 / 1 流程私有，不出现在实体列表，仅流程引用）**。
- `ya_entity_field`：每行一个字段**定义**：field/type/label/validate_json/options_json/props_json/default_source（沿用语义）/sort/status（1 启用/0 停用）+ **labels_json（字段中文翻译）**；**v1 类型白名单（19 种，见下方映射表）**：input/textarea/richtext/number/date/datetime/time/select/radio/switch/checkbox/member/department/region/location/serial/attachment（含图片、签名子类型）/lookup/masterDetail；系统标准字段：id/title/owner/owner_dept/status/is_deleted/create_uid/create_time/update_uid/update_time；**废弃字段级 parent_id 子表建模**（子表一律实体级 relation）。
- `ya_entity_relation`：type（lookup/master_detail）、field_id、relation_name、inverse_relation_name、cascade_delete；**配置一律 JSON**：field_filters_json / display_fields_json / title_field / writeback_json（**选值回写**，事件回写二期）。
- `ya_entity_layout`：layout_type（new/detail/list/mobile）、schema_json + schema_version、business_type_ids_json/role_ids_json（二期生效）、is_default（每实体每类型至多一个默认布局）。
- `ya_entity_acl`：entity_id/role_id/can_view/can_create/can_edit/can_delete（无行=不限制角色）。

**数据落库与建表（配置驱动）**
- **一实体一物理表** `ya_entity_{api_name}`：按 `ya_entity_field` 配置生成 DDL 建表/加列，**字段映射真实列，业务数据不用 JSON**；lookup 字段落 `{field}_id` 列（BIGINT + 索引）；主从子表带系统列 `master_id`。
- publish 由 Go 端自动执行：**单事务内完成 DDL + 元数据写入**（PG DDL 事务性，失败整体回滚）；`CREATE TABLE IF NOT EXISTS` / `ADD COLUMN`；`ADD COLUMN` 为元数据级操作、不阻塞读写；发布前 dry-run 生成预览 SQL；同一实体用 `pg_advisory_xact_lock` 防并发发布；独立 DDL 账号（与业务账号分离）；同变更落盘 `database/*.sql` 底账（仓库纪律）。
- 字段数 >200 提示、硬上限 500（PG 1600 列限制内留余量）；未建模字段走配置加列，**不设 JSON 兜底列**。
- **JSON 边界**：JSON 仅用于元数据——字段定义（validate/options/props）、关联关系配置（过滤/显示/回写）、中文翻译（labels）；**不用于实体业务数据**。
- 读写统一 `EntityDataService`（Go service），事务/鉴权/审计一致；手写复杂业务直接读写物理表，不绕元数据。

**schema 变更纪律（已定）**：字段停用 = 隐藏 + 不可写 + **列保留**；字段改名 = 新列 + 数据搬迁脚本 + 旧列停用；类型变更默认禁止直接改，走「新列 + 搬迁 + 停用旧列」；实体下线/软删只改 `status`，表和列保留。

**字段 → 列类型映射（已定）**
| 字段类型 | 列类型 | 备注 |
| --- | --- | --- |
| input | VARCHAR(255) | 手机/邮箱/URL 等为 input 子类型（props 配格式与校验） |
| textarea | TEXT | |
| richtext | TEXT | HTML 文本 |
| number | NUMERIC(p,s) | 字段级配整数位/小数位，默认 NUMERIC(16,2) |
| date / datetime / time | DATE / TIMESTAMPTZ / TIME | 统一 TIMESTAMPTZ |
| select / radio | VARCHAR(64) | 存选项 value |
| switch | BOOLEAN | |
| checkbox | VARCHAR(64)[] | PG 数组列（GIN 索引可选） |
| member / department | 单选 BIGINT；多选 BIGINT[] | |
| region | 单选 VARCHAR(64)（叶子 code）；多选 VARCHAR(64)[] | 中文名由后端翻译，不落冗余 |
| location | `{field}_lng` / `{field}_lat`，NUMERIC(10,6) | 两列，不引 PostGIS |
| serial | VARCHAR(64) | `ya_entity_serial` 计数生成 |
| attachment / signature | BIGINT[]（附件记录 id） | signature 为 attachment 子类型 + 专属展示组件 |
| lookup | BIGINT（`{field}_id`，带索引） | |
| masterDetail | 从实体表 + 系统列 `master_id` | |

**不落库 / 后置**：分隔线、说明文本、二维码、统计汇总为布局或查询时计算，不产生列；数据联动、显隐逻辑是字段属性（存 props JSON）；公式字段与评分二期（公式用 PG generated column 或提交时计算）。

**权限**
- 认证复用 JWT；实体级走 `ya_entity_acl`；记录级按 acl_mode + owner/owner_dept；字段级服务端白名单过滤（防手写代码/导出绕过）；审计写 `ya_system_log`（Go 实现同口径）。

**布局与设计器（React）**
- form-create 不迁；**dnd-kit 自研（已定）**：架构 = 运行时渲染器（schema 渲染字段/校验/默认值）+ 拖拽 + 属性面板，两者共用组件库；三栏交互参考 form-create 设计器；布局 tab 新建/详情/列表/移动；列表 schema 含「可编辑列」标记；保底：工期紧张时 v1 先做点选式。

**关系**
- lookup：`{field}_id` 物理列，选择弹窗走实体侧协议（不带 source_flow_id），选值回写提交时事务内执行。
- master_detail：从实体独立建表 + 系统列 `master_id`，主从同事务新建，cascade_delete 级联。
- 关系图：`relation/graph` + React 端渲染。

**行内编辑（用户核心诉求）**
- 列表单元格点击即改：ProTable 可编辑表格；单格 patch（局部字段更新）+ `update_time` 乐观锁防并发覆盖；服务端字段级白名单 + 记录级权限 + 校验 + 审计后落库。

**导入导出**：excelize；模板列 = 实体字段，按字段白名单导出。

## 八、流程引擎复刻要点（参考老项目口径，最高风险模块）

- **表单来源：双入口、单存储（核心决策）**
  - 入口一「自建表单」：设计器里设计表单 = 自动生成**流程私有实体**（`is_system=1`，隐藏于实体列表）+ new 布局，流程绑定该实体；产品上仍是「快捷设计表单」入口。
  - 入口二「引用实体表单」：直接绑定已有实体 + 实体 new 布局，创建流程。
  - 两种入口产物的**表单数据统一落实体表**（真实列）；流程实例表只存流程运行数据 + `entity_id / record_id` 引用，**不再存 JSON 表单数据**；详情/打印/导出统一由实体数据链路提供（复用实体详情布局）。
- **口径蓝本**：参考 `FlowInstanceEngineService` 等 50+ Service 与 `agent-memory/` 域文档；状态机（instance 0 草稿/1 审批中/2 已通过/3 退审/4 已关闭）、节点/任务/意见/抄送/日志/超时/暂停/催办按参考口径复刻；错误提示文案一致。
- **schema 契约沿用**：`rule/options`、`formLinkConfig`、`_fcTop`、`DEFAULT_VALUE_SOURCE_*` 语义照搬，schema 与契约零转换。
- **字段级变更审计**：实体记录变更走统一审计（对照参考项目 LogService 口径）；流程维度 KV 冗余表（参考项目 `ya_flow_instance_form_data`）不再需要，数据已落真实列。
- **审批回写（一期核心）**：通过/驳回/关闭回写实体；**幂等键（instance_id + 事件 + version）+ 可重试 + 对账任务**；实体生命周期（正常/停用/归档）与流程审批状态**解耦**，审批状态作为关联实例集合的派生视图，不落实体列（避免多流程绑同一实体的状态竞争）。
- **权限叠加**：流程动作走节点权限，数据读写走实体 acl，**叠加取严**；驳回修改环节校验发起人对实体的可编辑权限。
- **子表单统一**：一律 masterDetail（从实体表）；children 仅作布局层「子表展示组件」，不承载存储。
- **附件/签章**：Go SDK 对接；本地 PDF 签名、外部签署平台（BestSign/Esign 回调）按参考项目交互复刻，回调签名校验先行联调。
- **打印/PDF 模板**：一期不做；二期按「实体 + 场景」口径实施（A3 方案，见第十三节）。
- **导入导出**：模板系统列 + 字段列语义对齐；数据源为实体表；异步任务走 Asynq。
- **产品引导**：新建流程默认「引用实体」，快捷表单入口内部即私有实体路径；两种入口用户可见，数据只有一套。

## 九、新系统功能范围（参考老项目模块取舍）

| 优先级 | 功能 | 说明 |
| --- | --- | --- |
| P0 | 系统权限（用户/部门/菜单/角色/日志） | 全新初始化，一切前置 |
| P0 | 流程设计/运行（表单设计器 + 流程设计器 + 发起/审批/节点/任务/抄送/日志/超时/暂停/催办） | 复刻参考项目核心能力 |
| P0 | 实体模组（见第七节） | 新系统第一能力 |
| P1 | 附件 / 导入导出 / 站内消息 / 队列 / **移动端 H5（同批，响应式）** | 流程配套能力；移动端复用 Web 渲染器 |
| P2 | 打印/PDF、电子签章、企业微信能力（扫码登录/工作台/待办日程/消息推送） | 二期 |
| P3 | 参考项目其他业务（crm/sop/会议/档案/门户/日程等） | 不进一期，按产品规划另行确认 |

## 十、开发与上线（全新系统）

- **开发/测试期隔离**：新系统独立仓库、独立 PG 库与测试数据；模块间不双写。
- **首次上线**：无切换、无数据迁移；内容 = 基础数据初始化（用户/部门/菜单/权限）→ 发布 → 观察；初始化脚本提前演练，目标分钟级。
- **登录**：新系统自建登录（Go 签发 JWT），用户体系全新初始化；不与参考项目互认。
- **菜单/权限权威**：全新初始化于 PG；菜单/角色结构参考老项目配置。
- **回退**：新系统版本回滚（应用回滚 + PG 备份恢复，备份由部署层工具承担）；不依赖参考项目。
- **稳定期**：观察期（1-2 周）无重大缺陷后进入常态化迭代。
- **发布纪律**：沿用 `syj → master` 流程；Go 仓库同步建立 AGENTS.md（严格类型、事务、审计、防御性编程精神对齐现行硬规则）。

## 十一、实施阶段与排期（4-5 人参考）

| 阶段 | 内容 | 验收 |
| --- | --- | --- |
| 0 基建（2-3 周） | Go/React 两新仓脚手架、登录/用户/部门/菜单全新实现、响应契约统一、CI、审计、**golden 口径清单（读参考项目域文档）** | 新仓可登录、菜单正确、审计落库、口径清单初版 |
| 1 实体模组（5-6 周） | 元数据 5 表 + 配置驱动建表 + 记录 CRUD/查询 + 权限 + 运行时渲染器 + 三栏设计器（dnd-kit 自研）+ 列表行内编辑 + lookup | 实体创建/发布/下线、行内编辑、字段权限生效（见第七节） |
| 2 流程核心（4-6 周） | 表单双入口（自建=私有实体 / 引用实体）+ 发起/审批/节点/任务/意见/抄送/日志/超时/暂停/催办 + 审批回写（幂等）+ React 工作台（LogicFlow） | 双入口可用、与参考项目流程口径复刻一致、回写对账无脱节 |
| 3 流程外围（2-3 周） | 附件 / 导入导出 / 站内消息 | 附件与导入导出回归通过 |
| 4 业务功能扩展（3-4 周/模块） | 按新系统功能范围扩展（参考 crm/sop/会议/档案/门户等模块取舍） | 参考口径验收 |
| 5 收口（2-3 周） | 队列/定时任务全量归 Go、附加服务（打印微服务若选型命中）就绪、测试环境同构 | 新系统功能面完整，可进入测试阶段 |
| 6 完全测试与验收（4-6 周） | 测试矩阵逐项执行（见第六节）：golden 回归对照、压测、安全、演练、UAT | 全部用例通过、UAT 签字 |
| 7 首次上线与观察期（1-2 周） | 基础数据初始化 + 发布、回滚预案待命、观察 | 观察期无重大缺陷 |

合计：完整周期 **9-12 个月**（4-5 人）；设计器选型、打印方案与团队规模影响显著。

## 十二、风险与对策

| 风险 | 等级 | 对策 |
| --- | --- | --- |
| 首次上线/大爆炸上线 | 高 | 完全测试矩阵 + golden 基线 + 回滚预案 + 上线演练先行 |
| 打印/PDF 模板复刻 | 高（二期） | 二期启动前 PoC（Go PDF 库 / 微服务过渡 / 商业库）；一期不受影响 |
| 表单设计器自研工期 | 高 | 已定 dnd-kit 自研；与运行时渲染器共用组件库；保底点选式 v1；schema 契约不变兜底 |
| 外部签章平台 SDK/回调 | 中 | 尽早联调；回调验签先行 |
| 审批回写与实体状态一致性 | 中 | 幂等键（instance_id+事件+version）+ 可重试 + 对账任务（阶段 2 内建） |
| 上线窗口基础数据初始化 | 中 | 初始化脚本幂等 + 预演 + 回滚预案 |
| 团队技能跃迁（PHP→Go） | 中 | Go 编码纪律文档先行；参考老项目实现结对复刻 |
| 性能预期 | 中 | 瓶颈在 PG 与外部平台；PG 提供更强查询/索引能力，但索引与查询设计照旧 |

## 十三、决策清单（已定 / 待拍板）

**已定（不再重复讨论）**
- 全新产品、Go + React、参考项目仅作口径参考。
- PostgreSQL 自建单实例（主备二期）；备份由部署层工具承担，系统内不做。
- 无存量数据、无迁移；完全测试通过后首次上线。
- 概念命名「实体 Entity」；配置驱动建表、一实体一物理表、业务数据真实列。
- JSON 仅用于元数据（字段定义、关联关系配置、中文翻译）；不用于业务数据。
- 流程表单**双入口单存储**：自建表单 = 流程私有实体（`is_system=1`）；引用实体 = 绑定已有实体 + new 布局；数据统一落实体表，实例不再存 JSON 表单数据。
- 实体生命周期与流程审批状态**解耦**；审批回写幂等（instance_id + 事件 + version）+ 可重试 + 对账，一期做。
- 权限叠加取严（流程动作走节点权限、数据读写走实体 acl）；子表单统一 masterDetail；打印模板绑「实体 + 场景」。
- **一期功能范围（A1）**：系统权限 + 实体模组 + 流程设计/运行（双入口）+ 附件/导入导出/站内消息；**本地账号登录**；打印/PDF、电子签章、企业微信能力（含扫码登录）、crm/sop/会议/档案/门户均二期或不进一期。
- **设计器（A2）**：dnd-kit 自研，三栏设计器与运行时渲染器共用组件库；保底点选式 v1。
- **字段类型与多值存储（A3）**：19 种落库类型（见第七节映射表）；多值一律 PG 数组列；number 默认 NUMERIC(16,2)、字段级可配；region 存叶子 code；定位/富文本/附件/流水号/签名（attachment 子类型）一期；公式/评分/统计二期。
- **schema 变更（A4）**：publish 自动执行（单事务 DDL + 元数据、dry-run 预览、advisory lock、独立 DDL 账号）；只增不删，停用保留列，改名/类型变更 = 新列 + 搬迁 + 停用。
- **仓库形态（B1）**：两个新仓 `modelorg_api`(Go) + `modelorg_web`(React)；`database/*.sql` 迁移随 Go 仓，`deploy/` 各仓维护。
- **上线方式（B2）**：一次性上线；完全测试矩阵 + golden 基线 + 回滚预案 + 上线演练兜底。
- **移动端（B3）**：移动 H5 与 admin 同批建设（路由分流 + 响应式复用）；管理功能仅 PC；企微端二期嵌工作台。
- **用户与初始化（B4）**：自建用户体系，手工建 + Excel 批量导入（默认密码 + 首次登录改密）；用户表预留多登录来源；初始化脚本幂等（部门→角色→用户→菜单→系统设置）。
- **文件存储（B5）**：七牛云 Kodo（现有账号）；Storage 抽象接口（七牛 / MinIO / 本地三实现），开发测试用本地或 MinIO。
- **测试基线（B6）**：建 golden——阶段 0 起按参考项目域文档抽口径清单（范围限一期功能），diff 按缺陷管理。
- **规模指标（B7）**：用户 ≤1000、峰值并发约 100、年新增约 1000 万行；PG 单实例 8C16G 起步，压测目标 TP95<1s，归档保留策略一期立项。

**待拍板 A：架构 / 排期（剩余）**
- A5 **打印/PDF 方案（二期前定即可）**：Go 重写（选库 PoC）vs 保留 PHP 打印微服务过渡 vs 商业 PDF 库。

**待拍板 B：交付 / 运营** —— 已全部拍定，无剩余项。

## 十四、明确不做 / 后置

- 二期：打印/PDF、电子签章、企业微信能力（扫码登录/工作台/待办日程/消息推送）、Elasticsearch 检索、微服务拆分、多场景列表、业务类型启用、事件回写、移动端原生（uni-app）重写。
- 不引入 `__c` 后缀、实体配额、预设/自定义实体割裂、商业化限制（延续实体化评审口径）。
