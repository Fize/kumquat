# Kumquat Engine API Reference

[中文文档](../zh/api.md)

## CRD Overview

Kumquat Engine defines three core Custom Resource Definitions (CRDs):

| CRD | API Group | Description |
|-----|-----------|-------------|
| Application | apps.kumquat.io/v1alpha1 | Defines workload templates and multi-cluster scheduling inputs |
| ManagedCluster | storage.kumquat.io/v1alpha1 | Represents a managed member cluster |
| Workspace | workspace.kumquat.io/v1alpha1 | Namespace provisioning + quota/limits across clusters |

---

## Application

### Spec Fields

| Field | Type | Notes |
|------|------|------|
| `spec.workload` | object | Required. GVK of the workload (supports `Deployment`, `StatefulSet`, `DaemonSet`, `ReplicaSet`, `Job`, `CronJob`) |
| `spec.template` | RawExtension | Required. Pod template content placed into the target workload at `spec.template` (CronJob uses `spec.jobTemplate.spec.template`) |
| `spec.replicas` | *int32 | Optional. Desired total replica count across clusters |
| `spec.selector` | LabelSelector | Optional. Used for workloads that require `spec.selector` |
| `spec.schedule` | string | Optional. CronJob schedule expression |
| `spec.suspend` | *bool | Optional. Whether execution is suspended |
| `spec.jobAttributes` | *JobAttributes | Optional. Job/CronJob dedicated configurations (completions, parallelism, backoffLimit, etc.) |
| `spec.clusterAffinity` | *NodeAffinity | Optional. Scheduling input matching ManagedCluster labels |
| `spec.clusterTolerations` | []Toleration | Optional. Scheduling input matching ManagedCluster taints |
| `spec.overrides` | []PolicyOverride | Optional. Overrides for selected clusters (image, env, resources, command, args) |
| `spec.resiliency` | *ResiliencyPolicy | Optional. Creates/updates a PodDisruptionBudget (minAvailable/maxUnavailable) |
| `spec.rolloutStrategy` | *RolloutStrategy | Optional. Multi-cluster progressive rollout strategy (Canary, BlueGreen, ABTest) |

### RolloutStrategy Structure

| Field | Type | Description |
|-------|------|-------------|
| `type` | RolloutType | Rollout type (`Canary`, `BlueGreen`, `ABTest`) |
| `canary` | *CanaryStrategy | Progressive canary steps and replica distributions |
| `blueGreen` | *BlueGreenStrategy | Blue-green active/preview services and promotion settings |
| `abTest` | *ABTestStrategy | A/B test baseline and candidate cluster routing |
| `clusterOrder` | *ClusterOrder | Cluster release sequence (`Sequential` or `Parallel`) |
| `paused` | bool | Whether the rollout is paused |
| `rollback` | bool | Whether to roll back to the previous version |

### Example (Deployment)

```yaml
apiVersion: apps.kumquat.io/v1alpha1
kind: Application
metadata:
  name: example-app
  namespace: default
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
  clusterTolerations:
  - key: "dedicated"
    operator: "Equal"
    value: "gpu"
    effect: "NoSchedule"
  template:
    metadata:
      labels:
        app: example
    spec:
      containers:
      - name: app
        image: nginx:1.25
```

### Status Fields

| Field | Type | Description |
|------|------|-------------|
| `status.schedulingPhase` | string | `Pending` / `Scheduling` / `Scheduled` / `Descheduling` / `Failed` |
| `status.healthPhase` | string | `Healthy` / `Progressing` / `Degraded` / `Unknown` |
| `status.globalReplicas` | int32 | Total desired replicas |
| `status.globalReadyReplicas` | int32 | Total ready replicas across clusters |
| `status.placement.topology` | []object | Per-cluster replica allocation (`name`, `replicas`) |
| `status.clustersStatus` | []object | Per-cluster observed status (`phase`, `replicas`, `readyReplicas`, `availableReplicas`, `rollout`) |
| `status.conditions` | []Condition | Controller reconciliation conditions |

---

## ManagedCluster

ManagedCluster defines a member cluster and connection configuration.

### Example

```yaml
apiVersion: storage.kumquat.io/v1alpha1
kind: ManagedCluster
metadata:
  name: cluster-a
  labels:
    env: production
    topology.kubernetes.io/zone: us-east-1a
spec:
  connectionMode: Hub  # Hub | Edge
  apiServer: https://prod-east.example.com:6443  # Or in-cluster:// for local Hub cluster
  secretRef:
    name: cluster-a-credentials
  taints:
  - key: dedicated
    value: gpu
    effect: NoSchedule
  addons:
  - name: metrics-server
    enabled: true
status:
  state: Ready  # Pending | Ready | Offline | Rejected
  kubernetesVersion: "v1.28.4"
  agentVersion: "latest"
  apiServerURL: "https://prod-east.example.com:6443"
  lastKeepAliveTime: "2024-01-15T10:30:00Z"
  conditions:
  - type: Ready
    status: "True"
    lastTransitionTime: "2024-01-15T08:00:00Z"
```

### Spec Fields

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `connectionMode` | string | No | Connection mode: `Hub` or `Edge` (default `Hub`) |
| `apiServer` | string | No | Kubernetes API Server URL. Set to `in-cluster://` when connecting to Hub itself |
| `secretRef` | *LocalObjectReference | Conditional | Secret reference. Required in Hub mode unless `apiServer == 'in-cluster://'` |
| `taints` | []Taint | No | Cluster taints |
| `addons` | []ClusterAddon | No | Addon components configuration |

---

## Workspace

Workspace provisions a namespace across selected clusters with optional quota/limits.

### Example

```yaml
apiVersion: workspace.kumquat.io/v1alpha1
kind: Workspace
metadata:
  name: team-backend
spec:
  # If omitted, defaults to metadata.name
  name: backend-ns
  clusterSelector:
    matchLabels:
      env: production
  resourceConstraints:
    quota:
      hard:
        requests.cpu: "100"
        requests.memory: "200Gi"
        limits.cpu: "200"
        limits.memory: "400Gi"
        pods: "1000"
    limitRange:
      limits:
      - type: Container
        default:
          cpu: "500m"
          memory: "512Mi"
        defaultRequest:
          cpu: "100m"
          memory: "128Mi"
status:
  appliedClusters:
  - cluster-a
  - cluster-b
  failedClusters: []
  conditions:
  - type: Ready
    status: "True"
```

### Status Fields

| Field | Type | Description |
|-------|------|-------------|
| `appliedClusters` | []string | Successfully synchronized cluster names |
| `failedClusters` | []ClusterError | Clusters where provisioning failed (`name`, `message`, `lastTransitionTime`) |
| `conditions` | []Condition | Overall workspace synchronization conditions |

---

## Northbound REST API System

Beyond Kubernetes CRDs, Kumquat provides a northbound HTTP REST API through the `apiserver` component:

- **Authentication & Users**: `/api/v1/auth/login`, `/api/v1/auth/me`, `/api/v1/users`, `/api/v1/roles`
- **Tenant Hierarchy**: `/api/v1/modules` (Hierarchical module tree), `/api/v1/projects`
- **Multi-Cluster Resources**: `/api/v1/workspaces`, `/api/v1/applications`, `/api/v1/clusters`
- **Operations & Idempotency**: `/api/v1/operations` (list, filter by `resourceId`), `/api/v1/operations/{id}` (Track async operations with `Idempotency-Key` headers)

Conventions:

- **Identifiers**: every ID in requests and responses is a prefixed public string (`user_…`, `role_…`, `module_…`, `project_…`, `workspace_…`, `application_…`, `cluster_…`, `op_…`). Numeric database IDs are never exposed.
- **Field names**: all JSON fields are camelCase (`roleId`, `moduleId`, `parentId`, `createdAt`).
- **Authorization**: every route is checked against the caller's role permission table (`resource × action`, `*` wildcard, deny wins); the only role-name check is adopting existing Kubernetes objects, which stays admin-only. Non-admin callers are further confined to their module subtree: modules, projects, users, workspaces, applications and operations outside it return 403/404. Clusters are shared infrastructure and are not module-scoped.
- **Cluster onboarding**: a cluster's `source` records how it joined, which decides who owns its lifecycle:
  - `api` (Hub mode): an administrator posts a name, kubeconfig and labels to `POST /clusters`, and Engine dials the cluster. The API first verifies the kubeconfig against the cluster, then stores the credentials only in the Secret `hub-creds-<name>` in Engine's namespace; they are never persisted in the database or returned. `PUT /clusters/{id}` replaces labels and taints or rotates credentials. No agent runs in these clusters; the Engine manager runs one heartbeat goroutine per such cluster that aggregates nodes, resources and version from the cluster's informer cache, so they carry the same status fields as agent clusters.

  The credential's identity in the member cluster needs the permissions Engine uses to deliver workloads. At registration the API checks at least that it can list namespaces, nodes and pods in all namespaces (Engine derives cluster capacity from them). For example:

  ```bash
  kubectl -n kube-system create serviceaccount kumquat-engine
  kubectl create clusterrolebinding kumquat-engine --clusterrole=cluster-admin --serviceaccount=kube-system:kumquat-engine
  kubectl -n kube-system create token kumquat-engine --duration=8760h   # use as user.token in the kubeconfig
  ```
  - `agent` (Edge mode): the member cluster's agent registers itself and dials Engine. The API discovers it as `discovered` (awaiting adoption); it is usable only after an administrator adopts it with `POST /clusters/{id}/adopt`. Until then the cluster stays Pending in Engine: the agent sends no heartbeat, the manager evaluates none, and neither the scheduler nor workspaces use it. Adoption is recorded in Engine as `ManagedCluster.spec.adopted`, and the API follows Engine.
  - `engine`: clusters declared directly in Engine, such as the Engine host cluster (`apiServer: in-cluster://`). Hub-mode ones are managed from creation like `api` clusters; an Edge cluster declared this way needs adoption like an agent cluster.
  - Hub-mode clusters are connected by Engine with credentials an administrator supplied, so they are managed from creation; adopting one returns 409. The scheduler places only onto Ready clusters: adopted, with a fresh heartbeat.
  - **Labels and taints** of every cluster are set with `PUT /clusters/{id}` (`labels`, `taints`, each a full replacement). Workspaces select clusters by label; applications land on a tainted cluster only when their `clusterTolerations` tolerate the taint. A kubeconfig is accepted only for `api` clusters. For `agent`/`engine` clusters the operation is `configure`; the reserved labels Kumquat sets itself (`kumquat.io/registration-source`, `app.kubernetes.io/managed-by`) cannot be set and are kept.
  - **Deletion** (`DELETE /clusters/{id}`) depends on how the cluster runs:
    - Edge (agent) clusters: only once the agent is stopped. While the cluster is Ready the API returns 409; stop the agent and wait until its heartbeat times out (Offline), or delete a cluster that was never adopted. Engine then revokes the cluster's bootstrap token, so the agent cannot register it again.
    - Hub clusters registered here: only once no application is placed on it; otherwise 409 lists the applications. Engine then removes the namespaces workspaces created on the cluster, and the cluster goes with its stored credentials.
    - The Engine host cluster and other Hub clusters declared in Engine cannot be deleted through the API (409).

    Engine holds every `ManagedCluster` with the finalizer `storage.kumquat.io/cluster-protection` and re-checks these conditions itself, whoever deletes it. Until it releases the cluster, the record stays with state `deleting` and `observed.cluster.deletionBlocked` says what it waits for. Records of clusters removed from Engine are archived automatically.

For full REST API schema, see the OpenAPI contract:
- [`apiserver/openapi/openapi.yaml`](../../apiserver/openapi/openapi.yaml)

---

## Common Patterns

### Multi-region / multi-zone spread

Kumquat Engine distributes replicas using the `Spread` scheduler strategy by default. You can control the strategy per application via the annotation:
`apps.kumquat.io/scheduler-strategy: Spread` (or `SingleCluster`).

See: [Topology Spread Guide](topology_spread.md)

---

## Related Documentation

- [Architecture Overview](architecture.md)
- [Scheduler Design](scheduler.md)
- [Topology Spread Guide](topology_spread.md)
- [Edge Cluster Management](edge.md)
