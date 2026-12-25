#!/usr/bin/env python3
"""Create and verify signed service-package manifests.

The manifest is a compact JWS-style envelope. Its Ed25519 signature covers the
canonical protected header and payload. The payload binds one archive to its
digest, byte size, release version, target platform, and build identity.
"""

from __future__ import annotations

import argparse
import base64
import hashlib
import json
import os
import stat
import subprocess
import sys
import tempfile
from pathlib import Path
from typing import Any


SCHEMA_VERSION = 1
MANIFEST_TYPE = "noca-service-package-manifest+jws"
ED25519_SPKI_PREFIX = bytes.fromhex("302a300506032b6570032100")
ED25519_SPKI_LENGTH = 44


class ManifestError(RuntimeError):
    """The package manifest is invalid or cannot be processed."""


def _canonical_json(value: Any) -> bytes:
    try:
        return json.dumps(
            value,
            allow_nan=False,
            ensure_ascii=False,
            separators=(",", ":"),
            sort_keys=True,
        ).encode("utf-8")
    except (TypeError, ValueError) as exc:
        raise ManifestError("manifest data is not valid canonical JSON") from exc


def _base64url_encode(value: bytes) -> str:
    return base64.urlsafe_b64encode(value).rstrip(b"=").decode("ascii")


def _base64url_decode(value: str, field: str) -> bytes:
    if not isinstance(value, str) or not value:
        raise ManifestError(f"{field} must be a non-empty base64url string")
    if "=" in value:
        raise ManifestError(f"{field} must not contain base64 padding")
    try:
        raw = value.encode("ascii")
        return base64.b64decode(
            raw + b"=" * (-len(raw) % 4),
            altchars=b"-_",
            validate=True,
        )
    except (UnicodeEncodeError, ValueError) as exc:
        raise ManifestError(f"{field} is not valid base64url") from exc


def _require_regular_file(path: Path, label: str) -> os.stat_result:
    try:
        details = path.lstat()
    except FileNotFoundError as exc:
        raise ManifestError(f"{label} does not exist: {path}") from exc
    if not stat.S_ISREG(details.st_mode):
        raise ManifestError(f"{label} must be a regular file: {path}")
    return details


def _run_openssl(arguments: list[str]) -> bytes:
    try:
        completed = subprocess.run(
            ["openssl", *arguments],
            check=False,
            capture_output=True,
        )
    except FileNotFoundError as exc:
        raise ManifestError("openssl is required to process package manifests") from exc
    if completed.returncode != 0:
        detail = completed.stderr.decode("utf-8", "replace").strip()
        raise ManifestError(f"openssl failed: {detail or 'unknown error'}")
    return completed.stdout


def _validate_ed25519_public_der(public_der: bytes) -> None:
    if (
        len(public_der) != ED25519_SPKI_LENGTH
        or not public_der.startswith(ED25519_SPKI_PREFIX)
    ):
        raise ManifestError("the signing key must be an Ed25519 key")


def _public_der_from_private_key(private_key: Path) -> bytes:
    _require_regular_file(private_key, "private key")
    public_der = _run_openssl(
        ["pkey", "-in", str(private_key), "-pubout", "-outform", "DER"]
    )
    _validate_ed25519_public_der(public_der)
    return public_der


def _public_der_from_public_key(public_key: Path) -> bytes:
    _require_regular_file(public_key, "public key")
    public_der = _run_openssl(
        ["pkey", "-pubin", "-in", str(public_key), "-outform", "DER"]
    )
    _validate_ed25519_public_der(public_der)
    return public_der


def _key_id(public_der: bytes) -> str:
    return f"sha256:{hashlib.sha256(public_der).hexdigest()}"


def _sign(signing_input: bytes, private_key: Path) -> bytes:
    with tempfile.TemporaryDirectory(prefix="service-manifest-sign-") as directory:
        input_path = Path(directory) / "input"
        signature_path = Path(directory) / "signature"
        input_path.write_bytes(signing_input)
        _run_openssl(
            [
                "pkeyutl",
                "-sign",
                "-rawin",
                "-inkey",
                str(private_key),
                "-in",
                str(input_path),
                "-out",
                str(signature_path),
            ]
        )
        return signature_path.read_bytes()


def _verify_signature(
    signing_input: bytes,
    signature: bytes,
    public_der: bytes,
) -> None:
    with tempfile.TemporaryDirectory(prefix="service-manifest-verify-") as directory:
        directory_path = Path(directory)
        input_path = directory_path / "input"
        signature_path = directory_path / "signature"
        public_path = directory_path / "public.der"
        input_path.write_bytes(signing_input)
        signature_path.write_bytes(signature)
        public_path.write_bytes(public_der)
        _run_openssl(
            [
                "pkeyutl",
                "-verify",
                "-pubin",
                "-keyform",
                "DER",
                "-inkey",
                str(public_path),
                "-rawin",
                "-in",
                str(input_path),
                "-sigfile",
                str(signature_path),
            ]
        )


def _artifact_identity(artifact: Path) -> tuple[int, str]:
    details = _require_regular_file(artifact, "artifact")
    if details.st_size <= 0:
        raise ManifestError("artifact must not be empty")

    digest = hashlib.sha256()
    with artifact.open("rb") as stream:
        for chunk in iter(lambda: stream.read(1024 * 1024), b""):
            digest.update(chunk)
    return details.st_size, digest.hexdigest()


def create_manifest(
    *,
    artifact: Path,
    output: Path,
    private_key: Path,
    version: str,
    platform: str,
    architecture: str,
    media_type: str,
    project_id: str,
    project_path: str,
    source_commit: str,
    source_ref: str,
    pipeline_id: str,
    pipeline_url: str,
    job_id: str,
    job_url: str,
    build_system: str = "github-actions",
) -> dict[str, str]:
    fields = {
        "version": version,
        "platform": platform,
        "architecture": architecture,
        "media_type": media_type,
        "project_id": project_id,
        "project_path": project_path,
        "source_commit": source_commit,
        "source_ref": source_ref,
        "pipeline_id": pipeline_id,
        "pipeline_url": pipeline_url,
        "job_id": job_id,
        "job_url": job_url,
        "build_system": build_system,
    }
    for name, value in fields.items():
        if not isinstance(value, str) or not value.strip():
            raise ManifestError(f"{name} must be a non-empty string")

    if output.is_symlink():
        raise ManifestError(f"output must not be a symbolic link: {output}")
    if not output.parent.is_dir():
        raise ManifestError(f"output directory does not exist: {output.parent}")

    size, digest = _artifact_identity(artifact)
    public_der = _public_der_from_private_key(private_key)
    protected = {
        "alg": "EdDSA",
        "kid": _key_id(public_der),
        "typ": MANIFEST_TYPE,
    }
    payload = {
        "artifact": {
            "architecture": architecture,
            "media_type": media_type,
            "name": artifact.name,
            "platform": platform,
            "sha256": digest,
            "size": size,
            "version": version,
        },
        "build": {
            "job_id": job_id,
            "job_url": job_url,
            "pipeline_id": pipeline_id,
            "pipeline_url": pipeline_url,
            "project_id": project_id,
            "project_path": project_path,
            "source_commit": source_commit,
            "source_ref": source_ref,
            "system": build_system,
        },
        "schema_version": SCHEMA_VERSION,
    }
    protected_encoded = _base64url_encode(_canonical_json(protected))
    payload_encoded = _base64url_encode(_canonical_json(payload))
    signing_input = f"{protected_encoded}.{payload_encoded}".encode("ascii")
    envelope = {
        "payload": payload_encoded,
        "protected": protected_encoded,
        "signature": _base64url_encode(_sign(signing_input, private_key)),
    }
    _verify_signature(
        signing_input,
        _base64url_decode(envelope["signature"], "signature"),
        public_der,
    )

    encoded = json.dumps(envelope, indent=2, sort_keys=True) + "\n"
    temporary = output.with_name(f".{output.name}.{os.getpid()}.tmp")
    try:
        temporary.write_text(encoded, encoding="utf-8")
        os.replace(temporary, output)
    finally:
        temporary.unlink(missing_ok=True)
    return envelope


def verify_manifest(
    *,
    artifact: Path,
    manifest: Path,
    public_key: Path,
) -> dict[str, Any]:
    _require_regular_file(manifest, "manifest")
    try:
        envelope = json.loads(manifest.read_text(encoding="utf-8"))
    except (UnicodeDecodeError, json.JSONDecodeError) as exc:
        raise ManifestError("manifest is not valid UTF-8 JSON") from exc
    if not isinstance(envelope, dict) or set(envelope) != {
        "payload",
        "protected",
        "signature",
    }:
        raise ManifestError("manifest envelope has unexpected fields")

    protected_encoded = envelope["protected"]
    payload_encoded = envelope["payload"]
    signature = _base64url_decode(envelope["signature"], "signature")
    try:
        protected = json.loads(
            _base64url_decode(protected_encoded, "protected").decode("utf-8")
        )
        payload = json.loads(
            _base64url_decode(payload_encoded, "payload").decode("utf-8")
        )
    except (UnicodeDecodeError, json.JSONDecodeError) as exc:
        raise ManifestError("manifest content is not valid UTF-8 JSON") from exc
    if _canonical_json(protected) != _base64url_decode(protected_encoded, "protected"):
        raise ManifestError("protected header is not canonical JSON")
    if _canonical_json(payload) != _base64url_decode(payload_encoded, "payload"):
        raise ManifestError("payload is not canonical JSON")

    public_der = _public_der_from_public_key(public_key)
    expected_header = {
        "alg": "EdDSA",
        "kid": _key_id(public_der),
        "typ": MANIFEST_TYPE,
    }
    if protected != expected_header:
        raise ManifestError("protected header does not match the trusted public key")
    signing_input = f"{protected_encoded}.{payload_encoded}".encode("ascii")
    _verify_signature(signing_input, signature, public_der)

    if not isinstance(payload, dict) or set(payload) != {
        "artifact",
        "build",
        "schema_version",
    }:
        raise ManifestError("manifest payload has unexpected fields")
    if payload["schema_version"] != SCHEMA_VERSION:
        raise ManifestError("manifest schema version is unsupported")
    artifact_data = payload["artifact"]
    if not isinstance(artifact_data, dict) or set(artifact_data) != {
        "architecture",
        "media_type",
        "name",
        "platform",
        "sha256",
        "size",
        "version",
    }:
        raise ManifestError("artifact metadata has unexpected fields")
    if artifact_data["name"] != artifact.name:
        raise ManifestError("artifact filename does not match the signed manifest")
    size, digest = _artifact_identity(artifact)
    if artifact_data["size"] != size:
        raise ManifestError("artifact size does not match the signed manifest")
    if artifact_data["sha256"] != digest:
        raise ManifestError("artifact SHA-256 does not match the signed manifest")

    build_data = payload["build"]
    if not isinstance(build_data, dict) or set(build_data) != {
        "job_id",
        "job_url",
        "pipeline_id",
        "pipeline_url",
        "project_id",
        "project_path",
        "source_commit",
        "source_ref",
        "system",
    }:
        raise ManifestError("build metadata has unexpected fields")
    for name, value in build_data.items():
        if not isinstance(value, str) or not value.strip():
            raise ManifestError(
                f"build metadata field {name} must be a non-empty string"
            )
    return payload


def _parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)

    create = commands.add_parser("create", help="create a signed manifest")
    create.add_argument("--artifact", type=Path, required=True)
    create.add_argument("--output", type=Path, required=True)
    create.add_argument("--private-key", type=Path, required=True)
    create.add_argument("--build-system", default="github-actions")
    for argument in (
        "version",
        "platform",
        "architecture",
        "media-type",
        "project-id",
        "project-path",
        "source-commit",
        "source-ref",
        "pipeline-id",
        "pipeline-url",
        "job-id",
        "job-url",
    ):
        create.add_argument(f"--{argument}", required=True)

    verify = commands.add_parser("verify", help="verify a manifest and artifact")
    verify.add_argument("--artifact", type=Path, required=True)
    verify.add_argument("--manifest", type=Path, required=True)
    verify.add_argument("--public-key", type=Path, required=True)
    return parser


def main(argv: list[str] | None = None) -> int:
    arguments = _parser().parse_args(argv)
    try:
        if arguments.command == "create":
            create_manifest(
                artifact=arguments.artifact,
                output=arguments.output,
                private_key=arguments.private_key,
                version=arguments.version,
                platform=arguments.platform,
                architecture=arguments.architecture,
                media_type=arguments.media_type,
                project_id=arguments.project_id,
                project_path=arguments.project_path,
                source_commit=arguments.source_commit,
                source_ref=arguments.source_ref,
                pipeline_id=arguments.pipeline_id,
                pipeline_url=arguments.pipeline_url,
                job_id=arguments.job_id,
                job_url=arguments.job_url,
                build_system=arguments.build_system,
            )
            print(f"Created signed manifest {arguments.output}")
        else:
            payload = verify_manifest(
                artifact=arguments.artifact,
                manifest=arguments.manifest,
                public_key=arguments.public_key,
            )
            print(
                "Verified "
                f"{payload['artifact']['name']} from {payload['build']['source_commit']}"
            )
    except ManifestError as exc:
        print(f"error: {exc}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
