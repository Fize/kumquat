#!/usr/bin/env python3
"""Seed the demo with a multi-level organization.

Creates a module tree several levels deep, projects at different depths,
and a few workspaces and applications under the deeper projects, so the
console's module scope, module pages and project lists have something to
show. Running it again creates only what is missing.

The API address comes from KUMQUAT_DEMO_API_URL; the admin credentials from
KUMQUAT_ADMIN_USERNAME and KUMQUAT_ADMIN_PASSWORD (demo.sh reads them from
the kumquat-api Secret). Nothing secret is printed.
"""
import json
import os
import sys
import time
import urllib.error
import urllib.request

API = os.environ.get("KUMQUAT_DEMO_API_URL", "http://127.0.0.1:31080") + "/api/v1"

# name -> (projects, children)
MODULES = {
    "电商事业部": (["电商门户"], {
        "交易中心": ([], {
            "订单组": (["订单服务", "购物车"], {}),
            "支付组": (["支付网关"], {
                "风控小组": (["反欺诈"], {}),
            }),
        }),
        "商品中心": (["商品目录", "搜索推荐"], {}),
    }),
    "基础架构部": ([], {
        "中间件组": (["消息队列"], {}),
        "可观测性组": (["监控告警", "日志平台"], {}),
    }),
    "数据部": (["数据管道"], {}),
}

# Workspaces on the demo Hub cluster (always present), each with one
# application.
# (project, workspace, namespace, cluster labels, application, replicas)
WORKLOADS = [
    ("订单服务", "order-prod", "order-prod", {"kumquat.io/demo-cluster": "hub"}, "order-api", 2),
    ("支付网关", "payment-prod", "payment-prod", {"kumquat.io/demo-cluster": "hub"}, "payment-gateway", 2),
    ("反欺诈", "risk-dev", "risk-dev", {"kumquat.io/demo-cluster": "hub"}, "risk-engine", 1),
    ("商品目录", "catalog-dev", "catalog-dev", {"kumquat.io/demo-cluster": "hub"}, "catalog-web", 1),
]
IMAGE = "nginx:1.27-alpine"

# Configuration shown on one application: an env config, a file config that
# replaces one file of the image, a literal variable and a pod field.
CONFIGURED = {
    "order-api": {
        "env": [
            {"name": "SERVICE_MODE", "value": "production"},
            {"name": "POD_IP", "valueFrom": {"pod": "ip"}},
        ],
        "configs": [
            {"name": "runtime", "type": "env", "data": {"LOG_LEVEL": "info", "ORDER_TIMEOUT_SECONDS": "30"}},
            {"name": "nginx", "type": "file", "path": "/etc/nginx/conf.d", "data": {
                "default.conf": "server {\n  listen 80;\n  location / { return 200 'order-api'; }\n}\n",
            }},
        ],
    },
}

token = ""


def call(method, path, body=None, headers=None):
    data = json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(API + path, data=data, method=method)
    req.add_header("Content-Type", "application/json")
    if token:
        req.add_header("Authorization", "Bearer " + token)
    for k, v in (headers or {}).items():
        req.add_header(k, v)
    try:
        with urllib.request.urlopen(req) as resp:
            return json.load(resp).get("data")
    except urllib.error.HTTPError as err:
        sys.exit(f"[seed] {method} {path}: HTTP {err.code}: {err.read().decode(errors='replace')}")


def items(data):
    if isinstance(data, dict):
        return data.get("items") or data.get("list") or []
    return data or []


def all_projects():
    out, page = [], 1
    while True:
        data = call("GET", f"/projects?page={page}&size=100")
        out += data["list"]
        if page * data["size"] >= data["total"]:
            return out
        page += 1


def ensure_modules(tree, parent, existing, projects, path=""):
    for name, (project_names, children) in tree.items():
        here = f"{path}/{name}"
        module = next((m for m in existing if m["name"] == name), None)
        if module is None:
            body = {"name": name, **({"parentId": parent} if parent else {})}
            module = call("POST", "/modules", body)
            module.setdefault("children", [])
            print(f"[seed] module {here}")
        for pname in project_names:
            if not any(p["name"] == pname and p["moduleId"] == module["id"] for p in projects):
                projects.append(call("POST", "/projects", {"name": pname, "moduleId": module["id"]}))
                print(f"[seed] project {pname} in {here}")
        ensure_modules(children, module["id"], module.get("children") or [], projects, here)


def wait_operation(op):
    for _ in range(90):
        state = call("GET", f"/operations/{op['id']}")
        if state["state"] == "succeeded":
            return state
        if state["state"] == "failed":
            sys.exit(f"[seed] operation {op['id']} failed: {state.get('error') or state}")
        time.sleep(2)
    sys.exit(f"[seed] operation {op['id']} timed out")


def ensure_workloads(projects):
    by_name = {p["name"]: p for p in projects}
    workspaces = {w["name"]: w for w in items(call("GET", "/workspaces"))}
    applications = {a["name"] for a in items(call("GET", "/applications"))}
    for project, ws, namespace, labels, app, replicas in WORKLOADS:
        if ws not in workspaces:
            op = call("POST", "/workspaces", {
                "name": ws,
                "projectId": by_name[project]["id"],
                "desired": {"workspace": {
                    "namespace": namespace,
                    "clusterMatchLabels": labels,
                    "resourceConstraints": {"quota": {"hard": {"requests.cpu": "2", "requests.memory": "2Gi", "pods": "20"}}},
                }},
            }, {"Idempotency-Key": f"demo-seed-workspace-{ws}"})
            done = wait_operation(op)
            workspaces[ws] = {"id": done["resourceId"]}
            print(f"[seed] workspace {ws} in project {project}")
        if app not in applications:
            extra = CONFIGURED.get(app, {})
            container = {
                "name": "app",
                "image": IMAGE,
                "resources": {"requests": {"cpu": "50m", "memory": "32Mi"}, "limits": {"cpu": "200m", "memory": "64Mi"}},
            }
            if extra.get("env"):
                container["env"] = extra["env"]
            desired = {
                "workload": {"apiVersion": "apps/v1", "kind": "Deployment"},
                "replicas": replicas,
                "template": {
                    "labels": {"app": app, "team": ws.split("-")[0]},
                    "containers": [container],
                },
            }
            if extra.get("configs"):
                desired["configs"] = extra["configs"]
            op = call("POST", "/applications", {
                "name": app,
                "workspaceId": workspaces[ws]["id"],
                "desired": {"application": desired},
            }, {"Idempotency-Key": f"demo-seed-application-{app}"})
            wait_operation(op)
            print(f"[seed] application {app} in workspace {ws}")


def main():
    global token
    username = os.environ.get("KUMQUAT_ADMIN_USERNAME")
    password = os.environ.get("KUMQUAT_ADMIN_PASSWORD")
    if not username or not password:
        sys.exit("[seed] KUMQUAT_ADMIN_USERNAME and KUMQUAT_ADMIN_PASSWORD are required")
    token = call("POST", "/auth/login", {"username": username, "password": password})["token"]
    projects = all_projects()
    ensure_modules(MODULES, None, items(call("GET", "/modules")), projects)
    ensure_workloads(projects)
    print("[seed] done")


if __name__ == "__main__":
    main()
