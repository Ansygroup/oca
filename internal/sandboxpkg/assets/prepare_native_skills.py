# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Prepare the writable skill upload directory for the installed agent.

Runs as root only during CLI sandbox image construction. Agents that read
NOCA_SKILLS_DIR keep their package immutable: packaged skills are copied to
/app/skills. Older agents without that setting get the previous adjacent link.
"""
import importlib.util
from pathlib import Path
import shutil

spec = importlib.util.find_spec("noca_agent")
if spec is not None:
    adjacent = Path(spec.origin).parent / "skills"
    writable = Path("/app/skills")
    writable.mkdir(parents=True, exist_ok=True)
    library = importlib.util.find_spec("noca_agent.skill_library")
    configurable = library is not None and "SKILLS_DIR_ENV" in Path(library.origin).read_text()
    if adjacent.resolve() != writable and adjacent.is_dir():
        shutil.copytree(adjacent, writable, dirs_exist_ok=True)
    if not configurable and adjacent.resolve() != writable:
        if adjacent.is_symlink():
            adjacent.unlink()
        elif adjacent.exists():
            shutil.rmtree(adjacent)
        adjacent.symlink_to(writable, target_is_directory=True)
    for entry in [writable, *writable.rglob("*")]:
        shutil.chown(entry, user="sandbox", group="sandbox")
