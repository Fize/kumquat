# Topology Spread Guide

[中文文档](../zh/topology_spread.md)

## Overview

In a multi-cluster setup, spreading replicas across clusters reduces blast radius: a single cluster outage only impacts a portion of replicas.

Kumquat Engine supports replica spreading at the **cluster** level via:

- **Scheduling strategy `Spread`**: distribute replicas across multiple clusters using score weights.
- (Optional) **`TopologySpread` score plugin**: bias scores so that topology domains with fewer replicas are preferred.

## What Kumquat Engine Does (and Does Not) Do

- Kumquat Engine **does not** support `spec.schedule.scheduleType` or `spec.schedule.topologySpreadConstraints` style fields.
- Spreading is implemented by the scheduler and configured via **Application annotations** (strategy/constraints) plus **scheduler score plugins**.
- `TopologySpread` is a **score plugin** (best-effort). It does not implement `maxSkew` / `whenUnsatisfiable` semantics.

## Prerequisites

1. Label clusters with a topology key (for example zone or region):

```yaml
apiVersion: storage.kumquat.io/v1alpha1
kind: ManagedCluster
metadata:
  name: us-east-1a
  labels:
    topology.kubernetes.io/zone: us-east-1a
---
apiVersion: storage.kumquat.io/v1alpha1
kind: ManagedCluster
metadata:
  name: us-east-1b
  labels:
    topology.kubernetes.io/zone: us-east-1b
```

2. Set the total replica count on the Application (`spec.replicas`).

## Application-Level Scheduling Strategy Control

- The scheduler uses the `Spread` strategy by default to distribute replicas across available clusters.
- You can explicitly control the scheduling strategy for a specific Application using the `apps.kumquat.io/scheduler-strategy` annotation (`Spread` or `SingleCluster`):

```yaml
apiVersion: apps.kumquat.io/v1alpha1
kind: Application
metadata:
  name: my-app
  annotations:
    apps.kumquat.io/scheduler-strategy: SingleCluster  # or Spread
spec:
  replicas: 6
  # ...
```

## Current Limitations

- The `TopologySpread` score plugin is internal scheduler configuration. Enabling or changing it requires custom manager configuration.

## How Topology Spread Scoring Works

If the scheduler enables the `TopologySpread` score plugin, it will:

- Read a topology label value from each cluster (by a configured `topologyKey`, default `topology.kubernetes.io/zone`).
- Track the current planned replica distribution per topology value.
- Prefer clusters in topology domains with **fewer** replicas.

Note: the default manager configuration may not enable this plugin. Currently the Helm chart does not expose scheduler plugin configuration; enabling/changing it requires a custom manager configuration/build.

## Related Documentation

- [Scheduler Design](scheduler.md)
- [API Reference](api.md)
