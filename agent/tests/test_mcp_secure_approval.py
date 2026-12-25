# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Protected task launch must retain the user's ordinary run approval policy."""
from types import SimpleNamespace
import unittest
from unittest.mock import AsyncMock, patch

from noca_agent.cli import build_parser
from noca_agent.mcp_secure_launch import execute_task


class ProtectedApprovalTests(unittest.IsolatedAsyncioTestCase):
    async def test_run_policy_reaches_executor_and_checkpoint(self):
        for approved in (False, True):
            argv = ["secure-launch", "--scope-id", "scope", "--broker-key", "key",
                    "--log-file", "/tmp/test.log", "--operation", "run", "--task-id", "task", "--query", "test"]
            if approved:
                argv.append("--approve-tools")
            args = build_parser().parse_args(argv)
            with patch("noca_agent.orchestrator.run_task", new_callable=AsyncMock) as run:
                run.return_value = {"status": "succeeded"}
                self.assertEqual(await execute_task(None, args), run.return_value)
                self.assertEqual(run.await_args.kwargs["approve_tools"], approved)
                policy = run.await_args.kwargs["approval_required"]
                self.assertEqual(policy("mcp_blender_execute_blender_code", {}), not approved)

    async def test_resume_uses_saved_policy(self):
        args = SimpleNamespace(operation="resume", task_id="task", approve_tools=True)
        with patch("noca_agent.orchestrator.resume_task", new_callable=AsyncMock) as resume:
            await execute_task(None, args)
            resume.assert_awaited_once_with(None, "task")
