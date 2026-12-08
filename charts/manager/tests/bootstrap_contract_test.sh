#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
assert_absent() {
  local needle=$1
  local content=$2
  if grep -Fq -- "${needle}" <<<"${content}"; then
    printf 'unexpected rendered content: %s\n' "${needle}" >&2
    exit 1
  fi
}

output="$(helm template engine-manager "${ROOT}/charts/manager")"
# Validate references within each rendered object, not just matching names globally.
awk '
function finish() {
  if (kind == "Issuer" && name == "engine-manager-selfsigned") {
    if (!selfsigned) fail("bootstrap issuer must be selfSigned")
    bootstrap++
  }
  if (kind == "Certificate" && name == "engine-manager-ca") {
    if (isca != "true" || secret != "engine-manager-ca" || ref != "engine-manager-selfsigned") fail("CA certificate must use bootstrap issuer and its dedicated CA secret")
    root++
  }
  if (kind == "Issuer" && name == "engine-manager-ca") {
    if (casecret != "engine-manager-ca") fail("CA issuer must reference CA certificate secret")
    issuer++
  }
  if (kind == "Certificate" && name == "engine-manager") {
    if (ref != "engine-manager-ca" || secret != "engine-manager-secret") fail("serving certificate must use CA issuer")
    serving++
  }
  if (kind == "Issuer" && name == "engine-manager") fail("legacy selfSigned issuer name must not be reused")
}
function fail(message) { print message > "/dev/stderr"; failed=1 }
/^---$/ { finish(); kind=""; name=""; selfsigned=0; isca=""; secret=""; ref=""; casecret=""; inref=0 }
/^kind:/ { kind=$2 }
/^  name:/ { name=$2 }
/^  selfSigned:/ { selfsigned=1 }
/^  isCA:/ { isca=$2 }
/^  secretName:/ { secret=$2 }
/^  issuerRef:/ { inref=1 }
/^    name:/ { if (inref) ref=$2 }
/^    secretName:/ { casecret=$2 }
END { finish(); if (bootstrap != 1 || root != 1 || issuer != 1 || serving != 1) fail("incomplete rendered CA trust chain"); exit failed }
' <<<"${output}"

apiservice_output="$(helm template engine-manager "${ROOT}/charts/manager" --namespace kumquat-system --show-only templates/apiservice.yaml)"
grep -Fq 'cert-manager.io/inject-ca-from: "kumquat-system/engine-manager"' <<<"${apiservice_output}" || {
  printf 'APIService must inject trust from the serving Certificate\n' >&2; exit 1
}
assert_absent 'insecureSkipTLSVerify:' "${apiservice_output}"
for legacy in true false; do
  legacy_output="$(helm template engine-manager "${ROOT}/charts/manager" --namespace kumquat-system \
    --set "insecureSkipTLSVerify=${legacy}" --set caBundle=aW52YWxpZA== --show-only templates/apiservice.yaml)"
  assert_absent 'insecureSkipTLSVerify:' "${legacy_output}"
  assert_absent 'caBundle:' "${legacy_output}"
done

# Check operation grants in the Manager role, rather than finding resource names
# in unrelated roles or chart objects. This reads Helm's block-list RBAC output.
manager_roles="$(helm template engine-manager "${ROOT}/charts/manager" --show-only templates/clusterrole.yaml)"
awk '
function check_rule(    g,r,v) {
  if (role != "kumquat:manager") return
  for (g in groups) for (r in resources) for (v in verbs) {
    if (g == "*" || r == "*" || v == "*") {
      print "Manager role must not grant wildcards" > "/dev/stderr"; failed=1; exit 1
    }
    grants[g SUBSEP r SUBSEP v] = 1
  }
}
function require_grants(group,resource,operations,    n,expected,i) {
  n = split(operations, expected, " ")
  for (i=1; i<=n; i++) if (!grants[group SUBSEP resource SUBSEP expected[i]]) {
    print "missing Manager grant: " group "/" resource "/" expected[i] > "/dev/stderr"; failed=1
  }
}
/^---$/ { check_rule(); role=""; section=""; delete groups; delete resources; delete verbs }
/^  name:/ { role=$2 }
/^- apiGroups:/ { check_rule(); delete groups; delete resources; delete verbs; section="groups"; next }
/^  resources:/ { section="resources"; next }
/^  verbs:/ { section="verbs"; next }
/^  - / {
  value=substr($0,5); gsub(/"/, "", value)
  if (section == "groups") groups[value]=1
  if (section == "resources") resources[value]=1
  if (section == "verbs") verbs[value]=1
}
END {
  check_rule()
  require_grants("submariner.io", "servicediscoveries", "get delete")
  require_grants("submariner.io", "submariners", "get list watch create update patch delete")
  require_grants("", "nodes", "get list watch")
  split("create update patch delete deletecollection", nodeWrites, " ")
  for (i in nodeWrites) if (grants["" SUBSEP "nodes" SUBSEP nodeWrites[i]]) {
    print "Manager must not mutate gateway Node labels" > "/dev/stderr"; failed=1
  }
  require_grants("", "resourcequotas", "get list watch create update")
  require_grants("", "limitranges", "get list watch create update")
  require_grants("batch", "jobs", "get list watch create patch delete")
  require_grants("batch", "cronjobs", "get list watch create patch delete")
  require_grants("apps.kruise.io", "clonesets", "get list watch create patch delete")
  require_grants("apps.kruise.io", "statefulsets", "get list watch create patch delete")
  require_grants("policy", "poddisruptionbudgets", "get list watch create update delete")
  require_grants("rollouts.kruise.io", "rollouts", "get list watch create update delete")
  exit failed
}' <<<"${manager_roles}"
assert_absent 'name: kumquat:agent' "${output}"
# Agent RBAC is created per cluster by the bootstrap script, never by the
# chart. (The agent adoption guard names the group only to select requests.)
rbac_output="$(helm template engine-manager "${ROOT}/charts/manager" \
  --show-only templates/clusterrole.yaml --show-only templates/clusterrolebinding.yaml \
  --show-only templates/role.yaml --show-only templates/rolebinding.yaml)"
assert_absent 'system:bootstrappers:engine-agent' "${rbac_output}"
guard_output="$(helm template engine-manager "${ROOT}/charts/manager" --show-only templates/agent-adoption-guard.yaml)"
grep -Fq "request.userInfo.groups.exists(g, g.startsWith('system:bootstrappers:engine-agent:'))" <<<"${guard_output}" || { printf 'agent adoption guard must match only agent requests\n' >&2; exit 1; }
grep -Fq 'resources: [managedclusters]' <<<"${guard_output}" || { printf 'agent adoption guard must not match status updates\n' >&2; exit 1; }
assert_absent 'tunnel.external.example.test' "${output}"
certificate_output="$(helm template engine-manager "${ROOT}/charts/manager" \
  --set 'certificate.externalDNSNames[0]=tunnel.external.example.test' \
  --set 'certificate.externalIPAddresses[0]=192.0.2.10')"
grep -Fq -- '- "tunnel.external.example.test"' <<<"${certificate_output}"
grep -Fq 'ipAddresses:' <<<"${certificate_output}"
grep -Fq -- '- "192.0.2.10"' <<<"${certificate_output}"

agent="$(helm template engine-agent "${ROOT}/charts/agent" \
  --set clustername=edge \
  --set manager.master=https://hub.example.test:6443 \
  --set manager.existingSecret=engine-agent-bootstrap)"
grep -Fq 'name: KUMQUAT_AGENT_BOOTSTRAP_TOKEN_FILE' <<<"${agent}"
grep -Fq 'secretName: "engine-agent-bootstrap"' <<<"${agent}"
assert_absent '--bootstrap-token' "${agent}"
grep -Fq 'path: hub-ca.crt' <<<"${agent}"
grep -Fq 'path: tunnel-ca.crt' <<<"${agent}"
assert_absent 'secretKeyRef:' "${agent}"

default_agent="$(helm template engine-agent "${ROOT}/charts/agent")"
assert_absent 'rollouts.kruise.io' "${default_agent}"
addon_agent="$(helm template engine-agent "${ROOT}/charts/agent" --set addons.enabled=true)"
grep -Fq 'rollouts.kruise.io' <<<"${addon_agent}"
grep -Fq 'resources: ["rollouts"]' <<<"${addon_agent}"

grep -Fq 'system:bootstrappers:engine-agent:${CLUSTER_NAME}' "${ROOT}/charts/manager/scripts/create-bootstrap-secrets.sh"
grep -Fq 'resourceNames: ["${CLUSTER_NAME}"]' "${ROOT}/charts/manager/scripts/create-bootstrap-secrets.sh"
grep -Fq 'TOKEN_TTL_SECONDS="${TOKEN_TTL_SECONDS:-7200}"' "${ROOT}/charts/manager/scripts/create-bootstrap-secrets.sh"
grep -Fq -- '--from-file=hub-ca.crt=' "${ROOT}/charts/manager/scripts/create-bootstrap-secrets.sh"
grep -Fq -- '--from-file=tunnel-ca.crt=' "${ROOT}/charts/manager/scripts/create-bootstrap-secrets.sh"

tmp_dir="$(mktemp -d)"
trap 'rm -rf "${tmp_dir}"' EXIT
mkdir -p "${tmp_dir}/bin"
cat >"${tmp_dir}/ca.cnf" <<'CONF'
[req]
distinguished_name=dn
x509_extensions=ca_extensions
prompt=no
[dn]
CN=temporary-test-CA
[ca_extensions]
basicConstraints=critical,CA:TRUE
keyUsage=critical,keyCertSign,cRLSign
CONF
for ca in current old; do
  openssl req -x509 -newkey rsa:2048 -nodes -days 2 -config "${tmp_dir}/ca.cnf" \
    -subj "/CN=${ca}-test-CA" -keyout "${tmp_dir}/${ca}.key" -out "${tmp_dir}/${ca}.crt" >/dev/null 2>&1
done
openssl req -newkey rsa:2048 -nodes -subj '/CN=serving-test' \
  -keyout "${tmp_dir}/serving.key" -out "${tmp_dir}/serving.csr" >/dev/null 2>&1
for ca in current old; do
  openssl x509 -req -in "${tmp_dir}/serving.csr" -CA "${tmp_dir}/${ca}.crt" -CAkey "${tmp_dir}/${ca}.key" \
    -set_serial 1 -days 1 -out "${tmp_dir}/${ca}-leaf.crt" >/dev/null 2>&1
done
export FAKE_CA_FILE="${tmp_dir}/current.crt" FAKE_OLD_CA_FILE="${tmp_dir}/old.crt"
export FAKE_LEAF_FILE="${tmp_dir}/current-leaf.crt" FAKE_OLD_LEAF_FILE="${tmp_dir}/old-leaf.crt"
cat >"${tmp_dir}/bin/kubectl" <<'SH'
#!/usr/bin/env bash
set -euo pipefail
case " $* " in
  *" get crd managedclusters.storage.kumquat.io "*)
    [[ "${FAKE_FAIL_CRD:-false}" != "true" ]] || exit 1 ;;
  *" config view "*) printf 'aHViLWNh' ;;
  *" get secret bootstrap-token-"*) printf 'edge' ;;
  *" get secret engine-manager-secret "*|*" get secret custom-serving "*)
    [[ "${FAKE_FAIL_TLS:-false}" != "true" ]] || exit 1
    case " $* " in
      *'jsonpath={.data.ca\.crt}'*)
        if [[ "${FAKE_EMPTY_CA:-false}" != true ]]; then
          ca="${FAKE_CA_FILE}"; [[ "${FAKE_MISMATCH_CA:-false}" != true ]] || ca="${FAKE_OLD_CA_FILE}"
          base64 <"${ca}"
        fi ;;
      *'jsonpath={.data.tls\.crt}'*)
        leaf="${FAKE_LEAF_FILE}"; [[ "${FAKE_MISMATCH_CA:-false}" != true && "${FAKE_BAD_LEAF:-false}" != true ]] || leaf="${FAKE_OLD_LEAF_FILE}"
        base64 <"${leaf}" ;;
    esac ;;
  *" get secret engine-manager-ca "*|*" get secret custom-ca "*)
    case " $* " in *'jsonpath={.data.tls\.crt}'*) base64 <"${FAKE_CA_FILE}" ;; esac ;;
  *" apply -f - "*) tee -a "${FAKE_KUBE_LOG}" >/dev/null ;;
  *" create namespace "*) printf '%s\n' 'apiVersion: v1' 'kind: Namespace' 'metadata: {name: kumquat-system}' ;;
  *" create secret generic "*)
    checked=false
    for arg in "$@"; do
      case "${arg}" in
        --from-file=tunnel-ca.crt=*)
          file="${arg#--from-file=tunnel-ca.crt=}"
          expected="${FAKE_CA_FILE}"; [[ "${FAKE_MISMATCH_CA:-false}" != true ]] || expected="${FAKE_OLD_CA_FILE}"
          cmp -s "${file}" "${expected}" || { printf 'bootstrap tunnel trust must be ca.crt, not the leaf certificate\n' >&2; exit 1; }
          checked=true ;;
      esac
    done
    [[ "${checked}" == true ]] || { printf 'missing tunnel CA file\n' >&2; exit 1; }
    printf '%s\n' 'apiVersion: v1' 'kind: Secret' 'metadata: {name: engine-agent-bootstrap}' ;;
  *) printf 'unexpected kubectl invocation: %s\n' "$*" >&2; exit 1 ;;
esac
SH
chmod +x "${tmp_dir}/bin/kubectl"
export FAKE_KUBE_LOG="${tmp_dir}/applied.yaml"
if PATH="${tmp_dir}/bin:${PATH}" FAKE_FAIL_CRD=true HUB_CONTEXT=hub EDGE_CONTEXT=edge CLUSTER_NAME=edge \
  "${ROOT}/charts/manager/scripts/create-bootstrap-secrets.sh" >"${tmp_dir}/missing-crd.out" 2>&1; then
  printf 'bootstrap script accepted a Hub without the ManagedCluster CRD\n' >&2
  exit 1
fi
grep -Fq 'ManagedCluster CRD' "${tmp_dir}/missing-crd.out"
if PATH="${tmp_dir}/bin:${PATH}" FAKE_FAIL_TLS=true HUB_CONTEXT=hub EDGE_CONTEXT=edge CLUSTER_NAME=edge \
  "${ROOT}/charts/manager/scripts/create-bootstrap-secrets.sh" >"${tmp_dir}/missing-tls.out" 2>&1; then
  printf 'bootstrap script accepted a Hub without the manager TLS Secret\n' >&2
  exit 1
fi
grep -Fq 'manager TLS Secret' "${tmp_dir}/missing-tls.out"
if PATH="${tmp_dir}/bin:${PATH}" FAKE_EMPTY_CA=true HUB_CONTEXT=hub EDGE_CONTEXT=edge CLUSTER_NAME=edge \
  "${ROOT}/charts/manager/scripts/create-bootstrap-secrets.sh" >"${tmp_dir}/missing-ca.out" 2>&1; then
  printf 'bootstrap script accepted a TLS Secret without a CA bundle\n' >&2
  exit 1
fi
grep -Fq 'manager TLS CA bundle is not ready' "${tmp_dir}/missing-ca.out" || {
  printf 'bootstrap must reject missing CA before token rotation\n' >&2; exit 1
}
[[ ! -s "${FAKE_KUBE_LOG}" ]] || { printf 'missing CA must not mutate Hub or Edge resources\n' >&2; exit 1; }
if PATH="${tmp_dir}/bin:${PATH}" FAKE_MISMATCH_CA=true HUB_CONTEXT=hub EDGE_CONTEXT=edge CLUSTER_NAME=edge \
  "${ROOT}/charts/manager/scripts/create-bootstrap-secrets.sh" >"${tmp_dir}/mismatch-ca.out" 2>&1; then
  printf 'bootstrap accepted a stale serving CA during an issuer upgrade\n' >&2; exit 1
fi
grep -Fq 'serving CA differs from current manager CA' "${tmp_dir}/mismatch-ca.out"
[[ ! -s "${FAKE_KUBE_LOG}" ]] || { printf 'CA mismatch must not mutate Hub or Edge resources\n' >&2; exit 1; }
if PATH="${tmp_dir}/bin:${PATH}" FAKE_BAD_LEAF=true HUB_CONTEXT=hub EDGE_CONTEXT=edge CLUSTER_NAME=edge \
  "${ROOT}/charts/manager/scripts/create-bootstrap-secrets.sh" >"${tmp_dir}/bad-leaf.out" 2>&1; then
  printf 'bootstrap accepted a serving leaf not signed by the current CA\n' >&2; exit 1
fi
grep -Fq 'serving certificate does not verify against current manager CA' "${tmp_dir}/bad-leaf.out"
[[ ! -s "${FAKE_KUBE_LOG}" ]] || { printf 'invalid serving chain must not mutate Hub or Edge resources\n' >&2; exit 1; }
for run in 1 2; do
  tls_secret=engine-manager-secret; ca_secret=engine-manager-ca
  if [[ "${run}" == 2 ]]; then tls_secret=custom-serving; ca_secret=custom-ca; fi
  PATH="${tmp_dir}/bin:${PATH}" HUB_CONTEXT=hub EDGE_CONTEXT=edge CLUSTER_NAME=edge \
    TUNNEL_TLS_SECRET="${tls_secret}" TUNNEL_CA_SECRET="${ca_secret}" \
    "${ROOT}/charts/manager/scripts/create-bootstrap-secrets.sh" >"${tmp_dir}/run-${run}.out"
done
first_secret="$(sed -n 's/^Rotated Hub Secret: //p' "${tmp_dir}/run-1.out")"
second_secret="$(sed -n 's/^Rotated Hub Secret: //p' "${tmp_dir}/run-2.out")"
[[ -n "${first_secret}" && "${first_secret}" == "${second_secret}" ]]
[[ "$(grep '  token-secret:' "${FAKE_KUBE_LOG}" | sort -u | wc -l | tr -d ' ')" == "2" ]]
