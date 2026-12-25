# NOCA managed gateway lifecycle

This document describes the current gateway-management implementation in NOCA CLI, including provisioning, registration, service supervision, command scoping, sandbox and router use, stop/restart behavior, destructive teardown, failure handling, and the live end-to-end test that proves the lifecycle.

The behavior documented here is based primarily on:

- `live_tests/managed_gateway_e2e.sh`
- `cmd/gateway_managed.go`
- `internal/managedgateway/`
- `internal/openshell/runtime.go`
- the managed sandbox and router call paths

The word **managed** is important. NOCA does not adopt an arbitrary OpenShell gateway, and it does not treat OpenShell's currently active registration as authoritative. It provisions and owns one gateway whose identity is recorded in a strict local manifest.

## Lifecycle at a glance

```text
not configured
    |
    | noca gateway start
    v
provisioning
    |  resolve and hash binaries
    |  validate Docker
    |  allocate name and port
    |  write config, environment, service, and manifest
    |  generate and validate credentials
    |  start service, register endpoint, wait for readiness
    v
running <--------------------------+
    |                              |
    | noca gateway stop         | noca gateway start
    v                              |
stopped ---------------------------+
    |
    | noca gateway destroy
    |  temporarily restart if needed
    |  inventory and delete every hosted sandbox
    |  stop/remove/verify service
    |  remove exact registration
    |  remove gateway state
    v
not configured

The versioned OpenShell binary cache survives destroy.
```

The durable manifest lifecycle values are `provisioning`, `running`, and `stopped`. `connected`, `disconnected`, `stopped`, and `not_configured` are command-facing status values rather than additional manifest states.

## Ownership and identity model

NOCA manages exactly one gateway beneath `~/.noca/openshell/gateway/`. Its manifest is the authority for:

- the generated gateway name;
- the loopback HTTPS endpoint and port;
- the pinned OpenShell version;
- the exact CLI, gateway, and supervisor binaries and their SHA-256 hashes;
- the canonical gateway root and database path;
- the Docker Unix socket and Docker architecture;
- the TLS and JWT locations;
- the operating-system service manager, deterministic service identity, service definition, and definition hash;
- whether NOCA created an OpenShell registration;
- the durable lifecycle and timestamps.

An OpenShell registration is only a client-side address-book entry. It is not proof that the process, data, or service belongs to NOCA. Conversely, OpenShell's active registration is a user-level preference and is not used to choose the gateway for NOCA sandbox, task, router, or log operations.

The managed gateway name has the form:

```text
noca-<12 lowercase hexadecimal characters>
```

The suffix comes from six cryptographically random bytes. The endpoint is always coherent loopback HTTPS:

```text
https://127.0.0.1:<allocated-port>
```

The allocator checks ports in ascending order from `8080` through `65535`. A port is accepted only if both a `127.0.0.1` IPv4 bind and a `0.0.0.0` IPv4 bind can be opened and closed successfully.

The service identity does **not** depend on the random gateway name. It is derived from the SHA-256 hash of the canonical gateway-state directory, using the first 12 hexadecimal characters:

| Runtime | Deterministic identity |
| --- | --- |
| macOS launchd | `com.nvidia.noca.openshell.<root-hash-prefix>` |
| Linux systemd user service | `noca-openshell-<root-hash-prefix>.service` |
| Linux standalone fallback | `noca-openshell-<root-hash-prefix>.standalone` |

This makes the service stable across stop/restart while tying it to the exact canonical gateway root.

## Persistent state

The principal state is:

```text
~/.noca/
├── installation-id
├── sandboxes.yaml
└── openshell/
    ├── .mutation.lock
    ├── v0.1.4/
    │   ├── <host-platform>/
    │   │   ├── openshell
    │   │   └── openshell-gateway
    │   └── supervisor/<linux-docker-platform>/
    │       └── openshell-sandbox
    └── gateway/
        ├── manifest.yaml
        ├── gateway.toml
        ├── gateway.env
        ├── data/
        │   └── openshell.db
        ├── tls/
        │   ├── ca.crt
        │   ├── client/{tls.crt,tls.key}
        │   └── server/{tls.crt,tls.key}
        ├── jwt/{signing.pem,public.pem,kid}
        ├── logs/gateway.log
        └── service/<platform-specific-definition>
```

Files written atomically are created in the destination directory, assigned their final permissions, written, `fsync`ed, renamed into place, and followed by a directory `fsync`. The gateway manifest, configuration, environment, service definition, credentials, and containing directories are intended to remain private to the user. The manifest itself is mode `0600`; managed directories use mode `0700`.

The manifest does not embed private keys. It records paths to credentials and hashes for the non-secret files whose integrity is necessary to prove the managed identity.

### Manifest schema and validation

The current NOCA manifest schema is version 1, independent of OpenShell’s gateway TOML schema version 2. Every load is strict:

- unknown YAML fields are rejected;
- trailing YAML documents or data are rejected;
- ownership must be exactly `owned`;
- lifecycle must be `provisioning`, `running`, or `stopped`;
- OpenShell must be exactly `v0.1.4`;
- the endpoint must be HTTPS on `127.0.0.1`, with a port matching the recorded numeric port;
- binary, TLS, JWT, config, environment, data, database, and service paths must satisfy the expected absolute-path rules;
- all gateway-owned paths must remain within the canonical managed gateway directory, including after symlink resolution;
- the Docker endpoint must be an absolute `unix://` URL;
- the supervisor image must match the compiled digest pin;
- binary, config, environment, and service hashes must be valid SHA-256 values;
- the database must be exactly `<data_dir>/openshell.db`;
- the gateway-root hash and deterministic service identity must recompute correctly;
- the service filename must match that identity;
- creation and update timestamps must exist.

After structural validation, the CLI re-hashes the recorded OpenShell CLI, gateway executable, sandbox supervisor, gateway config, environment file, and service definition. Missing files or hash drift reject the manifest before the requested operation proceeds.

Gateway operations require the supported manifest schema and the exact managed service identity. Incompatible manifests and unowned services are rejected. VM registrations and router credentials have separate storage and lifecycles.

## Concurrency control

`gateway start`, `gateway stop`, and `gateway destroy` acquire `~/.noca/openshell/.mutation.lock`. Acquisition is retried every 100 milliseconds until the command context ends. A competing mutation fails with `another gateway mutation is in progress` if the lock cannot be obtained through that context.

Status and info are observations and do not take the mutation lock. The current `gateway select` path also does not take this lock; it validates the managed name and repairs/selects only that registration.

## Phase 0: prerequisites and binary resolution

On the first `noca gateway start`, NOCA resolves three OpenShell `v0.1.4` components:

1. the host `openshell` CLI;
2. the host `openshell-gateway` service executable;
3. the Linux `openshell-sandbox` supervisor matching the Docker daemon architecture, which can differ from the host architecture on macOS.

The embedded compatibility manifest is itself validated. It must describe exactly the supported release, expected host alias, digest-pinned supervisor image, and the compiled platform asset set. Release URLs are restricted to the NVIDIA/OpenShell `v0.1.4` GitHub release.

For the CLI, NOCA first searches for a compatible external executable, including the explicit override, common per-user locations, `PATH`, and common system locations. A candidate is accepted only if it is executable and reports exactly the pinned version. NOCA installs an atomic symlink in its cache and never modifies the external target.

The gateway executable has a corresponding absolute-path override. The supervisor override is used only when the host can execute the Docker-architecture binary directly. Otherwise, missing components are downloaded from the fixed release, the release checksum manifest is downloaded, the archive SHA-256 is checked, the named executable is safely extracted, and its version or cached content hash is verified as appropriate.

The resolved absolute paths and their actual file hashes are copied into the gateway manifest. This means a later replacement of an external binary behind a cache link is detected as manifest hash drift.

Docker is mandatory for first-time provisioning. `DOCKER_HOST` defaults to `unix:///var/run/docker.sock`; when supplied, it must remain an absolute Unix socket URL. NOCA runs `docker info --format {{.Architecture}}` against that exact socket, records the normalized socket and returned architecture, and resolves the matching sandbox supervisor. A TCP Docker endpoint is rejected.

## Phase 1: clean-state preflight

After resolving binaries, Docker, name, and a candidate port, first-time provisioning canonicalizes and creates the managed root. It then performs a fail-closed preflight before provisioning gateway files.

Preflight inventories the platform's relevant user services, every process holding the intended `openshell.db`, and every listener on the allocated port. It refuses to proceed if:

- a service uses the managed gateway root but no manifest establishes ownership;
- an unverifiable process holds the prospective database;
- an unverifiable process listens on the prospective port; or
- any state already exists inside the managed gateway root without a manifest.

The error explicitly states that no second gateway was started or no files were changed. This prevents an absent or damaged manifest from turning stale state into a second, accidentally adopted gateway.

## Phase 2: provisioning durable files

The initial manifest is assembled with lifecycle `provisioning`. NOCA then:

1. creates `data/`;
2. renders and atomically writes `gateway.toml`;
3. renders and atomically writes `gateway.env`;
4. writes the platform service definition beneath `gateway/service/`;
5. hashes the config, environment, and service definition;
6. saves the strict provisioning manifest;
7. generates or validates the credential set.

Saving the provisioning manifest before credential generation makes an interrupted first start resumable. A later `gateway start` loads the existing manifest, re-renders the service definition while still provisioning, validates or completes the credentials, and continues rather than allocating a different identity.

### Gateway configuration

The generated schema-2 configuration selects the Docker compute driver and enables TLS. It configures:

- the server certificate/key and client CA;
- mTLS user authorization for CLI RPCs and no unauthenticated users;
- file-backed gateway JWT signing keys and the managed gateway identity;
- gateway-scoped `guest_tls_ca`, without distributing user client certificates or keys to sandboxes;
- Docker `sandbox_label`, the selected Unix socket, and `image_pull_policy = "if_not_present"`;
- the numeric supervisor callback endpoint discovered through Docker on macOS, or loopback on native Linux;
- the pinned v0.1.4 supervisor image and matching sandbox runtime override;
- a credential-store encryption-key path within managed state.

JWT `ttl_secs` is omitted. OpenShell owns sandbox bearer-token bootstrap and renewal. NOCA runs gateway configuration preflight before service startup.

### Service environment

Every supervised form receives the same identity-bearing environment:

```text
DOCKER_HOST=<recorded absolute unix socket>
OPENSHELL_GATEWAY_CONFIG=<managed gateway.toml>
OPENSHELL_BIND_ADDRESS=0.0.0.0
OPENSHELL_SERVER_PORT=<recorded port>
OPENSHELL_DB_URL=sqlite:<canonical managed openshell.db>
OPENSHELL_REPLICA_ID=<stable managed gateway name>
```

Persisting `DOCKER_HOST` in the service definition is significant: restart through launchd or systemd does not depend on the shell that originally ran `noca gateway start`.

### Credentials

Credential generation invokes the exact managed gateway binary with `generate-certs` into a temporary bootstrap directory. Server SANs must include:

- `host.openshell.internal`;
- `localhost`;
- `127.0.0.1`;
- the numeric Docker-reachable callback address.

The complete generated set is validated before it replaces the final directories. Validation requires the CA, server/client certificates and keys, JWT signing/public keys, and key ID. Private TLS keys and the JWT signing key must not be group- or world-accessible. The server certificate is parsed and hostname-verified against the required local SANs.

If a complete valid set already exists it is reused. A partial or invalid set can be replaced only while lifecycle is still `provisioning`; once the gateway has left provisioning, credential drift fails closed.

## Phase 3: service installation and start

Before every start, the manager calls `Prepare`. This proves exclusive ownership of the database and gateway root and rejects incompatible service identities. A service that uses the root but has the wrong UID, executable, environment, service definition, or identity is considered unverifiable and blocks mutation.

### macOS launchd

The source plist lives inside the managed root. A symlink is installed in `~/Library/LaunchAgents/`; NOCA refuses to replace a non-symlink or a link whose target is outside its managed root. The plist:

- runs the exact gateway executable;
- embeds the five recorded environment values;
- enables `RunAtLoad` and `KeepAlive`;
- directs stdout and stderr to `gateway/logs/gateway.log`.

An already loaded verified service is `kickstart`ed. Otherwise it is bootstrapped into the current GUI user domain.

### Linux systemd user service

The source unit also lives inside the managed root and is linked into `~/.config/systemd/user/`. It runs the exact executable, declares the managed non-secret settings with inline `Environment=` entries, restarts automatically, and is enabled for the default user target. Inline settings are visible to `systemctl show`, so ownership checks can verify them. Values use systemd quoting and percent escaping; executable arguments also escape command-dollar expansion. The separate hashed environment file remains a managed artifact. `EnvironmentFile=` is not used: its path grammar differs from command quoting, and its assignments are absent from the environment reported by `systemctl show`.

NOCA performs `systemctl --user daemon-reload` followed by `enable --now`. If the user systemd manager is unavailable at the reload step, it switches to the standalone fallback. Other systemd start failures are returned rather than silently changing supervision models.

### Linux standalone fallback

The fallback removes only the verified managed systemd link/definition, writes a hashed standalone state definition, records lifecycle `stopped` before launch, starts the exact gateway executable in a new process group with the same environment, appends output to `gateway.log`, and records its PID in the manifest. Future observations require the PID's UID, executable, and complete expected environment to match.

### Idempotency

If the exact recorded service is already present and running, start updates/preserves lifecycle `running` without launching a duplicate. This is why repeated `noca gateway start` returns the same name and endpoint.

After service initiation, the manifest is saved as `running`, but the top-level start command is not complete yet: registration and network readiness must also succeed.

## Phase 4: OpenShell registration and readiness

NOCA lists OpenShell registrations in JSON and reconciles only the manifest name:

- if that name exists at a different endpoint, start fails with registration drift;
- if it exists at the expected endpoint, NOCA selects it;
- if absent, NOCA adds the exact loopback endpoint as a local registration using `OPENSHELL_LOCAL_TLS_DIR=<manifest tls_dir>`, records `registration_created: true`, saves the manifest, and selects it.

Unrelated registrations are neither adopted nor deleted. First start does select the managed registration because OpenShell registration is part of initial setup. Later NOCA operations still do not rely on that active selection.

Readiness is polled every 500 milliseconds for at most 45 seconds by invoking OpenShell with explicit `--gateway <manifest-name> --gateway-endpoint <manifest-endpoint>`. Start succeeds only when status is `connected`, authentication is `authenticated`, and the reported version normalizes to exactly `0.1.4`. The top-level command then saves lifecycle `running` again and renders its success contract.

JSON start output has this shape:

```json
{
  "gateway": "noca-...",
  "server": "https://127.0.0.1:...",
  "status": "connected",
  "version": "v0.1.4",
  "ownership": "owned",
  "lifecycle": "running"
}
```

## Normal runtime scoping

Every managed operation derives gateway name and endpoint from the manifest and injects both flags into the OpenShell command:

```text
--gateway <manifest.name> --gateway-endpoint <manifest.endpoint>
```

Manifest-level creation and router configuration also inject `--workspace default`. Record-level consumers use the sandbox record's workspace, defaulting blank workspaces to `default`.

The argument binder removes supplied gateway/workspace scope, validates it, and rebuilds one canonical scope. It rejects:

- a gateway name without a gateway endpoint or vice versa;
- duplicate flags with conflicting values;
- explicit identity different from the manifest;
- a workspace different from the sandbox record.

This command-line scope takes precedence over all of the following:

- whichever OpenShell registration is active;
- `OPENSHELL_GATEWAY`;
- `OPENSHELL_GATEWAY_ENDPOINT`;
- `OPENSHELL_WORKSPACE`.

The live E2E test proves this with an active, unreachable decoy registration and deliberately hostile environment variables. Status, info, sandbox creation/list/status/info/edit/MCP/task/log operations, router start, and router probe continue to use the manifest gateway, while the decoy remains active.

### Sandbox identity and ownership

New managed sandboxes are created in workspace `default` through the manifest-bound runtime. The local record captures:

- the NOCA sandbox name;
- the live OpenShell object ID;
- workspace;
- gateway name and endpoint;
- installation ID;
- a snapshot of the ownership labels.

The live object carries:

```text
noca.nvidia.com/managed-by=noca-cli
noca.nvidia.com/installation-id=<local installation-id>
```

For existing records, both gateway fields must either be absent or present. A one-sided binding is rejected. A complete binding must exactly equal the current manifest. Records with neither gateway field use the manifest and their recorded/default workspace without being rewritten merely because they were read.

### Router relationship

The router is an independent native host HTTP process on fixed port `8090`. Sandboxes use `http://host.openshell.internal:8090/v1` through the generated router policy block. No OpenShell provider/profile or inference-route setup occurs. Conflicting endpoint configuration is rejected; an occupied port fails without fallback or unverified process termination.

```text
sandbox → OpenShell HTTP enforcement → host-local router :8090 → configured provider
```

The built-in probe repairs the owned router policy block and checks this path without calling an upstream model. Real provider tests separately establish upstream connectivity. The router retains credentials and chooses the model per request; OpenShell handles sandbox bearer tokens independently.

## Status, info, and select

### `noca gateway status`

If no manifest exists, text output explains how to start and JSON returns:

```json
{"status":"not_configured"}
```

Otherwise status calls the explicitly scoped OpenShell status endpoint. A connection error produces a `disconnected` view and diagnostic, but the command still renders the managed view instead of following an unrelated active registration.

The service observer then compares durable lifecycle to actual state. It inventories the recorded service, service executable/environment, database users, and port listeners. Its actual lifecycle and safety diagnostic override stale display assumptions. When the service is proven stopped, the visible status becomes `stopped`; an expected connection-refused diagnostic is suppressed.

### `noca gateway info`

Info intentionally uses the same scoped status implementation. OpenShell's native `gateway info` can describe the independently active registration and does not honor explicit connection scope consistently, so NOCA does not merge it into the managed view.

### `noca gateway select <name>`

Select is a repair operation, not a way to adopt a gateway. The supplied name must exactly equal the manifest name. It rejects external names, rejects endpoint drift, adds the missing exact registration if necessary, and then selects it. With no manifest, it reports not configured.

## Stop lifecycle

`noca gateway stop` acquires the mutation lock and loads the hash-validated manifest. It is idempotent.

The service manager first prepares and verifies ownership. It then locates the exact observed service. For launchd it performs `bootout`; for systemd it performs `disable --now`; for standalone it sends `SIGTERM` to the verified PID.

Stopping is not considered complete when the supervisor command merely returns. For up to 90 seconds, at 250-millisecond intervals, NOCA proves all of the following:

1. the observed PID is no longer alive;
2. that PID no longer holds the SQLite database;
3. the service is no longer loaded;
4. no process listens on the gateway port.

If no service is found, any database holder or port listener still blocks the stopped transition. Only after these conditions are clear does NOCA clear the standalone PID, set lifecycle `stopped`, and save the manifest.

OpenShell stops its managed workloads while preserving their persisted running intent. The service definition allows 60 seconds for graceful shutdown (`ExitTimeOut` on launchd; `TimeoutStopSec` and `KillMode=mixed` on systemd). This avoids terminating the compute driver before its stop sweep finishes.

Stop deliberately preserves:

- the OpenShell registration;
- gateway configuration and credentials;
- the SQLite database;
- Docker sandbox/container state;
- `sandboxes.yaml`;
- all pinned binaries and downloaded caches.

The JSON stop contract reports the same gateway/server/ownership with `status` and `lifecycle` both `stopped`.

## Restart lifecycle

`noca gateway start` with an existing stopped manifest never allocates a new name, endpoint, port, database, or credential identity. It:

1. validates the manifest structure and every recorded file hash;
2. rejects old manifest schemas and reconciles exclusive ownership;
3. validates the existing credential set;
4. starts the exact recorded service or verified fallback;
5. repairs/selects the exact registration;
6. waits for the same endpoint to report connected at `v0.1.4`;
7. saves lifecycle `running`.

The persistence gate must verify the same sandbox object and saved file after a graceful stop/start, then exercise exec and inference again. Gateway health may become available while supervisors are still reconnecting. Forced shutdown recovery is a separate gate: v0.1.4 can reject a supervisor session when a running workload was left behind by an interrupted stop sweep.

## Destroy lifecycle

`noca gateway destroy` is intentionally stronger than stop. It permanently deletes **every live sandbox hosted by this gateway in every workspace**, not only locally tracked sandboxes or sandboxes carrying the current installation labels.

The command acquires the mutation lock, loads and validates the manifest, resolves the pinned runtime, and proves there is exactly one registration with the manifest name and endpoint. It refuses to mutate when:

- the registration is missing;
- its endpoint has changed;
- the managed name appears more than once.

In a non-interactive session, `--yes` is mandatory. In an interactive terminal, omission prompts:

```text
Destroy gateway <name> and permanently delete every sandbox hosted by it? [y/N]:
```

Only `y` or `yes`, case-insensitively, proceeds. Cancellation performs no gateway mutation after the pre-confirmation validations.

### Destruction sequence

After confirmation, destruction runs in this exact order:

1. Observe actual service state rather than trusting the manifest lifecycle.
2. Reject unsafe observer diagnostics such as an unverifiable process, service, database holder, listener, or additional service using the root. A simple manifest-versus-observed lifecycle mismatch is reconcilable.
3. If actually stopped, start the exact gateway and wait for readiness. The database must be online to inventory all live sandboxes.
4. List sandboxes with explicit managed name/endpoint, `--all-workspaces`, pages of 100, and JSON output.
5. Validate every inventory entry has both name and workspace and that no workspace/name pair is duplicated.
6. After the complete inventory is collected, delete each sandbox with explicit gateway, endpoint, and its own workspace. The first deletion error aborts teardown, leaving gateway state available for diagnosis/retry.
7. Clear the local `sandboxes.yaml` registry only after all live deletions succeed.
8. Stop the service using the normal verified stop path and remove only the managed service link.
9. Prove no managed/managed-root service is loaded, no process holds the database, and no process listens on the port.
10. Re-check the exact registration to prevent a time-of-check/time-of-use identity drift.
11. Remove only the manifest-named OpenShell registration.
12. Verify the service/database/listener state again. If this fails, report that registration was removed but retain managed state for recovery.
13. Recursively remove `~/.noca/openshell/gateway/`.

The successful JSON result is:

```json
{"gateway":"noca-...","destroyed":true}
```

The fixed `~/.noca/openshell/v0.1.4/` cache is outside the removed gateway directory and is deliberately retained. Unrelated OpenShell registrations are not removed, and destroy does not deliberately change their stored definitions.

## Failure boundaries and retry semantics

The lifecycle is deliberately resumable, but it is not one filesystem-wide transaction. Understanding its commit points matters during recovery:

- First provisioning saves a `provisioning` manifest before credentials are generated. If credential generation fails, the same identity and partially provisioned root remain for a corrected `gateway start` retry.
- The service manager saves lifecycle `running` after it starts or recognizes the service. Registration reconciliation and the 45-second readiness check happen afterward. A registration error or readiness timeout can therefore leave a genuinely running service with an unsuccessful top-level command. Retrying start reuses and revalidates that service; it does not create another gateway.
- Registration creation and manifest persistence are separate external/local operations. A retry always inventories registrations and reconciles by exact name and endpoint, making a previously completed add safe to encounter again.
- A stop failure does not deliberately commit lifecycle `stopped`. The OS stop may nevertheless have completed before a later proof failed. `gateway status` observes actual state without rewriting the manifest, and a later stop/start reconciles the mismatch under the mutation lock.
- Destroy first builds a complete validated inventory, but sandbox deletion is sequential and externally durable. If deletion fails midway, already deleted sandboxes remain deleted, later ones remain hosted, the local registry has not yet been cleared, and the gateway is retained for diagnosis and retry.
- Once every live sandbox is deleted, the local registry is cleared before service removal. A later service-removal failure therefore leaves a gateway with no hosted sandboxes and an empty local registry, but preserves the manifest and gateway root.
- Registration removal occurs only after two service-quiescence proofs and an exact-registration recheck. If the final post-removal proof fails, the registration is gone but the managed root is intentionally retained, and the error explicitly describes that partial state.
- The gateway directory is the last durable ownership evidence removed. The versioned binary cache is never part of that final deletion.

These boundaries explain why recovery should normally use the same lifecycle command again after inspecting its diagnostic. Manually deleting the manifest, database, service link, or registration can remove the evidence the manager needs to distinguish owned state from foreign state.

## Fail-closed process and service ownership

Lifecycle mutation is based on multiple mutually reinforcing observations rather than a PID file alone.

For a service to be treated as managed, NOCA checks the user ID, service manager, deterministic managed identity, exact executable, expected environment, database path, and service-definition location. Symlinks are canonicalized before containment checks.

Before start, stop, or removal, the manager inventories all processes that have the SQLite database open and all processes listening on the gateway port. Every such PID must correspond to a verified managed service. Unknown PIDs are reported and are never killed automatically.

Observation also rejects an additional service that uses the gateway root, even when the recorded service itself looks healthy. Removal refuses to unlink a normal file in the user's service directory and refuses to follow/remove a service link whose target falls outside the managed gateway root.

This policy favors leaving recoverable state behind over deleting data when identity is ambiguous.

## Live E2E lifecycle proof

`live_tests/managed_gateway_e2e.sh` is a destructive host integration test, not a normal setup script. It exercises real Docker, OpenShell, sandbox images, router networking, and user-level service state.

### Required acknowledgement and prerequisites

The script exits unless:

```bash
NOCA_E2E_DESTROY_ALL=YES ./live_tests/managed_gateway_e2e.sh
```

It requires `go`, `jq`, `docker`, `curl`, `python3`, `awk`, `grep`, and `sed`, plus Bash, network/registry access, and a reachable Docker daemon. `RUN_CODE_TESTS=0` skips `go test ./...` and optional lint. `RUN_TUI_LOG_SMOKE=1` adds the interactive log-viewer test and requires `expect`.

### Safety preflight and backup

Before building or provisioning, the test refuses to run when it sees:

- an existing managed manifest;
- any tracked sandbox entry in `~/.noca/sandboxes.yaml`;
- a live router PID from `~/.noca/router.pid`;
- an unreachable Docker daemon.

It records the previously active OpenShell registration when a compatible CLI is already available. It backs up router config/log, MCP server registry, sandbox registry, and records whether installation identity/lock files already existed. It removes the MCP registry for deterministic synchronization during the test.

### Test sequence

The test then performs and asserts the following full sequence:

1. Builds the current checkout into a temporary `noca` binary and prints its version.
2. Unless disabled, runs all Go tests and runs `golangci-lint` when installed.
3. Starts a fresh gateway and asserts connected/owned/running JSON, generated name, manifest identity/endpoint, exact OpenShell version, and manifest CLI hash.
4. Calls start again and proves name and endpoint are unchanged.
5. Stops, observes stopped status, restarts, and proves the same gateway reconnects.
6. Adds and activates an unreachable external decoy at `http://127.0.0.1:9`.
7. Proves `noca gateway select <decoy>` is rejected.
8. Sets hostile OpenShell gateway, endpoint, and workspace environment variables for subsequent NOCA commands.
9. Proves managed status and info still return the real connected identity without changing the active decoy.
10. Proves the new gateway has no live sandboxes.
11. Creates a primary unlinked sandbox, discovers its generated name from list output, and checks local ID/name, managed gateway binding, endpoint, default workspace, live object ID, ready state, and empty VM link.
12. Fetches the live object directly through the explicit managed scope and verifies name, object ID, workspace, phase, and both ownership labels.
13. Exercises record-scoped status/info, parser enable/disable, MCP synchronization, and task listing, checking the decoy remains active.
14. Optionally writes a known sandbox log line and opens/quits the interactive managed log viewer under hostile environment scope.
15. Replaces the router config temporarily with a free loopback port, one local provider, and one route alias.
16. Starts the router through the scoped command, polls until healthy, verifies listen address/provider/route counts and the HTTP health endpoint, then repairs router policy and probes the fixed HTTP endpoint from the sandbox.
17. Re-checks that the decoy is still active and the manifest-recorded CLI hash still matches.
18. Creates a second sandbox, confirms two exist, individually destroys the second through its record scope, and confirms only the first remains.
19. Stops the router and verifies it is unhealthy.
20. Stops the gateway, re-selects the decoy, and destroys the stopped gateway with `--yes`.
21. This implicitly proves destroy restarts a stopped gateway, deletes the remaining sandbox, clears the local sandbox registry, removes only the exact managed registration, and completes service teardown.
22. Verifies the manifest and entire gateway state directory are absent.
23. Verifies the `v0.1.4` binary cache remains.
24. Verifies the unrelated decoy registration still exists.
25. Removes the decoy, restores the previously active registration when possible, and reports success.

The test deliberately does not link a VM, so VM link/unlink, persisted task execution, and Lite task send/view are outside this lifecycle proof.

### Exit trap and recovery behavior

The E2E script installs cleanup traps before the destructive portion. On success, failure, interrupt, or termination, cleanup:

1. stops the test router if the script started it or a router PID remains;
2. destroys the test-owned gateway if normal teardown did not finish and the manifest still exists;
3. removes the decoy registration;
4. re-selects the originally active registration when known;
5. restores the backed-up router config/log, MCP registry, and sandbox registry;
6. removes installation identity files only if they did not predate the test and no managed manifest remains;
7. removes the test's temporary build/output directory;
8. exits with the original status.

Automatic cleanup is best effort. A failed automatic gateway destroy prints the manifest path for manual inspection rather than concealing the failure. The pinned binary cache, pulled Docker layers, and extracted sandbox package caches intentionally remain.

## Operator command summary

| Command | Main effect | Preserved state | Important refusal conditions |
| --- | --- | --- | --- |
| `noca gateway start` | Provision or start the one manifest-owned service, reconcile registration, wait for pinned-version readiness | Existing name, endpoint, database, sandboxes, credentials | Manifest/hash drift, foreign service/PID/listener, endpoint drift, bad credentials, readiness timeout |
| `noca gateway status` | Read explicitly scoped network status and enrich it with observed service state | Everything | Invalid manifest; otherwise connection failures are rendered as managed diagnostics |
| `noca gateway info` | Same safe managed view as status | Everything | Same as status |
| `noca gateway select <managed-name>` | Repair/add and select only the manifest registration | Gateway data and unrelated registrations | External name, endpoint drift, invalid/missing manifest |
| `noca gateway stop` | Stop verified service and prove PID/database/listener/service quiescence | Registration, database, sandboxes, credentials, cache | Unverified ownership, lingering PID/database/listener/service |
| `noca gateway destroy [--yes]` | Delete all hosted sandboxes, registry, service, registration, and gateway directory | Pinned binary cache and unrelated registrations | Missing/duplicate/drifted registration, denied confirmation, unsafe state, deletion or quiescence failure |

## Practical recovery rules

- If status says `stopped`, use `noca gateway start`; do not add a new registration manually.
- If the active OpenShell selection was changed, normal NOCA operations remain manifest-scoped. Use `noca gateway select <manifest-name>` only when the OpenShell selection itself needs restoration.
- If a recorded file hash changed, restore the exact managed file or intentionally destroy and reprovision after ensuring sandbox data is no longer needed. Do not edit the manifest to bless unknown state.
- If an unknown PID holds the database or port, inspect it manually. NOCA will not terminate it.
- If destroy partially fails, retain `~/.noca/openshell/gateway/` for diagnosis and retry. The teardown order is designed to keep identity evidence until service and registration removal have been proven safe.
- Treat `gateway destroy` as irreversible for every sandbox on that gateway, including objects absent from the local registry and objects in non-default workspaces.
