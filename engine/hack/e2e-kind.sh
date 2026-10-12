#!/usr/bin/env bash
# Isolated Hub/Edge Kind environment for the Go backend E2E suite.
set -euo pipefail
umask 077

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"
HUB_CLUSTER="${HUB_CLUSTER:-kumquat-hub}"
EDGE_CLUSTER="${EDGE_CLUSTER:-${HUB_CLUSTER}-edge}"
CONFIG_DIRECTORY="${E2E_CONFIG_DIRECTORY:-${TMPDIR:-/tmp}/kumquat-e2e-${UID}}"
TEMP_CONFIGS=()

log_info() { printf '[INFO] %s\n' "$1"; }
fail() { printf '[ERROR] %s\n' "$1" >&2; exit 1; }
cleanup_temporary_files() {
    for file in "${TEMP_CONFIGS[@]+${TEMP_CONFIGS[@]}}"; do rm -f "$file"; done
}
trap cleanup_temporary_files EXIT

file_mode() { stat -c '%a' "$1" 2>/dev/null || stat -f '%p' "$1"; }
file_owner() { stat -c '%u' "$1" 2>/dev/null || stat -f '%u' "$1"; }

prepare_config_destination() {
    local destination=$1 directory physical_directory ancestor mode owner
    [[ "$destination" == /* ]] || fail 'E2E kubeconfig paths must be absolute'
    directory="$(dirname "$destination")"
    [[ ! -L "$directory" ]] || fail 'E2E config directory must not be a symlink'
    if [[ ! -e "$directory" ]]; then mkdir -m 700 "$directory"; fi
    [[ -d "$directory" && -O "$directory" ]] || fail 'E2E config directory must be owned by the current user'
    mode="$(file_mode "$directory")"
    (( (8#$mode & 077) == 0 )) || fail 'E2E config directory must be owner-private (mode 700)'
    physical_directory="$(cd "$directory" && pwd -P)"
    # Prevent substitution through writable ancestors. Root-owned sticky /tmp is safe.
    ancestor="$physical_directory"
    while [[ "$ancestor" != / ]]; do
        mode="$(file_mode "$ancestor")"
        owner="$(file_owner "$ancestor")"
        if (( (8#$mode & 022) != 0 )); then
            (( owner == 0 && (8#$mode & 01000) != 0 )) || fail 'E2E config path has an unsafe writable ancestor'
        fi
        ancestor="$(dirname "$ancestor")"
    done
    destination="${physical_directory}/$(basename "$destination")"
    [[ ! -L "$destination" ]] || fail 'E2E kubeconfig destination must not be a symlink'
    if [[ -e "$destination" ]]; then
        [[ -f "$destination" && -O "$destination" ]] || fail 'E2E kubeconfig destination must be a current-user-owned regular file'
        chmod 600 "$destination"
    fi
    printf '%s\n' "$destination"
}

initialize_configs() {
    [[ "$HUB_CLUSTER" =~ ^[a-z0-9][a-z0-9-]*$ && "$EDGE_CLUSTER" =~ ^[a-z0-9][a-z0-9-]*$ ]] || fail 'Invalid Kind cluster name'
    [[ "$HUB_CLUSTER" != "$EDGE_CLUSTER" ]] || fail 'Hub and Edge must be distinct Kind clusters'
    export KUBECONFIG
    export KUMQUAT_E2E_EDGE_KUBECONFIG
    KUBECONFIG="$(prepare_config_destination "${E2E_KUBECONFIG:-${CONFIG_DIRECTORY}/${HUB_CLUSTER}.yaml}")"
    KUMQUAT_E2E_EDGE_KUBECONFIG="$(prepare_config_destination "${KUMQUAT_E2E_EDGE_KUBECONFIG:-${CONFIG_DIRECTORY}/${EDGE_CLUSTER}.yaml}")"
    [[ "$KUBECONFIG" != "$KUMQUAT_E2E_EDGE_KUBECONFIG" ]] || fail 'Hub and Edge kubeconfig destinations must differ'
}

new_temporary_config() {
    temporary_config="$(mktemp "$(dirname "$1")/.kumquat-kubeconfig.XXXXXXXX")"
    TEMP_CONFIGS+=("$temporary_config")
    chmod 600 "$temporary_config"
}

export_config() {
    local cluster=$1 destination=$2
    new_temporary_config "$destination"
    kind get kubeconfig --name "$cluster" > "$temporary_config"
    mv -f "$temporary_config" "$destination"
}

check_prerequisites() {
    for executable in kind kubectl go; do command -v "$executable" >/dev/null || fail "$executable is not installed"; done
}

create_cluster() {
    local cluster=$1 destination=$2
    if kind get clusters 2>/dev/null | grep -qx "$cluster"; then
        log_info "Kind cluster ${cluster} already exists"
    else
        new_temporary_config "$destination"
        if [[ "$cluster" == "$HUB_CLUSTER" ]]; then
            kind create cluster --name "$cluster" --kubeconfig "$temporary_config" --config "${PROJECT_ROOT}/hack/kumquat-hub-kind.yaml"
        else
            kind create cluster --name "$cluster" --kubeconfig "$temporary_config" --image kindest/node:v1.29.2
        fi
    fi
    export_config "$cluster" "$destination"
    kubectl --kubeconfig "$destination" wait --for=condition=Ready nodes --all --timeout=120s
}

create() {
    check_prerequisites
    create_cluster "$HUB_CLUSTER" "$KUBECONFIG"
    create_cluster "$EDGE_CLUSTER" "$KUMQUAT_E2E_EDGE_KUBECONFIG"
    kubectl --kubeconfig "$KUBECONFIG" apply --server-side -f "${PROJECT_ROOT}/config/crd/bases"
    kubectl --kubeconfig "$KUBECONFIG" wait --for=condition=Established crd/applications.apps.kumquat.io crd/managedclusters.storage.kumquat.io --timeout=60s
    kubectl --kubeconfig "$KUBECONFIG" create namespace kumquat-system --dry-run=client -o yaml | kubectl --kubeconfig "$KUBECONFIG" apply -f -
    log_info "Hub/Edge E2E environment ready; run $0 test"
}

test_run() {
    check_prerequisites
    export_config "$HUB_CLUSTER" "$KUBECONFIG"
    export_config "$EDGE_CLUSTER" "$KUMQUAT_E2E_EDGE_KUBECONFIG"
    cd "$PROJECT_ROOT"
    go test -v -tags=e2e ./test/e2e/... -count=1 -timeout=30m
}

delete() {
    for cluster in "$EDGE_CLUSTER" "$HUB_CLUSTER"; do
        if kind get clusters 2>/dev/null | grep -qx "$cluster"; then kind delete cluster --name "$cluster"; fi
    done
    rm -f "$KUBECONFIG" "$KUMQUAT_E2E_EDGE_KUBECONFIG"
}

status_report() {
    for cluster in "$HUB_CLUSTER" "$EDGE_CLUSTER"; do
        if kind get clusters 2>/dev/null | grep -qx "$cluster"; then log_info "$cluster exists"; else log_info "$cluster absent"; fi
    done
}

case "${1:-}" in
    create|test|delete|status) initialize_configs ;;
    *) printf 'Usage: %s <create|test|delete|status>\n' "$0"; exit 1 ;;
esac
case "$1" in
    create) create ;;
    test) test_run ;;
    delete) delete ;;
    status) status_report ;;
esac
