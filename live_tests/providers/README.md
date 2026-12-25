# Native NOCA agent router E2E

Each provider gets a **fresh managed gateway, router process, and native NOCA
sandbox**. The installed `noca-agent` plans and executes a task using its
sandbox-local Bash tool (`task_command`), writes a nonce into a file in its task
workspace, and exits. A separate sandbox exec scores the persisted native task
observations and reads the file independently.

```bash
python3 live_tests/providers/run.py --vm local-mac                    # all three
python3 live_tests/providers/run.py --vm local-mac openai anthropic   # selected providers
python3 live_tests/providers/run.py --vm local-mac nvidia --cli ./noca
```

Requires host Python 3.9+, Go (unless `--cli` is supplied), Docker, Cosign, and access to
the native NOCA agent image. `--agent-image` overrides that image; it must have
the real `noca_agent` package and `task_command` support installed. The sandbox
must support the native agent's Landlock write guard. No custom model loop or
replacement tools are installed by this test.

Prereleases publish versioned image tags without updating `latest`. If `latest`
is unavailable, use a published signed version, for example
`--agent-image ghcr.io/ansygroup/oca:v0.0.1-dev-v6`. Signature verification remains
enabled. For a private GHCR image, provide Docker credentials with package-read
access and keep its signature repository reachable. The NVIDIA test config uses
the public `https://integrate.api.nvidia.com` endpoint; your key must have access
to the configured model.

The runner makes real, billable model requests and destroys its test resources.
Use a clean test account: it refuses an existing managed gateway, tracked
sandboxes, or running router. Prior router/sandbox configuration and the active
OpenShell registration are restored after successful teardown. The local MCP
registry is disabled during the test. Cleanup failure fails the run, stops subsequent providers, and retains
state and an on-disk backup for recovery.

The router listens only on `127.0.0.1:8090`; the container runtime must forward its host alias to host loopback. The managed test router uses fixed `http://host.openshell.internal:8090/v1`. OpenShell authorizes this destination and the supported HTTP paths through the sandbox policy; agents use that URL directly. Port 8090 must be free before the test starts. Upstream URLs remain provider configuration. The inline `NOSONAR` documents the approved host-local HTTP transport.

## Host state backup and recovery

Before modifying host files, the runner creates
`~/.noca/provider-live-backup/` with owner-only `0700` permissions. It saves
`router.yaml`, `router.log`, `router.pid`, `sandboxes.yaml`, and `mcp/servers.yaml`,
preserving their original permissions and recording files that were absent.
The private manifest also records the previous active OpenShell gateway.
Snapshots are prepared in a private temporary directory and published atomically
only when complete. Completed backups are atomically retired before deletion.
A backup-operation lock prevents recovery from deleting an in-progress snapshot;
interrupted preparation/deletion directories are reclaimed on the next backup or
recovery attempt.
Unrelated files, VM registrations, credentials, and caches are not copied or
replaced. Existing directory permissions are left unchanged.

The runner stops its router and uses managed gateway destruction to wait for owned
sandbox cleanup. OpenShell v0.1.4 owns its Docker networking; this runner does not
remove or prune Docker networks. Upload fixtures and the scorer use the writable
`/sandbox/workspace` directory.

The runner then restores
the previous gateway selection and original files, removes test-created files
that were originally absent, and deletes the backup. Restores use atomic file
replacement. If cleanup or restoration fails, both the remaining test state and
backup are retained; another provider run is blocked until recovery completes.

Finish cleanup using the test's built CLI (or a current CLI build), then restore:

```bash
<cli> router stop
<cli> gateway destroy --yes
python3 live_tests/providers/run.py --restore-backup
```

Run only the cleanup commands needed for the retained resources. Restoration
requires no provider keys, VM argument, Docker build, or model calls. It refuses
to overwrite state while a managed gateway, gateway destruction journal,
tracked sandbox, or live router remains. A failed restore can be retried; the
backup is retained until every file and gateway selection is restored.
The backup can contain private configuration: keep it private and do not attach
it to test reports. SIGTERM and Ctrl-C attempt normal cleanup; after a hard
process termination, use the same recovery procedure.

## Credentials

Only `NVIDIA_API_KEY`, `OPENAI_API_KEY`, and `ANTHROPIC_API_KEY` are parsed, as data
without shell execution. Precedence, highest first:

1. Exported environment variables.
2. `.env` in this directory.
3. `../../.env` relative to this directory (the repository root).

Only selected providers require keys. `--env-file /path/to/file` replaces the two
default files. Quoted/plain values, optional `export`, and comments are supported;
shell expansion and multiline values are not. Keys remain on the host in the
router environment and are redacted from captured command logs.

## Agent and scorer

- `configs/*.json` are ordinary router configs. Models: NVIDIA
  `nvidia/nemotron-3.5-lightning-30b-a3b`, OpenAI
  `gpt-6-luna`, Anthropic `claude-sonnet-5-5`. All share `live-test/file-writer`.
- `agent.toml` is the default agent configuration. `configs/openai.toml` supplies
  the same settings plus `reasoning_effort = "none"`, required for function tools
  with `gpt-6-luna` on Chat Completions. The native agent uses its own
  planner/executor, model client, task state, and Bash tool. It sets 20,000 output
  tokens and a 180-second request timeout; other limits use agent defaults.
  Requests follow the installed native agent's API behavior, rather than
  reproducing the sample curl bodies.
- `run.py` provisions through `noca gateway start`, `router provider create`,
  `router route add`, `router start`, and `sandbox create`. It uploads the selected TOML
  under a unique staging name and a nonce-bearing task input using `noca sandbox upload`.
  A scoped OpenShell exec atomically installs the TOML over the packaged config
  inside the fresh test sandbox; public uploads retain their no-overwrite guard.
- The task runs through **`noca task start --approve-tools`**, which passes
  the native agent's tool authorization option for this new isolated test task.
  Status polling uses `task status`. All available tools are pre-approved;
  any approval or human-input request fails the test. The wait has a
  1200-second deadline. There is no direct agent-module invocation or private
  task-state access in the test runner.
- `task result`, `task events`, and `task logs` collect native evidence. The
  runner uploads the scorer and captured result/events using `sandbox upload`.
  Configuration installation and the final independent scorer use scoped
  OpenShell exec against the explicitly selected test gateway and sandbox.
- `scorer.py` waits for all native runner PIDs recorded in the task events to
  exit, checks task success and successful local Bash observations, then reads
  the proof file from the observed task workspace. It requires exact nonce bytes
  plus a newline. The task prompt directly supplies the write/read commands and
  asks only for `task_command`; no `local_file` read is required. Final prose alone
  cannot pass.

Pass an existing, unlinked VM registration with `--vm` (for example `local-mac`).
The runner links each fresh sandbox with `noca sandbox link` to satisfy the
unchanged CLI's task-start requirement. It does not provision, start, or destroy
the registered machine. The task asks for sandbox-local tools. Linking supplies the registered
service configuration, but this test does not exercise those services. Sandboxes
are tested sequentially and deleted between providers, releasing the link.

Artifacts go to `test-results/providers/<run-id>/`, including per-provider
`input.json`, `run.json`, a single redacted `commands.log`, rendered `router.json`,
`task-status.json`, `task-result.json`, `task-events.json`, `task-logs.json`, and
`score.json` on successful scoring. `commands.log` records each numbered command,
its stdout/stderr when present, and its exit status (including timeouts). Errors
point to the command number in this file. Public task diagnostics are collected on
failure too. `summary.json` records every provider's outcome. Any failed provider
or teardown makes the runner exit nonzero. Use `--output` to change the destination.
The NVIDIA native-agent fixture uses Nemotron Lightning: MiniMax M3.1 Flash
passed the basic router checks but repeatedly omitted required plan descriptions
in native-agent testing. The direct router smoke below still tests MiniMax.
Provider/model access and compatibility are live assertions; failures never cause
model substitution. Use `--cli` to test an existing CLI build.

Offline runner/scorer contract checks (no models or Docker):

```bash
python3 -B -m unittest discover -s live_tests/providers -p 'test_*.py' -v
```

These checks validate orchestration and scoring, not native-agent live behavior;
that requires running the E2E against real providers.

## Provider translation

The checked-in provider tests use Chat Completions through the managed router.
The CLI sets `profile_model` from the selected router route, and Pydantic AI uses
that profile to select the upstream output-token parameter. Review each provider
configuration before running; model access and supported parameters depend on
the selected endpoint and model.

The Anthropic adapter maps calls to `tool_use`, results to `tool_result`, and
reply calls back to OpenAI `tool_calls`. The runner passes `--approve-tools`
automatically and checks fresh task execution; approval/resume and model switching
require separate scenarios. OpenAI Responses is a separate TOML API choice and
is not exercised by these Chat Completions tests. Anthropic Responses is rejected.

To test NVIDIA routing directly without a VM or sandbox, export `NVIDIA_API_KEY`
and run `NOCA_NVIDIA_LIVE=1 go test ./internal/router -run '^TestNVIDIALiveRouter$' -v -count=1`
from the repository root. This opt-in test calls the default NVIDIA endpoint
through an isolated HTTP router and checks chat, streaming, and tool calls.

The live router test defaults to `minimaxai/minimax-m3.1-flash`. Set
`NOCA_NVIDIA_LIVE_MODEL` to exercise another model authorized for your key.
