# Live end-to-end tests

These tests exercise real Docker, OpenShell, router, and sandbox resources. They are intentionally separate from `go test ./...` because they require host services, network access, registry credentials, and destructive cleanup.

## Provider router E2E

[`providers/run.py`](providers/README.md) creates a fresh gateway, router, and
native agent sandbox for each of NVIDIA, OpenAI, and Anthropic. The installed
NOCA agent starts through `noca task start`, reads an uploaded input,
and uses its `task_command` Bash tool to write a file. A separate sandbox exec
waits for the agent to exit and scores the exact contents. An existing VM registration satisfies the CLI link requirement;
the task itself uses only sandbox-local tools. Run
`python3 live_tests/providers/run.py --vm local-mac` from a clean
test account; credentials load from the root `.env` or `providers/.env`.

## Managed gateway lifecycle

[`managed_gateway_e2e.sh`](managed_gateway_e2e.sh) validates:

- building and optionally testing the current checkout;
- creation, idempotent start, status, info, stop, and restart of the single managed gateway;
- the pinned OpenShell `v0.1.4` version and manifest-recorded CLI hash;
- rejection of an external name by `noca gateway select`;
- manifest scoping while an unreachable decoy registration is active and hostile `OPENSHELL_GATEWAY`, `OPENSHELL_GATEWAY_ENDPOINT`, and `OPENSHELL_WORKSPACE` values are set;
- sandbox creation with structured identity readback and both installation ownership labels;
- discovery of the generated sandbox name from `sandbox list`;
- sandbox list, status, info, parser editing, MCP synchronization, and task-list scoped runtime paths;
- router provider/route configuration, startup, health, generated sandbox policy, and the sandbox-to-HTTP-router probe;
- individual record-scoped destruction of a second sandbox;
- destruction of a stopped gateway, including restart, deletion of the remaining sandbox, local registry clearing, exact registration removal, and pinned-cache retention.

The test deliberately does **not** link a VM. Consequently it does not run VM link/unlink, persisted task execution, or lite `task send`/`task view` flows.

## Gateway persistence canary

[`cmd/gateway_persistence_live_test.go`](../cmd/gateway_persistence_live_test.go) is a separate, opt-in canary for the restart behavior that `managed_gateway_e2e.sh` does not cover. It creates a sandbox, stops and restarts its gateway, waits beyond OpenShell's 300-second orphan grace period, and confirms that the same OpenShell object and Docker container remain ready. It also verifies that exactly one process holds the gateway database.

The canary requires `lsof`, Cosign, a running Docker daemon exposed through an absolute Unix `DOCKER_HOST`, and a signed native agent image mirrored to ECR with its signatures. AWS mode requires an ECR repository digest; simply tagging a GHCR image with a local name is not sufficient. See [Signed agent setup](../docs/signed-agent.md#aws) for the mirror and registry login requirements. Replace the repository placeholder below with your signed ECR mirror. For example, with Colima:

```bash
export DOCKER_HOST="unix://$HOME/.colima/default/docker.sock"
export DOCKER_CONFIG="${DOCKER_CONFIG:-$HOME/.docker}"
mkdir -p "$HOME/.cache/noca-live-tests"

# Authenticate to the ECR mirror first, then preserve its repository digest.
LIVE_AGENT_REPO='<signed-ecr-agent-repository>'
docker pull "$LIVE_AGENT_REPO:latest"
docker tag "$LIVE_AGENT_REPO:latest" noca-agent:latest
docker image inspect noca-agent:latest

TMPDIR="$HOME/.cache/noca-live-tests" \
  NOCA_LIVE_PERSISTENCE_CANARY=1 AWS_ENV=1 \
  go test -tags live ./cmd \
  -run '^TestLiveGatewayRestartPreservesSandbox$' -v -timeout 12m
```

The ECR image and mirrored signatures must be readable with your Docker credentials. The canary isolates `HOME`; the explicit `DOCKER_CONFIG` preserves the normal credential path. Cached image verification is not offline.

Use the Unix socket for your own Docker daemon if it differs from the Colima example. With Colima, `TMPDIR` must be under a host directory shared into the VM (the home directory is shared by default); macOS's default `/private/var/folders/...` temporary directory is not shared, so Docker would see the OpenShell supervisor executable as an empty directory and fail to start the sandbox. The test creates its temporary `HOME` beneath `TMPDIR`, and its cleanup destroys only the gateway and sandbox created under that isolated home. The canary takes at least five minutes because the grace-period wait is intentional. It is skipped unless `NOCA_LIVE_PERSISTENCE_CANARY=1` is set.

## Safety requirements

The test exits before mutation if it finds any of the following:

- an existing managed gateway manifest;
- a tracked sandbox in `~/.noca/sandboxes.yaml`;
- a live NOCA router process.

You must explicitly acknowledge destructive cleanup:

```bash
NOCA_E2E_DESTROY_ALL=YES ./live_tests/managed_gateway_e2e.sh
```

The script creates two sandboxes. It destroys one individually, then stops and destroys the managed gateway. Gateway destroy permanently deletes the remaining sandbox.

## Prerequisites

- Bash
- a running Docker daemon
- Go
- `jq`
- `curl`
- `python3`
- network access to the pinned OpenShell release and sandbox image sources
- Cosign and access to the native GHCR image and its signature repository; private packages need GitHub Docker credentials

Run from anywhere inside the checkout; the script resolves the repository from its own location. Override it only when necessary:

```bash
REPO=/path/to/NOCA \
NOCA_E2E_DESTROY_ALL=YES \
./live_tests/managed_gateway_e2e.sh
```

## Options

Skip the repository unit tests and lint phase while retaining all live checks:

```bash
RUN_CODE_TESTS=0 \
NOCA_E2E_DESTROY_ALL=YES \
./live_tests/managed_gateway_e2e.sh
```

Include the interactive managed-log TUI smoke test. This additionally requires `expect`:

```bash
RUN_TUI_LOG_SMOKE=1 \
NOCA_E2E_DESTROY_ALL=YES \
./live_tests/managed_gateway_e2e.sh
```

If `golangci-lint` is not installed, the script reports that lint was skipped. All live checks still run.

## State preservation and cleanup

Before testing, the script backs up these files when present:

- `~/.noca/router.yaml`
- `~/.noca/router.log`
- `~/.noca/mcp/servers.yaml`
- `~/.noca/sandboxes.yaml`

An exit trap stops the test router, destroys the gateway and its sandboxes, removes the decoy OpenShell registration, restores the previous active registration when possible, and restores the backed-up files. Installation identity files are removed only when the test created them and no managed gateway remains.

The following caches intentionally remain:

- `~/.noca/openshell/v0.1.4/`, because gateway destroy promises to retain the pinned binary cache;
- pulled Docker image layers;
- extracted sandbox package caches.

If automatic cleanup reports a warning, inspect the retained manifest before taking action:

```bash
cat ~/.noca/openshell/gateway/manifest.yaml
go run . gateway status 2>/dev/null || true
```

Use a freshly built CLI from the checkout to finish cleanup:

```bash
go run . gateway destroy --yes
```

## VM service lifecycle and API checks

`internal/vm/service_lock_live_test.go` is opt-in and uses the real VM registry,
SSH credentials, and CA PEMs from the invoking user's `~/.noca`. It stops and
restarts the selected VM's services and leaves them running. Run only against a
VM whose desktop and browser sessions may be interrupted:

```bash
NOCA_LIFECYCLE_TEST_VM=<vm-name> \
  go test ./internal/vm -run '^TestLiveServiceLifecycle$' -count=1 -v
```

This checks lock contention for all three mutating commands, unlocked status,
lock release after cancellation, repeated start/stop, two restarts, authenticated
HTTPS from the client, and unchanged remote token/PEM hashes. On Linux it also
suspends the owned computer service to exercise forced termination and recovery.
On Windows it verifies that no retry remains and that an expired-owner retry
preserves the healthy service PIDs. Set `NOCA_LIFECYCLE_LOCK_ONLY=1` to test
locking without stopping services.

Additional checks:

```bash
# Creates and cleans up one browser session, captures a screenshot, and runs echo.
NOCA_LIFECYCLE_TEST_VM=<vm-name> \
  go test ./internal/vm -run '^TestLiveServiceAPISmoke$' -count=1 -v

# Windows only: arms a retry, clears it through idempotent start, and verifies
# that retry execution respects another owner and preserves healthy processes.
NOCA_LIFECYCLE_TEST_VM=<windows-vm-name> \
  go test ./internal/vm -run '^TestLiveWindowsRetry$' -count=1 -v
```

These tests are skipped by ordinary `go test ./...` runs unless the opt-in
variable is set. They do not provision or destroy VMs or rotate credentials.
