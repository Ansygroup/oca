#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Plan native builds, archive staged controllers, and sign release manifests."""

import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import stat
import subprocess
import tarfile
import tempfile
import zipfile

if __package__:
    from .service_package_manifest import create_manifest, verify_manifest
else:
    from service_package_manifest import create_manifest, verify_manifest

TARGETS = ("linux-x86_64", "linux-arm64", "windows", "macos-arm64")
SELECTIONS = ("all", "linux-amd64", "linux-arm64", "windows", "macos-arm64")
TAG = re.compile(r"(?:services-)?v[0-9]+\.[0-9]+\.[0-9]+(?:-[A-Za-z0-9]+(?:[.-][A-Za-z0-9]+)*)?\Z")
DEV_TAG = re.compile(r"controllers-dev-[0-9]+\.[0-9]+\.[0-9]+(?:-[A-Za-z0-9]+(?:[.-][A-Za-z0-9]+)*)?\Z")
ROOT = Path(__file__).resolve().parents[1]


def version(tag):
    if DEV_TAG.fullmatch(tag):
        return tag.removeprefix("controllers-")
    if not TAG.fullmatch(tag):
        raise ValueError("Expected v<version>, services-v<version>, or controllers-dev-<version>")
    return tag.removeprefix("services-").removeprefix("v")


def archive_name(target, tag):
    if target not in TARGETS:
        raise ValueError("Unsupported controller target")
    return f"noca-controllers-{target}-v{version(tag)}" + (".zip" if target == "windows" else ".tar.gz")


def build_plan(selection, tag):
    if selection not in SELECTIONS:
        raise ValueError("Unsupported controller platform selection")
    version(tag)
    linux = []
    for choice, arch, runner, image in (
        ("linux-amd64", "x86_64", "ubuntu-24.04", "quay.io/pypa/manylinux_2_34_x86_64:latest"),
        ("linux-arm64", "arm64", "ubuntu-24.04-arm", "quay.io/pypa/manylinux_2_34_aarch64:latest"),
    ):
        if selection in ("all", choice):
            linux.append(dict(arch=arch, runner=runner, image=image))
    return dict(tag=tag, linux=json.dumps({"include": linux}),
                has_linux=str(bool(linux)).lower(),
                windows=str(selection in ("all", "windows")).lower(),
                macos=str(selection in ("all", "macos-arm64")).lower())


def archive(stage, output, target, tag):
    subprocess.run([os.sys.executable, str(ROOT / "scripts/verify_service_artifacts.py"), str(stage)], check=True)
    for path in stage.rglob("*"):
        if path.is_symlink() or not (path.is_file() or path.is_dir()):
            raise ValueError("Controller archives require regular files and directories")
    output.mkdir(parents=True, exist_ok=True)
    destination = output / archive_name(target, tag)
    if destination.exists():
        raise ValueError("Controller archive already exists")
    if target == "windows":
        with zipfile.ZipFile(destination, "w", compression=zipfile.ZIP_DEFLATED) as result:
            for path in sorted(stage.rglob("*")):
                if path.is_file():
                    result.write(path, path.relative_to(stage).as_posix())
    else:
        with tarfile.open(destination, "w:gz") as result:
            result.add(stage, arcname=".")
    return destination


def sign_release(directory, tag, public_key):
    names = [archive_name(target, tag) for target in TARGETS]
    actual = sorted(path.name for path in directory.iterdir())
    if actual != sorted(names):
        raise ValueError("Release must contain exactly the four expected controller archives")
    key = os.environ.get("SERVICE_PACKAGE_SIGNING_KEY", "")
    if not key.strip():
        raise ValueError("Configure the SERVICE_PACKAGE_SIGNING_KEY GitHub Actions secret with the existing Ed25519 private key")
    metadata = {name: os.environ[name] for name in (
        "GITHUB_REPOSITORY_ID", "GITHUB_REPOSITORY", "GITHUB_RUN_ID", "GITHUB_SERVER_URL", "GITHUB_JOB",
    )}
    commit = subprocess.check_output(["git", "rev-parse", "HEAD"], text=True).strip()
    run_url = f"{metadata['GITHUB_SERVER_URL']}/{metadata['GITHUB_REPOSITORY']}/actions/runs/{metadata['GITHUB_RUN_ID']}"
    with tempfile.TemporaryDirectory(prefix="controller-release-key-") as temporary:
        private_key = Path(temporary) / "key.pem"
        descriptor = os.open(private_key, os.O_WRONLY | os.O_CREAT | os.O_EXCL, stat.S_IRUSR | stat.S_IWUSR)
        with os.fdopen(descriptor, "w") as stream:
            stream.write(key)
        for target, name in zip(TARGETS, names):
            platform, architecture = ("windows", "amd64") if target == "windows" else target.split("-", 1)
            artifact = directory / name
            manifest = directory / (name + ".manifest.json")
            create_manifest(artifact=artifact, output=manifest, private_key=private_key,
                            version=version(tag), platform=platform, architecture=architecture,
                            media_type="application/zip" if target == "windows" else "application/gzip",
                            project_id=metadata["GITHUB_REPOSITORY_ID"], project_path=metadata["GITHUB_REPOSITORY"],
                            source_commit=commit, source_ref=tag, pipeline_id=metadata["GITHUB_RUN_ID"],
                            pipeline_url=run_url, job_id=metadata["GITHUB_JOB"], job_url=run_url)
            verify_manifest(artifact=artifact, manifest=manifest, public_key=public_key)
    files = sorted(directory.iterdir())
    checksums = []
    for path in files:
        with path.open('rb') as stream:
            checksums.append(f"{hashlib.file_digest(stream, 'sha256').hexdigest()}  {path.name}\n")
    (directory / "controller-checksums.txt").write_text("".join(checksums))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    plan = commands.add_parser("plan")
    plan.add_argument("--platform", choices=SELECTIONS, default="all")
    plan.add_argument("--tag", required=True)
    pack = commands.add_parser("archive")
    pack.add_argument("--platform", choices=TARGETS, required=True)
    pack.add_argument("--tag", required=True)
    pack.add_argument("--stage", type=Path, required=True)
    pack.add_argument("--output", type=Path, required=True)
    sign = commands.add_parser("sign")
    sign.add_argument("--tag", required=True)
    sign.add_argument("--directory", type=Path, required=True)
    sign.add_argument("--public-key", type=Path, required=True)
    args = parser.parse_args()
    if args.command == "plan":
        result = build_plan(args.platform, args.tag)
        with Path(os.environ["GITHUB_OUTPUT"]).open("a") as output:
            for name, value in result.items():
                output.write(f"{name}={value}\n")
    elif args.command == "archive":
        print(archive(args.stage, args.output, args.platform, args.tag))
    else:
        sign_release(args.directory, args.tag, args.public_key)


if __name__ == "__main__":
    main()
