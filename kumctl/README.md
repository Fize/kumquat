# Kumctl

[English](README_en.md)

`kumctl` 是 Kumquat 面向终端用户与 Agent 的命令行入口工具。`kumctl` 仅通过北向 HTTP API 与 Kumquat API Gateway 通信，**不直接读取 Kubernetes kubeconfig，也不依赖 Engine 或 client-go**。

命令结构遵循类 `kubectl` 规范：`kumctl <verb> <resource> [name] [subresource] [flags]`。

```bash
export KUMQUAT_API_URL=http://127.0.0.1:8080
kumctl get applications
```

---

## 认证与上下文 (Authentication & Config)

`kumctl` 支持多上下文 (Context) 配置管理（默认保存在 `~/.config/kumquat/config.json` 或 `$KUMQUAT_CONFIG`）：

```bash
# 登录并保存 Token 到当前 Context
kumctl login --username alice --password secret --server http://127.0.0.1:8080

# 查看配置
kumctl config view

# 管理上下文
kumctl config set-context dev --server http://127.0.0.1:8080 --token <token>
kumctl config use-context dev
kumctl config delete-context dev
```

---

## 资源命令 (Commands)

资源名称支持单数、复数及常用缩写别名：
- `modules` (`mod`, `module`)
- `projects` (`proj`, `project`)
- `workspaces` (`ws`, `workspace`)
- `applications` (`app`, `application`)
- `clusters` (`cl`, `cluster`)
- `operations` (`op`, `operation`)
- `roles` (`role`), `users` (`user`), `addons` (`cluster-addons`)

### 1. 查询 (get)
统一使用 `get` 命令（同时支持 `list` 别名兼容）：

```bash
# 列表查询
kumctl get modules
kumctl get applications

# 单个资源查询
kumctl get module mod_123

# 自然路径子资源查询
kumctl get module mod_root children       # 查询模块子树
kumctl get role 1 permissions             # 查询角色权限列表
kumctl get cluster kube-hub addons        # 查询集群插件状态
kumctl get operation op_123               # 查询异步操作状态
kumctl get app application_123 revisions  # 查询应用（或工作空间）的期望状态版本历史

# 过滤与分页
kumctl get projects --module mod_root --page 1 --size 50
kumctl get operations --state failed --kind application --action scale
```

工作空间、应用、集群的表格都有统一的 `STATUS` 列（和 Web 一致，由 API 计算）：例如 Agent 自注册但还没纳管的集群是 `AwaitingAdoption`，不会显示为就绪；`REASON` 列给出原因，完整说明在 `-o json` 的 `status.message` 里。

### 2. 创建与更新 (create / update)
```bash
# 创建资源
kumctl create modules -f module.json
kumctl create -f application.json

# 更新资源
kumctl update module mod_123 -f module-update.json
kumctl update cluster kube-hub addons -f addons.json

# 自定义角色：创建、改名、整体替换权限表
kumctl create roles -f role.json              # {"name":"release-manager","permissions":[{"resource":"application","action":"*","effect":"allow"}]}
kumctl update role role_123 -f rename.json    # {"name":"releaser"}
kumctl update role role_123 permissions -f perms.json
```

内置角色（admin / member / guest）不能改名或删除，admin 的权限表固定；有用户的自定义角色不能删除。非管理员只能授予自己拥有的权限。

### 3. 删除 (delete)
```bash
kumctl delete module mod_123
kumctl delete application app_123
```

### 4. 集群接入：注册与纳管

集群有两种接入方式，`kumctl get clusters` 的 `SOURCE` 列显示来源：

- **注册（`api`，Hub 模式）**：用 kubeconfig 注册远程集群，Engine 主动连接它。kubeconfig 当前上下文必须内嵌 CA 和 token（或客户端证书）；API 会先用它实际访问一次集群，凭证只存入 Engine 的 Secret，不落库也不回显。
- **自注册（`agent`，Edge 模式）**：集群里的 Agent 主动连接 Engine。这类集群被发现后处于待纳管状态：纳管前 Engine 不接收它的心跳，也不会向它调度，管理员纳管（adopt）后才开始工作。

通过 kubeconfig 注册的集群，以及 Engine 宿主集群这类在 Engine 里直接声明的 Hub 集群（来源 `engine`），由管理员提供凭证、Engine 主动连接，创建即为已纳管状态。

所有集群都可以通过 API 修改标签和污点：工作空间按标签选集群，污点让不容忍它的应用不会被调度上去。只有 `api` 来源的集群可以带 kubeconfig 轮换凭证。

删除集群前会先检查：
- 通过 kubeconfig 注册的集群：上面不能还有应用（409 会列出它们）。接受后 Engine 先清理各工作空间在它上面创建的命名空间，再连同凭证一起删除。
- Edge 集群：先在成员集群侧停掉 Agent，等心跳超时变为 Offline（未纳管的集群本来就不是 Ready）后才能删除；删除时吊销它的 bootstrap token，Agent 无法再接入。
- Engine 宿主集群不能通过 API 删除。

删除被接受后，记录保留在 `deleting` 状态，直到 Engine 真正释放该集群；`observed.cluster.deletionBlocked` 说明还在等什么。

```bash
# 注册
jq -n --arg kc "$(cat prod-east.kubeconfig)" \
  '{name: "prod-east", kubeconfig: $kc, labels: {region: "east"}}' > cluster.json
kumctl create clusters -f cluster.json --wait

# 替换标签和污点（任意集群）；带上 kubeconfig 则同时轮换端点和凭证（仅 api 集群）
kumctl update cluster cluster_123 -f cluster-update.json
# {"labels": {"zone": "a"}, "taints": [{"key": "dedicated", "value": "gpu", "effect": "NoSchedule"}], "kubeconfig": "..."}

# 删除
kumctl delete cluster cluster_123
```

### 5. 应用操作与回滚

每个操作都生成一个新的期望版本并返回异步操作，可加 `--wait` 等待完成。

```bash
kumctl scale app application_123 --replicas 3     # Deployment / StatefulSet / ReplicaSet
kumctl restart app application_123                # 滚动重启所有 Pod
kumctl rollout pause app application_123          # 发布暂停在当前步骤
kumctl rollout resume app application_123
kumctl rollout promote app application_123        # 批准集群正在等待的步骤
kumctl rollback app application_123 --to-revision 4
kumctl rollback ws workspace_123 --to-revision 2
```

失败的操作可以重试，但只限资源当前的最新版本；要撤销后来的修改请用回滚。操作不支持取消：期望版本一旦写入就会持续收敛，"取消"等同于回滚到上一个版本。

```bash
kumctl retry op_123 --wait
```

### 6. 用户管理

```bash
kumctl user disable user_123      # 禁用后无法登录，已签发的令牌也立即失效
kumctl user enable user_123
printf '%s\n' "$NEW_PASSWORD" | kumctl user reset-password user_123 --password-stdin
```

不能对自己的账户执行禁用或重置密码；最后一个可用的管理员不能被禁用。

### 7. 纳管 (adopt)
```bash
# 纳管 Agent 自注册的集群
kumctl adopt cluster cluster_123

# 把 Engine 中已有的工作空间 / 应用归入项目或工作空间
kumctl adopt workspace ws_123 -f adopt.json
kumctl adopt application app_123 -f adopt.json
```

---

## 常用特性与参数

- **输出格式**：默认以表格形式输出（Table），可使用 `-o json` 输出机器可读 JSON。
- **调试日志**：使用 `-v` / `--verbose` 打印 HTTP 请求方法、路径及 Body。
- **幂等性保障**：所有变更操作自动生成并附带 `Idempotency-Key`，可通过 `--idempotency-key <key>` 自定义。
- **异步操作轮询**：使用 `-w` / `--wait` 等待异步操作完成（默认超时 2m，可通过 `--timeout` 调整）。
- **Shell 补全**：`kumctl completion bash` 或 `kumctl completion zsh`。
- **版本信息**：`kumctl version`。
