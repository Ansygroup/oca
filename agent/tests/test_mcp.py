# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

import asyncio
from contextlib import contextmanager
from dataclasses import asdict
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
import os
from pathlib import Path
import socket
import subprocess
import sys
import tempfile
import threading
import unittest
from unittest.mock import AsyncMock, MagicMock, patch

import httpx2
from pydantic_ai import Agent
from pydantic_ai.messages import ModelMessagesTypeAdapter, ModelResponse, TextPart, ToolCallPart, ToolReturnPart
from pydantic_ai.models.function import FunctionModel
from pydantic_ai.tools import ToolDefinition

from noca_agent.clients import ServiceClients
from noca_agent.config import ConfigurationError, MCPServerSettings, Settings, load_settings
from noca_agent.executor import execute_step, needs_approval
from noca_agent.mcp import IsolatedMCPToolset, MCPConnectionError, LocalCatalog, check_server, mcp_tools, server_summary

FIXTURE = Path(__file__).parent / "fixtures/mcp_server.py"


@contextmanager
def rejected_http_server(status):
    class Handler(BaseHTTPRequestHandler):
        def do_GET(self):
            self.send_response(status)
            self.send_header("Content-Type", "application/json")
            self.end_headers()
            self.wfile.write(b'{"error":"PRIVATE_AUTH_RESPONSE"}')

        do_POST = do_GET

        def log_message(self, *args):
            pass

    server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    try:
        yield f"http://127.0.0.1:{server.server_port}/mcp"
    finally:
        server.shutdown()
        server.server_close()
        thread.join(timeout=5)


class MCPConfigurationTests(unittest.TestCase):
    def test_configured_registry_must_be_an_existing_file(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory).resolve()
            config = root / "agent.toml"
            for path in (root / "missing.yaml", root):
                config.write_text(f'[mcp]\nregistry_file="{path.relative_to(root)}"\n')
                sources = {
                    "TOML": {"config_path": config, "environ": {}},
                    "environment": {"environ": {"NOCA_AGENT_MCP__REGISTRY_FILE": str(path)}},
                    "CLI": {"mcp_registry_file": path, "environ": {}},
                }
                for source, kwargs in sources.items():
                    with self.subTest(path=path, source=source), self.assertRaisesRegex(
                        ConfigurationError, "Configured MCP registry_file must be an existing file"
                    ):
                        load_settings(**kwargs)

    def test_empty_and_unspecified_registry_allow_no_servers(self):
        with tempfile.TemporaryDirectory() as directory:
            registry = Path(directory).resolve() / "servers.yaml"
            registry.write_text("servers: {}\n")
            for path in (None, registry):
                with self.subTest(path=path):
                    settings = load_settings(mcp_registry_file=path, environ={})
                    self.assertEqual(settings.mcp.registry_file, path)
                    self.assertEqual(settings.mcp.servers, {})

    def test_registry_is_offline_relative_and_redacted(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory).resolve()
            (root / "servers.yaml").write_text('servers:\n  docs:\n    summary: Search docs\n'
                                                '    url: https://example.com/mcp\n    authorization: secret-token\n'
                                                '  math:\n    command: python\n    cwd: work\n    args: [server.py]\n')
            config = root / "agent.toml"
            config.write_text('[mcp]\nregistry_file="servers.yaml"\n')
            settings = load_settings(config, environ={})
            self.assertEqual(settings.mcp.servers["math"].cwd, root / "work")
            self.assertNotIn("secret-token", settings.model_dump_json())
            self.assertFalse(settings.state_dir.joinpath("mcp/catalog").exists())
            self.assertIn("docs: Search docs", server_summary(settings))
            (root / "servers.yaml").write_text('servers:\n  docs:\n    url: "https://user:secret@example.com"\n')
            with self.assertRaises(ConfigurationError) as caught:
                load_settings(config, environ={})
            self.assertNotIn("secret", str(caught.exception))

    def test_transport_and_env_validation(self):
        for config in ({"url": "https://example.com", "command": "python"},
                       {"command": "python", "headers_env": {"Authorization": "TOKEN"}},
                       {"url": "https://example.com", "args": ["x"]},
                       {"url": "https://example.com", "headers_env": {"X": "literal secret"}}):
            with self.subTest(config=config), self.assertRaises(ValueError):
                MCPServerSettings(**config)
        settings = Settings(mcp={"servers": {"docs": {"url": "https://example.com",
                                                    "headers_env": {"Authorization": "MISSING_TOKEN"}}}})
        with patch.dict(os.environ, {}, clear=True), self.assertRaises(ConfigurationError):
            asyncio.run(check_server(settings, "docs"))

    def test_bm25_full_text_relevance_no_match_and_candidate_filter(self):
        with tempfile.TemporaryDirectory() as directory:
            catalog = LocalCatalog(Path(directory), max_results=1)
            config = MCPServerSettings(command="python", summary="Arithmetic and weather")
            tools = [ToolDefinition(name="mcp_math_sum", description="Sum integers\n\nhidden addition"),
                     ToolDefinition(name="mcp_math_weather", description="Weather forecast")]
            catalog.update("math", config, tools, "stored server instructions")
            self.assertEqual(catalog.search(None, ["addition"], tools), ["mcp_math_sum"])
            self.assertEqual(catalog.search(None, ["volcano"], tools), [])
            self.assertEqual(catalog.search(None, ["addition"], tools[1:]), [])
            catalog.update("math", config, tools[1:], "changed")
            self.assertEqual(catalog.search(None, ["addition"], tools), [])
            self.assertEqual((Path(directory) / "math.json").stat().st_mode & 0o777, 0o600)

    def test_tool_name_match_is_not_penalized_by_long_descriptions(self):
        with tempfile.TemporaryDirectory() as directory:
            catalog = LocalCatalog(Path(directory))
            config = MCPServerSettings(command="python", summary="Compute arithmetic using add")
            tools = [ToolDefinition(name="mcp_math_add", description="Add integers.\n\n" + "boilerplate " * 2000),
                     ToolDefinition(name="mcp_math_fail", description="Fail a call.")]
            catalog.update("math", config, tools, "")
            self.assertEqual(catalog.search(None, ["math add"], tools), ["mcp_math_add"])


class MCPExecutionTests(unittest.IsolatedAsyncioTestCase):
    async def asyncSetUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name).resolve()
        self.settings = Settings(state_dir=self.root / "state", mcp={"servers": {"math": {
            "command": sys.executable, "args": [str(FIXTURE)], "summary": "Arithmetic, weather and failure diagnostics"}}})
        self.clients = ServiceClients(self.settings)
        self.addAsyncCleanup(self.clients.aclose)

    async def execute(self, model, **kwargs):
        return await execute_step(step_id="mcp-step", instructions="Compute 7+5 through MCP", profile="terminal_use",
                                  settings=self.settings, clients=self.clients, workspace=self.root,
                                  model=FunctionModel(model), approval_required=needs_approval, **kwargs)

    def finish(self, messages):
        observations = [part.content["observation_id"] for message in messages for part in message.parts
                        if isinstance(part, ToolReturnPart) and isinstance(part.content, dict)
                        and "observation_id" in part.content]
        return ModelResponse(parts=[ToolCallPart("terminate", {"status": "completed", "conclusion": "12",
                                                               "evidence": observations}, "finish")])

    async def test_connection_check_lists_one_server_without_tools_or_model_requests(self):
        receipt = self.root / "receipt.txt"
        self.settings.mcp.servers["math"].env_vars = {"MCP_TEST_RECEIPT": "MCP_TEST_RECEIPT"}
        # Checking a healthy server must not connect to another broken registration.
        self.settings.mcp.servers["offline"] = MCPServerSettings(command="nonexistent-mcp-command")
        with patch.dict(os.environ, {"MCP_TEST_RECEIPT": str(receipt)}):
            result = await check_server(self.settings, "math")
        self.assertEqual(result, {"server": "math", "transport": "stdio", "tool_count": 4})
        self.assertFalse(receipt.exists())
        self.assertFalse((self.settings.state_dir / "mcp/catalog").exists())

    async def test_authentication_failure_is_reported_without_aborting_unrelated_work(self):
        audit = []
        with rejected_http_server(401) as url:
            self.settings.mcp.servers["math"] = MCPServerSettings(url=url)
            def unrelated(messages, info):
                self.assertIn("math", info.instructions)
                self.assertIn("mcp_auth_required", info.instructions)
                self.assertNotIn("PRIVATE_AUTH_RESPONSE", info.instructions)
                return self.finish(messages)
            result = await self.execute(unrelated, audit=audit.append)
            with self.assertRaises(MCPConnectionError) as caught:
                await check_server(self.settings, "math")
        self.assertEqual(result.status, "completed", result.error)
        self.assertIsNone(result.error)
        self.assertEqual(result.usage.requests, 1)
        self.assertFalse(result.observations)
        self.assertIsNone(result.uncertain_call_id)
        self.assertEqual(caught.exception.http_status, 401)
        self.assertNotIn("PRIVATE_AUTH_RESPONSE", str(caught.exception))
        failure = next(event for event in audit if event["event"] == "mcp_connection_failed")
        self.assertEqual(failure["http_status"], 401)
        self.assertEqual(failure["server"], "math")

    async def test_missing_header_environment_does_not_crash_unrelated_steps(self):
        self.settings.mcp.servers["headers"] = MCPServerSettings(
            url="https://documents.example/mcp", headers_env={"Authorization": "MISSING_MCP_TEST_HEADER"})
        audit = []
        with patch.dict(os.environ, {}, clear=True):
            for step_id in ("first", "second"):
                def unrelated(messages, info):
                    self.assertIn("MISSING_MCP_TEST_HEADER", info.instructions)
                    self.assertIn("mcp_environment_missing", info.instructions)
                    return self.finish(messages)
                result = await execute_step(step_id=step_id, instructions="Work without MCP",
                                            profile="terminal_use", settings=self.settings, clients=self.clients,
                                            workspace=self.root, model=FunctionModel(unrelated),
                                            approval_required=lambda *args: False, audit=audit.append)
                self.assertEqual(result.status, "completed", result.error)
                self.assertIsNone(result.error)
                self.assertIsNone(result.uncertain_call_id)
        warnings = [event for event in audit if event["event"] == "mcp_connection_failed"]
        self.assertEqual(len(warnings), 2)
        for warning in warnings:
            self.assertEqual(warning["server"], "headers")
            self.assertEqual(warning["error"], "mcp_environment_missing")
            self.assertEqual(warning["environment_variable"], "MISSING_MCP_TEST_HEADER")
            self.assertIn("MISSING_MCP_TEST_HEADER", warning["message"])

    async def test_broken_servers_do_not_block_healthy_mcp_discovery_or_dispatch(self):
        self.settings.mcp.servers["offline"] = MCPServerSettings(command="nonexistent-mcp-command")
        self.settings.mcp.servers["headers"] = MCPServerSettings(
            url="https://documents.example/mcp", headers_env={"Authorization": "MISSING_MCP_TEST_HEADER"})
        receipt = self.root / "healthy-receipt.txt"
        self.settings.mcp.servers["math"].env_vars = {"MCP_TEST_RECEIPT": "MCP_TEST_RECEIPT"}
        audit, calls = [], 0

        def model(messages, info):
            nonlocal calls
            calls += 1
            if calls == 1:
                return ModelResponse(parts=[ToolCallPart("search_tools", {"queries": ["math add"]}, "find")])
            if calls == 2:
                self.assertIn("mcp_math_add", {tool.name for tool in info.function_tools})
                return ModelResponse(parts=[ToolCallPart("mcp_math_add", {"a": 7, "b": 5}, "addition")])
            return self.finish(messages)

        with patch.dict(os.environ, {"MCP_TEST_RECEIPT": str(receipt)}):
            os.environ.pop("MISSING_MCP_TEST_HEADER", None)
            result = await execute_step(step_id="healthy", instructions="Use math to add 7 and 5",
                                        profile="terminal_use", settings=self.settings, clients=self.clients,
                                        workspace=self.root, model=FunctionModel(model),
                                        approval_required=lambda *args: False, audit=audit.append)
        self.assertEqual(result.status, "completed", result.error)
        self.assertEqual(receipt.read_text(), "7+5\n")
        self.assertEqual(result.observations[0].tool, "mcp_math_add")
        self.assertEqual({event["server"] for event in audit if event["event"] == "mcp_connection_failed"},
                         {"offline", "headers"})

    async def test_missing_required_server_can_request_user_help_with_a_safe_diagnosis(self):
        self.settings.mcp.servers = {"documents": MCPServerSettings(
            url="https://documents.example/mcp", headers_env={"Authorization": "MISSING_MCP_TEST_HEADER"})}

        def model(messages, info):
            self.assertIn("MISSING_MCP_TEST_HEADER", info.instructions)
            self.assertNotIn("search_tools", {tool.name for tool in info.function_tools})
            return ModelResponse(parts=[ToolCallPart("ask_user", {
                "question": "Set MISSING_MCP_TEST_HEADER for documents before continuing."}, "ask")])

        with patch.dict(os.environ, {}, clear=True):
            result = await self.execute(model)
        self.assertEqual(result.status, "awaiting_input", result.error)
        self.assertIn("MISSING_MCP_TEST_HEADER", result.human_request.question)
        self.assertFalse(result.observations)

    async def test_invalid_header_value_is_reported_without_exposing_its_value(self):
        self.settings.mcp.servers = {"documents": MCPServerSettings(
            url="https://documents.example/mcp", headers_env={"Authorization": "MCP_TEST_HEADER"})}
        audit = []
        for value in ("PRIVATE_HEADER\x00INVALID", "PRIVATE_HEADER\r\nINVALID"):
            with self.subTest(value=value), patch("noca_agent.mcp.os.environ", {"MCP_TEST_HEADER": value}):
                def model(messages, info):
                    self.assertIn("documents", info.instructions)
                    self.assertNotIn("PRIVATE_HEADER", info.instructions)
                    return self.finish(messages)
                result = await self.execute(model, audit=audit.append)
                self.assertEqual(result.status, "completed", result.error)
        self.assertNotIn("PRIVATE_HEADER", repr(audit))

    async def test_catalog_failure_warns_once_and_closes_the_open_connection(self):
        source = MagicMock()
        source.__aenter__ = AsyncMock(return_value=source)
        source.__aexit__ = AsyncMock(return_value=None)
        source.get_tools = AsyncMock(side_effect=MCPConnectionError("catalog", "mcp_http_error", 503))
        audit = []
        toolset = IsolatedMCPToolset("catalog", lambda: source,
                                    lambda event, **data: audit.append({"event": event, **data}))
        calls = 0

        def local_check() -> str:
            return "verified"

        def model(messages, info):
            nonlocal calls
            calls += 1
            self.assertIn("mcp_http_error", info.instructions)
            if calls == 1:
                return ModelResponse(parts=[ToolCallPart("local_check", {}, "local")])
            return ModelResponse(parts=[TextPart("Unrelated work completed")])

        with patch("noca_agent.mcp.asyncio.sleep") as sleep:
            result = await Agent(FunctionModel(model), toolsets=[toolset], tools=[local_check]).run("Check locally")
        self.assertEqual(result.output, "Unrelated work completed")
        # A gateway error is retried with backoff before the server is reported unavailable.
        self.assertEqual(source.get_tools.await_count, 3)
        self.assertEqual([c.args for c in sleep.await_args_list], [(1.0,), (2.0,)])
        source.__aexit__.assert_awaited_once()
        self.assertEqual(len(audit), 1)
        self.assertEqual(audit[0]["http_status"], 503)

    async def test_cleanup_failure_does_not_discard_completed_work_or_expose_diagnostics(self):
        source = MagicMock()
        source.__aenter__ = AsyncMock(return_value=source)
        source.__aexit__ = AsyncMock(side_effect=RuntimeError("PRIVATE_CLEANUP_SECRET"))
        source.get_tools = AsyncMock(return_value={})
        audit = []
        toolset = IsolatedMCPToolset("cleanup", lambda: source,
                                    lambda event, **data: audit.append({"event": event, **data}))
        result = await Agent(FunctionModel(lambda *args: ModelResponse(parts=[TextPart("Local work completed")])),
                             toolsets=[toolset]).run("Work locally")
        self.assertEqual(result.output, "Local work completed")
        self.assertEqual(audit[0]["error"], "mcp_connection_error")
        self.assertNotIn("PRIVATE_CLEANUP_SECRET", repr(audit))

    async def test_malformed_server_schema_is_isolated_without_leaking_the_exception(self):
        source = MagicMock()
        source.__aenter__ = AsyncMock(return_value=source)
        source.__aexit__ = AsyncMock(return_value=None)
        source.get_tools = AsyncMock(side_effect=ValueError("PRIVATE_SCHEMA_SECRET"))
        audit = []
        toolset = IsolatedMCPToolset("schema", lambda: source,
                                    lambda event, **data: audit.append({"event": event, **data}))
        result = await Agent(FunctionModel(lambda *args: ModelResponse(parts=[TextPart("Local work completed")])),
                             toolsets=[toolset]).run("Work locally")
        self.assertEqual(result.output, "Local work completed")
        self.assertEqual(audit[0]["error"], "mcp_connection_error")
        self.assertNotIn("PRIVATE_SCHEMA_SECRET", repr(audit))
        source.__aexit__.assert_awaited_once()

    async def test_cancelled_discovery_is_not_converted_to_a_warning(self):
        source = MagicMock()
        source.__aenter__ = AsyncMock(return_value=source)
        source.__aexit__ = AsyncMock(return_value=None)
        waiting = asyncio.Event()

        async def wait_for_schema(ctx):
            waiting.set()
            await asyncio.Event().wait()

        source.get_tools = AsyncMock(side_effect=wait_for_schema)
        audit = []
        toolset = IsolatedMCPToolset("cancelled", lambda: source,
                                    lambda event, **data: audit.append({"event": event, **data}))
        running = asyncio.create_task(Agent(
            FunctionModel(lambda *args: self.fail("Model ran after cancellation")),
            toolsets=[toolset]).run("Work locally"))
        try:
            await asyncio.wait_for(waiting.wait(), 2)
        finally:
            running.cancel()
        with self.assertRaises(asyncio.CancelledError):
            await running
        self.assertFalse(audit)
        source.__aexit__.assert_awaited_once()

    async def test_connection_checks_distinguish_denied_missing_and_http_errors(self):
        for status, code in ((403, "mcp_access_denied"), (404, "mcp_endpoint_not_found"), (503, "mcp_http_error")):
            with self.subTest(status=status), rejected_http_server(status) as url:
                self.settings.mcp.servers["math"] = MCPServerSettings(url=url)
                with self.assertRaises(MCPConnectionError) as caught:
                    await check_server(self.settings, "math")
                self.assertEqual(caught.exception.code, code)
                self.assertEqual(caught.exception.http_status, status)
                self.assertNotIn("PRIVATE_AUTH_RESPONSE", str(caught.exception))

    async def test_stdio_discovery_approval_and_resume_preserve_loaded_schema(self):
        receipt = self.root / "receipt.txt"
        self.settings.mcp.servers["math"].env_vars = {"MCP_TEST_RECEIPT": "MCP_TEST_RECEIPT"}
        calls = 0

        def model(messages, info):
            nonlocal calls
            calls += 1
            names = {tool.name for tool in info.function_tools}
            dump = ModelMessagesTypeAdapter.dump_json(messages).decode() + repr(info)
            self.assertNotIn("PRIVATE_SERVER_INSTRUCTIONS", dump)
            self.assertNotIn("PRIVATE_LONG_DESCRIPTION", dump)
            self.assertNotIn("UNRELATED_WEATHER_DESCRIPTION", dump)
            self.assertNotIn("mcp_math_weather", names)
            if calls == 1:
                self.assertNotIn("mcp_math_add", names)
                return ModelResponse(parts=[ToolCallPart("search_tools", {"queries": ["arithmetic sum"]}, "search")])
            self.assertIn("mcp_math_add", names)
            if calls == 2:
                return ModelResponse(parts=[ToolCallPart("mcp_math_add", {"a": 7, "b": 5}, "addition")])
            return self.finish(messages)

        with patch.dict(os.environ, {"MCP_TEST_RECEIPT": str(receipt)}):
            result = await self.execute(model)
            self.assertEqual(result.status, "awaiting_input", result.error)
            self.assertFalse(receipt.exists())
            self.assertEqual(result.human_request.approvals[0]["tool"], "mcp_math_add")
            history = ModelMessagesTypeAdapter.validate_json(ModelMessagesTypeAdapter.dump_json(result.history))
            resumed = await self.execute(model, history=history, observations=result.observations,
                                         approval_request=result.human_request, approval_decisions={"addition": True})
        self.assertEqual(resumed.status, "completed", resumed.error)
        self.assertEqual(receipt.read_text(), "7+5\n")
        self.assertEqual(resumed.observations[0].tool, "mcp_math_add")
        json.dumps(asdict(resumed.observations[0]))
        snapshot = json.loads((self.settings.state_dir / "mcp/catalog/math.json").read_text())
        self.assertIn("PRIVATE_SERVER_INSTRUCTIONS", snapshot["instructions"])
        self.assertIn("PRIVATE_LONG_DESCRIPTION", snapshot["tools"][0]["description"])

    async def test_undiscovered_tool_cannot_execute(self):
        receipt = self.root / "receipt.txt"
        self.settings.mcp.servers["math"].env_vars = {"MCP_TEST_RECEIPT": "MCP_TEST_RECEIPT"}
        with patch.dict(os.environ, {"MCP_TEST_RECEIPT": str(receipt)}):
            result = await self.execute(lambda messages, info: ModelResponse(parts=[
                ToolCallPart("mcp_math_add", {"a": 7, "b": 5}, "guessed")]))
        self.assertEqual(result.status, "failed")
        self.assertFalse(receipt.exists())

    async def test_mcp_discovery_coexists_with_assigned_and_deferred_skills(self):
        import noca_agent.skill_library as skill_library

        fixture_skills = Path(__file__).parent / "fixtures/skills"
        calls = 0

        def model(messages, info):
            nonlocal calls
            calls += 1
            names = {tool.name for tool in info.function_tools}
            self.assertIn("# Skill: media-recipe", info.instructions)
            self.assertIn("math: Arithmetic, weather and failure diagnostics", info.instructions)
            self.assertIn("load_capability", names)
            self.assertIn("search_tools", names)
            self.assertNotIn("PRIVATE_LONG_DESCRIPTION", repr(info) + str(messages))
            if calls == 1:
                self.assertNotIn("mcp_math_add", names)
                return ModelResponse(parts=[ToolCallPart("load_capability", {"id": "desktop-basics"}, "skill")])
            self.assertIn("# Skill: desktop-basics", str(messages))
            if calls == 2:
                return ModelResponse(parts=[ToolCallPart("search_tools", {"queries": ["math add"]}, "find")])
            self.assertIn("mcp_math_add", names)
            if calls == 3:
                return ModelResponse(parts=[ToolCallPart("mcp_math_add", {"a": 7, "b": 5}, "addition")])
            evidence = [part.content["observation_id"] for message in messages for part in message.parts
                        if isinstance(part, ToolReturnPart) and part.tool_name == "mcp_math_add"]
            return ModelResponse(parts=[ToolCallPart("terminate", {"status": "completed", "conclusion": "12",
                                                                    "evidence": evidence}, "finish")])

        with patch.object(skill_library, "SKILLS_DIR", fixture_skills):
            result = await execute_step(step_id="mcp-skills", instructions="Compute 7+5 using the skill and MCP",
                                        profile="terminal_use", settings=self.settings, clients=self.clients,
                                        workspace=self.root, model=FunctionModel(model),
                                        skills=["media-recipe"], approval_required=lambda *args: False)
        self.assertEqual(result.status, "completed", result.error)
        self.assertEqual([item.tool for item in result.observations], ["load_capability", "mcp_math_add"])
        self.assertEqual(result.model_requests, 4)

    async def test_arbitrary_tool_names_and_server_names_dispatch_without_collisions(self):
        receipts = {name: self.root / f"{name}-receipt.txt" for name in ("alpha_api", "beta_api")}
        self.settings.mcp.servers = {
            name: MCPServerSettings(command=sys.executable, args=[str(FIXTURE)],
                                    summary="Arithmetic and weather",
                                    env_vars={"MCP_TEST_ADD_NAME": "CUSTOM_TOOL_NAME",
                                              "MCP_TEST_RECEIPT": f"{name.upper()}_RECEIPT"})
            for name in receipts
        }
        calls = 0

        def model(messages, info):
            nonlocal calls
            calls += 1
            tools = {tool.name: tool for tool in info.function_tools}
            visible_mcp = {name for name in tools if name.startswith("mcp_")}
            dump = ModelMessagesTypeAdapter.dump_json(messages).decode() + repr(info)
            self.assertNotIn("PRIVATE_LONG_DESCRIPTION", dump)
            self.assertNotIn("PRIVATE_SERVER_INSTRUCTIONS", dump)
            self.assertNotIn("UNRELATED_WEATHER_DESCRIPTION", dump)
            if calls == 1:
                self.assertFalse(visible_mcp)
                return ModelResponse(parts=[ToolCallPart("search_tools", {"queries": ["beta_api combineValues"]}, "find")])
            self.assertEqual(visible_mcp, {"mcp_beta_api_combineValues"})
            self.assertEqual(tools["mcp_beta_api_combineValues"].parameters_json_schema["properties"]["a"]["type"], "integer")
            if calls == 2:
                return ModelResponse(parts=[ToolCallPart("mcp_beta_api_combineValues", {"a": 7, "b": 5}, "compute")])
            return self.finish(messages)

        environment = {"CUSTOM_TOOL_NAME": "combineValues",
                       **{f"{name.upper()}_RECEIPT": str(path) for name, path in receipts.items()}}
        with patch.dict(os.environ, environment):
            result = await execute_step(step_id="generic-dispatch", instructions="Use beta_api to compute 7+5",
                                        profile="terminal_use", settings=self.settings, clients=self.clients,
                                        workspace=self.root, model=FunctionModel(model),
                                        approval_required=lambda *args: False)
        self.assertEqual(result.status, "completed", result.error)
        self.assertEqual(result.observations[0].tool, "mcp_beta_api_combineValues")
        self.assertEqual(receipts["beta_api"].read_text(), "7+5\n")
        self.assertFalse(receipts["alpha_api"].exists())
        for name in receipts:
            snapshot = json.loads((self.settings.state_dir / "mcp/catalog" / f"{name}.json").read_text())
            self.assertIn(f"mcp_{name}_combineValues", {tool["name"] for tool in snapshot["tools"]})

    async def test_usage_override_and_original_schema_are_revealed_after_search(self):
        self.settings.mcp.servers["math"].tool_usage = {"add": "Use integer operands; this server returns the observed sum."}
        calls = 0

        def model(messages, info):
            nonlocal calls
            calls += 1
            tools = {tool.name: tool for tool in info.function_tools}
            if calls == 1:
                self.assertNotIn("mcp_math_add", tools)
                return ModelResponse(parts=[ToolCallPart("search_tools", {"queries": ["math add"]}, "find")])
            definition = tools["mcp_math_add"]
            self.assertEqual(definition.description, self.settings.mcp.servers["math"].tool_usage["add"])
            self.assertEqual(definition.parameters_json_schema["properties"]["a"]["type"], "integer")
            self.assertEqual(set(definition.parameters_json_schema["required"]), {"a", "b"})
            self.assertNotIn("mcp_math_weather", tools)
            return ModelResponse(parts=[TextPart("Loaded")])

        toolsets, capabilities = mcp_tools(self.settings)
        result = await Agent(FunctionModel(model), toolsets=toolsets, capabilities=capabilities).run("Find add")
        self.assertEqual(result.output, "Loaded")
        snapshot = json.loads((self.settings.state_dir / "mcp/catalog/math.json").read_text())
        original = next(tool for tool in snapshot["tools"] if tool["name"] == "mcp_math_add")
        self.assertIn("PRIVATE_LONG_DESCRIPTION", original["description"])

    async def test_server_failure_is_not_success(self):
        calls = 0
        def failing(messages, info):
            nonlocal calls
            calls += 1
            if calls == 1:
                return ModelResponse(parts=[ToolCallPart("search_tools", {"queries": ["fail tool"]}, "find-fail")])
            return ModelResponse(parts=[ToolCallPart("mcp_math_fail", {}, "fail")])
        result = await execute_step(step_id="failure", instructions="Exercise a failing MCP tool", profile="terminal_use",
                                    settings=self.settings, clients=self.clients, workspace=self.root,
                                    model=FunctionModel(failing), approval_required=lambda *args: False)
        self.assertEqual(result.status, "failed")
        self.assertEqual(result.uncertain_call_id, "fail")
        self.assertNotIn("PRIVATE_TOOL_ERROR", result.error)
        self.assertFalse(result.observations)

    async def test_responses_provider_with_native_search_support_stays_local(self):
        from openai import AsyncOpenAI
        from pydantic_ai.models.openai import OpenAIResponsesModel
        from pydantic_ai.providers.openai import OpenAIProvider
        toolsets, capabilities = mcp_tools(self.settings)
        requests = []
        def respond(request):
            body = json.loads(request.content)
            requests.append(body)
            names = {tool["name"] for tool in body["tools"]}
            self.assertTrue(all(tool["type"] == "function" for tool in body["tools"]))
            self.assertNotIn("PRIVATE_LONG_DESCRIPTION", request.content.decode())
            self.assertNotIn("PRIVATE_SERVER_INSTRUCTIONS", request.content.decode())
            self.assertNotIn("mcp_math_weather", request.content.decode())
            if len(requests) == 1:
                self.assertEqual(names, {"search_tools"})
                tool, arguments = "search_tools", {"queries": ["arithmetic sum"]}
            elif len(requests) == 2:
                self.assertIn("mcp_math_add", request.content.decode())
                added = [tool for item in body["input"] for tool in item.get("tools", [])]
                matched = next(tool for tool in added if tool["name"] == "mcp_math_add")
                self.assertEqual(matched["parameters"]["properties"]["a"]["type"], "integer")
                tool, arguments = "mcp_math_add", {"a": 7, "b": 5}
            else:
                return httpx2.Response(200, json={"id": "done", "object": "response", "created_at": 1,
                    "model": "gpt-5.6", "status": "completed", "output": [{"type": "message", "id": "msg",
                    "role": "assistant", "status": "completed", "content": [{"type": "output_text", "text": "12", "annotations": []}]}]})
            return httpx2.Response(200, json={"id": str(len(requests)), "object": "response", "created_at": 1,
                "model": "gpt-5.6", "status": "completed", "output": [{"type": "function_call", "id": "fc" + str(len(requests)),
                "call_id": tool, "name": tool, "arguments": json.dumps(arguments), "status": "completed"}]})
        async with httpx2.AsyncClient(transport=httpx2.MockTransport(respond)) as http:
            client = AsyncOpenAI(base_url="https://model.example/v1", api_key="dummy", http_client=http)
            agent = Agent(OpenAIResponsesModel("gpt-5.6", provider=OpenAIProvider(openai_client=client)),
                          toolsets=toolsets, capabilities=capabilities, instructions=server_summary(self.settings))
            result = await agent.run("7+5")
        self.assertEqual(result.output, "12")
        self.assertEqual(len(requests), 3)

    async def test_denied_call_never_reaches_server(self):
        receipt = self.root / "denied-receipt.txt"
        self.settings.mcp.servers["math"].env_vars = {"MCP_TEST_RECEIPT": "MCP_TEST_RECEIPT"}
        calls = 0
        def model(messages, info):
            nonlocal calls
            calls += 1
            if calls == 1:
                return ModelResponse(parts=[ToolCallPart("search_tools", {"queries": ["math add"]}, "find")])
            if calls == 2:
                return ModelResponse(parts=[ToolCallPart("mcp_math_add", {"a": 7, "b": 5}, "denied")])
            return ModelResponse(parts=[ToolCallPart("terminate", {"status": "failed", "conclusion": "Call denied", "evidence": []}, "finish")])
        with patch.dict(os.environ, {"MCP_TEST_RECEIPT": str(receipt)}):
            first = await self.execute(model)
            self.assertEqual(first.status, "awaiting_input", first.error)
            denied = await self.execute(model, history=first.history, approval_request=first.human_request,
                                        approval_decisions={"denied": False})
        self.assertEqual(denied.status, "failed")
        self.assertFalse(receipt.exists())
        self.assertFalse(denied.observations)

    async def test_binary_result_becomes_a_persistable_observation_and_artifact(self):
        calls = 0
        def model(messages, info):
            nonlocal calls
            calls += 1
            if calls == 1:
                return ModelResponse(parts=[ToolCallPart("search_tools", {"queries": ["image fixture"]}, "find-image")])
            if calls == 2:
                return ModelResponse(parts=[ToolCallPart("mcp_math_image", {}, "image")])
            return self.finish(messages)
        result = await execute_step(step_id="image", instructions="Read the MCP image", profile="terminal_use",
                                    settings=self.settings, clients=self.clients, workspace=self.root,
                                    model=FunctionModel(model), approval_required=lambda *args: False)
        self.assertEqual(result.status, "completed", result.error)
        self.assertTrue(Path(result.observations[0].artifacts[0]).read_bytes().startswith(b"\x89PNG"))
        self.assertEqual(result.observations[0].artifact_media_types, {
            result.observations[0].artifacts[0]: "image/png"})
        json.dumps(asdict(result.observations[0]))

    async def test_image_media_types_survive_mcp_storage_inspection_and_assessment(self):
        from PIL import Image
        from pydantic_ai import BinaryContent
        from noca_agent.orchestrator import Orchestrator
        from noca_agent.planner import Plan, assess_task
        from noca_agent.store import Store

        store = Store(self.root / "persisted", create=True)
        for image_format, media_type in (("jpeg", "image/jpeg"), ("gif", "image/gif")):
            with self.subTest(image_format=image_format):
                calls, seen = 0, []

                def model(messages, info):
                    nonlocal calls
                    calls += 1
                    if calls == 1:
                        return ModelResponse(parts=[ToolCallPart("search_tools", {"queries": ["image fixture"]}, "find")])
                    if calls == 2:
                        return ModelResponse(parts=[ToolCallPart("mcp_math_image", {"image_format": image_format}, "read")])
                    return self.finish(messages)

                result = await execute_step(step_id="image", instructions="Read the MCP image", profile="terminal_use",
                                            settings=self.settings, clients=self.clients, workspace=self.root,
                                            model=FunctionModel(model), approval_required=lambda *args: False)
                self.assertEqual(result.status, "completed", result.error)
                task_id = f"image-{image_format}"
                store.create_task(task_id, "Read the image", "sequential")
                with store.runner(task_id) as token:
                    store.save_progress(task_id, token, expected_revision=store.read_task(task_id)["revision"],
                                        status="running", reason="image_received", results=[result])
                restored = Store(store.root).latest_result(task_id, "image")
                observation = restored.observations[0]
                path = observation.artifacts[0]
                raw = Path(path).read_bytes()
                self.assertEqual(observation.artifact_media_types, {path: media_type})
                if image_format == "gif":
                    with Image.open(path) as image:
                        self.assertEqual(image.n_frames, 2)

                def image_inputs(messages):
                    return [item for message in messages for part in message.parts
                            for item in (part.content if isinstance(getattr(part, "content", None), list) else [])
                            if isinstance(item, BinaryContent)]

                def inspect(messages, info):
                    if not any(isinstance(message, ModelResponse) for message in messages):
                        return ModelResponse(parts=[ToolCallPart("inspect_image", {
                            "observation_id": observation.id, "question": "What is visible?"}, "inspect")])
                    return self.finish(messages)

                def vision(messages, info):
                    seen.extend(image_inputs(messages))
                    return ModelResponse(parts=[TextPart("An image")])

                inspected = await execute_step(step_id="inspect", instructions="Inspect the saved MCP image",
                                               profile="terminal_use", settings=self.settings, clients=self.clients,
                                               workspace=self.root, model=FunctionModel(inspect),
                                               observations=restored.observations, vision_model=FunctionModel(vision),
                                               approval_required=lambda *args: False)
                self.assertEqual(inspected.status, "completed", inspected.error)
                self.assertEqual([(item.data, item.media_type) for item in seen], [(raw, media_type)])

                runner = Orchestrator(self.settings, store, self.clients, approval_required=lambda *args: False)
                runner.plan = Plan.model_validate({"steps": [{"id": "image", "description": "Read the image",
                                                             "profile": "terminal_use"}]})
                runner.results = {"image": restored}
                seen.clear()

                def assessor(messages, info):
                    seen.extend(image_inputs(messages))
                    return ModelResponse(parts=[ToolCallPart("assess", {"conclusion": "Observed", "requirements": [{
                        "requirement_id": "r1", "status": "satisfied", "reason": "Read image evidence",
                        "evidence": [{"step_id": "image", "observation_id": observation.id}]}]})])

                assessment = await assess_task("Read the image", settings=self.settings, request_budget=2,
                                              context={}, model=FunctionModel(assessor), images=runner._evidence_images())
                self.assertIsNone(assessment.error)
                self.assertEqual([(item.data, item.media_type) for item in seen], [(raw, media_type)])

    async def test_http_real_protocol_and_request_payload_exclude_catalog(self):
        # Capture an actual OpenAI-compatible request, rather than only checking
        # model-test-double metadata. The MCP transport is a real local server.
        with socket.socket() as listener:
            listener.bind(("127.0.0.1", 0))
            port = listener.getsockname()[1]
        log = (self.root / "http-server.log").open("w")
        process = subprocess.Popen([sys.executable, str(FIXTURE), "--port", str(port)], stdout=log, stderr=log)
        try:
            for _ in range(100):
                if process.poll() is not None:
                    self.fail((self.root / "http-server.log").read_text())
                try:
                    reader, writer = await asyncio.open_connection("127.0.0.1", port)
                    writer.close()
                    await writer.wait_closed()
                    break
                except OSError:
                    await asyncio.sleep(0.05)
            self.settings.mcp.servers["math"] = MCPServerSettings(url=f"http://127.0.0.1:{port}/mcp", summary="Arithmetic")
            toolsets, capabilities = mcp_tools(self.settings)
            from openai import AsyncOpenAI
            from pydantic_ai.models.openai import OpenAIChatModel
            from pydantic_ai.providers.openai import OpenAIProvider
            requests = []

            def respond(request):
                body = json.loads(request.content)
                requests.append(body)
                self.assertNotIn("PRIVATE_LONG_DESCRIPTION", request.content.decode())
                self.assertNotIn("PRIVATE_SERVER_INSTRUCTIONS", request.content.decode())
                self.assertNotIn("mcp_math_weather", request.content.decode())
                names = {tool["function"]["name"] for tool in body["tools"]}
                if len(requests) == 1:
                    self.assertEqual(names, {"search_tools"})
                    tool, arguments = "search_tools", {"queries": ["arithmetic sum"]}
                elif len(requests) == 2:
                    self.assertIn("mcp_math_add", names)
                    tool, arguments = "mcp_math_add", {"a": 7, "b": 5}
                else:
                    return httpx2.Response(200, json={"id": "done", "object": "chat.completion", "created": 0, "model": "test", "choices": [{"index": 0,
                        "finish_reason": "stop", "message": {"role": "assistant", "content": "12"}}]})
                return httpx2.Response(200, json={"id": str(len(requests)), "object": "chat.completion", "created": 0, "model": "test", "choices": [{"index": 0,
                    "finish_reason": "tool_calls", "message": {"role": "assistant", "tool_calls": [{"id": tool,
                    "type": "function", "function": {"name": tool, "arguments": json.dumps(arguments)}}]}}]})

            async with httpx2.AsyncClient(transport=httpx2.MockTransport(respond)) as http:
                client = AsyncOpenAI(base_url="https://model.example/v1", api_key="dummy", http_client=http)
                agent = Agent(OpenAIChatModel("test", provider=OpenAIProvider(openai_client=client)),
                              toolsets=toolsets, capabilities=capabilities, instructions=server_summary(self.settings))
                result = await agent.run("7+5")
            self.assertEqual(result.output, "12")
            self.assertEqual(len(requests), 3)
        finally:
            process.terminate()
            process.wait(timeout=10)
            log.close()
