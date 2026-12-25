# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Opt-in live model/service qualification on an exclusively assigned test target."""

import os
import asyncio
import json
from dataclasses import asdict
from pydantic_core import to_json
from pathlib import Path
import tempfile
import unittest
from pydantic_ai.messages import ModelMessagesTypeAdapter

from noca_agent.clients import ServiceClients
from noca_agent.config import load_settings
from noca_agent.executor import execute_step


def native_approval_required(tool, args):
    """Authorize only the harmless operations this qualification explicitly requests."""
    if tool in ("wait", "inspect_image"):
        return False
    if tool == "computer":
        return args.get("action", "screenshot") not in ("screenshot", "screen", "capabilities")
    if tool == "computer_action":
        actions = args.get("actions", [])
        return not actions or any(action.get("action") != "move_pointer" for action in actions)
    if tool == "browser":
        return not (
            args.get("command") in ("init", "state", "content", "cleanup")
            or (
                args.get("command") == "navigate"
                and args.get("url") in ("https://example.com", "https://example.com/")
            )
        )
    if tool == "terminal":
        return not (
            args.get("command") == "run"
            and args.get("shell_command", "").strip() == "echo noca-native-check"
        )
    return True


@unittest.skipUnless(
    os.environ.get("NOCA_NATIVE_CONFIG"),
    "requires a configured model and native target services",
)
class NativeExecutorTests(unittest.IsolatedAsyncioTestCase):
    async def run_native(self, profile, instructions):
        settings = load_settings(Path(os.environ["NOCA_NATIVE_CONFIG"]))
        settings.validate_execution()
        workspace = Path(
            os.environ.get("NOCA_NATIVE_WORKSPACE") or tempfile.mkdtemp(prefix="noca-native-")
        )
        async with ServiceClients(settings) as clients:
            try:
                result = await execute_step(
                    step_id="native-" + profile,
                    instructions=instructions,
                    profile=profile,
                    settings=settings,
                    clients=clients,
                    workspace=workspace,
                    approval_required=native_approval_required,
                )
                workspace.mkdir(parents=True, exist_ok=True)
                evidence = asdict(result)
                # SDK serialization preserves binary image content for history replay.
                evidence["history"] = json.loads(ModelMessagesTypeAdapter.dump_json(result.history))
                (workspace / (profile + "-result.json")).write_bytes(to_json(evidence))
                print("Native evidence:", workspace)
                self.assertEqual(result.status, "completed", result.error)
                self.assertTrue(result.observations)
                self.assertTrue(result.output.evidence)
                if profile == "computer_use":
                    self.assertTrue(any(o.artifacts for o in result.observations))
                    self.assertTrue(
                        any(
                            isinstance(o.result, dict)
                            and any(
                                action.get("action") == "move_pointer"
                                and action.get("dispatched") is True
                                and action.get("execution", {}).get("status") == "dispatched"
                                for action in o.result.get("data", {}).get("results", [])
                            )
                            for o in result.observations
                        )
                    )
                elif profile == "browser_use":
                    self.assertTrue(
                        any("Example Domain" in json.dumps(o.result) for o in result.observations)
                    )
                else:
                    self.assertTrue(
                        any(
                            isinstance(o.result, dict)
                            and o.result.get("return_code") == 0
                            and "noca-native-check" in (o.result.get("output") or "")
                            for o in result.observations
                        )
                    )
            finally:
                if clients.browser_session_id:
                    await clients.browser("cleanup")

    async def test_computer(self):
        await self.run_native(
            "computer_use",
            "Capture the desktop and get screen dimensions, move the mouse to the screen center without clicking, and capture the result. Do not type or open anything.",
        )

    async def test_browser(self):
        await self.run_native(
            "browser_use",
            "Open https://example.com in the browser session, read its page content and verify the title Example Domain.",
        )

    async def test_terminal(self):
        await self.run_native(
            "terminal_use",
            "Run echo noca-native-check on the target and verify the output marker and zero exit code.",
        )


@unittest.skipUnless(
    os.environ.get("NOCA_NATIVE_TERMINAL_CONFIG"),
    "requires native terminal services on an exclusively assigned POSIX target",
)
class NativeTerminalFailureTests(unittest.IsolatedAsyncioTestCase):
    async def test_nonzero_exit_is_preserved_synchronously_and_asynchronously(self):
        # No model needed: this verifies the real service protocol, including failure results.
        settings = load_settings(Path(os.environ["NOCA_NATIVE_TERMINAL_CONFIG"]))
        async with ServiceClients(settings) as clients:
            for mode in ("run", "run_async"):
                with self.subTest(mode=mode):
                    result = await clients.terminal(mode, shell_command="sh -c 'exit 7'", timeout=5)
                    if mode == "run_async":
                        operation_id = result["operation_id"]
                        try:
                            async with asyncio.timeout(15):
                                while operation_id in clients.operation_ids:
                                    result = await clients.terminal(
                                        "operation", operation_id=operation_id
                                    )
                                    if operation_id in clients.operation_ids:
                                        await asyncio.sleep(0.25)
                        finally:
                            if operation_id in clients.operation_ids:
                                await clients.terminal("cancel", operation_id=operation_id)
                        result = result["result"]
                    self.assertEqual(
                        result.get("return_code"), 7, "Service lost command exit status"
                    )
