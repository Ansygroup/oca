# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

from tests.fixtures.credential_backend import install_unit_credential_backend

import copy
import asyncio
import json
import os
from pathlib import Path
import tempfile
import unittest
from concurrent.futures import ThreadPoolExecutor

from noca_agent.config import MCPServerSettings, Settings
from noca_agent.mcp_authorization import AuthorizationGate, fingerprint
from noca_agent.mcp_authorization_store import AuthorizationStore
from noca_agent.mcp_relay_identity import RuntimeIdentity
from noca_agent.mcp_relay_protocol import CALL_META, RelayError, digest, public_key, strict_json, verify
from noca_agent.mcp_relay_protocol import VERSION, canonical, sign
from noca_agent.mcp_relay_transport import RelayConnection
from noca_agent.mcp_relay_transport import wire_message
from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey


install_unit_credential_backend()


@unittest.skipUnless(hasattr(os, "getuid"), "POSIX runtime identity fixture required")
class AuthorizationTests(unittest.TestCase):
    def test_each_credential_reference_change_invalidates_authorization(self):
        """Bind approvals to authorization, named-header and stdio reference generations."""
        from test_credentials import REF
        replacement = REF[:-32] + "d" * 32
        for field, transport, first, second in (
                ("authorization_ref", {"url": "https://example.invalid/mcp"}, REF, replacement),
                ("headers_ref", {"url": "https://example.invalid/mcp"}, {"X-Key": REF}, {"X-Key": replacement}),
                ("env_ref", {"command": "python"}, {"TOKEN": REF}, {"TOKEN": replacement})):
            with self.subTest(field=field):
                server = MCPServerSettings(**transport, **{field: first})
                self.settings.mcp.servers["math"] = server
                binding = fingerprint(server)
                scope = {"servers": {"math": binding}}
                self.gate.registration(scope, "math")
                setattr(server, field, second)
                self.assertNotEqual(fingerprint(server), binding)
                with self.assertRaisesRegex(RelayError, "mcp_relay_scope_changed"):
                    self.gate.registration(scope, "math")

    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name).resolve()
        self.settings = Settings(mcp={"registry_file": self.root / "servers.yaml", "servers": {
            "math": {"command": "python3", "args": ["fixture.py"]}}})
        self.store = AuthorizationStore(self.settings.mcp.registry_file)
        self.store.relay_start("sandbox", "instance", ["math"])
        self.binding = fingerprint(self.settings.mcp.servers["math"])
        created = self.store.scope("sandbox", "task", {"math": self.binding})
        self.scope_id = created["scope"]
        self.channel = "a" * 32
        self.identity = RuntimeIdentity(self.scope_id, created["broker_key"])
        self.store.bind(self.identity.manifest())
        with self.store.connection() as db:
            self.scope = self.store.active_scope(db, self.scope_id)
        self.gate = AuthorizationGate(self.store, lambda: self.settings)
        self.gate.catalog(self.scope, "math", [{"name": "add", "inputSchema": {
            "type": "object", "properties": {"a": {"type": "integer"}, "b": {"type": "integer"}},
            "required": ["a", "b"], "additionalProperties": False}}])
        self.call = {"call_id": "logical-call", "tool": "mcp_math_add", "args": {"a": 19, "b": 23},
                     "step_id": "step", "profile": "terminal_use"}
        self.gate.prepare(self.scope_id, self.scope, "approval", [self.call])
        self.rpc = {"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": {
            "name": "add", "arguments": self.call["args"], "_meta": {CALL_META: {"call_id": self.call["call_id"]}}}}

    def approve(self):
        self.store.decide("sandbox", "task", "approval", "approve", [self.call])

    def test_pending_or_sandbox_claim_of_approval_is_insufficient(self):
        with self.assertRaisesRegex(RelayError, "approval_required"):
            self.gate.authorize(self.scope_id, self.scope, "math", self.rpc)
        forged = copy.deepcopy(self.rpc)
        forged["params"]["_meta"][CALL_META]["approved"] = True
        with self.assertRaisesRegex(RelayError, "approval_required"):
            self.gate.authorize(self.scope_id, self.scope, "math", forged)

    def test_approved_arguments_and_registration_are_immutable(self):
        self.approve()
        changed = copy.deepcopy(self.rpc)
        changed["params"]["arguments"]["b"] = 100
        with self.assertRaisesRegex(RelayError, "approval_required"):
            self.gate.authorize(self.scope_id, self.scope, "math", changed)
        self.settings.mcp.servers["math"].args = ["different.py"]
        with self.assertRaisesRegex(RelayError, "scope_changed"):
            self.gate.authorize(self.scope_id, self.scope, "math", self.rpc)

    def test_parallel_claim_dispatches_once_and_unknown_outcomes_are_not_retried(self):
        self.approve()
        def claim(_):
            try:
                return self.gate.authorize(self.scope_id, self.scope, "math", self.rpc)[0]
            except RelayError:
                return None
        with ThreadPoolExecutor(max_workers=8) as pool:
            claimed = list(pool.map(claim, range(8)))
        keys = [value for value in claimed if value]
        self.assertEqual(len(keys), 1)
        self.store.outcome(keys[0])
        with self.assertRaisesRegex(RelayError, "outcome_unknown"):
            self.gate.authorize(self.scope_id, self.scope, "math", self.rpc)
        self.approve()
        with self.assertRaisesRegex(RelayError, "outcome_unknown"):
            self.gate.authorize(self.scope_id, self.scope, "math", self.rpc)

    def test_completed_retry_returns_same_outcome_and_strips_internal_metadata(self):
        self.approve()
        key, saved, forwarded = self.gate.authorize(self.scope_id, self.scope, "math", self.rpc)
        self.assertIsNone(saved)
        self.assertNotIn("_meta", forwarded["params"])
        result = {"jsonrpc": "2.0", "id": 1, "result": {"content": [{"type": "text", "text": "42"}]}}
        self.store.outcome(key, result)
        self.approve()
        self.assertEqual(self.gate.authorize(self.scope_id, self.scope, "math", self.rpc)[1], result)

    def test_signature_peer_identity_generation_and_nonce_are_checked(self):
        payload = {"op": "open", "server": "math"}
        proof = self.identity.sign(self.channel, payload)
        self.store.authenticate(proof, peer={"pid": os.getpid(), "uid": os.getuid()})
        with self.assertRaisesRegex(RelayError, "replayed"):
            self.store.authenticate(proof)
        proof = self.identity.sign(self.channel, payload)
        with self.assertRaisesRegex(RelayError, "access_denied"):
            self.store.authenticate(proof, peer={"pid": os.getpid()+1, "uid": os.getuid()})
        rogue = RuntimeIdentity(self.scope_id, public_key(self.store.signer))
        rogue.generation = self.identity.generation
        with self.assertRaisesRegex(RelayError, "access_denied"):
            self.store.authenticate(rogue.sign(self.channel, payload))
        proof = self.identity.sign(self.channel, payload)
        proof["body"]["payload"]["server"] = "other"
        with self.assertRaisesRegex(RelayError, "access_denied"):
            self.store.authenticate(proof)

    def test_unimplemented_protocol_methods_and_external_schema_refs_are_denied(self):
        for method in ("resources/read", "prompts/get", "sampling/createMessage", "tasks/get", "unknown"):
            with self.assertRaisesRegex(RelayError, "method_denied"):
                self.gate.authorize(self.scope_id, self.scope, "math", {"method": method})
        with self.assertRaisesRegex(RelayError, "schema_unsupported"):
            self.gate.catalog(self.scope, "math", [{"name": "bad", "inputSchema": {"$ref": "https://example.invalid/schema"}}])

    def test_host_snapshot_mismatch_cannot_approve_and_payloads_are_encrypted(self):
        changed = copy.deepcopy(self.call)
        changed["args"]["b"] = 99
        with self.assertRaisesRegex(RelayError, "approval_changed"):
            self.store.decide("sandbox", "task", "approval", "approve", [changed])
        self.assertNotIn(b"mcp_math_add", self.store.path.read_bytes())
        self.assertNotIn(b"logical-call", self.store.path.read_bytes())

    def test_revocation_closes_existing_sessions(self):
        self.approve()
        self.store.revoke("sandbox", "task")
        with self.assertRaisesRegex(RelayError, "access_denied"):
            self.store.authenticate(self.identity.sign(self.channel, {"op": "rpc", "message": self.rpc}))

    def test_duplicate_keys_and_nonfinite_numbers_are_rejected(self):
        for value in ('{"a":1,"a":2}', '{"a":NaN}', '{"a":Infinity}'):
            with self.assertRaises(ValueError):
                strict_json(value)

    def test_unapproved_metadata_task_execution_and_schema_changes_are_denied(self):
        self.approve()
        changed = copy.deepcopy(self.rpc)
        changed["params"]["_meta"]["resource"] = "other-document"
        with self.assertRaisesRegex(RelayError, "method_denied"):
            self.gate.authorize(self.scope_id, self.scope, "math", changed)
        changed = copy.deepcopy(self.rpc)
        changed["params"]["task"] = {"ttl": 1000}
        with self.assertRaisesRegex(RelayError, "method_denied"):
            self.gate.authorize(self.scope_id, self.scope, "math", changed)
        self.gate.catalog(self.scope, "math", [{"name": "add", "inputSchema": {"type": "object"}}])
        with self.assertRaisesRegex(RelayError, "approval_required"):
            self.gate.authorize(self.scope_id, self.scope, "math", self.rpc)

    def test_parallel_store_initialization_is_atomic_and_ciphertexts_cannot_move(self):
        registry = self.root / "other" / "servers.yaml"
        with ThreadPoolExecutor(max_workers=8) as pool:
            stores = list(pool.map(lambda _: AuthorizationStore(registry), range(8)))
        self.assertEqual(len({public_key(store.signer) for store in stores}), 1)
        with self.store.connection() as db:
            encrypted = db.execute("SELECT payload FROM records WHERE kind='batch'").fetchone()[0]
            db.execute("INSERT INTO records VALUES('batch','forged',?)", (encrypted,))
        with self.store.connection() as db:
            with self.assertRaisesRegex(RelayError, "store_corrupt"):
                self.store.get(db, "batch", "forged")

    def test_required_sdk_protocol_metadata_is_bound_to_the_approved_catalog(self):
        from noca_agent.mcp_authorization import PROTOCOL_VERSION_META_KEY, CLIENT_INFO_META_KEY
        metadata = {PROTOCOL_VERSION_META_KEY: "2026-07-28", CLIENT_INFO_META_KEY: {"name": "test", "version": "1"}}
        self.gate.catalog(self.scope, "math", [{"name": "add", "inputSchema": {"type": "object"}}], metadata)
        call = {**self.call, "call_id": "modern-call"}
        self.gate.prepare(self.scope_id, self.scope, "modern-approval", [call])
        self.store.decide("sandbox", "task", "modern-approval", "approve", [call])
        rpc = copy.deepcopy(self.rpc)
        rpc["params"]["_meta"] = {**metadata, CALL_META: {"call_id": "modern-call"}}
        changed = copy.deepcopy(rpc)
        changed["params"]["_meta"][CLIENT_INFO_META_KEY]["name"] = "other-client"
        with self.assertRaisesRegex(RelayError, "approval_required"):
            self.gate.authorize(self.scope_id, self.scope, "math", changed)
        _, saved, forwarded = self.gate.authorize(self.scope_id, self.scope, "math", rpc)
        self.assertIsNone(saved)
        self.assertEqual(forwarded["params"]["_meta"], metadata)


class ResponseProofTests(unittest.IsolatedAsyncioTestCase):
    async def test_sdk_tracing_is_removed_but_unapproved_metadata_is_not_silently_accepted(self):
        from mcp import types
        from pydantic import TypeAdapter
        value = {"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": {
            "name": "add", "arguments": {"a": 19, "b": 23}, "_meta": {
                CALL_META: {"call_id": "call"}, "traceparent": "local-trace", "tracestate": "local-state", "resource": "unapproved"}}}
        message = TypeAdapter(types.JSONRPCMessage).validate_python(value)
        metadata = wire_message(message)["params"]["_meta"]
        self.assertEqual(metadata, {CALL_META: {"call_id": "call"}, "resource": "unapproved"})

    async def test_fake_broker_and_replayed_responses_are_rejected(self):
        broker = Ed25519PrivateKey.generate()
        identity = RuntimeIdentity("a" * 64, public_key(broker))
        connection = RelayConnection("unused", identity)
        connection.reader = asyncio.StreamReader()
        body = {"version": VERSION, "scope": identity.scope, "generation": identity.generation,
                "channel": connection.channel, "sequence": 1, "payload": {"op": "opened"}}
        valid = canonical({"auth": sign(broker, body)}) + b"\n"
        connection.reader.feed_data(valid)
        self.assertEqual(await connection.receive(), {"op": "opened"})
        connection.reader.feed_data(valid)
        with self.assertRaisesRegex(RelayError, "access_denied"):
            await connection.receive()
        body["sequence"] = 2
        forged = canonical({"auth": sign(Ed25519PrivateKey.generate(), body)}) + b"\n"
        connection.reader.feed_data(forged)
        with self.assertRaisesRegex(RelayError, "access_denied"):
            await connection.receive()
        body["generation"] = "c" * 32
        connection.reader.feed_data(canonical({"auth": sign(broker, body)}) + b"\n")
        with self.assertRaisesRegex(RelayError, "access_denied"):
            await connection.receive()


if __name__ == "__main__":
    unittest.main()
