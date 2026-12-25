# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Compare real legacy request builders without importing its global configuration."""

import ast
import json
import logging
import os
from pathlib import Path
from types import SimpleNamespace
from typing import Any, Dict, Optional
import tempfile
import unittest
from unittest.mock import AsyncMock

import httpx2

from noca_agent.clients import ServiceClients
from noca_agent.config import load_settings
from test_config import VALID


@unittest.skipUnless(
    os.environ.get("NOCA_LEGACY_ROOT"), "set NOCA_LEGACY_ROOT for source comparisons"
)
class LegacyClientTests(unittest.IsolatedAsyncioTestCase):
    def method(self, file, classname, name):
        path = Path(os.environ["NOCA_LEGACY_ROOT"]) / file
        cls = next(
            n
            for n in ast.parse(path.read_text()).body
            if isinstance(n, ast.ClassDef) and n.name == classname
        )
        method = next(n for n in cls.body if isinstance(n, ast.AsyncFunctionDef) and n.name == name)
        namespace = {
            "Command": str,
            "Action": str,
            "Any": Any,
            "Dict": Dict,
            "Optional": Optional,
            "_browser_session_id": None,
            "ToolResult": lambda **kwargs: SimpleNamespace(**kwargs),
            "logger": logging.getLogger("legacy-test"),
            "ToolError": Exception,
        }
        exec(compile(ast.Module(body=[method], type_ignores=[]), str(path), "exec"), namespace)
        return namespace[name]

    def assert_request_matches(self, call):
        request = self.requests[-1]
        self.assertEqual(request.method, call.args[0])
        self.assertEqual(request.url.path, call.args[1])
        old_data = call.args[2] if len(call.args) > 2 else None
        new_data = json.loads(request.content) if request.content else None
        # Omitting an optional field and explicitly sending null have the same service meaning.
        self.assertEqual(
            {k: v for k, v in (new_data or {}).items() if v is not None},
            {k: v for k, v in (old_data or {}).items() if v is not None},
        )
        self.assertEqual(dict(request.url.params), call.kwargs.get("params", {}))

    async def asyncSetUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        config = Path(temp.name) / "config.toml"
        config.write_text(VALID)
        self.requests = []

        def handler(request):
            self.requests.append(request)
            return httpx2.Response(
                200,
                json={"success": True, "output": "ok", "return_code": 0, "operation_id": "op-1"},
            )

        self.clients = ServiceClients(
            load_settings(config, environ={}),
            transport=httpx2.MockTransport(handler),
            browser_session_id="session-1",
        )
        self.addAsyncCleanup(self.clients.aclose)

    async def test_terminal_command_and_file_requests_match_legacy(self):
        execute = self.method("app/tools/terminal_operator.py", "TerminalOperator", "execute")
        for old, new, kwargs in [
            ("run_command", "run", {"shell_command": "echo ok", "working_directory": "C:\\work"}),
            ("read_file", "read_file", {"path": "C:\\work\\file.txt"}),
            ("write_file", "write_file", {"path": "/tmp/file", "content": "hello"}),
            ("run_command_async", "run_async", {"shell_command": "echo ok", "timeout": 10}),
            ("get_working_directory", "get_cwd", {}),
            ("set_working_directory", "set_cwd", {"working_directory": "C:\\work files"}),
            ("exists", "exists", {"path": "/tmp/file"}),
            ("is_directory", "is_directory", {"path": "/tmp/folder"}),
            ("get_operation_status", "operation", {"operation_id": "op-1"}),
            ("get_active_operations", "operations", {}),
            ("cancel_operation", "cancel", {"operation_id": "op-1"}),
            ("get_output", "output", {}),
            ("get_state", "state", {}),
        ]:
            record = AsyncMock(
                return_value={
                    "success": True,
                    "output": "ok",
                    "return_code": 0,
                    "operation_id": "op-1",
                }
            )
            legacy = SimpleNamespace(_make_request=record)
            await execute(legacy, command=old, **kwargs)
            await self.clients.terminal(new, **kwargs)
            self.assert_request_matches(record.call_args)

    async def test_browser_interaction_and_download_requests_match_legacy(self):
        for method, command, kwargs in [
            ("_navigate", "navigate", {"url": "https://example.com"}),
            ("_get_content", "content", {}),
            ("_scroll_to_text", "scroll_to_text", {"text": "Downloads"}),
            ("_create_new_tab", "new_tab", {"url": "https://example.com"}),
            ("_create_new_tab", "new_tab", {}),
            ("_close_tab", "close_tab", {"target_id": "tab-2"}),
            ("_get_clipboard", "clipboard_read", {}),
            ("_clear_clipboard", "clipboard_clear", {}),
            ("_go_back", "back", {}),
            ("_refresh", "refresh", {}),
            ("_click", "click", {"index": 2}),
            ("_input_text", "input", {"index": 2, "text": "hello"}),
            ("_scroll", "scroll", {"x": 0, "y": 250}),
            ("_get_dropdown_options", "dropdown_options", {"index": 2}),
            ("_select_dropdown", "select_dropdown", {"index": 2, "option_index": "1"}),
            ("_get_download_status", "download_status", {"download_id": "download-1"}),
            ("_get_download_progress", "download_progress", {"download_id": "download-1"}),
            ("_get_all_downloads", "downloads", {}),
            ("_switch_tab", "switch_tab", {"target_id": "tab-2"}),
            ("_copy_element_text", "copy_text", {"index": 2}),
            ("_paste_text", "paste", {"index": 2}),
        ]:
            execute = self.method(
                "app/tools/browser_use/browser_operator.py", "BrowserOperator", method
            )
            record = AsyncMock(return_value={"result": "ok"})
            legacy = SimpleNamespace(
                _make_request=record, _get_session_id=AsyncMock(return_value="session-1")
            )
            await execute(legacy, **kwargs)
            await self.clients.browser(command, **kwargs)
            self.assert_request_matches(record.call_args)

    async def test_browser_session_lifecycle_matches_legacy(self):
        self.clients.browser_session_id = None
        record = AsyncMock(return_value={"session_id": "session-1"})

        # Keep the original request builder; supply the expected service response.
        async def handler(request):
            self.requests.append(request)
            return httpx2.Response(200, json={"session_id": "session-1"})

        await self.clients.http.aclose()
        self.clients.http = httpx2.AsyncClient(transport=httpx2.MockTransport(handler))
        init = self.method(
            "app/tools/browser_use/browser_operator.py", "BrowserOperator", "_init_session"
        )
        await init(SimpleNamespace(_make_request=record))
        await self.clients.browser("init")
        self.assert_request_matches(record.call_args)
        cleanup = self.method(
            "app/tools/browser_use/browser_operator.py", "BrowserOperator", "_cleanup"
        )
        cleanup.__globals__["_browser_session_id"] = "session-1"
        await cleanup(SimpleNamespace(_make_request=record))
        await self.clients.browser("cleanup")
        self.assert_request_matches(record.call_args)
        self.assertIsNone(self.clients.browser_session_id)
