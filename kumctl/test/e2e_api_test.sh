#!/usr/bin/env bash
set -uo pipefail

# Independent kumctl -> API E2E matrix. The caller must provide a running
# MySQL-backed Demo environment; this script intentionally has no skip path.

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
API_URL="${KUMQUAT_DEMO_API_URL:-http://127.0.0.1:31080}"
HUB_CONTEXT="${KUMQUAT_DEMO_HUB_CONTEXT:-kind-kumquat-hub}"
NAMESPACE="${KUMQUAT_DEMO_NAMESPACE:-kumquat-system}"
EDGE_CLUSTER_NAME="kumctl-e2e-edge-$(date +%s)"
TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/kumctl-api-e2e.XXXXXX")"
REPORT_FILE="${KUMCTL_E2E_REPORT:-${TMP_DIR}.report.md}"
export KUMQUAT_CONFIG="${TMP_DIR}/config.json"
KUMCTL="${TMP_DIR}/kumctl"
USER_ID="" MODULE_ID="" CHILD_ID="" PROJECT_ID="" WORKSPACE_ID="" APPLICATION_ID=""
ADOPT_WS_ID="" ADOPT_APP_ID="" ADOPT_WS_NAME="" ADOPT_APP_NAME=""
WORKSPACE_NAMESPACE=""
CLEANUP_FAILED=0
TOKEN=""
TOTAL=0
PASSED=0
FAILED=0
STARTED_AT="$(date -u '+%Y-%m-%dT%H:%M:%SZ')"
RESULTS="${TMP_DIR}/results.tsv"
FAILURES="${TMP_DIR}/failures.txt"
touch "${RESULTS}" "${FAILURES}"

cleanup() {
  local exit_status=$? kind id lookup_error="${TMP_DIR}/cleanup-lookup.err"
  mkdir -p "$(dirname "${REPORT_FILE}")"
  # Only delete fixtures created by this run, in child-before-parent order.
  for entry in "applications:${ADOPT_APP_ID}" "applications:${APPLICATION_ID}" \
    "workspaces:${ADOPT_WS_ID}" "workspaces:${WORKSPACE_ID}" "projects:${PROJECT_ID}" \
    "modules:${CHILD_ID}" "modules:${MODULE_ID}" "users:${USER_ID}"; do
    kind="${entry%%:*}"; id="${entry#*:}"
    [[ -n "${id}" && -x "${KUMCTL}" && -n "${TOKEN}" ]] || continue
    if run_cli get "${kind}" "${id}" >/dev/null 2>"${lookup_error}"; then
      if ! run_cli delete "${kind}" "${id}" --wait >/dev/null 2>>"${REPORT_FILE}.cleanup.log"; then
        printf 'cleanup failed: %s/%s\n' "${kind}" "${id}" >>"${REPORT_FILE}.cleanup.log"
        CLEANUP_FAILED=1
      fi
    elif [[ "$(head -n 1 "${lookup_error}")" != "API error HTTP 404:"* ]]; then
      printf 'cleanup lookup failed: %s/%s\n' "${kind}" "${id}" >>"${REPORT_FILE}.cleanup.log"
      cat "${lookup_error}" >>"${REPORT_FILE}.cleanup.log"
      CLEANUP_FAILED=1
    fi
  done
  if [[ -n "${ADOPT_APP_NAME}" && -n "${WORKSPACE_NAMESPACE}" ]]; then
    kubectl --context "${HUB_CONTEXT}" -n "${WORKSPACE_NAMESPACE}" delete application "${ADOPT_APP_NAME}" --ignore-not-found --timeout=60s >>"${REPORT_FILE}.cleanup.log" 2>&1 || CLEANUP_FAILED=1
  fi
  if [[ -n "${ADOPT_WS_NAME}" ]]; then
    kubectl --context "${HUB_CONTEXT}" delete workspace "${ADOPT_WS_NAME}" --ignore-not-found --timeout=60s >>"${REPORT_FILE}.cleanup.log" 2>&1 || CLEANUP_FAILED=1
  fi
  if command -v kubectl >/dev/null; then
    kubectl --context "${HUB_CONTEXT}" -n "${NAMESPACE}" delete secret "${EDGE_CLUSTER_NAME}-credentials" --ignore-not-found --timeout=60s >>"${REPORT_FILE}.cleanup.log" 2>&1 || CLEANUP_FAILED=1
    kubectl --context "${HUB_CONTEXT}" delete managedcluster "${EDGE_CLUSTER_NAME}" --ignore-not-found --timeout=60s >>"${REPORT_FILE}.cleanup.log" 2>&1 || CLEANUP_FAILED=1
  fi
  write_report
  # Remove credentials and request payloads on every exit; the report and cleanup
  # log are outside TMP_DIR and remain available for failure diagnosis.
  rm -rf "${TMP_DIR}"
  if [[ "${CLEANUP_FAILED}" -ne 0 && "${exit_status}" -eq 0 ]]; then exit_status=1; fi
  exit "${exit_status}"
}
trap cleanup EXIT

log() { printf '[kumctl-e2e] %s\n' "$*"; }
die() { log "FATAL: $*" >&2; exit 1; }

json_get() {
  jq -er ".${1} // empty"
}

json_find_id() {
  jq -er --arg name "$1" '.items[]? | select(.name == $name) | .id' | head -n 1
}

case_run() {
  local name="$1"; shift
  local output="${TMP_DIR}/case-${TOTAL}.json" error="${TMP_DIR}/case-${TOTAL}.err"
  TOTAL=$((TOTAL + 1))
  if "$@" >"${output}" 2>"${error}"; then
    PASSED=$((PASSED + 1)); printf 'PASS\t%s\t%s\n' "${name}" "${output}" >>"${RESULTS}"; log "PASS ${name}"
  else
    FAILED=$((FAILED + 1)); printf 'FAIL\t%s\t%s\n' "${name}" "${output}" >>"${RESULTS}"
    printf '%s: %s\n' "${name}" "$(tr '\n' ' ' <"${error}")" >>"${FAILURES}"; log "FAIL ${name}"
  fi
  LAST_OUTPUT="${output}"
}

assert_json() {
  local name="$1" saved_output="${LAST_OUTPUT}"; shift
  case_run "assert ${name}" jq -e "$@" "${saved_output}"
  LAST_OUTPUT="${saved_output}"
}

expect_absent() {
  local error="${TMP_DIR}/absent.err"
  if run_cli get "$1" "$2" >/dev/null 2>"${error}"; then
    printf 'deleted resource is still queryable: %s/%s\n' "$1" "$2" >&2
    return 1
  fi
  if [[ "$(head -n 1 "${error}")" != "API error HTTP 404:"* ]]; then
    cat "${error}" >&2
    return 1
  fi
}

case_expect_cli_rejection() {
  local name="$1"; shift
  local output="${TMP_DIR}/case-${TOTAL}.json" error="${TMP_DIR}/case-${TOTAL}.err"
  TOTAL=$((TOTAL + 1))
  if "$@" >"${output}" 2>"${error}"; then
    FAILED=$((FAILED + 1)); printf 'FAIL\t%s\t%s\n' "${name}" "${output}" >>"${RESULTS}"
    printf '%s: command unexpectedly succeeded\n' "${name}" >>"${FAILURES}"; log "FAIL ${name} (unexpected success)"
  elif grep -q 'does not expose auth/' "${error}"; then
    PASSED=$((PASSED + 1)); printf 'PASS\t%s\t%s\n' "${name}" "${output}" >>"${RESULTS}"; log "PASS ${name} (policy rejection)"
  else
    FAILED=$((FAILED + 1)); printf 'FAIL\t%s\t%s\n' "${name}" "${output}" >>"${RESULTS}"
    printf '%s: unexpected error %s\n' "${name}" "$(tr '\n' ' ' <"${error}")" >>"${FAILURES}"; log "FAIL ${name} (wrong rejection)"
  fi
  LAST_OUTPUT="${output}"
}

run_cli() { KUMQUAT_API_URL="${API_URL}" KUMQUAT_TOKEN="${TOKEN}" "${KUMCTL}" --output json "$@"; }
write_json() { printf '%s\n' "$2" >"$1"; }

wait_operation() {
  local id="$1" state output
  for _ in $(seq 1 90); do
    output="${TMP_DIR}/operation-${id}.json"
    if run_cli get operations "${id}" >"${output}" 2>/dev/null; then
      state="$(json_get state <"${output}" 2>/dev/null || true)"
      [[ "${state}" == succeeded ]] && return 0
      [[ "${state}" == failed ]] && return 1
    fi
    sleep 2
  done
  return 1
}

await_resource_id() {
  local kind="$1" name="$2" id
  for _ in $(seq 1 90); do
    id="$(run_cli list "${kind}" 2>/dev/null | json_find_id "${name}" 2>/dev/null || true)"
    [[ -n "${id}" ]] && { printf '%s' "${id}"; return 0; }
    sleep 2
  done
  return 1
}

write_report() {
  mkdir -p "$(dirname "${REPORT_FILE}")"
  {
    printf '# kumctl API E2E Report\n\n'
    printf -- '- Started: `%s`\n- API: `%s`\n- Environment: MySQL-backed Demo + Kind Hub (`%s`)\n' "${STARTED_AT}" "${API_URL}" "${HUB_CONTEXT}"
    printf -- '- Executed cases: **%d** (API calls, policy checks, data assertions and readback checks)\n- Passed: **%d**\n- Failed: **%d**\n\n' "${TOTAL}" "${PASSED}" "${FAILED}"
    printf -- '- Cleanup failures: `%s` (details: `%s.cleanup.log`)\n\n' "${CLEANUP_FAILED}" "${REPORT_FILE}"
    printf '## Coverage\n\n| API group | Operations |\n|---|---:|\n| auth (login) | 1 |\n| users | 5 |\n| roles | 3 |\n| modules | 6 |\n| projects | 6 |\n| workspaces | 6 |\n| applications | 6 |\n| clusters | 5 |\n| operations | 2 |\n| **Included API operations** | **40** |\n| Explicitly excluded auth operations | register, me, change-password |\n\n'
    printf '## Case Results\n\n| Result | Case |\n|---|---|\n'
    while IFS=$'\t' read -r result name _; do printf '| %s | `%s` |\n' "${result}" "${name}"; done <"${RESULTS}"
    if [[ -s "${FAILURES}" ]]; then printf '\n## Failures\n\n```text\n'; cat "${FAILURES}"; printf '```\n'; fi
    printf '\n## Method\n\nAPI cases invoke the compiled kumctl binary in separate processes. Assertion cases check their JSON results, read back persisted fields, check parent/filter membership and require HTTP 404 after deletion. Create fixtures use independent operation polling; --wait cases must return succeeded themselves.\n\nIndividual outcomes are recorded above; an early failure does not establish later checks.\n'
  } >"${REPORT_FILE}"
}

for tool in go kubectl kind jq python3; do command -v "${tool}" >/dev/null || die "missing prerequisite: ${tool}"; done
kind get clusters | grep -Fxq "${HUB_CONTEXT#kind-}" || die "missing required Demo cluster ${HUB_CONTEXT#kind-}"
kubectl --context "${HUB_CONTEXT}" -n "${NAMESPACE}" get statefulset/mysql >/dev/null || die "missing MySQL StatefulSet"
curl --fail --silent "${API_URL}/readyz" >/dev/null || die "API is not ready"
(cd "${ROOT}/kumctl" && GOWORK=off GOTOOLCHAIN=local go build -o "${KUMCTL}" ./cmd/kumctl) || die 'CLI build failed'
ADMIN_USERNAME="$(kubectl --context "${HUB_CONTEXT}" -n "${NAMESPACE}" get secret kumquat-api -o jsonpath='{.data.bootstrap-admin-username}' | base64 --decode)"
ADMIN_PASSWORD="$(kubectl --context "${HUB_CONTEXT}" -n "${NAMESPACE}" get secret kumquat-api -o jsonpath='{.data.bootstrap-admin-password}' | base64 --decode)"

LOGIN_FILE="${TMP_DIR}/login.json"
jq -n --arg username "${ADMIN_USERNAME}" --arg password "${ADMIN_PASSWORD}" '{username:$username,password:$password}' >"${LOGIN_FILE}"
case_run 'POST /auth/login (kumctl login)' run_cli auth login --file "${LOGIN_FILE}"
TOKEN="$(json_get token <"${LAST_OUTPUT}" 2>/dev/null || true)"
[[ -n "${TOKEN}" ]] || { write_report; die 'login did not return a token'; }

suffix="$(date +%s)"
MODULE_FILE="${TMP_DIR}/module.json"; write_json "${MODULE_FILE}" "{\"name\":\"kumctl-e2e-module-${suffix}\"}"
case_run 'GET /roles' run_cli list roles
ROLE_ID="$(json_get '[0].id' <"${LAST_OUTPUT}" 2>/dev/null || true)"; [[ -n "${ROLE_ID}" ]] || { write_report; die 'role fixture unavailable'; }
case_run 'GET /roles/{id}' run_cli get roles "${ROLE_ID}"
assert_json 'role identity' '.id == $id and (.name|length > 0)' --arg id "${ROLE_ID}"
case_run 'GET /roles/{id}/permissions' run_cli get roles "${ROLE_ID}" --permissions
assert_json 'permission entries' '.permissions | type == "array" and length > 0 and all(.[]; (.resource|type == "string") and (.action|type == "string") and (.effect|type == "string"))'
case_run 'GET /users' run_cli list users --page 1 --size 20
USER_FILE="${TMP_DIR}/user.json"; write_json "${USER_FILE}" "{\"username\":\"kumctl${suffix}\",\"email\":\"kumctl${suffix}@example.com\",\"password\":\"secret123\",\"roleId\":\"${ROLE_ID}\"}"
case_run 'POST /users' run_cli create users --file "${USER_FILE}"
USER_ID="$(json_get id <"${LAST_OUTPUT}" 2>/dev/null || true)"; [[ -n "${USER_ID}" ]] || { write_report; die 'user fixture unavailable'; }
case_run 'GET /users/{id}' run_cli get users "${USER_ID}"
assert_json 'created user fields' '.id == $id and .username == $name and .email == $email and .roleId == $role and (has("password")|not)' --arg id "${USER_ID}" --arg name "kumctl${suffix}" --arg email "kumctl${suffix}@example.com" --arg role "${ROLE_ID}"
USER_UPDATE="${TMP_DIR}/user-update.json"; write_json "${USER_UPDATE}" '{"nickname":"kumctl-e2e-updated"}'
case_run 'PUT /users/{id}' run_cli update users "${USER_ID}" --file "${USER_UPDATE}"
case_run 'read updated user' run_cli get users "${USER_ID}"
assert_json 'updated user fields' '.id == $id and .nickname == "kumctl-e2e-updated"' --arg id "${USER_ID}"
case_run 'DELETE /users/{id}' run_cli delete users "${USER_ID}"
case_run 'deleted user returns 404' expect_absent users "${USER_ID}"

case_run 'GET /modules' run_cli list modules
case_run 'POST /modules' run_cli create modules --file "${MODULE_FILE}"
MODULE_ID="$(json_get id <"${LAST_OUTPUT}" 2>/dev/null || true)"; [[ -n "${MODULE_ID}" ]] || { write_report; die 'module fixture unavailable'; }
case_run 'GET /modules/{id}' run_cli get modules "${MODULE_ID}"
assert_json 'created module fields' '.id == $id and .name == $name and .level == 1' --arg id "${MODULE_ID}" --arg name "kumctl-e2e-module-${suffix}"
MODULE_UPDATE="${TMP_DIR}/module-update.json"; write_json "${MODULE_UPDATE}" "{\"name\":\"kumctl-e2e-module-updated-${suffix}\"}"
case_run 'PUT /modules/{id}' run_cli update modules "${MODULE_ID}" --file "${MODULE_UPDATE}"
case_run 'read updated module' run_cli get modules "${MODULE_ID}"
assert_json 'updated module fields' '.id == $id and .name == $name' --arg id "${MODULE_ID}" --arg name "kumctl-e2e-module-updated-${suffix}"
CHILD_FILE="${TMP_DIR}/child.json"; write_json "${CHILD_FILE}" "{\"name\":\"kumctl-e2e-child-${suffix}\",\"parentId\":\"${MODULE_ID}\"}"
run_cli create modules --file "${CHILD_FILE}" >"${TMP_DIR}/child-create.json" 2>/dev/null
CHILD_ID="$(json_get id <"${TMP_DIR}/child-create.json" 2>/dev/null || true)"
case_run 'GET /modules/{id}/children' run_cli get modules "${MODULE_ID}" --children
assert_json 'child membership and parent' 'type == "array" and length == 1 and .[0].id == $child and .[0].parentId == $parent and .[0].level == 2' --arg child "${CHILD_ID}" --arg parent "${MODULE_ID}"

case_run 'GET /projects' run_cli list projects
PROJECT_FILE="${TMP_DIR}/project.json"; write_json "${PROJECT_FILE}" "{\"name\":\"kumctl-e2e-project-${suffix}\",\"moduleId\":\"${MODULE_ID}\"}"
case_run 'POST /projects' run_cli create projects --file "${PROJECT_FILE}"
PROJECT_ID="$(json_get id <"${LAST_OUTPUT}" 2>/dev/null || true)"; [[ -n "${PROJECT_ID}" ]] || { write_report; die 'project fixture unavailable'; }
case_run 'GET /projects/{id}' run_cli get projects "${PROJECT_ID}"
assert_json 'created project fields' '.id == $id and .moduleId == $module and .name == $name' --arg id "${PROJECT_ID}" --arg module "${MODULE_ID}" --arg name "kumctl-e2e-project-${suffix}"
PROJECT_UPDATE="${TMP_DIR}/project-update.json"; write_json "${PROJECT_UPDATE}" "{\"name\":\"kumctl-e2e-project-updated-${suffix}\"}"
case_run 'PUT /projects/{id}' run_cli update projects "${PROJECT_ID}" --file "${PROJECT_UPDATE}"
case_run 'read updated project' run_cli get projects "${PROJECT_ID}"
assert_json 'updated project fields' '.id == $id and .name == $name and .moduleId == $module' --arg id "${PROJECT_ID}" --arg name "kumctl-e2e-project-updated-${suffix}" --arg module "${MODULE_ID}"
case_run 'GET /projects/module/{moduleId}' run_cli list projects --module-id "${MODULE_ID}"
assert_json 'project filter membership' '.total == 1 and (.list|length) == 1 and .list[0].id == $id and all(.list[]; .moduleId == $module)' --arg id "${PROJECT_ID}" --arg module "${MODULE_ID}"
case_run 'filter projects by empty child module' run_cli list projects --module-id "${CHILD_ID}"
assert_json 'empty filter excludes other projects' '.total == 0 and .list == []'

case_run 'GET /workspaces' run_cli list workspaces
WORKSPACE_FILE="${TMP_DIR}/workspace.json"; WORKSPACE_NAME="kumctl-e2e-workspace-${suffix}"; WORKSPACE_NAMESPACE="kumctl-e2e-${suffix}"
write_json "${WORKSPACE_FILE}" "{\"name\":\"${WORKSPACE_NAME}\",\"projectId\":\"${PROJECT_ID}\",\"desired\":{\"workspace\":{\"namespace\":\"${WORKSPACE_NAMESPACE}\",\"clusterMatchLabels\":{\"kumquat.io/demo-cluster\":\"hub\"}}}}"
case_run 'POST /workspaces' run_cli create workspaces --file "${WORKSPACE_FILE}"
WORKSPACE_ID="$(json_get resourceId <"${LAST_OUTPUT}" 2>/dev/null || true)"; WORKSPACE_OPERATION="$(json_get id <"${LAST_OUTPUT}" 2>/dev/null || true)"
[[ -n "${WORKSPACE_ID}" && -n "${WORKSPACE_OPERATION}" ]] || { write_report; die 'workspace fixture unavailable'; }
case_run 'GET /operations/{id}' run_cli get operations "${WORKSPACE_OPERATION}"
assert_json 'operation identity' '.id == $id and .resourceId == $resource and (["pending","running","succeeded"] | index($state)) != null' --arg id "${WORKSPACE_OPERATION}" --arg resource "${WORKSPACE_ID}" --arg state "$(json_get state <"${LAST_OUTPUT}")"
wait_operation "${WORKSPACE_OPERATION}" || { write_report; die 'workspace create operation failed'; }
case_run 'GET /operations' run_cli get operations --resource-id "${WORKSPACE_ID}"
assert_json 'operation list filter' '.total >= 1 and (.list|length) >= 1 and all(.list[]; .resourceId == $resource) and any(.list[]; .id == $id)' --arg resource "${WORKSPACE_ID}" --arg id "${WORKSPACE_OPERATION}"
case_run 'GET /workspaces/{id}' run_cli get workspaces "${WORKSPACE_ID}"
assert_json 'created workspace fields' '.id == $id and .name == $name and .projectId == $project and .desired.workspace.namespace == $namespace' --arg id "${WORKSPACE_ID}" --arg name "${WORKSPACE_NAME}" --arg project "${PROJECT_ID}" --arg namespace "${WORKSPACE_NAMESPACE}"
WORKSPACE_UPDATE="${TMP_DIR}/workspace-update.json"
jq '.desired.workspace.clusterMatchLabels["kumquat.io/demo-cluster"] = "hub" | .desired.workspace.clusterSelector = {matchLabels:{"kumquat.io/demo-cluster":"hub"}}' "${WORKSPACE_FILE}" >"${WORKSPACE_UPDATE}"
case_run 'PUT /workspaces/{id}' run_cli update workspaces "${WORKSPACE_ID}" --file "${WORKSPACE_UPDATE}" --wait
assert_json 'workspaces --wait final state' '.state == "succeeded" and (.id | type == "string" and length > 0)'
case_run 'read updated workspace' run_cli get workspaces "${WORKSPACE_ID}"
assert_json 'updated workspace selector' '.id == $id and .desired.workspace.clusterSelector.matchLabels["kumquat.io/demo-cluster"] == "hub"' --arg id "${WORKSPACE_ID}"

case_run 'GET /applications' run_cli list applications
APPLICATION_FILE="${TMP_DIR}/application.json"; APPLICATION_NAME="kumctl-e2e-application-${suffix}"
write_json "${APPLICATION_FILE}" "{\"name\":\"${APPLICATION_NAME}\",\"workspaceId\":\"${WORKSPACE_ID}\",\"desired\":{\"application\":{\"workload\":{\"apiVersion\":\"apps/v1\",\"kind\":\"Deployment\"},\"replicas\":1,\"template\":{\"labels\":{\"e2e\":\"kumctl\"},\"containers\":[{\"name\":\"app\",\"image\":\"nginx:1.27-alpine\"}]}}}}"
case_run 'POST /applications' run_cli create applications --file "${APPLICATION_FILE}"
APPLICATION_ID="$(json_get resourceId <"${LAST_OUTPUT}" 2>/dev/null || true)"; APPLICATION_OPERATION="$(json_get id <"${LAST_OUTPUT}" 2>/dev/null || true)"
[[ -n "${APPLICATION_ID}" && -n "${APPLICATION_OPERATION}" ]] || { write_report; die 'application fixture unavailable'; }
wait_operation "${APPLICATION_OPERATION}" || { write_report; die 'application create operation failed'; }
case_run 'GET /applications/{id}' run_cli get applications "${APPLICATION_ID}"
assert_json 'created application fields' '.id == $id and .name == $name and .parentId == $workspace and .desired.application.workload.kind == "Deployment" and .desired.application.replicas == 1 and .desired.application.template.containers[0].image == "nginx:1.27-alpine"' --arg id "${APPLICATION_ID}" --arg name "${APPLICATION_NAME}" --arg workspace "${WORKSPACE_ID}"
APPLICATION_UPDATE="${TMP_DIR}/application-update.json"
write_json "${APPLICATION_UPDATE}" "{\"desired\":{\"application\":{\"workload\":{\"apiVersion\":\"apps/v1\",\"kind\":\"Deployment\"},\"replicas\":1,\"template\":{\"labels\":{\"e2e\":\"kumctl-updated\"},\"containers\":[{\"name\":\"app\",\"image\":\"nginx:1.27-alpine\"}]}}}}"
case_run 'PUT /applications/{id}' run_cli update applications "${APPLICATION_ID}" --file "${APPLICATION_UPDATE}" --wait
assert_json 'applications --wait final state' '.state == "succeeded" and (.id | type == "string" and length > 0)'
case_run 'read updated application' run_cli get applications "${APPLICATION_ID}"
assert_json 'updated application labels' '.id == $id and .desired.application.template.labels.e2e == "kumctl-updated"' --arg id "${APPLICATION_ID}"

# Engine-discovered resources provide independent adoption fixtures.
ADOPT_WS_NAME="kumctl-e2e-adopt-workspace-${suffix}"; ADOPT_WS_NAMESPACE="kumctl-adopt-${suffix}"
kubectl --context "${HUB_CONTEXT}" apply -f - >/dev/null <<YAML
apiVersion: workspace.kumquat.io/v1alpha1
kind: Workspace
metadata:
  name: ${ADOPT_WS_NAME}
spec:
  name: ${ADOPT_WS_NAMESPACE}
YAML
ADOPT_WS_ID="$(await_resource_id workspaces "${ADOPT_WS_NAME}" 2>/dev/null || true)"
if [[ -n "${ADOPT_WS_ID}" ]]; then
  ADOPT_WS_FILE="${TMP_DIR}/adopt-workspace.json"; write_json "${ADOPT_WS_FILE}" "{\"projectId\":\"${PROJECT_ID}\"}"
  case_run 'POST /workspaces/{id}/adopt-existing' run_cli adopt workspaces "${ADOPT_WS_ID}" --file "${ADOPT_WS_FILE}" --wait
  assert_json 'adopt workspaces --wait final state' '.state == "succeeded" and (.id | type == "string" and length > 0)'
  case_run 'read adopted workspaces' run_cli get workspaces "${ADOPT_WS_ID}"
  assert_json 'adopted workspace project' '.id == $id and .projectId == $project' --arg id "${ADOPT_WS_ID}" --arg project "${PROJECT_ID}"
else
  case_run 'POST /workspaces/{id}/adopt-existing' false
fi

ADOPT_APP_NAME="kumctl-e2e-adopt-application-${suffix}"
kubectl --context "${HUB_CONTEXT}" apply -f - >/dev/null <<YAML
apiVersion: apps.kumquat.io/v1alpha1
kind: Application
metadata:
  name: ${ADOPT_APP_NAME}
  namespace: ${WORKSPACE_NAMESPACE}
spec:
  workload:
    apiVersion: apps/v1
    kind: Deployment
  replicas: 1
  template:
    metadata:
      labels: {e2e: kumctl-adopt}
    spec:
      containers:
      - name: app
        image: nginx:1.27-alpine
YAML
ADOPT_APP_ID="$(await_resource_id applications "${ADOPT_APP_NAME}" 2>/dev/null || true)"
if [[ -n "${ADOPT_APP_ID}" ]]; then
  ADOPT_APP_FILE="${TMP_DIR}/adopt-application.json"; write_json "${ADOPT_APP_FILE}" "{\"workspaceId\":\"${WORKSPACE_ID}\"}"
  case_run 'POST /applications/{id}/adopt-existing' run_cli adopt applications "${ADOPT_APP_ID}" --file "${ADOPT_APP_FILE}" --wait
  assert_json 'adopt applications --wait final state' '.state == "succeeded" and (.id | type == "string" and length > 0)'
  case_run 'read adopted applications' run_cli get applications "${ADOPT_APP_ID}"
  assert_json 'adopted application workspace' '.id == $id and .parentId == $workspace' --arg id "${ADOPT_APP_ID}" --arg workspace "${WORKSPACE_ID}"
else
  case_run 'POST /applications/{id}/adopt-existing' false
fi

# The API discovers only agent-registered Edge clusters. Create one with a
# deliberately non-sensitive test Secret so the cluster read/adopt/addon routes
# have a real Engine object to exercise; the EXIT trap removes both fixtures.
kubectl --context "${HUB_CONTEXT}" -n "${NAMESPACE}" create secret generic "${EDGE_CLUSTER_NAME}-credentials" \
  --from-literal=token=e2e-token --from-literal=caData=e2e-ca --dry-run=client -o yaml | \
  kubectl --context "${HUB_CONTEXT}" -n "${NAMESPACE}" apply -f - >/dev/null
kubectl --context "${HUB_CONTEXT}" apply -f - >/dev/null <<YAML
apiVersion: storage.kumquat.io/v1alpha1
kind: ManagedCluster
metadata:
  name: ${EDGE_CLUSTER_NAME}
  labels:
    kumquat.io/registration-source: agent
spec:
  connectionMode: Edge
  apiServer: https://127.0.0.1:6443
  secretRef:
    name: ${EDGE_CLUSTER_NAME}-credentials
YAML
CLUSTER_ID="$(await_resource_id clusters "${EDGE_CLUSTER_NAME}" 2>/dev/null || true)"
case_run 'GET /clusters' run_cli list clusters
if [[ -n "${CLUSTER_ID}" ]]; then
  case_run 'GET /clusters/{id}' run_cli get clusters "${CLUSTER_ID}"
  assert_json 'self-registered cluster awaits adoption' '.id == $id and .name == $name and .source == "agent" and .state == "discovered" and .observed.cluster.connectionMode == "Edge"' --arg id "${CLUSTER_ID}" --arg name "${EDGE_CLUSTER_NAME}"
  case_run 'POST /clusters/{id}/adopt' run_cli adopt clusters "${CLUSTER_ID}" --wait
  assert_json 'adopt cluster --wait final state' '.state == "succeeded" and (.id | type == "string" and length > 0)'
  case_run 'GET /clusters/{id}/addons' run_cli --addons get cluster "${CLUSTER_ID}"
  ADDONS_FILE="${TMP_DIR}/cluster-addons.json"; write_json "${ADDONS_FILE}" '{"addons":[{"name":"kruise-rollout","enabled":false,"config":{"namespace":"kumctl-e2e-rollout"}}]}'
  case_run 'PUT /clusters/{id}/addons' run_cli --file "${ADDONS_FILE}" --addons update cluster "${CLUSTER_ID}"
  case_run 'read updated cluster addons' run_cli get clusters "${CLUSTER_ID}" --addons
  assert_json 'addon config roundtrip' '[.addons[] | select(.name == "kruise-rollout" and (.enabled // false) == false and .config.namespace == "kumctl-e2e-rollout")] | length == 1'
else
  case_run 'GET /clusters/{id}' false
  case_run 'POST /clusters/{id}/adopt' false
  case_run 'GET /clusters/{id}/addons' false
  case_run 'PUT /clusters/{id}/addons' false
fi

case_run 'DELETE /applications/{id}' run_cli delete applications "${APPLICATION_ID}" --wait
assert_json 'delete applications --wait final state' '.state == "succeeded" and (.id | type == "string" and length > 0)'
case_run 'deleted applications returns 404' expect_absent applications "${APPLICATION_ID}"
# Remove the adoption fixtures before deleting their parent workspace. These
# are setup/teardown calls, not additional coverage claims.
if [[ -n "${ADOPT_APP_ID}" ]]; then
  run_cli delete applications "${ADOPT_APP_ID}" >"${TMP_DIR}/cleanup-adopt-app.json" 2>/dev/null || true
  CLEANUP_OPERATION="$(json_get id <"${TMP_DIR}/cleanup-adopt-app.json" 2>/dev/null || true)"; [[ -n "${CLEANUP_OPERATION}" ]] && wait_operation "${CLEANUP_OPERATION}" || true
fi
case_run 'DELETE /workspaces/{id}' run_cli delete workspaces "${WORKSPACE_ID}" --wait
assert_json 'delete workspaces --wait final state' '.state == "succeeded" and (.id | type == "string" and length > 0)'
case_run 'deleted workspaces returns 404' expect_absent workspaces "${WORKSPACE_ID}"
if [[ -n "${ADOPT_WS_ID}" ]]; then
  run_cli delete workspaces "${ADOPT_WS_ID}" >"${TMP_DIR}/cleanup-adopt-workspace.json" 2>/dev/null || true
  CLEANUP_OPERATION="$(json_get id <"${TMP_DIR}/cleanup-adopt-workspace.json" 2>/dev/null || true)"; [[ -n "${CLEANUP_OPERATION}" ]] && wait_operation "${CLEANUP_OPERATION}" || true
fi
case_run 'DELETE /projects/{id}' run_cli delete projects "${PROJECT_ID}"
case_run 'deleted project returns 404' expect_absent projects "${PROJECT_ID}"
if [[ -n "${CHILD_ID}" ]]; then case_run 'DELETE /modules/{id}' run_cli delete modules "${CHILD_ID}"; else case_run 'DELETE /modules/{id}' false; fi
case_run 'DELETE /modules/{id} (root cleanup)' run_cli delete modules "${MODULE_ID}"
case_run 'deleted child module returns 404' expect_absent modules "${CHILD_ID}"
case_run 'deleted root module returns 404' expect_absent modules "${MODULE_ID}"

case_expect_cli_rejection 'excluded auth/register' run_cli auth register
case_expect_cli_rejection 'excluded auth/me' run_cli auth me
case_expect_cli_rejection 'excluded auth/change-password' run_cli auth change-password

write_report
log "completed=${TOTAL} passed=${PASSED} failed=${FAILED} report=${REPORT_FILE}"
[[ "${FAILED}" -eq 0 ]]
