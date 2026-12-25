#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -Eeuo pipefail
IFS=$'\n\t'

# Destructive live integration test for the managed OpenShell lifecycle.
# Read live_tests/README.md before running.

REPO="${REPO:-$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)}"
NOCA_DIR="${HOME}/.noca"
MANIFEST="${NOCA_DIR}/openshell/gateway/manifest.yaml"
SANDBOX_REGISTRY="${NOCA_DIR}/sandboxes.yaml"
INSTALLATION_ID="${NOCA_DIR}/installation-id"
INSTALLATION_LOCK="${NOCA_DIR}/.installation-id.lock"
ROUTER_CONFIG="${NOCA_DIR}/router.yaml"
ROUTER_PID="${NOCA_DIR}/router.pid"
ROUTER_LOG="${NOCA_DIR}/router.log"
ROUTER_PORT=8090
MCP_REGISTRY="${NOCA_DIR}/mcp/servers.yaml"
RUN_CODE_TESTS="${RUN_CODE_TESTS:-1}"
RUN_TUI_LOG_SMOKE="${RUN_TUI_LOG_SMOKE:-0}"

log() { printf '\n==> %s\n' "$*"; }
die() { printf '\nERROR: %s\n' "$*" >&2; exit 1; }
require_command() {
    local command_name="$1"
    command -v "${command_name}" >/dev/null 2>&1 || die "required command not found: ${command_name}"
}

expect_failure() {
    local description="$1"
    shift
    if "$@" >"${TMP_ROOT}/expected-failure.log" 2>&1; then
        cat "${TMP_ROOT}/expected-failure.log" >&2
        die "${description}: command unexpectedly succeeded"
    fi
    log "Expected failure confirmed: ${description}"
    sed -n '1,20p' "${TMP_ROOT}/expected-failure.log"
}

manifest_value() {
    local key="$1"
    awk -v wanted="${key}:" '
        $1 == wanted {
            sub(/^[^:]+:[[:space:]]*/, "")
            gsub(/^"|"$/, "")
            print
            exit
        }
    ' "${MANIFEST}"
}

sha256_file() {
    local file_path="$1"
    if command -v sha256sum >/dev/null 2>&1; then
        sha256sum "${file_path}" | awk '{print $1}'
    else
        shasum -a 256 "${file_path}" | awk '{print $1}'
    fi
}

active_gateway() {
    "${OS_BIN}" gateway list --output json |
        jq -r '
            if type == "array" then . else (.gateways // []) end
            | .[]
            | select(.active == true)
            | .name
        ' |
        sed -n '1p'
}

assert_decoy_active() {
    local active
    active="$(active_gateway)"
    [[ "${active}" == "${DECOY}" ]] ||
        die "active gateway changed: got ${active:-<none>}, want ${DECOY}"
}

# These hostile defaults prove that command-line scope injected by NOCA
# wins over both the arbitrary active registration and OpenShell environment.
scoped_cli() {
    OPENSHELL_GATEWAY="${DECOY}" \
    OPENSHELL_GATEWAY_ENDPOINT="http://127.0.0.1:9" \
    OPENSHELL_WORKSPACE="intentionally-wrong-workspace" \
        "${CLI}" "$@"
}

restore_file() {
    local destination="$1"
    local backup="$2"
    local existed="$3"
    if [[ "${existed}" == "1" ]]; then
        mkdir -p "$(dirname "${destination}")"
        cp -p "${backup}" "${destination}"
    else
        rm -f -- "${destination}"
    fi
}

assert_manifest_binary_hash() {
    local cli_path recorded actual
    cli_path="$(manifest_value cli_path)"
    recorded="$(manifest_value cli_sha256)"
    [[ -x "${cli_path}" ]] || die "manifest CLI is unavailable: ${cli_path}"
    actual="$(sha256_file "${cli_path}")"
    [[ "${actual}" == "${recorded}" ]] ||
        die "manifest CLI hash drift: actual=${actual}, recorded=${recorded}"
}

TMP_ROOT="$(mktemp -d "${TMPDIR:-/tmp}/noca-e2e.XXXXXX")"
CLI="${TMP_ROOT}/noca"

ROUTER_CONFIG_EXISTED=0
ROUTER_LOG_EXISTED=0
MCP_REGISTRY_EXISTED=0
SANDBOX_REGISTRY_EXISTED=0
INSTALLATION_ID_EXISTED=0
INSTALLATION_LOCK_EXISTED=0
STATE_BACKED_UP=0
E2E_OWNS_GATEWAY=0
GATEWAY_DESTROYED=0
ROUTER_STARTED=0
DECOY_CREATED=0
ORIGINAL_ACTIVE=""
OS_BIN=""
GW=""
EP=""
DECOY="noca-e2e-decoy-$$"

cleanup() {
    local rc=$?
    trap - EXIT INT TERM
    set +e
    printf '\n==> Cleanup starting (exit status %d)\n' "${rc}" >&2

    if [[ "${ROUTER_STARTED}" == "1" ]]; then
        "${CLI}" router stop >/dev/null 2>&1 || true
    fi
    if [[ "${E2E_OWNS_GATEWAY}" == "1" &&
          "${GATEWAY_DESTROYED}" != "1" && -f "${MANIFEST}" ]]; then
        "${CLI}" gateway destroy --yes >/dev/null 2>&1 ||
            printf 'WARNING: automatic gateway cleanup failed; inspect %s\n' "${MANIFEST}" >&2
    fi
    if [[ "${DECOY_CREATED}" == "1" && -n "${OS_BIN}" && -x "${OS_BIN}" ]]; then
        "${OS_BIN}" gateway remove "${DECOY}" >/dev/null 2>&1 || true
    fi
    if [[ -n "${ORIGINAL_ACTIVE}" && -n "${OS_BIN}" && -x "${OS_BIN}" ]]; then
        "${OS_BIN}" gateway select "${ORIGINAL_ACTIVE}" >/dev/null 2>&1 || true
    fi

    if [[ "${STATE_BACKED_UP}" == "1" ]]; then
        restore_file "${ROUTER_CONFIG}" "${TMP_ROOT}/router.yaml.original" "${ROUTER_CONFIG_EXISTED}"
        restore_file "${ROUTER_LOG}" "${TMP_ROOT}/router.log.original" "${ROUTER_LOG_EXISTED}"
        restore_file "${MCP_REGISTRY}" "${TMP_ROOT}/mcp-servers.yaml.original" "${MCP_REGISTRY_EXISTED}"
        restore_file "${SANDBOX_REGISTRY}" "${TMP_ROOT}/sandboxes.yaml.original" "${SANDBOX_REGISTRY_EXISTED}"

        if [[ ! -f "${MANIFEST}" ]]; then
            [[ "${INSTALLATION_ID_EXISTED}" == "1" ]] || rm -f -- "${INSTALLATION_ID}"
            [[ "${INSTALLATION_LOCK_EXISTED}" == "1" ]] || rm -f -- "${INSTALLATION_LOCK}"
        fi
    fi
    rm -rf -- "${TMP_ROOT}"
    printf '==> Cleanup finished\n' >&2
    exit "${rc}"
}

trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

[[ "${NOCA_E2E_DESTROY_ALL:-}" == "YES" ]] ||
    die "set NOCA_E2E_DESTROY_ALL=YES to acknowledge destructive cleanup"

for command in go jq docker curl python3 awk grep sed; do
    require_command "${command}"
done

cd "${REPO}"
[[ -f go.mod ]] || die "REPO does not contain go.mod: ${REPO}"

log "Safety preflight"
[[ ! -f "${MANIFEST}" ]] ||
    die "a managed gateway already exists; this clean-state test refuses to destroy it"
if [[ -s "${SANDBOX_REGISTRY}" ]] &&
   grep -Eq '^[[:space:]]*-[[:space:]]+id:' "${SANDBOX_REGISTRY}"; then
    die "tracked sandboxes already exist in ${SANDBOX_REGISTRY}"
fi
if [[ -s "${ROUTER_PID}" ]]; then
    EXISTING_PID="$(tr -cd '0-9' <"${ROUTER_PID}")"
    if [[ -n "${EXISTING_PID}" ]] && kill -0 "${EXISTING_PID}" 2>/dev/null; then
        die "router is already running with PID ${EXISTING_PID}"
    fi
fi
python3 - <<'PY' || die "fixed router port 8090 is unavailable; stop its owner before running this test"
import socket
with socket.socket() as listener:
    listener.bind(("0.0.0.0", 8090))
PY
docker info >/dev/null

if [[ -e "${ROUTER_CONFIG}" ]]; then
    ROUTER_CONFIG_EXISTED=1
    cp -p "${ROUTER_CONFIG}" "${TMP_ROOT}/router.yaml.original"
fi
if [[ -e "${ROUTER_LOG}" ]]; then
    ROUTER_LOG_EXISTED=1
    cp -p "${ROUTER_LOG}" "${TMP_ROOT}/router.log.original"
fi
if [[ -e "${MCP_REGISTRY}" ]]; then
    MCP_REGISTRY_EXISTED=1
    cp -p "${MCP_REGISTRY}" "${TMP_ROOT}/mcp-servers.yaml.original"
fi
if [[ -e "${SANDBOX_REGISTRY}" ]]; then
    SANDBOX_REGISTRY_EXISTED=1
    cp -p "${SANDBOX_REGISTRY}" "${TMP_ROOT}/sandboxes.yaml.original"
fi
[[ -e "${INSTALLATION_ID}" ]] && INSTALLATION_ID_EXISTED=1
[[ -e "${INSTALLATION_LOCK}" ]] && INSTALLATION_LOCK_EXISTED=1
STATE_BACKED_UP=1

PRE_OS_BIN=""
if [[ -d "${NOCA_DIR}/openshell/v0.1.4" ]]; then
    PRE_OS_BIN="$(find "${NOCA_DIR}/openshell/v0.1.4" -name openshell -perm -111 -print 2>/dev/null | sed -n '1p')"
fi
[[ -n "${PRE_OS_BIN}" ]] || PRE_OS_BIN="$(command -v openshell || true)"
if [[ -n "${PRE_OS_BIN}" && -x "${PRE_OS_BIN}" ]]; then
    ORIGINAL_ACTIVE="$(
        "${PRE_OS_BIN}" gateway list --output json 2>/dev/null |
            jq -r 'if type == "array" then . else (.gateways // []) end | .[] | select(.active == true) | .name' 2>/dev/null |
            sed -n '1p'
    )"
fi

# Make MCP synchronization deterministic. Cleanup restores the original file.
rm -f -- "${MCP_REGISTRY}"

log "Build the current checkout"
go build -o "${CLI}" .
"${CLI}" version
if [[ "${RUN_CODE_TESTS}" == "1" ]]; then
    log "Run repository tests"
    go test ./...
    if command -v golangci-lint >/dev/null 2>&1; then
        golangci-lint run
    else
        log "golangci-lint is not installed; skipping lint"
    fi
fi

log "Create a fresh managed gateway"
E2E_OWNS_GATEWAY=1
"${CLI}" --output json gateway start >"${TMP_ROOT}/gateway-start.json"
GW="$(jq -r '.gateway' "${TMP_ROOT}/gateway-start.json")"
EP="$(jq -r '.server' "${TMP_ROOT}/gateway-start.json")"
jq -e --arg gw "${GW}" --arg ep "${EP}" '
    .gateway == $gw and .server == $ep and .status == "connected" and
    .ownership == "owned" and .lifecycle == "running" and
    ((.version | ltrimstr("v")) == "0.1.4")
' "${TMP_ROOT}/gateway-start.json" >/dev/null || die "gateway start contract failed"
[[ "${GW}" == noca-* ]] || die "unexpected gateway name: ${GW}"
[[ "$(manifest_value ownership)" == "owned" ]] || die "manifest ownership is not owned"
[[ "$(manifest_value name)" == "${GW}" ]] || die "manifest name mismatch"
[[ "$(manifest_value endpoint)" == "${EP}" ]] || die "manifest endpoint mismatch"
OS_BIN="$(manifest_value cli_path)"
"${OS_BIN}" --version | grep -Eq '(^|[[:space:]])v?0\.1\.4$' || die "wrong OpenShell version"
assert_manifest_binary_hash

log "Verify idempotent start and stop/restart"
"${CLI}" --output json gateway start >"${TMP_ROOT}/gateway-start-again.json"
jq -e --arg gw "${GW}" --arg ep "${EP}" '.gateway == $gw and .server == $ep' \
    "${TMP_ROOT}/gateway-start-again.json" >/dev/null || die "repeated start changed gateway identity"
"${CLI}" --output json gateway stop >"${TMP_ROOT}/gateway-stop.json"
jq -e '.status == "stopped" and .lifecycle == "stopped"' "${TMP_ROOT}/gateway-stop.json" >/dev/null || die "gateway stop failed"
"${CLI}" --output json gateway status >"${TMP_ROOT}/gateway-stopped-status.json"
jq -e '.status == "stopped"' "${TMP_ROOT}/gateway-stopped-status.json" >/dev/null || die "stopped status failed"
"${CLI}" --output json gateway start >"${TMP_ROOT}/gateway-restart.json"
jq -e --arg gw "${GW}" '.gateway == $gw and .status == "connected"' "${TMP_ROOT}/gateway-restart.json" >/dev/null || die "gateway restart failed"

log "Create and select an unreachable decoy registration"
"${OS_BIN}" gateway add "http://127.0.0.1:9" --local --name "${DECOY}"
DECOY_CREATED=1
"${OS_BIN}" gateway select "${DECOY}"
assert_decoy_active
expect_failure "noca gateway select rejects external names" "${CLI}" gateway select "${DECOY}"
scoped_cli --output json gateway status >"${TMP_ROOT}/gateway-status.json"
scoped_cli --output json gateway info >"${TMP_ROOT}/gateway-info.json"
for file in gateway-status.json gateway-info.json; do
    if ! jq -e --arg gw "${GW}" --arg ep "${EP}" '.gateway == $gw and .server == $ep and .status == "connected"' \
        "${TMP_ROOT}/${file}" >/dev/null; then
        printf 'Unexpected %s output:\n' "${file}" >&2
        jq . "${TMP_ROOT}/${file}" >&2 || sed -n '1,40p' "${TMP_ROOT}/${file}" >&2
        die "${file} followed the decoy"
    fi
done
assert_decoy_active

log "Confirm the managed gateway starts empty"
scoped_cli --output json sandbox list >"${TMP_ROOT}/sandbox-list-empty.json"
jq -e '.sandboxes | length == 0' "${TMP_ROOT}/sandbox-list-empty.json" >/dev/null || die "fresh gateway is not empty"

log "Create the primary unlinked sandbox"
scoped_cli --output json sandbox create >"${TMP_ROOT}/sandbox-create.json" 2>"${TMP_ROOT}/sandbox-create.progress"
cat "${TMP_ROOT}/sandbox-create.progress"
scoped_cli --output json sandbox list >"${TMP_ROOT}/sandbox-list-one.json"
jq -e '.sandboxes | length == 1' "${TMP_ROOT}/sandbox-list-one.json" >/dev/null || die "expected one sandbox"
SB="$(jq -r '.sandboxes[0].name' "${TMP_ROOT}/sandbox-list-one.json")"
[[ -n "${SB}" && "${SB}" != "null" ]] || die "sandbox list did not contain a name"
printf 'Discovered sandbox name from list: %s\n' "${SB}"
jq -e --arg sb "${SB}" --arg gw "${GW}" --arg ep "${EP}" '
    .sandboxes[0].name == $sb and .sandboxes[0].id == $sb and
    .sandboxes[0].gateway == $gw and .sandboxes[0].gateway_endpoint == $ep and
    .sandboxes[0].workspace == "default" and
    (.sandboxes[0].openshell_object_id | length > 0) and
    .sandboxes[0].state == "ready" and ((.sandboxes[0].linked_vm // "") == "")
' "${TMP_ROOT}/sandbox-list-one.json" >/dev/null || die "sandbox binding is incomplete"

log "Verify live identity and ownership labels"
"${OS_BIN}" --gateway "${GW}" --gateway-endpoint "${EP}" --workspace default \
    sandbox get "${SB}" --output json >"${TMP_ROOT}/live-sandbox.json"
INSTALLATION_VALUE="$(tr -d '[:space:]' <"${INSTALLATION_ID}")"
OBJECT_ID="$(jq -r '.sandboxes[0].openshell_object_id' "${TMP_ROOT}/sandbox-list-one.json")"
jq -e --arg sb "${SB}" --arg oid "${OBJECT_ID}" --arg installation "${INSTALLATION_VALUE}" '
    (.sandbox // .) as $s |
    $s.name == $sb and $s.id == $oid and $s.workspace == "default" and
    (($s.phase | ascii_downcase) == "ready") and
    $s.labels["noca.nvidia.com/managed-by"] == "noca-cli" and
    $s.labels["noca.nvidia.com/installation-id"] == $installation
' "${TMP_ROOT}/live-sandbox.json" >/dev/null || die "live ownership identity mismatch"

log "Exercise record-scoped sandbox consumers"
scoped_cli --output json sandbox status "${SB}" >"${TMP_ROOT}/sandbox-status.json"
scoped_cli --output json sandbox info "${SB}" >"${TMP_ROOT}/sandbox-info.json"
jq -e --arg sb "${SB}" '.sandbox.name == $sb and .sandbox.state == "ready"' "${TMP_ROOT}/sandbox-status.json" >/dev/null || die "sandbox status failed"
jq -e --arg gw "${GW}" '.sandbox.gateway == $gw and .sandbox.workspace == "default"' "${TMP_ROOT}/sandbox-info.json" >/dev/null || die "sandbox info scope failed"
scoped_cli sandbox edit "${SB}" --parser
scoped_cli --output json sandbox info "${SB}" >"${TMP_ROOT}/parser-on.json"
jq -e '.sandbox.parser_enabled == true' "${TMP_ROOT}/parser-on.json" >/dev/null || die "parser enable failed"
scoped_cli sandbox edit "${SB}" --no-parser
scoped_cli --output json sandbox info "${SB}" >"${TMP_ROOT}/parser-off.json"
jq -e '.sandbox.parser_enabled == false' "${TMP_ROOT}/parser-off.json" >/dev/null || die "parser disable failed"
scoped_cli sandbox mcp sync "${SB}"
scoped_cli task list "${SB}" >"${TMP_ROOT}/task-list.json"
jq -e '.' "${TMP_ROOT}/task-list.json" >/dev/null || die "task list returned invalid JSON"
assert_decoy_active

if [[ "${RUN_TUI_LOG_SMOKE}" == "1" ]]; then
    require_command expect
    log "Smoke-test the interactive managed log viewer"
    "${OS_BIN}" --gateway "${GW}" --gateway-endpoint "${EP}" --workspace default \
        sandbox exec --name "${SB}" --no-tty --timeout 15 -- sh -lc \
        'mkdir -p /sandbox/logs && printf "noca-e2e-log\n" >> /sandbox/logs/run_with_harness.log'
    E2E_CLI="${CLI}" E2E_SB="${SB}" \
    OPENSHELL_GATEWAY="${DECOY}" OPENSHELL_GATEWAY_ENDPOINT="http://127.0.0.1:9" \
    OPENSHELL_WORKSPACE="intentionally-wrong-workspace" expect <<'EXPECT_SCRIPT'
set timeout 20
spawn $env(E2E_CLI) sandbox log $env(E2E_SB)
after 3000
catch {send -- "q"}
expect eof
set result [wait]
exit [lindex $result 3]
EXPECT_SCRIPT
    assert_decoy_active
else
    log "Skipping TUI log smoke; set RUN_TUI_LOG_SMOKE=1 to enable"
fi

log "Create a deterministic temporary router configuration"
mkdir -p "${NOCA_DIR}"
cat >"${ROUTER_CONFIG}" <<EOF_ROUTER
listen: ":${ROUTER_PORT}"
public_url: "http://host.openshell.internal:${ROUTER_PORT}/v1"
routes: {}
providers: {}
EOF_ROUTER
chmod 600 "${ROUTER_CONFIG}"

log "Exercise router provider/route configuration"
"${CLI}" router provider create --name e2e-local --type local --base-url http://127.0.0.1:9/v1
"${CLI}" router route add --alias e2e/default --provider e2e-local --model e2e-model --capability chat --timeout 15
"${CLI}" --output json router provider list >"${TMP_ROOT}/router-providers.json"
"${CLI}" --output json router route list >"${TMP_ROOT}/router-routes.json"
jq -e '.providers | any(.name == "e2e-local" and .type == "local")' "${TMP_ROOT}/router-providers.json" >/dev/null || die "router provider missing"
jq -e '.routes | any(.alias == "e2e/default" and .provider == "e2e-local" and .timeout == 15)' "${TMP_ROOT}/router-routes.json" >/dev/null || die "router route missing"

log "Start and probe the router while the decoy remains active"
scoped_cli router start
ROUTER_STARTED=1
for ((attempt = 1; attempt <= 30; attempt++)); do
    if "${CLI}" --output json router status >"${TMP_ROOT}/router-status.json" 2>/dev/null &&
       jq -e '.healthy == true' "${TMP_ROOT}/router-status.json" >/dev/null; then
        break
    fi
    sleep 0.5
done
jq -e --arg listen ":${ROUTER_PORT}" '.healthy == true and .listen == $listen and .routes == 1 and .providers == 1' \
    "${TMP_ROOT}/router-status.json" >/dev/null || die "router did not become healthy"
curl -fsS "http://127.0.0.1:${ROUTER_PORT}/health" >"${TMP_ROOT}/router-health.json"
jq -e '.routes == 1' "${TMP_ROOT}/router-health.json" >/dev/null || die "router health failed"
assert_decoy_active
scoped_cli router probe "${SB}" | tee "${TMP_ROOT}/router-probe.log"
grep -Fq 'OK: sandbox -> host-local router -> probe response received' "${TMP_ROOT}/router-probe.log" || die "router probe failed"
assert_decoy_active
assert_manifest_binary_hash

log "Create and individually destroy a second sandbox"
scoped_cli --output json sandbox create >"${TMP_ROOT}/sandbox-create-two.json" 2>"${TMP_ROOT}/sandbox-create-two.progress"
cat "${TMP_ROOT}/sandbox-create-two.progress"
scoped_cli --output json sandbox list >"${TMP_ROOT}/sandbox-list-two.json"
jq -e '.sandboxes | length == 2' "${TMP_ROOT}/sandbox-list-two.json" >/dev/null || die "expected two sandboxes"
SB2="$(jq -r --arg first "${SB}" '.sandboxes[] | select(.name != $first) | .name' "${TMP_ROOT}/sandbox-list-two.json")"
[[ -n "${SB2}" && "${SB2}" != "null" ]] || die "second sandbox was not found"
scoped_cli --output json sandbox destroy "${SB2}" >"${TMP_ROOT}/sandbox-destroy-two.json"
jq -e --arg sb "${SB2}" '.sandbox.id == $sb and .sandbox.state == "destroyed"' "${TMP_ROOT}/sandbox-destroy-two.json" >/dev/null || die "individual destroy failed"
scoped_cli --output json sandbox list >"${TMP_ROOT}/sandbox-list-after-destroy.json"
jq -e --arg sb "${SB}" '(.sandboxes | length == 1) and .sandboxes[0].name == $sb' "${TMP_ROOT}/sandbox-list-after-destroy.json" >/dev/null || die "wrong sandbox remained"
assert_decoy_active

log "Stop router"
"${CLI}" router stop
ROUTER_STARTED=0
"${CLI}" --output json router status >"${TMP_ROOT}/router-stopped.json"
jq -e '.healthy == false' "${TMP_ROOT}/router-stopped.json" >/dev/null || die "router still reports healthy"

log "Stop then destroy the gateway and its remaining sandbox"
"${CLI}" --output json gateway stop >"${TMP_ROOT}/gateway-stop-before-destroy.json"
jq -e '.status == "stopped" and .lifecycle == "stopped"' "${TMP_ROOT}/gateway-stop-before-destroy.json" >/dev/null || die "gateway stop failed"
"${OS_BIN}" gateway select "${DECOY}"
assert_decoy_active
"${CLI}" --output json gateway destroy --yes >"${TMP_ROOT}/gateway-destroy.json"
jq -e --arg gw "${GW}" '.gateway == $gw and .destroyed == true' "${TMP_ROOT}/gateway-destroy.json" >/dev/null || die "gateway destroy failed"
GATEWAY_DESTROYED=1

[[ ! -e "${MANIFEST}" ]] || die "manifest remains after destroy"
[[ ! -d "${NOCA_DIR}/openshell/gateway" ]] || die "gateway state remains after destroy"
[[ -d "${NOCA_DIR}/openshell/v0.1.4" ]] || die "pinned cache was not retained"
if [[ -s "${SANDBOX_REGISTRY}" ]] && grep -Eq '^[[:space:]]*-[[:space:]]+id:' "${SANDBOX_REGISTRY}"; then
    die "sandbox registry was not cleared"
fi
"${OS_BIN}" gateway list --output json >"${TMP_ROOT}/gateways-after-destroy.json"
jq -e --arg gw "${GW}" '
    (if type == "array" then . else (.gateways // []) end | map(select(.name == $gw)) | length) == 0
' "${TMP_ROOT}/gateways-after-destroy.json" >/dev/null || die "managed registration remains"
jq -e --arg decoy "${DECOY}" '
    (if type == "array" then . else (.gateways // []) end | any(.name == $decoy))
' "${TMP_ROOT}/gateways-after-destroy.json" >/dev/null || die "destroy removed the unrelated decoy"

log "Remove the decoy and restore the prior active registration"
"${OS_BIN}" gateway remove "${DECOY}"
DECOY_CREATED=0
if [[ -n "${ORIGINAL_ACTIVE}" ]]; then
    "${OS_BIN}" gateway select "${ORIGINAL_ACTIVE}" || true
fi

log "END-TO-END TEST PASSED"
printf 'Managed gateway: %s\nPrimary sandbox: %s\nIndividually destroyed sandbox: %s\nRouter port: %s\n' \
    "${GW}" "${SB}" "${SB2}" "${ROUTER_PORT}"
