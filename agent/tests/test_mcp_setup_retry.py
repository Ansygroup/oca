# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

import unittest
from unittest.mock import patch

from noca_agent.mcp import IsolatedMCPToolset, MCPConnectionError


class FlakySource:
    def __init__(self, failures):
        self.failures = failures

    async def __aenter__(self):
        if self.failures:
            raise self.failures.pop(0)
        return self

    async def __aexit__(self, *args):
        return None

    async def get_tools(self, ctx):
        return {"tool": object()}


class SetupRetryTests(unittest.IsolatedAsyncioTestCase):
    async def enter(self, failures):
        events, factories = [], []

        def factory():
            factories.append(1)
            return FlakySource(failures)

        toolset = IsolatedMCPToolset("docs", factory, lambda kind, **data: events.append(data))
        with patch("noca_agent.mcp.asyncio.sleep") as sleep:
            await toolset.__aenter__()
        return toolset, events, len(factories), sleep

    async def test_rate_limited_setup_is_retried(self):
        toolset, events, attempts, sleep = await self.enter([MCPConnectionError("docs", "mcp_http_error", 429)])
        self.assertIsNone(toolset.failure)
        self.assertEqual((attempts, events), (2, []))
        sleep.assert_awaited_once_with(1.0)
        self.assertEqual(list(await toolset.get_tools(None)), ["tool"])

    async def test_relayed_http_error_without_status_is_retried(self):
        toolset, _, attempts, _ = await self.enter([MCPConnectionError("docs", "mcp_http_error")] * 2)
        self.assertIsNone(toolset.failure)
        self.assertEqual(attempts, 3)

    async def test_authentication_failures_are_not_retried(self):
        toolset, events, attempts, sleep = await self.enter([MCPConnectionError("docs", "mcp_auth_required", 401)])
        self.assertEqual((attempts, toolset.failure["error"]), (1, "mcp_auth_required"))
        self.assertEqual(len(events), 1)
        sleep.assert_not_awaited()

    async def test_persistent_gateway_errors_mark_the_server_unavailable(self):
        failures = [MCPConnectionError("docs", "mcp_http_error", 503) for _ in range(5)]
        toolset, events, attempts, _ = await self.enter(failures)
        self.assertEqual((attempts, toolset.failure["error"], len(events)), (3, "mcp_http_error", 1))


if __name__ == "__main__":
    unittest.main()
