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
   ├── Wait for adoption: until an administrator adopts the cluster
   │   (spec.adopted: true) it stays Pending, sends no heartbeat and
   │   receives no workloads
   ├── Once adopted, send heartbeat every 60 seconds (1 minute)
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

#### Adoption Guard

An agent must update its own `ManagedCluster` (it publishes credentials there), and RBAC cannot restrict fields. The manager therefore serves an admission check (chart value `agentAdoptionGuard`, on by default) that confines requests authenticated as an agent (group `system:bootstrappers:engine-agent:<cluster>`) to what an agent writes:

- It may change only its credential annotations (`cluster.kumquat.io/credentials-*`, `cluster.kumquat.io/apiserver-url`) and the `kumquat.io/registration-source` label (to `agent`).
- It cannot change any `spec` field: not adopt itself (`spec.adopted`, or switch to Hub mode, which counts as adopted), and not change the fields the manager acts on (`spec.secretRef`, `spec.apiServer`, `spec.taints`, `spec.addons`). Otherwise an agent could make the manager send another cluster's credentials through its tunnel, or shed the taints an administrator set.
- It cannot change other labels (workspaces and placement select clusters by label), other annotations, or finalizers.
- It registers only an unadopted cluster whose spec is just `connectionMode: Edge`.

- Only agent requests reach the check (webhook `matchConditions`); the API, the manager, administrators and the host cluster's agent never go through it.
- Only the main resource is checked, never `/status`, so heartbeats are unaffected. Because an agent writes its own status, the scheduler checks `spec.adopted` in addition to `state`, and the heartbeat merge-patches only its own fields, never the `state` the manager owns.
- It fails closed (`failurePolicy: Fail`): while the manager is unavailable an agent cannot change its `ManagedCluster`, which delays credential rotation until the manager returns.
- Requires Kubernetes 1.28 or later (`matchConditions`).

#### Deleting an Edge Cluster

An Edge cluster is deleted only after its agent is stopped. While the cluster is Ready, the API refuses the deletion (409), and the manager's finalizer `storage.kumquat.io/cluster-protection` keeps a `ManagedCluster` deleted by other means until the cluster is no longer Ready (condition `DeletionBlocked`, reason `AgentRunning`). Uninstall the agent (`helm uninstall`), wait for the heartbeat timeout to turn the cluster Offline, then delete it. A cluster that was never adopted runs nothing and is deleted at once.

When it releases the cluster, the manager deletes the bootstrap token Secret `kube-system/bootstrap-token-<id>` issued for it (only if its `cluster.kumquat.io/bootstrap-cluster-name` annotation names this cluster). The agent's RBAC has no `create` on `ManagedCluster`, so a deleted cluster cannot register itself again; issue a new token to bring it back.

#### Agent RBAC (Least Privilege)

The agent uses least privilege RBAC, having only permissions for workspace and application projection (namespaces, quotas, limits, workloads, Jobs/CronJobs, PDBs, ConfigMaps for application configs, `get`, `list` and `watch` on Secrets, used through a metadata-only cache to check that they exist, and `get` on `pods/log` for container logs in the console). **Do not grant `cluster-admin` to the agent.** Addon installation permissions can be opted-in via `--set addons.enabled=true`.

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
