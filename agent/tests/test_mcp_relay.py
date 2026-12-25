# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

from tests.fixtures.credential_backend import install_unit_credential_backend, credential_environment

import asyncio
from contextlib import asynccontextmanager
import json
import os
from pathlib import Path
import signal
import sys
import tempfile
import unittest
from unittest.mock import patch
from uuid import uuid4

from noca_agent.config import Settings
from noca_agent.mcp import MCPConnectionError, MCPEnvironmentError, check_server, server_toolset
from noca_agent.mcp_oauth import PrivateOAuthStore, login_server, logout_server
from noca_agent.mcp_relay import FrameWriter, host_bridge, private_socket, read_frame
from noca_agent.mcp_authorization import AuthorizationGate, fingerprint
from noca_agent.mcp_authorization_store import AuthorizationStore
from noca_agent.mcp_relay_identity import RuntimeIdentity
from noca_agent.mcp_relay_protocol import CALL_META
from noca_agent.mcp_relay_transport import runtime_identity
from tests.fixtures.oauth_server import oauth_server
from tests.fixtures.linux_runtime import capability_free_source
from tests.test_mcp_oauth import browser_visit
from tests.test_mcp import rejected_http_server

FIXTURE = Path(__file__).parent / "fixtures/mcp_server.py"


install_unit_credential_backend()


@asynccontextmanager
async def relay(settings, names, root):
    socket = root / "relay" / "socket"
    store = AuthorizationStore(root / "host.yaml")
    epoch = store.relay_start("test", "instance", names)
    created = store.scope("test", uuid4().hex, {name: fingerprint(server) for name, server in settings.mcp.servers.items()})
    identity = RuntimeIdentity(created["scope"], created["broker_key"])
    store.bind(identity.manifest())
    token = runtime_identity.set(identity)
    # Use the production entry point. Only source ownership checks are waived
    # in a development install; image qualification must keep them enabled.
    command = [sys.executable, "-I", "-m", "noca_agent.mcp_relay"]
    if not os.environ.get("NOCA_TEST_IMMUTABLE_RUNTIME"):
        command = [sys.executable, "-I", "-c", "from unittest.mock import patch; "
                   "from noca_agent.mcp_relay import main; "
                   "patch('noca_agent.mcp_relay_identity.immutable_path').start(); "
                   "raise SystemExit(main())"]
    process = await asyncio.create_subprocess_exec(
        *command, "listen", "--socket", str(socket),
        *(argument for name in names for argument in ("--server", name)),
        stdin=asyncio.subprocess.PIPE, stdout=asyncio.subprocess.PIPE, stderr=asyncio.subprocess.PIPE,
        limit=16*1024*1024)
    ready = asyncio.Event()
    bridge = asyncio.create_task(host_bridge(settings, names, process.stdout, process.stdin, store=store, on_ready=ready.set))
    try:
        await asyncio.wait_for(ready.wait(), 10)
        # Only the routes are available to the sandbox. Remove host env secrets
        # from each connector's process environment to exercise the boundary.
        routed = Settings(mcp={"registry_file": root / "sandbox.yaml", "servers": {
            name: {"relay": {"socket": str(socket), "server": name}} for name in names}})
        yield routed, socket, store
    finally:
        process.stdin.close()
        await asyncio.wait_for(process.wait(), 10)
        await asyncio.wait_for(bridge, 10)
        store.relay_touch("test", epoch, stop=True)
        runtime_identity.reset(token)
        if process.returncode:
            raise AssertionError((await process.stderr.read()).decode())


async def approved_call(source, settings, store, tool, arguments):
    identity = runtime_identity.get()
    with store.connection() as db:
        scope = store.active_scope(db, identity.scope)
    call = {"call_id": uuid4().hex, "tool": "mcp_math_" + tool, "args": arguments,
            "step_id": "step", "profile": "terminal_use"}
    request = uuid4().hex
    AuthorizationGate(store, lambda: settings).prepare(identity.scope, scope, request, [call])
    store.decide("test", scope["task"], request, "approve", [call])
    return await source.client.call_tool_mcp(tool, arguments, meta={CALL_META: {"call_id": call["call_id"]}})


@unittest.skipUnless(sys.platform == "linux", "Kernel peer credentials run in the Linux sandbox image")
class MCPRelayTests(unittest.IsolatedAsyncioTestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name).resolve()

    async def test_secure_launch_binds_helper_peer_and_completes_discovery(self):
        settings = Settings(mcp={"servers": {"math": {
            "command": sys.executable, "args": [str(FIXTURE)]}}})
        async with relay(settings, {"math"}, self.root) as (routed, _, store):
            created = store.scope("test", "protected-check", {
                "math": fingerprint(settings.mcp.servers["math"])}, kind="discovery")
            source = '''
import json, os, sys
from types import SimpleNamespace
from unittest.mock import patch
from noca_agent.config import Settings
from noca_agent.mcp_secure_launch import launch
if not os.environ.get("NOCA_TEST_IMMUTABLE_RUNTIME"):
    patch("noca_agent.mcp_relay_identity.immutable_path").start()
settings = Settings.model_validate_json(sys.argv[1])
arguments = SimpleNamespace(**json.loads(sys.argv[2]))
print(json.dumps(launch(settings, arguments)), flush=True)
'''
            log = self.root / "protected.log"
            process = await asyncio.create_subprocess_exec(
                sys.executable, "-I", "-c", capability_free_source(source), routed.model_dump_json(), json.dumps({
                    "scope_id": created["scope"], "broker_key": created["broker_key"],
                    "log_file": str(log), "operation": "mcp-check", "server": "math"}),
                stdout=asyncio.subprocess.PIPE, stderr=asyncio.subprocess.PIPE)
            stdout, stderr = await asyncio.wait_for(process.communicate(), 15)
            if process.returncode:
                diagnostics = stderr.decode()
                if log.exists():
                    diagnostics += log.read_text()
                self.fail(f"Protected launch exited with status {process.returncode}:\n{diagnostics}")
            bootstrap = json.loads(stdout)
            identity = bootstrap["identity"]
            self.assertEqual(identity["runtime_pid"], bootstrap["pid"])
            self.assertNotEqual(identity["pid"], bootstrap["pid"])
            store.bind(identity)
            try:
                async with asyncio.timeout(20):
                    while (outcome := store.launch_outcome(created["scope"])) is None:
                        await asyncio.sleep(.05)
                self.assertTrue(outcome["ok"], log.read_text())
                self.assertEqual(outcome["data"]["tool_count"], 4)
            finally:
                # The launcher detached the task; stop it if an assertion fails.
                for pid in (identity["runtime_pid"], identity["pid"]):
                    try:
                        os.kill(pid, signal.SIGKILL)
                    except ProcessLookupError:
                        pass

    async def test_stdio_catalog_calls_images_and_concurrent_sessions_pass_unchanged(self):
        receipt = self.root / "receipts"
        settings = Settings(mcp={"servers": {"math": {"command": sys.executable,
            "args": [str(FIXTURE)], "env_vars": {"MCP_TEST_RECEIPT": "HOST_RECEIPT"}}}})
        with patch.dict(os.environ, {"HOST_RECEIPT": str(receipt)}):
            async with relay(settings, {"math"}, self.root) as (routed, socket, store):
                async def call(a):
                    source = server_toolset("math", routed.mcp.servers["math"], routed)
                    async with source:
                        tools = await source.list_tools()
                        self.assertEqual({tool.name for tool in tools}, {"add", "weather", "image", "fail"})
                        result = await approved_call(source, settings, store, "add", {"a": a, "b": 23})
                        image = await approved_call(source, settings, store, "image", {"image_format": "jpeg"})
                        self.assertEqual(image.content[0].mime_type, "image/jpeg")
                        return json.loads(result.content[0].text)
                self.assertEqual(await asyncio.gather(call(19), call(1)), [{"sum": 42}, {"sum": 24}])
                self.assertEqual(socket.stat().st_mode & 0o777, 0o600)
                self.assertEqual(socket.parent.stat().st_mode & 0o777, 0o700)
        self.assertCountEqual(receipt.read_text().splitlines(), ["19+23", "1+23"])
        self.assertFalse(socket.exists())

    async def test_oauth_cache_refresh_and_logout_stay_on_host(self):
        with oauth_server() as (endpoint, state):
            settings = Settings(mcp={"registry_file": self.root / "host.yaml", "servers": {
                "docs": {"url": endpoint, "oauth": {"client_id": "custom-client"}}}})
            with patch("noca_agent.mcp_oauth.open_browser", side_effect=browser_visit):
                await login_server(settings, "docs", timeout=15)
            store = PrivateOAuthStore(settings, "docs", settings.mcp.servers["docs"])
            await store.put(endpoint + "/token_expiry", {"expires_at": 1}, collection="mcp-oauth-token-expiry")
            async with relay(settings, {"docs"}, self.root) as (routed, socket, _):
                with patch("noca_agent.mcp_oauth.open_browser", side_effect=AssertionError("relay opened a browser")):
                    self.assertEqual((await check_server(routed, "docs"))["tool_count"], 1)
                    self.assertEqual(state["refreshes"], 1)
                    self.assertFalse((socket.parent / "auth").exists())
                    self.assertIsNone(routed.mcp.servers["docs"].oauth)
                    logout_server(settings, "docs")
                    with self.assertRaises(MCPConnectionError) as caught:
                        await check_server(routed, "docs")
                    self.assertEqual(caught.exception.code, "mcp_auth_required")

    async def test_missing_host_environment_does_not_break_healthy_sessions(self):
        settings = Settings(mcp={"servers": {
            "healthy": {"command": sys.executable, "args": [str(FIXTURE)]},
            "broken": {"url": "https://example.invalid/mcp", "headers_env": {"Authorization": "ABSENT_RELAY_ENV"}}}})
        with patch.dict(os.environ, credential_environment(), clear=True):
            async with relay(settings, {"healthy", "broken"}, self.root) as (routed, _, _store):
                results = await asyncio.gather(check_server(routed, "healthy"), check_server(routed, "broken"), return_exceptions=True)
                self.assertEqual(results[0]["tool_count"], 4)
                self.assertIsInstance(results[1], MCPEnvironmentError)
                self.assertEqual(results[1].code, "mcp_environment_missing")
                self.assertEqual(results[1].variable, "ABSENT_RELAY_ENV")

    async def test_http_failure_diagnoses_survive_the_relay_without_private_details(self):
        for status, code in ((401, "mcp_auth_required"), (403, "mcp_access_denied"),
                             (404, "mcp_endpoint_not_found"), (500, "mcp_http_error")):
            with rejected_http_server(status) as endpoint:
                settings = Settings(mcp={"servers": {"docs": {"url": endpoint}}})
                async with relay(settings, {"docs"}, self.root) as (routed, _, _store):
                    with self.assertRaises(MCPConnectionError) as caught:
                        await check_server(routed, "docs")
                    self.assertEqual(caught.exception.code, code)
                    self.assertNotIn("PRIVATE_AUTH_RESPONSE", str(caught.exception))

    async def test_unavailable_relay_returns_actionable_error(self):
        settings = Settings(mcp={"servers": {"docs": {"command": sys.executable,
            "args": ["-m", "noca_agent.mcp_relay", "connect", "--socket", str(self.root / "missing"), "--server", "docs"]}}})
        with self.assertRaises(MCPConnectionError) as caught:
            await check_server(settings, "docs")
        self.assertEqual(caught.exception.code, "mcp_relay_unavailable")

    async def test_private_socket_rejects_linked_ancestors_and_other_listener(self):
        directory = self.root / "private"
        directory.mkdir(mode=0o700)
        linked = self.root / "linked"
        linked.symlink_to(directory, target_is_directory=True)
        with self.assertRaises(ValueError):
            async with private_socket(linked / "socket", lambda *_: None):
                self.fail("linked socket accepted")
        async with private_socket(directory / "socket", lambda *_: None):
            with self.assertRaises(BlockingIOError):
                async with private_socket(directory / "socket", lambda *_: None):
                    self.fail("second listener replaced a live socket")

    async def test_removed_registration_and_unknown_server_are_denied(self):
        settings = Settings(mcp={"servers": {"math": {"command": sys.executable, "args": [str(FIXTURE)]}}})
        async with relay(settings, {"math", "unknown"}, self.root) as (routed, _, _store):
            with self.assertRaises(MCPConnectionError) as caught:
                await check_server(routed, "unknown")
            self.assertEqual(caught.exception.code, "mcp_relay_scope_changed")
            self.assertEqual((await check_server(routed, "math"))["tool_count"], 4)
            settings.mcp.servers.pop("math")
            with self.assertRaises(MCPConnectionError) as caught:
                await check_server(routed, "math")
            self.assertEqual(caught.exception.code, "mcp_relay_scope_changed")

    async def test_blocked_session_cannot_backpressure_other_servers(self):
        settings = Settings(mcp={"servers": {name: {"command": sys.executable} for name in ("slow", "healthy")}})
        store = AuthorizationStore(self.root / "host.yaml")
        store.relay_start("test", "instance", settings.mcp.servers)
        created = store.scope("test", "task", {name: fingerprint(server) for name, server in settings.mcp.servers.items()})
        identity = RuntimeIdentity(created["scope"], created["broker_key"])
        store.bind(identity.manifest())

        async def session(_settings, name, incoming, outgoing, *_gate):
            if name == "slow":
                await asyncio.Event().wait()
            else:
                message = (await incoming.get())["message"]
                await outgoing.send({"op": "rpc", "message": {"jsonrpc": "2.0", "id": message["id"], "result": {"ok": True}}})

        bridges = []
        async def serve(reader, writer):
            task = asyncio.create_task(host_bridge(settings, {"slow", "healthy"}, reader, writer, store=store))
            bridges.append(task)
            try:
                await task
            finally:
                writer.close()
                await writer.wait_closed()

        with patch("noca_agent.mcp_relay.host_session", side_effect=session):
            server = await asyncio.start_server(serve, "127.0.0.1", 0)
            async with server:
                reader, writer = await asyncio.open_connection("127.0.0.1", server.sockets[0].getsockname()[1])
                outgoing = FrameWriter(writer)
                try:
                    peer = {"pid": os.getpid(), "uid": os.getuid()}
                    blocked, fast = "a" * 32, "b" * 32
                    await outgoing.send(op="open", channel=blocked, peer=peer, auth=identity.sign(blocked, {"op": "open", "server": "slow"}))
                    for request_id in range(20):
                        await outgoing.send(op="message", channel=blocked, auth=identity.sign(blocked, {"op": "rpc", "message": {"jsonrpc": "2.0", "id": request_id, "method": "ping"}}))
                    await outgoing.send(op="open", channel=fast, peer=peer, auth=identity.sign(fast, {"op": "open", "server": "healthy"}))
                    await outgoing.send(op="message", channel=fast, auth=identity.sign(fast, {"op": "rpc", "message": {"jsonrpc": "2.0", "id": 42, "method": "ping"}}))
                    frames = []
                    async with asyncio.timeout(5):
                        while True:
                            frame = await read_frame(reader)
                            payload = frame.get("message", {}).get("auth", {}).get("body", {}).get("payload", {})
                            frames.append(payload)
                            if frame.get("channel") == fast and payload.get("op") == "rpc":
                                break
                    self.assertTrue(any(frame.get("code") == "mcp_relay_busy" for frame in frames))
                    self.assertEqual(frames[-1]["message"]["result"], {"ok": True})
                finally:
                    writer.close()
                    await writer.wait_closed()
                    await asyncio.gather(*bridges)
