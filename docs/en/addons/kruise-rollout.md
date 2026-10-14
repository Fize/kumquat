# Kumquat Rollout and Kruise Rollout

An Application's `spec.rolloutStrategy` describes a release. The Hub Manager selects targets from Placement and sends the plan to the selected adapter. The adapter runs Canary or BlueGreen in each target cluster and reports status to `Application.status.clustersStatus[].rollout`.

## Canary

Canary increases the new-version replica count in steps. Each step's `replicas` is the desired count for the new version and can be a positive integer or an integer percentage from `1%` to `100%`. The percentage itself is an integer; if the resulting Pod count is fractional, it is rounded as described below. A `pause` can specify `durationSeconds` or `manual: true`, but not both. `durationSeconds: 0` advances immediately after the step is ready.

```yaml
spec:
  rolloutStrategy:
    provider: Kumquat # or Kruise
    type: Canary
    canary:
      steps:
        - replicas: 20%
          pause:
            durationSeconds: 60
        - replicas: 50%
          pause:
            manual: true
        - replicas: 100%
```

### Percentage calculation

Kumquat calculates percentages independently for each target cluster using that cluster's desired replica count. Both the built-in implementation and preflight round up: `ceil(desired replicas × percentage ÷ 100)`. A result below one Pod becomes one Pod.

| Desired replicas | 20% | 33% | 50% | 100% |
|---:|---:|---:|---:|---:|
| 7 | 1.4 → 2 | 2.31 → 3 | 3.5 → 4 | 7 |
| 3 | 0.6 → 1 | 0.99 → 1 | 1.5 → 2 | 3 |
| 1 | 0.2 → 1 | 0.33 → 1 | 0.5 → 1 | 1 |

As a result, different percentages can resolve to the same replica count for a small workload. With 3 replicas, both `20%` and `33%` resolve to one candidate replica; both steps still run in order and observe their configured pauses. Canary requires at least one desired replica; with one desired replica, every valid percentage resolves to one candidate Pod. An absolute replica value cannot exceed the target count. Each cluster checks the resolved step order before creating or updating rollout resources: equal values are valid, while a decrease fails preflight. The same check applies when absolute counts and percentages are mixed.

### Built-in Kumquat steps

The built-in Canary implementation manages a stable Deployment and a candidate Deployment:

1. Keep the canonical Deployment on the stable version and create a candidate Deployment with zero replicas.
2. Scale up the candidate to the current step and wait until all target replicas are updated and available.
3. After the candidate is ready, scale the stable version to `desired replicas − candidate replicas`. The stable version is not scaled down while the candidate is unready.
4. Apply the step's timed pause or wait for manual approval, then proceed to the next step.
5. After the final step is ready, copy the candidate template to the canonical Deployment and restore the desired replica count. Once it is ready, delete the candidate Deployment and report success. The built-in implementation completes the full switch after the last step, so set the last step explicitly to `100%`.

For example, with 7 desired replicas and steps `20% → 50% → 100%`, the candidate counts are `2 → 4 → 7`; after each candidate step is ready, the stable Deployment retains `5 → 3 → 0` replicas. While the candidate is scaling and the stable version has not yet scaled down, total Pods temporarily exceed the target; before the first step is ready, there are `7 + 2 = 9` Pods.

Built-in Canary progresses by replica count and does not split traffic by request volume. If a Service selector matches both stable and candidate Pods, requests reach both groups; the actual request share is not the configured replica percentage. If the candidate Deployment does not reach its ready count, the rollout stays on that step and the stable version is not scaled down further. If the Deployment reports `ProgressDeadlineExceeded`, the built-in adapter marks the rollout failed.

### Kruise Rollout steps

The Kruise adapter creates a `rollouts.kruise.io/v1beta1 Rollout` in the target cluster, referencing the Application workload. The Kruise Rollout controller advances the steps in that cluster. Canary can target `apps/v1 Deployment`, `apps.kruise.io/v1alpha1 CloneSet`, and `StatefulSet` using `apps/v1` or `apps.kruise.io/v1beta1`.

1. The adapter copies the Application replica steps and configured pauses into the Rollout Canary strategy. Percentage values are passed through unchanged; Kruise Rollout rounds up against the desired replica count, so `20%` of 7 replicas is 2 and `20%` of 3 replicas is 1. Kumquat preflight uses the same calculation to validate step order for each cluster.
2. The Kruise controller advances the current step and waits for the workload to reach that step's state.
3. A configured `durationSeconds` becomes the Kruise pause duration; `durationSeconds: 0` advances automatically when ready, while `manual: true` waits for `control.approvedStep`. `control.paused: true` pauses the whole Rollout.
4. The adapter observes the Rollout and updates the matching cluster status on the Application.

## BlueGreen

BlueGreen prepares the complete new version and then switches the active Service. `activeService` names that Service; `promotionPolicy` is `Automatic` or `Manual`. The built-in implementation also accepts `previewService` and `scaleDownDelaySeconds`.

```yaml
spec:
  rolloutStrategy:
    provider: Kumquat
    type: BlueGreen
    blueGreen:
      activeService: demo-active
      previewService: demo-preview
      promotionPolicy: Manual
      scaleDownDelaySeconds: 30
```

`activeService` and an optional `previewService` must already exist in the target cluster, select Pods from the Application workload, and be authorized for that Application. The built-in implementation checks that each Service has a non-empty selector and is not `ExternalName`. The preview Service name must differ from the active Service name.

### Built-in Kumquat steps

1. Save the active Service's original selector and confirm that the stable Deployment is ready.
2. Create a candidate Deployment, scale it to the full desired count, and wait until it is ready. The active Service continues to select the stable version; the cluster temporarily needs capacity for both versions. If the candidate is not ready, the active Service is not switched and manual promotion is not reached.
3. If `previewService` is set, point its selector to the candidate version so preview requests reach the new version.
4. `Automatic` proceeds to the switch. `Manual` pauses until `control.approvedStep: 1` is set. While manual promotion is pending, the active Service continues serving the stable version.
5. Change the active Service selector to the candidate version. `scaleDownDelaySeconds` starts at this switch; omitted or zero means no additional wait, and a negative value is invalid.
6. After the delay, copy the candidate template to the canonical Deployment and restore the desired count. Once the canonical Deployment is ready, delete the candidate Deployment and report success.

After success, the adapter removes the candidate Deployment. When the rollout is deleted, it restores the Service selector it took over. The active Service is not switched until the candidate is ready. After the switch, the old version remains running during `scaleDownDelaySeconds`, allowing observation of the new version while it receives active traffic.

### Kruise Rollout steps

Kruise BlueGreen can target a Deployment or CloneSet. The adapter creates one step with `100%` replicas. `trafficRoutings` connects the active Service to an Ingress, Gateway, or custom network route. The adapter sets that entry's `service` to `blueGreen.activeService` and defaults `gracePeriodSeconds` to 3 seconds.

1. Kruise Rollout prepares the new version through its single `100%` step while the stable version continues running. It reaches promotion after the new version is ready.
2. `Manual` generates an empty `pause` and waits for `control.approvedStep: 1`. `Automatic` generates no pause field. Kruise v0.6.2 treats an empty `pause.duration` as manual confirmation, so the current adapter output does not establish that `Automatic` will promote without approval; verify how the target controller handles an omitted pause before relying on unattended promotion.
3. After promotion, Kruise Rollout routes traffic to the new version, restores and cleans up routing resources, scales down the stable version, and completes the release. The adapter observes the local Rollout and aggregates its status to the Application.

```yaml
spec:
  rolloutStrategy:
    provider: Kruise
    type: BlueGreen
    blueGreen:
      activeService: demo-active
      promotionPolicy: Manual
    providerConfig:
      kruise:
        patches:
          - op: add
            path: /spec/strategy/blueGreen/trafficRoutings
            value:
              - ingress:
                  name: demo-ingress
```

In this example, `demo-active` and `demo-ingress` must exist and be authorized for the Application. `Manual` pauses before the 100% step; set `control.approvedStep: 1` to continue. Routing rules and traffic progression are determined by `trafficRoutings` and the BlueGreen fields supported by the target Kruise Rollout version.

## Pauses and cluster order

`control.paused: true` pauses the Rollout running in each target cluster; clearing it resumes execution. Canary's `control.approvedStep` is 1-based and approves manual pauses through the specified step. Manual BlueGreen promotion uses `1`.

When `clusterOrder` is omitted, Placement targets roll out in parallel. With `mode: Sequential`, list clusters in `clusters`; the Manager waits for each cluster's Rollout to succeed before advancing to the next. With `mode: Parallel`, it coordinates the targets concurrently. Each Kruise Rollout resource and controller runs in its target cluster, while the Hub aggregates cluster status.

## Enable Kruise Rollout

Enable the Addon in each cluster that executes a Kruise rollout:

```yaml
apiVersion: storage.kumquat.io/v1alpha1
kind: ManagedCluster
metadata:
  name: edge-cluster-1
spec:
  connectionMode: Edge
  addons:
    - name: kruise-rollout
      enabled: true
      config:
        chartVersion: "0.6.2"
```

Use `valuesConfigMap` and `valuesNamespace` to provide Helm values. Kruise fields can be configured through `providerConfig.kruise.patches`; patch paths stay within the selected strategy branch, and the adapter generates `steps` and `paused`. Before writing, the adapter preflights all target clusters and runs a server-side dry run.

For Kruise fields and routing examples, see the official [API specifications](https://openkruise.io/rollouts/user-manuals/api-specifications), [Canary guide](https://openkruise.io/rollouts/user-manuals/strategy-multi-batch-update), [BlueGreen guide](https://openkruise.io/rollouts/user-manuals/strategy-bluegreen-update), and [installation guide](https://openkruise.io/rollouts/installation).

Related: [Application API](../api.md) · [Kumquat architecture](../architecture.md)
