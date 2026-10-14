# Kumquat Rollout 与 Kruise Rollout

Application 的 `spec.rolloutStrategy` 描述一次发布。Hub Manager 按 Placement 找到目标集群，把发布计划交给所选 adapter；adapter 在每个目标集群执行 Canary 或 BlueGreen，并将状态汇总回 `Application.status.clustersStatus[].rollout`。

## Canary

Canary 以步骤逐步增加新版本副本。每步的 `replicas` 是新版本期望副本数，可写正整数或 `1%`–`100%` 的整数百分比。百分比本身不带小数；换算出的 Pod 数出现小数时按下文规则取整。`pause` 可配置 `durationSeconds` 或 `manual: true`，两者选一；`durationSeconds: 0` 表示就绪后立即进入下一步。

```yaml
spec:
  rolloutStrategy:
    provider: Kumquat # 或 Kruise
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

### 百分比换算

Kumquat 按每个目标集群的期望副本数独立计算；内置实现和发布前校验均向上取整：`ceil(目标副本数 × 百分比 ÷ 100)`。不足一个 Pod 的结果也会成为 1 个 Pod。

| 目标副本数 | 20% | 33% | 50% | 100% |
|---:|---:|---:|---:|---:|
| 7 | 1.4 → 2 | 2.31 → 3 | 3.5 → 4 | 7 |
| 3 | 0.6 → 1 | 0.99 → 1 | 1.5 → 2 | 3 |
| 1 | 0.2 → 1 | 0.33 → 1 | 0.5 → 1 | 1 |

因此，小规模工作负载的不同百分比步骤可能换算成相同副本数。例如 3 个副本的 `20%` 和 `33%` 都是 1 个候选副本；两个步骤仍按顺序分别执行各自的暂停。Canary 的目标副本数至少为 1；只有 1 个副本时，任何有效百分比都会得到 1 个候选 Pod。整数副本数不能超过目标副本数。每个集群都按换算结果检查步骤顺序：相等有效，递减会在创建或更新发布资源前报错；绝对副本数和百分比混用时同样如此。

### Kumquat 内置执行步骤

内置 Canary 针对 Deployment 管理稳定版本和候选版本：

1. 保持正式 Deployment 运行稳定版本，并创建候选 Deployment，初始副本数为 0。
2. 按当前步骤扩容候选版本，等待目标副本全部更新且可用。
3. 候选版本就绪后，将稳定版本缩容至“目标副本数 − 候选副本数”。候选版本未就绪时，稳定版本不会先缩容。
4. 执行该步骤的定时暂停，或等待手动批准；然后进入下一步。
5. 最后一步就绪后，将候选模板写入正式 Deployment 并恢复目标副本数。正式 Deployment 就绪后删除候选 Deployment，发布成功。内置实现会在最后一步后完成全量切换；建议最后一步明确写 `100%`。

例如目标副本数为 7、步骤为 `20% → 50% → 100%`，候选副本依次为 `2 → 4 → 7`；候选每一步就绪后，稳定 Deployment 依次保留 `5 → 3 → 0` 个副本。在候选扩容且稳定版本尚未缩容的阶段，总 Pod 数暂时会多于目标数：第一步就绪前为 `7 + 2 = 9` 个。

内置 Canary 按副本数推进，不按请求量分配流量。若 Service selector 同时匹配稳定与候选 Pod，请求会到达两组 Pod，实际请求比例不等同于配置的副本百分比。如果候选 Deployment 未达到就绪数，发布停留在当前步骤，稳定版本不继续缩容；Deployment 报告 `ProgressDeadlineExceeded` 后，内置 adapter 将发布标记为失败。

### Kruise Rollout 执行步骤

Kruise adapter 在目标集群创建 `rollouts.kruise.io/v1beta1 Rollout`，引用 Application 工作负载，由该集群的 Kruise Rollout 控制器推进步骤。Canary 可用于 `apps/v1 Deployment`、`apps.kruise.io/v1alpha1 CloneSet`，以及 `apps/v1` 或 `apps.kruise.io/v1beta1 StatefulSet`。

1. Adapter 将 Application 的副本步骤与已配置的暂停写入 Rollout Canary strategy。百分比值原样传给 Kruise；Kruise Rollout 按目标副本数向上取整，例如 7 个副本的 `20%` 为 2 个，3 个副本的 `20%` 为 1 个。Kumquat 在预检阶段也按上表规则校验每个集群的步骤顺序。
2. Kruise 控制器推进当前步骤，并等待工作负载达到该步骤状态。
3. 已配置的 `durationSeconds` 转为 Kruise pause 时长；`durationSeconds: 0` 就绪后自动推进，`manual: true` 由 `control.approvedStep` 放行。`control.paused: true` 会暂停整个 Rollout。
4. Adapter 观察 Rollout 状态并更新 Application 对应集群的发布状态。

## BlueGreen

BlueGreen 先准备完整的新版本，再切换活动 Service。`activeService` 指定活动 Service；`promotionPolicy` 选择 `Automatic` 或 `Manual`。内置实现可选填 `previewService` 和 `scaleDownDelaySeconds`。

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

`activeService` 和可选的 `previewService` 必须是目标集群中已存在、选择该工作负载 Pod，并授权给该 Application 使用的 Service。内置实现校验 Service selector 非空且不是 `ExternalName`。预览 Service 名称须与活动 Service 不同。

### Kumquat 内置执行步骤

1. 保存活动 Service 原有 selector，并确认稳定 Deployment 就绪。
2. 创建候选 Deployment，将其扩至完整目标副本数。此时活动 Service 仍指向稳定版本；集群需要同时容纳稳定和候选两套副本。候选未就绪时不会切换活动 Service，也不会进入手动提升步骤。
3. 若设置 `previewService`，将其 selector 指向候选版本，预览流量由该 Service 到达新版本。
4. `Automatic` 继续切换；`Manual` 暂停，直到设置 `control.approvedStep: 1`。切换前的手动等待不影响活动 Service，仍由稳定版本提供服务。
5. 将活动 Service selector 切换到候选版本。`scaleDownDelaySeconds` 从这次切换开始计时；省略或设为 0 时不额外等待，负数无效。
6. 延迟结束后，将候选模板写入正式 Deployment 并恢复目标副本数。正式 Deployment 就绪后删除候选 Deployment，发布成功。

发布成功后，adapter 删除候选 Deployment。删除发布时，adapter 恢复它接管的 Service selector。候选版本未就绪时不会切换活动 Service；切换后进入 `scaleDownDelaySeconds` 等待期，旧版仍在运行，便于观察新版本承接活动流量后的表现。

### Kruise Rollout 执行步骤

Kruise BlueGreen 可用于 Deployment 和 CloneSet。Adapter 生成一个副本数为 `100%` 的步骤。`trafficRoutings` 将 `activeService` 与 Ingress、Gateway 或自定义网络路由关联；adapter 会把该项的 `service` 设为 `blueGreen.activeService`，并在未配置时将 `gracePeriodSeconds` 设为 3 秒。

1. Kruise Rollout 按唯一的 `100%` 步骤准备新版本，稳定版本继续运行；新版本未就绪时不会进入提升阶段。
2. `Manual` 会生成空 `pause`，等待 `control.approvedStep: 1`。`Automatic` 不生成 pause 字段。Kruise v0.6.2 将 `pause.duration` 为空解释为等待人工确认，因此当前 adapter 生成的 `Automatic` 配置并不能据此确认会自动提升；若要求无人值守提升，需要先验证目标集群控制器对省略 pause 的处理。
3. 提升后，Kruise Rollout 将流量切换到新版本，恢复并清理流量资源，缩减稳定版本并完成发布。Adapter 观察本地 Rollout 状态并汇总到 Application。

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

此例中，`demo-active`、`demo-ingress` 必须存在并授权给该 Application。`Manual` 在 100% 步骤前暂停，设置 `control.approvedStep: 1` 后继续。流量规则和切换行为由 `trafficRoutings` 及目标集群 Kruise Rollout 支持的 BlueGreen 字段决定。

## 暂停与集群顺序

`control.paused: true` 暂停当前集群执行中的 Rollout；取消后继续。Canary 的 `control.approvedStep` 从 1 开始，表示批准推进至该编号为止的手动暂停步骤。BlueGreen 的手动提升使用 `1`。

省略 `clusterOrder` 时，Placement 目标并行发布。设置 `mode: Sequential` 并列出 `clusters` 时，Manager 等当前集群的 Rollout 成功后才推进下一个集群。设置 `mode: Parallel` 时同时协调目标集群。Kruise Rollout CR 和控制器位于各自执行发布的目标集群；Hub 汇总各集群状态。

## 启用 Kruise Rollout

在执行 Kruise 发布的每个集群启用 Addon：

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

通过 `valuesConfigMap` 和 `valuesNamespace` 可传入 Helm values。Kruise 字段可通过 `providerConfig.kruise.patches` 配置；patch 路径位于所选策略分支下，`steps` 和 `paused` 由 adapter 生成。发布前会对所有目标集群执行预检和 server-side dry-run。

Kruise 的字段及路由配置示例见[官方 API 说明](https://openkruise.io/rollouts/user-manuals/api-specifications)、[Canary 指南](https://openkruise.io/rollouts/user-manuals/strategy-multi-batch-update)、[BlueGreen 指南](https://openkruise.io/rollouts/user-manuals/strategy-bluegreen-update)和[安装说明](https://openkruise.io/rollouts/installation)。

相关文档：[Application API](../api.md) · [Kumquat 架构](../architecture.md)
