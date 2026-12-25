# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Credential lookup must leave unrelated MCP work schedulable."""
import asyncio
from contextlib import asynccontextmanager
import tempfile
from pathlib import Path
import threading
import unittest
from unittest.mock import AsyncMock, patch

from pydantic_ai.mcp import MCPToolset

from noca_agent import credentials
from noca_agent.config import Settings
from noca_agent.mcp import check_server, mcp_tools
from noca_agent.mcp_relay import upstream
from test_credentials import REF


class AsyncCredentialTests(unittest.IsolatedAsyncioTestCase):
    async def while_credentials_wait(self, operation, *, secret=b"synthetic-credential"):
        """Require the event loop to release a deliberately blocked credential read."""
        started, release = threading.Event(), threading.Event()

        def read(reference):
            """Wait for unrelated async work before returning the synthetic value."""
            started.set()
            if not release.wait(3):
                raise RuntimeError("credential lookup blocked the event loop")
            return secret

        with patch.object(credentials, "read", side_effect=read):
            task = asyncio.create_task(operation())
            try:
                self.assertTrue(await asyncio.to_thread(started.wait, 3))
                # This continuation must run while credential I/O is outstanding.
                await asyncio.sleep(0)
                release.set()
                return await asyncio.wait_for(task, 3)
            finally:
                release.set()
                if not task.done():
                    task.cancel()
                    await asyncio.gather(task, return_exceptions=True)

    async def test_direct_check_and_lazy_toolsets_allow_concurrent_work(self):
        """Keep discovery and executor setup responsive with an unavailable slow vault."""
        with tempfile.TemporaryDirectory() as directory:
            settings = Settings(state_dir=Path(directory), mcp={"servers": {"documents": {
                "url": "https://example.invalid/mcp", "headers_ref": {"X-Key": REF}}}})
            with patch.object(MCPToolset, "__aenter__", new=AsyncMock()), \
                    patch.object(MCPToolset, "__aexit__", new=AsyncMock(return_value=None)), \
                    patch.object(MCPToolset, "list_tools", new=AsyncMock(return_value=[])):
                result = await self.while_credentials_wait(lambda: check_server(settings, "documents"))
                self.assertEqual(result["tool_count"], 0)
                toolsets, _ = mcp_tools(settings)

                async def open_toolset():
                    """Exercise the same lazy setup lifecycle used by the executor."""
                    async with toolsets[0]:
                        self.assertIsNone(toolsets[0].failure)
                        self.assertTrue(toolsets[0].entered)

                await self.while_credentials_wait(open_toolset)

    async def test_relay_header_and_stdio_credentials_allow_concurrent_work(self):
        """Keep relay setup schedulable and deliver resolved values to both transports."""
        for transport in ("http", "stdio"):
            definition = ({"url": "https://example.invalid/sse", "headers_ref": {"X-Key": REF}}
                          if transport == "http" else {"command": "python", "env_ref": {"TOKEN": REF}})
            settings = Settings(mcp={"servers": {"documents": definition}})
            observed = {}

            @asynccontextmanager
            async def streams(*args, **kwargs):
                """Capture resolved transport inputs without contacting an upstream."""
                observed.update(kwargs.get("headers", {}) if transport == "http" else args[0].env)
                yield (None, None, None)

            async def open_relay():
                """Run actual upstream setup around a stub transport context."""
                async with upstream(settings, "documents", []):
                    pass

            target = "mcp.client.sse.sse_client" if transport == "http" else "mcp.client.stdio.stdio_client"
            with self.subTest(transport=transport), patch(target, new=streams):
                await self.while_credentials_wait(open_relay)
                self.assertEqual(observed, {"X-Key" if transport == "http" else "TOKEN": "synthetic-credential"})

    async def test_oauth_cache_key_resolution_allows_concurrent_work(self):
        """Keep OAuth token cache reads/writes responsive while resolving their cache key."""
        from cryptography.fernet import Fernet
        from noca_agent.mcp_oauth import PrivateOAuthStore

        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory).resolve()
            settings = Settings(mcp={"registry_file": root / "servers.yaml", "servers": {"documents": {
                "url": "https://example.invalid/mcp", "oauth": {}}}})
            store = PrivateOAuthStore(settings, "documents", settings.mcp.servers["documents"])
            store._private_directory()
            path = store.directory / "key"
            path.write_bytes(credentials.KEY_PREFIX + REF.encode() + b"\n"); path.chmod(0o600)
            key = Fernet.generate_key()
            with patch("noca_agent.mcp_oauth.unprotect_key", new=credentials.unprotect_key):
                await self.while_credentials_wait(lambda: store.put("token", {"value": "synthetic"}), secret=key)
                result = await self.while_credentials_wait(lambda: store.get("token"), secret=key)
                self.assertEqual(result, {"value": "synthetic"})
