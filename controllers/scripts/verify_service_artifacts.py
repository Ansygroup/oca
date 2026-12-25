#!/usr/bin/env python3
"""Verify deployable service artifacts stay lean."""

from __future__ import annotations

import json
import sys
from pathlib import Path


FORBIDDEN_FILE_NAMES = {
    "requirements.txt",
    "setup.bat",
    "setup.sh",
}

FORBIDDEN_PATH_PARTS = {
    "pw-browsers",
    "chrome-win",
    "chrome-linux",
    "ms-playwright",
    "chromium-snapshots",
}

FORBIDDEN_PREFIXES = (
    "chromium-",
)

REQUIRED_HELPER_FILES = {
    "macos": (
        "browser_controller",
        "computer_controller",
        "terminal_controller",
        "run_executables.sh",
        "run_macos.sh",
        "service-transport.json",
    ),
    "windows": (
        "browser_controller.exe",
        "computer_controller.exe",
        "terminal_controller.exe",
        "run_executables.bat",
        "install-noca-chromium.ps1",
        "service-transport.json",
    ),
    "linux": (
        "browser_controller",
        "computer_controller",
        "terminal_controller",
        "run_executables.sh",
        "noca-host-setup.sh",
        "service-transport.json",
    ),
}


def is_forbidden(path: Path) -> bool:
    parts = path.parts
    if path.name in FORBIDDEN_FILE_NAMES:
        return True
    if any(part in FORBIDDEN_PATH_PARTS for part in parts):
        return True
    return any(part.startswith(FORBIDDEN_PREFIXES) for part in parts)


def required_helper_files(artifact_dir: Path) -> tuple[str, ...]:
    if "macos" in artifact_dir.name.lower() or (artifact_dir / "run_macos.sh").exists():
        return REQUIRED_HELPER_FILES["macos"]
    is_windows = (
        "windows" in artifact_dir.name.lower()
        or (artifact_dir / "run_executables.bat").exists()
        or (artifact_dir / "install-noca-chromium.ps1").exists()
        or any(artifact_dir.glob("*.exe"))
    )
    platform_name = "windows" if is_windows else "linux"
    return REQUIRED_HELPER_FILES[platform_name]


def main() -> int:
    if len(sys.argv) != 2:
        print("usage: verify_service_artifacts.py <artifact-dir>", file=sys.stderr)
        return 2

    artifact_dir = Path(sys.argv[1])
    if not artifact_dir.is_dir():
        print(f"artifact directory not found: {artifact_dir}", file=sys.stderr)
        return 1

    offenders = [
        path.relative_to(artifact_dir)
        for path in artifact_dir.rglob("*")
        if is_forbidden(path.relative_to(artifact_dir))
    ]
    missing_helpers = [
        name
        for name in required_helper_files(artifact_dir)
        if not (artifact_dir / name).is_file()
    ]
    for legacy_name in ("computer-use-service", "computer-use-service.exe"):
        if (artifact_dir / legacy_name).exists():
            offenders.append(Path(legacy_name))
    transport_error = None
    try:
        transport = json.loads((artifact_dir / "service-transport.json").read_text())
        if transport.get("services") != {
            "computer_use": "https",
            "browser_use": "https",
            "terminal_use": "https",
        }:
            transport_error = "service-transport.json must advertise HTTPS for all three services"
    except (OSError, ValueError, AttributeError):
        transport_error = "service-transport.json is missing or invalid"

    if offenders:
        print("Forbidden files found in service artifacts:", file=sys.stderr)
        for offender in offenders:
            print(f"  {offender}", file=sys.stderr)

    if missing_helpers:
        print("Required helper files missing from service artifacts:", file=sys.stderr)
        for missing_helper in missing_helpers:
            print(f"  {missing_helper}", file=sys.stderr)

    if transport_error:
        print(transport_error, file=sys.stderr)
    if offenders or missing_helpers or transport_error:
        return 1

    print(f"Artifact contents verified: {artifact_dir}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
