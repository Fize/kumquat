# kumctl

[中文](README.md)

`kumctl` is the API-only terminal and agent entry point. It talks to the
Kumquat API gateway and never reads a Kubernetes kubeconfig or imports Engine
client libraries.

Global flags may appear before or after the command (both forms are accepted):

```bash
export KUMQUAT_API_URL=http://127.0.0.1:8080
kumctl --token "$KUMQUAT_TOKEN" list applications
```

## Authentication

Login is the only authentication operation exposed by the CLI. Registration,
`auth/me`, and `auth/change-password` deliberately remain API-only.

```bash
kumctl --server "$KUMQUAT_API_URL" login --username alice --password secret
kumctl --server "$KUMQUAT_API_URL" auth login --file login.json
```

## Commands

The resource names accept singular or plural forms. Every API CRUD route is
available for `users`, `modules`, `projects`, `workspaces`, and
`applications`:

```bash
kumctl --file module.json create module
kumctl get module mod_123
kumctl --file module-update.json update modules mod_123
kumctl delete project prj_123
```

Read-only API resources are intentionally read-only in kumctl as well:
`roles` support `list`/`get` and `operations` support `get`.

Clusters join in one of two ways, shown in the `SOURCE` column of
`kumctl get clusters`:

- **Registered (`api`, Hub mode)**: register a remote cluster with its
  kubeconfig and Engine dials it. The current context must embed its CA and a
  token or client certificate. The API verifies the credentials against the
  cluster first, stores them only in an Engine Secret and never returns them.
- **Self-registered (`agent`, Edge mode)**: the cluster's agent dials Engine.
  These are discovered awaiting adoption: until an administrator adopts them,
  Engine takes no heartbeat from them and schedules nothing onto them.

Clusters registered with a kubeconfig, and Hub clusters declared directly in
Engine such as the Engine host cluster (source `engine`), are connected by
Engine with credentials an administrator supplied and are managed from
creation.

Labels and taints of every cluster are managed through the API: workspaces
select clusters by label, and a taint keeps applications that do not tolerate
it off the cluster. Only `api` clusters take a kubeconfig to rotate their
credentials.

Deleting a cluster is checked first:
- A cluster registered with a kubeconfig must host no applications (409 lists
  them). Engine then removes the workspace namespaces from it and deletes it
  with its credentials.
- An Edge cluster needs its agent stopped: it can be deleted once it is no
  longer Ready (Offline after its heartbeat timed out, or never adopted). Its
  bootstrap token is revoked, so the agent cannot return.
- The Engine host cluster is not deleted through the API.

An accepted deletion keeps the record in state `deleting` until Engine
releases the cluster; `observed.cluster.deletionBlocked` says what it waits for.

```bash
jq -n --arg kc "$(cat prod-east.kubeconfig)" \
  '{name: "prod-east", kubeconfig: $kc, labels: {region: "east"}}' > cluster.json
kumctl --file cluster.json --wait create clusters
kumctl --file cluster-update.json update cluster cluster_123
# {"labels": {"zone": "a"}, "taints": [{"key": "dedicated", "value": "gpu", "effect": "NoSchedule"}], "kubeconfig": "..."} (kubeconfig: api clusters only)
kumctl delete cluster cluster_123
```

API-specific read and adoption actions are also available:

```bash
kumctl --children get module mod_root
kumctl --permissions get role 1
kumctl --module-id mod_root --page 1 --size 50 list projects
kumctl adopt cluster cluster_123
kumctl --addons get cluster kumquat-hub
kumctl --file addons.json update cluster-addons kumquat-hub
kumctl --file adopt.json adopt workspace ws_123
kumctl --file adopt.json adopt application app_123
```

Mutations automatically receive an idempotency key. Use `--idempotency-key`
to supply a stable key, and `--wait` to poll an asynchronous operation until
it succeeds or fails. All output is JSON. Server and token settings come from
flags, `KUMQUAT_API_URL`, `KUMQUAT_TOKEN`, or the context selected in
`$KUMQUAT_CONFIG`.
