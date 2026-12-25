#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Verify first-party notices and the completeness of the services source import."""

import json
from pathlib import Path
import subprocess

ROOT = Path(__file__).resolve().parents[1]
REPOSITORY = ROOT.parent
COPYRIGHT = b"SPDX-FileCopyrightText:"
LICENSE = b"SPDX-License-Identifier: Apache-2.0"


def main():
    paths = subprocess.check_output(
        ["git", "ls-files", "--cached", "--others", "--exclude-standard", "-z", "controllers/"],
        cwd=REPOSITORY,
    ).decode().split("\0")
    missing = []
    checked = 0
    for name in sorted(set(paths)):
        if not name:
            continue
        path = REPOSITORY / name
        if not path.is_file():
            continue
        relative = path.relative_to(ROOT)
        if relative == Path("LICENSE") or relative.parts[:2] == ("third_party", "licenses"):
            continue
        if relative == Path("NOTICE"):
            if "NVIDIA CORPORATION & AFFILIATES" not in path.read_text():
                missing.append(name)
            continue
        sidecar = path.with_name(path.name + ".license")
        data = sidecar.read_bytes() if sidecar.is_file() else path.read_bytes()[:2048]
        if COPYRIGHT not in data or LICENSE not in data:
            missing.append(name)
        checked += 1
    if missing:
        raise SystemExit("Missing source headers or sidecars:\n" + "\n".join(missing))
    record = json.loads((ROOT / "IMPORT.json").read_text())
    paths = record.get("path_map", {name: name for name in record["files"]})
    if set(paths) != set(record["files"]) or len(set(paths.values())) != len(paths):
        raise SystemExit("Import path map must cover every original file exactly once")
    for name in paths.values():
        if Path(name).is_absolute() or ".." in Path(name).parts:
            raise SystemExit("Import path map must stay within controllers/")
    source_paths = {
        original: current for original, current in paths.items()
        if "docs" not in Path(current).parts and Path(current).suffix != ".md"
    }
    missing = [original for original, current in source_paths.items()
               if not (ROOT / current).is_file()]
    if missing:
        raise SystemExit("Imported files missing:\n" + "\n".join(missing))
    if (ROOT / ".gitlab-ci.yml").exists():
        raise SystemExit("Use the monorepo's GitHub workflows for services CI")
    print(f"Checked {checked} first-party files and {len(source_paths)} source provenance paths.")


if __name__ == "__main__":
    main()
