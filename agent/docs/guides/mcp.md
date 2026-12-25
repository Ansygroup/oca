# MCP servers

The agent can use tools from [Model Context Protocol](https://modelcontextprotocol.io)
(MCP) servers alongside its built-in computer, browser and terminal tools. Register a
server once, and the planner and executor can find and call its tools during a task.

This page covers how to configure servers, how the agent discovers their tools, how
calls are approved, and how credentials are kept out of sandboxes. For the CLI
commands that register servers and run the host relay, see
[MCP support](../../../docs/mcp-support.md).

## How tool discovery works

MCP servers can expose many tools with long descriptions. Sending all of that to the
model on every request is slow and expensive, so the agent loads tools on demand:

1. The planner and executor see only each server's **name and a short summary**.
2. The executor has a `search_tools` tool. MCP tools stay hidden until a search
   reveals them.
3. A search matches against tool names, server summaries, descriptions and parameter
   schemas using local BM25 text search. By default it reveals one matching tool with
   its full parameter schema and up to 600 characters of usage description.
4. Revealed tools stay available for the rest of the step and its continuations, and
   they survive approval, pause, resume and [context compaction](context-compaction.md).

Things to know:

- **Search is local.** It does not call a second model, and it does not fetch the
  server's prompts or resources. It also does not send the tool catalog to your model
  provider, even for models that offer built-in tool search.
- **Search is lexical.** If a query finds nothing, the agent retries with concrete
  keywords or the server name. It does not invent a fallback tool.
- **Connections start with execution.** The agent fetches each server's current tool
  list locally and keeps a private snapshot under
  `<state_dir>/mcp/catalog/<server>.json`. Discovery defers what goes into the model's
  context, not the connection itself: network connections and stdio processes still
  start when a step runs.
- **Descriptions are shortened.** The default usage text is the first paragraph,
  truncated to your limit. If the important constraints appear later in a long
  description, set `tool_usage.<tool_name>` to a short explicit instruction.

## Configuring servers

### Registry file

The easiest way is the CLI: `noca mcp add`, `noca mcp list` and
`noca mcp remove` manage `~/.noca/mcp/servers.yaml`. A registry looks like this:

```yaml
servers:
  docs:
    summary: Search documentation and read documents by identifier.
    url: https://docs.example.com/mcp
    headers_env:
      Authorization: DOCS_AUTH_HEADER
    tool_usage:
      get_document: Read a document by its identifier returned by search_documents.
  filesystem:
    summary: Read and search files under the configured workspace.
    command: npx
    args: ["-y", "@modelcontextprotocol/server-filesystem", "/workspace"]
    cwd: /workspace
    env_vars:
      API_TOKEN: FILESYSTEM_API_TOKEN
```

- **Remote servers** use `url`. URLs ending in `/sse` use SSE; other HTTP URLs use
  Streamable HTTP.
- **Local servers** use `command`, with optional `args` and `cwd`. The executable and
  working directory must exist on the machine running the agent.
- A server's `summary` can be up to 600 characters.
- **Names** are 1–40 lowercase letters, digits, underscores or hyphens, starting with a
  letter. A tool's name for the model is `mcp_<server>_<tool>`, which avoids collisions
  across servers.

### Using a registry with the agent

For direct agent runs, point the agent at the registry:

```sh
noca-agent --config agent.toml --mcp-registry ~/.noca/mcp/servers.yaml \
  run --task-id docs-task --mode sequential --query 'Find the deployment guide'
```

Or set it in the agent's TOML file:

```toml
[mcp]
registry_file = "servers.yaml"   # relative paths resolve against this TOML file
max_results = 1                  # tools revealed per search (1–10)
description_limit = 600          # characters of usage description (80–600)
timeout_seconds = 30
```

No registry is selected by default. A configured path must be an existing file, and
an invalid registry fails configuration validation without contacting any server. Use
`servers: {}` for an empty registry. You can also declare servers inline as
`[mcp.servers.<name>]` in the TOML file; an inline definition replaces a registry entry
with the same name.

### Secrets

Keep secrets out of the registry. `headers_env` and `env_vars` name environment
variables in the **agent process**, and the values are read only when a server is
used. They are never printed by configuration commands and never stored in the
catalog. Set those variables on the machine or sandbox that runs the agent. Registry
entries that hold an explicit `authorization` value still work, and the value is
redacted in configuration output. `noca mcp add` can also store references to saved
credentials (`--header-ref`, `--env-ref`, `--authorization-ref`); these are resolved
only on the host.

The agent reads only the NOCA registry and the environment references you name. It
does not import another client's MCP configuration or browser session.

## Checking a server

To test one server without a model or a task:

```sh
noca-agent --mcp-registry servers.yaml mcp-check --server docs
```

This connects, lists the tools, and prints the server name, transport and tool count.
No tool runs and the full catalog is not printed. From the CLI, use
`noca mcp check docs`, which runs locally and needs no agent installed. Add
`--sandbox <target>` to check using the registry synced into a sandbox, and `--timeout`
(1–300 seconds, default 60) to bound the check.

## When a server fails

A server that cannot connect or list tools is left out of that step. The rest of the
servers and the built-in tools keep working. The executor records an
`mcp_connection_failed` warning with the server name, an error code and, when
available, the HTTP status. It never includes the server's response body or
credentials, and a missing environment variable is reported by name, never by value.
The model sees the diagnosis, so it can explain the blocker or ask you for help. The
next step tries the server again.

Common error codes (the list is not exhaustive):

| Error code | Meaning |
|---|---|
| `mcp_auth_required` | The server needs authentication. |
| `mcp_access_denied` | Credentials were rejected or lack permission. |
| `mcp_endpoint_not_found` | The URL does not host an MCP endpoint. |
| `mcp_http_error` | The server returned another HTTP error. |
| `mcp_tls_error` | The TLS handshake or certificate check failed. |
| `mcp_unreachable` | The server could not be reached. |
| `mcp_connection_timeout` | The connection timed out. |
| `mcp_environment_missing` | A referenced environment variable is not set. |
| `mcp_relay_unavailable` | A sandbox could not reach the host relay (see below). |

`mcp-check` is strict: it fails if its server cannot connect. Failures during an
actual tool call follow the normal executor [recovery rules](budgets-and-audit.md#retries-and-recovery).

## Approval and results

- **Discovery is read-only** and needs no approval.
- **Every MCP tool call needs approval**, following the agent's normal approval policy.
  A server's "read-only" hint does not bypass it.
- **Results** are saved as observations with the original tool and call identity.
  Binary results (images and so on) are saved as task artifacts with their media types
  kept, so image inspection sees the original bytes.
- **Failures never count as success.** A failed or interrupted MCP call is not
  evidence that the work was done, and a call that may have changed something is
  reconciled rather than replayed automatically.

## OAuth sign-in

For servers that use OAuth, sign in explicitly from the machine with the browser:

```sh
noca mcp login  <name>
noca mcp logout <name>
```

`login` also accepts `--client-id`, `--scope` (repeatable), `--callback-host`,
`--callback-port`, `--timeout` (1–1000 seconds, default 300) and `--force`, which
clears saved credentials first. The agent's own commands are
`noca-agent mcp-login --server <name>` and `mcp-logout --server <name>`.

- A registration holds only public settings: `oauth.client_id`, `oauth.scopes`,
  `oauth.callback_host` and `oauth.callback_port`. If no client ID is configured, the
  client registers itself dynamically.
- Login opens your default browser, so OAuth or SSO sign-in can use your existing
  browser session. It uses PKCE and a loopback callback. The callback host can be
  `localhost`, `127.0.0.1` (the default) or `::1`, and the listener binds only to
  loopback. Without a desktop browser, login prints the authorization URL for you to
  open yourself; the callback must still reach the machine running the CLI.
- Tokens and dynamic client credentials are stored **encrypted** in a private `auth`
  directory next to the registry. On Linux and macOS the key file is owner-only; on
  Windows it is protected with the current user's DPAPI. Credentials never go into the
  registry or the tool catalog. Changing a server's URL, client or scopes starts a
  separate credential binding.
- Running tasks and `mcp-check` can refresh saved tokens but never open a browser.
- `logout` deletes the cached credentials.
- The registry's parent directories must not contain symbolic links or Windows
  junctions. If an alias points to the directory, use the physical path.

The CLI host can be macOS, Linux or Windows. The OAuth flow does not depend on the
target machine's operating system.

## Linked sandboxes and host credentials

When the agent runs in a sandbox, credentials stay on your machine. The sandbox gets
a credential-free route to each server, and a relay on your machine makes the actual
connection.

```text
Your machine (macOS / Linux / Windows)
  OAuth store, header and environment references
  noca mcp relay <sandbox>          <- managed service, or foreground if unlinked
        ^
        | managed SSH channel
        |
Sandbox
  agent -> search_tools -> approved MCP call
        -> private Unix socket -> relay -> MCP server
```

How it behaves:

- For a sandbox linked to a VM, the relay runs as a managed background service.
  `noca mcp relay <sandbox>` makes sure it is running, and `noca sandbox mcp sync`
  restarts it. For an unlinked sandbox, run `noca mcp relay <sandbox>` in the
  foreground, which starts the sandbox's managed SSH connection and hosts the MCP
  connections. Restart it after adding registrations. Stopping it closes the sessions
  and removes the socket. Without a relay, calls report `mcp_relay_unavailable`. The same relay carries
  [VM file transfers](host-vm-transfer.md), so a linked sandbox uses it even when no MCP
  servers are registered.
- Tokens are never exported to the sandbox. The sandbox exposes an owner-only Unix
  socket, with no TCP listener.
- Each channel has its own upstream MCP session. Tool discovery, schemas, content,
  errors and tool-list notifications pass through unchanged. Other protocol methods
  and server-initiated requests are denied until they are explicitly supported.
- Unknown or removed registrations are denied.
- `execution_host` (`auto`, `host` or `agent`) is a CLI routing setting. By default
  OAuth, credential references and loopback URLs stay on your machine. If you choose
  agent execution, the agent uses independently provisioned sandbox credentials.

### Authorization

Approval is recorded on the host, not in the sandbox. A host-side ledger binds each
approval to the exact sandbox, task, server registration, tool schema and arguments:

- Approval applies only to that exact call. Changing the arguments needs a new approval.
- File transfers (`transfer_artifact`) are authorized through the same host-side approval.
- Denials and outcomes are saved and can be reviewed with `noca mcp audit`.
- A completed call that is retried returns the saved response. A call whose dispatch
  was ambiguous becomes `unknown` and is never retried automatically.
- Revocation, relay leases, replay protection and signed response sequences close
  stale channels. Sandbox-local approval records are history, not authority.
- The ledger is encrypted and uses owner-only permissions on Linux and macOS, or a
  current-user ACL and DPAPI on Windows.

### Security model

The protection assumes an attacker may run code inside the sandbox as the agent's own
user. In that case:

- The agent's signing key lives only in protected process memory. The process runs
  with no capabilities, core dumps disabled and memory inspection blocked. Requests
  are signed, and the host checks kernel peer credentials, so other processes in the
  sandbox cannot make valid requests.
- On launch, the agent verifies that its interpreter, code and login startup files are
  owned by root and not writable by the workload, and refuses to start otherwise.
- A small network helper lives outside the protected process. Treat it as an untrusted
  transport: it can disrupt traffic but cannot forge requests or host replies, because
  it has no signing key.

Limits to be aware of:

- The protected agent and helper run in Linux managed Docker sandboxes.
- A compromised host or kernel, and attacks that only make the sandbox unavailable,
  are outside this boundary.
- Python's network calls go through the helper. Native libraries that make their own
  socket calls need separate integration, and direct socket probes from the protected
  process fail under OpenShell 0.1.4.

## Try it

[`examples/mcp_server.py`](../../examples/mcp_server.py) is a small server with
arithmetic and weather tools that have deliberately long descriptions, which makes
discovery easy to see. Run it with `--receipt <path>` to log each call's arguments,
result and a unique receipt, then compare that log with the saved observation to
confirm the server really ran the call. The weather reply is demo data. Install the
script on the machine that runs the agent before registering it, because registry
sync does not upload it.

[`examples/inventory_mcp_server.py`](../../examples/inventory_mcp_server.py) is a POSIX
fixture with stock lookup and a locked, durable reservation. Supply its synthetic
`INVENTORY_DEMO_KEY` through a host environment reference to check that credentials
stay outside the sandbox.

## Running the tests

```sh
pip install -e '.[test]'
python -m unittest discover -s tests -p 'test_mcp*.py' -v
```

The tests start local stdio and HTTP MCP servers and need no model account, target
machine or credentials.

## Further reading

- [Deferred tool loading and custom search](https://pydantic.dev/docs/ai/tools-toolsets/tools-advanced/) in Pydantic AI
- [MCP clients](https://ai.pydantic.dev/mcp/client/) in Pydantic AI
