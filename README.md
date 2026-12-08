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
   make run
   ```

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

## 实体模组 API

```text
POST   /api/v1/entity                    创建实体（草稿）
GET    /api/v1/entity                    实体列表（ACL 过滤）
GET    /api/v1/entity/:id                实体详情（字段/关系/布局/权限）
PUT    /api/v1/entity/:id                更新元数据
POST   /api/v1/entity/:id/publish        dry_run=true 预览 DDL / false 执行发布
POST   /api/v1/entity/:id/offline        下架（表与列保留）
POST   /api/v1/entity/:id/fields         新增字段（已发布实体即时加列）
PUT    /api/v1/entity/fields/:fieldId    编辑字段（已发布禁改类型/多值/字段名）
POST   /api/v1/entity/fields/:fieldId/disable  停用字段（列保留）
GET/POST /api/v1/entity/:id/data         记录列表 / 新建
GET/PUT/DELETE /api/v1/entity/:id/data/:dataId  详情 / 更新（乐观锁）/ 软删除
```

要点：字段类型 19 种；`lookup` 落 `{field}_id` 并批量解析展示标题；`masterDetail` 走从实体表 + `master_id`；
发布引擎单事务 DDL + 元数据、`pg_advisory_xact_lock` 防并发，独立 DDL 账号用 `DDL_DB_*` 配置（未配回退业务连接，仅限开发）；
行内编辑单格 patch + `update_time` 乐观锁。

golden 验收口径清单见 `docs/golden_checklist.md`。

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
