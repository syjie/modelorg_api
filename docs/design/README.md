# ModelOrg Console 视觉升级提案

基于现有后台的 V3 视觉基因，保留暖橙主色 `#FF684A`、浅蓝侧轨、低圆角、细边框与高密度桌面布局，
进一步梳理工作台、业务数据、设计器和系统治理四类核心场景。

![六屏总览](png/00-overview.png)

## 设计图

| 序号 | 页面 | 文件 |
| --- | --- | --- |
| 00 | 六屏总览 | [`png/00-overview.png`](png/00-overview.png) |
| 01 | 协同工作台 | [`png/01-workbench.png`](png/01-workbench.png) |
| 02 | 业务数据与详情 | [`png/02-records.png`](png/02-records.png) |
| 03 | 流程编排设计器 | [`png/03-flow-designer.png`](png/03-flow-designer.png) |
| 04 | 实体建模设计器 | [`png/04-entity-designer.png`](png/04-entity-designer.png) |
| 05 | 角色与权限治理 | [`png/05-role-governance.png`](png/05-role-governance.png) |
| 06 | 设计语言规范 | [`png/06-design-system.png`](png/06-design-system.png) |

## 设计方向

- 信息优先：通过留白、字重与低饱和状态色建立层级，不使用大面积渐变或重阴影。
- 操作稳定：暖橙色只用于当前选择、关键动作和流程主路径，成功、警告、退回保持统一语义。
- 桌面高密度：正文以 12–13px 为主，面板、表格和属性区使用 4px 基准间距。
- 结构一致：应用端使用“大模块侧轨 + 子模块导航 + 浅灰工作区”——最左侧是一级大模块，中间是当前大模块下的子模块，最右侧承载菜单对应的列表页、详情页与操作；设计器使用“组件库 + 画布 + 属性检查器”。
- 上下文就近：详情、数据范围、字段属性和节点配置优先出现在右侧面板，减少跨页跳转。

## 可编辑源文件

全部设计板位于 [`console-redesign.html`](console-redesign.html)，通过 `screen` 参数切换页面：

```text
console-redesign.html?screen=overview
console-redesign.html?screen=workbench
console-redesign.html?screen=records
console-redesign.html?screen=flow
console-redesign.html?screen=entity
console-redesign.html?screen=governance
console-redesign.html?screen=guide
```

最终 PNG 使用 ego 浏览器按 `1600 × 900` 渲染。
