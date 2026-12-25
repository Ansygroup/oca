# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

import asyncio
import base64
import hashlib
from pathlib import Path
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import AsyncMock, patch

from pydantic_ai import ModelRetry
from noca_agent import transfer as module


class TransferTests(unittest.IsolatedAsyncioTestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name).resolve()
        self.calls = []
        self.received = {}
        self.entries = []
        self.failure = None
        self.work = patch.object(module, 'prepare_workspace', return_value=self.root)
        self.work.start()
        self.addCleanup(self.work.stop)
        self.mock = patch.object(module, 'rpc', side_effect=self.rpc)
        self.mock.start()
        self.addCleanup(self.mock.stop)

    async def rpc(self, settings, action, **args):
        self.calls.append((action, args))
        if action == 'sources':
            return {'roots': []}
        if action == 'begin':
            self.entries = args['entries']
            return {'transfer_id': 'a'*64, 'state': 'receiving', 'entries': self.entries}
        if action == 'chunk':
            if self.failure:
                raise self.failure
            self.received.setdefault(args['index'], bytearray()).extend(base64.b64decode(args['data']))
            return {'offset': args['offset'] + len(base64.b64decode(args['data']))}
        if action == 'finish':
            return {'transfer_id': 'a'*64, 'state': 'completed', 'entries': self.entries}
        raise AssertionError(action)

    async def send(self, source, destination='output'):
        return await module.transfer(None, self.root, 'call', 'upload', source, destination)

    async def test_file_and_folder_stream_without_file_contents_in_result(self):
        folder = self.root / 'folder'
        folder.mkdir()
        (folder/'empty').mkdir()
        (folder/'zero').touch()
        data = b'abc' * module.CHUNK
        (folder/'data').write_bytes(data)
        result = await self.send('folder')
        self.assertEqual(result['state'], 'completed')
        self.assertEqual(result['files'], 2)
        self.assertEqual(result['directories'], 2)
        self.assertEqual(result['bytes'], len(data))
        self.assertNotIn('entries', result)
        index = next(i for i,e in enumerate(self.entries) if e['path']=='data')
        self.assertEqual(self.received[index], data)
        self.assertTrue(all(len(base64.b64decode(a['data'])) <= module.CHUNK for op,a in self.calls if op=='chunk'))

    async def test_missing_upload_source_rejected_before_begin(self):
        with self.assertRaisesRegex(ModelRetry, "Upload source or one of its entries does not exist"):
            await self.send('missing.txt')
        self.assertEqual([op for op, _ in self.calls], ['sources'])

    async def test_upload_source_disappearing_during_manifest_rejected_before_begin(self):
        folder = self.root / 'folder'
        folder.mkdir()
        (folder / 'file').write_text('hello')
        with patch.object(module, 'open_regular', side_effect=FileNotFoundError):
            with self.assertRaisesRegex(ModelRetry, "Upload source or one of its entries does not exist"):
                await self.send('folder')
        self.assertEqual([op for op, _ in self.calls], ['sources'])

    async def test_external_sources_and_traversal_rejected_before_begin(self):
        for source, dest in [('/etc/passwd','out'), ('../outside','out'), ('input','../out')]:
            with self.subTest(source=source,dest=dest), self.assertRaises(ModelRetry):
                await self.send(source,dest)
        self.assertFalse(any(op=='begin' for op,_ in self.calls))

    async def test_links_rejected(self):
        file = self.root/'file';file.write_text('hello')
        link = self.root/'link';link.symlink_to(file)
        with self.assertRaises(ModelRetry):
            await self.send('link')
        hard = self.root/'hard';hard.hardlink_to(file)
        with self.assertRaises(ModelRetry):
            await self.send('hard')

    async def test_interruption_returns_id_without_finishing_or_replaying(self):
        (self.root/'file').write_text('hello')
        self.failure = OSError('connection lost')
        result = await self.send('file')
        self.assertEqual(result['state'],'interrupted')
        self.assertEqual(result['transfer_id'],'a'*64)
        self.assertFalse(any(op=='finish' for op,_ in self.calls))
        self.assertEqual(sum(op=='chunk' for op,_ in self.calls),1)

    async def test_cancellation_propagates(self):
        (self.root/'file').write_text('hello')
        self.failure = asyncio.CancelledError()
        with self.assertRaises(asyncio.CancelledError):
            await self.send('file')
        self.assertFalse(any(op=='finish' for op,_ in self.calls))

    def test_manifest_rejects_case_collisions_and_reserved_paths(self):
        for name in ('../x','C:/x','a\\b','NUL','.stage-x','trailing.','/absolute'):
            self.assertFalse(module.safe_relative(name),name)
        root={'path':'.','directory':True,'size':0,'sha256':''}
        file={'path':'A','directory':False,'size':0,'sha256':hashlib.sha256(b'').hexdigest()}
        with self.assertRaises(ModelRetry):
            module.validate_manifest([root,file,file|{'path':'a'}])


class TransferRelayTests(unittest.IsolatedAsyncioTestCase):
    def settings(self):
        return SimpleNamespace(mcp=SimpleNamespace(servers={}), transfer=SimpleNamespace(
            relay_socket=Path('/sandbox/.noca/mcp/relay/socket')))

    async def test_unmanaged_transfer_cannot_contact_host(self):
        token = module.runtime_identity.set(None)
        try:
            with patch.object(module, 'control', new_callable=AsyncMock) as control:
                with self.assertRaisesRegex(ModelRetry, 'noca mcp relay'):
                    await module.rpc(self.settings(), 'status', transfer_id='a' * 64)
                control.assert_not_awaited()
        finally:
            module.runtime_identity.reset(token)

    async def test_transfer_without_mcp_servers_uses_managed_identity(self):
        settings = self.settings()
        identity = object()
        token = module.runtime_identity.set(identity)
        try:
            with patch.object(module, 'control', new_callable=AsyncMock) as control:
                control.return_value = {'transfer_id': 'a' * 64, 'state': 'completed'}
                result = await module.rpc(settings, 'status', transfer_id='a' * 64)
                control.assert_awaited_once_with(settings.transfer.relay_socket, identity,
                    'transfer', timeout=660, action='status', transfer_id='a' * 64)
                self.assertEqual(result['state'], 'completed')
        finally:
            module.runtime_identity.reset(token)

    async def test_transfer_approval_is_published_without_mcp_servers(self):
        from noca_agent import mcp_relay_transport as transport

        settings = self.settings()
        call = {'call_id': 'transfer-call', 'tool': 'transfer_artifact',
                'args': {'direction': 'upload', 'source': 'report', 'destination': 'report'},
                'step_id': 'step', 'profile': 'computer_use'}
        request = SimpleNamespace(request_id='approval', approvals=[
            call, {'tool': 'computer_action', 'call_id': 'other-call'}])
        identity = object()
        token = transport.runtime_identity.set(identity)
        try:
            with patch.object(transport, 'control', new_callable=AsyncMock) as control:
                await transport.publish_approvals(settings, request)
                control.assert_awaited_once_with(settings.transfer.relay_socket, identity,
                    'prepare', request_id='approval', calls=[call])
        finally:
            transport.runtime_identity.reset(token)
