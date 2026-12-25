---
name: noca-runtime
description: Use for browser, terminal, desktop automation, feedback, progress and task lifecycle inside the NOCA Codex harness.
---

# NOCA runtime

Provider settings are prepared in CODEX_HOME. Use the `noca-*` wrappers;
service authentication and verified HTTPS are already configured.
Codex shell commands run inside the sandbox; `/app` is the sandbox filesystem.
`noca-terminal` runs commands on the target Mac/VM. Choose the correct host.

- `noca-terminal run_command --shell-command '...'` operates on the target machine.
- `noca-browser init_session` creates and remembers a browser session. Then use
  `navigate --url ...`, `get_state`, `click --index N`, `input_text --index N --text ...`,
  `get_content`, and `cleanup`. Never invent a session ID or element index.
- `noca-service --service computer|browser|terminal --method GET|POST|DELETE --path /...`
  accesses operations advertised by the current service schema; use `--json` for
  bodies and repeated `--param key=value` for query parameters. Calls are audited in SQLite.
- `noca-computer --help` lists Computer Interaction v1 commands.
- `noca-progress report --message '...'` records milestones.
- `noca-task --json check-control` checks pause/stop requests.
- `noca-feedback ask --query '...' --context '...'` requests missing human input.
- The coordinating agent finishes with `noca-task terminate --status success|failure --message '...'`.
  Delegated workers return their results to the coordinator; they must not terminate
  the shared task or ask the user for feedback independently.

## Parallel work

Use Codex agents or concurrent tool processes for independent work. They share
the task's private audit/control socket and model proxy; do not launch another
harness or give workers another database owner. Join workers before reporting
completion. Serialize actions that mutate the same desktop or browser session.
Pause, stop and correction requests apply to the whole task, including workers.

## Desktop automation (Computer Interaction v1)

Discover -> observe -> select -> act -> reobserve -> verify.

```bash
noca-computer --json ax_capabilities
noca-computer --json ax_roots --param 'query=Your disposable window title'
noca-computer --json ax_snapshot --payload '{"scope":{"type":"active_window"}}'
# Prefer an explicit root from discovery:
noca-computer --json ax_snapshot --payload '{"scope":{"type":"root","root_id":"root_FROM_DISCOVERY"},"view":"actionable"}'
```

Responses use `{ok, data, ...}`. A retained snapshot returns `data.state.header.state_id`
and `data.state.outline`; choose a node's `ref` and one of its advertised `actions`.
Refs such as `@e3` are scoped to that state; never fabricate or reuse them with
another observation.

```bash
noca-computer --json ax_action --payload '{"state_id":"state_FROM_OBSERVATION","action":{"action":"focus","target":{"ref":"@e3"}}}'
noca-computer --json ax_action --payload '{"state_id":"state_FROM_NEW_OBSERVATION","action":{"action":"set_text","target":{"ref":"@e3"},"text":"Test text"}}'
```

Use `--payload-file path.json` for large/complex bodies. `ax_search`, `ax_expand`,
`ax_inspect`, `ax_read_text`, and `actions` accept the corresponding v1 JSON body.
Inspect the live contract with `noca-computer schema --output /tmp/computer-schema.json`
when you need exact action or verification fields.

Root IDs belong to a provider. Choose a root advertising `semantic_observe` for
AX snapshots and one advertising `visual_observe` for screenshots, even when
both refer to the same window title.

For visual input, capture `screenshot` (optionally `--param root_id=...`), then
use the returned visual `state_id` with `click`, `type`, `hotkey`, or `actions`.
Use `--output /tmp/capture.json` to keep large image responses out of context.
If the image disposition is `artifact`, retrieve it with `noca-computer artifact
--artifact-id artifact_... --output /tmp/capture.png`. Inline images contain base64.
Coordinates must come from the observed image and its coordinate space.
Never interact with an unrelated window. Reobserve after input, stale-state
errors, worker restart, or target changes. Check `data.results`, dispatch errors,
verification, and successor evidence; HTTP success alone does not prove task success.
Use an `idempotency_key` when deliberately retrying a transaction; mutations are
not automatically replayed after uncertain network failures.

Prefer terminal tools for files/processes, browser tools for browser pages, and
computer tools for desktop interaction. Before risky mutations check control state.
Never override NOCA_TASK_ID or NOCA_RUNS_DIR, or start a nested harness.
