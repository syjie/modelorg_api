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

## 多 Agent 并行协作（Codex / Dot）

- 用户可能同时在 Codex 和 Dot 中修改代码。开始任务前检查 `git status --short` 并记录 `origin/syj` 的基准 SHA；新任务优先使用独立分支及 worktree（如 `dot/fix-YYYYMMDD-主题`、`codex/主题`），不要共用另一个 Agent 的工作树。
- 不修改、暂存、还原、stash 或清理其他 Agent/用户的未提交改动；如当前工作树已有这些改动，不切换分支、不重置，改用独立 worktree 或克隆。仅暂存本任务的明确文件，提交前检查实际 diff。
- 提交前自己 review 并运行相关回归测试，涉及接口契约时同时核对 API/Web；测试通过后才提交。不得把未通过或未验证的修复当成已发布。
- 推送前重新 fetch `origin syj`，检查远端是否在任务过程中推进。基准未变且验证通过才能普通 fast-forward push；如远端有不重叠的新提交，仅在自己的分支整合后重新测试，再检查远端并普通 push。涉及相同文件/逻辑/接口、产生冲突或验证失败时，保留独立修复分支并向用户报告，不擅自覆盖别人正在进行的改动。
- 禁止 force push、重写共享分支历史、强制还原他人提交；不自动合并 master 或部署。尊重用户当天指定的分支、审批及发布边界；远端拒绝推送时重新获取最新状态，不能绕过保护。
