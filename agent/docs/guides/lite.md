# Lite mode

Lite mode lets you drive a target machine's services **directly, without a model**.
You (or a script, or another agent) decide each action and send it as an HTTP request
to the target's computer, browser or terminal service. The agent only validates the
request, sends it and records what happened.

Use Lite mode when you want deterministic control, when you are building your own
automation on top of NOCA, or when you want to test a target machine's services
without model costs.

Lite needs only the `[services]` section of the agent configuration. It does not need
a model, a model provider or an API key.

If you use the NOCA CLI, you rarely call these commands yourself: `noca task send`,
`noca task view` and `noca task session` run them inside a sandbox. This page
describes the underlying `noca-agent` commands.

## How it works

- Every command is a separate process. It prints a standard JSON result and exits.
  There is no server to start or stop.
- A **session** groups related requests. Only one session can run at a time. Session IDs
  are 1–128 letters, digits, `.`, `_` or `-`, starting with a letter or digit.
- Each request goes to one service on the target (`computer`, `browser` or
  `terminal`), using a route from the list that `lite-tools` prints.

## Commands

| Command | Purpose |
|---|---|
| `lite-start [--session-id ID] [--force]` | Start a session. `--force` ends a running session and marks it `interrupted`. |
| `lite-request --service S --method M --path P [--json BODY] [--param k=v]... [--timeout SECONDS]` | Send one request in the running session. |
| `lite-view` | Capture the desktop, save the PNG and return it with the `state_id` that action requests need. |
| `lite-tools` | List the routes Lite requests can use. |
| `lite-status [--session-id ID] [--limit N]` | Show the running (or latest) session and its recent requests. `--limit` is 1–1000, default 20. |
| `lite-terminate [--status succeeded\|failed\|interrupted]` | End the running session. |

## Example

```sh
noca-agent lite-start --session-id demo
noca-agent lite-view
noca-agent lite-request --service terminal --method POST --path /command/execute \
  --json '{"command": "uname -a", "timeout": 30}' --timeout 60
noca-agent lite-terminate
```

## Sending requests

- **Routes.** `--path` must be one of the routes `lite-tools` lists for that service
  and method. Path parameters such as `/operation/{operation_id}` take 1–128 characters:
  letters, digits or `_ . : -`, starting with a letter or digit. Put query values in `--param`. Paths containing `?`, `#`, `%`,
  `\`, `//` or `.`/`..` segments are rejected with `invalid_path`.
- **Connection.** Lite uses the service URL, CA file, auth header
  (`services.auth_header`) and bearer token from your configuration, the same as
  agent tasks. Redirects are not followed. `--timeout` (1–600 seconds) overrides
  `limits.request_timeout_seconds` for one request.
- **Responses.** The result's `data` holds `status_code`, `headers` (without
  `set-cookie`) and `body`. The body is parsed JSON, text, or
  `{"media_type", "base64"}` for binary content, up to 32 MiB. HTTP error statuses
  are returned as data, not as command errors.
- **Timeouts.** A request that times out may still have run on the target. Check the
  target's state before repeating a request that changes something.

## What is stored

Lite keeps its own database in `<state_dir>/lite.sqlite3`, separate from agent task
state. It holds sessions and one row per request: time, duration, service, method,
path, parameters, a redacted request body, status code, any error and the screenshot
path when there is one.

- A row is written before the call and completed after it, so an interrupted call
  is still visible.
- Request bodies and query parameters are redacted by key name, bearer token and URL
  credentials, as in [audit traces](budgets-and-audit.md#audit-traces), then JSON-encoded
  and cut at 4,000 characters (a truncated body is no longer valid JSON). Unlike audit
  traces, Lite does not scrub configured secret values, so do not put secrets in
  free-form request fields such as a terminal command.
- Response bodies are not stored.
- Screenshots from `lite-view` are saved to
  `<state_dir>/lite/<session>/screenshots/<seq>.png`.

## Errors

Errors use the standard result envelope. The exit code tells you where the problem is:

| Exit code | Cause | Error codes |
|---|---|---|
| `2` | Your input | `invalid_arguments`, `unknown_route`, `invalid_path`, `invalid_json`, `invalid_param`, `invalid_request`, `invalid_status`, `invalid_configuration`, `missing_service_url`, `session_running`, `session_exists`, `no_running_session` (sessions exist but none is running), `session_not_found` (no session database yet, or no such session) |
| `4` | Local storage | `storage_busy`, `storage_error`, `storage_unavailable`, `unsupported_schema`, and `artifact_write_failed` (a screenshot could not be saved) |
| `5` | The target services | `service_timeout`, `service_transport_error`, `response_too_large`, screenshot validation errors, and the computer service's own code when it rejects a `lite-view` screenshot (for example `state_expired`) |
| `130` | Interrupted | You pressed Ctrl-C (`interrupted`). |
