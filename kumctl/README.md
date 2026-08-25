# Kumctl

[English](README_en.md)

`kumctl` 是 Kumquat 面向终端用户与 Agent 的命令行入口工具。`kumctl` 仅通过北向 HTTP API 与 Kumquat API Gateway 通信，**不直接读取 Kubernetes kubeconfig，也不依赖 Engine 或 client-go**。

全局选项参数可以放在命令之前或之后：

```bash
export KUMQUAT_API_URL=http://127.0.0.1:8080
kumctl --token "$KUMQUAT_TOKEN" list applications
```

---

## 认证 (Authentication)

CLI 提供登录命令获取 Token。

```bash
# 通过命令行参数登录
kumctl --server "$KUMQUAT_API_URL" login --username alice --password secret

# 通过 JSON 文件登录
kumctl --server "$KUMQUAT_API_URL" auth login --file login.json
```

---

## 资源命令 (Commands)

资源名称支持单数或复数形式（如 `user` 或 `users`，`application` 或 `applications`）。

### CRUD 完整操作资源
针对 `users`, `modules`, `projects`, `workspaces`, `applications` 支持完整的 CRUD：

```bash
# 创建
kumctl --file module.json create module

# 查看详情
kumctl get module mod_123

# 更新
kumctl --file module-update.json update modules mod_123

# 删除
kumctl delete project prj_123

# 列表查询
kumctl list applications
```

### 只读与纳管资源
- **`roles`**：支持 `list` 和 `get`
- **`operations`**：支持 `get`（查询异步操作进度）
- **`clusters`**：支持 `list`、`get` 以及 `adopt`

### 专属查询与纳管操作
```bash
# 查询模块及其子树
kumctl --children get module mod_root

# 查询角色及其详细权限列表
kumctl --permissions get role 1

# 按模块过滤项目并分页
kumctl --module-id mod_root --page 1 --size 50 list projects

# 纳管已有集群
kumctl adopt cluster cluster_123

# 查询与更新集群插件 (Addons)
kumctl --addons get cluster kumquat-hub
kumctl --file addons.json update cluster-addons kumquat-hub

# 纳管已有工作空间 / 应用
kumctl --file adopt.json adopt workspace ws_123
kumctl --file adopt.json adopt application app_123
```

---

## 关键特性与参数

- **幂等性保障**：所有写操作会自动附加 `Idempotency-Key`。可以通过 `--idempotency-key <key>` 指定固定的幂等键。
- **异步操作轮询**：使用 `--wait` 会自动轮询异步 Operation 直至成功或失败。
- **纯 JSON 输出**：所有输出均为标准 JSON，便于脚本化与 Agent 处理。
- **连接与配置上下文**：API 地址和 Token 可通过命令行参数（`--server`, `--token`）、环境变量（`KUMQUAT_API_URL`, `KUMQUAT_TOKEN`）或 `$KUMQUAT_CONFIG`（默认 `~/.config/kumquat/config.json`）中的 context 提供。
