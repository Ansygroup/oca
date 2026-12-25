# Linux credential sources

The trusted host agent resolves saved references through the installed NOCA CLI. Install matching CLI/agent versions, configure `noca credentials configure --backend secret-service` (or an explicitly supported headless `systemd` backend), then run `noca credentials doctor`.

```text
host settings: *_ref --> trusted CLI pipe --> OS-protected store
                         |
                         v
                  SecretStr in host memory

managed sandbox: *_file --> owned tmpfs file --> SecretStr in runtime memory
                 receives no host vault or credential command
```

Model and parser settings accept `api_key_ref` or `api_key_file`; services accept `auth_token_ref` or `auth_token_file`. Each conflicts with its corresponding literal source and with the other reference/file source. Failed resolution never falls back to a different source. Configuration serialization masks resolved values. VM transfer authentication stays on the host relay; agent transfer settings contain only `relay_socket` and do not accept SSH passwords or credential references.

`NOCA_CREDENTIAL_ROOT` selects the host metadata root. `NOCA_CREDENTIAL_COMMAND` may select an absolute trusted CLI executable. The CLI automatically binds its own executable when launching host companion agents. Neither grants sandbox access to the host store. Managed linking delivers the sandbox's service token over stdin, saves only an `auth_token_file` path, and removes it on unlink. Linux runtime files require owner-only permissions, regular-file ownership, no symlinks, and a tmpfs/ramfs mount.

Saved-task inspection and metadata/control commands do not resolve unrelated
provider credentials. Execution and `config --check` retain full resolution;
service-only commands resolve service credentials, and MCP resolves its own
connection references when opening a session. Resolved HTTP credentials must
be UTF-8 without CR or LF; invalid values are rejected without trimming them.

For direct POSIX agent runs without an explicit command override, automatic
`PATH` discovery requires the executable and its ancestor directories to be owned
by the current user or root and not writable by group or others. Symlink targets
are checked too. If discovery is rejected, install the CLI in a private or
system-owned location, or explicitly configure an absolute trusted executable
with `NOCA_CREDENTIAL_COMMAND`. Explicit overrides remain trusted host settings.

MCP uses `authorization_ref` for a complete Authorization header, `headers_ref` for named HTTP headers, and `env_ref` for stdio environment entries. Header names and sources are validated, and credential references stay on the host relay. Environment-variable-name sources remain supported. Rotating a reference generation changes its authorization binding; routine OAuth refresh retains its cache key identity.

Linux OAuth and relay key files contain `NCU1:<reference>` markers. Existing plaintext Fernet keys must be explicitly migrated with the host CLI before use. Migration preserves the existing key, encrypted caches, and authorization database. Logout retires its cache key. Windows current-user DPAPI and the existing macOS adapter remain unchanged.

Migrate known application files with `noca credentials migrate --agent-config /absolute/path/config.toml`. Pass each separately owned TOML explicitly. The CLI retains encrypted recovery copies and non-secret staging records; use `credentials inspect` and `credentials generations` to inspect them. Update dependent configurations and verify clients before explicitly deleting an old generation. External environment values, SSH identity files, remote copies, and backups remain under their owner's controls.

The agent unit tests use synthetic credentials and an isolated test CLI. They
check configuration sources, masking, key reference resolution, and retirement.
The CLI process test also checks the Linux adapter path on macOS; it does not
exercise a Linux keyring. Real Secret Service or systemd credential storage,
native tmpfs delivery, and migration of existing host caches require Linux
qualification with the matching Go CLI. These checks do not qualify a complete
desktop/model workload.
