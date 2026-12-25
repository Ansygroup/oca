# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Recovery preserves evidence and budgets; uncertainty never grants a replay."""
import asyncio
from dataclasses import replace
import os
from pathlib import Path
import subprocess
import sys
import unittest
from unittest.mock import patch

import httpx2

from pydantic_ai.messages import ModelResponse, ToolCallPart, UserPromptPart

import test_controls as fixtures
from interaction_fixtures import screenshot, type_action
from noca_agent.store import Store, StoreError


class ProcessLost(BaseException):
    pass


class RecoveryTests(unittest.IsolatedAsyncioTestCase):
    asyncSetUp = fixtures.ControlTests.asyncSetUp
    service = fixtures.ControlTests.service
    planning = fixtures.ControlTests.planning
    executing = fixtures.ControlTests.executing
    invoke = fixtures.ControlTests.invoke
    answer = fixtures.ControlTests.answer

    async def test_lost_action_result_requires_context_then_fresh_approval_even_with_replan(self):
        original = self.service

        async def crash(request):
            response = await original(request)
            if request.url.path == "/command/execute":
                raise ProcessLost()
            return response

        self.service = crash
        with self.assertRaises(ProcessLost):
            await self.invoke(approve=True)
        crashed = self.store.read_task("t")
        self.assertEqual(crashed["status"], "interrupted")
        self.assertEqual(crashed["used_requests"], 2)
        self.assertEqual(crashed["checkpoint"]["in_flight"], ["a"])
        self.assertEqual(len(self.actions), 1)
        self.service = original
        self.store.queue_control("t", "replan", "replan", {"message": "Inspect existing results"})
        self.plans.append({"steps": [{"id": "verify", "description": "Inspect existing result without repeating write",
                                     "profile": "terminal_use", "dependencies": []}]})
        recovery = await self.invoke(resume=True, approve=True)
        self.assertEqual(recovery["status"], "awaiting_input")
        self.assertEqual(recovery["used_requests"], 2)
        self.assertIsNone(recovery["steps"][0]["output"])
        self.assertEqual(recovery["steps"][0]["error"], "result_not_persisted")
        request = self.answer(recovery, {"answer": "The action happened and all work settled. Verify only."})
        pending = await self.invoke(resume=True, approve=True)
        self.assertEqual(pending["status"], "awaiting_input")
        self.assertTrue(pending["checkpoint"]["require_reapproval"])
        self.assertFalse(pending["checkpoint"]["approve_tools"])
        self.assertEqual(len(self.actions), 1, "Queued replan or old blanket grant bypassed recovery")
        self.assertEqual(next(r["status"] for r in pending["requests"] if r["id"] == request), "consumed")
        self.answer(pending, {"decision": "approve"})
        final = await self.invoke(resume=True)
        self.assertEqual(final["status"], "succeeded", final["final"])
        self.assertEqual(final["used_requests"], 6)
        self.assertEqual(final["checkpoint"]["attempted"], 2)

    async def test_crash_during_assessment_preserves_completed_step_and_counts_lost_request(self):
        original = self.planning

        async def crash(messages, info):
            if any(t.name == "assess" for t in info.output_tools):
                raise ProcessLost()
            return await original(messages, info)

        self.planning = crash
        with self.assertRaises(ProcessLost):
            await self.invoke(approve=True)
        state = self.store.read_task("t")
        self.assertEqual(state["used_requests"], 4)
        self.assertEqual(state["checkpoint"]["in_flight"], [])
        self.assertEqual(state["steps"][0]["status"], "completed")
        self.planning = original
        final = await self.invoke(resume=True)
        self.assertEqual(final["status"], "succeeded", final["final"])
        self.assertEqual(final["used_requests"], 5)
        self.assertEqual(len(self.actions), 1)

    async def test_missing_historical_evidence_after_recovery_requests_clarification(self):
        original_service, original_planning = self.service, self.planning

        async def crash(request):
            response = await original_service(request)
            if request.url.path == "/command/execute":
                raise ProcessLost()
            return response

        self.service = crash
        with self.assertRaises(ProcessLost):
            await self.invoke(approve=True)
        self.service = original_service
        recovery = await self.invoke(resume=True)
        self.answer(recovery, {"answer": "The effect settled; verify it. Original invocation history is unavailable."})
        verify = {"id": "verify", "description": "Verify existing effect", "profile": "terminal_use", "dependencies": []}
        self.plans.extend([{"steps": [verify]}, {"steps": [{**verify, "reuse": True}]}])

        async def planning(messages, info):
            response = await original_planning(messages, info)
            if any(t.name == "assess" for t in info.output_tools):
                response.parts[0].args["requirements"][0].update(status="unknown", reason="Original invocation history is missing")
            return response

        self.planning = planning
        pending = await self.invoke(resume=True)
        self.answer(pending, {"decision": "approve"})
        waiting = await self.invoke(resume=True)
        self.assertEqual(waiting["status"], "awaiting_input")
        self.assertIsNone(waiting["final"])
        question = next(r["payload"]["question"] for r in waiting["requests"] if r["status"] == "pending")
        self.assertIn("Original invocation history is missing", question)
        self.assertEqual(waiting["used_requests"], 7)
        self.assertEqual(len(self.actions), 2)

    async def test_crash_during_planning_retains_charge_before_any_action(self):
        original = self.planning

        async def crash(*args):
            raise ProcessLost()

        self.planning = crash
        with self.assertRaises(ProcessLost):
            await self.invoke(approve=True)
        self.assertEqual(self.store.read_task("t")["used_requests"], 1)
        self.planning = original
        final = await self.invoke(resume=True, approve=True)
        self.assertEqual(final["status"], "succeeded", final["final"])
        self.assertEqual(final["used_requests"], 5)

    async def test_missing_history_does_not_consume_response(self):
        first = await self.invoke()
        request = self.answer(first, {"decision": "approve"})
        state = self.store.read_task("t")
        Path(state["steps"][0]["history"]["path"]).unlink()
        with self.assertRaisesRegex(StoreError, "missing_artifact"):
            await self.invoke(resume=True)
        self.assertEqual(next(r["status"] for r in self.store.read_task("t")["requests"] if r["id"] == request), "answered")
        self.assertFalse(self.actions)

    async def test_failed_request_reservation_prevents_model_and_tool_calls(self):
        with patch.object(Store, "reserve_model_request", side_effect=StoreError("storage_busy", retryable=True)):
            result = await self.invoke(approve=True)
        self.assertEqual(result["status"], "failed")
        self.assertEqual(result["used_requests"], 0)
        self.assertEqual(self.plan_calls, 0)
        self.assertFalse(self.actions)

    async def test_failed_result_write_retains_inflight_marker_and_never_replays_effect(self):
        save = Store.save_progress

        def fail_result(store, *args, **kwargs):
            if any(r.status == "completed" for r in kwargs.get("results", ())):
                raise StoreError("storage_busy", retryable=True)
            return save(store, *args, **kwargs)

        with patch.object(Store, "save_progress", fail_result):
            with self.assertRaisesRegex(StoreError, "storage_busy"):
                await self.invoke(approve=True)
        interrupted = self.store.read_task("t")
        self.assertEqual(interrupted["status"], "interrupted")
        self.assertEqual(interrupted["checkpoint"]["in_flight"], ["a"])
        self.assertEqual(interrupted["steps"], [])
        self.assertEqual(interrupted["used_requests"], 3)
        recovery = await self.invoke(resume=True)
        self.assertEqual(recovery["status"], "awaiting_input")
        self.assertEqual(recovery["used_requests"], 3)
        self.assertIsNone(recovery["steps"][0]["output"])
        self.assertEqual(len(self.actions), 1)

    async def _transient_result_write_failure(self, code, failures):
        save = Store.save_progress
        attempts = 0

        def fail_result(store, *args, **kwargs):
            nonlocal attempts
            if any(r.status == "completed" for r in kwargs.get("results", ())):
                attempts += 1
                if attempts <= failures:
                    raise StoreError(code, retryable=True)
            return save(store, *args, **kwargs)

        with patch.object(Store, "save_progress", fail_result):
            with self.assertRaisesRegex(StoreError, code):
                await self.invoke(approve=True)
        interrupted = self.store.read_task("t")
        self.assertEqual(attempts, failures + 1)
        self.assertEqual(interrupted["status"], "interrupted")
        self.assertEqual(interrupted["checkpoint"]["in_flight"], [])
        self.assertEqual(interrupted["used_requests"], 3)
        history = self.store.step_history("t", "a")
        self.assertEqual(len(history), 1)
        self.assertEqual(history[0].status, "completed")
        self.assertTrue(history[0].observations)
        final = await self.invoke(resume=True)
        self.assertEqual(final["status"], "succeeded", final["final"])
        self.assertEqual(final["used_requests"], 4)
        self.assertEqual(len(self.actions), 1)

    async def test_transient_storage_failure_preserves_completed_result(self):
        await self._transient_result_write_failure("storage_busy", 1)

    async def test_exhausted_revision_retries_preserve_completed_result(self):
        await self._transient_result_write_failure("stale_revision", 3)

    async def test_failed_batch_save_merges_completed_and_cancelling_sibling_results(self):
        from pydantic_ai.models.function import FunctionModel
        from noca_agent.clients import ServiceClients
        from noca_agent.orchestrator import Orchestrator, execute_step
        self.plans[0]["steps"].append({"id": "b", "description": "Inspect browser",
                                      "profile": "browser_use", "dependencies": []})
        ready = asyncio.Event()
        save = Store.save_progress
        batches = []

        async def executing(messages, info):
            if "browser" in {t.name for t in info.function_tools}:
                return ModelResponse(parts=[ToolCallPart("terminate", {
                    "status": "completed", "conclusion": "Inspected", "evidence": []})])
            return await self.executing(messages, info)

        async def delayed_result(**kwargs):
            result = await execute_step(**kwargs)
            if kwargs["step_id"] == "b":
                ready.set()
                try:
                    await asyncio.Future()
                except asyncio.CancelledError:
                    return result
            await asyncio.wait_for(ready.wait(), 5)
            return result

        def fail_once(store, *args, **kwargs):
            if kwargs.get("reason") == "steps_settled":
                batches.append(sorted(r.step_id for r in kwargs["results"]))
                if len(batches) == 1:
                    raise StoreError("storage_busy", retryable=True)
            return save(store, *args, **kwargs)

        async with ServiceClients(self.settings, transport=httpx2.MockTransport(self.service)) as clients:
            runner = Orchestrator(self.settings, self.store, clients, approval_required=lambda *args: False,
                                  approve_tools=True, planner_model=FunctionModel(self.planning),
                                  executor_model=FunctionModel(executing))
            with patch("noca_agent.orchestrator.execute_step", delayed_result), patch.object(Store, "save_progress", fail_once):
                with self.assertRaisesRegex(StoreError, "storage_busy"):
                    await runner.run("t", "Verify release", "parallel")
        self.assertEqual(batches, [["a"], ["a", "b"]])
        state = self.store.read_task("t")
        self.assertEqual(state["checkpoint"]["in_flight"], [])
        self.assertEqual(state["used_requests"], 4)
        for step in ("a", "b"):
            history = self.store.step_history("t", step)
            self.assertEqual(len(history), 1)
            self.assertEqual(history[0].status, "completed")
        self.assertEqual(len(self.actions), 1)

    async def test_crashed_request_exhausts_saved_budget_despite_larger_restart_limit(self):
        self.settings.limits.max_model_requests = 1

        async def crash(*args):
            raise ProcessLost()

        self.planning = crash
        with self.assertRaises(ProcessLost):
            await self.invoke(approve=True)
        self.settings.limits.max_model_requests = 100
        final = await self.invoke(resume=True, approve=True)
        self.assertEqual(final["status"], "failed")
        self.assertEqual(final["final"]["conclusion"], "model_request_budget_exhausted")
        self.assertEqual(final["used_requests"], 1)
        self.assertEqual(final["checkpoint"]["request_limit"], 1)
        self.assertFalse(self.actions)

    async def test_unavailable_target_preserves_recovery_answer_until_validated(self):
        original = self.service

        async def crash(request):
            response = await original(request)
            if request.url.path == "/command/execute":
                raise ProcessLost()
            return response

        self.service = crash
        with self.assertRaises(ProcessLost):
            await self.invoke(approve=True)
        self.service = original
        recovery = await self.invoke(resume=True)
        request_id = self.answer(recovery, {"answer": "The write settled. Verify without repeating it."})
        self.unavailable = True
        with self.assertRaisesRegex(StoreError, "target_revalidation_failed"):
            await self.invoke(resume=True)
        waiting = self.store.read_task("t")
        self.assertEqual(next(r["status"] for r in waiting["requests"] if r["id"] == request_id), "answered")
        self.assertEqual(waiting["used_requests"], 2)
        self.assertEqual(len(self.actions), 1)
        self.unavailable = False
        self.plans.append({"steps": [{"id": "verify", "description": "Verify existing effect", "profile": "terminal_use", "dependencies": []}]})
        pending = await self.invoke(resume=True)
        self.assertEqual(pending["status"], "awaiting_input")
        self.assertEqual(next(r["status"] for r in pending["requests"] if r["id"] == request_id), "consumed")
        self.assertEqual(sum(r["request_id"] == request_id for r in pending["checkpoint"]["responses"]), 1)
        self.assertEqual(len(self.actions), 1)

    async def test_second_crash_requires_new_recovery_and_cannot_reuse_consumed_approval(self):
        original = self.service

        async def crash(request):
            response = await original(request)
            if request.url.path == "/command/execute":
                raise ProcessLost()
            return response

        self.service = crash
        with self.assertRaises(ProcessLost):
            await self.invoke(approve=True)
        self.service = original
        self.plans.extend([{"steps": [{"id": step, "description": "Inspect existing effect " + step,
                                        "profile": "terminal_use", "dependencies": []}]}
                           for step in ("verify", "verify-again")])
        recovery = await self.invoke(resume=True)
        self.answer(recovery, {"answer": "Original write settled; verify only."})
        pending = await self.invoke(resume=True)
        approval = self.answer(pending, {"decision": "approve"})
        self.service = crash
        with self.assertRaises(ProcessLost):
            await self.invoke(resume=True)
        self.assertEqual(len(self.actions), 2)
        self.service = original
        recovery = await self.invoke(resume=True, approve=True)
        self.assertEqual(recovery["status"], "awaiting_input")
        self.assertEqual(recovery["checkpoint"]["recovery"]["steps"], ["verify"])
        self.assertEqual(recovery["checkpoint"]["reviewed_interruptions"], ["a"])
        self.assertEqual(next(r["status"] for r in recovery["requests"] if r["id"] == approval), "superseded")
        self.assertEqual(recovery["used_requests"], 4)
        self.answer(recovery, {"answer": "The verification settled too; obtain a fresh observation."})
        pending = await self.invoke(resume=True, approve=True)
        self.assertEqual(pending["status"], "awaiting_input")
        self.assertEqual(len(self.actions), 2)
        self.answer(pending, {"decision": "approve"})
        final = await self.invoke(resume=True)
        self.assertEqual(final["status"], "succeeded")
        self.assertEqual(final["used_requests"], 8)
        self.assertEqual(final["checkpoint"]["attempted"], 3)
        self.assertEqual(len(self.actions), 3)

    async def test_sigkill_after_effect_before_result_commit_does_not_replay(self):
        marker, effect = self.root / "entered", self.root / "effect"
        script = r"""
import asyncio, os, sys
from pathlib import Path
import httpx2
from pydantic_ai.models.function import FunctionModel
from pydantic_ai.messages import ModelResponse, ToolCallPart, UserPromptPart
from noca_agent.clients import ServiceClients
from noca_agent.config import load_settings
from noca_agent.orchestrator import Orchestrator
from noca_agent.store import Store
async def main():
    config, state, marker, effect = map(Path, sys.argv[1:])
    settings = load_settings(config, state_dir=state, environ={})
    async def service(request):
        with effect.open('a') as output:
            output.write('once\n'); output.flush(); os.fsync(output.fileno())
        marker.touch()
        await asyncio.sleep(600)
    planner = FunctionModel(lambda messages, info: ModelResponse(parts=[ToolCallPart('propose_plan',
        {'steps': [{'id': 'a', 'description': 'Append once and verify', 'profile': 'terminal_use', 'dependencies': []}]})]))
    executor = FunctionModel(lambda messages, info: ModelResponse(parts=[ToolCallPart('terminal',
        {'command': 'run', 'shell_command': 'append once'}, 'write')]))
    async with ServiceClients(settings, transport=httpx2.MockTransport(service)) as clients:
        runner = Orchestrator(settings, Store(state, create=True), clients,
            approval_required=lambda *args: False, approve_tools=True, planner_model=planner, executor_model=executor)
        await runner.run('t', 'Append exactly once', 'sequential')
asyncio.run(main())
"""
        env = dict(os.environ)
        if not env.get("NOCA_TEST_INSTALLED"):
            env["PYTHONPATH"] = str(Path(__file__).resolve().parents[1] / "src")
        child = subprocess.Popen([sys.executable, "-B", "-c", script, str(self.root / "agent.toml"),
                                  str(self.settings.state_dir), str(marker), str(effect)],
                                 env=env, stdout=subprocess.DEVNULL, stderr=subprocess.PIPE)
        try:
            async with asyncio.timeout(15):
                while not marker.exists() and child.poll() is None:
                    await asyncio.sleep(.02)
            self.assertTrue(marker.exists(), child.stderr.read().decode() if child.poll() is not None else "worker did not execute")
            child.kill()
            await asyncio.to_thread(child.wait, timeout=10)
        finally:
            if child.poll() is None:
                child.kill()
                child.wait(timeout=10)
            child.stderr.close()
        self.assertEqual(effect.read_text(), "once\n")
        before = self.store.read_task("t")
        self.assertEqual(before["used_requests"], 2)
        self.assertEqual(before["steps"], [])
        pending = await self.invoke(resume=True, approve=True)
        self.assertEqual(pending["status"], "awaiting_input")
        self.assertEqual(pending["checkpoint"]["recovery"]["steps"], ["a"])
        self.assertEqual(effect.read_text(), "once\n")
        self.assertEqual(pending["used_requests"], before["used_requests"])
        self.assertFalse(self.actions)

    async def test_lost_browser_session_supersedes_approval_without_opening_new_session(self):
        first = await self.invoke()
        request = self.answer(first, {"decision": "approve"})
        with self.store.runner("t") as token:
            state = self.store.read_task("t")
            state["plan"]["steps"][0]["profile"] = "browser_use"
            state["checkpoint"]["browser_session_id"] = "lost-session"
            self.store.save_progress("t", token, expected_revision=state["revision"], status="paused",
                reason="session_was_open", plan=state["plan"], checkpoint=state["checkpoint"])
        calls = []

        async def missing(request):
            calls.append(request.url.path)
            return httpx2.Response(404)

        self.service = missing
        recovery = await self.invoke(resume=True)
        self.assertEqual(recovery["status"], "awaiting_input")
        self.assertEqual(recovery["checkpoint"]["recovery"]["reason"], "browser_session_lost")
        self.assertIsNone(recovery["checkpoint"]["browser_session_id"])
        self.assertEqual(next(r["status"] for r in recovery["requests"] if r["id"] == request), "superseded")
        self.assertNotIn("/session/initiate", calls)

    async def test_unknown_operation_blocks_recovery_and_preserves_reference(self):
        first = await self.invoke()
        self.answer(first, {"decision": "approve"})
        with self.store.runner("t") as token:
            state = self.store.read_task("t")
            result = replace(self.store.step_history("t", "a")[-1], operation_ids=["still-running"])
            self.store.save_progress("t", token, expected_revision=state["revision"], status="interrupted",
                                     reason="operation_lost", results=[result], account_requests=False)
        for status in ("running", "cancelled", "timeout"):
            commands = []

            async def running(request):
                commands.append(request.url.path)
                return httpx2.Response(200, json={"status": status, "success": True})

            self.service = running
            with self.subTest(status=status), self.assertRaisesRegex(StoreError, "operation_not_settled"):
                await self.invoke(resume=True)
            state = self.store.read_task("t")
            self.assertEqual(state["status"], "interrupted")
            self.assertEqual(state["steps"][0]["operation_ids"], ["still-running"])
            self.assertFalse(self.actions)
            self.assertEqual(len(commands), 3 if status == "running" else 1)

    async def test_changed_target_after_pause_requires_context_without_replaying(self):
        self.pause_on_action = True
        paused = await self.invoke(approve=True)
        self.assertEqual(paused["status"], "paused")
        self.cwd = "/changed"
        recovery = await self.invoke(resume=True, approve=True)
        self.assertEqual(recovery["status"], "awaiting_input")
        self.assertEqual(recovery["checkpoint"]["recovery"]["reason"], "target_changed")
        self.assertEqual(len(self.actions), 1)

    async def test_replan_then_crash_preserves_generation_completed_work_and_budget(self):
        original_planning, original_executing, original_service = self.planning, self.executing, self.service
        a = self.plans[0]["steps"][0]
        b = {"id": "b", "description": "Write new result", "profile": "terminal_use", "dependencies": ["a"]}
        self.plans.extend([
            {"steps": [{**a, "reuse": True}, b]},
            {"steps": [{**a, "reuse": True}, {**b, "id": "verify-b", "description": "Verify existing B without writing"}]},
        ])
        assessed = False

        async def planning(messages, info):
            nonlocal assessed
            response = await original_planning(messages, info)
            if any(t.name == "assess" for t in info.output_tools) and not assessed:
                assessed = True
                response.parts[0].args["requirements"][0]["status"] = "unmet"
            return response

        async def executing(messages, info):
            response = await original_executing(messages, info)
            if response.parts[0].tool_name == "terminal":
                prompt = next(p.content for m in messages for p in m.parts if isinstance(p, UserPromptPart))
                response.parts[0].args["shell_command"] = prompt.rsplit("\nStep ", 1)[1].split(":", 1)[0]
            return response

        async def service(request):
            response = await original_service(request)
            if request.url.path == "/command/execute" and self.actions[-1] == "b":
                raise ProcessLost()
            return response

        self.planning, self.executing, self.service = planning, executing, service
        with self.assertRaises(ProcessLost):
            await self.invoke(approve=True)
        crashed = self.store.read_task("t")
        generation = crashed["checkpoint"]["plan_generation"]
        self.assertEqual(crashed["used_requests"], 6)
        self.assertEqual(crashed["steps"][0]["status"], "completed")
        self.assertEqual(crashed["checkpoint"]["in_flight"], ["b"])
        self.service = original_service
        recovery = await self.invoke(resume=True)
        self.assertEqual(recovery["checkpoint"]["plan_generation"], generation)
        self.assertEqual(recovery["checkpoint"]["recovery"]["steps"], ["b"])
        self.answer(recovery, {"answer": "B happened and settled. Verify it without another write."})
        pending = await self.invoke(resume=True)
        self.assertEqual(self.actions, ["a", "b"])
        self.answer(pending, {"decision": "approve"})
        final = await self.invoke(resume=True)
        self.assertEqual(final["status"], "succeeded", final["final"])
        self.assertEqual(self.actions, ["a", "b", "verify-b"])
        self.assertEqual(final["used_requests"], 10)
        self.assertEqual(final["checkpoint"]["attempted"], 3)

    async def test_parallel_crash_retains_completed_sibling(self):
        from pydantic_ai.models.function import FunctionModel
        from noca_agent.clients import ServiceClients
        from noca_agent.orchestrator import Orchestrator
        self.plans[0]["steps"].append({"id": "b", "description": "Open page", "profile": "browser_use", "dependencies": []})
        original_service, original_executing = self.service, self.executing

        async def service(request):
            if request.url.path == "/session/initiate":
                return httpx2.Response(200, json={"session_id": "session"})
            if request.url.path == "/navigation/go_to_url":
                async with asyncio.timeout(5):
                    while not any(s["step_id"] == "a" and s["status"] == "completed" for s in self.store.read_task("t")["steps"]):
                        await asyncio.sleep(.01)
                raise ProcessLost()
            return await original_service(request)

        async def executing(messages, info):
            if "browser" in {t.name for t in info.function_tools}:
                return ModelResponse(parts=[ToolCallPart("browser", {"command": "navigate", "url": "https://example.com"}, "navigate")])
            return await original_executing(messages, info)

        async with ServiceClients(self.settings, transport=httpx2.MockTransport(service)) as clients:
            runner = Orchestrator(self.settings, self.store, clients, approval_required=lambda *args: False,
                                  approve_tools=True, planner_model=FunctionModel(self.planning), executor_model=FunctionModel(executing))
            with self.assertRaises(ProcessLost):
                await runner.run("t", "Verify release", "parallel")
        recovery = await self.invoke(resume=True)
        self.assertEqual(len(self.store.step_history("t", "a")), 1)
        self.assertEqual(recovery["mode"], "parallel")
        self.assertEqual(recovery["checkpoint"]["recovery"]["steps"], ["b"])
        self.assertEqual(next(s["status"] for s in recovery["steps"] if s["step_id"] == "a"), "completed")
        self.assertEqual(len(self.actions), 1)

    async def test_replan_then_graceful_pause_resumes_without_repeating_either_step(self):
        original_planning, original_service = self.planning, self.service
        first = self.plans[0]["steps"][0]
        self.plans.append({"steps": [{**first, "reuse": True}, {
            "id": "b", "description": "Verify missing outcome", "profile": "terminal_use", "dependencies": ["a"]}]})
        assessed = False

        async def planning(messages, info):
            nonlocal assessed
            response = await original_planning(messages, info)
            if any(t.name == "assess" for t in info.output_tools) and not assessed:
                assessed = True
                response.parts[0].args["requirements"][0]["status"] = "unmet"
            return response

        async def service(request):
            response = await original_service(request)
            if request.url.path == "/command/execute" and len(self.actions) == 2:
                self.store.queue_control("t", "pause", "pause")
            return response

        self.planning, self.service = planning, service
        paused = await self.invoke(approve=True)
        self.assertEqual(paused["status"], "paused")
        # Pause can win before or after B's final model response. Either safe
        # boundary must resume to the same exact total without repeating work.
        self.assertIn(paused["used_requests"], (6, 7))
        generation = paused["checkpoint"]["plan_generation"]
        self.service = original_service
        final = await self.invoke(resume=True, approve=True)
        self.assertEqual(final["status"], "succeeded")
        self.assertEqual(final["checkpoint"]["plan_generation"], generation)
        self.assertEqual(final["used_requests"], 8)
        self.assertEqual(final["checkpoint"]["attempted"], 2)
        self.assertEqual(len(self.actions), 2)

    async def test_lost_computer_action_fetches_fresh_screen_without_retyping(self):
        self.plans[0]["steps"][0]["profile"] = "computer_use"
        paths = []

        async def service(request):
            paths.append(request.url.path)
            if request.url.path != "/screenshot/":
                raise ProcessLost()
            return httpx2.Response(200, json=screenshot())

        async def executing(messages, info):
            return ModelResponse(parts=[ToolCallPart("computer_action", type_action("once"), "type")])

        self.service, self.executing = service, executing
        with self.assertRaises(ProcessLost):
            await self.invoke(approve=True)
        actions_before = [p for p in paths if p != "/screenshot/"]
        self.assertEqual(len(actions_before), 1)
        paths.clear()
        recovery = await self.invoke(resume=True)
        self.assertEqual(recovery["status"], "awaiting_input")
        self.assertEqual(paths, ["/screenshot/"])
        self.assertTrue(recovery["checkpoint"]["target"]["computer_use"])
        self.assertIsNone(recovery["steps"][0]["output"])

    async def _recovery_answer_with_target_drift(self, *, replan=False):
        original = self.service

        async def crash(request):
            response = await original(request)
            if request.url.path == "/command/execute":
                raise ProcessLost()
            return response

        self.service = crash
        with self.assertRaises(ProcessLost):
            await self.invoke(approve=True)
        self.service = original
        waiting = await self.invoke(resume=True)
        old = self.answer(waiting, {"answer": "The original action did not happen."})
        before_calls = self.plan_calls
        before_usage = waiting["used_requests"]
        self.plans.append({"steps": [{"id": "verify", "description": "Inspect the current result without repeating the write",
                                     "profile": "terminal_use", "dependencies": []}]})
        if replan:
            self.store.queue_control("t", "new-plan", "replan", {"message": "Verify existing effects"})
        self.cwd = "/changed-after-answer"
        renewed = await self.invoke(resume=True)
        self.assertEqual(renewed["status"], "awaiting_input")
        self.assertEqual(renewed["checkpoint"]["recovery"]["reason"], "target_changed")
        self.assertEqual(renewed["checkpoint"]["recovery"]["steps"], ["a"])
        self.assertNotIn("a", renewed["checkpoint"]["reviewed_interruptions"])
        self.assertEqual(next(r["status"] for r in renewed["requests"] if r["id"] == old), "superseded")
        self.assertFalse(any(r["request_id"] == old for r in renewed["checkpoint"]["responses"]))
        self.assertEqual(self.plan_calls, before_calls)
        self.assertEqual(renewed["used_requests"], before_usage)
        self.assertEqual(len(self.actions), 1)
        self.assertFalse(renewed["checkpoint"]["approve_tools"])
        if replan:
            self.assertEqual(next(r["status"] for r in renewed["requests"] if r["id"] == "new-plan"), "pending")
        new = self.answer(renewed, {"answer": "The target changed; the action has now settled. Verify only."})
        approval = await self.invoke(resume=True)
        self.assertEqual(approval["status"], "awaiting_input")
        self.assertEqual(next(r["status"] for r in approval["requests"] if r["id"] == new), "consumed")
        self.assertEqual(len(self.actions), 1)
        self.answer(approval, {"decision": "approve"})
        final = await self.invoke(resume=True)
        self.assertEqual(final["status"], "succeeded", final["final"])

    async def test_target_drift_invalidates_recovery_answer_before_consumption(self):
        await self._recovery_answer_with_target_drift()

    async def test_queued_replan_cannot_bypass_recovery_answer_target_drift(self):
        await self._recovery_answer_with_target_drift(replan=True)
