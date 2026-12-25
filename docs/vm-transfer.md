# Transfer files and folders through the VM relay

Use a native-agent sandbox linked to a registered VM. Both CLI and agent need this relay implementation. SSH access and SFTP must be enabled on the VM. The host uses the registered VM credentials and pinned SSH host key; the sandbox receives neither SSH credentials nor a general SSH command tool.

```sh
noca sandbox link my-sandbox my-vm
```

Linking starts a host relay automatically, managed by launchd on macOS or the systemd user service on Linux. Its PID is recorded as `relay_pid` in `sandboxes.yaml`. The service restarts after process or SSH failure while the sandbox remains linked; unlinking removes it. It resumes with your user session after login. Linux requires a running systemd user manager. One relay serves file transfer and all configured host MCP servers; MCP registrations are optional. Linked sandboxes do not require a separate `noca mcp relay` command. That command remains available for foreground MCP discovery in unlinked sandboxes; for linked sandboxes it ensures the managed service is enabled. There is no public `vm relay` command.

Adding, removing, or replacing a host MCP registration does not restart relay workers. Run `noca sandbox mcp sync <target>` to apply the configuration and restart only that sandbox's managed relay. This can interrupt that sandbox's active MCP calls and transfers; other sandbox workers stay running. Foreground relays must be restarted manually.

Relay startup and reconnection are asynchronous. A disconnected operation can fail; recovery never automatically resends an uncertain tool call or publishes a transfer again. On macOS, worker diagnostics are in `~/.noca/relay/`; on Linux use the systemd user journal.

Upload an input and start a task:

```sh
noca sandbox upload my-sandbox ./reference.png /tmp/reference-input/
noca task start my-sandbox --task-id transfer-demo --approve-tools \
  --query 'Use transfer_artifact to upload /tmp/reference-input/reference.png to reference.png on the linked VM. Report its destination and transfer ID.'
```

The agent tool accepts:

```json
{
  "direction": "upload",
  "source": "/tmp/reference-input/reference.png",
  "destination": "reference.png",
  "overwrite": false,
  "transfer_id": null
}
```

- `upload` sends an agent task artifact or a registered sandbox upload to the linked VM.
- `download` reads from the same task's VM transfer folder into its local artifact workspace.
- Files and complete folders are supported, including empty directories. Folder replacement never merges trees.
- VM paths are relative to `<SSH home>/.noca-transfers/<task-scope>/`. The result reports the full SFTP destination path. Windows OpenSSH may report `/C:/Users/...`; use `C:/Users/...` when opening that file in a Windows application. Absolute VM paths and parent traversal are rejected.
- Upload grants are bound to the sandbox instance. Re-upload inputs after recreating a sandbox. Use an explicit absolute sandbox destination.
- Transfer limits are 1 GiB and 10,000 entries. Symlinks and special files are rejected; upload hard links are also rejected. Names must be portable to Windows.

Existing destinations fail by default. `overwrite=true` requires explicit approval even with `--approve-tools`; the host verifies the exact approved arguments. Completed tool results include a host-signed approval receipt: task approval or the explicit request and call IDs. Replacement retains the previous destination in `.backup-<transfer-id>` alongside the task transfer folder's other contents.

Bytes stream in bounded chunks outside the model context. The host verifies file sizes and SHA-256 checksums before publishing, and verifies the VM staging copy before rename. Credentials are used only by the host's SFTP connection.

## Inspect interruptions

```sh
noca transfer list my-sandbox --task-id transfer-demo
noca transfer status my-sandbox --transfer-id TRANSFER_ID
```

The agent can call `transfer_status(transfer_id)` too. Host metadata lives beside the MCP registry in `relay-control/transfers`; task authorization lives in the shared relay ledger.

A receiving upload can resume with the same arguments and its returned `transfer_id`. Duplicate chunks are accepted only when their bytes match. A completed transfer returns its recorded result. If publication may have started, the state is `unknown`: inspect the destination and retained staging/backup before taking further action. Restarting the relay never automatically repeats publication. Interrupted download staging also requires inspection before another attempt. Staging and backups are retained for reconciliation; they are not deleted automatically.

The VM account is trusted. SFTP does not provide race-free path traversal against a malicious process logged in as that account. Sandbox code cannot choose another VM, request arbitrary host paths, or send an SSH command through this interface.
