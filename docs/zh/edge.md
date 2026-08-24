# Edge 集群管理

[English](../en/edge.md)

## 概述

Kumquat Engine 支持两种集群连接模式：

| 模式 | 连接方向 | 适用场景 |
|------|---------|----------|
| **Hub** | Manager → 集群 | 可直接访问 API Server 的集群 |
| **Edge** | Agent → Manager | NAT/防火墙后的集群 |

本文档介绍 Edge 模式的配置和使用方法。

## Edge 模式架构

![Edge Architecture](../images/edge_arch.drawio.png)

## 连接流程

1. **Agent 启动**：Agent 读取配置和 Secret 凭据，准备连接到 Manager
2. **建立连接**：Agent 向 Manager 的 `/connect` 端点发起 WebSocket 隧道连接
3. **身份验证**：Manager 验证 Agent 提供的 Bootstrap Token / ServiceAccount 凭据
4. **维持心跳**：连接建立后，Agent 每 60 秒发送一次心跳保活
5. **请求转发**：Manager 的 API 请求通过隧道转发到 Edge 集群

## 部署 Agent

### 前提条件

- Hub 集群已部署 Kumquat Engine Manager 并生成证书
- Edge 集群可访问 Manager 的 WebSocket 隧道端口
- 已通过 Bootstrap 脚本在 Hub 与 Edge 生成凭证 Secret

### 使用 Helm 安装

```bash
# 创建命名空间
kubectl create namespace kumquat-system

# 安装 Agent
helm install engine-agent ./charts/agent \
  --namespace kumquat-system \
  --set clustername="edge-cluster-01" \
  --set manager.master="https://HUB_API_SERVER:6443" \
  --set manager.tunnel="wss://manager.example.com:8443" \
  --set manager.existingSecret="engine-agent-bootstrap"
```

### Helm 配置参数

```yaml
# values.yaml 示例
# 集群名称（必须唯一，与 Hub 侧 ManagedCluster 资源名一致）
clustername: "edge-cluster-01"
heartbeatInterval: 1m

manager:
  # Hub API Server 地址
  master: "https://HUB_API_SERVER:6443"
  # Manager WebSocket 隧道端点
  tunnel: "wss://manager.example.com:8443"
  # 凭证 Secret 名称（包含 token, hub-ca.crt, tunnel-ca.crt）
  existingSecret: "engine-agent-bootstrap"
  tokenKey: token
  hubCAKey: hub-ca.crt
  tunnelCAKey: tunnel-ca.crt

image:
  repository: kumquat/engine
  tag: latest

resources:
  requests:
    cpu: 100m
    memory: 128Mi
  limits:
    cpu: 500m
    memory: 512Mi
```

## 注册 Edge 集群

在 Hub 集群创建 ManagedCluster 资源：

```yaml
apiVersion: storage.kumquat.io/v1alpha1
kind: ManagedCluster
metadata:
  name: edge-cluster-01
  labels:
    env: production
    topology.kubernetes.io/region: edge-site-1
    topology.kubernetes.io/zone: zone-a
spec:
  # 设置连接模式为 Edge
  connectionMode: Edge
  
  # 可选：设置集群污点
  taints:
  - key: "location"
    value: "edge"
    effect: PreferNoSchedule
```

## 查看集群状态

```bash
# 查看所有集群
kubectl get managedcluster -o wide

# 查看集群详情
kubectl get managedcluster edge-cluster-01 -o yaml
```

输出示例：

```yaml
status:
  # 集群状态 (Pending | Ready | Offline | Rejected)
  state: Ready
  
  # Kubernetes 版本
  kubernetesVersion: v1.28.0
  
  # Agent 版本
  agentVersion: latest
  
  # API Server URL (Agent 上报)
  apiServerURL: https://kubernetes.default.svc:443
  
  # 最后保活心跳时间
  lastKeepAliveTime: "2026-02-02T12:00:00Z"
  
  # 节点统计
  nodeSummary:
  - name: default
    totalNum: 3
    readyNum: 3
  
  # 资源统计
  resourceSummary:
  - name: default
    allocatable:
      cpu: "8"
      memory: "32Gi"
      pods: "110"
    allocated:
      cpu: "2"
      memory: "8Gi"
  
  # 状态条件
  conditions:
  - type: Ready
    status: "True"
    reason: ClusterHealthy
    message: "Cluster is healthy and responding"
```

## 认证与安全机制

### 远程 Agent Bootstrap 机制

Kumquat Engine 推荐使用外部管理的 Bootstrap 材料（详见 [Remote Agent Bootstrap 指南](../../charts/manager/REMOTE_BOOTSTRAP.md)）。

通过 `./charts/manager/scripts/create-bootstrap-secrets.sh` 脚本可自动完成 Hub 侧与 Edge 侧的 Secret 初始化：

1. **Hub 侧 Token**：生成具有特定 cluster claim 的 Bootstrap Secret，赋予专属 RBAC 组（`system:bootstrappers:engine-agent:<cluster>`），仅能访问该集群对应的 `ManagedCluster` 资源。
2. **Edge 侧凭证 Secret**：包含 `token`、`hub-ca.crt`、`tunnel-ca.crt`，保证 Agent 双向 TLS 连接的安全校验。

### Agent RBAC 权限（最小权限原则）

Agent 遵循最小权限原则，仅拥有 Engine 进行工作空间和应用下发所需的 Kubernetes 权限（命名空间、配额、工作负载控制器、Jobs/CronJobs 和 PDBs），**无需且不应授予 `cluster-admin` 角色**。如果需要开启 Addon 安装能力，可通过 `--set addons.enabled=true` 单独启用 Helm 部署相关权限。

## 常见问题排查

### Agent 无法连接到 Manager

1. **检查网络连通性**
   ```bash
   # 从 Edge 集群节点测试
   curl -v https://manager.example.com:8443/healthz
   ```

2. **验证认证凭据**
   ```bash
   # 检查 Secret 是否存在于 kumquat-system
   kubectl get secret engine-agent-bootstrap -n kumquat-system
   ```

3. **查看 Agent 日志**
   ```bash
   kubectl logs -n kumquat-system -l app.kubernetes.io/name=agent -f
   ```

### 连接不稳定

1. **检查网络延迟**
   ```bash
   ping manager.example.com
   ```

2. **调整心跳与超时时间**
   - 默认：60 秒心跳间隔（`--heartbeat-interval=1m`），5 分钟离线判定（`--heartbeat-timeout=5m`）
   - 高延迟或不稳定网络可适当调整参数

### 集群状态显示 Offline

1. **检查 Agent 运行状态**
   ```bash
   kubectl get pods -n kumquat-system -l app.kubernetes.io/name=agent
   ```

2. **查看 Agent 日志**
   ```bash
   kubectl logs -n kumquat-system deployment/engine-agent --tail=100
   ```

3. **检查 Manager 端连接状态**
   ```bash
   # 在 Hub 集群查看 Manager 日志
   kubectl logs -n kumquat-system deployment/engine-manager | grep edge-cluster-01
   ```

## 安全建议

### 网络安全

1. **TLS 加密**：所有隧道通信都通过 TLS 加密
2. **证书验证**：Agent 通过 `tunnel-ca.crt` 验证 Manager 的 TLS 证书
3. **最小化暴露**：只需从 Edge 集群出站到 Manager

### 认证安全

1. **定期轮换 Token**：定期更新 Bootstrap Token，Secret 挂载文件会自动热加载
2. **最小权限原则**：为 Agent 的 ServiceAccount 配置最小必要权限，避免使用 `cluster-admin`
3. **审计日志**：启用隧道连接的审计日志

### 生产环境建议配置

```yaml
# Agent Deployment 安全加固
spec:
  template:
    spec:
      securityContext:
        runAsNonRoot: true
        runAsUser: 1000
        fsGroup: 1000
      containers:
      - name: agent
        securityContext:
          allowPrivilegeEscalation: false
          readOnlyRootFilesystem: true
          capabilities:
            drop:
            - ALL
```

## 相关文档

- [架构设计](architecture.md) - 系统整体架构
- [API 参考](api.md) - ManagedCluster 资源详解
