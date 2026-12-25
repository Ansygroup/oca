# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Fail closed when the container's publishing evidence is incomplete."""

import argparse
import hashlib
import json
from pathlib import Path
import re
import urllib.parse


ROOT = Path(__file__).resolve().parents[1]


def check_expression(expression, identifiers, definitions, exceptions=frozenset()):
    if not isinstance(expression, str) or not expression.strip():
        raise ValueError("Missing license expression")
    tokens = re.findall(r"[A-Za-z0-9][A-Za-z0-9.+-]*|[()]", expression)
    if "".join(tokens) != re.sub(r"\s", "", expression):
        raise ValueError(f"Invalid SPDX expression: {expression}")
    position = 0

    def atom():
        nonlocal position
        if position >= len(tokens):
            raise ValueError(f"Incomplete SPDX expression: {expression}")
        token = tokens[position]
        position += 1
        if token == "(":
            parse_or()
            if position >= len(tokens) or tokens[position] != ")":
                raise ValueError(f"Unclosed SPDX group: {expression}")
            position += 1
        elif token in identifiers | definitions:
            if position < len(tokens) and tokens[position] == "WITH":
                position += 1
                if position >= len(tokens) or tokens[position] not in exceptions:
                    raise ValueError(f"Undefined SPDX exception: {expression}")
                position += 1
        else:
            raise ValueError(f"Undefined or indeterminate license: {token}")

    def parse_and():
        nonlocal position
        atom()
        while position < len(tokens) and tokens[position] == "AND":
            position += 1
            atom()

    def parse_or():
        nonlocal position
        parse_and()
        while position < len(tokens) and tokens[position] == "OR":
            position += 1
            parse_and()

    parse_or()
    if position != len(tokens):
        raise ValueError(f"Invalid SPDX expression: {expression}")


def contained(root, relative):
    result = (root / relative).resolve()
    if not result.is_relative_to(root.resolve()):
        raise ValueError(f"Source path escapes the delivered bundle: {relative}")
    return result


def check_archive(bundle, entry):
    path = contained(bundle, entry["path"])
    if not path.is_file():
        raise ValueError(f"Missing delivered source: {entry['component']}")
    with path.open("rb") as stream:
        actual = hashlib.file_digest(stream, "sha256").hexdigest()
    if actual != entry["sha256"]:
        raise ValueError(f"Source archive hash mismatch: {entry['path']}")


def check_config(root):
    """Validate the pinned approved base, source delivery, and license definitions."""
    registry = json.loads((root / "compliance/licenses.json").read_text())
    plan = json.loads((root / "compliance/source-plan.json").read_text())
    base = plan["base_image"]
    if not re.fullmatch(r"nvcr\.io/nvidia/base/ubuntu:24\.04@sha256:[0-9a-f]{64}", base):
        raise ValueError("Use the approved NVIDIA-managed Ubuntu 24.04 image pinned by SHA-256 digest")
    parsed = urllib.parse.urlsplit(plan["base_source_archive"])
    if parsed.scheme != "https" or not (parsed.hostname or "").endswith(".nvidia.com"):
        raise ValueError("Base source delivery must use an NVIDIA-managed HTTPS location")
    if plan["delivery"] != "in-container" or plan["source_directory"] != "/opt/noca/open-source/sources":
        raise ValueError("This release profile requires in-container source delivery")
    definitions = set()
    for definition in registry["definitions"]:
        path = contained(root, definition["text"])
        if not path.is_file() or hashlib.sha256(path.read_bytes()).hexdigest() != definition["sha256"]:
            raise ValueError(f"Missing or changed license definition: {definition['id']}")
        definitions.add(definition["id"])
    identifiers = set(registry["standard_ids"])
    exceptions = set(registry.get("exception_ids", []))
    for package in registry["packages"]:
        check_expression(package["expression"], identifiers, definitions, exceptions)
    for package in plan["native_sources"]:
        check_expression(package["license"], identifiers, definitions, exceptions)
    return plan, registry, identifiers, definitions, exceptions


def check_bundle(root, bundle):
    plan, registry, identifiers, definitions, exceptions = check_config(root)
    source = json.loads((bundle / "SOURCE_INDEX.json").read_text())
    inventory = json.loads((bundle / "inventory.json").read_text())
    if source["base_image"] != plan["base_image"] or inventory["base_image"] != plan["base_image"]:
        raise ValueError("The source inventory does not match the approved base")
    if source["delivery"] != "in-container":
        raise ValueError("Upstream links or an unapproved written offer are not source delivery")
    if source["base_source_archive"] != plan["base_source_archive"]:
        raise ValueError("Base source archive does not match the reviewed plan")
    manifest = (bundle / "NVIDIA_BASE_SOURCE_MANIFEST.txt").read_bytes()
    if hashlib.sha256(manifest).hexdigest() != plan["base_source_manifest_sha256"]:
        raise ValueError("NVIDIA base source manifest hash mismatch")
    notice = (bundle / "THIRD-PARTY.txt").read_text()
    if "NVIDIA CORPORATION & AFFILIATES" not in notice:
        raise ValueError("Missing NVIDIA copyright attribution")
    for package in registry["packages"]:
        if f"{package['name']} {package['version']}" not in notice:
            raise ValueError(f"Missing package attribution: {package['name']}")
    components = set()
    for entry in source["archives"]:
        check_archive(bundle, entry)
        components.add(entry["component"])
    required = {p["source_package"] + "-" + p["source_version"] for p in plan["primary_sources"]}
    required.update(p["source_package"] + "-" + p["source_version"] for p in plan["base_source_supplements"])
    required.update(p["name"] + "-" + p["version"] for p in plan["native_sources"])
    required.update("rust-" + commit for commit in inventory["rustc_commits"])
    if not required.issubset(components):
        raise ValueError(f"Source closure is incomplete: {sorted(required - components)}")
    coverage = source["base_source_coverage"]
    if coverage["matched_in_nvidia_archive"] + len(coverage["covered_by_in_container_supplements"]) != len(inventory["base_packages"]):
        raise ValueError("Approved-base source coverage is incomplete")
    for component in inventory.get("embedded_declared_components", []):
        for expression in component["licenses"]:
            check_expression(expression, identifiers, definitions, exceptions)
    source_licenses = json.loads((bundle / "SOURCE_LICENSES.json").read_text())
    delivered_paths = {p["path"] for p in source["archives"]}
    for package in source_licenses:
        check_expression(package["expression"], identifiers, definitions, exceptions)
        if package["source_path"] not in delivered_paths:
            raise ValueError(f"License record has no delivered source: {package['name']}")
    declared = {(p["name"], p["version"]) for p in inventory.get("embedded_declared_components", [])}
    covered = {(p["name"], p["version"]) for p in source_licenses}
    if declared - covered:
        raise ValueError(f"Publisher-declared Cargo source coverage is incomplete: {sorted(declared - covered)}")
    print(f"Publishing evidence passes: {len(registry['packages'])} added packages, "
          f"{len(source['archives'])} source files, NVIDIA base source coverage and attribution.")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--bundle-dir", type=Path)
    args = parser.parse_args()
    if args.bundle_dir:
        check_bundle(ROOT, args.bundle_dir)
    else:
        check_config(ROOT)
        print("License definitions and publishing configuration pass; build and check the source bundle before publishing.")


if __name__ == "__main__":
    main()
