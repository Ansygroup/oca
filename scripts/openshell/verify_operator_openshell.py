#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Verify operator-supplied OpenShell v0.1.4 components for OCA, offline.

OCA never downloads OpenShell and never pulls its supervisor image from
NVIDIA (see docs/openshell-operator.md). This tool mirrors the checks in
internal/openshell/runtime.go so an operator can validate their own
binaries and supervisor image *before* the first gateway start:

- the CLI, gateway and (when it can run on this host) sandbox binaries
  must report exactly v0.1.4 via ``--version``;
- every binary is hashed with SHA-256, and optionally compared against
  an operator-supplied checksums file (``sha256sum`` format);
- the supervisor image must be digest-pinned
  (``name@sha256:<64 hex>``) and outside ``ghcr.io/nvidia/``.

It makes no network requests, downloads nothing and modifies nothing.
Exit status is 0 only when every required component passes; any failure
is reported and the exit status is 1 (fail closed).
"""

from __future__ import annotations

import argparse
import hashlib
import json
import os
import platform
import re
import shutil
import subprocess
import sys
from pathlib import Path

WANT_VERSION = "v0.1.4"
PROBE_TIMEOUT_SECONDS = 10
DIGEST_RE = re.compile(r"^[0-9a-f]{64}$")

# (env var, legacy env var, discovery name or None)
COMPONENTS = {
    "cli": ("OCA_OPENSHELL_BIN", "NEMOCLAW_OPENSHELL_BIN", "openshell"),
    "gateway": (
        "OCA_OPENSHELL_GATEWAY_BIN",
        "NEMOCLAW_OPENSHELL_GATEWAY_BIN",
        "openshell-gateway",
    ),
    "sandbox": (
        "OCA_OPENSHELL_SANDBOX_BIN",
        "NEMOCLAW_OPENSHELL_SANDBOX_BIN",
        "openshell-sandbox",
    ),
}


def sha256_file(path: Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as handle:
        for chunk in iter(lambda: handle.read(1024 * 1024), b""):
            digest.update(chunk)
    return digest.hexdigest()


def validate_supervisor_image(image: str) -> str | None:
    """Mirror openshell.ValidateSupervisorImage; return an error or None."""
    if image.lower().startswith("ghcr.io/nvidia/"):
        return (
            f"supervisor image {image!r} is in NVIDIA's registry; mirror it "
            "into a registry you control and pin that reference instead"
        )
    name, sep, digest = image.partition("@sha256:")
    if not sep or not name or not DIGEST_RE.match(digest):
        return (
            f"supervisor image {image!r} must be digest-pinned as "
            "name@sha256:<64 hex digest>"
        )
    return None


def probe_version(path: Path) -> str | None:
    """Mirror binaryReportsVersion; return an error or None.

    The last whitespace-separated field of ``--version`` output, with an
    optional leading ``v``, must equal the pinned version exactly.
    """
    try:
        proc = subprocess.run(
            [str(path), "--version"],
            capture_output=True,
            text=True,
            timeout=PROBE_TIMEOUT_SECONDS,
            check=False,
        )
    except (OSError, subprocess.TimeoutExpired) as exc:
        return f"probe {path} was inconclusive: {exc}"
    if proc.returncode != 0:
        return f"probe {path}: exited {proc.returncode}: {proc.stderr.strip()}"
    reported = (proc.stdout + proc.stderr).strip()
    fields = reported.split()
    want = WANT_VERSION.lstrip("v")
    if not fields or fields[-1].lstrip("v") != want:
        return f"{path} reports {reported!r}, want exactly {WANT_VERSION}"
    return None


def discover(name: str) -> Path | None:
    """Mirror discoverNamedBinary's candidate order (no version probe)."""
    candidates: list[Path] = []
    home = Path.home()
    candidates.append(home / ".local" / "bin" / name)
    xdg_bin = os.environ.get("XDG_BIN_HOME", "").strip()
    if xdg_bin and os.path.isabs(xdg_bin):
        candidates.append(Path(xdg_bin) / name)
    on_path = shutil.which(name)
    if on_path:
        candidates.append(Path(on_path))
    candidates += [Path("/opt/homebrew/bin") / name, Path("/usr/local/bin") / name,
                   Path("/usr/bin") / name]
    seen: set[Path] = set()
    for candidate in candidates:
        try:
            resolved = candidate.resolve(strict=True)
        except OSError:
            continue
        if resolved in seen:
            continue
        seen.add(resolved)
        if resolved.is_file() and os.access(resolved, os.X_OK):
            return resolved
    return None


def resolve_component(
    key: str, explicit: str | None, *, allow_discovery: bool
) -> tuple[Path | None, str, str | None]:
    """Return (path, source, error). Explicit-but-unusable is a hard error."""
    env_name, legacy_name, discovery_name = COMPONENTS[key]
    value = (explicit or "").strip()
    source = "argument"
    if not value:
        value = os.environ.get(env_name, "").strip()
        source = env_name
    if not value:
        value = os.environ.get(legacy_name, "").strip()
        source = legacy_name
    if value:
        if not os.path.isabs(value):
            return None, source, f"{env_name} must be an absolute path, got {value!r}"
        try:
            resolved = Path(value).resolve(strict=True)
        except OSError:
            return None, source, f"{env_name} points at {value!r}, which cannot be resolved"
        if not resolved.is_file() or not os.access(resolved, os.X_OK):
            return None, source, f"{env_name} points at {value!r}, which is not an executable file"
        return resolved, source, None
    if allow_discovery:
        found = discover(discovery_name)
        if found is not None:
            return found, "discovery", None
    return None, source, (
        f"{discovery_name} {WANT_VERSION} not found: OCA does not download "
        f"OpenShell; install it yourself and set {env_name} to its absolute path"
    )


def host_arch() -> str:
    machine = platform.machine().lower()
    return {"x86_64": "amd64", "amd64": "amd64", "aarch64": "arm64",
            "arm64": "arm64"}.get(machine, machine)


def load_checksums(path: Path) -> dict[str, str]:
    """Parse a sha256sum-format file: '<hex>  <name>' per line."""
    entries: dict[str, str] = {}
    for line in path.read_text(encoding="utf-8").splitlines():
        line = line.strip()
        if not line or line.startswith("#"):
            continue
        parts = line.split(None, 1)
        if len(parts) != 2 or not DIGEST_RE.match(parts[0].lower()):
            raise ValueError(f"malformed checksums line: {line!r}")
        entries[Path(parts[1].strip().lstrip("*")).name] = parts[0].lower()
    return entries


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(
        description="Verify operator-supplied OpenShell v0.1.4 for OCA (offline)."
    )
    parser.add_argument("--cli", help="path to openshell (default: $OCA_OPENSHELL_BIN or discovery)")
    parser.add_argument("--gateway", help="path to openshell-gateway (default: $OCA_OPENSHELL_GATEWAY_BIN or discovery)")
    parser.add_argument("--sandbox", help="path to Linux openshell-sandbox (default: $OCA_OPENSHELL_SANDBOX_BIN)")
    parser.add_argument("--supervisor-image", help="digest-pinned image (default: $OCA_OPENSHELL_SUPERVISOR_IMAGE)")
    parser.add_argument(
        "--docker-arch", choices=("amd64", "arm64"), default=None,
        help="Docker daemon architecture the sandbox binary must match "
             "(default: this host's architecture)",
    )
    parser.add_argument(
        "--checksums", type=Path, default=None,
        help="optional sha256sum-format file; every listed binary must match",
    )
    parser.add_argument(
        "--write-env", type=Path, default=None,
        help="write a shell env snippet with the verified OCA_OPENSHELL_* values",
    )
    parser.add_argument(
        "--write-manifest", type=Path, default=None,
        help="write a JSON manifest of verified paths, hashes and image",
    )
    args = parser.parse_args(argv)

    errors: list[str] = []
    warnings: list[str] = []
    manifest: dict[str, object] = {"openshell_version": WANT_VERSION, "components": {}}

    checksums: dict[str, str] = {}
    if args.checksums is not None:
        try:
            checksums = load_checksums(args.checksums)
        except (OSError, ValueError) as exc:
            errors.append(f"checksums: {exc}")

    docker_arch = args.docker_arch or host_arch()
    sandbox_probeable = sys.platform.startswith("linux") and host_arch() == docker_arch
    explicit = {"cli": args.cli, "gateway": args.gateway, "sandbox": args.sandbox}

    for key in ("cli", "gateway", "sandbox"):
        # OCA discovers the sandbox binary only when it can run on this
        # host; otherwise it must be pointed to explicitly and is pinned
        # by hash (its version cannot be probed).
        allow_discovery = key != "sandbox" or sandbox_probeable
        path, source, error = resolve_component(
            key, explicit[key], allow_discovery=allow_discovery
        )
        if error or path is None:
            errors.append(error or f"{key}: not found")
            continue
        entry: dict[str, object] = {"path": str(path), "source": source}
        if key == "sandbox" and not sandbox_probeable:
            entry["version_probe"] = "skipped: cannot execute on this host; hash-pinned only"
            warnings.append(
                "openshell-sandbox version was NOT probed (it cannot run on "
                "this host); it is pinned by SHA-256 only. Verify its "
                "provenance yourself before trusting it."
            )
        else:
            probe_error = probe_version(path)
            if probe_error:
                errors.append(probe_error)
                continue
            entry["version_probe"] = f"reports {WANT_VERSION}"
        digest = sha256_file(path)
        entry["sha256"] = digest
        entry["size_bytes"] = path.stat().st_size
        expected = checksums.get(path.name)
        if expected is not None and expected != digest:
            errors.append(
                f"{path.name}: sha256 {digest} does not match checksums "
                f"entry {expected}; refusing"
            )
            continue
        if checksums and expected is None:
            warnings.append(f"{path.name}: not listed in checksums file")
        manifest["components"][key] = entry  # type: ignore[index]
        print(f"ok {key}: {path} sha256={digest} ({source})")

    image = (args.supervisor_image or os.environ.get(
        "OCA_OPENSHELL_SUPERVISOR_IMAGE", "")).strip()
    if not image:
        errors.append(
            "OCA_OPENSHELL_SUPERVISOR_IMAGE is not set: OCA does not pull "
            "the OpenShell supervisor image from NVIDIA; build or mirror it "
            "into a registry you control and set "
            "OCA_OPENSHELL_SUPERVISOR_IMAGE to its digest-pinned reference "
            "(name@sha256:<digest>)"
        )
    else:
        image_error = validate_supervisor_image(image)
        if image_error:
            errors.append(image_error)
        else:
            manifest["supervisor_image"] = image
            print(f"ok supervisor_image: {image}")

    for warning in warnings:
        print(f"warning: {warning}", file=sys.stderr)
    if errors:
        for error in errors:
            print(f"error: {error}", file=sys.stderr)
        print("FAIL: operator OpenShell is not ready; nothing was changed.",
              file=sys.stderr)
        return 1

    components = manifest["components"]  # type: ignore[assignment]
    if args.write_env is not None:
        lines = [
            "# Generated by scripts/openshell/verify_operator_openshell.py",
            f"# OpenShell {WANT_VERSION}, verified offline; hashes in the manifest.",
            f"export OCA_OPENSHELL_BIN={components['cli']['path']}",
            f"export OCA_OPENSHELL_GATEWAY_BIN={components['gateway']['path']}",
            f"export OCA_OPENSHELL_SANDBOX_BIN={components['sandbox']['path']}",
            f"export OCA_OPENSHELL_SUPERVISOR_IMAGE={image}",
            "",
        ]
        args.write_env.write_text("\n".join(lines), encoding="utf-8")
        print(f"wrote {args.write_env}")
    if args.write_manifest is not None:
        args.write_manifest.write_text(
            json.dumps(manifest, indent=2, sort_keys=True) + "\n", encoding="utf-8"
        )
        print(f"wrote {args.write_manifest}")
    print(f"PASS: OpenShell {WANT_VERSION} components verified offline.")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
