"""Generate/check immutable P1 legacy-service regression baselines."""

from __future__ import annotations

import argparse
import hashlib
import json
import subprocess
import sys
from pathlib import Path


REPO_ROOT = Path(__file__).resolve().parents[2]
OUTPUT_ROOT = (
    REPO_ROOT
    / "computer_controller"
    / "tests"
    / "fixtures"
    / "legacy"
    / "v1"
)
MANIFEST_PATH = OUTPUT_ROOT / "file-hashes.json"
OPENAPI_MANIFEST_PATH = OUTPUT_ROOT / "openapi-hashes.json"
LEGACY_PATHSPECS = (
    "computer_controller/legacy",
    "browser_controller",
    "terminal_controller",
    "scripts/legacy_computer_controller.spec",
    "scripts/browser_controller.spec",
    "scripts/browser_controller_linux.spec",
    "scripts/terminal_controller.spec",
)
SERVICES = ("legacy_computer_controller", "browser_controller", "terminal_controller")
SERVICE_DIRECTORIES = {
    "legacy_computer_controller": "computer_controller/legacy",
    "browser_controller": "browser_controller",
    "terminal_controller": "terminal_controller",
}
TRANSIENT_DIRECTORY_NAMES = {"__pycache__", ".pytest_cache", "logs"}
TRANSIENT_SUFFIXES = {".log", ".pyc", ".pyo", ".license"}


def _run(*args: str, cwd: Path = REPO_ROOT) -> bytes:
    return subprocess.run(
        args,
        cwd=cwd,
        check=True,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
    ).stdout


def _tracked_paths() -> list[str]:
    output = _run("git", "ls-files", "-z", "--", *LEGACY_PATHSPECS)
    return sorted(item for item in output.decode().split("\0")
                  if item and Path(item).name != ".DS_Store" and not item.endswith(".license"))


def _head_bytes(path: str) -> bytes:
    prefix = _run("git", "rev-parse", "--show-prefix").decode().strip()
    return _run("git", "show", f"HEAD:{prefix}{path}")


def _source_digest(content: bytes) -> str:
    """Hash text consistently across LF and CRLF checkouts."""

    try:
        normalized = (
            content.decode("utf-8")
            .replace("\r\n", "\n")
            .encode("utf-8")
        )
    except UnicodeDecodeError:
        normalized = content
    return hashlib.sha256(normalized).hexdigest()


def file_hashes() -> dict[str, str]:
    result: dict[str, str] = {}
    for path in _tracked_paths():
        baseline = _head_bytes(path)
        worktree = (REPO_ROOT / path).read_bytes()
        if _source_digest(worktree) != _source_digest(baseline):
            raise RuntimeError(f"legacy baseline source differs from HEAD: {path}")
        result[path] = _source_digest(baseline)
    return result


def _worktree_paths() -> list[str]:
    """List baseline-controlled files without requiring Git at check time."""

    result: set[str] = set()
    for pathspec in LEGACY_PATHSPECS:
        root = REPO_ROOT / pathspec
        candidates = root.rglob("*") if root.is_dir() else (root,)
        for path in candidates:
            relative = path.relative_to(REPO_ROOT)
            if (
                not path.is_file()
                or path.name == ".DS_Store"
                or TRANSIENT_DIRECTORY_NAMES.intersection(relative.parts)
                or path.suffix in TRANSIENT_SUFFIXES
            ):
                continue
            result.add(relative.as_posix())
    return sorted(result)


def service_openapi(service: str) -> bytes:
    source = (
        "import json,os,sys;"
        f"sys.path.insert(0,{str(REPO_ROOT / SERVICE_DIRECTORIES[service])!r});"
        "from main import app;"
        "os.write(1,json.dumps(app.openapi(),ensure_ascii=False,"
        "sort_keys=True,separators=(',',':')).encode('utf-8'))"
    )
    completed = None
    for _attempt in range(3):
        completed = subprocess.run(
            (sys.executable, "-c", source),
            cwd=REPO_ROOT,
            check=False,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
        )
        if completed.returncode == 0:
            break
        if completed.returncode > 0:
            break
    assert completed is not None
    if completed.returncode != 0:
        raise RuntimeError(
            f"legacy OpenAPI generation failed for {service}: "
            f"{completed.stderr.decode(errors='replace')}"
        )
    candidates = (
        completed.stdout.splitlines() + completed.stderr.splitlines()
    )
    serialized = next(
        (line for line in candidates if line.lstrip().startswith(b"{")),
        None,
    )
    if serialized is None:
        raise RuntimeError(f"legacy OpenAPI generation produced no JSON: {service}")
    document = json.loads(serialized)
    return (
        json.dumps(
            document,
            ensure_ascii=False,
            indent=2,
            sort_keys=True,
        )
        + "\n"
    ).encode("utf-8")


def generated_files() -> dict[Path, bytes]:
    openapi_files = {
        OUTPUT_ROOT / f"{service}-openapi.json": service_openapi(service)
        for service in SERVICES
    }
    files = dict(openapi_files)
    files[MANIFEST_PATH] = (
        json.dumps(file_hashes(), indent=2, sort_keys=True) + "\n"
    ).encode("utf-8")
    files[OPENAPI_MANIFEST_PATH] = (
        json.dumps(
            {
                path.name: hashlib.sha256(content).hexdigest()
                for path, content in openapi_files.items()
            },
            indent=2,
            sort_keys=True,
        )
        + "\n"
    ).encode("utf-8")
    return files


def check_stored_files() -> None:
    if not MANIFEST_PATH.is_file():
        raise SystemExit(f"legacy baseline is stale: {MANIFEST_PATH}")
    manifest_bytes = MANIFEST_PATH.read_bytes()
    try:
        manifest = json.loads(manifest_bytes)
    except (UnicodeDecodeError, json.JSONDecodeError) as exc:
        raise SystemExit(f"legacy baseline is invalid: {MANIFEST_PATH}") from exc
    if not isinstance(manifest, dict) or not all(
        isinstance(path, str) and isinstance(digest, str)
        for path, digest in manifest.items()
    ):
        raise SystemExit(f"legacy baseline is invalid: {MANIFEST_PATH}")
    canonical_manifest = (
        json.dumps(manifest, indent=2, sort_keys=True) + "\n"
    ).encode("utf-8")
    if manifest_bytes != canonical_manifest:
        raise SystemExit(f"legacy baseline is not canonical: {MANIFEST_PATH}")

    stored_paths = set(manifest)
    worktree_paths = set(_worktree_paths())
    if stored_paths != worktree_paths:
        added = sorted(worktree_paths - stored_paths)
        missing = sorted(stored_paths - worktree_paths)
        raise SystemExit(
            "legacy baseline path set changed: "
            f"added={added!r}, missing={missing!r}"
        )
    for relative_path, expected_digest in manifest.items():
        actual_digest = _source_digest(
            (REPO_ROOT / relative_path).read_bytes()
        )
        if actual_digest != expected_digest:
            raise SystemExit(
                f"legacy baseline content changed: {relative_path}"
            )

    openapi_hashes = {}
    for service in SERVICES:
        path = OUTPUT_ROOT / f"{service}-openapi.json"
        if not path.is_file():
            raise SystemExit(f"legacy baseline is stale: {path}")
        document = json.loads(path.read_bytes())
        canonical = (
            json.dumps(document, ensure_ascii=False, indent=2, sort_keys=True)
            + "\n"
        ).encode("utf-8")
        if path.read_bytes() != canonical:
            raise SystemExit(f"legacy OpenAPI is not canonical: {path}")
        openapi_hashes[path.name] = hashlib.sha256(canonical).hexdigest()
    expected_openapi_manifest = (
        json.dumps(openapi_hashes, indent=2, sort_keys=True) + "\n"
    ).encode("utf-8")
    if (
        not OPENAPI_MANIFEST_PATH.is_file()
        or OPENAPI_MANIFEST_PATH.read_bytes() != expected_openapi_manifest
    ):
        raise SystemExit(f"legacy baseline is stale: {OPENAPI_MANIFEST_PATH}")


def generate(*, check: bool, live_openapi: bool = False) -> None:
    if check and not live_openapi:
        check_stored_files()
        return
    for path, expected in generated_files().items():
        if check:
            if not path.is_file() or path.read_bytes() != expected:
                raise SystemExit(f"legacy baseline is stale: {path}")
            continue
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_bytes(expected)


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--check", action="store_true")
    parser.add_argument("--check-live", action="store_true")
    args = parser.parse_args()
    generate(
        check=args.check or args.check_live,
        live_openapi=args.check_live,
    )


if __name__ == "__main__":
    main()
