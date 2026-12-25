# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Unattended runs replan past uncertain actions instead of waiting for a human."""
import json
import unittest

import httpx2
from pydantic_ai.models.function import FunctionModel

from noca_agent.clients import ServiceClients
import noca_agent.orchestrator as orchestrator_module
from noca_agent.orchestrator import MAX_UNATTENDED_RECOVERIES, Orchestrator
from noca_agent.store import Store
import test_controls


def step(step_id):
    return {"id": step_id, "description": "Perform and verify " + step_id, "profile": "terminal_use",
            "dependencies": []}


class UnattendedRecoveryTests(unittest.IsolatedAsyncioTestCase):
    asyncSetUp = test_controls.ControlTests.asyncSetUp
    planning = test_controls.ControlTests.planning
    executing = test_controls.ControlTests.executing

    async def asyncSetUp(self):
        await test_controls.ControlTests.asyncSetUp(self)
        self.plans = [{"steps": [step(s)]} for s in "abcdef"]
        self.timeouts = 1
        self.disconnects = 0
        self.reasons = []
        pause = orchestrator_module.UNATTENDED_SERVICE_PAUSE_SECONDS
        orchestrator_module.UNATTENDED_SERVICE_PAUSE_SECONDS = 0
        self.addCleanup(setattr, orchestrator_module, "UNATTENDED_SERVICE_PAUSE_SECONDS", pause)

    async def service(self, request):
        if request.url.path == "/command/execute":
            if self.disconnects:
                self.actions.append(json.loads(request.content)["command"])
                self.disconnects -= 1
                # A busy target drops the connection; the command may or may not have run.
                raise httpx2.ReadError("connection reset", request=request)
            if self.timeouts:
                self.actions.append(json.loads(request.content)["command"])
                self.timeouts -= 1
                # The command may have run; only the response was lost.
                raise httpx2.ReadTimeout("response lost", request=request)
        return await test_controls.ControlTests.service(self, request)

    async def recording_planning(self, messages, info):
        if any(t.name == "propose_plan" for t in info.output_tools):
            self.reasons.append(test_controls.prompt_payload(messages)["context"]["reason"])
        return await self.planning(messages, info)

    async def invoke(self, *, unattended):
        self.store = Store(self.settings.state_dir)
        async with ServiceClients(self.settings, transport=httpx2.MockTransport(self.service)) as clients:
            runner = Orchestrator(self.settings, self.store, clients, approve_tools=True,
                                  approval_required=lambda tool, args: False,
                                  planner_model=FunctionModel(self.recording_planning),
                                  executor_model=FunctionModel(self.executing), unattended=unattended)
            return await runner.run("t", "Verify release", "sequential")

    async def test_attended_run_still_asks_for_recovery(self):
        state = await self.invoke(unattended=False)
        self.assertEqual(state["status"], "awaiting_input")
        self.assertEqual(state["checkpoint"]["recovery"]["steps"], ["a"])

    async def test_unattended_run_verifies_and_continues(self):
        state = await self.invoke(unattended=True)
        self.assertEqual(state["status"], "succeeded", state["final"])
        self.assertEqual(state["checkpoint"]["unattended_recoveries"], 1)
        self.assertEqual(state["checkpoint"]["reviewed_interruptions"], ["a"])
        self.assertIsNone(state["checkpoint"]["recovery"])
        self.assertFalse(any(r["kind"] == "input" for r in state["requests"]))
        self.assertIn("Unattended recovery", self.reasons[1])
        self.assertIn("verify what happened", self.reasons[1])
        self.assertEqual(len(self.actions), 2)

    async def test_unattended_recoveries_are_bounded(self):
        self.timeouts = 99
        state = await self.invoke(unattended=True)
        self.assertEqual(state["status"], "awaiting_input")
        self.assertEqual(state["checkpoint"]["unattended_recoveries"], MAX_UNATTENDED_RECOVERIES)
        self.assertEqual(len(self.actions), MAX_UNATTENDED_RECOVERIES + 1)


class UnattendedServiceRecoveryTests(UnattendedRecoveryTests):
    async def asyncSetUp(self):
        await UnattendedRecoveryTests.asyncSetUp(self)
        self.timeouts, self.disconnects = 0, 1

    async def test_attended_run_still_asks_for_recovery(self):
        state = await self.invoke(unattended=False)
        self.assertEqual(state["status"], "awaiting_input")
        self.assertTrue(any("Restore service access" in str(r["payload"]) for r in state["requests"]))

    async def test_unattended_run_verifies_and_continues(self):
        state = await self.invoke(unattended=True)
        self.assertEqual(state["status"], "succeeded", state["final"])
        self.assertEqual(state["checkpoint"]["unattended_recoveries"], 1)
        self.assertFalse(any(r["kind"] == "input" for r in state["requests"]))
        self.assertIn("Unattended recovery (service_transport_error)", self.reasons[1])
        self.assertEqual(len(self.actions), 2)

    async def test_unattended_recoveries_are_bounded(self):
        self.disconnects = 99
        state = await self.invoke(unattended=True)
        self.assertEqual(state["status"], "awaiting_input")
        self.assertEqual(state["checkpoint"]["unattended_recoveries"], MAX_UNATTENDED_RECOVERIES)


if __name__ == "__main__":
    unittest.main()
