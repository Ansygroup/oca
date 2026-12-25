# Codex agent

Codex 0.162.1 executes tasks over the **same Store implementation and SQLite
schema as noca-agent**. See [the shared contract](HARNESS_PARITY_SPEC.md).

## Build

From the NOCA repository root, enter this directory and build against the pinned
NOCA v0.0.1 release image:

```bash
cd 3p_agents/codex
docker build -t noca-codex:local .
```

The default base digest matches the NOCA v0.0.1 release manifest for Linux
ARM64 and AMD64. Override `NOCA_BASE_IMAGE` only with a compatible NOCA image.
Use `--platform linux/amd64` or `--platform linux/arm64` to build for a specific
architecture. With a Docker image store that supports multiple platforms, load
both architectures under one local tag:

```bash
docker buildx build --platform linux/arm64,linux/amd64 --load \
  -t noca-codex:local .
```

Codex uses this local image only; it is not published to a container registry.

Verify the installed image and all harness tests (test dependencies live only in
a disposable container):

```bash
bash scripts/verify-image.sh noca-codex:local
PLATFORM=linux/amd64 bash scripts/verify-image.sh noca-codex:local
```

For local Python development, install the native package first:

```bash
python -m pip install -e ../../agent -e '.[test]'
python -m pytest tests -q
```

## CLI integration

With the NOCA CLI built or installed from this checkout:

```bash
noca sandbox create --codex --name codex-review
noca sandbox link codex-review <vm-name>
noca sandbox tools codex-review
noca task start codex-review --task-id smoke --query 'Verify terminal connectivity.'
noca task status codex-review --task-id smoke
noca task events codex-review --task-id smoke
noca task logs codex-review --task-id smoke --limit 50
```

The CLI defaults to `noca-codex:local` with pull policy `never`; build the image
on the Docker daemon used by the CLI before creating a sandbox.

The CLI supplies the same main `/app/config/config.toml` as noca-agent.
Codex reads the model, endpoint, and optional credentials from `[models.default]`,
and HTTPS settings from `[services]`. The image uses defaults for the workspace,
SQLite directory, and Codex home; no separate harness-config template is needed.
Provider credentials stay in the host router. Configure a provider and a
Responses-capable `noca/general` route with `noca router provider` and
`noca router route`, then start the router. The sandbox's main config uses that
alias and a placeholder key.

```toml
[models.default]
model = "noca/general"
base_url = "http://host.openshell.internal:8090/v1"
api_key = "dummy"
# Optional model settings:
# context_window = 200000
# reasoning_effort = "high"
```

The harness translates these into Codex launch settings; `.codex/config.toml`
contains execution defaults, not a second model or endpoint selection. Its default
context window remains 200000 unless `models.default.context_window` overrides it.
`max_output_tokens` and `temperature`, when supplied, are applied to upstream
Responses requests. Codex uses the Responses API; native planner/model-profile
settings do not control Codex's internal planning. Its private home receives the
execution defaults and runtime skill at launch. Only the optional `NOCA_PROVIDER_API_KEY` credential override takes precedence
over the main-config key. Model and upstream endpoint come from the main config;
the internal provider ID is fixed to `noca_proxy`. Sandbox and approval
settings come from `.codex/config.toml`.

Service settings inherit noca-agent's `ServiceSettings` and TLS context:

```toml
[services]
base_host = "services-vm"
computer_use_port = 8000
browser_port = 8001
terminal_use_port = 8002
ca_file = "/app/config/noca-service-ca.pem"
# auth_token is injected privately by the CLI
```

Certificate and hostname verification stay enabled. Service traffic uses the managed proxy environment, matching the native agent. Mutations are never automatically retried.

## Querying persisted state

The direct entrypoint follows the native CLI contract:

```bash
python run_with_harness.py --state-dir /app/.noca_runs run \
  --task-id smoke --mode sequential --query 'Verify terminal connectivity.'
python run_with_harness.py --state-dir /app/.noca_runs events \
  --task-id smoke --after 0 --limit 100
```

Both CLI logs and events read SQLite. For targeted SQL queries:

```sql
SELECT seq, json_extract(payload, '$.event') AS event,
       json_extract(payload, '$.service') AS service, payload
FROM events WHERE task_id = 'smoke' AND kind = 'audit' ORDER BY seq;
```

`NOCA_CONFIG_FILE` selects the main agent TOML. Optional overrides are
`NOCA_RUNS_DIR`, `NOCA_AGENT_STATE_DIR`, `NOCA_WORKSPACE_ROOT`, `NOCA_CODEX_HOME`,
`NOCA_PROVIDER_API_KEY`, and `NOCA_LOG_LEVEL`. Task/run IDs and the private
control socket are supplied by the harness, not configured by users.

The harness uses its own Codex home: `.codex-home` under the project root
(`/app/.codex-home` in the image). Set `NOCA_CODEX_HOME` or `[codex].code_home_dir`
to select another dedicated directory; the harness manages its configuration
and runtime skill there. An inherited `CODEX_HOME` is left untouched. Only the
Codex child process receives the harness directory as `CODEX_HOME`.

## Tools and live validation

The runtime image contains the agent, command wrappers, runtime skill and
configuration defaults. Tests, fixtures, pytest, build metadata and review
documents are excluded. For source development, install test dependencies with
`pip install '.[test]'` after installing the native agent dependency, then run
`python -m pytest tests -q`.

The image verification script includes a deterministic Responses fixture that
runs the actual installed Codex binary, executes NOCA wrappers, and checks the
persisted result. It makes no external model calls and does not validate the
managed router or a linked VM. For a live integration check, create a sandbox
from the rebuilt image, link the VM, run `noca router probe <sandbox>`, and start
a sample task with `noca task start`. Keep the managed model URL above and verify
real requests in `noca router status`, plus task results, events, and logs. Upload
any disposable task files through `noca sandbox upload`.

The [runtime skill](skills/noca-runtime/SKILL.md) documents browser, terminal,
and Computer Interaction v1 wrappers. `noca-service` discovers the live
OpenAPI schema and validates paths, methods and parameters before dispatch.
Structured service failures, including refused input under HTTP 200, produce
nonzero exits and remain queryable in SQLite.

For source services launched from VS Code on macOS, grant **Visual Studio Code**
Accessibility and Screen Recording access. macOS attributes its child Python
processes to the launching application. Restart the services after a grant and
check `/health/ready` before running live desktop checks.

Codex tools run without human approval prompts by default: `approval_policy = "never"`
and `sandbox_mode = "danger-full-access"` are explicit in the Codex config.
The CLI rejects `--approve-tools` for Codex sandboxes, including on resume; that
flag is for native-agent tasks. "Approved by default" does not bypass denied
actions, service permissions, or the outer OpenShell restrictions. Explicit
`noca-feedback` questions remain available.

## Licenses

The harness uses the repository's Apache-2.0 license; see [LICENSE](LICENSE) and
[NOTICE](NOTICE). OpenAI Codex CLI has its own Apache-2.0 license and attribution.
See [third-party notices](THIRD_PARTY_NOTICES.md) for the retained upstream texts,
source provenance, image locations, and dependency scope.
