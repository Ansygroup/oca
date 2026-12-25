# Linux credential qualification

Use isolated synthetic credentials. These tests do not migrate a developer's real home, replace an existing service deployment, or contact a paid inference provider.

From the CLI checkout, with Go 1.26.12 and Docker available:

```sh
bash live_tests/credentials/run.sh "$PWD/agent" "$PWD/controllers" /absolute/evidence
```

The script compiles for the Docker host architecture and runs:

1. Real Secret Service binary round trips, immutable generations, deletion, locked noninteractive failure, and plaintext-marker checks.
2. Real `systemd-creds` root host-key encryption/decryption. Unprivileged user mode is qualified separately on a compatible OS; failure is not replaced by plaintext storage.
3. Cross-language CLI/Python resolution, explicit VM/Guardrails/MCP/agent migration, repeatability, and a persisted-file marker scan.
4. Agent configuration, OAuth login/refresh/logout, and MCP authorization tests against the real keyring adapter, including separate-process behavior. A real Go CLI/stdio-MCP catalog check verifies direct saved-reference resolution without a host agent or credential bridge on PATH. The Go host OAuth and authorization-ledger key integration has separate regression coverage in `internal/mcphost` and `internal/relay`.
5. A real terminal service over TLS: the production agent resolves a vault reference, executes a command, rejects a wrong token, and repeats after service/key restoration.
6. A real router against a synthetic authenticated inference provider: initial admission, credential generation reload, failed-reload retention, and process restart.
7. The production native sandbox delivery script, private tmpfs file consumption by the installed agent, literal-source removal, and unlink cleanup.
8. Pinned upstream OpenShell certificate generation and registration, protected TLS/JWT persistence, runtime deletion/restoration with unchanged identity, an actual upstream-client mutual-TLS handshake, and key retirement. Private-key scans exclude intended runtime symlinks.

Evidence includes `backend-results.json`, `linux-integration-results.json`, `live-consumer-results.json`, `linux-agent-tests.log`, `live-sandboxcfg.log`, and `live-gateway.log`. Keep logs separate from secret-revealing commands. Test caches are dependencies and are not a production runtime image.

## Linux host checks

The installer check requires a disposable or explicitly selected Linux host with systemd 250 or newer as PID 1, `systemd-creds`, noninteractive sudo, Bash, curl, GNU coreutils, and `lsof`. It does not require Python or Docker. Run as the intended non-root desktop/service user. The installer test skips if ports 8000–8002 or an active deployment are already present. It creates a unique synthetic stage and unit, and cleans up only its own deployment. The separate Guardrails check below requires Docker.

```sh
NOCA_CREDENTIAL_RUNTIME_LIVE=1 \
NOCA_CREDENTIAL_SERVICE_FIXTURE=/absolute/evidence/service-fixture \
/absolute/evidence/vm-linux.test \
  -test.run '^TestLiveSecureCredentialDeployment$' -test.v -test.timeout=4m
```

This validates the real installer and signature verifier using a synthetic service package and a test-only signing trust root. It proves encrypted TLS delivery, verifier-only token persistence, valid/invalid HTTPS requests, ownership-aware status/stop/start, rotation grace, and explicit retirement. It does **not** qualify a production signed service release or an entire GUI workload.

To run this qualification from a development host on a disposable Multipass VM:

```sh
multipass launch 24.04 --name noca-credentials-test --cpus 2 --memory 4G --disk 20G
multipass exec noca-credentials-test -- sudo -n apt-get update
multipass exec noca-credentials-test -- sudo -n apt-get install -y curl lsof
bash live_tests/credentials/multipass.sh noca-credentials-test /absolute/evidence
```

The runner cross-compiles the tests and native service fixture, then disables Python execution inside a private mount namespace for the test processes. It does not remove or modify the VM's installed interpreters. It runs the actual secure installer, rotation and lifecycle checks with Python disabled, rejects a skipped deployment test, and saves `multipass-no-python.log`. The VM must have free ports 8000–8002 and no existing NOCA deployment. The signed synthetic service runs through the VM's real systemd manager.

The separate desktop provisioning check exercises the actual `vm create` provisioning method and stdin wrapper, then checks Xfce, ARM64 Chromium startup, VNC and noVNC. It installs desktop packages and sets a synthetic VNC password, so select only a disposable Ubuntu VM:

```sh
NOCA_MULTIPASS_DESKTOP_LIVE=noca-credentials-test \
  go test ./internal/vm -run '^TestLiveMultipassDesktop' -v -count=1 -timeout=25m
```

The live diagnostics check also requests a deliberately nonexistent apt package and verifies that its actual error, exit status, and full host-side log are retained.

Desktop tools such as websockify still use Python. This desktop check is separate from proving that secure credential deployment needs no Python interpreter.

Multipass and SSH desktop provisioning share the same distribution selection. On ARM64 Debian, provisioning installs the native `chromium` APT package and checks `chromium --version`; it does not run Snap recovery. On Ubuntu (`ID=ubuntu`), it uses the `chromium-browser` path described below. The Multipass live check runs Ubuntu; Debian package selection and failure handling are exercised by shell tests with mocked package commands.

On ARM64 Ubuntu, `chromium-browser` installs Chromium through Snap. Provisioning retries that installation up to three times because APT download retries do not cover Snap Store HTTP failures. It repairs missing default content providers declared in the installed snap metadata, falling back to `snap download`, `snap ack`, and installation of the asserted local package if the daemon's install API fails. Assertion verification remains mandatory, stable-channel updates are restored, and download staging is removed. Provisioning requires a valid Chromium version response: the wrapper can exit successfully while reporting a missing runtime. Desktop provisioning runs installation/configuration, VNC password setup, and service startup as separate operations. Installation and startup scripts contain no passwords. Their failures report the stage, command exit status and diagnostic tail, with a full log saved on the host before VM cleanup. The error prints the log's path (`noca-desktop-*.log` in the host temporary directory, mode `0600`). `noca vm create -v` and `noca vm add -v` print full public diagnostics when each operation finishes. Credential setup output remains suppressed even with `-v`. Local failure logs survive VM deletion but remain subject to the host's temporary-file cleanup policy.

Build the normal Guardrails image, then run the protected delivery check on the same Linux Docker host:

```sh
docker build -t noca/guardrails:0.24.1-py3.12 examples/guardrails
NOCA_GUARDRAIL_CREDENTIAL_LIVE=1 \
/absolute/evidence/guardrail-linux.test \
  -test.run '^TestLiveGuardrailRuntimeCredential$' -test.v -test.timeout=4m
```

It refuses to replace an existing Guardrails container. It exercises the real Guardrails server against a synthetic authenticated model endpoint, checks Docker metadata for the test secret, verifies runtime-file cleanup, and restarts. It does not evaluate a model's safety decisions.

For the OpenShell stdin boundary, the pinned `sandbox exec --no-tty` command must transmit a synthetic stdin marker to a read-only process in a test sandbox. The credential-delivery script check and stdin transport check are separate evidence; a full sandbox/VM desktop task remains a broader product E2E test.

## Regression coverage

Run `go test ./...` on Linux and macOS; the ordinary suite skips opt-in live checks. Run the agent's full unittest suite and the service suites with their declared dependencies. The computer controller admission tests cover bearer-token files, SHA-256 verifiers, strict mode, and scope enforcement. The synthetic secure-deployment fixture exercises the installer contract; it does not qualify a published controller package. See [controller package compatibility](../../controllers/docs/deployment.md#secure-linux-package-compatibility). macOS browser tests require permission to initialize the display framework, even though browser actions are mocked.

Qualification does not imply cleanup of old remote installation stages, arbitrary external credential files, backups, or remote Windows credential persistence. Inspect and retire those under their existing ownership/lifecycle contracts.
