#!/usr/bin/env bash
# Controlled cleanup regression: no real API or Kubernetes calls.
set -uo pipefail
SCRIPT="${KUMCTL_CLEANUP_SCRIPT:-$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/e2e_api_test.sh}"
cleanup_definition="$(sed -n '/^cleanup() {$/,/^}$/p' "${SCRIPT}")"
TEST_DIR="$(mktemp -d "${TMPDIR:-/tmp}/kumctl-cleanup-test.XXXXXX")"
trap 'rm -rf "${TEST_DIR}"' EXIT
failures=0
for scenario in absent delete network unauthorized server parse malformed404 original_failure; do
  case_dir="${TEST_DIR}/${scenario}"
  mkdir -p "${case_dir}/tmp"
  (
    TMP_DIR="${case_dir}/tmp" REPORT_FILE="${case_dir}/report"
    ADOPT_APP_ID="" APPLICATION_ID="fixture" ADOPT_WS_ID="" WORKSPACE_ID="" PROJECT_ID=""
    CHILD_ID="" MODULE_ID="" USER_ID="" ADOPT_APP_NAME="" WORKSPACE_NAMESPACE="" ADOPT_WS_NAME=""
    KUMCTL="$(command -v bash)" TOKEN=fixture CLEANUP_FAILED=0 HUB_CONTEXT=fixture NAMESPACE=fixture EDGE_CLUSTER_NAME=fixture
    run_cli() {
      if [[ "$1" == delete ]]; then printf 'delete\n' >>"${case_dir}/calls"; return 0; fi
      case "${scenario}" in
        absent) printf 'API error HTTP 404: Resource not found\n' >&2; return 1 ;;
        delete) return 0 ;;
        network|original_failure) printf 'connection refused\n' >&2; return 1 ;;
        unauthorized) printf 'API error HTTP 401: Unauthorized\n' >&2; return 1 ;;
        server) printf 'API error HTTP 500: Internal failure\n' >&2; return 1 ;;
        parse) printf 'invalid API response (200): malformed\n' >&2; return 1 ;;
        malformed404) printf 'invalid API response (404): malformed\n' >&2; return 1 ;;
      esac
    }
    kubectl() { return 0; }
    write_report() { printf '%s\n' "${CLEANUP_FAILED}" >"${REPORT_FILE}"; }
    eval "${cleanup_definition}"
    if [[ "${scenario}" == original_failure ]]; then (exit 7); else true; fi
    cleanup
  )
  actual=$?
  expected=1
  [[ "${scenario}" == absent || "${scenario}" == delete ]] && expected=0
  [[ "${scenario}" == original_failure ]] && expected=7
  if [[ "${actual}" -ne "${expected}" ]]; then printf 'FAIL %s: exit %s, want %s\n' "${scenario}" "${actual}" "${expected}"; failures=$((failures+1)); continue; fi
  if [[ "${scenario}" == delete ]]; then
    [[ -s "${case_dir}/calls" ]] || { printf 'FAIL delete: no deletion\n'; failures=$((failures+1)); continue; }
  else
    [[ ! -e "${case_dir}/calls" ]] || { printf 'FAIL %s: unexpected deletion\n' "${scenario}"; failures=$((failures+1)); continue; }
  fi
  if [[ "${expected}" -ne 0 ]]; then
    [[ "$(cat "${case_dir}/report")" == 1 ]] && grep -q 'cleanup lookup failed' "${case_dir}/report.cleanup.log" || { printf 'FAIL %s: missing failure evidence\n' "${scenario}"; failures=$((failures+1)); continue; }
  fi
  printf 'PASS %s\n' "${scenario}"
done
[[ "${failures}" -eq 0 ]]
