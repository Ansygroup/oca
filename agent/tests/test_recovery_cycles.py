# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Recovery must never lock a task, however many pause, crash and resume cycles occur."""
import asyncio
from dataclasses import replace
import json
from pathlib import Path
import sqlite3
import unittest
from unittest.mock import patch

import httpx2
from pydantic_ai import RunUsage
from pydantic_ai.messages import ModelResponse, ToolCallPart, ToolReturnPart
from pydantic_ai.models.function import FunctionModel

from noca_agent import orchestrator
from noca_agent.clients import ServiceClients
from noca_agent.executor import ExecutionResult, Observation
from noca_agent.orchestrator import Orchestrator, control_task
from noca_agent.store import Store, StoreError
import test_controls


class ProcessLost(BaseException):
    """The runner process dies; nothing after the raise point is saved."""


def step(step_id, dependencies=(), description=None):
    return {"id": step_id, "description": description or "Perform and verify " + step_id,
            "profile": "terminal_use", "dependencies": list(dependencies)}


class RecoveryCycleTests(unittest.IsolatedAsyncioTestCase):
    asyncSetUp = test_controls.ControlTests.asyncSetUp
    service = test_controls.ControlTests.service
    planning = test_controls.ControlTests.planning
    executing = test_controls.ControlTests.executing
    answer = test_controls.ControlTests.answer

    async def invoke(self, *, resume=False, approve=False, gate=None):
        self.store = Store(self.settings.state_dir)
        async with ServiceClients(self.settings, transport=httpx2.MockTransport(self.service)) as clients:
            runner = Orchestrator(self.settings, self.store, clients, approve_tools=approve,
                                  approval_required=lambda tool, args: not approve,
                                  planner_model=FunctionModel(self.planning),
                                  executor_model=FunctionModel(self.executing), before_prediction=gate)
            return await (runner.resume("t") if resume else runner.run("t", "Verify release", "sequential"))

    async def resume(self, **kwargs):
        try:
            return await self.invoke(resume=True, **kwargs)
        except ProcessLost:
            return self.store.read_task("t")

    def pause_on_actions(self):
        """Queue a fresh pause at each action while `pause_on_action` is set."""
        original, pauses = self.service, []

        async def service(request):
            if request.url.path == "/command/execute" and self.pause_on_action:
                self.pause_on_action = False
                pauses.append(1)
                self.store.queue_control("t", f"pause-{len(pauses)}", "pause")
            return await original(request)
        self.service = service

    def crash_assessments(self, count, before_crash=lambda: None):
        """Lose the process at the first `count` completion assessments."""
        original, crashes = self.planning, []

        async def planning(messages, info):
            if any(t.name == "assess" for t in info.output_tools) and len(crashes) < count:
                crashes.append(1)
                before_crash()
                raise ProcessLost()
            return await original(messages, info)
        self.planning = planning
        return crashes

    async def test_crash_after_approval_cycles_does_not_report_a_target_change(self):
        # Each approved action changes the target. The target recorded while
        # waiting for approval must not be compared after the runner acted itself.
        self.plans = [{"steps": [step("a"), step("b", ["a"]), step("c", ["b"])]}]
        original = self.service

        async def service(request):
            response = await original(request)
            if request.url.path == "/command/execute":
                self.cwd = f"/work/{len(self.actions)}"
            return response
        self.service = service
        crashes = self.crash_assessments(2)
        state = await self.invoke()
        for cycle in range(3):
            self.assertEqual(state["status"], "awaiting_input", state["final"])
            self.answer(state, {"decision": "approve"})
            state = await self.resume()
        while state["status"] == "interrupted":
            state = await self.resume()
        self.assertEqual(len(crashes), 2)
        self.assertEqual(state["status"], "succeeded", state["checkpoint"]["recovery"])
        self.assertIsNone(state["checkpoint"]["recovery"])
        self.assertFalse(state["checkpoint"]["require_reapproval"])
        self.assertEqual(len(self.actions), 3)

    async def test_pause_left_by_a_dead_runner_never_blocks_resume(self):
        # The user pauses while the runner is working; the runner dies before
        # applying it. Twice. Resume must supersede it rather than refuse forever.
        crashes = self.crash_assessments(
            2, lambda: self.store.queue_control("t", f"pause-{len(crashes)}", "pause"))
        with self.assertRaises(ProcessLost):
            await self.invoke(approve=True)
        for cycle in range(2):
            state = self.store.read_task("t")
            self.assertEqual(state["status"], "interrupted")
            self.assertEqual([r["status"] for r in state["requests"] if r["kind"] == "pause"][-1], "pending")
            # Pausing an interrupted task is refused without queuing a second pause.
            with self.assertRaisesRegex(StoreError, "recovery_required"):
                await control_task(self.store, "t", "pause")
            state = await self.resume(approve=True)
        self.assertEqual(state["status"], "succeeded", state["final"])
        self.assertEqual({r["status"] for r in state["requests"] if r["kind"] == "pause"}, {"superseded"})
        self.assertEqual(len(crashes), 2)
        self.assertEqual(len(self.actions), 1)

    async def test_pause_on_interrupted_task_is_refused_without_wedging_it(self):
        self.crash_assessments(1)
        with self.assertRaises(ProcessLost):
            await self.invoke(approve=True)
        for attempt in range(2):
            with self.assertRaisesRegex(StoreError, "recovery_required"):
                await control_task(self.store, "t", "pause")
        self.assertFalse([r for r in self.store.read_task("t")["requests"] if r["kind"] == "pause"])
        final = await self.invoke(resume=True, approve=True)
        self.assertEqual(final["status"], "succeeded", final["final"])

    async def test_replanning_after_clean_pauses_needs_no_recovery(self):
        async def gate(step_id):
            await asyncio.sleep(0.3)  # Let the pause poll cancel before the next prediction.
        self.plans = [{"steps": [step("a")]}, {"steps": [step("b", description="Different approach")]},
                      {"steps": [step("c", description="Third approach")]}]
        self.pause_on_actions()
        self.pause_on_action = True
        state = await self.invoke(approve=True, gate=gate)
        for cycle, dropped in enumerate(["a", "b"]):
            self.assertEqual(state["status"], "paused")
            interrupted = next(s for s in state["steps"] if s["step_id"] == dropped)
            self.assertEqual((interrupted["status"], interrupted["uncertain_call_id"]), ("interrupted", None))
            self.store.queue_control("t", f"replan-{cycle}", "replan", {"message": "Use a different approach"})
            self.pause_on_action = cycle == 0
            state = await self.invoke(resume=True, approve=True, gate=gate)
        self.assertEqual(state["status"], "succeeded", state["checkpoint"]["recovery"])
        self.assertTrue(state["checkpoint"]["approve_tools"])
        self.assertEqual([s["id"] for s in state["plan"]["steps"]], ["c"])
        self.assertEqual(len(self.actions), 3)

    async def test_uncertain_step_dropped_by_replan_still_requires_recovery(self):
        # The clean-interruption exemption must not cover a possible side effect.
        async def gate(step_id):
            await asyncio.sleep(0.3)
        self.plans = [{"steps": [step("a")]}, {"steps": [step("b", description="Different approach")]}]
        self.pause_on_action = True
        paused = await self.invoke(approve=True, gate=gate)
        store = self.store
        with store.runner("t", resume_revision=paused["revision"], recover=True) as token:
            result = replace(store.latest_result("t", "a"), uncertain_call_id="action", model_requests=0)
            store.save_progress("t", token, expected_revision=store.read_task("t")["revision"],
                                status="paused", reason="test_uncertain", results=[result])
        self.store.queue_control("t", "replan", "replan", {"message": "Use a different approach"})
        state = await self.invoke(resume=True, approve=True, gate=gate)
        self.assertEqual(state["status"], "awaiting_input")
        self.assertEqual(state["checkpoint"]["recovery"]["steps"], ["a"])

    async def test_resume_needs_only_the_latest_history_of_each_step(self):
        self.question = "Which release?"
        state = await self.invoke(approve=True)
        self.answer(state, {"answer": "release A"})
        self.pause_on_action = True
        state = await self.invoke(resume=True, approve=True)
        self.assertEqual(state["status"], "paused")
        rows = sqlite3.connect(self.settings.state_dir / "tasks.sqlite3").execute(
            "SELECT result FROM steps WHERE task_id='t' AND id='a' ORDER BY revision").fetchall()
        histories = [json.loads(row[0])["history"]["path"] for row in rows]
        self.assertGreater(len(set(histories)), 1)
        for older in set(histories[:-1]) - {histories[-1]}:
            Path(older).unlink()
        self.assertEqual(self.store.read_task("t")["missing_artifacts"], [])
        final = await self.invoke(resume=True, approve=True)
        self.assertEqual(final["status"], "succeeded", final["final"])

    async def test_stop_is_not_blocked_by_evidence_lost_after_commit(self):
        png = self.root / "shot.png"
        png.write_bytes(b"\x89PNG\r\n\x1a\n")
        result = ExecutionResult("a", "terminal_use", "failed", None, "tool_timeout", [], RunUsage(), 1,
                                 [Observation("o1", "computer", "c1", {}, [str(png)])], operation_ids=["op-1"])
        with self.store.runner("t", new_task=("q", "sequential")) as token:
            self.store.save_progress("t", token, expected_revision=self.store.read_task("t")["revision"],
                                     status="paused", reason="test", results=[result])
        png.unlink()

        class Clients:
            def __init__(self, *args, **kwargs):
                pass

            async def __aenter__(self):
                return self

            async def __aexit__(self, *args):
                return False

        async def settle(clients, results):  # The service confirms the operation finished.
            return [replace(r, operation_ids=[], model_requests=0) for r in results]

        with patch.object(orchestrator, "ServiceClients", Clients), \
                patch.object(orchestrator, "_settle_operations", settle):
            applied = await control_task(Store(self.settings.state_dir), "t", "stop", settings=object())
        self.assertEqual((applied["status"], applied["task_status"]), ("applied", "stopped"))
        state = self.store.read_task("t")
        self.assertEqual(state["missing_artifacts"], [str(png)])
        self.assertEqual(state["steps"][0]["operation_ids"], [])


class BrowserStopTests(unittest.IsolatedAsyncioTestCase):
    asyncSetUp = test_controls.ControlTests.asyncSetUp
    planning = test_controls.ControlTests.planning

    async def service(self, request):
        self.paths.append(request.url.path)
        if self.pause_next and request.url.path.startswith("/navigation"):
            self.pause_next = False
            self.store.queue_control("t", "pause-1", "pause")
        if request.url.path == "/session/initiate":
            return httpx2.Response(200, json={"session_id": "sess"})
        return httpx2.Response(200, json={"success": True, "result": {"url": "https://e.com", "title": "E"}})

    async def executing(self, messages, info):
        observed = [p.content for m in messages for p in m.parts if isinstance(p, ToolReturnPart)
                    and isinstance(p.content, dict) and "observation_id" in p.content]
        if observed:
            return ModelResponse(parts=[ToolCallPart("terminate", {"status": "completed", "conclusion": "ok",
                                                                   "evidence": [observed[-1]["observation_id"]]})])
        return ModelResponse(parts=[ToolCallPart("browser", {"command": "navigate", "url": "https://e.com"}, "nav")])

    async def invoke(self, *, resume=False):
        self.store = Store(self.settings.state_dir)
        async with ServiceClients(self.settings, transport=httpx2.MockTransport(self.service)) as clients:
            runner = Orchestrator(self.settings, self.store, clients, approve_tools=True,
                                  approval_required=lambda tool, args: False,
                                  planner_model=FunctionModel(self.planning),
                                  executor_model=FunctionModel(self.executing))
            return await (runner.resume("t") if resume else runner.run("t", "Open page", "sequential"))

    async def test_stop_applied_by_resume_releases_the_browser_session(self):
        self.paths, self.pause_next = [], True
        self.plans = [{"steps": [{"id": "a", "description": "open", "profile": "browser_use", "dependencies": []}]}]
        paused = await self.invoke()
        self.assertEqual((paused["status"], paused["checkpoint"]["browser_session_id"]), ("paused", "sess"))
        # A stop queued while the runner was finishing is applied by the next resume.
        self.store.queue_control("t", "stop-1", "stop")
        before = len(self.paths)
        stopped = await self.invoke(resume=True)
        self.assertEqual(stopped["status"], "stopped")
        self.assertEqual(self.paths[before:], ["/session/cleanup"])
        self.assertEqual([e["kind"] for e in self.store.events("t", limit=1000)].count("cleanup"), 1)


if __name__ == "__main__":
    unittest.main()
