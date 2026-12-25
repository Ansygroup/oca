"""Real Linux credential backend checks, always against isolated synthetic data."""
from pathlib import Path
import json
import os
import re
import subprocess
import tempfile
import time

CLI = os.environ.get("CREDENTIAL_TEST_CLI", "/evidence/noca")
RESULTS = []


def run(args, data=None, expected=0, env=None):
    result = subprocess.run(args, input=data, stdout=subprocess.PIPE,
                            stderr=subprocess.PIPE, timeout=12, env=env)
    if result.returncode != expected:
        # Never copy raw backend output into evidence.
        codes = re.findall(rb"(?:credential_|mcp_)[a-z_]+|invalid_configuration", result.stderr)
        raise AssertionError(f"command failed: {args[:3]}, rc={result.returncode}, codes={codes}")
    return result.stdout


def command(root, *args, data=None, expected=0):
    return run([CLI, "credentials", "--root", str(root), *args], data, expected)


def put(root, value, family="provider", resource="synthetic-resource"):
    return json.loads(command(root, "put", "--family", family, "--resource", resource, data=value))["reference"]


def check_backend(root, name):
    command(root, "configure", "--backend", name)
    command(root, "doctor")
    secret = b"NOCA_SYNTHETIC_BINARY_SECRET_20261016\x00\xff"
    first = put(root, secret)
    assert command(root, "read", first, "--raw") == secret
    second = put(root, b"rotated-synthetic-value")
    assert first != second
    assert command(root, "read", first, "--raw") == secret
    assert command(root, "read", second, "--raw") == b"rotated-synthetic-value"
    command(root, "delete", first)
    command(root, "read", first, "--raw", expected=1)
    for path in root.rglob("*"):
        if path.is_file():
            assert secret not in path.read_bytes(), "plaintext leaked to credential metadata"
    RESULTS.append({"check": name + " binary roundtrip, generations, deletion, no plaintext", "status": "passed"})
    return second


def main():
    home = Path(tempfile.mkdtemp(prefix="noca-credential-live-"))
    os.environ["HOME"] = str(home)
    os.environ["XDG_RUNTIME_DIR"] = str(home / "runtime")
    Path(os.environ["XDG_RUNTIME_DIR"]).mkdir(mode=0o700)
    daemon = run(["gnome-keyring-daemon", "--unlock", "--components=secrets"], b"synthetic-keyring-password\n")
    for line in daemon.decode().splitlines():
        key, _, value = line.partition("=")
        if key in {"GNOME_KEYRING_CONTROL", "SSH_AUTH_SOCK"}:
            os.environ[key] = value
    root = home / "metadata"
    ref = check_backend(root, "secret-service")
    alias = run(["dbus-send", "--session", "--print-reply", "--dest=org.freedesktop.secrets",
                 "/org/freedesktop/secrets", "org.freedesktop.Secret.Service.ReadAlias", "string:default"])
    collection = re.search(rb'object path "([^"]+)"', alias).group(1).decode()
    run(["dbus-send", "--session", "--print-reply", "--dest=org.freedesktop.secrets",
         "/org/freedesktop/secrets", "org.freedesktop.Secret.Service.Lock", "array:objpath:" + collection])
    started = time.monotonic()
    locked = subprocess.run([CLI, "credentials", "--root", str(root), "read", ref, "--raw"],
                            stdout=subprocess.PIPE, stderr=subprocess.PIPE, timeout=8)
    assert locked.returncode != 0 and b"credential_locked" in locked.stderr
    assert time.monotonic() - started < 7
    RESULTS.append({"check": "locked collection fails without prompting or plaintext fallback", "status": "passed"})
    # The headless OS-key backend is independent of the desktop login collection.
    check_backend(home / "headless-metadata", "systemd")
    Path("/evidence/backend-results.json").write_text(json.dumps(RESULTS, indent=2) + "\n")
    print(json.dumps(RESULTS))


if __name__ == "__main__":
    main()
