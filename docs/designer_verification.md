# 设计器本地验收记录

## V1.1 至 V1.8 回归范围

V1.1 至 V1.5 已取得 DeepSeek V4.1 Flash · taotoken 的 PASS 结论。V1.6 至 V1.8 在指定模型限流及账号不支持后，按用户确认改由当前 Codex 主代理自验。此前 DeepSeek V1.6 首轮发现的聚合隐藏列泄露及模板预检遗漏已修复。本轮复核发现行级权限仍可能泄露完整汇总，新增真实数据库失败用例后修复，最终全量回归及 CI 门禁通过。

| 版本 | 复核记录 | 关键验证 |
|---|---|---|
| V1.1 | `accept_v11_final_5` PASS | 字段工作台、权限矩阵、旧设计保存、撤销和恢复。下文列出录像、性能基线及回归用例 |
| V1.2 | `accept_taotoken_v12_final_2` PASS | `Flow/Design.test.tsx` 从审批人缺失跳转到配置区。权限面板验证跨页字段定位和手动翻页。布局检查区分未配置与显式空列表 |
| V1.3 | `accept_taotoken_v13_final_8` PASS | `TestLookupLiveDisplayAndCopyAgainstPostgres` 验证实时展示、历史复制、来源撤权与无效过滤。`TestLookupRuleCandidateParityAgainstPostgres` 对照动态带出与候选，覆盖数字列表、系统列、停用记录和过滤不匹配。前端覆盖复制映射、布尔条件、搜索乱序及身份切换 |
| V1.4 | `accept_taotoken_v14_final_7` PASS | `TestUniqueConcurrentCreateAndRestoreAgainstPostgres` 用两个事务竞争相同组合键，核对开关缺省值、软删除恢复和冲突字段标签。`TestMaintenancePersistsAllFormulasAgainstPostgres` 与主从写入测试验证一次回填同时更新聚合与依赖公式 |
| V1.5 | `accept_taotoken_v15_final_5` PASS | `TestFlowSimulationApprovalBranchHasNoSideEffectsAgainstPostgres` 核对发起、审批改值、无效关联、唯一冲突和副作用计数。金额分流与实跑对照见下文 |
| V1.6 | Codex 自验 PASS | 前端回归覆盖看板与日历移动、布局内明细及错误行定位。`TestMasterDetailAggregateWritesAgainstPostgres` 实测主记录预留 ID、空值唯一约束、明细汇总、事务回滚及审计 |
| V1.7 | Codex 自验 PASS | `TestColumnMappingPreservesExistingValuesAgainstPostgres` 验证运行中、草稿与可重提实例保护及旧入口写入限制。`TestPublishRemapsDraftEditAuthors` 验证布局、关系及字段授权作者。并发发布和恢复见下文 |
| V1.8 | Codex 自验 PASS | 自动化执行前复核授权，日期调整取消旧计划，阻断循环触发。并发汇合仅一次、延时重连、子流程版本绑定、外呼暂停与人工对账均有数据库用例 |

本轮在隔离 PostgreSQL 18 运行 `go build ./...`、`go vet ./...` 和 `go test -p 1 -count=1 -json ./...`，全部通过。按 Go 测试事件统计，含子用例共 1,032 项通过，具名用例零跳过。CI 的关键 PostgreSQL 与模板配置回归门禁断言通过。前端执行 `npm run typecheck`、`npm test -- --run --maxWorkers=4` 和 `npm run build`，78 个文件共 534 项测试通过。Vite 提示主包约 2.26 MB，gzip 后约 719 KB。

### V1.6 至 V1.8 最终自验

| 工作项 | 验收证据 |
|---|---|
| E16-01、D16-3、D16-4 主从及聚合 | `TestMasterDetailAggregateWritesAgainstPostgres`、`TestFlowMenuUserApprovesMasterDetailChangesAgainstPostgres`、`TestDesignerDetailSamplesAgainstPostgres`；主从归属、行版本、全量聚合、事务回滚及正式流程一致性 |
| E16-02、E16-03 视图 | `TestEntityViewPermissionsFiltersAndPersistenceAgainstPostgres`；共享授权、当前字段策略、失效条件、视图持久化；前端看板、日历移动回归 |
| E16-04、D16-5 模板 | `TestEntityTemplateSavePreviewInstantiateAndCopyAgainstPostgres`、`TestEntityTemplateFormulaAggregateAndMasterDetailDependenciesAgainstPostgres`、`TestEntityTemplateDefinitionRejectsInvalidSubtableConfig`、`TestFlowTemplateVersionsAndSharing`；依赖重绑、权限清除、版本与独立副本 |
| D16-1、D16-2 布局 | `FormLayoutRenderer.test.tsx`、`MasterDetailEditor.test.tsx`、`Flow/Start.test.tsx`、`Instance/Detail.test.tsx`；递归容器、移动端、错误定位、步骤保值及明细提交 |
| E17-01～05、D17-1～5 | `TestEntityDesignDraftIsolationAgainstPostgres`、`TestDesignDraftConcurrentWriters`、`TestColumnMappingPreservesExistingValuesAgainstPostgres`、`TestStartDuringDraftReleaseAgainstPostgres`、`TestConcurrentDraftPublishAgainstPostgres`、`TestFlowDraftPrivateColumnAndRequiredSnapshotAgainstPostgres`、`TestDesignerRoadmapAmountRoutesAgainstPostgres`；草稿隔离、冲突、依赖、原子发布、旧实例、恢复及版本差异；`EntityDraftEditor.test.tsx`、`VersionHistoryDrawer.test.tsx` 和 `Flow/Design.test.tsx` 覆盖交互 |
| E18-01～04 | `TestAutomationActionsAndExecutionAgainstPostgres`、`TestDateAutomationWriteTimeRearmAndRuleDisableAgainstPostgres`、`TestAutomationCycleBlockedAgainstPostgres`、`TestAutomationExecutionRechecksRuntimeMenuAccessAgainstPostgres`、`TestExpiredLeaseReclaimFencesPreviousOwnerAgainstPostgres`、`TestExpiredNonIdempotentExternalRunPausesWithoutRecallAgainstPostgres`；触发、重放、撤权、计划取消、租约及对账；`EntityAutomationPanel.test.tsx` 覆盖操作入口 |
| D18-A～D | `TestHandleAndUpdateNodesSimulateRetryAndWriteOnceAgainstPostgres`、`TestConcurrentParallelJoinCreatesSingleContinuationAgainstPostgres`、`TestDelayWorkerRecoversAfterReconnectAndConcurrentScansAdvanceOnce`、`TestSubflowFixedVersionMappingsAndRoutesAgainstPostgres`、`TestFlowExternalRequestUncertainReconcileBeforeRetryAgainstPostgres`、`TestFlowExternalRequestLateSuccessRespectsPausedUncertainAndCanceledStateAgainstPostgres`、`TestExternalCallConstraintsAgainstPostgres`；办理、更新、并行、等待、子流程、外呼及重试；`FlowNodeInspector.test.tsx`、`FlowSimulationDrawer.test.tsx`、`InstanceNodeExecutions.test.tsx` 覆盖设计、模拟和运行态 |

最终自验补充缺陷：主从记录采用私有行权限时，仍可从明细列表的全量汇总反推出不可见行值。`TestMasterDetailAggregateWritesAgainstPostgres` 先复现只返回一条可见明细但仍返回两条记录的合计，修复后确认汇总省略，恢复访问范围时原有聚合和写入逻辑继续通过。字段级授权、子表隐藏列和模板非法配置回归继续通过。

## 实体字段工作台 E11

| 验证范围 | 复现及回归依据 |
|---|---|
| 旧链接、筛选和只读入口 | `Design.test.tsx` 验证按字段 ID 打开依赖、保留关键词、切换已被引用和未被引用、清除筛选，以及版本模式不开放旧写入口 |
| 未提交编辑和即时加列 | `Design.test.tsx` 验证复制后的撤销、重做、取消加列预演、按用户和字段恢复副本、保存成功后清除副本 |
| 批量与导入 | `TestFieldBatchPreflightAgainstPostgres` 覆盖保留名、重名、公式缺失来源、日期范围列冲突、无部分写入、单字段绕过与已发布实体限制。`TestDefinitionPreflightDetectsPhysicalColumnOverlap` 核对导入错误行 |
| 引用与停用 | `TestReferenceLifecycleAgainstPostgres` 核对记录标题、主从关系加列提示和跨实体动作映射。`TestEntityAutomationVersioningAndValidationAgainstPostgres` 验证启用时阻断、禁用后保留提示。`TestDesignerRoadmapAmountRoutesAgainstPostgres` 同时核对线上、共享草稿及历史引用 |
| 依赖定位 | `EntityAutomationPanel.test.tsx` 按实体和自动化标识打开动作，`FormDesigner.test.tsx` 按字段编码选中表单控件。后端的布局扫描用数据库读取的 `model.JSONObject` 类型测试 |

曾复现布局元数据被跳过、子表列误识别为主表字段、损坏公式被视为无依赖，以及已启用的自动化可失去触发字段。以上均已加入回归。

`TestDesignerFieldImportAndReferencesAgainstPostgres` 连续执行第 5.1 节的服务端流程。测试使用生成的 Excel 模板，精简后预览并将首行改为数字字段。导入后再次提交同名定义，确认拒绝覆盖。复制字段并改正重复编码，调整详情布局后发布。两个审批流程分别在条件与审批权限使用原字段，检查依赖链接的节点、字段和属性路径。移除布局绑定后再次核对，确认仅流程引用就能阻断字段停用和实体下架，两个失败操作均未修改线上状态。

Chrome 1440 × 940 与本机隔离数据库联调，录屏保存在本地 `test/designer-field-demo.mp4`，已剪去调试等待。首次发布前检查误报内置标题列不存在，已先复现失败测试，再修正检查并复测发布成功。通过接口创建并发布两个测试流程，页面尝试停用申请金额时显示阻断项，直接调用停用接口也被默认新建布局拦截，字段保持启用。依赖列表分别定位到金额判断条件和复核节点的只读权限格。移除布局后的独立阻断由上面的 PostgreSQL 测试验证。

## 流程编辑与权限矩阵 D11

Chrome 1440 × 940 在隔离库用接口创建自建表单与两个审批节点。录屏保存在本地 `test/designer-matrix-demo.mp4`。在页面把初审权限复制到复核，框选复核的三项只读权限改为隐藏，确认删除采购事由。连续撤销两次后，字段恢复且复核三项均为只读。重做两次后保存，重新请求设计详情，复核仅有 `amount` 和 `memo`，权限均为 `H`。重开后核对单节点可见勾选和矩阵两个隐藏格。对应的 `Design.test.tsx` 使用模拟接口逐项断言。

| 发现的问题 | 回归验证 |
|---|---|
| 保存期间继续编辑会触发退出或发布 | 延迟保存响应，新增字段并按保存快捷键。只有一次请求，仍留在编辑页，未调用发布。撤销回到请求基线 |
| 快速添加字段和修改标题被合并 | 同一标题连续输入合并，撤销一次恢复原标题，再撤销才移除字段 |
| 表单页按删除键会删除后台选中的审批节点 | 表单步骤按删除键后无待保存更改，流程画布仍支持删除连线 |
| 引用只展示文字，打开矩阵后没有定位单元格 | 由金额字段打开引用抽屉，跳到部门审批只读格并检查选中状态，查看不产生待保存修改 |

### 权限矩阵 D11-07

Chrome 159 无头模式，React 生产构建，使用 50 个输入字段与 12 个审批节点。抽屉渲染 600 格后，交替激活前两格，检查下一帧的 `aria-pressed`。预热 5 次再测 30 次，取升序第 29 个值。计时从发出点击到下一次动画帧回调，未包含网络请求和真实设备触控延迟。

| 视口 | 选格反馈 P95 | 页面横向溢出 |
|---|---:|---:|
| 1440 × 873 | 36.5 ms | 0 px |
| 390 × 844（浏览器内嵌视口） | 39.2 ms | 0 px |

初测 500 px 宽时为 165.2 ms，当时另有测试并发运行。复测已复用三种权限标签，前后环境不同，不能据此估算优化幅度。

矩形框选右下角四格后，键盘激活第一格曾继续修改旧选区。已修复并增加前端 `PermissionMatrixDrawer.test.tsx`，验证打开不回写、矩形边界和键盘激活后的提交内容。

## 外部请求 D18-D

在隔离 PostgreSQL 18 实例执行后端全套测试。CI 的数据库服务仅用于当前任务，检查迁移与对账用例实际通过，并拒绝跳过具名测试。可用以下命令在已配置隔离库的环境复测。

```sh
go test -count=1 ./internal/service/workflow -run 'TestFlowExternalRequest|TestFlowNodePropertiesSanitized|TestParallelValidationIncludesExternalFailureRoutes'
```

| 场景 | 验证依据 |
|---|---|
| 配置校验、模拟、真实列写回、超时、失败边、对账与取消 | `external_request_postgres_test.go` |
| 节点敏感属性、失败路由读取、租约过期、暂停和迟到结果 | `external_request_security_postgres_test.go` |
| 并行失败边、前端插入节点与配置回显 | `parallel_flow_test.go`、`flowDesign.test.ts`、`FlowNodeInspector.test.tsx` |

复现过第一次请求迟到后把第二次请求标为完成并写入业务字段。已对成功、确定失败及结果不明三条路径校验领取次数，复测确认新租约仍在，摘要、节点和业务字段未被旧请求修改。

## 跨版本流程与整页联调

后端 CI 使用一次性 PostgreSQL 18 服务。新空库先设置指向该库的 `FLOW_TEST_DB_DSN`，执行 `go run ./cmd/testdb` 初始化，再运行 `go test -p 1 -count=1 ./...`。迁移单测在独立事务里回滚，不能替代这一步。禁止对生产库或共享开发库运行。

- `TestDesignerRoadmapAmountRoutesAgainstPostgres` 覆盖特殊类型说明必填、合计只读、内部意见隐藏、人员控件复核、缺失复核人定位、重复模拟零写入、初审改价和正式记录核对。2 × 2500 直接结束，2 × 2500.01 进入复核。阈值改为 6000 后，已停在初审的旧单仍进入复核，新的同金额单结束。
- `TestFlowDraftPrivateColumnAndRequiredSnapshotAgainstPostgres` 覆盖自动保存与预演不建列、发布失败回滚、私有实体兼容加列、旧列保留及新旧表单必填隔离。
- `TestConcurrentDraftPublishAgainstPostgres` 用独立连接并发发布普通单，只允许一个请求切换版本。新草稿拒绝复用前一基线的旧请求。
- `TestDesignerRoadmapAmountRoutesAgainstPostgres` 继续将 V1 恢复至草稿，加入并行办理并发布为 V3。模拟依次停在初审、两条办理分支和复核。真实发起后检查两条不同分支的待办，第一条完成后只剩兄弟待办，第二条完成后只剩复核待办。
- `TestCreateSelfFormDefinitionGeneratesAPINames` 覆盖私有实体联合发布失败回滚，成功后保留流程草稿内容并推进基线。
- Chrome 159 配合本地 Vite、Gin、独立 PostgreSQL 库实测。1440 × 950 窗口登录后打开已发布审批单，在两个标签页编辑，首次修改自动保存，另一标签页冲突后停止保存。预演确认并刷新显示 v2。390 × 950 窗口打开矩阵，查看历史差异并恢复到草稿 r2，线上仍为 v2。两种视口均未出现页面横向溢出。

## 明细与规模测试

`TestDesignerDetailSamplesAgainstPostgres` 在隔离事务中分别跑试填、模拟与真实发起。100 行各 50 元时办结，末行改成 50.01 元时进入复核。真实发起前检查主从记录数为零，伪造归属、未定义列或缺少节点明细授权均被拒绝。

使用初始化好的隔离测试库运行下列命令。

```sh
go test ./internal/service/workflow -count=1 -v -run 'TestDesigner(DetailSamples|Scale)AgainstPostgres'
```

`TestDesignerScaleAgainstPostgres` 使用 100 字段、30 节点、50 条联动规则。校验提交设计，模拟另带 100 行明细，运行到首个审批等待。Go 测试 HTTP 服务通过本机回环连接调用工作流服务，预热 5 次再测 30 次，每列独立取第 29 个值。HTTP 列是客户端总耗时扣除服务端处理时间，包含本机传输与协议开销。查询列为 GORM Trace 用时，应用列包含编解码、规则和路由计算。各列分位数不能直接相加。

| 场景 | 总计 P95 | HTTP | 查询 | 应用 |
|---|---:|---:|---:|---:|
| 校验 | 8.41 ms | 0.28 ms | 3.58 ms | 5.11 ms |
| 模拟 | 27.62 ms | 0.37 ms | 11.52 ms | 15.97 ms |

在上述 Chrome 环境将矩阵扩为 100 字段 × 30 个审批节点。初测桌面与窄屏选格 P95 分别为 148.2 和 167.1 ms。超过 800 格后采用虚拟滚动，复测为 58.9 和 40.9 ms，页面横向溢出均为 0 px。这里只计矩阵交互，表单规则与明细求值在后端单独测量。

## 验收边界

浏览器联调覆盖实体和流程设计页，移动端使用浏览器视口。服务端基线未经过网关、登录中间件和公网。路线图第 2 节的两名管理员独立练习及各版人工指标待实测。本文不作为线上发布或回退演练记录。

### 独立练习记录表

两名未参与开发的管理员在隔离环境分别按[路线图第 2 节](designer_roadmap.md)操作。每人使用独立副本，依次完成权限复制、误删撤销、两处错误定位、试填、两条路线试跑及版本比较。需要查看控制台、修改数据库或发布临时版本的步骤记为未独立完成。记录卡点时只写步骤和错误类型，不保存业务值、身份或操作截图。

| 版本 | 完成步骤 / 适用步骤 | 首轮发布成功 / 尝试 | 定位至修复耗时 | 重复发布次数 | 误配数 | 模拟与实跑差异数 | 草稿恢复失败数 | 卡点 |
|---|---|---|---|---|---|---|---|---|
| V1.1 | 待测 | 待测 | 待测 | 待测 | 待测 | 不适用 | 待测 | 待记录 |
| V1.2 | 待测 | 待测 | 待测 | 待测 | 待测 | 不适用 | 待测 | 待记录 |
| V1.3 | 待测 | 待测 | 待测 | 待测 | 待测 | 不适用 | 待测 | 待记录 |
| V1.4 | 待测 | 待测 | 待测 | 待测 | 待测 | 不适用 | 待测 | 待记录 |
| V1.5 | 待测 | 待测 | 待测 | 待测 | 待测 | 待测 | 待测 | 待记录 |
| V1.6 | 待测 | 待测 | 待测 | 待测 | 待测 | 待测 | 待测 | 待记录 |
| V1.7 | 待测 | 待测 | 待测 | 待测 | 待测 | 待测 | 待测 | 待记录 |
| V1.8 | 待测 | 待测 | 待测 | 待测 | 待测 | 待测 | 待测 | 待记录 |

## 实体设计器所见即所得改版（P0–P5）

验收依据为《实体设计器所见即所得改版实施方案》。使用隔离 PostgreSQL schema，迁移 001–048 通过。后端测试连接通过 `FLOW_TEST_DB_DSN` 注入测试库及隔离 `search_path`，测试及 UI 验收产生的业务表、用户和记录均在隔离 schema 中。真实 Chrome 通过本地 API 登录，按正式入口操作；浏览器移动视口和设计器手机模式用于自动验收。

最终执行 `go build ./...`、`go vet ./...`、`go test -p 1 -count=1 -json ./...`，具名 Go 测试（含子测试）共 1,046 项通过，零失败、零跳过。Web 执行 `npm run typecheck`、`npm test -- --run --maxWorkers=2`、`npm run build`，81 个测试文件共 539 项通过。Vite 构建成功，主包约 2.39 MB（gzip 约 762 KB），有既有大包体积提示。所有验收 schema 已清理。

| 编号 | 验收证据及结果 |
|---|---|
| A01 | `Entity/index.test.tsx` 五列列表、设计链接、查询参数保留；列表返回滚动恢复实现于会话存储。实际浏览器进入实体列表并创建设计通过。 |
| A02 | `Entity/index.test.tsx` 销售合同词表翻译、手填保护；后端名称唯一校验。未知中文按方案允许手填，未配置外部翻译服务。 |
| A03 | `TestInitialDraftRenameDeleteAndOfflineRevision` 首版重命名、删除及禁用后恢复；流程、引用及物理表保护。 |
| A04 | `EntityCanvas.test.tsx` 首版新增字段、布局整体保存；初始发布与兼容设计测试验证保存草稿不产生列，发布和恢复保留旧数据。 |
| A05 | `entityCanvasLayout.test.ts` 四列等分、第五列换行；`FormLayoutRenderer.test.tsx` 容器、标签、定位及移动布局。浏览器手机切换输入保留通过。 |
| A06 | `TestDesignDraftConcurrentWriters`、`TestEntityDesignDraftIsolationAgainstPostgres`、`EntityDraftEditor.test.tsx`，修订冲突和线上隔离。 |
| A07 | `TestDesignDraftTrialDetailAggregate` 验证合计 16,000、税额 2,080、无业务记录及编号；`TestFlowSimulationApprovalBranchHasNoSideEffectsAgainstPostgres`；`AttachmentInput.test.tsx` 试填附件零网络写入；Chrome 真实服务端试填通过。 |
| A08 | `TestManagedComponentValidation` 文本及富文本安全检查；附件实际 MIME 测试 `TestDesignerAttachmentMimeUsesDetectedContent`；端侧格式及既有传输回归。 |
| A09 | `TestManagedComponentValidation` 停用选项历史值保留及禁止重新选择；固定选项标识、规则及审批回归。 |
| A10 | `TestManagedComponentValidation` 北京时间跨年、年月锚点、日期范围回显；`TestRangeFunctions`、前端 `formula.test.ts` 跨年四小时、跨日日期首尾均计。 |
| A11 | `TestDesignDraftTrialDetailAggregate`、`TestApplyEntityFormulasUsesDependencyOrderAndNullPolicy`、`entityCanvasLayout.test.ts`、公式引擎回归，定点运算、比例和错误处理。 |
| A12 | `TestSerialWithoutDateContinuesAcrossYears`、`TestMasterDetailOperationScopesRequestsAgainstPostgres`、`TestManagedPrivateFlowFirstReleaseAgainstPostgres`，编号周期、请求幂等、业务草稿延迟编号及正式提交。 |
| A13 | `TestWYSIWYGOrganizationScopeAndHistoryAgainstPostgres` 部门下级范围、越权和停用人员拦截、历史标签及隐藏字段保护；`OrganizationField.test.tsx` 树节点稳定 ID。 |
| A14 | `TestPersonalSignatureSnapshotsAgainstPostgres`、`TestManagedPrivateFlowFirstReleaseAgainstPostgres`，个人存档、不可变快照、重放防护、流程签署延迟。 |
| A15 | `TestWYSIWYGIdentityLookupProjectionAndCopyAgainstPostgres` 同名客户、角色候选过滤、手改地址、来源撤权、复制结构；`TestLookupLiveDisplayAndCopyAgainstPostgres`。 |
| A16 | `MasterDetailEditor.test.tsx` 26 行跨页保留修改、仅提交两条更新；`TestMasterDetailAggregateWritesAgainstPostgres` 按完整授权范围聚合、行版本和回滚；旧流程折叠明细错误定位回归。 |
| A17 | `TestMasterDetailAggregateWritesAgainstPostgres`、`TestOwnedSubtableJointDraftRelease`，主从事务、真实 16,000 合计、专属子表不可独立写入、联合修订和恢复、结构复制重新分配归属。 |
| A18 | `TestWYSIWYGIdentityLookupProjectionAndCopyAgainstPostgres`、`TestEntityViewPermissionsFiltersAndPersistenceAgainstPostgres`、`TestApplyEntityFormulasComputesHiddenDependenciesAndTargets`，隐藏字段、列表与查询、引用和派生值授权。 |
| A19 | `TestConcurrentDraftPublishAgainstPostgres`、`TestEntityDesignDraftIsolationAgainstPostgres`，并发发布、旧指纹保护。 |
| A20 | 旧版字段、规则、视图、流程实例与版本的全量回归，保留兼容维护链接和旧移动布局。 |
| A21 | `TestInitialDesignDraftPreparedRelease`、`TestPreparedDraftUniqueIndex`、`TestOwnedSubtableJointDraftRelease`；Chrome 显示缺物理表阻断，隔离库执行预演 DDL 后重新检查、确认发布、正式新增记录全部通过。 |
| A22 | Chrome 1440×960 桌面及 390×844 移动视口通过空白实体、设计组件、保存、桌面试填、手机保值、预演阻断、准备结构、发布和正式新增记录；合同金额及税额通过 PostgreSQL 对照，完整业务样例的人工对照与真实手机触控待实测。 |

以上表中列出的是已经自动执行或可核对的证据范围。A01–A22 的完整人工逐步操作记录，以及两名未参与开发的管理员分别独立完成客户表、销售合同、采购订单加付款计划的试用，仍需产品人员在隔离环境执行。真机触控、网关外部访问及生产切换不计入本地自动化验收。

### 本地真实浏览器复现

1. 登录隔离 API 的验收管理员账户，访问 `/admin/entities`，创建中文名销售合同、唯一英文 API Name。
2. 进入三栏画布，点击单行文本，保存整体修订。打开预览，填写“技术服务合同”，点击检查试填，确认服务端校验成功。
3. 切换手机模式，确认试填文字仍在。退出预览，点击发布，确认缺物理表时确认发布按钮禁用。
4. 在隔离 schema 按预演所需结构执行迁移，返回设计重新预演，确认检查通过，发布成功。访问 `/app/entities/:id`，正式新增并保存同名记录，列表显示记录。将浏览器视口改为 390×844，再正式新增“移动端合同”，移动记录卡片展示新值。浏览器 `pageerror` 计数为零。
