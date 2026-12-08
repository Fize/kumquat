#!/usr/bin/env bash
set -euo pipefail

# Safe two-Kind (Hub + Edge) integration harness.  It never owns or deletes
# clusters that were not created by this run.

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ENGINE_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"
REPO_ROOT="$(cd "${ENGINE_ROOT}/.." && pwd)"
HUB_CLUSTER="${KUMQUAT_E2E_HUB_CLUSTER:-kumquat-e2e-hub}"
EDGE_CLUSTER="${KUMQUAT_E2E_EDGE_CLUSTER:-kumquat-e2e-edge}"
EDGE_CLUSTER_2="${KUMQUAT_E2E_EDGE_CLUSTER_2:-kumquat-e2e-edge2}"
NETWORK="${KUMQUAT_E2E_NETWORK:-kumquat-e2e-net}"
OWNER_LABEL="io.kumquat.e2e.owner"
OWNER_VALUE="kumquat-dual-kind-plugin-e2e-v1"
MARKER="/etc/kumquat-dual-kind-plugin-e2e-owner"
IMAGE="${KUMQUAT_E2E_IMAGE:-kumquat/engine:e2e-$(openssl rand -hex 16)}"
NODE_IMAGE="${KUMQUAT_E2E_NODE_IMAGE:-kindest/node:v1.29.2}"
NAMESPACE="kumquat-system"
TUNNEL_HOST="hub-tunnel"
VM_SERVICE="victoria-metrics-victoria-metrics-single-server"
HUB_CONTEXT="kind-${HUB_CLUSTER}"
EDGE_CONTEXT="kind-${EDGE_CLUSTER}"
EDGE_CONTEXT_2="kind-${EDGE_CLUSTER_2}"

log() { printf '[dual-kind-e2e] %s\n' "$*"; }
die() { printf '[dual-kind-e2e] ERROR: %s\n' "$*" >&2; exit 1; }
has_cluster() { kind get clusters 2>/dev/null | grep -Fxq "$1"; }
owns_cluster() { [[ "$(docker exec "$1-control-plane" cat "$MARKER" 2>/dev/null || true)" == "$OWNER_VALUE" ]]; }
owns_network() { [[ "$(docker network inspect "$NETWORK" --format "{{ index .Labels \"$OWNER_LABEL\" }}" 2>/dev/null || true)" == "$OWNER_VALUE" ]]; }

require_tools() {
  local tool
  for tool in docker kind kubectl helm openssl curl; do
    command -v "$tool" >/dev/null || die "missing prerequisite: $tool"
  done
  docker info >/dev/null || die "Docker daemon is unavailable"
}

cluster_config() {
  local name="$1" file="$2"
  if [[ "$name" == "$HUB_CLUSTER" ]]; then
    cat >"$file" <<YAML
kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
name: ${HUB_CLUSTER}
networking:
  podSubnet: "10.244.0.0/16"
  serviceSubnet: "10.96.0.0/16"
nodes:
- role: control-plane
  image: ${NODE_IMAGE}
  extraPortMappings:
  - containerPort: 30444
    hostPort: 31444
    protocol: TCP
YAML
  elif [[ "$name" == "$EDGE_CLUSTER" ]]; then
    cat >"$file" <<YAML
kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
name: ${name}
networking:
  podSubnet: "10.245.0.0/16"
  serviceSubnet: "10.101.0.0/16"
nodes:
- role: control-plane
  image: ${NODE_IMAGE}
YAML
  else
    cat >"$file" <<YAML
kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
name: ${name}
networking:
  podSubnet: "10.246.0.0/16"
  serviceSubnet: "10.102.0.0/16"
nodes:
- role: control-plane
  image: ${NODE_IMAGE}
YAML
  fi
}

connect_cluster() {
  local cluster="$1"
  if ! docker network inspect "$NETWORK" --format '{{range .Containers}}{{.Name}} {{end}}' | grep -Fq "${cluster}-control-plane"; then
    docker network connect "$NETWORK" "${cluster}-control-plane"
  fi
  # Three local control planes can exhaust Rancher Desktop's default inotify
  # instance limit and make kube-proxy fail with "too many open files".
  docker exec "${cluster}-control-plane" sysctl -w fs.inotify.max_user_instances=1024 >/dev/null
  kubectl --context "kind-${cluster}" wait --for=condition=Ready node --all --timeout=3m
  kubectl --context "kind-${cluster}" -n kube-system rollout status daemonset/kube-proxy --timeout=3m
  kubectl --context "kind-${cluster}" -n local-path-storage rollout status deployment/local-path-provisioner --timeout=3m
}

create() {
  require_tools
  local tmp
  tmp="$(mktemp -d)"

  if docker network inspect "$NETWORK" >/dev/null 2>&1; then
    owns_network || die "Docker network $NETWORK exists but is not owned by this harness"
  else
    docker network create --driver bridge --subnet 172.31.0.0/16 \
      --label "$OWNER_LABEL=$OWNER_VALUE" "$NETWORK" >/dev/null
  fi

  local cluster config
  for cluster in "$HUB_CLUSTER" "$EDGE_CLUSTER"; do
    if has_cluster "$cluster"; then
      owns_cluster "$cluster" || die "Kind cluster $cluster exists but is not owned by this harness"
    else
      config="$tmp/${cluster}.yaml"
      cluster_config "$cluster" "$config"
      log "creating $cluster"
      kind create cluster --name "$cluster" --config "$config"
      docker exec "${cluster}-control-plane" sh -c "printf '%s' '$OWNER_VALUE' > '$MARKER'"
    fi
    connect_cluster "$cluster"
  done
  rm -rf "$tmp"
  log "two Kind clusters are ready: $HUB_CONTEXT and $EDGE_CONTEXT"
}

load_image() {
  # Always rebuild: a reused local tag does not prove that the image contains
  # the source revision being accepted by this run.
  log "building $IMAGE from current source"
  docker build -t "$IMAGE" "$ENGINE_ROOT"
  kind load docker-image "$IMAGE" --name "$HUB_CLUSTER"
  kind load docker-image "$IMAGE" --name "$EDGE_CLUSTER"
}

install_cert_manager() {
  helm repo add jetstack https://charts.jetstack.io --force-update >/dev/null
  helm repo update >/dev/null
  helm --kube-context "$HUB_CONTEXT" upgrade --install cert-manager jetstack/cert-manager \
    --namespace cert-manager --create-namespace --version v1.14.5 --set installCRDs=true \
    --wait --timeout 8m
}

install_manager() {
  # The aggregated cluster API is served by manager's APIService; installing
  # the similarly named clusters.cluster.kumquat.io CRD would conflict with
  # that APIService.  Only storage/workload CRDs belong on the Hub.
  for crd in \
    "$ENGINE_ROOT/config/crd/bases/apps.kumquat.io_applications.yaml" \
    "$ENGINE_ROOT/config/crd/bases/storage.kumquat.io_managedclusters.yaml" \
    "$ENGINE_ROOT/config/crd/bases/workspace.kumquat.io_workspaces.yaml"; do
    kubectl --context "$HUB_CONTEXT" apply --server-side -f "$crd" >/dev/null
  done
  # A previous interrupted run may have left the conflicting CRD behind; its
  # API aggregation entry is auto-managed and cannot be adopted by Helm.
  kubectl --context "$HUB_CONTEXT" delete crd/clusters.cluster.kumquat.io --ignore-not-found >/dev/null 2>&1 || true
  kubectl --context "$HUB_CONTEXT" delete apiservice/v1alpha1.cluster.kumquat.io --ignore-not-found >/dev/null 2>&1 || true
  kubectl --context "$HUB_CONTEXT" create namespace "$NAMESPACE" --dry-run=client -o yaml | \
    kubectl --context "$HUB_CONTEXT" apply -f - >/dev/null
  install_cert_manager
  helm --kube-context "$HUB_CONTEXT" upgrade --install engine-manager "$REPO_ROOT/charts/manager" \
    --namespace "$NAMESPACE" --set image.repository="${IMAGE%%:*}" --set image.tag="${IMAGE##*:}" \
    --set image.pullPolicy=IfNotPresent --set service.type=NodePort --set service.nodePort=30444 \
    --set "certificate.externalDNSNames[0]=${TUNNEL_HOST}" --wait --timeout 8m
  kubectl --context "$HUB_CONTEXT" -n "$NAMESPACE" rollout status deployment/engine-manager --timeout=8m
  kubectl --context "$HUB_CONTEXT" -n "$NAMESPACE" wait --for=condition=Ready certificate/engine-manager --timeout=5m
  helm --kube-context "$HUB_CONTEXT" upgrade --install engine-scheduler "$REPO_ROOT/charts/scheduler" \
    --namespace "$NAMESPACE" --set image.repository="${IMAGE%%:*}" --set image.tag="${IMAGE##*:}" \
    --set image.pullPolicy=IfNotPresent --wait --timeout 8m
}

bootstrap_edge() {
  local context="$1" cluster_name="$2" hub_ip
  hub_ip="$(docker inspect -f "{{with index .NetworkSettings.Networks \"${NETWORK}\"}}{{.IPAddress}}{{end}}" "${HUB_CLUSTER}-control-plane")"
  [[ -n "$hub_ip" ]] || die "could not resolve Hub IP on $NETWORK"
  HUB_CONTEXT="$HUB_CONTEXT" EDGE_CONTEXT="$context" CLUSTER_NAME="$cluster_name" \
    TOKEN_TTL_SECONDS=7200 NAMESPACE="$NAMESPACE" TUNNEL_TLS_SECRET=engine-manager-secret \
    "$REPO_ROOT/charts/manager/scripts/create-bootstrap-secrets.sh"
  helm --kube-context "$context" upgrade --install engine-agent "$REPO_ROOT/charts/agent" \
    --namespace "$NAMESPACE" --create-namespace \
    --set image.repository="${IMAGE%%:*}" --set image.tag="${IMAGE##*:}" \
    --set image.pullPolicy=IfNotPresent --set clustername="$cluster_name" --set heartbeatInterval=5s \
    --set manager.master=https://kubernetes:6443 --set manager.tunnel="https://${TUNNEL_HOST}:30444" \
    --set manager.existingSecret=engine-agent-bootstrap --set addons.enabled=true \
    --timeout 8m
  kubectl --context "$context" -n "$NAMESPACE" patch deployment/engine-agent --type=json \
    -p="[{\"op\":\"add\",\"path\":\"/spec/template/spec/hostAliases\",\"value\":[{\"ip\":\"$hub_ip\",\"hostnames\":[\"kubernetes\",\"$TUNNEL_HOST\"]}]}]" >/dev/null
  kubectl --context "$context" -n "$NAMESPACE" rollout status deployment/engine-agent --timeout=8m
}

up() {
  create
  load_image
  install_manager
  bootstrap_edge "$EDGE_CONTEXT" edge
  log "Hub manager and Edge agent are running"
}

json_status() {
  local context="$1"
  kubectl --context "$context" get managedcluster edge -o json
}

wait_for_edge() {
  local deadline=$((SECONDS + ${KUMQUAT_E2E_EDGE_TIMEOUT:-300}))
  while (( SECONDS < deadline )); do
    local state
    state="$(json_status "$HUB_CONTEXT" 2>/dev/null | python3 -c 'import json,sys; d=json.load(sys.stdin); print(d.get("status",{}).get("state", ""))' 2>/dev/null || true)"
    if [[ "$state" == "Ready" ]]; then return 0; fi
    sleep 3
  done
  kubectl --context "$HUB_CONTEXT" get managedcluster edge -o yaml >&2 || true
  kubectl --context "$EDGE_CONTEXT" -n "$NAMESPACE" logs deploy/engine-agent --tail=120 >&2 || true
  return 1
}

set_all_addons() {
  local context values_config_map="kumquat-e2e-submariner-values"
  # Kind's gateway networking uses the supported vxlan cable driver.
  for context in "$HUB_CONTEXT" "$EDGE_CONTEXT"; do
    kubectl --context "$context" -n "$NAMESPACE" apply -f - <<EOF >/dev/null
apiVersion: v1
kind: ConfigMap
metadata:
  name: ${values_config_map}
  namespace: ${NAMESPACE}
  labels:
    io.kumquat.e2e.owner: ${OWNER_VALUE}
data:
  values.yaml: |
    submariner:
      cableDriver: vxlan
EOF
  done
  # These task-owned Kind fixtures each have one node; production never selects gateways.
  kubectl --context "$HUB_CONTEXT" label node "${HUB_CLUSTER}-control-plane" submariner.io/gateway=true --overwrite >/dev/null
  kubectl --context "$EDGE_CONTEXT" label node "${EDGE_CLUSTER}-control-plane" submariner.io/gateway=true --overwrite >/dev/null
  kubectl --context "$HUB_CONTEXT" patch managedcluster edge --type=merge -p "{\"spec\":{\"addons\":[{\"name\":\"mcs-lighthouse\",\"enabled\":true,\"config\":{\"brokerURL\":\"https://${HUB_CLUSTER}-control-plane:6443\",\"submarinerValuesConfigMap\":\"${values_config_map}\",\"submarinerValuesNamespace\":\"${NAMESPACE}\"}},{\"name\":\"kruise-rollout\",\"enabled\":true},{\"name\":\"victoriametrics\",\"enabled\":true}]}}" >/dev/null
}

prepare_mcs_values() {
  local context values_config_map="kumquat-e2e-submariner-values"
  for context in "$HUB_CONTEXT" "$EDGE_CONTEXT"; do
    kubectl --context "$context" -n "$NAMESPACE" apply -f - <<EOF >/dev/null
apiVersion: v1
kind: ConfigMap
metadata:
  name: ${values_config_map}
  namespace: ${NAMESPACE}
  labels:
    io.kumquat.e2e.owner: ${OWNER_VALUE}
data:
  values.yaml: |
    submariner:
      cableDriver: vxlan
EOF
  done
  kubectl --context "$HUB_CONTEXT" label node "${HUB_CLUSTER}-control-plane" submariner.io/gateway=true --overwrite >/dev/null
  kubectl --context "$EDGE_CONTEXT" label node "${EDGE_CLUSTER}-control-plane" submariner.io/gateway=true --overwrite >/dev/null
}

set_mcs_addon() {
  prepare_mcs_values
  kubectl --context "$HUB_CONTEXT" patch managedcluster edge --type=merge -p \
    "{\"spec\":{\"addons\":[{\"name\":\"mcs-lighthouse\",\"enabled\":true,\"config\":{\"brokerURL\":\"https://${HUB_CLUSTER}-control-plane:6443\",\"submarinerValuesConfigMap\":\"kumquat-e2e-submariner-values\",\"submarinerValuesNamespace\":\"${NAMESPACE}\"}}]}}" >/dev/null
}

wait_for_cluster() {
  local cluster_name="$1" context="$2" deadline=$((SECONDS + ${KUMQUAT_E2E_EDGE_TIMEOUT:-300})) state
  while (( SECONDS < deadline )); do
    state="$(kubectl --context "$HUB_CONTEXT" get managedcluster "$cluster_name" -o json 2>/dev/null | python3 -c 'import json,sys; d=json.load(sys.stdin); print(d.get("status",{}).get("state", ""))' 2>/dev/null || true)"
    [[ "$state" == "Ready" ]] && return 0
    sleep 3
  done
  kubectl --context "$HUB_CONTEXT" get managedcluster "$cluster_name" -o yaml >&2 || true
  kubectl --context "$context" -n "$NAMESPACE" logs deploy/engine-agent --tail=120 >&2 || true
  return 1
}

ensure_second_edge() {
  local tmp config manager_image
  if has_cluster "$EDGE_CLUSTER_2"; then
    owns_cluster "$EDGE_CLUSTER_2" || die "Kind cluster $EDGE_CLUSTER_2 exists but is not owned by this harness"
  else
    tmp="$(mktemp -d)"
    config="$tmp/${EDGE_CLUSTER_2}.yaml"
    cluster_config "$EDGE_CLUSTER_2" "$config"
    log "creating $EDGE_CLUSTER_2"
    kind create cluster --name "$EDGE_CLUSTER_2" --config "$config"
    docker exec "${EDGE_CLUSTER_2}-control-plane" sh -c "printf '%s' '$OWNER_VALUE' > '$MARKER'"
    rm -rf "$tmp"
  fi
  connect_cluster "$EDGE_CLUSTER_2"
  manager_image="$(kubectl --context "$HUB_CONTEXT" -n "$NAMESPACE" get deployment/engine-manager -o jsonpath='{.spec.template.spec.containers[0].image}')"
  [[ -n "$manager_image" ]] || die "could not determine the running engine image"
  IMAGE="$manager_image"
  kind load docker-image "$IMAGE" --name "$EDGE_CLUSTER_2"
  bootstrap_edge "$EDGE_CONTEXT_2" edge2
  wait_for_cluster edge2 "$EDGE_CONTEXT_2"
}

prepare_vm_mcs_values() {
  local context cluster values_config_map="kumquat-e2e-submariner-values"
  for context in "$HUB_CONTEXT" "$EDGE_CONTEXT" "$EDGE_CONTEXT_2"; do
    kubectl --context "$context" -n "$NAMESPACE" apply -f - <<EOF >/dev/null
apiVersion: v1
kind: ConfigMap
metadata:
  name: ${values_config_map}
  namespace: ${NAMESPACE}
  labels:
    io.kumquat.e2e.owner: ${OWNER_VALUE}
data:
  values.yaml: |
    submariner:
      cableDriver: vxlan
EOF
  done
  for cluster in "$HUB_CLUSTER" "$EDGE_CLUSTER" "$EDGE_CLUSTER_2"; do
    kubectl --context "kind-${cluster}" label node "${cluster}-control-plane" submariner.io/gateway=true --overwrite >/dev/null
  done
}

set_vm_addons() {
  local cluster_name
  prepare_vm_mcs_values
  for cluster_name in edge edge2; do
    kubectl --context "$HUB_CONTEXT" patch managedcluster "$cluster_name" --type=merge -p \
      "{\"spec\":{\"addons\":[{\"name\":\"mcs-lighthouse\",\"enabled\":true,\"config\":{\"brokerURL\":\"https://${HUB_CLUSTER}-control-plane:6443\",\"submarinerValuesConfigMap\":\"kumquat-e2e-submariner-values\",\"submarinerValuesNamespace\":\"${NAMESPACE}\"}},{\"name\":\"victoriametrics\",\"enabled\":true}]}}" >/dev/null
  done
}

addon_state_for() {
  local cluster_name="$1" name="$2"
  kubectl --context "$HUB_CONTEXT" get managedcluster "$cluster_name" -o json | \
    python3 -c 'import json,sys; n=sys.argv[1]; d=json.load(sys.stdin); print(next((x.get("state","") for x in d.get("status",{}).get("addonStatus",[]) if x.get("name")==n), ""))' "$name"
}

wait_addon_for() {
  local cluster_name="$1" name="$2" deadline=$((SECONDS + ${KUMQUAT_E2E_ADDON_TIMEOUT:-900})) state
  while (( SECONDS < deadline )); do
    state="$(addon_state_for "$cluster_name" "$name" 2>/dev/null || true)"
    [[ "$state" == "Applied" ]] && return 0
    [[ "$state" == "Failed" ]] && break
    sleep 5
  done
  state="$(addon_state_for "$cluster_name" "$name" 2>/dev/null || true)"
  printf 'cluster=%s addon=%s state=%s\n' "$cluster_name" "$name" "$state" >&2
  kubectl --context "$HUB_CONTEXT" get managedcluster "$cluster_name" -o yaml >&2 || true
  return 1
}

addon_state() {
  local name="$1"
  kubectl --context "$HUB_CONTEXT" get managedcluster edge -o json | \
    python3 -c 'import json,sys; n=sys.argv[1]; d=json.load(sys.stdin); print(next((x.get("state","") for x in d.get("status",{}).get("addonStatus",[]) if x.get("name")==n), ""))' "$name"
}

wait_addons() {
  local deadline=$((SECONDS + ${KUMQUAT_E2E_ADDON_TIMEOUT:-900})) name state
  for name in mcs-lighthouse kruise-rollout victoriametrics; do
    while (( SECONDS < deadline )); do
      state="$(addon_state "$name" 2>/dev/null || true)"
      [[ "$state" == "Applied" ]] && break
      [[ "$state" == "Failed" ]] && break
      sleep 5
    done
    state="$(addon_state "$name" 2>/dev/null || true)"
    printf 'addon=%s state=%s\n' "$name" "$state"
    [[ "$state" == "Applied" ]] || return 1
  done
}

wait_addon() {
  local name="$1" deadline=$((SECONDS + ${KUMQUAT_E2E_ADDON_TIMEOUT:-900})) state
  while (( SECONDS < deadline )); do
    state="$(addon_state "$name" 2>/dev/null || true)"
    [[ "$state" == "Applied" ]] && return 0
    [[ "$state" == "Failed" ]] && break
    sleep 5
  done
  state="$(addon_state "$name" 2>/dev/null || true)"
  printf 'addon=%s state=%s\n' "$name" "$state" >&2
  kubectl --context "$HUB_CONTEXT" get managedcluster edge -o yaml >&2 || true
  return 1
}

wait_for_object() {
  local context="$1" resource="$2" namespace="$3" timeout_seconds="${4:-300}" deadline
  deadline=$((SECONDS + timeout_seconds))
  while (( SECONDS < deadline )); do
    if kubectl --context "$context" -n "$namespace" get "$resource" >/dev/null 2>&1; then return 0; fi
    sleep 3
  done
  return 1
}

assert_mcs_components() {
  log "checking MCS broker and member-cluster controllers"
  kubectl --context "$HUB_CONTEXT" get namespace submariner-k8s-broker >/dev/null
  kubectl --context "$HUB_CONTEXT" get secret -n submariner-k8s-broker submariner-k8s-broker-client-token >/dev/null
  local context
  for context in "$HUB_CONTEXT" "$EDGE_CONTEXT"; do
    kubectl --context "$context" get crd serviceexports.multicluster.x-k8s.io serviceimports.multicluster.x-k8s.io >/dev/null
    kubectl --context "$context" -n submariner-operator rollout status deployment/submariner-submariner-operator --timeout=5m >/dev/null
    kubectl --context "$context" -n submariner-operator rollout status deployment/submariner-lighthouse-agent --timeout=5m >/dev/null
    kubectl --context "$context" -n submariner-operator rollout status deployment/submariner-lighthouse-coredns --timeout=5m >/dev/null
    kubectl --context "$context" -n submariner-operator rollout status daemonset/submariner-gateway --timeout=5m >/dev/null
  done
}

apply_mcs_fixture() {
  local context="$1" service="$2" response="$3" namespace="$4"
  kubectl --context "$context" apply -f - <<EOF >/dev/null
apiVersion: v1
kind: Namespace
metadata:
  name: ${namespace}
  labels:
    io.kumquat.e2e.owner: ${OWNER_VALUE}
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: ${service}
  namespace: ${namespace}
spec:
  replicas: 1
  selector:
    matchLabels:
      app: ${service}
  template:
    metadata:
      labels:
        app: ${service}
    spec:
      containers:
      - name: echo
        image: busybox:1.36.1
        command: ["sh", "-c"]
        args: ["mkdir -p /www; printf '${response}' > /www/index.html; exec httpd -f -p 8080 -h /www"]
        ports:
        - containerPort: 8080
---
apiVersion: v1
kind: Service
metadata:
  name: ${service}
  namespace: ${namespace}
spec:
  selector:
    app: ${service}
  ports:
  - name: http
    port: 80
    targetPort: 8080
---
apiVersion: multicluster.x-k8s.io/v1alpha1
kind: ServiceExport
metadata:
  name: ${service}
  namespace: ${namespace}
EOF
  kubectl --context "$context" -n "$namespace" rollout status "deployment/${service}" --timeout=5m >/dev/null
  kubectl --context "$context" -n "$namespace" wait --for=condition=Valid "serviceexport/${service}" --timeout=5m >/dev/null
  kubectl --context "$context" -n "$namespace" wait --for=condition=Ready "serviceexport/${service}" --timeout=5m >/dev/null
}

probe_mcs_service() {
  local context="$1" service="$2" namespace="$3" expected="$4" pod="mcs-probe-${RANDOM}-${RANDOM}" body
  kubectl --context "$context" -n "$namespace" run "$pod" --restart=Never --image=curlimages/curl:8.10.1 \
    --command -- curl --fail --silent --show-error --max-time 60 \
    "http://${service}.${namespace}.svc.clusterset.local" >/dev/null
  if ! kubectl --context "$context" -n "$namespace" wait --for=jsonpath='{.status.phase}'=Succeeded "pod/${pod}" --timeout=3m >/dev/null; then
    kubectl --context "$context" -n "$namespace" logs "$pod" >&2 || true
    kubectl --context "$context" -n "$namespace" describe pod "$pod" >&2 || true
    return 1
  fi
  body="$(kubectl --context "$context" -n "$namespace" logs "$pod")"
  kubectl --context "$context" -n "$namespace" delete pod "$pod" --wait=false >/dev/null
  [[ "$body" == "$expected" ]] || die "unexpected response from ${service}: got '$body', want '$expected'"
}

probe_mcs_service_must_fail() {
  local context="$1" service="$2" namespace="$3" deadline=$((SECONDS + 120)) pod phase
  while (( SECONDS < deadline )); do
    pod="mcs-negative-${RANDOM}-${RANDOM}"
    kubectl --context "$context" -n "$namespace" run "$pod" --restart=Never --image=curlimages/curl:8.10.1 \
      --command -- curl --fail --silent --show-error --connect-timeout 3 --max-time 8 \
      "http://${service}.${namespace}.svc.clusterset.local" >/dev/null
    while (( SECONDS < deadline )); do
      phase="$(kubectl --context "$context" -n "$namespace" get pod "$pod" -o jsonpath='{.status.phase}' 2>/dev/null || true)"
      [[ "$phase" == "Succeeded" || "$phase" == "Failed" ]] && break
      sleep 1
    done
    kubectl --context "$context" -n "$namespace" delete pod "$pod" --wait=false >/dev/null
    [[ "$phase" == "Failed" ]] && return 0
    sleep 5
  done
  return 1
}

cleanup_mcs_fixture() {
  local context namespace="${1:-kumquat-mcs-e2e}"
  for context in "$HUB_CONTEXT" "$EDGE_CONTEXT"; do
    kubectl --context "$context" delete namespace "$namespace" --ignore-not-found --wait=false >/dev/null 2>&1 || true
  done
}

mcs_test_run() {
  require_tools
  if ! has_cluster "$HUB_CLUSTER" || ! owns_cluster "$HUB_CLUSTER"; then
    die "owned Hub cluster is not present; run up first"
  fi
  if ! has_cluster "$EDGE_CLUSTER" || ! owns_cluster "$EDGE_CLUSTER"; then
    die "owned Edge cluster is not present; run up first"
  fi
  local namespace="kumquat-mcs-e2e"
  trap 'cleanup_mcs_fixture' EXIT
  wait_for_edge
  set_mcs_addon
  wait_addon mcs-lighthouse
  assert_mcs_components

  log "deploying bidirectional MCS fixtures"
  apply_mcs_fixture "$HUB_CONTEXT" hub-echo hub-pod "$namespace"
  apply_mcs_fixture "$EDGE_CONTEXT" edge-echo edge-pod "$namespace"
  wait_for_object "$EDGE_CONTEXT" serviceimport/hub-echo "$namespace" 300 || die "Hub ServiceExport did not create an Edge ServiceImport"
  wait_for_object "$HUB_CONTEXT" serviceimport/edge-echo "$namespace" 300 || die "Edge ServiceExport did not create a Hub ServiceImport"

  log "probing each remote Pod through clusterset Service DNS"
  probe_mcs_service "$HUB_CONTEXT" edge-echo "$namespace" edge-pod
  probe_mcs_service "$EDGE_CONTEXT" hub-echo "$namespace" hub-pod

  log "checking export withdrawal and recovery"
  kubectl --context "$EDGE_CONTEXT" -n "$namespace" delete serviceexport edge-echo >/dev/null
  kubectl --context "$HUB_CONTEXT" -n "$namespace" wait --for=delete serviceimport/edge-echo --timeout=5m >/dev/null
  probe_mcs_service_must_fail "$HUB_CONTEXT" edge-echo "$namespace" || die "withdrawn Edge service remained reachable from Hub"
  kubectl --context "$EDGE_CONTEXT" -n "$namespace" apply -f - <<EOF >/dev/null
apiVersion: multicluster.x-k8s.io/v1alpha1
kind: ServiceExport
metadata:
  name: edge-echo
  namespace: ${namespace}
EOF
  kubectl --context "$EDGE_CONTEXT" -n "$namespace" wait --for=condition=Valid serviceexport/edge-echo --timeout=5m >/dev/null
  kubectl --context "$EDGE_CONTEXT" -n "$namespace" wait --for=condition=Ready serviceexport/edge-echo --timeout=5m >/dev/null
  wait_for_object "$HUB_CONTEXT" serviceimport/edge-echo "$namespace" 300 || die "re-export did not restore the Hub ServiceImport"
  probe_mcs_service "$HUB_CONTEXT" edge-echo "$namespace" edge-pod

  cleanup_mcs_fixture "$namespace"
  trap - EXIT
  log "MCS bidirectional service discovery, traffic, withdrawal, and recovery checks passed"
}

apply_vm_fixture() {
  local context="$1" source="$2" namespace="kumquat-vm-e2e"
  kubectl --context "$context" apply -f - <<EOF >/dev/null
apiVersion: v1
kind: Namespace
metadata:
  name: ${namespace}
  labels:
    io.kumquat.e2e.owner: ${OWNER_VALUE}
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: pod-metrics
  namespace: ${namespace}
spec:
  replicas: 1
  selector:
    matchLabels:
      app: pod-metrics
  template:
    metadata:
      labels:
        app: pod-metrics
      annotations:
        prometheus.io/scrape: "true"
        prometheus.io/port: "8080"
        prometheus.io/path: /metrics
    spec:
      containers:
      - name: metrics
        image: busybox:1.36.1
        command: ["sh", "-c"]
        args:
        - >-
          mkdir -p /www;
          printf '# TYPE kumquat_pod_probe gauge\nkumquat_pod_probe{source="${source}"} 1\n' > /www/metrics;
          exec httpd -f -p 8080 -h /www
        ports:
        - name: metrics
          containerPort: 8080
EOF
  kubectl --context "$context" -n "$namespace" rollout status deployment/pod-metrics --timeout=5m >/dev/null
}

vm_query_to_file() {
  local query="$1" output="$2" namespace="victoriametrics" pod="vm-query-${RANDOM}-${RANDOM}"
  kubectl --context "$HUB_CONTEXT" -n "$namespace" run "$pod" --restart=Never --image=curlimages/curl:8.10.1 \
    --command -- curl --fail --silent --show-error --get \
    --data-urlencode "query=${query}" \
    "http://${VM_SERVICE}:8428/api/v1/query" >/dev/null
  if ! kubectl --context "$HUB_CONTEXT" -n "$namespace" wait --for=jsonpath='{.status.phase}'=Succeeded "pod/${pod}" --timeout=3m >/dev/null; then
    kubectl --context "$HUB_CONTEXT" -n "$namespace" logs "$pod" >&2 || true
    kubectl --context "$HUB_CONTEXT" -n "$namespace" describe pod "$pod" >&2 || true
    return 1
  fi
  kubectl --context "$HUB_CONTEXT" -n "$namespace" logs "$pod" >"$output"
  kubectl --context "$HUB_CONTEXT" -n "$namespace" delete pod "$pod" --wait=false >/dev/null
}

vm_result_has_cluster_pair() {
  local file="$1"
  python3 - "$file" <<'PY'
import json
import sys

with open(sys.argv[1], encoding="utf-8") as stream:
    payload = json.load(stream)
if payload.get("status") != "success":
    raise SystemExit(1)
pairs = {
    (item.get("metric", {}).get("cluster_id"), item.get("metric", {}).get("source"))
    for item in payload.get("data", {}).get("result", [])
}
raise SystemExit(0 if {("edge", "edge"), ("edge2", "edge2")} <= pairs else 1)
PY
}

vm_result_has_both_clusters() {
  local file="$1"
  python3 - "$file" <<'PY'
import json
import sys

with open(sys.argv[1], encoding="utf-8") as stream:
    payload = json.load(stream)
if payload.get("status") != "success":
    raise SystemExit(1)
clusters = {
    item.get("metric", {}).get("cluster_id")
    for item in payload.get("data", {}).get("result", [])
}
raise SystemExit(0 if {"edge", "edge2"} <= clusters else 1)
PY
}

wait_for_vm_query() {
  local query="$1" validator="$2" description="$3" output deadline
  output="$(mktemp)"
  deadline=$((SECONDS + ${KUMQUAT_E2E_VM_DATA_TIMEOUT:-360}))
  while (( SECONDS < deadline )); do
    if vm_query_to_file "$query" "$output" && "$validator" "$output"; then
      cat "$output"
      rm -f "$output"
      return 0
    fi
    sleep 10
  done
  printf 'query did not satisfy %s: %s\n' "$description" "$query" >&2
  cat "$output" >&2 || true
  rm -f "$output"
  return 1
}

assert_vmagent_identity_args() {
  local context="$1" expected="$2" args
  args="$(kubectl --context "$context" -n vm-agent get deployment/vm-agent-victoria-metrics-agent -o jsonpath='{.spec.template.spec.containers[0].args}')"
  [[ "$args" == *"-remoteWrite.label=cluster_id=${expected}"* ]] || die "vmagent in $expected is missing its enforced cluster_id remote-write label: $args"
}

cleanup_vm_fixture() {
  local context
  for context in "$EDGE_CONTEXT" "$EDGE_CONTEXT_2"; do
    kubectl --context "$context" delete namespace kumquat-vm-e2e --ignore-not-found --wait=false >/dev/null 2>&1 || true
  done
}

victoriametrics_test_run() {
  require_tools
  if ! has_cluster "$HUB_CLUSTER" || ! owns_cluster "$HUB_CLUSTER"; then
    die "owned Hub cluster is not present; run up first"
  fi
  if ! has_cluster "$EDGE_CLUSTER" || ! owns_cluster "$EDGE_CLUSTER"; then
    die "owned Edge cluster is not present; run up first"
  fi
  trap 'cleanup_vm_fixture' EXIT
  wait_for_edge
  ensure_second_edge
  set_vm_addons
  wait_addon_for edge mcs-lighthouse
  wait_addon_for edge2 mcs-lighthouse
  wait_addon_for edge victoriametrics
  wait_addon_for edge2 victoriametrics

  log "checking VictoriaMetrics storage, imports, and per-cluster vmagent deployments"
  kubectl --context "$HUB_CONTEXT" -n victoriametrics rollout status statefulset/victoria-metrics-victoria-metrics-single-server --timeout=5m >/dev/null
  local context
  for context in "$EDGE_CONTEXT" "$EDGE_CONTEXT_2"; do
    kubectl --context "$context" -n victoriametrics get serviceimport victoria-metrics-victoria-metrics-single-server >/dev/null
    kubectl --context "$context" -n vm-agent rollout status deployment/vm-agent-victoria-metrics-agent --timeout=5m >/dev/null
  done

  log "deploying distinct Pod metrics in both Agent clusters"
  apply_vm_fixture "$EDGE_CONTEXT" edge
  apply_vm_fixture "$EDGE_CONTEXT_2" edge2

  log "querying central VictoriaMetrics for Pod metrics and node cAdvisor metrics from both clusters"
  wait_for_vm_query 'kumquat_pod_probe' vm_result_has_cluster_pair "Pod metrics with matching cluster_id and source labels" >/tmp/kumquat-vm-pod-query.json
  wait_for_vm_query 'machine_cpu_cores{job="kubernetes-nodes-cadvisor"}' vm_result_has_both_clusters "node cAdvisor metrics with both cluster_id values" >/tmp/kumquat-vm-node-query.json
  assert_vmagent_identity_args "$EDGE_CONTEXT" edge
  assert_vmagent_identity_args "$EDGE_CONTEXT_2" edge2

  cleanup_vm_fixture
  trap - EXIT
  log "VictoriaMetrics Pod and node collection, cluster identity, remote write, and query checks passed"
}

assert_plugin_resources() {
  log "checking plugin resources on Hub and Edge"
  kubectl --context "$HUB_CONTEXT" get namespace submariner-k8s-broker >/dev/null
  kubectl --context "$HUB_CONTEXT" get secret -n submariner-k8s-broker submariner-k8s-broker-client-token >/dev/null
  kubectl --context "$EDGE_CONTEXT" get namespace submariner-operator >/dev/null
  local context
  for context in "$HUB_CONTEXT" "$EDGE_CONTEXT"; do
    kubectl --context "$context" -n submariner-operator get serviceaccount submariner-operator >/dev/null
    kubectl --context "$context" -n submariner-operator rollout status deployment/submariner-submariner-operator --timeout=5m >/dev/null
    kubectl --context "$context" -n submariner-operator rollout status deployment/submariner-lighthouse-agent --timeout=5m >/dev/null
    kubectl --context "$context" -n submariner-operator rollout status deployment/submariner-lighthouse-coredns --timeout=5m >/dev/null
    kubectl --context "$context" -n submariner-operator rollout status daemonset/submariner-gateway --timeout=5m >/dev/null
  done
  kubectl --context "$HUB_CONTEXT" -n victoriametrics wait --for=condition=Valid serviceexport/victoria-metrics-victoria-metrics-single-server --timeout=5m >/dev/null
  kubectl --context "$HUB_CONTEXT" -n victoriametrics wait --for=condition=Ready serviceexport/victoria-metrics-victoria-metrics-single-server --timeout=5m >/dev/null
  kubectl --context "$EDGE_CONTEXT" -n victoriametrics get serviceimport victoria-metrics-victoria-metrics-single-server >/dev/null
  kubectl --context "$EDGE_CONTEXT" get crd rollouts.rollouts.kruise.io >/dev/null
  kubectl --context "$EDGE_CONTEXT" -n kruise-rollout rollout status deployment/kruise-rollout-controller-manager --timeout=5m >/dev/null
  kubectl --context "$HUB_CONTEXT" -n victoriametrics rollout status statefulset/victoria-metrics-victoria-metrics-single-server --timeout=5m >/dev/null
  kubectl --context "$EDGE_CONTEXT" -n vm-agent rollout status deployment/vm-agent-victoria-metrics-agent --timeout=5m >/dev/null
  kubectl --context "$EDGE_CONTEXT" -n vm-agent run "kumquat-mcs-vm-probe-${RANDOM}" --rm -i --restart=Never --pod-running-timeout=5m --image=curlimages/curl:8.10.1 --command -- curl --fail --show-error --max-time 60 http://victoria-metrics-victoria-metrics-single-server.victoriametrics.svc.clusterset.local:8428/health
  helm --kube-context "$HUB_CONTEXT" list -A --filter 'submariner|victoria-metrics|kruise-rollout' --deployed
  helm --kube-context "$EDGE_CONTEXT" list -A --filter 'submariner|victoria|kruise-rollout' --deployed
}

test_run() {
  require_tools
  if ! has_cluster "$HUB_CLUSTER" || ! owns_cluster "$HUB_CLUSTER"; then
    die "owned Hub cluster is not present; run up first"
  fi
  if ! has_cluster "$EDGE_CLUSTER" || ! owns_cluster "$EDGE_CLUSTER"; then
    die "owned Edge cluster is not present; run up first"
  fi
  wait_for_edge
  set_all_addons
  wait_addons
  assert_plugin_resources
  log "dual-kind agent and all plugin checks passed"
}

status() {
  kind get clusters
  kubectl --context "$HUB_CONTEXT" get managedcluster edge -o wide 2>/dev/null || true
  kubectl --context "$HUB_CONTEXT" get managedcluster edge2 -o wide 2>/dev/null || true
  kubectl --context "$EDGE_CONTEXT" -n "$NAMESPACE" get pods 2>/dev/null || true
  kubectl --context "$EDGE_CONTEXT_2" -n "$NAMESPACE" get pods 2>/dev/null || true
}

down() {
  local cluster
  for cluster in "$EDGE_CLUSTER_2" "$EDGE_CLUSTER" "$HUB_CLUSTER"; do
    if has_cluster "$cluster"; then
      if owns_cluster "$cluster"; then
        kind delete cluster --name "$cluster"
      else
        log "preserving unowned cluster $cluster"
      fi
    fi
  done
  if docker network inspect "$NETWORK" >/dev/null 2>&1 && owns_network; then
    docker network rm "$NETWORK" >/dev/null || true
  fi
  log "removed only dual-kind harness resources"
}

case "${1:-}" in
  up) up ;;
  test|e2e) test_run ;;
  mcs-test) mcs_test_run ;;
  victoriametrics-test) victoriametrics_test_run ;;
  status) status ;;
  down) down ;;
  *) printf 'Usage: %s {up|test|mcs-test|victoriametrics-test|status|down}\n' "$0"; exit 2 ;;
esac
