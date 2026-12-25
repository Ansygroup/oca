#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Fresh gateway -> router -> sandbox agent -> separate exec scorer."""
import argparse
import json
import os
from pathlib import Path
import re
import shlex
import signal
import shutil
import socket
import subprocess
import sys
import time
import uuid

from state_backup import BACKUP_NAME, StateBackup

HERE = Path(__file__).resolve().parent
REPO = HERE.parent.parent
KEYS = ("NVIDIA_API_KEY", "OPENAI_API_KEY", "ANTHROPIC_API_KEY")
STATE_DIR_NAME = ".noca"
GATEWAY_MANIFEST = Path("openshell/gateway/manifest.yaml")


def parse_env_line(line, path, number):
    """Return a supported key/value pair, or None for an unrelated line."""
    key, separator, value = line.partition("=")
    key = key.strip()
    if key.startswith("export") and key[6:7].isspace():
        key = key[6:].strip()
    if not separator or key not in KEYS:
        return None
    try:
        parts = shlex.split(value, comments=True, posix=True)
    except ValueError as error:
        raise ValueError(f"{path}:{number}: invalid quoting for {key}") from error
    if len(parts) > 1:
        raise ValueError(f"{path}:{number}: quote values containing spaces")
    return key, parts[0] if parts else ""


def load_env(environ, paths):
    """Parse only the three keys as data, never source/execute dotenv files."""
    values = {}
    for path in paths:
        if not path.exists():
            continue
        for number, line in enumerate(path.read_text().splitlines(), 1):
            entry = parse_env_line(line, path, number)
            if entry is not None:
                key, value = entry
                values[key] = value
    return dict(environ, **{key: environ.get(key) or value for key, value in values.items()})


def manifest_cli_path(manifest):
    """Read a single-line CLI path from the Go-generated gateway manifest."""
    for line in manifest.splitlines():
        if line.startswith("cli_path:"):
            value = line.partition(":")[2].strip()
            value = decode_manifest_path(value)
            if value.startswith("/"):
                return value
            break
    raise RuntimeError("Gateway manifest has no valid pinned CLI")


def decode_manifest_path(value):
    """Decode plain or quoted path scalars; plain paths are not shell words."""
    if value.startswith('"'):
        try:
            return json.loads(value)
        except ValueError:
            return ""
    if value.startswith("'"):
        if not value.endswith("'") or "'" in value[1:-1].replace("''", ""):
            return ""
        return value[1:-1].replace("''", "'")
    return value


def preflight(state, *, restoring=False):
    if not restoring and (state / BACKUP_NAME).exists():
        raise RuntimeError("Unrestored host backup exists; finish cleanup, then run "
                           "python3 live_tests/providers/run.py --restore-backup")
    if any((state / "operations/openshell-gateway").glob("*.yaml")):
        raise RuntimeError("Gateway destruction is incomplete; finish gateway cleanup first")
    if (state / GATEWAY_MANIFEST).exists():
        raise RuntimeError("A managed gateway already exists; use a clean test account. Existing resources were not changed.")
    registry = state / "sandboxes.yaml"
    if registry.exists() and re.search(r"^\s*-\s+id:", registry.read_text(), re.M):
        raise RuntimeError("Tracked sandboxes already exist; use a clean test account")
    pidfile = state / "router.pid"
    if pidfile.exists():
        try:
            pid = int(pidfile.read_text().strip())
            if pid <= 0:
                raise ValueError("invalid router PID")
            os.kill(pid, 0)
        except ProcessLookupError:
            pass
        else:
            raise RuntimeError("A router process already exists; use a clean test account")
    if not restoring:
        require_router_port_available()


def require_router_port_available():
    with socket.socket() as listener:
        # Match the router's reusable listener so connections in TIME_WAIT
        # after cleanup do not block the next provider's preflight.
        listener.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        try:
            listener.bind(("0.0.0.0", 8090))
        except OSError as error:
            raise RuntimeError("Fixed router port 8090 is unavailable; stop its owner before running this test") from error


class Runner:
    def __init__(self, cli, env, output):
        self.cli, self.env, self.output = str(cli), env, output
        self.index = 0

    def redact(self, value):
        # TimeoutExpired can contain bytes even when text=True.
        if isinstance(value, bytes):
            value = value.decode('utf-8', errors='replace')
        value = value or ''
        for key in KEYS:
            secret = self.env.get(key)
            if secret:
                value = value.replace(secret, '[REDACTED]')
        return value

    def log(self, text):
        with (self.output / 'commands.log').open('a', encoding='utf-8') as stream:
            stream.write(self.redact(text))

    def log_result(self, status, stdout='', stderr=''):
        for label, content in (('stdout', stdout), ('stderr', stderr)):
            if content:
                self.log(f'{label}:\n{self.redact(content).rstrip()}\n')
        self.log(f'exit: {status}\n')

    def command(self, args, timeout=300):
        self.index += 1
        args = [str(x) for x in args]
        command = shlex.join([self.redact(arg) for arg in args])
        location = f'{self.output / "commands.log"}, command #{self.index}'
        # Write the command before starting so interrupted runs remain traceable.
        self.log(f'\n=== Command #{self.index} ===\n$ {command}\n')
        try:
            result = subprocess.run(args, env=self.env, cwd=REPO,
                                    capture_output=True, text=True, timeout=timeout)
        except subprocess.TimeoutExpired as error:
            self.log_result(f'timeout after {timeout}s', error.stdout, error.stderr)
            raise RuntimeError(f'Command timed out after {timeout}s; see {location}') from None
        except OSError as error:
            self.log_result('could not start', stderr=str(error))
            raise RuntimeError(f'Command could not start; see {location}') from None
        self.log_result(result.returncode, result.stdout, result.stderr)
        if result.returncode:
            raise RuntimeError(f'Command failed ({result.returncode}); see {location}')
        return self.redact(result.stdout)

    def cli_command(self, *args, **kwargs):
        return self.command([self.cli, *args], **kwargs)


def wait_for_task(runner, sandbox, task_id, timeout=1200):
    """Wait for the pre-approved task; unexpected feedback requests fail the test."""
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        status = json.loads(runner.cli_command("task", "status", sandbox, "--task-id", task_id))
        state = status.get("state")
        if state == "completed":
            return status
        if state in ("failed", "stopped", "interrupted", "paused"):
            reason = (status.get("final") or {}).get("conclusion", state)
            raise RuntimeError(f"Task {task_id} ended in {state}: {reason}")
        if state == "awaiting_feedback":
            raise RuntimeError("Pre-approved task unexpectedly requested approval or human input")
        time.sleep(2)
    raise RuntimeError(f"Task {task_id} exceeded {timeout} seconds")


def find_active_gateway(runner, state):
    # Gateway start may change OpenShell's active registration. Preserve it.
    candidates = sorted((state / "openshell").glob("v*/**/openshell"))
    existing_openshell = shutil.which("openshell") or next(
        (str(path) for path in candidates if os.access(path, os.X_OK)), None)
    original_active = None
    if existing_openshell:
        registrations = json.loads(runner.command([existing_openshell, "gateway", "list", "--output", "json"]))
        if isinstance(registrations, dict):
            registrations = registrations.get("gateways", [])
        original_active = next((item["name"] for item in registrations if item.get("active")), None)
    return existing_openshell, original_active


def configure_router_routes(runner, config):
    # Exercise user-facing provider and route setup, as managed_gateway_e2e does.
    for name, provider in config["providers"].items():
        runner.cli_command("router", "provider", "create", "--name", name,
            "--type", provider["type"], "--base-url", provider["base_url"],
            "--api-key-env", provider["api_key_env"], "--from-existing")
    for alias, route in config["routes"].items():
        runner.cli_command("router", "route", "add", "--alias", alias,
            "--provider", route["provider"], "--model", route["model"],
            "--capability", route["capability"], "--timeout", str(route["timeout"]))


def create_test_sandbox(runner, agent_image):
    create = ["--output", "json", "sandbox", "create"]
    if agent_image:
        create += ["--agent-image", agent_image]
    runner.cli_command(*create, timeout=900)
    sandboxes = json.loads(runner.cli_command("--output", "json", "sandbox", "list"))["sandboxes"]
    if len(sandboxes) != 1 or sandboxes[0]["state"] != "ready":
        raise RuntimeError("Expected exactly one fresh ready sandbox")
    sandbox = sandboxes[0]["name"]
    return sandbox


def collect_task_diagnostics(runner, sandbox, task_id, output):
    # Preserve public task diagnostics even when the model or task fails.
    for command in ("status", "result", "events", "logs"):
        try:
            payload = runner.cli_command("task", command, sandbox, "--task-id", task_id)
            (output / f"task-{command}.json").write_text(payload)
        except Exception as error:
            (output / f"task-{command}.error.txt").write_text(str(error))


def run_sandbox_task(runner, state, gateway, sandbox, config_path, output, vm):
    # Read just the pinned executable scalar, not credentials or unrelated state.
    manifest = (state / GATEWAY_MANIFEST).read_text()
    openshell = manifest_cli_path(manifest)
    scope = [openshell, "--gateway", gateway["gateway"], "--gateway-endpoint", gateway["server"], "--workspace", "default"]
    def execute(argv, timeout):
        return runner.command(scope + ["sandbox", "exec", "--name", sandbox,
            "--no-tty", "--timeout", str(timeout), "--", *argv], timeout=timeout + 30)
    runner.cli_command("router", "probe", sandbox)
    token = uuid.uuid4().hex
    task_id = f"router-live-{token}"
    filename = f"provider-proof-{token}.txt"
    write_command = f"printf '%s\\n' '{token}' > {filename}"
    read_command = f"cat {filename}"
    fixture = {"filename": filename, "expected_content": token + "\n",
               "write_command": write_command, "read_command": read_command}
    input_path = output / "input.json"
    input_path.write_text(json.dumps(fixture, indent=2) + "\n")
    remote_input = "/sandbox/workspace/input.json"
    uploaded_config = output / "config.toml"
    agent_config = config_path.with_suffix(".toml")
    if not agent_config.exists():
        agent_config = HERE / "agent.toml"
    uploaded_config.write_text(agent_config.read_text())
    # Upload refuses overwrites. Explicitly install the fixture only inside this
    # freshly created test sandbox, preserving the public upload protection.
    staged_config = output / f"router-e2e-{token}.toml"
    staged_config.write_text(uploaded_config.read_text())
    runner.cli_command("sandbox", "upload", sandbox, "--no-git-ignore", str(staged_config), "/app/config/")
    execute(["python3", "-c", "import os, sys; os.replace(sys.argv[1], sys.argv[2])",
             f"/app/config/{staged_config.name}", "/app/config/config.toml"], 30)
    runner.cli_command("sandbox", "upload", sandbox, "--no-git-ignore", str(input_path), "/sandbox/workspace/")
    runner.cli_command("sandbox", "link", sandbox, vm)
    (output / "run.json").write_text(json.dumps({"gateway": gateway["gateway"], "sandbox": sandbox,
        "filename": filename, "task_id": task_id, "token": token, "vm": vm}, indent=2) + "\n")
    query = (f"Use task_command to run `{write_command}`, then `{read_command}` "
             f"in the sandbox task directory. Verify the output is `{token}` and finish.")
    print(f"[{config_path.stem}] Starting through noca task start", flush=True)
    try:
        runner.cli_command("task", "start", sandbox, "--task-id", task_id, "--query", query,
                           "--approve-tools")
        wait_for_task(runner, sandbox, task_id)
    finally:
        collect_task_diagnostics(runner, sandbox, task_id, output)
    if not (output / "task-result.json").is_file() or not (output / "task-events.json").is_file():
        raise RuntimeError("Task evidence could not be collected")
    for local in (HERE / "scorer.py", output / "task-result.json", output / "task-events.json"):
        runner.cli_command("sandbox", "upload", sandbox, "--no-git-ignore", str(local), "/sandbox/workspace/")
    print(f"[{config_path.stem}] Scoring through a separate sandbox exec", flush=True)
    result = json.loads(execute(["python3", "/sandbox/workspace/scorer.py",
        "--input", remote_input, "--result", "/sandbox/workspace/task-result.json",
        "--events", "/sandbox/workspace/task-events.json"], 60))
    (output / "score.json").write_text(json.dumps(result, indent=2) + "\n")
    if not result["passed"]:
        raise RuntimeError("Scorer rejected the run")


def cleanup_provider(runner, state, backup, *, started_router, started_gateway):
    cleanup_errors = []
    if started_router:
        try:
            runner.cli_command("router", "stop")
        except Exception as error:
            cleanup_errors.append(str(error))
    if started_gateway and (state / GATEWAY_MANIFEST).exists():
        try:
            runner.cli_command("gateway", "destroy", "--yes")
        except Exception as error:
            cleanup_errors.append(str(error))
    if not cleanup_errors:
        try:
            backup.restore(lambda state: preflight(state, restoring=True), runner.command)
        except Exception as error:
            cleanup_errors.append(str(error))
    if cleanup_errors:
        raise RuntimeError(f"Cleanup/restore failed; host backup retained at {backup.root}. "
                           "Finish gateway/router cleanup, then run "
                           "python3 live_tests/providers/run.py --restore-backup. "
                           + "; ".join(cleanup_errors))


def run_provider(cli, env, config_path, output, vm, agent_image=None):
    config = json.loads(config_path.read_text())
    state = Path.home() / STATE_DIR_NAME
    preflight(state)
    output.mkdir(parents=True, mode=0o700)
    runner = Runner(cli, env, output)
    runner.command(["docker", "info"], timeout=30)
    existing_openshell, original_active = find_active_gateway(runner, state)
    # The managed router endpoint is fixed; preflight rejects a running router.
    config["listen"] = "127.0.0.1:8090"
    config["public_url"] = "http://host.openshell.internal:8090/v1"  # NOSONAR: approved same-host transport
    backup = StateBackup(state)
    backup.create(existing_openshell, original_active)
    started_gateway = False
    started_router = False
    try:
        (state / "mcp/servers.yaml").unlink(missing_ok=True)
        router_path = state / "router.yaml"
        router_path.write_text(json.dumps({**config, "providers": {}, "routes": {}}, indent=2) + "\n")
        router_path.chmod(0o600)
        (output / "router.json").write_text(json.dumps(config, indent=2) + "\n")
        print(f"[{config_path.stem}] Creating fresh gateway, router and sandbox", flush=True)
        started_gateway = True  # Also clean partial provisioning if start fails.
        gateway = json.loads(runner.cli_command("--output", "json", "gateway", "start"))
        configure_router_routes(runner, config)
        started_router = True
        runner.cli_command("router", "start")
        sandbox = create_test_sandbox(runner, agent_image)
        run_sandbox_task(runner, state, gateway, sandbox, config_path, output, vm)
    finally:
        cleanup_provider(runner, state, backup, started_router=started_router,
                         started_gateway=started_gateway)


def validate_live_args(parser, args):
    if not args.vm:
        parser.error("--vm is required for live tests")
    args.providers = args.providers or ["nvidia", "openai", "anthropic"]
    if any(provider not in ("nvidia", "openai", "anthropic") for provider in args.providers):
        parser.error("providers must be nvidia, openai, or anthropic")
    args.providers = list(dict.fromkeys(args.providers))
    env_paths = [args.env_file] if args.env_file else [REPO / ".env", HERE / ".env"]
    if args.env_file and not args.env_file.is_file():
        parser.error("--env-file does not exist")
    env = load_env(os.environ, env_paths)
    for key in (provider.upper() + "_API_KEY" for provider in args.providers):
        if not env.get(key):
            parser.error(f"Missing {key}; set it in the environment, ../../.env, or .env")
    return env


def run_selected_providers(args, cli, env, output):
    summary = {}
    for provider in args.providers:
        try:
            run_provider(cli, env, HERE / "configs" / f"{provider}.json", output / provider, args.vm, args.agent_image)
            summary[provider] = {"passed": True}
        except Exception as error:
            summary[provider] = {"passed": False, "error": str(error)}
        print(f"[{provider}] {json.dumps(summary[provider])}", flush=True)
        (output / "summary.json").write_text(json.dumps(summary, indent=2) + "\n")
        if (Path.home() / STATE_DIR_NAME / BACKUP_NAME).exists():
            break  # Preserve the failed run for recovery; do not overwrite it.
    print(f"Artifacts: {output}")
    return 0 if all(result["passed"] for result in summary.values()) else 1


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("providers", nargs="*", metavar="PROVIDER", help="nvidia, openai, anthropic (default: all)")
    parser.add_argument("--cli", type=Path, help="Existing CLI binary; otherwise build this checkout")
    parser.add_argument("--env-file", type=Path, help="Explicit dotenv file (instead of default files)")
    parser.add_argument("--restore-backup", action="store_true", help="Restore saved host files after test gateway/router cleanup")
    parser.add_argument("--vm", help="Existing VM registration for the CLI link requirement; the task uses only sandbox-local tools")
    parser.add_argument("--agent-image", help="Optional sandbox image override")
    parser.add_argument("--output", type=Path, default=REPO / "test-results/providers" / uuid.uuid4().hex[:12])
    args = parser.parse_args()
    if args.restore_backup:
        backup = StateBackup(Path.home() / STATE_DIR_NAME)
        def select_gateway(argv):
            subprocess.run(argv, check=True)
        backup.restore(lambda state: preflight(state, restoring=True), select_gateway)
        print("Host configuration restored; backup removed.")
        return 0
    env = validate_live_args(parser, args)
    preflight(Path.home() / STATE_DIR_NAME)
    for key in ("OPENSHELL_GATEWAY", "OPENSHELL_GATEWAY_ENDPOINT", "OPENSHELL_WORKSPACE"):
        env.pop(key, None)
    output = args.output.resolve()
    output.mkdir(parents=True, mode=0o700, exist_ok=True)
    cli = args.cli.resolve() if args.cli else output / "noca"
    if not args.cli:
        subprocess.run(["go", "build", "-o", str(cli), "."], cwd=REPO, check=True)
    return run_selected_providers(args, cli, env, output)


if __name__ == "__main__":
    # SIGTERM should unwind the same cleanup path as Ctrl-C.
    signal.signal(signal.SIGTERM, lambda *_: sys.exit(143))
    try:
        raise SystemExit(main())
    except (RuntimeError, ValueError, OSError, subprocess.SubprocessError) as error:
        print(f"ERROR: {error}", file=sys.stderr)
        raise SystemExit(1)
