#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Capture public Cobra command help without invoking command handlers."""

import argparse
import hashlib
import json
import pathlib
import re
import subprocess


def sections(text):
    result = {}
    current = "description"
    result[current] = []
    for line in text.splitlines():
        if re.fullmatch(r"[A-Za-z][A-Za-z ]+:", line):
            current = line[:-1]
            result.setdefault(current, [])
        else:
            result[current].append(line)
    return {key: "\n".join(lines).strip() for key, lines in result.items()}


def capture(binary):
    pending = [()]
    commands = []
    seen = set()
    while pending:
        path = pending.pop(0)
        if path in seen:
            raise RuntimeError(f"Repeated command path: {path}")
        seen.add(path)
        run = subprocess.run(
            [str(binary), *path, "--help"],
            capture_output=True,
            text=True,
            timeout=15,
            check=True,
        )
        parsed = sections(run.stdout)
        expected = "noca" + (" " + " ".join(path) if path else "")
        usage = parsed.get("Usage", "")
        if not any(
            line.strip() == expected or line.strip().startswith(expected + " ")
            for line in usage.splitlines()
        ):
            raise RuntimeError(f"Help did not resolve {expected!r}: {usage!r}")
        children = []
        for line in parsed.get("Available Commands", "").splitlines():
            match = re.fullmatch(r"([a-z][a-z0-9-]*)(?:[ \t]+(.*))?", line.strip())
            if match:
                name, description = match.groups()
                children.append({"name": name, "description": description or ""})
                if name != "help":
                    pending.append((*path, name))
        flags = {}
        for key in ("Flags", "Global Flags"):
            flags[key] = []
            for line in parsed.get(key, "").splitlines():
                if not line.lstrip().startswith("-"):
                    continue
                declaration = re.split(r"\s{2,}", line.strip(), maxsplit=1)[0]
                flags[key].append({
                    "names": re.findall(r"(?<!\S)--?[A-Za-z][\w-]*", declaration),
                    "declaration": declaration,
                    "help_line": line.strip(),
                })
        commands.append({
            "path": list(path),
            "command": expected,
            "description": parsed.get("description", ""),
            "usage": usage.splitlines(),
            "children": children,
            "flags": flags,
            "help": run.stdout,
            "stderr": run.stderr,
            "semantic_support": "requires handler/runtime verification",
        })
    return commands


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", type=pathlib.Path, required=True)
    parser.add_argument("--source", required=True, help="Repository or source identifier")
    parser.add_argument("--revision", required=True)
    parser.add_argument("--output", type=pathlib.Path, required=True)
    args = parser.parse_args()
    binary = args.binary.resolve(strict=True)
    commands = capture(binary)
    inventory = {
        "schema_version": 1,
        "source": args.source,
        "revision": args.revision,
        "binary_sha256": hashlib.sha256(binary.read_bytes()).hexdigest(),
        "capture_method": "public command --help; handlers not executed",
        "scope": "Public help tree; hidden commands excluded. Help text does not establish semantic runtime support.",
        "command_count_including_root": len(commands),
        "commands": commands,
    }
    args.output.parent.mkdir(parents=True, exist_ok=True)
    args.output.write_text(json.dumps(inventory, indent=2) + "\n")
    print(f"Captured {len(commands)} command entries to {args.output}")


if __name__ == "__main__":
    main()
