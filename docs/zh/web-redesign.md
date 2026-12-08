# Kumquat Web 控制台重设计方案

> 状态：待实施。前提：后端已统一为公开 ID + camelCase + 权限表授权（见 `docs/zh/api.md` 的“约定”一节），本方案不再包含任何“绕过后端限制”的 UI 设计。

## 1. 目标

1. **全量覆盖 API**：`apiserver/openapi/openapi.yaml` 中的 42 个操作，每一个都有对应的页面入口，并由 CI 测试保证。
2. **统一、可验证的设计体系**：Fluent 2 + Kumquat 橙品牌色，`validate_ui.py --spec fluent` 零错误。
3. **结构化编辑代替原始 JSON**：desired 状态的每个字段都有表单控件；JSON 仅作为与表单双向同步的“高级”标签页。
4. **可维护的代码**：常规格式书写（禁止压成单行），按功能分目录，类型从 OpenAPI 生成。

## 2. 现状问题

| 问题 | 表现 |
|---|---|
| 代码不可维护 | 组件压成单行（`Resources.tsx` 22KB / 23 行，`index.css` 32KB）；只有一个 `UI.tsx`，缺 Tabs、Drawer、Toast、Switch、树、KV 编辑器 |
| 设计规范不一致 | README 自称 Material，又有大量“有文档的偏离”；无统一 token 与尺寸体系 |
| 大量字段只能写 JSON | 应用的 selector、多容器、command/args、jobAttributes、clusterAffinity、tolerations、overrides、resiliency、rolloutStrategy；工作空间的 matchExpressions、resourceConstraints；项目 config；插件 config |
| 缺详情视图 | `getUser`、`getRole`、`getModule`、`getProject` 未接入；模块子节点以 JSON 显示 |
| 权限展示粗糙 | 仅在入口层判断能否读，按钮级（write/delete）未统一按权限表控制 |

## 3. 设计规范：Fluent 2 + Kumquat 橙

| Token | 值 |
|---|---|
| 品牌色 | `--brand-rest #c2410c` / `--brand-hover #a9360a` / `--brand-pressed #8d2f0a`（对白底 ≥ 4.5:1）；浅底 `--brand-bg #fff4ed` |
| 中性前景 | `#242424` 主文字 / `#424242` 次要 / `#616161` 说明 |
| 中性背景 | `#ffffff` 卡片 / `#fafafa` 页面 / `#f5f5f5` 悬停 |
| 描边 | `#d1d1d1` 控件 / `#e0e0e0` 分隔 |
| 状态色 | success `#107c10`、warning `#bc4b09`、danger `#c50f1f`、info `#0f6cbd`，均配浅底与图标，不单靠颜色表达 |
| 字号 | 28/36 页面标题 Semibold，20/28 小节，14/20 正文，12/16 说明；ID 用等宽 |
| 间距 | 4px 栅格：4 / 8 / 12 / 16 / 24 / 32 |
| 圆角 | 控件 4px，卡片/对话框 8px，徽章全圆角 |
| 阴影 | 卡片 shadow4，浮层 shadow16，对话框 shadow64 |
| 控件高度 | 默认 32px，主表单按钮 40px，触屏断点 44px |
| 焦点 | 2px 描边 `#000` 内 + 1px 白外，键盘可见 |

**状态双维度：** 配置同步（`syncState`：pending / retrying / synced / failed / deleting / stale）与运行健康（`healthPhase` / `ready` / 集群 `state`）分别用一个徽章，由同一张映射表（`design/status.ts`）决定颜色、图标、文案。“同步成功 ≠ 健康”。

## 4. 信息架构

```
概览            集群健康 / 需关注的应用 / 进行中的操作 / 模块范围筛选
交付
  应用          列表 → 详情 [概览 | 集群分布 | 期望状态 | 观测状态 | 操作] → 编辑
  工作空间      列表 → 详情 [概览 | 应用 | 集群投放 | 期望状态 | 操作] → 编辑
基础设施
  集群          列表 → 详情 [概览 | 标签 | 插件 | 运行的应用]
  操作          列表（分页、按资源过滤）→ 详情时间线
组织
  模块          树 + 右侧详情面板
  项目          表格（可按模块过滤）+ 详情抽屉
  用户          表格 + 详情抽屉（角色、模块、有效权限）
  角色与权限    左：角色列表；右：角色详情 + 权限矩阵（资源 × 动作）
账户            资料 / 修改密码
```

**导航与按钮全部由 `/auth/me` 返回的权限表驱动**（`can(resource, action)`），不按角色名判断。唯一例外是“接管已有对象（adopt-existing）”，后端仅允许管理员，UI 同样只对管理员显示。

**全局交互：**
- 顶栏：模块范围切换器（影响概览、项目、资源列表的筛选）、ID 跳转框（按 `application_` / `workspace_` / `op_` / `user_` 等前缀直达）、语言切换、用户菜单。
- 活动托盘：所有返回 202 的写操作进入托盘轮询 `GET /operations/{id}`，结束时 Toast 通知；托盘历史来自 `GET /operations`，不再存浏览器本地。
- 删除：输入资源名确认；幂等键与“结果不确定时重试”逻辑保留。
- 空状态、加载骨架、错误（带重试）三态统一组件。

## 5. API → 页面映射（42 个操作）

| 分组 | operationId | 页面 / 入口 |
|---|---|---|
| 认证 | `login` | 登录页 |
| | `getCurrentUser` | 会话恢复、权限表来源、账户页 |
| | `changePassword` | 账户页 |
| 用户 | `listUsers` | 组织 › 用户 表格 |
| | `getUser` | 用户详情抽屉 |
| | `createUser` / `updateUser` | 用户表单（角色、模块下拉，模块可清空） |
| | `deleteUser` | 行操作 / 抽屉操作 |
| 角色 | `listRoles` | 角色列表、用户表单角色下拉 |
| | `getRole` | 角色详情 |
| | `getRolePermissions` | 权限矩阵 |
| 模块 | `listModules` | 模块树、所有模块选择器 |
| | `getModule` | 模块详情面板 |
| | `listModuleChildren` | 树节点懒加载 / 详情“子模块”区 |
| | `createModule` / `updateModule` / `deleteModule` | 树右键菜单与详情面板（父模块创建后不可改） |
| 项目 | `listProjects` | 项目表格、资源表单的项目选择器 |
| | `listProjectsByModule` | 项目表格的模块过滤、模块详情“项目”区 |
| | `getProject` | 项目详情抽屉 |
| | `createProject` / `updateProject` / `deleteProject` | 项目表单（config 用 KV 编辑器；模块创建后不可改） |
| 工作空间 | `listWorkspaces` / `getWorkspace` | 列表 / 详情 |
| | `createWorkspace` / `updateWorkspace` / `deleteWorkspace` | 工作空间表单（集群选择器带“匹配预览”） |
| | `adoptExistingWorkspace` | 详情页“接管已有对象”（仅管理员） |
| 应用 | `listApplications` / `getApplication` | 列表 / 详情 |
| | `createApplication` / `updateApplication` / `deleteApplication` | 应用表单 |
| | `adoptExistingApplication` | 详情页“接管已有对象”（仅管理员） |
| 集群 | `listClusters` / `getCluster` | 列表 / 详情（显示 labels） |
| | `adoptCluster` | 集群详情“纳管”（仅 Agent 自注册、待纳管的集群） |
| | `getClusterAddons` / `updateClusterAddons` | 集群详情 › 插件：开关、配置 KV、移除（提交完整列表） |
| 操作 | `listOperations` | 操作页、活动托盘、资源详情“操作”标签（`resourceId` 过滤） |
| | `getOperation` | 操作详情、托盘轮询 |

## 6. 表单设计

单页分节表单（左侧锚点导航），右侧实时显示请求体；编辑时显示与原值的 diff。“高级 JSON”为与表单双向同步的标签页，JSON 无效时禁止切回表单并定位错误。

**应用：**
1. 基本信息：名称、工作空间（创建后不可改）
2. 工作负载：类型（Deployment / StatefulSet / DaemonSet / ReplicaSet / Job / CronJob）、副本数、schedule / suspend、jobAttributes
3. 容器：可增删多个；image、command、args、env（仅 Secret 引用）
4. 标签与选择器：KV 编辑器 + matchExpressions 行编辑器
5. 调度：clusterTolerations 行编辑器；clusterAffinity 在 schema 中为 `object`，先用 JSON 子编辑器（schema 细化后再做成表单）
6. 差异化覆盖：每条 override 一张卡片（clusterSelector 选目标集群，覆盖 image / env / resources / command / args）
7. 韧性：minAvailable / maxUnavailable（整数或百分比）
8. 发布策略：rolloutStrategy（schema 为 `object`，同样先用 JSON 子编辑器）

**工作空间：** 名称、项目（创建后不可改）、namespace（已有应用时不可改）、集群选择器（matchLabels + matchExpressions，**用 `GET /clusters` 返回的 labels 实时预览将匹配的集群**）、resourceConstraints。

**集群插件：** 每个插件一行：开关、状态徽章、配置 KV 编辑器、移除；保存时提交完整列表并提示“列表外的插件会被移除”。

## 7. 技术方案

| 层 | 选型 | 理由 |
|---|---|---|
| 无障碍原语 | `radix-ui` | Dialog、Select、Tabs、Switch、Toast、DropdownMenu、Popover、Tooltip 的焦点与键盘行为；无样式，用 Fluent token 自绘 |
| 数据 | `@tanstack/react-query` | 缓存、轮询、取消、写后失效；幂等键与不确定重试放在 mutation 层 |
| 类型 | `openapi-typescript`（dev） | 从 `openapi.yaml` 生成类型，替换手写 `types/index.ts` |
| HTTP | 保留 axios | 现有幂等重试基于它 |
| 样式 | CSS 变量 token + Tailwind（已有） | token 单一来源 |
| 不引入 | react-hook-form、zod、TanStack Table、cmdk、图标库 | 规模不需要；表单直接编辑 desired 对象，校验沿用 `validateDesired` |

**目录：**

```
web/src/
  api/        schema.d.ts（生成）  client.ts  endpoints.ts（每个 operationId 一个函数）  queries.ts
  design/     tokens.css  status.ts  components/{Button,Input,Select,Dialog,Drawer,Tabs,Toast,Badge,Table,Tree,KVEditor,...}
  app/        Shell.tsx  router.tsx  ActivityTray.tsx  IdJump.tsx  permissions.ts
  features/   overview  applications  workspaces  clusters  operations  modules  projects  users  roles  account
  i18n/       zh.ts  en.ts
```

**CI 守护：**
- `tests/api-coverage.test`：读取 OpenAPI 的 42 个 operationId，断言 `endpoints.ts` 都有实现且被 `features/` 引用；后端新增接口而 UI 未跟上时失败。
- `npm run gen:api` 的产物与提交版本一致（防止契约漂移）。
- `validate_ui.py --spec fluent` 纳入 `npm test`。

## 8. 分期

| 阶段 | 内容 | 验收 |
|---|---|---|
| P0 基础 | 引入依赖；生成类型；`endpoints.ts` 覆盖 42 个操作；覆盖率测试；React Query 接入 | 覆盖率测试列出全部 42 个操作（初期允许“未引用”清单，P3 结束清零） |
| P1 设计系统 | token、约 20 个基础组件、应用外壳、权限驱动导航、Toast、活动托盘、ID 跳转 | `validate_ui.py --spec fluent` 0 错误；键盘可完成导航 |
| P2 交付 | 应用、工作空间、集群、操作的列表 / 详情 / 表单；插件管理；集群匹配预览 | 表单可编辑字段与 schema 对齐；旧页面删除 |
| P3 组织 | 模块树、项目 / 用户 / 角色详情、权限矩阵、账户 | 覆盖率测试“未引用”清单为空 |
| P4 验证 | 单元测试 + 基于 dual-kind 环境的 Playwright E2E（登录、建模块/项目、建工作空间、部署应用、扩缩、插件开关、删除） | E2E 通过 |

每个阶段结束都可独立构建、测试、提交；P2 起按功能逐页替换旧实现，不保留旧页面。
