# Kumquat Web 控制台重设计方案（第二版）

> 状态：已实施。第一版（设计系统、API 全覆盖、权限驱动导航）已完成；本版解决排查出的三类问题：状态不统一、原始 JSON 上屏、功能没有真正接入。
>
> 前提：项目尚未发布，API 契约可以直接修改，不保留兼容层；凭据从不入库也从不返回。

## 1. 排查结论

| 类别 | 问题 | 根因 |
|---|---|---|
| 状态 | 一个对象挂 2～3 个徽章（同步、健康、生命周期），会出现“就绪 + 待纳管”“已同步 + 降级”这类组合 | 没有“主状态”，前端各页面各自拼装 |
| 状态 | 来源（注册/Agent/Engine）、连接方式（Hub/Edge）被当成状态展示 | 属性和状态没有区分 |
| 状态 | 工作空间有失败集群仍显示“进行中”；概览“就绪集群”把删除中、待纳管算进分母 | 推导规则分散在页面里 |
| JSON | 应用、工作空间、集群详情的“期望状态 / 观测状态”是 JSON 文本 | 没有结构化视图 |
| JSON | 集群亲和性、覆盖资源、发布策略、资源约束只能写 JSON | OpenAPI 把它们定义成自由 `object` |
| 功能 | 集群容量、Conditions、发布进度、配额用量看不到 | Engine 有数据，API 不暴露 |
| 功能 | 发布暂停/继续/推进、回滚、重启、扩缩容、操作重试、角色管理、重置密码、禁用用户都做不了 | 没有接口 |
| 交互 | 删除按钮样式和“不能删”的提示方式三处三样；跨对象引用不能跳转；操作页时间线是写死的 | 没有统一规范 |

`validate_ui.py --spec fluent` 对 tokens / components / layout 为 0 错误，设计 token 层不需要重做。

## 2. 统一状态模型

**原则：状态由后端计算，Web 和 kumctl 共用；前端只负责颜色、图标和文案。**

`ResourceView` 增加 `status`：

```json
"status": {"phase": "AwaitingAdoption", "reason": "AgentRegistered", "message": "由 Agent 自注册，纳管后才接收心跳和调度"}
```

`phase` 是唯一的主状态，按优先级从高到低取第一个成立的：

| 资源 | phase（优先级从高到低） |
|---|---|
| 集群 | `Deleting` › `AwaitingAdoption` › `Adopting` › `Rejected` › `Offline` › `Connecting` › `Ready` |
| 应用 | `Deleting` › `AwaitingAdoption` › `Unsupported` › `Failed`（同步失败） › `Stale`（Engine 对象丢失） › `Unschedulable` › `PartiallyFailed`（部分集群下发失败；全部失败时为 `Failed`） › `Degraded` › `Paused`（发布暂停） › `Suspended` › `Progressing` › `Healthy` |
| 工作空间 | `Deleting` › `AwaitingAdoption` › `Failed` › `Stale` › `PartiallyFailed` › `Progressing` › `Ready` |
| 操作 | `pending` › `running`（被 worker 认领） › `retrying` › `succeeded` / `failed` |

- 集群只有“已纳管且心跳正常”才是 `Ready`；集群只显示“类型”（Hub：Kumquat 主动连接；Edge：Agent 回连），不显示注册来源。
- `reason` 是机器可读的原因码，`message` 是给人看的原因，来自 Engine Conditions、操作错误或删除阻塞原因。
- 分维度明细（同步状态、连接状态、调度阶段、健康阶段）仍保留在 `syncState` 和 `observed` 中，前端放在主徽章的悬浮卡片里。

## 3. API 变更

### 3.1 暴露 Engine 已有的数据

| 资源 | 新增字段 |
|---|---|
| 集群 `observed.cluster` | `nodes`（总数/就绪数）、`resources`（各资源的可分配 / 已分配 / 待分配）、`conditions` |
| 应用 `observed.application` | `conditions`；每个集群的 `availableReplicas`、`rollout`（阶段、当前步骤、新旧版本副本数、消息） |
| 工作空间 `observed.workspace` | `conditions`；每个集群的配额用量 `quota`（hard / used）——需要 Engine 先采集 |

### 3.2 自由对象改为明确的 schema

`clusterAffinity`、`overrides[].containers[].resources`、`rolloutStrategy`、`resourceConstraints` 在 DTO 和 OpenAPI 中改为强类型，前端据此生成表单：

- `ClusterAffinity`：`required`（满足任一组规则）与 `preferred`（带权重的规则），规则是 `key / operator / values`。
- `ResourceRequirements`：`requests` / `limits`，键为资源名，值为数量字符串。
- `RolloutStrategy`：`provider`、`type`、`canary.steps[]`（副本比例 + 暂停：手动或秒数）、`blueGreen`、`clusterOrder`。发布控制（`control`）不在表单中，只能通过 3.3 的发布操作修改。
- `WorkspaceConstraints`：`quota.hard`（资源名 → 数量）、`limitRange.limits[]`（类型、default、defaultRequest、min、max）。

### 3.3 新增操作接口

所有对应用的变更都生成新的期望版本，走现有的 outbox 异步机制，返回 202 和操作（幂等键语义不变）。

| 接口 | 语义 |
|---|---|
| `POST /applications/{id}/scale` `{replicas}` | 只改副本数 |
| `POST /applications/{id}/restart` | 更新 Pod 模板的重启时间注解，触发滚动重启 |
| `POST /applications/{id}/rollout/pause` | `rolloutStrategy.control.paused = true` |
| `POST /applications/{id}/rollout/resume` | `paused = false` |
| `POST /applications/{id}/rollout/promote` | 批准当前暂停的步骤（`approvedStep` 推进到下一步） |
| `GET /applications/{id}/revisions` | 期望状态的历史版本（版本号、时间、操作人、动作、摘要） |
| `POST /applications/{id}/rollback` `{revision}` | 以历史版本的期望状态生成新版本 |
| `GET /workspaces/{id}/revisions`、`POST /workspaces/{id}/rollback` | 同上 |
| `POST /operations/{id}/retry` | 失败操作对应的期望版本仍是当前版本时，重新入队；否则 409 |
| `POST /roles`、`PUT /roles/{id}`、`DELETE /roles/{id}` | 自定义角色增删改 |
| `PUT /roles/{id}/permissions` | 整体替换权限表 |
| `POST /users/{id}/reset-password` `{newPassword}` | 管理员重置密码 |
| `POST /users/{id}/disable`、`POST /users/{id}/enable` | 禁用后登录和已签发的令牌都失效 |

**取消操作不做。** 在期望状态模型里，期望版本一旦写入，后台就会持续收敛到它；“取消”在语义上等于回滚到上一个版本，由“回滚”承担。

**角色规则：**
- 内置角色 admin / member / guest 不能删除、不能改名；admin 的权限不能修改，防止把所有人锁在门外。
- 自定义角色有用户时不能删除（409）。
- 非管理员只能授予权限不超过自己的角色（创建用户、修改用户角色、编辑角色权限都检查），防止越权。

**操作记录：** `Operation` 增加 `actor`（操作人用户名）、`resourceName`、`resourceKind`，以及时间线 `events[]`（受理、认领、每次尝试的结果和错误、完成）。列表支持按 `state`、`kind`、`action` 过滤。

## 4. 页面设计

### 4.1 信息架构

```
概览            待处理事项 / 集群容量 / 进行中的发布 / 最近操作
交付
  应用          列表 → 详情 [概览 | 运行状态 | 配置 | 版本历史 | 操作记录]
  工作空间      列表 → 详情 [概览 | 应用 | 集群与配额 | 配置 | 版本历史 | 操作记录]
基础设施
  集群          列表 → 详情 [概览 | 容量与节点 | 工作负载 | 插件 | 操作记录]
  操作          列表（状态 / 类型 / 动作过滤）→ 详情（真实时间线、重试）
组织
  模块、项目、用户（含禁用、重置密码）、角色与权限（自定义角色、权限矩阵编辑）
账户
```

### 4.2 统一组件规范

| 场景 | 规范 |
|---|---|
| 主状态 | 一个 `StatusBadge`；悬浮显示 `reason` / `message` 和分维度明细 |
| 对象属性 | 来源、连接方式、工作负载类型等用中性 `Tag` 展示，不着状态色 |
| 删除 | 统一 `variant="danger"`；不能删时禁用按钮 + Tooltip 说明原因 + 阻塞对象链接 |
| 跨对象引用 | 一律显示名称并可点击跳转（集群、工作空间、项目、模块、操作） |
| 枚举文案 | 全部走 i18n，未知值原样显示 |
| 错误 | 后端错误码映射成可读文案；原文放在可展开的“详情”里 |
| 原始数据 | 控制台不显示 JSON：详情页只有结构化视图；变更与版本对比按表单字段名列出（如“模板 › 容器 1 › 镜像”），值以文字显示。需要原始对象时用 kumctl 或 API |
| 页面状态 | 加载骨架、空状态（带下一步动作）、错误（带重试）、部分失败四态统一 |

### 4.3 关键页面

**概览：** 第一行是“需要处理”：待纳管集群、离线集群、失败或不可调度的应用、部分失败的工作空间、失败的操作，每项点击进入已过滤的列表。第二行是集群容量（CPU、内存的已分配 / 可分配）和进行中的发布。

**应用详情：**
- 顶部操作：编辑、扩缩容、重启；有发布策略时显示暂停/继续、推进（仅在等待人工确认时可用）；删除。
- 运行状态：每个集群一行，显示阶段、就绪/可用副本、发布进度（第 N/M 步、新旧版本副本），原因来自 Conditions。
- 配置：容器表格、环境变量（明文 / Secret / Pod 字段）、应用配置与 Secret 挂载、调度规则（可读的规则句子）、覆盖项卡片、韧性、发布策略步骤时间线。
- 版本历史：版本列表、与当前版本的差异、回滚。

**工作空间详情：** 集群与配额页签显示每个集群的下发结果和配额用量条；失败集群显示原因。

**集群详情：** 待纳管时顶部显示纳管引导（说明 + 纳管按钮）；容量与节点页签显示节点就绪数和资源条；删除按 Edge / Hub 显示前置条件清单。

**操作：** 列表显示资源名称、操作人；详情时间线来自 `events[]`；失败且仍可重试时显示“重试”。

**角色与权限：** 左侧角色列表（内置角色带标记），右侧权限矩阵（资源 × 读/写，允许/拒绝；写权限同时授权删除，权限动作只有 `read`、`write` 和 `*`），可新建、改名、删除自定义角色。

**用户：** 行内显示状态（正常/已禁用）；操作菜单有编辑、重置密码、禁用/启用、删除。

### 4.4 表单

- 期望状态的每个字段都有结构化控件，表单不提供 JSON 编辑或请求体预览。
- 取值能从已有数据得知的字段用“选择或填写”控件：列表给出已知取值，列表里没有的选“其他…”再手动填写。已知取值包括集群标签与污点、其他应用的 Pod 标签与镜像、常用配额资源、集群名和常用 Cron 周期。
- 资源数量输入：数值 + 单位选择（CPU：核 / m；内存：Mi / Gi）。
- 集群亲和性：规则行编辑器，旁边实时显示“将匹配的集群”。
- 发布策略：类型选择后显示对应的步骤编辑器（金丝雀步骤：副本比例、暂停方式）。
- 提交前预览：按字段列出“旧值 → 新值”，请求体放在折叠区。

## 5. 实施顺序

| 阶段 | 内容 | 验收 |
|---|---|---|
| 1 后端：状态与数据 | `status` 计算；暴露 Conditions、容量、发布进度、配额用量（含 Engine 采集）；自由对象改强类型 | 单元测试覆盖每个 phase 的推导；契约一致性测试通过 |
| 2 后端：新操作 | 版本历史表、回滚、扩缩容、重启、发布控制、操作重试与时间线、角色管理、重置密码、禁用用户 | 服务与处理器测试；越权与内置角色保护测试 |
| 3 kumctl | 新状态列；新操作子命令 | 命令测试 |
| 4 Web：统一 | 状态组件、属性标签、删除规范、关联跳转、错误文案；结构化视图替换 JSON | API 覆盖测试包含全部新操作；`validate_ui.py` 0 错误 |
| 5 Web：新功能 | 概览待办与容量、应用运行状态与发布控制、版本历史与回滚、工作空间配额、集群容量、操作页、角色与用户管理、结构化表单 | kind 环境端到端走通 |

每个阶段都能独立构建、测试和提交。
