# Host VM transfers

The agent streams files through the protected host relay. The host validates
the sandbox's linked VM and owns SSH credentials and host-key verification.
The agent transfer configuration contains only the relay socket path:

```toml
[transfer]
relay_socket = "/sandbox/.noca/mcp/relay/socket"
```

The `NOCA_AGENT_TRANSFER__RELAY_SOCKET` environment variable can set the same
path. Relative configuration paths resolve against the configuration directory. If a
registered MCP server is routed through the host relay, that server's relay socket takes
precedence, and `[transfer].relay_socket` is used only when there is none.
The former `host`, `username`, `port`, `identity_file`, and `password` transfer
settings are no longer accepted. Configure the VM connection on the host.

A managed task in a linked sandbox uses the host relay even if no MCP servers
are registered. The Go CLI manages the linked sandbox's relay. To ensure it is
running, execute `noca mcp relay <sandbox>` on the host. A standalone agent
without a managed runtime identity cannot use these transfer tools.

## Agent tools

`computer_use` and `terminal_use` expose `transfer_artifact` and `transfer_status`.
The browser profile does not expose them. Transfer arguments are:

| Argument | Meaning |
| --- | --- |
| `direction` | `upload` from sandbox to VM, or `download` from VM to sandbox. |
| `source` | Upload: a task artifact or registered sandbox upload. Download: a path relative to the VM task's transfer folder. |
| `destination` | Upload: a path relative to the VM task's transfer folder. Download: a path relative to the sandbox task workspace. |
| `overwrite` | Defaults to `false`. Replacing an existing destination requires explicit approval, including in automatic approval mode. Destinations are never merged. |
| `transfer_id` | Optional ID for an explicit resume after inspection. |

The executor supplies the tool call ID. The model does not supply relay
credentials. Each transfer is limited to 1 GiB and 10,000 manifest entries,
including the root. Files are streamed in chunks of at most 256 KiB and verified
with SHA-256. Symbolic links, hard links, special files, path traversal,
case-colliding paths, and reserved names are rejected.

Use `transfer_status(transfer_id)` to inspect a transfer without repeating
writes. If a transfer is interrupted or its publication state is unknown,
inspect its status and destination before an explicit resume. A lost response
does not mean that the destination is unchanged.
