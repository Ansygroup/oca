# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Check agent source headers, retained upstream texts, and built-wheel notices."""

import argparse
from email.parser import BytesParser
import hashlib
import json
from pathlib import Path
import subprocess
import zipfile


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--wheel", type=Path)
    args = parser.parse_args()
    agent = Path(__file__).resolve().parents[1]
    repository = agent.parent
    output = subprocess.check_output(
        ["git", "ls-files", "--cached", "--others", "--exclude-standard", "-z", "agent/"],
        cwd=repository,
    )
    checked = 0
    missing = []
    for name in sorted(set(output.decode().strip("\0").split("\0"))):
        path = repository / name
        if not path.is_file():
            continue
        relative = path.relative_to(agent)
        # Keep upstream license text intact; it is verified by its source hash.
        if relative.parts[:2] == ("third_party", "licenses") or relative == Path("LICENSE"):
            continue
        data = path.with_name(path.name + ".license")
        content = data.read_bytes() if data.is_file() else path.read_bytes()[:2048]
        if path.name == "NOTICE":
            if b"Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES" not in content:
                missing.append(name)
        elif not all(marker in content for marker in (
            b"SPDX-FileCopyrightText:", b"SPDX-License-Identifier: Apache-2.0",
        )):
            missing.append(name)
        checked += 1
    if missing:
        raise SystemExit("Missing license headers or sidecars:\n" + "\n".join(missing))

    sources = json.loads((agent / "third_party/LICENSE_SOURCES.json").read_text())
    required = ["LICENSE", "NOTICE", "THIRD_PARTY_NOTICES.md",
                "third_party/LICENSE_SOURCES.json", "third_party/LICENSE_SOURCES.json.license"]
    for source in sources:
        relative = source["path"]
        data = (agent / relative).read_bytes()
        if hashlib.sha256(data).hexdigest() != source["sha256"]:
            raise SystemExit(f"Retained upstream text differs from recorded hash: {relative}")
        required.append(relative)

    if args.wheel:
        with zipfile.ZipFile(args.wheel) as wheel:
            metadata_files = [name for name in wheel.namelist() if name.endswith(".dist-info/METADATA")]
            if len(metadata_files) != 1:
                raise SystemExit("Expected exactly one wheel METADATA file")
            prefix = metadata_files[0].removesuffix("METADATA")
            metadata = BytesParser().parsebytes(wheel.read(metadata_files[0]))
            if metadata["License-Expression"] != "Apache-2.0":
                raise SystemExit("Wheel must declare License-Expression: Apache-2.0")
            declared = metadata.get_all("License-File", [])
            for relative in required:
                if relative not in declared:
                    raise SystemExit(f"Wheel does not declare License-File: {relative}")
                if wheel.read(prefix + "licenses/" + relative) != (agent / relative).read_bytes():
                    raise SystemExit(f"Wheel license text differs from source: {relative}")
        print("Wheel license metadata and all required notices match source files.")
    print(f"Checked {checked} first-party files and {len(sources)} retained upstream license texts.")


if __name__ == "__main__":
    main()
