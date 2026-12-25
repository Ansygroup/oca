# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Cross-boundary regression scenarios using the real executor, SDK and SQLite store."""

import asyncio
from dataclasses import asdict
import os
import subprocess
import sys
import json
from pathlib import Path
import tempfile
import unittest

import httpx2
from pydantic_ai.messages import ModelResponse, TextPart, ToolCallPart, ToolReturnPart
from pydantic_ai.models.function import FunctionModel

from noca_agent.clients import ServiceClients
from noca_agent.config import load_settings
from noca_agent.executor import execute_step
from noca_agent.store import Store, StoreError
from test_config import VALID
from interaction_fixtures import screenshot
from test_executor import PNG


def finish(messages):
    evidence = [
        p.content["observation_id"]
        for m in messages
        for p in m.parts
        if isinstance(p, ToolReturnPart)
        and isinstance(p.content, dict)
        and "observation_id" in p.content
    ]
    return ModelResponse(
        parts=[
            ToolCallPart(
                "terminate",
                {
                    "status": "completed",
                    "conclusion": "verified",
                    "evidence": evidence,
                },
                "finish",
            )
        ]
    )


class ExecutionPersistenceTests(unittest.IsolatedAsyncioTestCase):
    async def asyncSetUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        config = self.root / "agent.toml"
        config.write_text(VALID)
        self.settings = load_settings(config, environ={})
        self.store = Store(self.root / "state", create=True)
        self.requests = []

    def clients(self, session=None):
        def service(request):
            self.requests.append(request)
            if request.url.path == "/session/initiate":
                return httpx2.Response(200, json={"session_id": "browser-session"})
            if request.url.path.startswith("/screenshot/"):
                return httpx2.Response(200, json=screenshot())
            return httpx2.Response(
                200, json={"success": True, "return_code": 0, "output": "verified"}
            )

        clients = ServiceClients(
            self.settings, transport=httpx2.MockTransport(service), browser_session_id=session
        )
        self.addAsyncCleanup(clients.aclose)
        return clients

    async def execute(self, task, profile, model, clients, **kwargs):
        return await execute_step(
            step_id=task,
            instructions="Verify the requested result",
            profile=profile,
            settings=self.settings,
            clients=clients,
            workspace=self.root / task,
            approval_required=kwargs.pop("approval_required", lambda tool, args: False),
            model=FunctionModel(model),
            **kwargs,
        )

    def save(self, task, token, result, status="paused", **kwargs):
        self.store.save_progress(
            task,
            token,
            expected_revision=self.store.read_task(task)["revision"],
            status=status,
            reason="integration test",
            results=[result],
            **kwargs,
        )

    async def test_all_profiles_checkpoint_human_input_and_resume_without_replay(self):
        for profile, tool, args in (
            ("computer_use", "computer", {"action": "screenshot"}),
            ("browser_use", "browser", {"command": "navigate", "url": "https://example.com"}),
            ("terminal_use", "terminal", {"command": "run", "shell_command": "echo verified"}),
        ):
            for question_first in (True, False):
                with self.subTest(profile=profile, question_first=question_first):
                    task = profile + str(question_first)
                    self.store.create_task(task, "verify", "sequential")
                    calls = 0

                    def model(messages, info):
                        nonlocal calls
                        calls += 1
                        if calls == 1:
                            return ModelResponse(parts=[ToolCallPart(tool, args, "observe")])
                        question = ToolCallPart(
                            "ask_user", {"question": "Which release?"}, "question"
                        )
                        sibling = ToolCallPart(tool, args, "must-not-run")
                        return ModelResponse(
                            parts=[question, sibling] if question_first else [sibling, question]
                        )

                    with self.store.runner(task) as token:
                        first = await self.execute(task, profile, model, self.clients())
                        self.assertEqual(first.status, "awaiting_input")
                        self.assertEqual([o.call_id for o in first.observations], ["observe"])
                        request = first.human_request
                        self.store.request_input(task, token, request.request_id, asdict(request))
                        self.save(task, token, first, "awaiting_input")
                    self.store = Store(self.store.root)
                    saved = self.store.step_history(task, task)[0]
                    self.assertEqual(saved.human_request, request)
                    with self.assertRaisesRegex(StoreError, "unanswered_input"):
                        with self.store.runner(task):
                            self.fail("Unanswered input must block resume")
                    self.store.respond(task, request.request_id, {"answer": "A"})
                    answer = self.store.read_task(task)["requests"][0]["response"]["answer"]
                    before = len(self.requests)

                    def resumed_model(messages, info):
                        self.assertIn("User response: A", str(messages))
                        return finish(messages)

                    with self.store.runner(task) as token:
                        resumed = await self.execute(
                            task,
                            profile,
                            resumed_model,
                            self.clients(saved.browser_session_id),
                            history=saved.history,
                            task_context="User response: " + answer,
                            observations=saved.observations,
                            operation_ids=saved.operation_ids,
                        )
                        self.assertEqual(resumed.status, "completed", resumed.error)
                        self.save(task, token, resumed, consumed_responses=[request.request_id])
                    self.assertEqual(len(self.requests), before)
                    self.assertEqual(self.store.read_task(task)["used_requests"], 3)
                    self.assertEqual(resumed.output.evidence, [saved.observations[0].id])
                    self.assertEqual(
                        self.store.read_task(task)["requests"][0]["status"], "consumed"
                    )

    async def test_approval_survives_process_boundary_and_preserves_denial(self):
        # The child only uses serialized state and installed application APIs.
        # It simulates the later caller's wiring, not a completed control CLI.
        code = """
import asyncio, json, sys
from pathlib import Path
import httpx2
from pydantic_ai.messages import ModelResponse, ToolCallPart, ToolReturnPart
from pydantic_ai.models.function import FunctionModel
from noca_agent.config import load_settings
from noca_agent.clients import ServiceClients
from noca_agent.executor import execute_step
from noca_agent.store import Store

async def main():
    root, task, decision = Path(sys.argv[1]), sys.argv[2], sys.argv[3]
    store = Store(root / "state")
    saved = store.step_history(task, task)[0]
    request = saved.human_request
    assert store.read_task(task)["requests"][0]["payload"]["approvals"] == request.approvals
    store.respond(task, request.request_id, {"decision": decision})
    decision = store.read_task(task)["requests"][0]["response"]["decision"]
    seen = []
    def service(request):
        seen.append(request.url.path)
        return httpx2.Response(200, json={"success": True, "return_code": 0, "output": "verified"})
    def model(messages, info):
        evidence = [p.content["observation_id"] for m in messages for p in m.parts
                    if isinstance(p, ToolReturnPart) and isinstance(p.content, dict)
                    and "observation_id" in p.content]
        return ModelResponse(parts=[ToolCallPart("terminate", {
            "status": "completed" if decision == "approve" else "failed",
            "conclusion": "Verified" if decision == "approve" else "Action denied",
            "evidence": evidence}, "finish")])
    settings = load_settings(root / "agent.toml", environ={})
    async with ServiceClients(settings, transport=httpx2.MockTransport(service)) as clients:
        with store.runner(task) as token:
            result = await execute_step(
                step_id=task, instructions="Verify the requested result", profile="terminal_use",
                settings=settings, clients=clients, workspace=root / task,
                model=FunctionModel(model), approval_required=lambda tool, args: True,
                history=saved.history, observations=saved.observations,
                approval_request=request,
                approval_decisions={c["call_id"]: decision == "approve" for c in request.approvals})
            store.save_progress(task, token, expected_revision=store.read_task(task)["revision"],
                                status="paused", reason="approval result", results=[result],
                                consumed_responses=[request.request_id])
    print(json.dumps({"seen": seen, "status": result.status, "error": result.error}))
asyncio.run(main())
"""
        for decision in ("approve", "deny"):
            with self.subTest(decision=decision):
                task = "approval-" + decision
                self.store.create_task(task, "verify", "sequential")
                with self.store.runner(task) as token:
                    pending = await self.execute(
                        task,
                        "terminal_use",
                        lambda messages, info: ModelResponse(
                            parts=[
                                ToolCallPart(
                                    "terminal",
                                    {"command": "run", "shell_command": "echo verified"},
                                    "protected",
                                )
                            ]
                        ),
                        self.clients(),
                        approval_required=lambda tool, args: True,
                    )
                    self.assertEqual(pending.status, "awaiting_input", pending.error)
                    self.assertEqual(self.requests, [])
                    request = pending.human_request
                    self.store.request_input(task, token, request.request_id, asdict(request))
                    self.save(task, token, pending, "awaiting_input")
                env = dict(os.environ)
                if not env.get("NOCA_TEST_INSTALLED"):
                    env["PYTHONPATH"] = str(Path(__file__).resolve().parents[1] / "src")
                child = await asyncio.to_thread(
                    subprocess.run,
                    [sys.executable, "-B", "-c", code, str(self.root), task, decision],
                    cwd=self.root,
                    env=env,
                    capture_output=True,
                    text=True,
                    timeout=30,
                )
                self.assertEqual(child.returncode, 0, child.stderr)
                outcome = json.loads(child.stdout)
                self.assertEqual(
                    outcome["seen"], ["/command/execute"] if decision == "approve" else []
                )
                self.assertEqual(
                    outcome["status"],
                    "completed" if decision == "approve" else "failed",
                    outcome["error"],
                )
                fresh = Store(self.store.root)
                self.assertEqual(fresh.read_task(task)["requests"][0]["status"], "consumed")
                self.assertEqual(fresh.read_task(task)["used_requests"], 2)
                self.assertEqual(len(fresh.step_history(task, task)), 2)

    async def test_nested_vision_history_is_separate_and_restores_from_files(self):
        self.store.create_task("vision", "inspect", "sequential")
        calls = 0

        def model(messages, info):
            nonlocal calls
            calls += 1
            if calls == 1:
                return ModelResponse(
                    parts=[ToolCallPart("computer", {"action": "screenshot"}, "screen")]
                )
            if calls == 2:
                observation = next(
                    p.content["observation_id"]
                    for m in messages
                    for p in m.parts
                    if isinstance(p, ToolReturnPart)
                    and isinstance(p.content, dict)
                    and "observation_id" in p.content
                )
                return ModelResponse(
                    parts=[
                        ToolCallPart(
                            "inspect_image",
                            {"observation_id": observation, "question": "Describe only this image"},
                            "vision",
                        )
                    ]
                )
            return finish(messages)

        with self.store.runner("vision") as token:
            result = await self.execute(
                "vision",
                "computer_use",
                model,
                self.clients(),
                vision_model=FunctionModel(
                    lambda messages, info: ModelResponse(parts=[TextPart("image described")])
                ),
            )
            self.assertEqual(result.status, "completed", result.error)
            self.assertEqual(result.model_requests, 4)
            self.assertEqual(result.usage.requests, 4)
            self.save("vision", token, result)
        restored = self.store.step_history("vision", "vision")[0]
        history_path = Path(restored.observations[1].result["history_artifact"])
        inner = history_path.read_text()
        self.assertIn("Describe only this image", inner)
        self.assertNotIn("Verify the requested result", inner)
        self.assertEqual(restored.observations, result.observations)
        stored = self.store.read_task("vision")["steps"][0]
        self.assertIsInstance(stored["history"], dict)
        self.assertEqual(stored["observations"][1]["result"]["history_artifact"], str(history_path))
        self.assertNotIn("history", restored.observations[1].result)
        self.assertEqual(self.store._missing(restored), [])
        history_path.unlink()
        self.assertIn(str(history_path), self.store._missing(restored))
        self.assertNotIn(PNG, json.dumps(stored))

    async def test_uncertain_action_stays_unresolved_after_persistence(self):
        attempts = []

        def service(request):
            attempts.append(request)
            raise httpx2.ReadTimeout("unknown outcome", request=request)

        async with ServiceClients(
            self.settings, transport=httpx2.MockTransport(service)
        ) as clients:
            self.store.create_task("unknown", "submit", "sequential")
            with self.store.runner("unknown") as token:
                result = await self.execute(
                    "unknown",
                    "terminal_use",
                    lambda messages, info: ModelResponse(
                        parts=[
                            ToolCallPart(
                                "terminal", {"command": "run", "shell_command": "submit"}, "submit"
                            )
                        ]
                    ),
                    clients,
                )
                self.assertEqual(result.uncertain_call_id, "submit")
                self.save("unknown", token, result, "interrupted")
            restored = self.store.step_history("unknown", "unknown")[0]
            with self.assertRaisesRegex(ValueError, "unresolved"):
                await self.execute(
                    "unknown",
                    "terminal_use",
                    lambda messages, info: self.fail("no replay"),
                    clients,
                    history=restored.history,
                    observations=restored.observations,
                )
            self.assertEqual(len(attempts), 1)

    async def test_parallel_executors_keep_history_and_results_separate(self):
        self.store.create_task("parallel", "two independent steps", "parallel")

        def model_for(name):
            calls = 0

            async def model(messages, info):
                nonlocal calls
                calls += 1
                await asyncio.sleep(0)
                if calls == 1:
                    return ModelResponse(
                        parts=[
                            ToolCallPart(
                                "terminal",
                                {"command": "run", "shell_command": "echo " + name},
                                name,
                            )
                        ]
                    )
                return finish(messages)

            return model

        with self.store.runner("parallel") as token:
            results = await asyncio.gather(
                *(
                    self.execute(
                        name, "terminal_use", model_for(name), self.clients(), request_budget=2
                    )
                    for name in ("alpha", "beta")
                )
            )
            for result in results:
                self.assertEqual(result.status, "completed", result.error)
                self.assertEqual(result.observations[0].call_id, result.step_id)
            self.store.save_progress(
                "parallel",
                token,
                expected_revision=0,
                status="paused",
                reason="both finished",
                results=results,
            )
        self.assertEqual(self.store.read_task("parallel")["used_requests"], 4)
        self.assertEqual(len({r.observations[0].id for r in results}), 2)
