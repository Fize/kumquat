# Kumquat 架构设计

[English](../en/architecture.md)

## 概述

Kumquat 是一个云原生多集群应用管理平台，采用 **Hub-Spoke** 架构模型实现对多个 Kubernetes 集群的统一管理。本文档说明用户入口、API 层、Engine 控制平面和成员集群之间的职责边界。

## 架构总览

![Architecture](../images/architecture.drawio.png)

Kumquat 的结构分为四层：

| 层级 | 职责 |
|------|------|
| 用户入口 | 用户和自动化系统通过 `kumctl`、Web 控制台或 HTTP API 管理应用、集群、工作空间和项目资源 |
| Kumquat API | 负责认证授权、项目/模块组织、操作幂等和面向用户的资源接口 |
| Engine 控制平面 | 运行在 Hub 集群中，负责调度、分发、Addon 协调和状态聚合 |
| 成员集群 | 运行实际工作负载；Hub 模式由 Manager 直连，Edge 模式由 Agent 主动连接 Manager |

## 核心组件

### 1. Kumquat API

Kumquat API 是用户和自动化系统的统一入口。

**主要功能：**
- 管理用户、角色和访问权限
- 组织项目、模块和资源层级
- 接收应用、集群、工作空间等资源操作
- 为写操作提供幂等和操作状态查询
- 将用户意图投影到 Engine 可执行的资源模型

### 2. Engine Manager

Engine Manager 运行在 Hub 集群中，是多集群控制面的执行核心。

**主要功能：**
- 监听 Application、ManagedCluster、Workspace 等资源
- 协调应用调度、工作负载分发和状态聚合
- 管理 Addon 生命周期
- 为 Edge 集群提供反向隧道入口

### 3. 应用控制器 (ApplicationReconciler)

应用控制器是 Kumquat Engine 的核心组件，负责管理 Application 资源的完整生命周期。

**主要功能：**
- 监听 Application 资源的创建、更新和删除
- 调用调度器选择目标集群
- 下发前在每个目标集群上检查所需 Secret 是否存在，并创建应用配置对应的不可变 ConfigMap；未就绪的集群不下发工作负载
- 调用分发器将工作负载部署到目标集群，自动注入配置（envFrom、文件挂载、Secret 目录）和 `KUMQUAT_CLUSTER`
- 回收不再被 Pod 引用的旧版本 ConfigMap
- 协调状态聚合器更新应用状态

**处理流程：**

![Application Reconciler](../images/reconciler_flow.drawio.png)

### 4. 调度器 (Scheduler)

调度器采用插件化架构，支持灵活的集群选择策略。

**调度阶段：**

| 阶段 | 描述 | 内置插件 |
|------|------|----------|
| **过滤 (Filter)** | 筛选满足条件的集群 | Health, Affinity, TaintToleration, Capacity, VolumeRestriction |
| **评分 (Score)** | 对候选集群打分 (0-100) | Affinity, Resource (LeastAllocated/MostAllocated), TopologySpread |
| **选择 (Select)** | 最终选择目标集群 | SingleCluster, Spread |

**内置插件详情：**

| 插件 | 阶段 | 功能 |
|------|------|------|
| Health | 过滤 | 排除非 Ready、未纳管或正在删除的集群 |
| Affinity | 过滤/评分 | 根据亲和性规则筛选和评分 |
| TaintToleration | 过滤 | 处理集群污点和容忍 |
| Capacity | 过滤 | 检查集群资源容量是否满足需求 |
| VolumeRestriction | 过滤 | 针对使用 PVC 的应用，在重调度与扩缩容时锁定既有集群拓扑，防止数据跨集群漂移 |
| Resource | 评分 | 根据资源利用率评分 (支持 LeastAllocated/MostAllocated 策略) |
| TopologySpread | 评分 | 优先选择副本数较少的拓扑域 (可选，默认未启用) |

### 5. 客户端管理器 (ClientManager)

客户端管理器负责管理到所有成员集群的连接，根据集群的连接模式选择不同的访问方式。

**Hub 模式连接：**

```
Manager ──────────────────────────────► 成员集群 API Server
           HTTPS (kubeconfig/token)
```

Manager 通过 kubeconfig 或 ServiceAccount Token 直接访问集群的 API Server。远程 Hub 集群一般由管理员通过 API 提交 kubeconfig 注册，凭证只保存在 Engine 命名空间的 Secret 中。

这类集群里没有 Agent，所以由 Manager 代为发送心跳：Manager 为每个远程 Hub 集群启动一个独立的 goroutine，相当于在 Manager 内运行的 Agent。节点和 Pod 数据来自该集群的 informer 缓存（与 Agent 一样，启动时 LIST 一次，之后只接收 watch 事件，缓存对象去掉了 `managedFields`），因此每次心跳只在内存中汇总，不会全量 LIST 成员集群。缓存在集群不可达时仍保留旧对象，所以每次心跳先用一次带鉴权的请求确认 API Server 可达，再从缓存汇总。每隔 `--hub-status-interval`（默认 1 分钟）写回与 Agent 心跳相同的状态字段（`lastKeepAliveTime`、`resourceSummary`、`nodeSummary`、`kubernetesVersion`）；失败的心跳不写任何字段。集群状态由 Cluster 控制器按与 Edge 集群相同的规则判定：首次心跳前保持 Pending，心跳新鲜时为 Ready，超过 `--heartbeat-timeout`（默认 5 分钟）没有心跳则变为 Offline。这些 goroutine 只在选主成功的 Manager 上运行，集群删除或转为其他模式时随之停止。调度器的容量过滤依赖这些状态。Engine 宿主集群（`apiServer: in-cluster://`）仍由本地上报模式的 Agent 推送状态。

Manager 与每个已接入且 Ready 的成员集群（包括 Edge 集群，经隧道）都保持一份 informer 缓存：集群调和时即建立连接并开始加载 Pod。调和、心跳、配置回收都读这份缓存，聚合 API 的 `clusterpods` 跨集群 Pod 查询也直接读它（见 [API 文档](api.md#跨集群-pod-查询)）。聚合 API 和控制器一样只在 leader 上运行，所以查询总是落在持有缓存的进程上。

**Edge 模式连接：**

```
Manager ◄───────────────────────────── Agent
           WebSocket (隧道)
                │
                │ 请求通过隧道转发
                ▼
           成员集群 API Server
```

Agent 主动建立到 Manager 的 WebSocket 连接，Manager 的请求通过此隧道转发到集群。

### 6. 隧道服务器 (TunnelServer)

隧道服务器为 Edge 集群提供反向隧道连接能力。

**工作流程：**

1. **Agent 连接**：Agent 启动后主动连接 Manager 的 WebSocket 端点 (`/connect`)
2. **身份验证**：Manager 验证 Agent 的 Bootstrap Token 或 ServiceAccount Token
3. **等待纳管**：Agent 自注册的集群在管理员纳管前保持 Pending，不发送心跳、不参与调度
4. **维持心跳**：纳管后，Agent 每 60 秒发送一次心跳保活
5. **请求转发**：Manager 需要访问 Edge 集群时，通过隧道转发请求

### 7. Agent

Agent 运行在 Edge 集群中，用于主动连接 Hub 侧 Manager。

**主要功能：**
- 建立并维护到 Manager 的隧道连接
- 上报集群心跳和基础状态
- 接收经过隧道转发的控制面请求
- 保证 Edge 集群无需暴露入站 Kubernetes API

### 8. Addon Manager

Addon Manager 负责为多集群场景安装和协调可选能力。

**内置能力：**
- MCS/Submariner 跨集群服务发现和网络互通（Hub 端 Broker 与 Edge 端 Operator）
- Kruise Rollout 渐进式发布协调
- VictoriaMetrics 多集群监控集成（Hub 端 VictoriaMetrics Single 与 Edge 端 vmagent remoteWrite 采集）
- 自定义 Addon 扩展点

### 9. 状态聚合器 (StatusReconciler)

状态聚合器负责收集各成员集群的工作负载状态，并聚合更新到 Application 资源。

**聚合逻辑：**
- 从每个目标集群收集工作负载状态（副本数、就绪数等）
- 汇总计算总体健康状态
- 更新 Application 的 status 字段

**健康状态：**

| 状态 | 描述 |
|------|------|
| Healthy | 所有集群中的工作负载都正常运行 |
| Progressing | 工作负载正在更新中 |
| Degraded | 部分或全部集群的工作负载异常 |

## 数据流

### 应用创建流程

![Application Data Flow](../images/application_flow.drawio.png)

1. 用户通过 `kumctl` 或 Kumquat API 创建应用。
2. API 完成认证授权、幂等校验和资源转换。
3. Engine 监听到应用期望状态后执行调度。
4. Engine 在目标集群上准备配置（检查 Secret、创建 ConfigMap），分发器再将工作负载下发到目标成员集群。
5. 状态聚合器收集成员集群结果并回写应用状态。

### 状态同步流程

![Status Sync Flow](../images/status_sync_flow.drawio.png)

## 连接模式对比

| 特性 | Hub 模式 | Edge 模式 |
|------|----------|-----------|
| **连接方向** | Manager → 集群 | Agent → Manager |
| **网络要求** | 集群 API Server 可从 Hub 访问 | Agent 可访问 Manager |
| **适用场景** | 同一 VPC、VPN 连通的集群 | NAT/防火墙后的集群 |
| **认证方式** | kubeconfig 或 ServiceAccount Token | Bootstrap Token 或 ServiceAccount Token |
| **是否需要 Agent** | 否 | 是 |
| **接入方式** | 通过 API 提交 kubeconfig 注册 | Agent 自注册，API 发现后纳管 |
| **状态上报** | Manager 内每集群一个心跳 goroutine（informer 缓存） | Agent 心跳推送 |
| **延迟** | 低 | 略高（隧道转发） |

## 集群变化与删除

- **唤醒等待中的应用**：调度器为每个集群记录一个指纹（是否可调度、标签、污点）。指纹变化时，例如集群变为 Ready、被纳管、新增标签或去掉污点，仍在等待调度的应用会被重新入队，而不是等到退避结束。
- **集群被移除**：`ManagedCluster` 消失后，调度器把它从所有应用的拓扑中移除，并将应用重置为 Pending，副本会被调度到其他集群。删除应用时会跳过已不存在的集群。
- **集群删除**：每个 `ManagedCluster` 都带有 finalizer `storage.kumquat.io/cluster-protection`。集群控制器只有在 Edge 集群不再 Ready（Agent 已停止）后才释放它，并吊销其引导令牌；Hub 集群则要等没有应用部署在上面、且所有工作空间都已从中移除命名空间后才释放。等待期间设置条件 `DeletionBlocked`，每 10 秒重新检查。
- **工作空间清理**：每个 `Workspace` 都带有 finalizer `workspace.kumquat.io/cleanup`。工作空间在成员集群上创建的命名空间会带注解 `workspace.kumquat.io/created-by`；工作空间被删除、不再选择某个集群或该集群正在删除时，这个命名空间会被删除。原本就存在的命名空间继续保留，只去掉工作空间的配额和限制。工作空间的应用仍部署在某个集群上时，该集群会被保留（记录在 `failedClusters` 中），直到应用迁走。

## 高可用设计

### Manager 高可用

- 支持多副本部署
- 使用 Leader Election 确保只有一个活跃实例处理调度
- 客户端连接缓存和复用

### Agent 高可用

- 支持断线自动重连（指数退避策略）
- 心跳超时自动重建连接
- 本地工作负载不受隧道断开影响

## 相关文档

- [调度器设计](scheduler.md) - 详细的调度器架构和插件机制
- [拓扑分布指南](topology_spread.md) - 跨区域/可用区工作负载分布
- [Edge 集群管理](edge.md) - Edge 模式的详细配置和操作指南
- [API 参考](api.md) - CRD 规范和示例
