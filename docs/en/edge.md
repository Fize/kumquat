# Edge Cluster Management

[中文文档](../zh/edge.md)

## Overview

Kumquat Engine supports two cluster connection modes:

| Mode | Connection Direction | Use Case |
|------|---------------------|----------|
| **Hub** | Manager → Cluster | Data center clusters with accessible API servers |
| **Edge** | Cluster → Manager | Edge clusters behind NAT/firewall |

This document focuses on Edge mode's tunnel connection mechanism, the Kumquat Engine Agent, and operation guide.

## Architecture

![Edge Architecture](../images/edge_arch.drawio.png)

## Tunnel Protocol

### Connection Flow

```
1. Agent Initialization
   ├── Read ManagedCluster configuration
   ├── Get Hub Manager address
   └── Prepare authentication credentials

2. Establish Connection
   ├── Create WebSocket connection to Manager /connect endpoint
   ├── Send authentication headers:
   │   ├── Authorization: Bearer <bootstrap-token>
   │   ├── X-Kumquat-Cluster-Name: <cluster-name>
   │   └── X-Remotedialer-ID: <cluster-name>
   └── Wait for connection confirmation

3. Maintain Connection
   ├── Send heartbeat every 60 seconds (1 minute)
   ├── Monitor connection status
   └── Auto reconnect on failure (exponential backoff)

4. Handle Requests
   ├── Receive request from Manager through tunnel
   ├── Forward to local API server
   └── Return response through tunnel
```

### Authentication & Bootstrap Security

#### Remote Bootstrap Mechanism

Kumquat Engine uses externally managed Bootstrap material (see [Remote Agent Bootstrap Guide](../../charts/manager/REMOTE_BOOTSTRAP.md)).

Run `./charts/manager/scripts/create-bootstrap-secrets.sh` to automatically generate Secret materials for both Hub and Edge:

1. **Hub Bootstrap Token**: Secret with cluster-derived ID and claim, bound to RBAC group `system:bootstrappers:engine-agent:<cluster>`.
2. **Edge Credential Secret**: Contains `token`, `hub-ca.crt`, and `tunnel-ca.crt` for strict dual-TLS verification.

#### Agent RBAC (Least Privilege)

The agent uses least privilege RBAC, having only permissions for workspace and application projection (namespaces, quotas, limits, workloads, Jobs/CronJobs, PDBs). **Do not grant `cluster-admin` to the agent.** Addon installation permissions can be opted-in via `--set addons.enabled=true`.

## Agent Deployment

### Prerequisites

1. Hub cluster with Kumquat Engine Manager running and TLS certificate configured
2. Network connectivity from Edge cluster to Manager's WebSocket tunnel port
3. Bootstrap credential Secret created on both Hub and Edge

### Installation via Helm

```bash
# Create namespace
kubectl create namespace kumquat-system

# Install Agent
helm install engine-agent ./charts/agent \
  --namespace kumquat-system \
  --set clustername="edge-cluster-01" \
  --set manager.master="https://HUB_API_SERVER:6443" \
  --set manager.tunnel="wss://manager.example.com:8443" \
  --set manager.existingSecret="engine-agent-bootstrap"
```

### Helm Values

```yaml
# charts/agent/values.yaml
clustername: "edge-cluster-01"
heartbeatInterval: 1m

manager:
  master: "https://HUB_API_SERVER:6443"
  tunnel: "wss://manager.example.com:8443"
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

## ManagedCluster Configuration

### Registering an Edge Cluster

```yaml
apiVersion: storage.kumquat.io/v1alpha1
kind: ManagedCluster
metadata:
  name: edge-cluster-01
  labels:
    env: production
    topology.kubernetes.io/region: edge-site-1
spec:
  # Set connection mode to Edge
  connectionMode: Edge
  
  # Optional: Cluster taints
  taints:
  - key: "location"
    value: "edge"
    effect: PreferNoSchedule
```

### Status Monitoring

```bash
# Check cluster status
kubectl get managedcluster edge-cluster-01 -o yaml

# Status output
status:
  state: Ready  # Pending | Ready | Offline | Rejected
  kubernetesVersion: v1.28.0
  agentVersion: latest
  apiServerURL: https://kubernetes.default.svc:443
  lastKeepAliveTime: "2026-02-02T12:00:00Z"
  nodeSummary:
  - name: default
    totalNum: 3
    readyNum: 3
  resourceSummary:
  - name: default
    allocatable:
      cpu: "8"
      memory: "32Gi"
      pods: "110"
    allocated:
      cpu: "2"
      memory: "8Gi"
  conditions:
  - type: Ready
    status: "True"
    reason: ClusterHealthy
    message: "Cluster is healthy and responding"
```

## Troubleshooting

### Connection Issues

#### Agent Cannot Connect to Manager

1. **Check network connectivity**
   ```bash
   # From Edge cluster node
   curl -v https://manager.example.com:8443/healthz
   ```

2. **Verify bootstrap token**
   ```bash
   # On Hub cluster
   kubectl get secret -n kube-system | grep bootstrap-token
   ```

3. **Check Agent logs**
   ```bash
   kubectl logs -n kumquat-system -l app=engine-agent -f
   ```

#### Connection Unstable

1. **Check heartbeat timeout settings**
   - Default: 30 seconds interval, 90 seconds timeout
   - Increase timeout in high-latency networks

2. **Monitor network latency**
   ```bash
   # Check round-trip time
   ping manager.example.com
   ```

### Authentication Failures

#### Invalid Bootstrap Token

```
Error: authentication failed: invalid bootstrap token
```

**Solution:**
1. Verify token format: `<token-id>.<token-secret>`
2. Check token exists in Hub cluster:
   ```bash
   kubectl get secret -n kube-system bootstrap-token-<token-id>
   ```

#### Permission Denied

```
Error: forbidden: User "system:serviceaccount:..." cannot list resource
```

**Solution:**
1. Verify ClusterRoleBinding exists
2. Check ServiceAccount has required permissions

### Debugging Commands

```bash
# Check Agent status
kubectl get pods -n kumquat-system -l app=engine-agent

# View Agent logs
kubectl logs -n kumquat-system deployment/engine-agent -f

# Check ManagedCluster status
kubectl get managedcluster -o wide

# Describe cluster for details
kubectl describe managedcluster edge-cluster-01

# Check events
kubectl get events -n kumquat-system --sort-by='.lastTimestamp'
```

## Security Considerations

### Network Security

1. **TLS Encryption**: All tunnel traffic is encrypted via TLS
2. **Certificate Verification**: Agent verifies Manager's certificate
3. **Firewall Rules**: Only outbound connections required from Edge

### Authentication Security

1. **Token Rotation**: Regularly rotate bootstrap tokens
2. **Minimal Permissions**: Use ServiceAccount with least required permissions
3. **Audit Logging**: Enable audit logs for tunnel connections

### Recommended Production Settings

```yaml
# Agent deployment with security hardening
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

## Related Documentation

- [Architecture Overview](architecture.md) - System architecture
- [API Reference](api.md) - ManagedCluster CRD specification
