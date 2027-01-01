# ModelOrg API（Go）

全新系统后端：Go + Gin + GORM + PostgreSQL。

## 本地启动

1. 准备 PostgreSQL（见 `.env.example`），执行：

   ```bash
   createdb modelorg
   ```

2. 配置环境变量：`cp .env.example .env`（本地开发可保持默认；首次启动自动执行迁移并创建超级管理员 `admin / admin123`）。

3. 启动：

   ```bash
   make dev
   ```

   `make dev` 会监听 Go 源码和迁移 SQL，修改后自动重新编译并重启后端。
   不需要热重载时可使用 `make run`。

4. 冒烟：

   ```bash
   curl http://127.0.0.1:8080/api/v1/health
   curl -X POST http://127.0.0.1:8080/api/v1/auth/login \
     -H 'Content-Type: application/json' \
     -d '{"username":"admin","password":"admin123"}'
   ```

## 目录

```text
cmd/server            入口
internal/config       环境变量配置
internal/database     PG 连接 + 迁移执行器
internal/model        GORM 模型（ya_ 前缀、单数表名）
internal/service      业务 Service
internal/handler      请求入口（收参/调 Service/组装响应）
internal/middleware   JWT 鉴权等
internal/audit        字段级审计（ya_system_log）
internal/pkg          通用小件（response / jwt）
internal/database/migrations/*.sql  迁移文件（启动自动执行）
test/                 临时测试（不入库）
```

## 约定

- 响应契约 `{code, msg, data}`；`code=0` 成功。
- 表名前缀 `ya_`，单数命名，小写下划线。
- 实体（Entity）动态表与 DDL 发布已落地（阶段 1）：元数据在 `ya_entity*`，业务数据在 `ya_entity_{api_name}` 物理表（真实列，JSON 仅元数据）。

## 管理与应用边界

- 管理端 API 统一位于 `/api/v1/admin/*`，并由后端按数据库当前用户状态校验超级管理员；
  JWT 中的角色声明不能绕过已撤销的管理权限。
- 实体配置在 `/api/v1/admin/entities`，流程配置在 `/api/v1/admin/flows`，
  用户/部门/角色/菜单/日志在 `/api/v1/admin/system`。
- 应用运行保留 `/api/v1/entity/:id/data...`、`/api/v1/flow/instances...` 与流程发起接口。
  实体和流程目标必须已发布；普通用户还需拥有角色授予的对应应用菜单。
- 菜单使用 `target_type`、`target_key`、`target_id` 描述目标，`path` 由后端派生；
  `/api/v1/menus` 返回过滤后的应用菜单，`/api/v1/admin/system/menus` 返回完整配置树。
- 旧配置接口保留为仅超管可用的兼容别名：实体配置 `/api/v1/entity*`、流程配置
  `/api/v1/flow/definitions*`、系统管理写操作 `/api/v1/users|depts|roles|menus|logs*`；
  应用端只读 `GET /api/v1/users`、`GET /api/v1/depts`、`GET /api/v1/menus` 保留为登录态运行入口。

## 实体模组 API

管理端配置（`/api/v1/admin/entities`，仅超管）：

```text
POST   /api/v1/admin/entities                    创建实体（草稿）
GET    /api/v1/admin/entities                    实体配置列表
GET    /api/v1/admin/entities/:id                实体配置详情（字段/关系/布局/权限）
PUT    /api/v1/admin/entities/:id                更新元数据
POST   /api/v1/admin/entities/:id/publish        dry_run=true 预览 DDL / false 执行发布
POST   /api/v1/admin/entities/:id/offline        下架（表与列保留）
GET    /api/v1/admin/entities/import-template    下载实体定义导入模板（xlsx）
POST   /api/v1/admin/entities/import/preview     解析 xls/xlsx/csv 并返回实体字段预览
POST   /api/v1/admin/entities/import             确认导入（可提交预览修改），原子创建实体及全部字段
POST   /api/v1/admin/entities/:id/templates      从源实体保存实体模板
POST   /api/v1/admin/entities/:id/copy/preview   预览结构复制的编码冲突和关系重绑定
POST   /api/v1/admin/entities/:id/copy           复制结构并生成草稿实体
GET    /api/v1/admin/entity-templates            实体模板列表
GET/DELETE /api/v1/admin/entity-templates/:templateId 模板详情 / 删除模板
POST   /api/v1/admin/entity-templates/:templateId/instantiate/preview 预览模板实例化
POST   /api/v1/admin/entity-templates/:templateId/instantiate 按模板生成草稿实体
POST   /api/v1/admin/entities/:id/fields         新增字段（已发布实体即时加列）
PUT    /api/v1/admin/entities/fields/:fieldId    编辑字段（已发布禁改类型/多值/字段名）
POST   /api/v1/admin/entities/fields/:fieldId/disable  停用字段（列保留）
GET/PUT /api/v1/admin/entities/:id/layouts/:layoutType 读取/保存布局（new/detail/list/mobile）
```

应用端运行（登录态；目标实体需已发布，普通用户还需对应实体或已发布流程菜单）：

```text
GET    /api/v1/entity/:id                        运行态实体元数据
GET    /api/v1/entity/:id/layouts/:layoutType    运行态布局
GET/POST /api/v1/entity/:id/data                 记录列表 / 新建
GET/PUT/DELETE /api/v1/entity/:id/data/:dataId   详情 / 更新（乐观锁）/ 软删除
GET    /api/v1/entity/:id/export                 导出 xlsx
GET    /api/v1/entity/:id/import-template        下载导入模板
POST   /api/v1/entity/:id/import                 导入 xlsx/csv
```

兼容别名（仅超管）：旧实体配置接口 `/api/v1/entity`（创建/列表）、`PUT /api/v1/entity/:id`、
`POST /api/v1/entity/:id/publish|offline`、`/api/v1/entity/:id/fields`、
`/api/v1/entity/fields/:fieldId`（编辑/停用）与 `PUT /api/v1/entity/:id/layouts/:layoutType`；
`GET /api/v1/entity/:id` 及其布局/数据接口是应用端运行路由，不作为旧配置别名。

```text
POST/GET /api/v1/entity                  旧实体创建/列表（兼容别名，仅超管）
PUT    /api/v1/entity/:id                旧实体编辑（兼容别名，仅超管）
POST   /api/v1/entity/:id/publish        兼容别名（仅超管）
POST   /api/v1/entity/:id/offline        兼容别名（仅超管）
POST   /api/v1/entity/:id/fields         兼容别名（仅超管）
PUT    /api/v1/entity/fields/:fieldId    兼容别名（仅超管）
POST   /api/v1/entity/fields/:fieldId/disable  兼容别名（仅超管）
PUT    /api/v1/entity/:id/layouts/:layoutType  兼容别名（仅超管）
```

要点：实体字段类型 22 种，覆盖表单设计器全部 33 个数据/布局控件；`lookup` 落 `{field}_id` 并批量解析展示标题；`masterDetail` 走从实体表 + `master_id`；
发布引擎单事务 DDL + 元数据、`pg_advisory_xact_lock` 防并发，独立 DDL 账号用 `DDL_DB_*` 配置（未配回退业务连接，仅限开发）；
行内编辑单格 patch + `update_time` 乐观锁。

布局 `schema_json.fields` 保存字段顺序、显隐与宽度（`full|half|third`）；`schema_json.components` 与 `schema_json.events` 保存页面组件和 UI 事件。保存时校验实体字段白名单并记录字段级审计。

实体模板只保存选中的字段、选项、关系、布局、规则和共享视图等设计元数据，不保存业务记录、运行或实例 ID、发布状态及原角色授权。模板实例化和结构复制都先预览 API 编码冲突、未映射关系、主从归属、聚合来源和布局/规则依赖；跨实体关系必须通过 `relation_targets` 重新绑定，成功后生成不向应用开放的草稿实体。

## 流程模组 API（阶段 2）

```text
POST   /api/v1/admin/flows/definitions            创建流程（reference 引用实体 / self 自建私有实体表单）
GET    /api/v1/admin/flows/definitions            管理端流程列表
GET/PUT /api/v1/admin/flows/definitions/:id       详情 / 基础信息
PUT    /api/v1/admin/flows/definitions/:id/design  事务保存表单/填单/流程设计
PUT    /api/v1/admin/flows/definitions/:id/nodes   保存节点（start/approval/cc/condition/end）
POST   /api/v1/admin/flows/definitions/:id/publish|offline  发布 / 下架
GET    /api/v1/admin/flows/definitions/:id/versions          流程设计版本历史
GET    /api/v1/admin/flows/definitions/:id/versions/:versionId  读取完整设计快照
POST   /api/v1/admin/flows/definitions/:id/versions/:versionId/rollback  恢复历史版本
POST   /api/v1/admin/flows/reconcile              手动触发流程回写对账补漏（仅超管）
GET    /api/v1/flow/definitions                   应用端已发布流程列表（菜单权限过滤）
GET    /api/v1/flow/definitions/:id               应用端已发布流程详情
POST   /api/v1/flow/definitions/:id/instances     发起（绑定已有记录或 data 新建记录，支持草稿）
GET    /api/v1/flow/instances                     列表（scope=all|todo|done|started|cc）
GET    /api/v1/flow/instances/:id                 实例详情（记录/节点/任务/意见/抄送/日志/权限）
POST   /api/v1/flow/instances/:id/tasks/:taskId/approve|reject  审批 / 驳回
POST   /api/v1/flow/instances/:id/submit|resubmit|withdraw|pause|resume|urge|close
POST   /api/v1/flow/instances/:id/comments|transfer             评论 / 转办
POST   /api/v1/flow/instances/:id/ccs/:ccId/read                抄送已读
```

要点：流程配置接口统一使用 `/api/v1/admin/flows/*`（旧 `/api/v1/flow/definitions/*` 配置接口及 `/api/v1/flow/reconcile` 为超管兼容别名）；创建、保存（有变化）、发布、恢复设计时自动生成包含基础信息、`settings_json`、表单设计、填单设置和流程设定的完整快照，草稿和下架状态可恢复，已发布状态只读；设计保存按规范化内容做幂等比较，内容未变化不新增版本、不重建运行节点且节点 ID 不变，实际变化才替换节点并生成版本。实例只存 `entity_id/record_id` 引用，表单数据统一落实体表；节点权限与实体 ACL 叠加；同节点多人任务全部通过后推进；条件分支按 `condition_json` 走 `next_node_key/else_node_key`；回写按 `(instance_id,event,version)` 幂等；状态机 0 草稿 / 1 审批中 / 2 通过 / 3 退审 / 4 关闭。

## 支撑能力 API（阶段 3）

```text
POST   /api/v1/attachments                 上传（multipart file，可带 entity_id/record_id）
GET    /api/v1/attachments/:id             下载文件流
GET    /api/v1/attachments                 按 ids 或 entity_id/record_id 查询
GET    /api/v1/messages                    消息列表 / 未读筛选
GET    /api/v1/messages/unread-count       未读数
POST   /api/v1/messages                    发送消息
POST   /api/v1/messages/:id/read           标记已读（/messages/read-all 全部已读）
DELETE /api/v1/messages/:id                删除消息
GET    /api/v1/entity/:id/export           导出 xlsx（字段白名单 + can_view）
GET    /api/v1/entity/:id/import-template  下载导入模板
POST   /api/v1/entity/:id/import           导入 xlsx/csv（逐行校验，失败行汇总）
```

附件存储目录由 `ATTACHMENT_DIR` 配置（默认 `./uploads`）；流程任务生成、抄送、驳回与审批通过会自动写入站内消息（`biz_type=flow_instance`）。

## 系统管理 API（阶段 0 收口）

管理端接口统一为 `/api/v1/admin/system/*`（仅超管；后端按数据库当前用户状态校验，非超管返回 `code=403`）：

```text
GET/POST /api/v1/admin/system/users                     用户分页（keyword/dept_id/status）/ 新建
PUT/DELETE /api/v1/admin/system/users/:id               编辑 / 停用（不能停用自己或最后一个超管）
POST   /api/v1/admin/system/users/:id/reset-password    重置密码
GET    /api/v1/admin/system/users/import-template       下载用户导入模板（xlsx）
POST   /api/v1/admin/system/users/import                批量导入用户（file + default_password，逐行汇总）
GET/POST /api/v1/admin/system/depts                     部门列表 / 新建（含负责人 leader_uid）
PUT/DELETE /api/v1/admin/system/depts/:id               编辑 / 删除（有子部门或用户时拦截）
GET/POST /api/v1/admin/system/roles                     角色列表（含 menu_ids/user_count）/ 新建
PUT/DELETE /api/v1/admin/system/roles/:id               编辑 / 删除（绑定用户时拦截）
PUT    /api/v1/admin/system/roles/:id/menus             角色菜单授权（全量替换）
GET/POST /api/v1/admin/system/menus                     完整菜单树（含停用/下架目标）/ 新建
PUT/DELETE /api/v1/admin/system/menus/:id               编辑 / 删除（有子菜单时拦截）
GET    /api/v1/admin/system/logs                        审计日志分页筛选（仅超管）
```

应用端只读入口（登录态）：

```text
GET    /api/v1/menus                       当前用户可见的启用菜单树（目标必须可用，普通用户按角色授权 + 父级闭包）
GET    /api/v1/users                       人员选择列表（分页；当前仅要求登录态，不按超管限制）
GET    /api/v1/depts                       部门选择列表（当前仅要求登录态，不按超管限制）
GET    /api/v1/dashboard/summary           工作台聚合（已发布对象/流程、待办、未读、最近流程）
POST   /api/v1/auth/change-password        修改本人登录密码（校验原密码）
```

兼容别名（仅超管）：`/api/v1/users`（除 GET 外的写操作与导入）、`/api/v1/depts`（写操作）、
`/api/v1/roles*`、`/api/v1/menus`（写操作）、`/api/v1/logs`、`/api/v1/flow/reconcile`；
其中 `GET /api/v1/users`、`GET /api/v1/depts`、`GET /api/v1/menus` 保持为应用端只读入口。

```text
POST/PUT/DELETE /api/v1/users*             兼容别名（仅超管）
POST/PUT/DELETE /api/v1/depts*             兼容别名（仅超管）
GET/POST/PUT/DELETE /api/v1/roles*         兼容别名（仅超管）
POST/PUT/DELETE /api/v1/menus*             兼容别名（仅超管）
GET    /api/v1/logs                        兼容别名（仅超管）
POST   /api/v1/flow/reconcile              兼容别名（仅超管）
```

全部管理写操作仅超管可用（403），写操作落 `ya_system_log`；密码 bcrypt 存储且不回传。
`GET /auth/me` 返回 `must_change_password`：批量导入用户与管理员重置密码后为 `true`，用户改密成功后清零。

流程后台任务随服务启动（`WORKER_INTERVAL_SECONDS`，默认 60 秒）：扫描超时待办并发送提醒消息/写流程日志，同时执行回写对账幂等补漏。

golden 验收口径清单见 `docs/golden_checklist.md`。

阶段 2 / 3 前后端接口契约见 `docs/stage2_stage3_contract.md`。
系统管理接口契约见 `docs/system_contract.md`。

## 本地冒烟（无 root 免安装 PG）

```bash
mkdir -p /tmp/pg && cd /tmp/pg
apt-get download postgresql-18 postgresql-client-18 libpq5
for f in *.deb; do dpkg-deb -x "$f" .; done
export PATH=/tmp/pg/usr/lib/postgresql/18/bin:$PATH
export LD_LIBRARY_PATH=/tmp/pg/usr/lib/x86_64-linux-gnu
initdb -D /tmp/pg/data -U postgres --auth=trust
pg_ctl -D /tmp/pg/data -l /tmp/pg/pg.log -o "-p 5433 -k /tmp/pg" start
createdb -h /tmp/pg -p 5433 -U postgres modelorg
```

然后以 `DB_HOST=/tmp/pg DB_PORT=5433 DB_USER=postgres DB_PASSWORD= DB_NAME=modelorg make run` 启动后端。

### 实体设计 API Name 自动生成

新建实体、字段及选项时，中文名称输入完成后自动生成小写英文编码，单词之间用下划线分隔。编码可手动修改。

- 管理端接口 `POST /api/v1/admin/entity-translation`，需超级管理员登录。请求 `{"text":"设备巡检记录"}`，返回 `data: {"code":"equipment_inspection_record"}`。
- 实体、字段及选项直接使用已有的 `api_name`、`field`、`options_json[].value` 保存编码。
- 常用词在前端即时匹配，未知中文名称失焦后才请求后端；同一文本复用成功的翻译结果。后端默认依次尝试 [Index-Translate 官方免费 API](https://github.com/bilibili/Index-Translate)、[慕名 API 的 QQ 翻译与有道翻译](https://xiaoapi.cn/detail/37)、[MyMemory](https://mymemory.translated.net/doc/spec.php)。遇到限额、超时、服务错误或无效译文时自动尝试下一接口，取得有效编码即返回，总超时 12 秒。收到限流响应的接口暂时跳过一分钟。公开接口无需密钥，但可能受额度及可用性限制。
- 可选的官方接口包括 [Azure Translator F0](https://azure.microsoft.com/pricing/details/translator/) 和 [DeepL 免费 API](https://developers.deepl.com/docs/getting-started/quickstart)。分别配置 `TRANSLATION_AZURE_API_KEY`（区域资源同时配置 `TRANSLATION_AZURE_REGION`）和 `TRANSLATION_DEEPL_API_KEY` 后，程序自动在首选接口失败时优先尝试已配置的官方接口，再尝试公共备用接口。
- 设计名称会发送至依次尝试的翻译服务。配置 `TRANSLATION_API_KEY` 可使用首选服务的密钥。使用私有部署的 [LibreTranslate](https://docs.libretranslate.com/) 时，配置 `TRANSLATION_PROVIDER=libretranslate`、`TRANSLATION_URL=http://localhost:5000/translate`，以及服务需要的密钥。自定义首选服务可显式配置 `TRANSLATION_FALLBACKS`（逗号分隔的 `provider=URL`，支持 `index-translate`、`xiaoapi-qqfy`、`xiaoapi-youdao`、`mymemory`、`lingva`、`libretranslate`；Lingva 地址以 `/api/v1` 结尾）。设为 `off` 关闭备用接口，设置 `TRANSLATION_URL=off` 关闭整个远程翻译。全部服务失败时仍可手填编码。
