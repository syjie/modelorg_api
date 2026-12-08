# ModelOrg API（Go）· Agent 入口

全新产品后端仓库（Go + Gin + GORM + PostgreSQL）。参考项目 `modelorg_oa_api` 仅作口径参考，不迁代码、不迁数据。

## 硬规则
- Go ≥ 1.22；类/方法命名遵循 Go 惯例；导出的标识符必须有注释。
- Handler（等价 Controller）：只收参、调 Service、组装 `field_options`、返回；禁止直接查库。
- Service：业务在此；多表必须事务；失败抛错（返回 error 上抛），禁止用错误返回值让上层猜。
- 数据访问一律走 GORM Model；禁止裸 SQL 拼业务查询（迁移除外）。
- 统一响应契约 `{code, msg, data}`：`code=0` 成功，非 0 业务错误；http 恒为 200，语义在 body。
- 登录态 JWT（HS256，`internal/pkg/jwt`）；接口权限走菜单/角色（阶段 0 仅落地登录，菜单/权限后续补）。
- 审计：写操作记录字段级审计（`internal/audit` → `ya_system_log`），对照参考项目 LogService 口径。
- 业务数据一律真实列；**JSON 只用于元数据**（字段定义/关系配置/翻译），禁止把实体业务数据塞 JSON 列。
- 建表/加列只写 `internal/database/migrations/*.sql`（一个变更一个文件，只增不改），启动时自动按序执行并记录 `ya_migrations`。
- 错误处理：不写空 catch、不吞错；日志用 `log`/`slog`，成功路径不写日志；禁止硬编码密钥。
- 测试：`test/` 目录（不入库）放临时脚本与数据；正式的单元/集成测试与源码同包（`*_test.go`）。

## 仓库纪律
- 本仓只维护后端；前端在 `modelorg_web`（React），契约见接口文档，跨仓改动各自提交。
- 分支/发布沿用 `syj → master` 流程；提交前核对暂存范围，禁止 `git add .` 盲目打包。
- 数据库迁移文件先在开发库验证，再入库；发布时随代码一起执行。
