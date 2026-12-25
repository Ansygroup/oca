# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Adapt the selected Codex runner to OpenShell's positive-PID signal policy.

The runner already tracks descendants with psutil process identities. Retain
that cleanup and signal the asyncio-owned parent directly instead of using a
process-group signal, which OpenShell v0.1.4 denies even after the parent exits.
Fail the build if the expected source contract changes.
"""

from pathlib import Path


def adapt(source: str) -> str:
    old = "            os.killpg(process.pid, signal.SIGKILL if force else signal.SIGTERM)"
    new = (
        "            if process.returncode is None:\n"
        "                process.send_signal(signal.SIGKILL if force else signal.SIGTERM)"
    )
    if "child.send_signal(" not in source or "child.create_time()" not in source:
        raise ValueError("Codex runner must track descendant process identities")
    if old not in source and source.count(new) == 1:
        return source
    if source.count(old) != 1:
        raise ValueError("unsupported Codex runner signal implementation")
    return source.replace(old, new)


if __name__ == "__main__":
    path = Path("/app/app/codex_runner.py")
    updated = adapt(path.read_text())
    compile(updated, str(path), "exec")
    path.write_text(updated)
