# OCA Command Reference

## Core

- `oca version` prints the installed CLI version.
- `oca actions` prints the browser, computer, and terminal action catalog and request shapes for lite target services.
- `oca agent-skill install [--agent all|codex|claude|agents] [--dry-run]` installs this skill for local agents.
- `oca agent-skill uninstall [--agent all|codex|claude|agents] [--dry-run]` removes this skill from local agents.

## Gateway

- `oca gateway start` creates or restarts the one OCA-managed OpenShell `v0.1.4` user service.
- `oca gateway status` shows gateway status and connection information.
- `oca gateway info` shows managed gateway details.
- `oca gateway select <gateway>` accepts only the exact gateway recorded in the managed manifest and restores/selects its registration.
- `oca gateway stop` stops the managed gateway while preserving its registration and data.
- `oca gateway destroy` requires confirmation, deletes every sandbox hosted by the managed gateway across all workspaces, and destroys the gateway while retaining the pinned binary cache.

## Sandboxes

- `oca sandbox create` creates a native sandbox. Add `--lite` for direct controller requests. Both modes support optional `--parser`, `--base-tag <tag>`, and `--agent-image <image>`.
- `oca sandbox create --codex` requires `oca-codex:local` on the local Docker daemon and defaults to pull policy `never`. Omit `--lite` and `--parser`. Configure `oca/general` with a provider that supports `/v1/responses`.
- `oca sandbox list` lists tracked sandboxes, link state, parser state, agent runtime, and image.
- `oca sandbox status <sandbox>` shows parsed sandbox state.
- `oca sandbox info <sandbox>` shows sandbox config and interface mode.
- `oca sandbox edit <sandbox> --parser` enables parser mode for a sandbox.
- `oca sandbox edit <sandbox> --no-parser` disables parser mode for a sandbox.
- `oca sandbox edit` currently applies parser flags only; `--lite` cannot be changed after creation.
- `oca sandbox link <sandbox> <vm>` links a sandbox to a registered VM. If another sandbox holds the link, finish its work and confirm before unlinking it.
- `oca sandbox unlink <sandbox>` removes a sandbox's VM link.
- `oca sandbox log <sandbox>` opens the interactive log viewer.
- `oca sandbox tools <sandbox>` lists allowed routes on Lite and the tool catalog on Codex. Regular native sandboxes do not expose a tool catalog.
- `oca sandbox destroy <sandbox>` destroys the sandbox. Confirm with the user first.

## VMs

- `oca vm create` creates a managed VM.
- `oca vm add` registers an existing VM.
- `oca vm list` lists registered VMs.
- `oca vm services status <vm>` reports active-stage ownership, liveness, and readiness for Computer, Browser, and Terminal services.
- `oca vm services start <vm>` starts or reconciles the active service bundle without changing its token or TLS files.
- `oca vm services stop <vm>` stops only processes owned by the active service stage and refuses foreign port listeners.
- `oca vm services restart <vm>` performs the same safe stop followed by start without rotating credentials.
- `oca vm dashboard` opens the VM dashboard.
- `oca vm credentials <vm>` can print SSH and VNC passwords and the controller token. Keep this output out of chat and shared logs.
- `oca vm tunnel <vm> --local-port <port> [--local-host 127.0.0.1] [--remote-port 6080]` forwards a VM noVNC desktop to localhost.
- `oca vm remove <vm>` removes a VM registry entry. Confirm with the user first.
- `oca vm destroy <vm>` destroys a managed VM. Confirm with the user first.

## Tasks

### Native and Codex tasks

- `oca task list <sandbox>` lists persisted tasks for a target.
- `oca task start <sandbox> --task-id <id> --query "<goal>"` starts a new persisted task. Only new native tasks accept `--approve-tools`. Use it only with explicit authorization to pre-approve all tools. Codex rejects the flag.
- `oca task start <sandbox> --task-id <id>` resumes an existing persisted task.
- `oca task status <sandbox> --task-id <id>` checks a task.
- `oca task result <sandbox> --task-id <id>` reads a task result.
- `oca task events <sandbox> --task-id <id> [--limit N]` reads persisted task events.
- `oca task logs <sandbox> --task-id <id> [--limit N]` prints persisted task events. `--limit` selects the most recent N events.
- `oca task inject <sandbox> --task-id <id> --message "<correction>"` injects a user correction and triggers replanning.
- `oca task respond <sandbox> --task-id <id> --request-id <id> --message "<answer>"` answers a question.
- `oca task respond <sandbox> --task-id <id> --request-id <id> --decision approve|deny` records the user’s decision on a native tool request. Resume with the same task ID and no `--query`.
- `oca task feedback list <sandbox> --task-id <id>` lists feedback requests for a task.
- `oca task feedback show <sandbox> --task-id <id> --request-id <id>` shows one feedback request.
- `oca task pause <sandbox> --task-id <id>` pauses a task cooperatively. Confirm with the user first.
- `oca task stop <sandbox> --task-id <id>` stops a task. Confirm with the user first.

### Lite sessions

- `oca task session start <sandbox> [--session-id <id>] [--force]` starts a Lite session. This requires a linked Lite sandbox. Only one session runs at a time: without `--force` the start fails while a session is running; `--force` ends the running session as interrupted and starts the new one.
- `oca task session status <sandbox> [--session-id <id>] [--limit <n>]` shows the running (or given, or latest) Lite session with its request and error counts and recent requests (default 20).
- `oca task session terminate <sandbox> [--status succeeded|failed|interrupted]` terminates the running Lite session. The default status is `succeeded`.
- `oca task view <sandbox>` captures a screenshot through the linked VM computer service, saves the PNG in the sandbox, and returns it with its `state_id`. This requires a linked Lite sandbox and a running Lite session.
- `oca task send <sandbox> --service <computer|browser|terminal> --method <GET|POST|DELETE> --path <service-path> [--json '<body>'] [--param key=value]... [--timeout <seconds>]` sends one Lite service request. This requires a linked Lite sandbox and a running Lite session. `--path` must be a route listed by `oca sandbox tools <sandbox>`; HTTP error statuses are returned in `status_code` and `body`, not as command errors.

## Lite Service Endpoints

Check the interface and linked VM with `oca sandbox info <sandbox>`. Reuse the intended running Lite session or start one before calling `task send` or `task view`. `oca sandbox tools <sandbox>` is the authoritative list of allowed routes; any other path fails with `unknown_route`. Path parameters such as `<operation_id>` must start with an ASCII letter or digit. The remaining characters may also include `_`, `.`, `:`, or `-` (128 characters total). Put query parameters in `--param`; paths containing `?`, `#`, `%`, `\`, `//`, or `.`/`..` segments fail with `invalid_path`. Use `oca actions` for request shapes.

Errors appear as `oca-agent: <code>: <message>`. If the CLI reports `oca-agent: no_running_session`, run `oca task session start <sandbox>`. If it reports that the sandbox's oca-agent image does not support Lite mode, or the sandbox is listed with agent `oca (recreate required)`, recreate the sandbox with `oca sandbox create --lite`.

### View a screenshot locally

With a running Lite session, replace `lite-demo` with your sandbox name. This example uses Python 3 on the host to save a private temporary PNG and print its path, dimensions and matching state ID.

```bash
oca task view lite-demo | python3 -c '
import base64, json, sys, tempfile

view = json.load(sys.stdin)
png = base64.b64decode(view["screenshot"], validate=True)
with tempfile.NamedTemporaryFile(suffix=".png", delete=False) as image:
    image.write(png)
print(image.name, view["width"], view["height"], view["state_id"])
'
```

Inspect the PNG before acting. If the viewer resizes it, scale coordinates back to the original width and height. Use the state ID from that same capture for visual actions. Delete the local PNG when finished.

### Computer service

- Service: `computer`; VM service port: usually `8000`.
- Screenshot and `state_id`: `oca task view <sandbox>`
- Click: `oca task send <sandbox> --service computer --method POST --path /mouse/click --json '{"state_id":"<state_id>","target":{"point":{"space":"capture_px","x":120,"y":48}}}'`
- Scroll: `oca task send <sandbox> --service computer --method POST --path /mouse/scroll --json '{"state_id":"<state_id>","target":{"point":{"space":"capture_px","x":400,"y":300}},"direction":"down","amount":3}'`
- Type text: `oca task send <sandbox> --service computer --method POST --path /keyboard/type --json '{"state_id":"<state_id>","target":{"focused":true},"text":"hello world"}'`
- Press key: `oca task send <sandbox> --service computer --method POST --path /keyboard/keyPress --json '{"state_id":"<state_id>","target":{"focused":true},"key":"enter"}'`
- Hotkey: `oca task send <sandbox> --service computer --method POST --path /keyboard/hotkey --json '{"state_id":"<state_id>","target":{"focused":true},"keys":["ctrl","c"]}'`
- Batch: `oca task send <sandbox> --service computer --method POST --path /actions --json '{"state_id":"<state_id>","actions":[{"action":"click","target":{"point":{"space":"capture_px","x":30,"y":14}}}]}'` (up to 20 actions)
- Accessibility snapshot: `oca task send <sandbox> --service computer --method POST --path /accessibility/snapshot --json '{"scope":{"type":"active_window"},"view":"actionable","retain":true}'` returns element `ref`s for `{"ref":"<ref>"}` targets.

Use the top-level `state_id` from `task view` for visual actions. For `task send` requests to `/screenshot/` or `/accessibility/snapshot` with retention enabled, read `body.data.state.header.state_id`. Pair accessibility references with their own snapshot ID. Keep batches entirely visual or entirely accessibility-based. Refresh the observation after UI changes, `state_stale`, or `state_expired`.

### Browser service

- Service: `browser`; VM service port: usually `8001`.
- Initiate: `oca task send <sandbox> --service browser --method POST --path /session/initiate --json '{"browser_args":["--enable-clipboard-read","--enable-clipboard-write"]}'`
- Navigate: `oca task send <sandbox> --service browser --method POST --path /navigation/go_to_url --json '{"session_id":"<session_id>","url":"https://example.com"}'`
- Current state: `oca task send <sandbox> --service browser --method POST --path /state/get_current_state --json '{"session_id":"<session_id>"}'`
- Page content: `oca task send <sandbox> --service browser --method POST --path /state/get_page_content --json '{"session_id":"<session_id>"}'`
- Click element: `oca task send <sandbox> --service browser --method POST --path /interaction/click_element --json '{"session_id":"<session_id>","index":7}'`
- Input text: `oca task send <sandbox> --service browser --method POST --path /interaction/input_text --json '{"session_id":"<session_id>","index":7,"text":"hello"}'`
- Cleanup: `oca task send <sandbox> --service browser --method POST --path /session/cleanup --json '{"session_id":"<session_id>"}'`

Page content can be lowercased. For exact capitalization, check the current state or screenshot. To inspect the indexed text without printing the screenshot, pipe the current-state command into `jq '{status_code, elements: .body.result.interactive_elements}'`.

Most browser endpoints require `body.session_id` from `/session/initiate`. The top-level `session_id` identifies the Lite session. For content smoke tests, prefer a normal HTTP page. `data:` URLs may navigate successfully but return an empty DOM tree from `get_page_content` in some service builds.

### Terminal service

- Service: `terminal`; VM service port: usually `8002`.
- Working directory: `oca task send <sandbox> --service terminal --method GET --path /command/working-directory`
- Set working directory: `oca task send <sandbox> --service terminal --method POST --path /command/working-directory --param path=/tmp/project`
- Execute command: `oca task send <sandbox> --service terminal --method POST --path /command/execute --json '{"command":"printf lite-ok","timeout":30}'` Inspect `body.success` and `body.return_code`.
- Execute async: `oca task send <sandbox> --service terminal --method POST --path /command/execute-async --json '{"command":"sleep 5 && printf done","timeout":30}'` Use `body.operation_id` for status and cancellation.
- Operation status: `oca task send <sandbox> --service terminal --method GET --path /operation/<operation_id>`
- Cancel operation: `oca task send <sandbox> --service terminal --method DELETE --path /operation/<operation_id>`
- Read file: `oca task send <sandbox> --service terminal --method POST --path /file/read --json '{"path":"config.json","encoding":"utf-8"}'`
- Write file: `oca task send <sandbox> --service terminal --method POST --path /file/write --json '{"path":"config.json","content":"...","encoding":"utf-8"}'`

## Router

- `oca router start [--foreground]` starts the model router.
- `oca router stop` stops the model router.
- `oca router status` shows router status.
- `oca router route add --alias <alias> --provider <provider> --model <model> [--capability chat|parser] [--timeout 60]` adds a model alias route.
- `oca router route list` lists configured routes.
- `oca router route remove <alias>` removes a model alias route.
- `oca router provider create --name <name> --type nvidia|nvcf|openai|anthropic|local [--from-existing] [--base-url <url>] [--api-key-env <env>] [--api-key-stdin]` creates a provider. Raw `--api-key` values are no longer accepted.
- `oca router provider list` lists configured providers.
- `oca router provider update <name> [--type <type>] [--base-url <url>] [--api-key-env <env>] [--api-key-stdin]` updates a provider. Stdin keys are process-local, not persisted; a running router restarted by this command inherits the key.
- `oca router provider delete <name>` removes a provider.
- `oca router probe <sandbox>` repairs the owned router policy block and verifies sandbox access to `http://host.openshell.internal:8090/v1`. Port 8090 is fixed; model credentials remain in the router.
