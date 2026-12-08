# Addon 扩展设计

[English](../en/addon.md)

## 概述

Kumquat Engine 采用 **Addon（插件）机制** 实现功能扩展,支持将第三方组件无缝集成到多集群管理平台中。本文档介绍 Addon 的核心架构、实现原理和使用方法。

## 架构总览

![Addon Architecture](../images/addon_architecture.drawio.png)

## 核心概念

### 1. Addon 接口定义

Addon 是 Kumquat Engine 扩展功能的标准接口,每个 Addon 需要实现以下方法:

```go
type Addon interface {
    // Name 返回 Addon 的唯一标识符
    Name() string
    
    // ManagerController 返回 Manager 端控制器实现
    // 如果 Addon 仅在 Agent 端运行,返回 nil
    ManagerController(mgr ctrl.Manager) (AddonController, error)
    
    // AgentController 返回 Agent 端控制器实现
    // 如果 Addon 仅在 Manager 端运行,返回 nil
    AgentController(mgr ctrl.Manager) (AddonController, error)
    
    // Manifests 返回 Addon 所需的通用 CRD 或资源
    Manifests() []runtime.Object
}
```

### 2. AddonController 接口

AddonController 定义了 Addon 的协调逻辑:

```go
type AddonController interface {
    // Reconcile 处理 Addon 的生命周期
    // 包括安装、升级、配置更新、卸载等
    Reconcile(ctx context.Context, config AddonConfig) error
}

type AddonConfig struct {
    ClusterName string            // 目标集群名称
    Config      map[string]string // Addon 配置
    Client      client.Client     // Kubernetes 客户端
}
```

### 3. 双侧控制器模式

Kumquat Engine 采用 **双侧控制器模式**,将 Addon 的部署分为 Manager 端和 Agent 端:

| 端 | 职责 | 适用场景 |
|----|------|---------|
| **Manager 端** | 在 Hub 集群部署核心组件 | Broker、控制平面、配置管理 |
| **Agent 端** | 在成员集群部署工作负载 | Operator、数据平面、本地代理 |

运行方式：
- Manager 端和 Agent 端分别部署、升级
- Hub 模式下 Manager 直接访问成员集群
- Edge 模式下 Agent 通过反向隧道连接 Manager

## 全局注册机制

### 1. 注册表实现

Kumquat Engine 使用全局注册表管理所有 Addon:

```go
// internal/addon/manager.go
var globalRegistry = &defaultRegistry{
    registry: make(map[string]Addon),
}

func Register(addon Addon) {
    globalRegistry.Register(addon)
}

func Get(name string) Addon {
    return globalRegistry.Get(name)
}

func List() []Addon {
    return globalRegistry.List()
}
```

### 2. 自动注册

使用 Go 的 `init()` 函数实现自动注册:

```go
// internal/addon/mcs/mcs.go
func init() {
    addon.Register(&MCSAddon{})  // 程序启动时自动注册
}
```

### 3. 控制器初始化

Manager 启动时,AddonReconciler 会自动初始化所有已注册的 Addon:

```go
func (r *AddonReconciler) SetupWithManager(mgr ctrl.Manager) error {
    r.Controllers = make(map[string]addon.AddonController)
    
    // 遍历所有已注册的 Addon
    for _, a := range r.getRegistry().List() {
        c, err := a.ManagerController(mgr)
        if err != nil {
            return err
        }
        if c != nil {
            r.Controllers[a.Name()] = c
        }
    }
    
    return ctrl.NewControllerManagedBy(mgr).
        For(&storagev1alpha1.ManagedCluster{}).
        Complete(r)
}
```

## 配置传递机制

### 配置流程

```
1. 用户在 ManagedCluster.Spec.Addons 中启用 Addon:
   ManagedCluster {
       Spec: {
           Addons: [{
               Name: "mcs-lighthouse",
               Enabled: true,
               Config: {
                   "brokerChartVersion": "0.23.0-m0",
                   "submarinerChartVersion": "0.23.0-m0",
               }
           }]
       }
   }

2. Manager 端 AddonReconciler 监听变更:
   ├─ 调用 ManagerController.Reconcile()
   ├─ 部署核心组件(Broker)
   ├─ 获取连接信息(token, ca)
   └─ 更新 ManagedCluster.Spec.Addons[].Config:
       {
           "brokerURL": "https://manager-api:6443",
           "brokerToken": "eyJhbG...",
           "brokerCA": "LS0tLS...",
           "brokerNamespace": "submariner-k8s-broker"
       }

3. Agent 端通过 WebSocket 隧道同步配置:
   ├─ 监听 ManagedCluster 更新
   ├─ 读取最新的 Config
   └─ 调用 AgentController.Reconcile()
       └─ 部署工作负载组件(Operator)
```

### 配置回写示例

```go
// Manager 端将 Broker 连接信息回写到 CRD
func (c *ManagerController) Reconcile(ctx context.Context, config addon.AddonConfig) error {
    // 1. 部署 Broker
    if err := c.ensureBroker(ctx, config); err != nil {
        return err
    }
    
    // 2. 获取 Broker 连接信息
    brokerInfo, err := c.getBrokerInfo(ctx, config.Config)
    if err != nil {
        return err
    }
    
    // 3. 更新 ManagedCluster.Spec.Addons[].Config
    cluster := &storagev1alpha1.ManagedCluster{}
    if err := config.Client.Get(ctx, types.NamespacedName{Name: config.ClusterName}, cluster); err != nil {
        return err
    }
    
    for i, addon := range cluster.Spec.Addons {
        if addon.Name == AddonName {
            cluster.Spec.Addons[i].Config["brokerURL"] = brokerInfo["brokerURL"]
            cluster.Spec.Addons[i].Config["brokerToken"] = brokerInfo["brokerToken"]
            cluster.Spec.Addons[i].Config["brokerCA"] = brokerInfo["brokerCA"]
            break
        }
    }
    
    return config.Client.Update(ctx, cluster)
}
```

## 实现机制

| 机制 | 行为 |
|------|------|
| **全局注册表** | Addon 通过 `init()` 注册到全局注册表 |
| **双侧控制器** | Manager 端部署 Hub 组件，Agent 端部署成员集群组件 |
| **配置回写** | Manager 将连接信息写入 CRD，Agent 从 CRD 读取配置 |
| **Helm 集成** | 使用 Helm 安装、升级和卸载组件 |
| **变更检测** | 使用 `lastConfig` 缓存和 key 比较判断配置是否变化 |
| **自定义 Values** | 从 ConfigMap 或 Secret 读取 Helm values |
| **重复协调** | `InstallOrUpgrade` 处理重复的协调请求 |

## 使用约定

### 1. Addon 命名规范

- 使用小写字母和连字符
- 格式: `<功能>-<类型>`
- 示例: `mcs-lighthouse`, `istio-mesh`, `monitoring-prometheus`

### 2. 配置管理

- 将敏感信息存储在 Secret 中
- 使用 ConfigMap 存储非敏感配置
- 支持环境变量覆盖默认值

### 3. 错误处理

- 区分临时错误和永久错误
- 临时错误返回 error 触发重试
- 永久错误更新状态并停止重试

### 4. 版本兼容性

- 在 Addon 中记录支持的版本范围
- 提供版本升级路径
- 支持降级回滚

## 内置 Addon 列表

| Addon 名称 | 功能 | Manager 端 | Agent 端 |
|-----------|------|-----------|---------|
| [**mcs-lighthouse**](addons/mcs-lighthouse.md) | 跨集群服务发现 | Broker | Submariner Operator |
| [**kruise-rollout**](addons/kruise-rollout.md) | 跨集群渐进式发布 | 状态协调 | kruise-rollout 安装 |
| [**victoriametrics**](addons/victoriametrics.md) | 多集群监控 | VictoriaMetrics Single | vmagent |

## 开发自定义 Addon

### 1. 实现 Addon 接口

```go
package myaddon

import (
    "github.com/fize/kumquat/engine/internal/addon"
    ctrl "sigs.k8s.io/controller-runtime"
)

func init() {
    addon.Register(&MyAddon{})
}

type MyAddon struct{}

func (a *MyAddon) Name() string {
    return "my-addon"
}

func (a *MyAddon) ManagerController(mgr ctrl.Manager) (addon.AddonController, error) {
    return &MyManagerController{
        client: mgr.GetClient(),
    }, nil
}

func (a *MyAddon) AgentController(mgr ctrl.Manager) (addon.AddonController, error) {
    return &MyAgentController{}, nil
}

func (a *MyAddon) Manifests() []runtime.Object {
    return []runtime.Object{
        // CRD 定义
    }
}
```

### 2. 实现控制器

```go
type MyManagerController struct {
    client client.Client
}

func (c *MyManagerController) Reconcile(ctx context.Context, config addon.AddonConfig) error {
    // 实现协调逻辑
    // 1. 检查是否已安装
    // 2. 部署组件
    // 3. 更新配置
    return nil
}
```

### 3. 注册 Addon

在 `main.go` 中导入 Addon 包:

```go
import (
    _ "github.com/fize/kumquat/engine/internal/addon/mcs"
    _ "github.com/your-org/kumquat-addons/my-addon"  // 第三方 Addon
)
```

## 故障排查

### 1. Addon 未生效

**症状**: 启用 Addon 后无反应

**排查步骤**:
```bash
# 1. 检查 ManagedCluster 状态
kubectl get managedcluster <name> -o yaml

# 2. 查看 Manager 日志
kubectl logs -n kumquat-system deployment/engine-manager

# 3. 检查 Addon 是否注册
# 在 Manager 日志中搜索 "Addon registered"
```

### 2. Helm 安装失败

**症状**: Addon 报错 "failed to install via Helm"

**排查步骤**:
```bash
# 1. 检查 Helm Chart 是否存在
helm search repo submariner

# 2. 手动测试 Helm 安装
helm install test-submariner submariner-operator \
  --namespace submariner-operator \
  --set broker.server=<broker-url>

# 3. 检查集群资源
kubectl get all -n submariner-k8s-broker
```

### 3. 配置未同步

**症状**: Agent 端未收到更新后的配置

**排查步骤**:
```bash
# 1. 检查 WebSocket 连接
kubectl logs -n kumquat-system deployment/engine-agent | grep "WebSocket"

# 2. 查看 ManagedCluster 配置
kubectl get managedcluster <name> -o jsonpath='{.spec.addons}'

# 3. 检查 Agent 日志
kubectl logs -n kumquat-system deployment/engine-agent
```

## 相关文档

- [架构设计](architecture.md) - Kumquat Engine 整体架构
- [Edge 集群管理](edge.md) - WebSocket 隧道实现
- [API 参考](api.md) - ManagedCluster CRD 规范
