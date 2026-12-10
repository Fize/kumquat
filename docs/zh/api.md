# API 参考

[English](../en/api.md)

本文档提供 Kumquat Engine 所有 Custom Resource Definition (CRD) 的详细规范和使用示例。

## 目录

- [Application](#application)
- [ManagedCluster](#managedcluster)
- [Workspace](#workspace)

---

## Application

Application 是 Kumquat Engine 的核心资源，用于定义跨集群部署的应用程序。

### 完整规范

```yaml
apiVersion: apps.kumquat.io/v1alpha1
kind: Application
metadata:
  name: my-app
  namespace: default
  labels:
    app: my-app
    team: backend
spec:
  # 期望的总副本数（所有集群合计）
  replicas: 6
  
  # 工作负载类型
  workload:
    apiVersion: apps/v1
    kind: Deployment  # 支持: Deployment, StatefulSet, DaemonSet, ReplicaSet, Job, CronJob
  
  # 标签选择器
  selector:
    matchLabels:
      app: my-app
  
  # 集群亲和性（复用 Kubernetes NodeAffinity 结构）
  clusterAffinity:
    # 硬性要求
    requiredDuringSchedulingIgnoredDuringExecution:
      nodeSelectorTerms:
      - matchExpressions:
        - key: env
          operator: In
          values: ["production"]
        - key: region
          operator: NotIn
          values: ["cn-north"]
    # 软性偏好
    preferredDuringSchedulingIgnoredDuringExecution:
    - weight: 100
      preference:
        matchExpressions:
        - key: gpu
          operator: Exists
  
  # 集群容忍（复用 Kubernetes Toleration 结构）
  clusterTolerations:
  - key: "dedicated"
    operator: "Equal"
    value: "special"
    effect: "NoSchedule"
  
  # 工作负载模板 (RawExtension，支持任意 K8s 资源模板)
  template:
    metadata:
      labels:
        app: my-app
    spec:
      containers:
      - name: app
        image: nginx:1.25
        ports:
        - containerPort: 80
        resources:
          requests:
            cpu: 100m
            memory: 128Mi
          limits:
            cpu: 500m
            memory: 512Mi
  
  # CronJob 专用：调度表达式
  # schedule: "0 * * * *"
  
  # Job/CronJob 属性
  # jobAttributes:
  #   completions: 1
  #   parallelism: 1
  #   backoffLimit: 6
  
  # 针对特定集群的配置覆盖
  overrides:
  - clusterSelector:
      matchLabels:
        region: cn-east
    # 按容器名覆盖
    containers:
    - name: nginx
      image: nginx:1.25-alpine
      env:
      - name: REGION
        value: "cn-east"
      resources:
        requests:
          cpu: 200m
          memory: 256Mi
    # 按配置名覆盖其中的键
    configs:
    - name: runtime
      data:
        LOG_LEVEL: debug

  # 应用配置：由平台渲染成不可变 ConfigMap，并自动注入容器
  configs:
  - name: runtime
    type: env               # 每个键成为一个环境变量
    data:
      LOG_LEVEL: info
  - name: nginx
    type: file              # 每个键成为 path 下的一个只读文件
    path: /etc/nginx/conf.d
    data:
      default.conf: |
        server { listen 80; }

  # 以只读目录挂载成员集群中已有的 Secret
  secrets:
  - name: app-tls
    path: /etc/tls
  
  # 弹性策略（PDB）
  resiliency:
    minAvailable: 2
    # 或 maxUnavailable: 1

status:
  # 调度阶段
  schedulingPhase: Scheduled  # Pending | Scheduling | Scheduled | Descheduling | Failed
  
  # 健康阶段
  healthPhase: Healthy  # Healthy | Progressing | Degraded | Unknown
  
  # 全局副本统计
  globalReplicas: 6
  globalReadyReplicas: 6
  
  # 调度结果
  placement:
    topology:
    - name: cluster-a
      replicas: 3
    - name: cluster-b
      replicas: 3
  
  # 已应用的集群列表（用于清理）
  appliedClusters:
  - cluster-a
  - cluster-b
  
  # 各集群状态详情
  clustersStatus:
  - clusterName: cluster-a
    phase: Healthy  # Healthy | Progressing | Degraded | Unknown
    replicas: 3
    readyReplicas: 3
    availableReplicas: 3
    # 金丝雀发布状态（若启用了 RolloutStrategy）
    rollout:
      phase: Succeeded
      currentStep: 2
      currentStepWeight: 100
      readyReplicas: 3
  - clusterName: cluster-b
    phase: Progressing
    replicas: 3
    readyReplicas: 2
    availableReplicas: 2
    message: "Waiting for rollout to finish"
    rollout:
      phase: Progressing
      currentStep: 1
      currentStepWeight: 50
      readyReplicas: 2
  
  # 状态条件
  conditions:
  - type: Scheduled
    status: "True"
    lastTransitionTime: "2024-01-15T10:00:00Z"
    reason: SchedulingComplete
    message: "Successfully scheduled to 2 clusters"
  
  # 观察到的 Generation
  observedGeneration: 1
```

### Spec 字段说明

| 字段 | 类型 | 必填 | 描述 |
|------|------|------|------|
| `workload` | WorkloadGVK | 是 | 工作负载类型 (apiVersion + kind，支持 Deployment/StatefulSet/DaemonSet/ReplicaSet/Job/CronJob) |
| `replicas` | *int32 | 否 | 期望的总副本数 |
| `selector` | *LabelSelector | 否 | Pod 选择器 |
| `template` | RawExtension | 否 | Pod 模板（任意 K8s 资源模板） |
| `schedule` | string | 否 | CronJob 调度表达式 |
| `suspend` | *bool | 否 | 是否暂停执行 |
| `jobAttributes` | *JobAttributes | 否 | Job/CronJob 专用配置 |
| `clusterAffinity` | *NodeAffinity | 否 | 集群选择亲和性 |
| `clusterTolerations` | []Toleration | 否 | 集群容忍 |
| `overrides` | []PolicyOverride | 否 | 集群特定配置覆盖 |
| `configs` | []ApplicationConfig | 否 | 应用配置，见[应用配置](#应用配置) |
| `secrets` | []SecretMount | 否 | 挂载成员集群中已有的 Secret，见[应用配置](#应用配置) |
| `resiliency` | *ResiliencyPolicy | 否 | 弹性策略 (PDB) |
| `rolloutStrategy` | *RolloutStrategy | 否 | 跨集群渐进式发布策略 (Canary / BlueGreen / ABTest) |

### RolloutStrategy 结构

| 字段 | 类型 | 描述 |
|------|------|------|
| `type` | RolloutType | 发布类型 (`Canary`, `BlueGreen`, `ABTest`) |
| `canary` | *CanaryStrategy | 金丝雀发布步骤与跨集群分布配置 |
| `blueGreen` | *BlueGreenStrategy | 蓝绿发布服务与切换延迟配置 |
| `abTest` | *ABTestStrategy | A/B 测试基线与候选集群配置 |
| `clusterOrder` | *ClusterOrder | 集群发布顺序 (`Sequential` 或 `Parallel`) |
| `paused` | bool | 是否暂停发布 |
| `rollback` | bool | 是否回滚到上一版本 |

### PolicyOverride 结构

匹配同一集群的多条覆盖规则按声明顺序生效，后面的优先。

| 字段 | 类型 | 描述 |
|------|------|------|
| `clusterSelector` | *LabelSelector | 匹配目标集群；为空时匹配所有集群 |
| `containers` | []ContainerOverride | 按 `name` 覆盖模板中的容器 |
| `configs` | []ConfigOverride | 按 `name` 替换或新增配置中的键；不能修改配置的 `type`、`path`、`mode` |

ContainerOverride：

| 字段 | 类型 | 描述 |
|------|------|------|
| `name` | string | 容器名，必须存在于模板中 |
| `image` | string | 覆盖容器镜像 |
| `env` | []EnvVar | 按变量名替换或追加环境变量 |
| `resources` | *ResourceRequirements | 覆盖资源配置 |
| `command` | []string | 覆盖入口命令 |
| `args` | []string | 覆盖命令参数 |

### 应用配置

**设计取舍：推荐使用配置中心**

平台最初有意没有接管应用的配置，原因是：

- **很多存量系统已经有自己的配置中心**（如 Nacos、Apollo、Consul），配置的版本、灰度、权限和审计都在那里。没有必要为了上平台再迁到 ConfigMap 和 Secret。
- **迁到 ConfigMap 和 Secret 反而是负担**：成本没有明显下降，运维投入也没有显著减少，还要承担迁移和双份维护的风险，综合下来不划算。
- **新业务也推荐用配置中心**：即使没有历史包袱，配置中心在热更新、按环境和按实例灰度、权限和审计等方面也比 ConfigMap 更合适。

因此平台的配置能力定位为**补充**，主要用于：

- 应用连接配置中心所需的引导参数，例如配置中心地址、命名空间、环境标识（可结合内置的 `KUMQUAT_CLUSTER` 区分集群）；
- 不接入配置中心的第三方镜像所需的少量静态文件，例如 nginx 的 `conf.d`；
- 只能通过文件或环境变量交付的凭据，例如证书和数据库密码，以 Secret 的形式引用，平台不保存其内容。

业务配置本身仍建议放在配置中心，不要搬进 `configs`。

平台把配置分成三类，注入方式都由控制器自动完成，用户不需要编写 volume、volumeMount 或 envFrom。

**`configs`：平台管理的配置**

| 字段 | 类型 | 描述 |
|------|------|------|
| `name` | string | 应用内唯一；小写字母、数字和连字符，最多 40 个字符 |
| `type` | `env` \| `file` | `env`：每个键注入为环境变量；`file`：每个键挂载为 `path` 下的一个只读文件 |
| `data` | map[string]string | 配置内容 |
| `binaryData` | map[string][]byte | 二进制文件，仅 `file` 类型可用 |
| `path` | string | 仅 `file` 类型可用；文件所在目录，默认 `/etc/kumquat/<name>` |
| `mode` | int32 | 仅 `file` 类型可用；文件权限，默认 `0644`（API 中写作八进制字符串，如 `"0755"`） |
| `containers` | []string | 限定注入哪些容器；为空表示全部容器 |

- 每个成员集群上，配置被渲染为不可变 ConfigMap `<应用名>-<配置名>-<内容哈希>`（合并该集群匹配的覆盖规则后再计算哈希）。修改配置会改变 Pod 模板，因此和更换镜像一样走滚动或金丝雀发布；回滚 revision 时配置一起恢复。**配置不支持热更新。**
- 文件类配置逐个文件挂载（subPath），镜像在同一目录下的其他文件不受影响。
- 容器中显式写的 `env` 优先于同名的环境变量类配置。
- 单个配置连同覆盖规则不超过 256 KiB，一个应用合计不超过 512 KiB。配置以明文保存，**不要放密码或密钥**。
- 旧版本的 ConfigMap 在没有 Pod 引用后自动清理，并保留最近的一个旧版本以便快速回滚。应用被删除或离开某个集群时，该集群上的 ConfigMap 一并删除。

**`secrets`：挂载已有的 Secret**

| 字段 | 类型 | 描述 |
|------|------|------|
| `name` | string | 成员集群中工作空间命名空间下的 Secret 名 |
| `path` | string | 挂载目录；该目录只显示 Secret 的内容 |
| `mode` | int32 | 文件权限，默认 `0400` |
| `optional` | bool | 为 true 时，Secret 缺失 Pod 也能启动 |
| `containers` | []string | 限定挂载到哪些容器；为空表示全部容器 |

Secret 以整个目录挂载，因此轮换后（例如 cert-manager 续签证书）运行中的 Pod 会自动拿到新内容。平台只读取 Secret 的元数据来检查它是否存在，不读取内容。

**环境变量（`template.containers[].env`）**

每个变量填 `value` 或 `valueFrom` 二选一（API 层）：

| 写法 | 含义 |
|------|------|
| `value: "8080"` | 明文值 |
| `valueFrom: {secret: {name, key, optional}}` | 引用 Secret 中的一个键 |
| `valueFrom: {pod: ip}` | Pod 字段：`name`、`namespace`、`ip`、`nodeName`、`serviceAccount` |

`KUMQUAT_` 前缀为平台保留。每个容器都会注入 `KUMQUAT_CLUSTER`，值为所在成员集群的名称。

**部署前检查**：调和时，引擎先确认每个目标集群上非可选的 Secret（包括挂载和 env 引用的）都存在，并创建好配置对应的 ConfigMap，然后才下发工作负载。某个集群缺少 Secret 时，该集群状态为 `Failed`，消息形如 `missing secret app-db`，工作负载不会下发到该集群。使用了 `rolloutStrategy` 时，只要有一个集群没准备好，整个发布就会暂停，直到问题解决。Secret 只检查是否存在，不检查其中有没有对应的键。

成员集群需要授予引擎 ConfigMap 的读写权限，以及 Secret 的 `get`、`list`、`watch` 权限（引擎通过只含元数据的 informer 缓存检查 Secret 是否存在）；Agent chart 已默认包含。

### JobAttributes 结构

| 字段 | 类型 | 描述 |
|------|------|------|
| `completions` | *int32 | 期望完成的 Pod 数 |
| `parallelism` | *int32 | 最大并行 Pod 数 |
| `backoffLimit` | *int32 | 失败重试次数 |
| `ttlSecondsAfterFinished` | *int32 | 完成后自动清理时间 |
| `successfulJobsHistoryLimit` | *int32 | 保留成功 Job 数量 (CronJob) |
| `failedJobsHistoryLimit` | *int32 | 保留失败 Job 数量 (CronJob) |

### 使用示例

#### 基础 Deployment

```yaml
apiVersion: apps.kumquat.io/v1alpha1
kind: Application
metadata:
  name: nginx-basic
spec:
  replicas: 3
  workload:
    apiVersion: apps/v1
    kind: Deployment
  template:
    metadata:
      labels:
        app: nginx
    spec:
      containers:
      - name: nginx
        image: nginx:1.25
```

#### 跨区域高可用

```yaml
apiVersion: apps.kumquat.io/v1alpha1
kind: Application
metadata:
  name: nginx-ha
spec:
  replicas: 6
  workload:
    apiVersion: apps/v1
    kind: Deployment
  clusterAffinity:
    requiredDuringSchedulingIgnoredDuringExecution:
      nodeSelectorTerms:
      - matchExpressions:
        - key: env
          operator: In
          values: ["production"]
  template:
    metadata:
      labels:
        app: nginx
    spec:
      containers:
      - name: nginx
        image: nginx:1.25
```

#### Job 类型应用

```yaml
apiVersion: apps.kumquat.io/v1alpha1
kind: Application
metadata:
  name: batch-job
spec:
  workload:
    apiVersion: batch/v1
    kind: Job
  jobAttributes:
    completions: 1
    backoffLimit: 3
    ttlSecondsAfterFinished: 3600
  template:
    spec:
      restartPolicy: OnFailure
      containers:
      - name: job
        image: busybox
        command: ["echo", "Hello from Kumquat Engine!"]
```

#### CronJob 类型应用

```yaml
apiVersion: apps.kumquat.io/v1alpha1
kind: Application
metadata:
  name: scheduled-job
spec:
  workload:
    apiVersion: batch/v1
    kind: CronJob
  schedule: "0 * * * *"  # 每小时执行
  jobAttributes:
    successfulJobsHistoryLimit: 3
    failedJobsHistoryLimit: 1
  template:
    spec:
      restartPolicy: OnFailure
      containers:
      - name: cleanup
        image: busybox
        command: ["sh", "-c", "echo 'Cleanup task'"]
```

---

## 跨集群 Pod 查询

Engine 的聚合 API 提供只读资源 `clusterpods`（`cluster.kumquat.io/v1alpha1`，Kind `ClusterPod`），跨所有已接入的成员集群列出 Pod。数据直接来自 Manager 为调和维护的成员集群 informer 缓存，不访问成员集群，也不落库。

```bash
kubectl get clusterpods --field-selector metadata.namespace=order-prod
kubectl get clusterpods -l kumquat.io/application-id=application_xxx --field-selector status.phase=Running
```

| 筛选 | 写法 |
|------|------|
| 集群 | `--field-selector cluster=<name>` |
| 命名空间 | `--field-selector metadata.namespace=<ns>` |
| 名称 | `--field-selector metadata.name=<name>` |
| 节点 | `--field-selector spec.nodeName=<node>` |
| 阶段 | `--field-selector status.phase=Running` |
| 标签 | `-l <selector>`，如按应用 `kumquat.io/application-id=<id>` |

字段选择器只支持等值匹配，可以用逗号组合。结果按集群、命名空间、名称排序，支持 `limit` 和 `continue` 分页，`metadata.remainingItemCount` 给出剩余条数。

列表的 `sources` 字段逐个说明查询覆盖的集群：

- `synced: false`：该集群的 Pod 仍在首次加载，或 Engine 连不上它（`message` 说明原因），本页不含它的 Pod；
- `stale: true`：集群不是 Ready，返回的是它停止上报前最后看到的 Pod。

Kumquat API 在此之上按权限提供 `GET /api/v1/applications/{id}/pods`、`/workspaces/{id}/pods` 和 `/clusters/{id}/pods`，支持 `cluster`、`node`、`phase`、`name` 筛选（集群维度另有 `namespace`）和 `page`/`size` 分页，控制台应用和工作空间的“运行”标签页、集群的“Pod”标签页即使用它们。`GET /api/v1/pods` 跨所有集群列出 Pod，需要集群的读权限，支持同样的筛选（包括 `namespace`），控制台“平台 → Pod”页面使用它；这些 Pod 的日志和事件通过所在集群的接口读取。

### 日志与事件

日志和事件不进缓存，每次请求时经 Engine 的集群连接从成员集群实时读取。聚合 API 以“只创建、不存储”的请求对象提供（与 TokenReview 相同）：

| 资源 | `spec` | `status` |
|------|--------|----------|
| `clusterpodlogs`（`ClusterPodLog`） | `cluster`、`namespace`、`pod`，可选 `container`、`previous`（读上次退出的实例，即崩溃的那个）、`tailLines`（默认 500，最多 5000） | `content`；超过 2 MiB 时只保留末尾，`truncated: true` |
| `clusterpodevents`（`ClusterPodEvents`） | `cluster`、`namespace`、`pod` | `items`：类型、原因、消息、次数、首次与最近时间、上报组件，最近的在前 |

Kumquat API 对应提供 `GET /api/v1/{applications|workspaces|clusters}/{id}/pods/{pod}/log` 和 `.../events`，`cluster` 必填，集群维度还需要 `namespace`。API 先在该资源自己的 Pod 中找到这个 Pod，找不到返回 404，因此只能读到有权查看的资源的 Pod。容器还没有日志（未启动，或没有上一个实例）时返回 400，并带上成员集群的原因；Engine 或成员集群无法应答时返回 503。

读取日志需要成员集群上的 `pods/log` 的 `get` 权限，读取事件需要 `events` 的 `list` 权限。Agent chart 已包含这两项；Manager chart 也为本地 Hub 授予了 `pods/log`；远程 Hub 集群需要在注册时使用的凭据上授予这两项权限。

**缓存与内存**：Manager 与每个已接入且 Ready 的集群建立连接后即开始加载该集群的全部 Pod。缓存中的 Pod 只保留查询、心跳和配置回收需要的字段（元数据去掉 `managedFields` 和 last-applied 注解；容器只留名称、镜像、资源请求和 ConfigMap 引用；状态去掉逐容器的历史和镜像 ID），以控制十万级 Pod 的内存占用。查询在内存中过滤，不建额外索引。

## ManagedCluster

ManagedCluster 定义 Kumquat Engine 管理的成员集群。这是一个集群级别的资源（非命名空间）。

### 完整规范

```yaml
apiVersion: storage.kumquat.io/v1alpha1
kind: ManagedCluster
metadata:
  name: production-east
  labels:
    env: production
    region: us-east
    zone: us-east-1a
    provider: aws
    gpu: "true"
spec:
  # 连接模式
  connectionMode: Hub  # Hub | Edge (默认 Hub)
  
  # API Server 地址
  apiServer: https://prod-east.example.com:6443
  
  # Hub 模式：凭证引用
  secretRef:
    name: prod-east-credentials
  
  # 集群污点（用于调度过滤）
  taints:
  - key: dedicated
    value: special
    effect: NoSchedule
  
  # Addon 配置
  addons:
  - name: metrics-server
    enabled: true

status:
  # 集群状态
  state: Ready  # Pending | Ready | Offline | Rejected
  
  # 集群 ID
  id: "abc123"
  
  # Kubernetes 版本
  kubernetesVersion: "v1.28.4"
  
  # Agent 版本（Edge 模式）
  agentVersion: "v0.1.0"
  
  # API Server URL（Agent 上报）
  apiServerURL: "https://kubernetes.default.svc:443"
  
  # 最后心跳时间（Edge 模式）
  lastKeepAliveTime: "2024-01-15T10:30:00Z"
  
  # 节点统计
  nodeSummary:
  - name: default
    totalNum: 10
    readyNum: 10
  
  # 资源统计
  resourceSummary:
  - name: default
    allocatable:
      cpu: "80"
      memory: "320Gi"
      pods: "1100"
    allocated:
      cpu: "40"
      memory: "160Gi"
    allocating:
      cpu: "5"
      memory: "10Gi"
  
  # Addon 状态
  addonStatus:
  - name: metrics-server
    state: Running
  
  # 状态条件
  conditions:
  - type: Ready
    status: "True"
    lastTransitionTime: "2024-01-15T08:00:00Z"
    reason: ClusterHealthy
    message: "Cluster is healthy and responding"
```

### Spec 字段说明

| 字段 | 类型 | 必填 | 描述 |
|------|------|------|------|
| `connectionMode` | string | 否 | 连接模式: Hub 或 Edge，默认 Hub |
| `apiServer` | string | 否 | Kubernetes API Server 地址。若连接 Hub 集群自身，可填 `in-cluster://` |
| `secretRef` | *LocalObjectReference | 条件必填 | 凭证 Secret 引用。CEL 规则要求：在 Hub 模式下若 `apiServer != 'in-cluster://'` 则必须提供 |
| `taints` | []Taint | 否 | 集群污点 |
| `addons` | []ClusterAddon | 否 | Addon 配置 |

### 凭证 Secret 格式

Hub 模式需要提供凭证 Secret，支持以下字段：

```yaml
apiVersion: v1
kind: Secret
metadata:
  name: prod-east-credentials
  namespace: kumquat-system
type: Opaque
data:
  # CA 证书 (base64)
  caData: <base64-encoded-ca-cert>
  # 客户端证书 (base64) - 证书认证方式
  certData: <base64-encoded-client-cert>
  # 客户端私钥 (base64) - 证书认证方式
  keyData: <base64-encoded-client-key>
  # 或使用 Token 认证
  token: <base64-encoded-token>
```

### 连接模式

#### Hub 模式

Manager 直接连接集群，需要提供凭证（连接 Hub 本地集群时可使用 `apiServer: in-cluster://` 并省略 `secretRef`）：

```yaml
apiVersion: storage.kumquat.io/v1alpha1
kind: ManagedCluster
metadata:
  name: hub-cluster
  labels:
    env: production
spec:
  connectionMode: Hub
  apiServer: https://api.hub-cluster.example.com:6443
  secretRef:
    name: hub-cluster-credentials
```

#### Edge 模式

Agent 主动连接 Manager，通过隧道通信：

```yaml
apiVersion: storage.kumquat.io/v1alpha1
kind: ManagedCluster
metadata:
  name: edge-cluster
  labels:
    env: edge
spec:
  connectionMode: Edge
  # apiServer 可选，Agent 会自动上报
  # secretRef 可选，Edge 模式可通过 Tunnel 获取凭证
```

### 集群标签规范

建议使用以下标签便于调度：

| 标签 | 示例值 | 用途 |
|------|--------|------|
| `env` | production, staging, dev | 环境选择 |
| `region` | us-east, cn-north, eu-west | 地理区域 |
| `zone` / `topology.kubernetes.io/zone` | us-east-1a | 可用区 |
| `provider` | aws, azure, gcp, on-prem | 云提供商 |
| `gpu` | true, false | GPU 可用性 |

---

## Workspace

Workspace 用于逻辑隔离，在多个集群中统一创建和管理命名空间。这是一个集群级别的资源。

### 完整规范

```yaml
apiVersion: workspace.kumquat.io/v1alpha1
kind: Workspace
metadata:
  name: team-backend
spec:
  # 命名空间名称（默认使用 Workspace 名称）
  name: backend-ns
  
  # 集群选择器
  clusterSelector:
    matchLabels:
      env: production
  
  # 资源约束
  resourceConstraints:
    # ResourceQuota
    quota:
      hard:
        requests.cpu: "100"
        requests.memory: "200Gi"
        limits.cpu: "200"
        limits.memory: "400Gi"
        pods: "1000"
    # LimitRange
    limitRange:
      limits:
      - type: Container
        default:
          cpu: 500m
          memory: 512Mi
        defaultRequest:
          cpu: 100m
          memory: 128Mi

status:
  # 已成功应用的集群
  appliedClusters:
  - cluster-a
  - cluster-b
  
  # 下发失败的集群列表及原因
  failedClusters: []
  
  # 状态条件
  conditions:
  - type: Ready
    status: "True"
    lastTransitionTime: "2024-01-15T10:00:00Z"
    reason: NamespacesCreated
```

### Spec 字段说明

| 字段 | 类型 | 必填 | 描述 |
|------|------|------|------|
| `name` | string | 否 | 命名空间名称，默认使用 Workspace 名称 |
| `clusterSelector` | *LabelSelector | 否 | 选择目标集群 |
| `resourceConstraints` | *WorkspaceConstraints | 否 | 资源约束配置（Quota 及 LimitRange） |

### Status 字段说明

| 字段 | 类型 | 描述 |
|------|------|------|
| `appliedClusters` | []string | 成功下发命名空间与配额的集群名称列表 |
| `failedClusters` | []ClusterError | 下发失败的集群及错误详情（包含 `name`, `message`, `lastTransitionTime`） |
| `conditions` | []Condition | 状态条件列表 |

### 使用示例

#### 团队工作空间

```yaml
apiVersion: workspace.kumquat.io/v1alpha1
kind: Workspace
metadata:
  name: team-frontend
spec:
  clusterSelector:
    matchLabels:
      env: production
  resourceConstraints:
    quota:
      hard:
        requests.cpu: "50"
        requests.memory: "100Gi"
        pods: "500"
```

---

## 北向 REST API 体系

除了底层的 Kubernetes CRD 声明式接口之外，Kumquat 还通过 `apiserver` 组件向上层平台、CLI (`kumctl`) 以及开发者提供了一整套**北向 HTTP REST API**：

- **认证与用户**：`/api/v1/auth/login`, `/api/v1/auth/me`, `/api/v1/users`, `/api/v1/roles`
- **层级租户模型**：`/api/v1/modules`（树形模块管理）, `/api/v1/projects`（项目归属）
- **多集群资源管控**：`/api/v1/workspaces`, `/api/v1/applications`, `/api/v1/clusters`
- **异步操作与幂等追溯**：`/api/v1/operations`（列表，可按 `resourceId`、`state`、`kind`、`action` 过滤，`actor=me` 只看自己发起的）, `/api/v1/operations/{id}`（支持通过 `Idempotency-Key` 保证写入幂等与异步任务追踪）

约定：

- **标识符**：请求与响应中的 ID 一律是带前缀的公开字符串（`user_…`、`role_…`、`module_…`、`project_…`、`workspace_…`、`application_…`、`cluster_…`、`op_…`），数据库数字 ID 不对外暴露。
- **字段命名**：JSON 字段统一 camelCase（`roleId`、`moduleId`、`parentId`、`createdAt`）。
- **授权**：所有路由按调用者角色的权限表（`resource × action`，支持 `*` 通配，deny 优先）校验，唯一按角色名判断的是接管（adopt）已有 Kubernetes 对象，仅限管理员。非管理员还受模块子树约束：子树外的模块、项目、用户、工作空间、应用和操作返回 403/404。集群是共享基础设施，不按模块限定。
- **集群接入**：集群的 `source` 字段记录它的接入方式，也决定谁管理它的生命周期：
  - `api`（Hub 模式）：管理员通过 `POST /clusters` 提交名称、kubeconfig 和标签，Engine 主动连接集群。API 先用 kubeconfig 实际访问一次集群，凭证只写入 Engine 命名空间下的 Secret `hub-creds-<name>`，不落库也不回显。这类集群可以通过 `PUT /clusters/{id}` 替换标签、污点或轮换凭证。集群里没有 Agent，Engine Manager 为每个这样的集群运行一个心跳 goroutine，从该集群的 informer 缓存汇总节点、资源和版本，状态字段与 Agent 集群一致。

  成员集群中的凭证身份需要 Engine 下发工作负载所需的权限。注册时 API 至少会校验它能列出 namespaces、nodes 和全部命名空间的 pods（Engine 用这些计算集群容量）。例如：

  ```bash
  kubectl -n kube-system create serviceaccount kumquat-engine
  kubectl create clusterrolebinding kumquat-engine --clusterrole=cluster-admin --serviceaccount=kube-system:kumquat-engine
  kubectl -n kube-system create token kumquat-engine --duration=8760h   # 写入 kubeconfig 的 user.token
  ```
  - `agent`（Edge 模式）：成员集群中的 Agent 自行注册并主动连接 Engine。API 将其发现为 `discovered`（待纳管），管理员通过 `POST /clusters/{id}/adopt` 纳管后才可使用。纳管前 Engine 中集群保持 Pending：Agent 不发送心跳，Manager 不做心跳判定，调度器和工作空间都不会使用它。纳管结果记录在 Engine 的 `ManagedCluster.spec.adopted`，API 状态以 Engine 为准。
  - `engine`：在 Engine 中直接声明的集群，例如 `apiServer: in-cluster://` 的 Engine 宿主集群。Hub 模式的这类集群与 `api` 集群一样创建即纳管；直接声明的 Edge 集群与 Agent 集群一样需要纳管。
  - Hub 模式的集群由管理员提供凭证、Engine 主动连接，创建即为已纳管状态，没有纳管步骤，对它调用纳管接口返回 409。调度器只选择 Ready 状态的集群：已纳管且心跳新鲜。
  - **标签与污点**：所有集群都可通过 `PUT /clusters/{id}` 设置 `labels` 和 `taints`（均为整体替换）。工作空间按标签选择集群；只有 `clusterTolerations` 容忍该污点的应用才会被调度到带污点的集群。只有 `api` 集群接受 kubeconfig。`agent`/`engine` 集群的操作类型为 `configure`，Kumquat 自己维护的保留标签（`kumquat.io/registration-source`、`app.kubernetes.io/managed-by`）不能设置，并会被保留。
  - **删除**（`DELETE /clusters/{id}`）规则取决于集群的运行方式：
    - Edge（Agent）集群：必须先停掉 Agent。集群处于 Ready 时 API 返回 409；停掉 Agent 并等心跳超时变为 Offline 后再删除，从未纳管的集群可以直接删除。Engine 随后吊销该集群的引导令牌，Agent 无法再次注册。
    - 在此注册的 Hub 集群：必须没有应用部署在上面，否则返回 409 并列出这些应用。Engine 随后清理工作空间在该集群上创建的命名空间，再删除集群及其保存的凭据。
    - Engine 宿主集群以及直接在 Engine 中声明的其他 Hub 集群不能通过 API 删除（409）。

    Engine 用 finalizer `storage.kumquat.io/cluster-protection` 保护每个 `ManagedCluster`，无论由谁发起删除，都会自行再次检查上述条件。在 Engine 释放集群之前，记录保持 `deleting` 状态，`observed.cluster.deletionBlocked` 说明还在等待什么。已从 Engine 中移除的集群记录会被自动归档。

完整的 REST API 契约定义与入参出参结构，请查阅 OpenAPI 规范文件：
- [`apiserver/openapi/openapi.yaml`](../../apiserver/openapi/openapi.yaml)

---

## 状态码参考

### Application 状态

| SchedulingPhase | 描述 |
|-----------------|------|
| `Pending` | 等待调度 |
| `Scheduling` | 正在调度 |
| `Scheduled` | 调度完成 |
| `Descheduling` | 正在取消调度 |
| `Failed` | 调度失败 |

| HealthPhase | 描述 |
|-------------|------|
| `Healthy` | 所有副本就绪 |
| `Progressing` | 正在更新中 |
| `Degraded` | 部分副本不可用 |
| `Unknown` | 状态未知 |

| ClusterPhase | 描述 |
|--------------|------|
| `Healthy` | 该集群中应用健康 |
| `Progressing` | 该集群中应用正在更新 |
| `Degraded` | 该集群中应用部分不可用 |
| `Unknown` | 状态未知 |

### ManagedCluster 状态

| State | 描述 |
|-------|------|
| `Pending` | 等待批准/连接 |
| `Ready` | 集群健康可用 |
| `Offline` | 集群离线（心跳超时） |
| `Rejected` | 集群注册被拒绝 |

## 相关文档

- [架构设计](architecture.md) - 整体架构概述
- [调度器设计](scheduler.md) - 调度与策略说明
- [Topology Spread 指南](topology_spread.md) - 多区域/多可用区分布说明
- [Edge 集群管理](edge.md) - Edge 模式配置
