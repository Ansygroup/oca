# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Opt-in live checks: exclusive POSIX target and explicitly configured credentials."""

import json
import os
from pathlib import Path
import tempfile
import subprocess
import unittest
from uuid import uuid4

from noca_agent.clients import ServiceClients
from noca_agent.config import load_settings
from noca_agent.orchestrator import run_task
from noca_agent.store import Store


@unittest.skipUnless(os.environ.get("NOCA_NATIVE_ORCHESTRATOR_CONFIG") and os.environ.get("NOCA_NATIVE_VM"),
                     "requires a real model and exclusively assigned Multipass POSIX VM")
class NativeOrchestratorTests(unittest.IsolatedAsyncioTestCase):
    async def exercise(self, mode):
        settings = load_settings(Path(os.environ["NOCA_NATIVE_ORCHESTRATOR_CONFIG"]))
        settings.state_dir = Path(tempfile.mkdtemp(prefix="noca-native-orchestrator-"))
        target = "/tmp/noca-task5-" + uuid4().hex
        (settings.state_dir / "native-manifest.json").write_text(json.dumps({
            "mode": mode, "task_id": "native-" + mode, "target_file": target + "/heading.txt"
        }), encoding="utf-8")
        print("Native evidence:", settings.state_dir, flush=True)
        query = (
            "Complete this content-to-file validation. Begin with two independent activities: "
            "use browser_use to open https://example.com and verify its visible main heading "
            f"is exactly Example Domain; use terminal_use to create the new directory {target}. "
            "Preserve their independence in the plan. After both activities succeed, use "
            f"terminal_use to write exactly Example Domain with no trailing newline to {target}/heading.txt, "
            "read it back and verify exact content. Then use computer_use to get screen dimensions "
            "and capture a fresh desktop screenshot without typing or clicking. Report the file "
            "path, verified content and screenshot evidence. Target file writes must stay inside "
            "the new directory; agent-managed screenshot artifacts may use the configured agent workspace."
        )
        result = await run_task(settings, "native-" + mode, query, mode,
                                approval_required=lambda tool, args: False)
        (settings.state_dir / "native-result.json").write_text(json.dumps(result, indent=2), encoding="utf-8")
        self.assertEqual(result["status"], "succeeded", result["final"])
        self.assertEqual({s["profile"] for s in result["steps"]},
                         {"browser_use", "terminal_use", "computer_use"})
        if settings.limits.max_model_requests is not None:
            self.assertLessEqual(result["used_requests"], settings.limits.max_model_requests)
        self.assertFalse(result["missing_artifacts"])
        self.assertTrue(any(o["artifacts"] for s in result["steps"] for o in s["observations"]))
        store = Store(settings.state_dir)
        self.assertEqual(store.read_task("native-" + mode)["final"], result["final"])
        batches = [e["data"]["started_steps"] for e in store.events("native-" + mode)
                   if "started_steps" in e["data"]]
        self.assertTrue(any(len(batch) > 1 for batch in batches) if mode == "parallel"
                        else all(len(batch) == 1 for batch in batches), batches)
        # Verify actual bytes through an independent channel. Terminal-service
        # output currently contains prompts/markers and loses nonzero exit codes.
        actual = subprocess.run([
            "multipass", "exec", os.environ["NOCA_NATIVE_VM"], "--", "python3", "-c",
            "from pathlib import Path; import sys; sys.stdout.buffer.write(Path(sys.argv[1]).read_bytes())",
            target + "/heading.txt",
        ], capture_output=True, timeout=30, check=True)
        self.assertEqual(actual.stdout, b"Example Domain")
        (settings.state_dir / "independent-file-check.json").write_text(
            json.dumps({"path": target + "/heading.txt", "content": actual.stdout.decode(),
                        "matches": True}), encoding="utf-8")

    async def test_sequential_content_to_file_workflow(self):
        await self.exercise("sequential")

    async def test_parallel_content_to_file_workflow(self):
        await self.exercise("parallel")


@unittest.skipUnless(os.environ.get("NOCA_NATIVE_BROWSER_CONFIG"),
                     "requires an exclusively assigned native browser service")
class NativeBrowserTitleTests(unittest.IsolatedAsyncioTestCase):
    async def test_example_document_title_is_preserved(self):
        settings = load_settings(Path(os.environ["NOCA_NATIVE_BROWSER_CONFIG"]))
        async with ServiceClients(settings) as clients:
            try:
                await clients.browser("navigate", url="https://example.com")
                await clients.browser("content")
                state = await clients.browser("state")
                self.assertEqual(state["result"]["title"], "Example Domain", state["result"])
            finally:
                if clients.browser_session_id:
                    await clients.browser("cleanup")


@unittest.skipUnless(os.environ.get("NOCA_NATIVE_TERMINAL_CONFIG"),
                     "requires an exclusively assigned native POSIX terminal service")
class NativeTerminalFileTests(unittest.IsolatedAsyncioTestCase):
    async def test_read_file_does_not_include_shell_prompts_or_command_markers(self):
        settings = load_settings(Path(os.environ["NOCA_NATIVE_TERMINAL_CONFIG"]))
        path = "/tmp/noca-file-contract-" + uuid4().hex + ".txt"
        async with ServiceClients(settings) as clients:
            await clients.terminal("write_file", path=path, content="Example Domain")
            actual = await clients.terminal("read_file", path=path)
        self.assertEqual(actual.get("output"), "Example Domain", actual)
