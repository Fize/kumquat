# Kumquat Documentation

[中文](../zh/index.md)

Welcome to the Kumquat multi-cluster application management platform documentation.

## Documentation Index

| Document | Description | Audience |
|----------|-------------|----------|
| [Architecture](architecture.md) | Responsibility boundaries across user entry points, API, Engine, and member clusters | Developers, Architects |
| [Scheduler Design](scheduler.md) | Multi-cluster scheduling framework, plugin mechanism | Developers |
| [Addon Design](addon.md) | Addon mechanism and custom Addon development | Developers, Architects |
| [mcs-lighthouse](addons/mcs-lighthouse.md) | Cross-cluster service discovery and Submariner configuration | Operators, Developers |
| [kruise-rollout](addons/kruise-rollout.md) | Rollout adapters, Kruise configuration, and usage | Developers, Operators |
| [VictoriaMetrics](addons/victoriametrics.md) | Hub storage and member-cluster metrics collection | Operators, Developers |
| [Topology Spread](topology_spread.md) | Cross-region workload distribution plugin | Developers, Operators |
| [Edge Cluster](edge.md) | Tunnel connection, Bootstrap Token, Agent deployment | Operators, Developers |
| [API Reference](api.md) | CRD specifications, field descriptions, examples | All Users |

## Quick Navigation

### Getting Started

If you're new to Kumquat, we recommend reading in this order:

1. **[Architecture](architecture.md)** - Understand Kumquat's design philosophy and components
2. **[API Reference](api.md)** - Learn how to define Application and ManagedCluster
3. **[Edge Cluster](edge.md)** - Understand how to onboard edge clusters (if needed)

### Deep Dive

For a deeper understanding of Kumquat's key mechanisms:

1. **[Scheduler Design](scheduler.md)** - Understand the core multi-cluster scheduling algorithms
2. **[Addon Design](addon.md)** - Learn the Addon mechanism and custom Addon development
3. **[Topology Spread](topology_spread.md)** - Learn cross-region high availability deployment

### Common Scenarios

| Scenario | Recommended Document |
|----------|---------------------|
| Deploy first cross-cluster application | [API Reference - Application](api.md#application) |
| Register a new member cluster | [API Reference - ManagedCluster](api.md#managedcluster) |
| Manage resources from the command line | [kumctl](../../kumctl/README_en.md) |
| Onboard edge cluster behind NAT | [Edge Cluster](edge.md) |
| Configure cross-region HA | [Topology Spread](topology_spread.md) |
| Understand scheduling decisions | [Scheduler Design](scheduler.md) |
| Integrate Submariner | [mcs-lighthouse](addons/mcs-lighthouse.md) |
| Configure progressive delivery | [kruise-rollout](addons/kruise-rollout.md) |
| Configure multi-cluster monitoring | [VictoriaMetrics](addons/victoriametrics.md) |
| Develop custom Addon | [Addon Extension - Development](addon.md#developing-custom-addons) |

## Project Links

- [GitHub Repository](https://github.com/fize/kumquat)
- [Issue Tracker](https://github.com/fize/kumquat/issues)

## Contributing to Documentation

Found an error or want to add content? PRs are welcome! Documentation is written in Markdown format and located in the `docs/` directory.
