# Addon Extension Design

[中文](../zh/addon.md)

## Overview

Kumquat Engine uses an **Addon (plugin) mechanism** to implement functional extensions, allowing third-party components to be seamlessly integrated into the multi-cluster management platform. This document introduces the core architecture, implementation principles, and usage of Addons.

## Architecture Overview

![Addon Architecture](../images/addon_architecture.drawio.png)

## Core Concepts

### 1. Addon Interface Definition

Addon is the standard interface for extending Kumquat Engine functionality. Each Addon needs to implement the following methods:

```go
type Addon interface {
    // Name returns the unique identifier of the Addon
    Name() string
    
    // ManagerController returns the Manager-side controller implementation
    // Returns nil if the Addon only runs on the Agent side
    ManagerController(mgr ctrl.Manager) (AddonController, error)
    
    // AgentController returns the Agent-side controller implementation
    // Returns nil if the Addon only runs on the Manager side
    AgentController(mgr ctrl.Manager) (AddonController, error)
    
    // Manifests returns the generic CRDs or resources required by the Addon
    Manifests() []runtime.Object
}
```

### 2. AddonController Interface

AddonController defines the reconciliation logic for Addons:

```go
type AddonController interface {
    // Reconcile handles the lifecycle of the Addon
    // Including installation, upgrade, configuration updates, uninstallation, etc.
    Reconcile(ctx context.Context, config AddonConfig) error
}

type AddonConfig struct {
    ClusterName string            // Target cluster name
    Config      map[string]string // Addon configuration
    Client      client.Client     // Kubernetes client
}
```

### 3. Dual-Side Controller Pattern

Kumquat Engine adopts a **dual-side controller pattern**, separating Addon deployment into Manager-side and Agent-side:

| Side | Responsibility | Use Cases |
|------|----------------|-----------|
| **Manager Side** | Deploy core components in Hub cluster | Broker, control plane, configuration management |
| **Agent Side** | Deploy workloads in member clusters | Operator, data plane, local agents |

Runtime behavior:
- Manager-side and Agent-side components are deployed and upgraded separately
- In Hub mode, Manager accesses member clusters directly
- In Edge mode, Agent connects to Manager through a reverse tunnel

## Global Registration Mechanism

### 1. Registry Implementation

Kumquat Engine uses a global registry to manage all Addons:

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

### 2. Automatic Registration

Uses Go's `init()` function for automatic registration:

```go
// internal/addon/mcs/mcs.go
func init() {
    addon.Register(&MCSAddon{})  // Automatically registered at program startup
}
```

### 3. Controller Initialization

When the Manager starts, AddonReconciler automatically initializes all registered Addons:

```go
func (r *AddonReconciler) SetupWithManager(mgr ctrl.Manager) error {
    r.Controllers = make(map[string]addon.AddonController)
    
    // Iterate through all registered Addons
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

## Configuration Passing Mechanism

### Configuration Flow

```
1. User enables Addon in ManagedCluster.Spec.Addons:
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

2. Manager-side AddonReconciler watches changes:
   ├─ Calls ManagerController.Reconcile()
   ├─ Deploys core components (Broker)
   ├─ Retrieves connection info (token, ca)
   └─ Updates ManagedCluster.Spec.Addons[].Config:
       {
           "brokerURL": "https://manager-api:6443",
           "brokerToken": "eyJhbG...",
           "brokerCA": "LS0tLS...",
           "brokerNamespace": "submariner-k8s-broker"
       }

3. Agent-side syncs configuration via WebSocket tunnel:
   ├─ Watches ManagedCluster updates
   ├─ Reads latest Config
   └─ Calls AgentController.Reconcile()
       └─ Deploys workload components (Operator)
```

### Configuration Write-Back Example

```go
// Manager-side writes Broker connection info back to CRD
func (c *ManagerController) Reconcile(ctx context.Context, config addon.AddonConfig) error {
    // 1. Deploy Broker
    if err := c.ensureBroker(ctx, config); err != nil {
        return err
    }
    
    // 2. Get Broker connection info
    brokerInfo, err := c.getBrokerInfo(ctx, config.Config)
    if err != nil {
        return err
    }
    
    // 3. Update ManagedCluster.Spec.Addons[].Config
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

## Implementation Mechanisms

| Mechanism | Behavior |
|-----------|----------|
| **Global Registry** | Addons register in the global registry through `init()` |
| **Dual-Side Controller** | Manager installs Hub components, while Agent installs member-cluster components |
| **Configuration Write-Back** | Manager writes connection data to the CRD, and Agent reads configuration from the CRD |
| **Helm Integration** | Helm installs, upgrades, and uninstalls components |
| **Change Detection** | A `lastConfig` cache and key comparison detect configuration changes |
| **Custom Values** | Helm values are read from a ConfigMap or Secret |
| **Repeated Reconciliation** | `InstallOrUpgrade` handles repeated reconciliation requests |

## Usage Conventions

### 1. Addon Naming Convention

- Use lowercase letters and hyphens
- Format: `<function>-<type>`
- Examples: `mcs-lighthouse`, `istio-mesh`, `monitoring-prometheus`

### 2. Configuration Management

- Store sensitive information in Secrets
- Use ConfigMaps for non-sensitive configuration
- Support environment variables to override defaults

### 3. Error Handling

- Distinguish between temporary and permanent errors
- Return error for temporary errors to trigger retry
- Update status and stop retry for permanent errors

### 4. Version Compatibility

- Record supported version ranges in Addon
- Provide version upgrade paths
- Support downgrade and rollback

## Built-in Addon List

| Addon Name | Function | Manager Side | Agent Side |
|-----------|----------|--------------|-----------|
| [**mcs-lighthouse**](addons/mcs-lighthouse.md) | Cross-cluster service discovery | Broker | Submariner Operator |
| [**kruise-rollout**](addons/kruise-rollout.md) | Cross-cluster progressive rollout | Status coordination | kruise-rollout installation |
| [**victoriametrics**](addons/victoriametrics.md) | Multi-cluster monitoring | VictoriaMetrics Single | vmagent |

## Developing Custom Addons

### 1. Implement Addon Interface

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
        // CRD definitions
    }
}
```

### 2. Implement Controller

```go
type MyManagerController struct {
    client client.Client
}

func (c *MyManagerController) Reconcile(ctx context.Context, config addon.AddonConfig) error {
    // Implement reconciliation logic
    // 1. Check if already installed
    // 2. Deploy components
    // 3. Update configuration
    return nil
}
```

### 3. Register Addon

Import Addon package in `main.go`:

```go
import (
    _ "github.com/fize/kumquat/engine/internal/addon/mcs"
    _ "github.com/your-org/kumquat-addons/my-addon"  // Third-party Addon
)
```

## Troubleshooting

### 1. Addon Not Taking Effect

**Symptom**: No response after enabling Addon

**Troubleshooting Steps**:
```bash
# 1. Check ManagedCluster status
kubectl get managedcluster <name> -o yaml

# 2. View Manager logs
kubectl logs -n kumquat-system deployment/engine-manager

# 3. Check if Addon is registered
# Search for "Addon registered" in Manager logs
```

### 2. Helm Installation Failed

**Symptom**: Addon reports "failed to install via Helm"

**Troubleshooting Steps**:
```bash
# 1. Check if Helm Chart exists
helm search repo submariner

# 2. Test Helm installation manually
helm install test-submariner submariner-operator \
  --namespace submariner-operator \
  --set broker.server=<broker-url>

# 3. Check cluster resources
kubectl get all -n submariner-k8s-broker
```

### 3. Configuration Not Synced

**Symptom**: Agent-side didn't receive updated configuration

**Troubleshooting Steps**:
```bash
# 1. Check WebSocket connection
kubectl logs -n kumquat-system deployment/engine-agent | grep "WebSocket"

# 2. View ManagedCluster configuration
kubectl get managedcluster <name> -o jsonpath='{.spec.addons}'

# 3. Check Agent logs
kubectl logs -n kumquat-system deployment/engine-agent
```

## Related Documentation

- [Architecture Design](architecture.md) - Kumquat Engine overall architecture
- [Edge Cluster Management](edge.md) - WebSocket tunnel implementation
- [API Reference](api.md) - ManagedCluster CRD specification
