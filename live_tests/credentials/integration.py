"""Linux integration: real encrypted storage, CLI migration and Python consumers."""
from pathlib import Path
import json
import os
import subprocess
import tempfile

from check import CLI, command, put, run


def main():
    home = Path(tempfile.mkdtemp(prefix="noca-credential-integration-"))
    os.environ.update(HOME=str(home), XDG_RUNTIME_DIR=str(home / "runtime"), NOCA_CREDENTIAL_COMMAND=CLI)
    Path(os.environ["XDG_RUNTIME_DIR"]).mkdir(mode=0o700)
    root = home / ".noca"
    os.environ["NOCA_CREDENTIAL_ROOT"] = str(root)
    run(["gnome-keyring-daemon", "--unlock", "--components=secrets"], b"synthetic-integration-password\n")
    command(root, "configure", "--backend", "secret-service")
    command(root, "doctor")
    from noca_agent import credentials
    from noca_agent.config import load_settings

    ref = put(root, b"cross-language-synthetic")
    assert credentials.read(ref) == b"cross-language-synthetic"
    python_ref = credentials.create("provider", "python-to-go", b"python-created-synthetic")
    assert command(root, "read", python_ref, "--raw") == b"python-created-synthetic"

    (root / "vms.yaml").write_text("vms:\n  - id: vm-live\n    display_name: vm-live\n    kind: byovm\n    address: 127.0.0.1\n    port: 22\n    username: synthetic-user\n")
    (root / "vms.yaml").chmod(0o600)
    (root / "credentials.json").write_text(json.dumps({"vms": {"vm-live": {"ssh_password": "vm-migration-secret", "desktop_password": "vnc-migration-secret", "service_auth_token": "service-migration-secret"}}}))
    (root / "credentials.json").chmod(0o600)
    guardrail = root / "guardrails"; guardrail.mkdir(mode=0o700)
    (guardrail / "api-key").write_bytes(b"guardrail-migration-secret"); (guardrail / "api-key").chmod(0o600)
    (guardrail / "config.yaml").write_text("model: test\nendpoint: https://example.invalid/v1\napi_key_env: GUARDRAIL_API_KEY\ncredential_source: file\nport: 8000\ntimeout_seconds: 30\n")
    (guardrail / "config.yaml").chmod(0o600)
    mcp = root / "mcp"; mcp.mkdir(mode=0o700)
    (mcp / "servers.yaml").write_text("servers:\n  documents:\n    url: https://example.invalid/mcp\n    summary: synthetic\n    authorization: Bearer mcp-migration-secret\n")
    (mcp / "servers.yaml").chmod(0o600)
    agent_config = root / "agent.toml"
    agent_config.write_text('[models.default]\nmodel="test"\nbase_url="https://example.invalid"\napi_key="agent-migration-secret"\n')
    agent_config.chmod(0o600)
    command(root, "migrate", "--agent-config", str(agent_config))
    assert not (root / "credentials.json").exists()
    assert not (guardrail / "api-key").exists()
    settings = load_settings(agent_config)
    assert settings.models["default"].api_key.get_secret_value() == "agent-migration-secret"
    assert "agent-migration-secret" not in settings.model_dump_json()
    vm_credentials = run([CLI, "vm", "credentials", "vm-live"])
    assert b"vm-migration-secret" in vm_credentials
    listed = run([CLI, "vm", "list", "--output", "json"])
    assert b"vm-migration-secret" not in listed and b"service-migration-secret" not in listed
    command(root, "migrate", "--agent-config", str(agent_config))
    markers = [b"vm-migration-secret", b"guardrail-migration-secret", b"agent-migration-secret", b"mcp-migration-secret"]
    for path in root.rglob("*"):
        if path.is_file():
            raw = path.read_bytes()
            assert not any(marker in raw for marker in markers), "plaintext persistence after migration"

    # Real OAuth/ledger behavior, including separate-process refresh, runs with
    # the real CLI bridge and real keyring rather than an in-memory fake.
    log = Path("/evidence/linux-agent-tests.log")
    with log.open("wb") as output:
        result = subprocess.run(["python", "-m", "unittest", "tests.test_credentials", "tests.test_config", "tests.test_mcp_oauth", "tests.test_mcp_authorization"],
                                cwd="/work/agent", stdout=output, stderr=subprocess.STDOUT, timeout=180)
    if result.returncode:
        raise AssertionError("Linux agent test suite failed; see redacted test log")
    from runtime_flow import main as live_consumers
    live_consumers(root, home)
    for name, pattern in [("sandboxcfg", "^TestLiveNativeCredentialDelivery$"), ("gateway", "^TestLiveGatewayCredentialRecovery$")]:
        binary = Path("/evidence") / (name + "-linux.test")
        with (Path("/evidence") / ("live-" + name + ".log")).open("wb") as output:
            result = subprocess.run([str(binary), "-test.run", pattern, "-test.v", "-test.timeout=4m"],
                                    env={**os.environ, "NOCA_CREDENTIAL_CONSUMERS_LIVE": "1", "NOCA_CREDENTIAL_TEST_PYTHON": "/venv/bin/python"},
                                    stdout=output, stderr=subprocess.STDOUT, timeout=250)
        if result.returncode:
            raise AssertionError(name + " live credential qualification failed")
    results = {"cross_language": "passed", "vm_guardrail_mcp_agent_migration": "passed", "migration_idempotence": "passed", "no_plaintext_markers": "passed", "linux_agent_tests": "passed"}
    Path("/evidence/linux-integration-results.json").write_text(json.dumps(results, indent=2) + "\n")
    print(json.dumps(results))


if __name__ == "__main__":
    main()
