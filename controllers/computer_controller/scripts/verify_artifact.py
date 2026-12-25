"""Verify the independent artifact and optionally smoke-test its live surface."""

from __future__ import annotations

import argparse
import json
import os
import socket
import ssl
import subprocess
import sys
import tempfile
import time
import urllib.request
from pathlib import Path


AUTH_TOKEN = "computer-interaction-artifact-smoke"


def find_artifact(dist_dir: Path) -> Path | None:
    candidates = (
        dist_dir / "computer_controller",
        dist_dir / "computer_controller.exe",
    )
    return next((path for path in candidates if path.is_file()), None)


def _available_port() -> int:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as listener:
        listener.bind(("127.0.0.1", 0))
        return int(listener.getsockname()[1])


def _terminate_process_tree(
    process: subprocess.Popen[str],
    *,
    platform_name: str | None = None,
) -> None:
    """Stop a smoke-test process without leaving a PyInstaller child behind."""

    effective_platform = os.name if platform_name is None else platform_name
    if process.poll() is not None:
        return

    if effective_platform == "nt":
        try:
            completed = subprocess.run(
                [
                    "taskkill",
                    "/PID",
                    str(process.pid),
                    "/T",
                    "/F",
                ],
                check=False,
                stdout=subprocess.DEVNULL,
                stderr=subprocess.DEVNULL,
            )
            if completed.returncode != 0:
                process.kill()
        except OSError:
            process.kill()
    else:
        process.terminate()

    try:
        process.wait(timeout=10)
    except subprocess.TimeoutExpired:
        process.kill()
        process.wait(timeout=10)


def smoke_test(
    artifact: Path,
    *,
    tls_cert_file: Path,
    tls_key_file: Path,
    tls_ca_file: Path,
) -> None:
    port = _available_port()
    environment = os.environ.copy()
    environment["COMPUTER_INTERACTION_HOST"] = "127.0.0.1"
    environment["COMPUTER_INTERACTION_PORT"] = str(port)
    environment["NOCA_SERVICE_TLS_CERT_FILE"] = str(tls_cert_file.resolve())
    environment["NOCA_SERVICE_TLS_KEY_FILE"] = str(tls_key_file.resolve())
    tls_context = ssl.create_default_context(cafile=str(tls_ca_file.resolve()))
    with tempfile.TemporaryDirectory() as temp_dir:
        token_file = Path(temp_dir) / "service-auth-token"
        token_file.write_text(AUTH_TOKEN + "\n", encoding="utf-8")
        environment["NOCA_SERVICE_AUTH_TOKEN_FILE"] = str(token_file)
        with tempfile.TemporaryFile(mode="w+", errors="replace") as startup_log:
            process = subprocess.Popen(
                [str(artifact.resolve())],
                env=environment,
                stdout=startup_log,
                stderr=subprocess.STDOUT,
                text=True,
            )
            try:
                deadline = time.monotonic() + 30
                last_error: Exception | None = None
                while time.monotonic() < deadline:
                    if process.poll() is not None:
                        break
                    try:
                        request = urllib.request.Request(
                            f"https://127.0.0.1:{port}/health/live",
                            headers={"Authorization": f"Bearer {AUTH_TOKEN}"},
                        )
                        with urllib.request.urlopen(
                            request,
                            context=tls_context,
                            timeout=1,
                        ) as response:
                            health = json.load(response)
                        if not health.get("ok") or health.get("data", {}).get(
                            "status"
                        ) != "live":
                            raise RuntimeError(
                                "artifact returned an invalid liveness response"
                            )
                        return
                    except Exception as exc:
                        last_error = exc
                        time.sleep(0.25)
                startup_log.flush()
                startup_log.seek(0)
                raise RuntimeError(
                    "artifact HTTPS startup smoke test failed: "
                    f"{last_error}\n{startup_log.read()}"
                )
            finally:
                _terminate_process_tree(process)


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("dist_dir", type=Path)
    parser.add_argument("--smoke", action="store_true")
    parser.add_argument("--tls-cert-file", type=Path)
    parser.add_argument("--tls-key-file", type=Path)
    parser.add_argument("--tls-ca-file", type=Path)
    args = parser.parse_args()
    artifact = find_artifact(args.dist_dir)
    if artifact is None:
        print("computer_controller artifact not found", file=sys.stderr)
        return 1
    if artifact.stat().st_size == 0:
        print(f"artifact is empty: {artifact}", file=sys.stderr)
        return 1
    if args.smoke:
        tls_paths = (
            args.tls_cert_file,
            args.tls_key_file,
            args.tls_ca_file,
        )
        if any(path is None or not path.is_file() for path in tls_paths):
            parser.error(
                "--smoke requires existing --tls-cert-file, --tls-key-file, "
                "and --tls-ca-file values"
            )
        smoke_test(
            artifact,
            tls_cert_file=args.tls_cert_file,
            tls_key_file=args.tls_key_file,
            tls_ca_file=args.tls_ca_file,
        )
    print(f"Verified independent artifact: {artifact}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
