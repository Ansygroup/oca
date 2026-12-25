# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""SDK contracts needed by the executor; no live model or service calls.

These validate the pinned SDK, not completion of the executor implementation.
"""

import asyncio
import unittest

from pydantic import BaseModel
from pydantic_ai import (
    Agent,
    BinaryContent,
    RunUsage,
    ToolOutput,
    ToolReturn,
    UsageLimitExceeded,
    UsageLimits,
    capture_run_messages,
)
from pydantic_ai.messages import (
    ModelMessagesTypeAdapter,
    ModelResponse,
    TextPart,
    ToolCallPart,
    ToolReturnPart,
    UserPromptPart,
)
from pydantic_ai.models.function import FunctionModel


class StepOutput(BaseModel):
    conclusion: str
    evidence: list[str]


class PydanticAIContractTests(unittest.IsolatedAsyncioTestCase):
    async def test_typed_termination(self):
        def model(messages, info):
            return ModelResponse(
                parts=[
                    ToolCallPart(
                        "terminate",
                        {
                            "conclusion": "Observed result",
                            "evidence": ["observation-1"],
                        },
                        "finish-1",
                    )
                ]
            )

        agent = Agent(FunctionModel(model), output_type=ToolOutput(StepOutput, name="terminate"))
        result = await agent.run("Execute the step")
        self.assertEqual(result.output.evidence, ["observation-1"])
        self.assertEqual(result.usage.requests, 1)

    async def test_side_effects_execute_in_order(self):
        trace = []

        async def action(value: int) -> int:
            trace.append(("start", value))
            await asyncio.sleep(0)
            trace.append(("end", value))
            return value

        calls = 0

        def model(messages, info):
            nonlocal calls
            calls += 1
            if calls == 1:
                return ModelResponse(
                    parts=[ToolCallPart("action", {"value": n}, f"action-{n}") for n in (1, 2)]
                )
            return ModelResponse(parts=[TextPart("done")])

        agent = Agent(FunctionModel(model), tools=[action])
        with agent.parallel_tool_call_execution_mode("sequential"):
            await agent.run("Act")
        self.assertEqual(trace, [("start", 1), ("end", 1), ("start", 2), ("end", 2)])

    async def test_image_and_call_identity_survive_history_roundtrip(self):
        async def capture() -> ToolReturn:
            return ToolReturn(
                "screenshot-1",
                content=[BinaryContent(data=b"image-fixture", media_type="image/png")],
            )

        calls = 0

        def model(messages, info):
            nonlocal calls
            calls += 1
            if calls == 1:
                return ModelResponse(parts=[ToolCallPart("capture", {}, "capture-1")])
            return ModelResponse(parts=[TextPart("observed")])

        result = await Agent(FunctionModel(model), tools=[capture]).run("Observe")
        restored = ModelMessagesTypeAdapter.validate_json(result.all_messages_json())
        returns = [p for m in restored for p in m.parts if isinstance(p, ToolReturnPart)]
        self.assertEqual(
            [(p.tool_call_id, p.content) for p in returns], [("capture-1", "screenshot-1")]
        )
        images = [
            item
            for m in restored
            for p in m.parts
            if isinstance(p, UserPromptPart) and not isinstance(p.content, str)
            for item in p.content
            if isinstance(item, BinaryContent)
        ]
        self.assertEqual(len(images), 1)
        self.assertEqual(images[0].data, b"image-fixture")

    async def test_request_limit_stops_before_next_model_call(self):
        calls = 0

        async def observe() -> str:
            return "still working"

        def model(messages, info):
            nonlocal calls
            calls += 1
            return ModelResponse(parts=[ToolCallPart("observe", {}, f"observe-{calls}")])

        agent = Agent(FunctionModel(model), tools=[observe])
        usage = RunUsage()
        with capture_run_messages() as messages:
            with self.assertRaises(UsageLimitExceeded):
                await agent.run("Observe", usage=usage, usage_limits=UsageLimits(request_limit=2))
        self.assertEqual(calls, 2)
        self.assertEqual(usage.requests, 2)
        self.assertTrue(messages)

    async def test_tool_failure_keeps_history_without_replay(self):
        invoked = []

        async def action() -> str:
            invoked.append("attempt")
            raise RuntimeError("operation outcome unknown")

        def model(messages, info):
            return ModelResponse(parts=[ToolCallPart("action", {}, "action-1")])

        with capture_run_messages() as messages:
            with self.assertRaisesRegex(RuntimeError, "outcome unknown"):
                await Agent(FunctionModel(model), tools=[action]).run("Act")
        self.assertEqual(invoked, ["attempt"])
        self.assertTrue(
            any(
                isinstance(p, ToolCallPart) and p.tool_call_id == "action-1"
                for m in messages
                for p in m.parts
            )
        )
