# 系统管理接口契约（管理端 `/admin/system` 与应用端只读）

> 2026-12-17 更新。管理端接口统一为 `/api/v1/admin/system/*`，应用端保留只读菜单与人员/部门选项入口。
> 统一响应 `{code, msg, data}`，HTTP 恒 200；业务错误通过 body `code` 表达。

## 权限现状

- 登录态：除 `/api/v1/health`、`/api/v1/auth/login` 外均需 `Authorization: Bearer <token>`；
  `middleware.Auth` 每次按数据库当前用户状态覆盖身份与权限，停用用户立即失效。
- 管理端：`/api/v1/admin/*` 由 `middleware.SuperOnly` 保护，按数据库当前 `is_super`（而非 JWT 声明）判断；
  非超管返回 `code=403`。系统写操作的 Service 层再次执行 `requireSuper`，避免绕过路由校验。
- 应用端只读：`GET /api/v1/menus` 返回当前用户可见的启用菜单树（实体/流程目标必须已发布才会显示；
  普通用户按启用角色授权的菜单 + 父级闭包过滤；超管返回全部启用且目标可用的菜单）。
  `GET /api/v1/users`、`GET /api/v1/depts` 当前仅要求登录态，用于人员/部门选择，不按超管或菜单限制。
- 兼容别名：旧 `/api/v1/users`（写与导入）、`/api/v1/depts`（写）、`/api/v1/roles*`、`/api/v1/menus`（写）、
  `/api/v1/logs` 保留为仅超管可用的兼容别名；旧 `/flow/reconcile` 为 `/admin/flows/reconcile` 的兼容别名。
  `GET /api/v1/users`、`GET /api/v1/depts`、`GET /api/v1/menus` 保持为应用端只读入口。
- 写操作落 `ya_system_log` 字段级审计；密码 bcrypt 存储且永不回传。

## 用户 `/admin/system/users`

```ts
interface UserDTO {
  id: number
  username: string
  nickname: string
  dept_id: number
  status: 0 | 1
  is_super: boolean
  role_ids?: number[]
  create_time: string
  update_time: string
}
```

| 方法 | 路径 | 入参 | 返回 |
| --- | --- | --- | --- |
| GET | `/admin/system/users` | query `page,limit,keyword,dept_id,status` | `{total, list: UserDTO[]}` |
| POST | `/admin/system/users` | `{username, nickname, password, dept_id?, status?, role_ids?}` | `UserDTO` |
| PUT | `/admin/system/users/:id` | `{nickname?, dept_id?, status?, role_ids?}` | `UserDTO` |
| POST | `/admin/system/users/:id/reset-password` | `{password}` | `{id}` |
| DELETE | `/admin/system/users/:id` | - | `{id}`（停用，禁止停用自己/最后一个超管） |
| GET | `/admin/system/users/import-template` | - | xlsx 文件流 |
| POST | `/admin/system/users/import` | multipart `file` + `default_password` | `{total, success, failed, user_ids}` |

规则：用户名唯一；密码 ≥ 6 位且 ≤ 72 字节，bcrypt 存储且永不返回；`role_ids` 全量替换 `ya_user_role`（同事务）；
导入成功用户与管理员重置密码用户 `must_change_password=true`，用户改密成功后清零。

## 部门 `/admin/system/depts`

```ts
interface DeptDTO {
  id: number
  name: string
  parent_id: number
  sort: number
  status: 0 | 1
  leader_uid: number
  create_time: string
  update_time: string
}
```

| 方法 | 路径 | 入参 | 返回 |
| --- | --- | --- | --- |
| GET | `/admin/system/depts` | - | `DeptDTO[]`（按 sort,id 升序，前端自行组树） |
| POST | `/admin/system/depts` | `{name, parent_id?, sort?, leader_uid?}` | `DeptDTO` |
| PUT | `/admin/system/depts/:id` | `{name?, parent_id?, sort?, status?, leader_uid?}` | `DeptDTO` |
| DELETE | `/admin/system/depts/:id` | - | `{id}`（有子部门或用户时 409） |

`leader_uid` 同时用于流程审批人 `dept_leader` / `initiator_dept_leader` 解析；`ya_dept` 已由迁移 004 加列。

## 角色 `/admin/system/roles`

```ts
interface RoleDTO {
  id: number
  name: string
  code: string
  status: 0 | 1
  menu_ids?: number[]
  user_count?: number
  create_time: string
  update_time: string
}
```

| 方法 | 路径 | 入参 | 返回 |
| --- | --- | --- | --- |
| GET | `/admin/system/roles` | - | `{list: RoleDTO[]}` |
| POST | `/admin/system/roles` | `{name, code, status?}` | `RoleDTO` |
| PUT | `/admin/system/roles/:id` | `{name?, status?}` | `RoleDTO` |
| DELETE | `/admin/system/roles/:id` | - | `{id}`（有用户绑定该角色时 409） |
| PUT | `/admin/system/roles/:id/menus` | `{menu_ids: number[]}` | `{id}`（全量替换 `ya_role_menu`，同事务） |

## 菜单 `/admin/system/menus`

```ts
interface MenuDTO {
  id: number
  parent_id: number
  title: string
  path: string
  icon: string
  sort: number
  status: 0 | 1
  target_type?: 'page' | 'group' | 'entity' | 'flow' | 'button'
  is_entity_group?: boolean
  target_key?: string
  target_id?: number
  children?: MenuDTO[]
}
```

| 方法 | 路径 | 入参 | 返回 |
| --- | --- | --- | --- |
| GET | `/admin/system/menus` | - | 完整菜单树（含停用菜单与已下架目标，用于配置与角色授权） |
| POST | `/admin/system/menus` | `{parent_id?, title, path?, icon?, sort?, status?, target_type?, target_key?, target_id?}` | `MenuDTO` |
| PUT | `/admin/system/menus/:id` | 同上可选项 | `MenuDTO` |
| PUT | `/admin/system/menus/sort` | `{parent_id, menu_ids: number[]}`，全部同级菜单 ID 按新顺序排列 | `{parent_id}`（事务保存） |
| DELETE | `/admin/system/menus/:id` | - | `{id}`（有子菜单时 409） |

菜单树采用模块、目录、菜单、按钮四级结构，目录可以省略。

| 层级 | 节点配置 | 允许的下级 |
| --- | --- | --- |
| 模块 | `parent_id=0`，业务模块使用 `group`，内置模块使用 `page` | 业务模块与固定流程模块下可配置目录、菜单 |
| 目录 | 非顶级 `group`，无路由，仅展开或收起 | 菜单 |
| 菜单 | 非顶级 `page`、`entity`、`flow`，绑定页面或业务目标 | 按钮 |
| 按钮 | `target_type=button`，`target_key` 为同一菜单下唯一的非空权限标识 | 无 |

按钮节点参与管理端菜单树和角色授权，可独立勾选，`target_id=0`、`path` 为空。当前阶段支持权限配置，实际业务操作仍由现有实体及流程权限控制。

顶级 `group` 通过 `is_entity_group` 区分业务模块与历史系统分组。流程是固定内置模块（`target_type=page`、`target_key=flows`、`path=/app/flows`），可切换显示状态。实体管理负责业务模块、目录和实体导航入口，菜单管理展示树并配置内置导航及流程菜单。实体入口使用实体当前名称展示，不能从菜单管理手工新增、修改归属或删除。实体的 `module_id` 记录其所属业务模块，独立于菜单记录是否显示。创建实体时可传 `module_id`、`directory_id` 和 `menu_visible`，在同一事务内创建实体和对应菜单。草稿及禁用实体的菜单仅在管理端可见。

`GET /admin/entities?module_id=0` 筛选未归属模块的实体，正整数筛选指定模块，省略时查询全部。`directory_id` 正整数筛选指定目录，0 筛选没有目录的实体，省略时包含模块下的所有实体。可选 `entity_id` 筛选单个实体。列表返回 `module_id`、`directory_id`、`menu_id` 与 `menu_visible`，按菜单树顺序分页。`GET /admin/entities/navigation` 返回完整实体目录节点 `[{id, name, module_id, directory_id, menu_id}]`，包含未归属实体及隐藏菜单实体，独立于分页。`PUT /admin/entities/:id/navigation` 接收可选的 `module_id`、`directory_id`（0 直接归属模块）、`menu_visible`。目录必须属于所选模块，实体管理和菜单管理共用此接口切换实体菜单显示，更换模块或目录时保留已有菜单 ID 和角色授权。模块存在所属实体时禁止删除或改作目录。两个管理入口的拖拽排序均使用 `/admin/system/menus/sort`，同级节点共用 `ya_menu.sort`。

应用端 `GET /api/v1/menus` 排除按钮配置节点，只返回自身及其祖先均启用且目标已发布的导航菜单；普通用户按启用角色授权过滤并补齐父级闭包。停用模块隐藏整棵子树，工作台、待办、消息和个人设置等内置模块也使用 `status` 控制导航显示。

## 审计日志 `/admin/system/logs`（仅超管）

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/admin/system/logs` | 参数 `page`、`limit`(≤100)、`table`、`event`、`uid`、`pk_id`、`keyword`、`start`、`end`；返回 `{total, list: LogDTO[]}` |

`LogDTO` 含 `id, table, pk_id, event, field, old_value, new_value, create_uid, operator_name, create_time`，
按 `create_time DESC, id DESC`；`start/end` 支持 `YYYY-MM-DD`（按东八区，end 闭区间到当日末尾）与 RFC3339。

## 应用端只读入口

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/api/v1/menus` | 当前用户可见应用菜单树（启用 + 目标可用 + 普通用户角色授权过滤） |
| GET | `/api/v1/users` | 人员选择列表（分页；当前仅要求登录态） |
| GET | `/api/v1/depts` | 部门选择列表（当前仅要求登录态） |

## 旧兼容别名（仅超管）

| 资源 | 兼容别名 |
| --- | --- |
| 用户 | `POST /api/v1/users`、`PUT/DELETE /api/v1/users/:id`、`POST /api/v1/users/:id/reset-password`、`GET /api/v1/users/import-template`、`POST /api/v1/users/import` |
| 部门 | `POST /api/v1/depts`、`PUT/DELETE /api/v1/depts/:id` |
| 角色 | `GET/POST /api/v1/roles`、`PUT/DELETE /api/v1/roles/:id`、`PUT /api/v1/roles/:id/menus` |
| 菜单 | `POST /api/v1/menus`、`PUT/DELETE /api/v1/menus/:id` |
| 日志 | `GET /api/v1/logs`（仅超管） |
| 流程对账 | `POST /api/v1/flow/reconcile`（规范路径 `/api/v1/admin/flows/reconcile`） |

`GET /api/v1/users`、`GET /api/v1/depts`、`GET /api/v1/menus` 不在兼容别名组内，而是应用端只读接口。

## 迁移与归属

- `006_system.sql`：`ya_menu` 初始菜单，使用 `WHERE NOT EXISTS (...)` 保证幂等。
- `007_menu_seed.sql`：补齐工作台与系统管理子菜单并规范图标名；仅种子数据。
- `008_system_ops.sql`：`ya_user.must_change_password` 列 + `/system/logs` 菜单。
- `009_flow_worker.sql`：`ya_flow_task.timeout_notified` 列。
- 后端归属：`internal/service/system/users.go`、`depts.go`、`roles.go`、`menus.go`、`logs.go`、
  `user_import.go`、`menu_access.go`，`internal/handler/system.go`。

## 前端页面

- 管理端统一从 `/admin` 进入（左下角设置图标对未强制改密的超管直接进入），路由为
  `/admin/entities`、`/admin/flows`、`/admin/system/users|depts|roles|menus|logs`。
- 应用端 `/app/settings` 为个人设置（账户信息 + 修改密码）；普通用户与强制改密用户从左下角设置进入。
- 布局侧边栏由 `GET /api/v1/menus` 驱动，支持菜单筛选、顶栏功能搜索与侧栏收起；所有入口均指向真实路由。
- `/` 工作台通过 `GET /api/v1/dashboard/summary` 展示真实指标、待我审批与我发起的流程。
