# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Executed through the trusted compute API, never the sandbox login shell."""
import json
import os
from pathlib import Path
import sys
import stat
import site


def immutable(path):
    path = Path(path)
    for entry in (path, *path.parents, path.resolve(strict=True), *path.resolve().parents):
        info = entry.lstat()
        if info.st_uid != 0 or (not stat.S_ISLNK(info.st_mode) and info.st_mode & 0o022):
            raise ValueError(str(entry))


try:
    for path in ("/app", "/sandbox", "/app/runtime.env", "/bin/bash", "/bin/sh", "/usr/bin/env", sys.executable):
        immutable(path)
    for name in (".profile", ".bashrc", ".bash_login", ".bash_profile"):
        path = Path("/sandbox") / name
        if path.exists() or path.is_symlink():
            immutable(path)
    # A root directory alone is insufficient: an existing user-writable module
    # or bytecode file can still replace the launcher before its own checks run.
    for directory in [*sys.path, *site.getsitepackages()]:
        if not Path(directory).exists():
            continue
        immutable(directory)
        for root, dirs, files in os.walk(directory):
            for name in dirs + files:
                immutable(Path(root) / name)
    print(json.dumps({"protected": True}))
except (ValueError, OSError) as error:
    print(json.dumps({"protected": False, "reason": str(error)}))
    sys.exit(5)
