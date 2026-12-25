#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Synthetic file-backed CLI test double. This is NOT an encrypted backend."""
import argparse
import base64
import fcntl
import hashlib
import json
import os
from pathlib import Path
import sys
import uuid


def main():
    """Run the synthetic credential CLI against an explicitly isolated test vault."""
    parser = argparse.ArgumentParser()
    parser.add_argument("group", choices=["credentials"])
    parser.add_argument("--root", required=True)
    parser.add_argument("operation", choices=["put", "read", "delete"])
    parser.add_argument("reference", nargs="?")
    parser.add_argument("--family")
    parser.add_argument("--resource")
    parser.add_argument("--raw", action="store_true")
    parser.add_argument("--force", action="store_true")
    args = parser.parse_args()
    root = Path(args.root)
    if not root.name.startswith("noca-test-vault-"):
        raise SystemExit("test adapter requires its isolated test directory")
    lock = os.open(root / "lock", os.O_RDWR | os.O_CREAT, 0o600)
    try:
        fcntl.flock(lock, fcntl.LOCK_EX)
        path = root / "synthetic-values.json"
        values = json.loads(path.read_bytes()) if path.exists() else {}
        if args.operation == "read":
            if args.reference not in values:
                print("credential_missing", file=sys.stderr); return 1
            sys.stdout.buffer.write(base64.b64decode(values[args.reference]))
            return 0
        if args.operation == "put":
            reference = "ncu1:" + "a" * 32 + ":" + args.family + ":" + hashlib.sha256(args.resource.encode()).hexdigest() + ":" + uuid.uuid4().hex
            values[reference] = base64.b64encode(sys.stdin.buffer.read()).decode()
        else:
            values.pop(args.reference, None)
        temporary = path.with_suffix(".tmp")
        descriptor = os.open(temporary, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
        with os.fdopen(descriptor, "w") as handle:
            json.dump(values, handle); handle.flush(); os.fsync(handle.fileno())
        os.replace(temporary, path)
        if args.operation == "put":
            print(json.dumps({"reference": reference}))
        return 0
    finally:
        os.close(lock)


if __name__ == "__main__":
    raise SystemExit(main())
