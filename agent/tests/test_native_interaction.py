# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Opt-in real Computer Interaction service smoke tests; no model API required.

NOCA_NATIVE_INTERACTION_CONFIG must identify an exclusively assigned desktop.
These tests move its pointer, without clicking or typing.
"""

import base64
import os
from pathlib import Path
import tempfile
import unittest
from uuid import uuid4

from pydantic import TypeAdapter
from pydantic_ai import ModelRetry
from pydantic_ai.messages import ModelResponse, ToolCallPart, ToolReturnPart

from noca_agent.clients import ServiceClients
from noca_agent.config import load_settings
from noca_agent.interaction_models import Action
import test_executor as fixtures


@unittest.skipUnless(os.environ.get("NOCA_NATIVE_INTERACTION_CONFIG"),
                     "requires an exclusively assigned Computer Interaction desktop")
class NativeInteractionTests(unittest.IsolatedAsyncioTestCase):
    async def asyncSetUp(self):
        self.settings = load_settings(
            Path(os.environ["NOCA_NATIVE_INTERACTION_CONFIG"]), environ={})
        self.clients = ServiceClients(self.settings)
        self.addAsyncCleanup(self.clients.aclose)
        workspace = tempfile.TemporaryDirectory(prefix="noca-interaction-smoke-")
        self.addCleanup(workspace.cleanup)
        self.root = Path(workspace.name)

    run_step = fixtures.ExecutorTests.run_step
    finish = staticmethod(fixtures.ExecutorTests.finish)

    async def test_observe_move_replay_and_reject_missing_state(self):
        for action in ("screen", "capabilities"):
            self.assertTrue((await self.clients.interaction.computer(action))["ok"])
        for command in ("roots", "windows", "capabilities"):
            self.assertTrue((await self.clients.interaction.accessibility(command))["ok"])
        state = (await self.clients.interaction.computer())["data"]["state"]
        self.assertTrue(base64.b64decode(state["screenshot"]).startswith(b"\x89PNG\r\n\x1a\n"))
        geometry = state["geometry"]
        point = {"space": "capture_px", "x": geometry["image_width_px"] // 3,
                 "y": geometry["image_height_px"] // 3}
        move = TypeAdapter(Action).validate_python({"action": "move_pointer", "target": {"point": point}})
        key = "smoke_" + uuid4().hex
        result = await self.clients.interaction.computer_action(
            state["header"]["state_id"], [move], idempotency_key=key)
        outcome = result["data"]["results"][0]
        self.assertTrue(outcome["dispatched"], outcome)
        self.assertEqual(outcome["execution"]["status"], "dispatched", outcome)
        self.assertIn("verification", outcome)
        self.assertIn("cleanup", outcome)
        self.assertIn("successor", outcome)
        replay = await self.clients.interaction.computer_action(
            state["header"]["state_id"], [move], idempotency_key=key)
        self.assertTrue(replay["data"]["replayed_result"])
        self.assertEqual(result["data"]["transaction_id"], replay["data"]["transaction_id"])
        fresh = (await self.clients.interaction.computer())["data"]["state"]
        desktop = outcome["execution"]["desktop_coordinates"]
        self.assertEqual(fresh["cursor"]["cursor_position_desktop_px"], desktop)
        with self.assertRaisesRegex(ModelRetry, "fresh observation"):
            await self.clients.interaction.computer_action("state_missing_smoke", [move])

    async def test_executor_stores_live_images_and_transaction_evidence(self):
        calls = 0

        def model(messages, info):
            nonlocal calls
            calls += 1
            if calls == 1:
                return ModelResponse(parts=[ToolCallPart("computer", {"action": "screenshot"}, "observe")])
            if calls == 2:
                observation = next(
                    part.content["result"] for message in reversed(messages) for part in message.parts
                    if isinstance(part, ToolReturnPart) and part.tool_name == "computer")
                state = observation["data"]["state"]
                return ModelResponse(parts=[ToolCallPart("computer_action", {
                    "state_id": state["header"]["state_id"], "actions": [{
                        "action": "move_pointer", "target": {"point": {
                            "space": "capture_px", "x": state["geometry"]["image_width_px"] // 2,
                            "y": state["geometry"]["image_height_px"] // 2}}}]}, "move")])
            return self.finish(messages)

        result = await self.run_step(model, profile="computer_use")
        self.assertEqual(result.status, "completed", result.error)
        self.assertEqual(len(result.observations), 2)
        for observation in result.observations:
            self.assertTrue(observation.artifacts)
            self.assertTrue(all(Path(path).is_file() for path in observation.artifacts))
        outcome = result.observations[1].result["data"]["results"][0]
        self.assertEqual(outcome["execution"]["status"], "dispatched")
        self.assertTrue(outcome["dispatched"])
