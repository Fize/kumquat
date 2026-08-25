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

# 过滤与分页
kumctl get projects --module mod_root --page 1 --size 50
```

### 2. 创建与更新 (create / update)
```bash
# 创建资源
kumctl create modules -f module.json
kumctl create -f application.json

# 更新资源
kumctl update module mod_123 -f module-update.json
kumctl update cluster kube-hub addons -f addons.json
```

### 3. 删除 (delete)
```bash
kumctl delete module mod_123
kumctl delete application app_123
```

### 4. 纳管已有资源 (adopt)
```bash
# 纳管集群
kumctl adopt cluster kube-hub

# 纳管工作空间 / 应用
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
