"""Private IPC from Codex tool processes to the owner of the native Store.

Only the runner writes task state. Tool processes submit intents and audit
records; the runner applies them with the same ownership/revision checks as the
native agent. The socket and its parent directory are private to the sandbox user.
"""
from __future__ import annotations

import asyncio
import json
import os
from pathlib import Path
import socket

MAX_FRAME = 32 * 1024 * 1024


def call(operation, payload=None):
    path = os.environ.get('NOCA_TASK_SOCKET')
    if not path:
        raise RuntimeError('This command requires an active persisted task')
    data = json.dumps({'operation': operation, 'payload': payload or {}}).encode() + b'\n'
    if len(data) > MAX_FRAME:
        raise ValueError('Task message exceeds the IPC limit')
    with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as client:
        client.settimeout(30)
        client.connect(path)
        client.sendall(data)
        with client.makefile('rb') as stream:
            line = stream.readline(MAX_FRAME + 1)
    if len(line) > MAX_FRAME:
        raise RuntimeError('Task response exceeds the IPC limit')
    result = json.loads(line)
    if not result['ok']:
        raise RuntimeError(result['error'])
    return result['data']


class TaskChannel:
    def __init__(self, path: Path, handler):
        self.path, self.handler = path, handler
        self.active = set()

    async def __aenter__(self):
        self.path.parent.mkdir(parents=True, exist_ok=True, mode=0o700)
        self.path.unlink(missing_ok=True)
        self.server = await asyncio.start_unix_server(self._handle, str(self.path), limit=MAX_FRAME)
        self.path.chmod(0o600)
        return self

    async def _handle(self, reader, writer):
        task = asyncio.current_task()
        self.active.add(task)
        try:
            try:
                data = json.loads(await asyncio.wait_for(reader.readline(), timeout=30))
                result = {'ok': True, 'data': self.handler(data['operation'], data.get('payload', {}))}
            except Exception as error:
                result = {'ok': False, 'error': getattr(error, 'code', type(error).__name__)}
            writer.write(json.dumps(result).encode() + b'\n')
            await writer.drain()
        except (ConnectionError, BrokenPipeError):
            # A cancelled worker may disappear after submitting its record.
            # The committed operation remains authoritative; no reply is possible.
            pass
        finally:
            writer.close()
            try:
                await writer.wait_closed()
            except (ConnectionError, OSError):
                pass
            self.active.discard(task)

    async def __aexit__(self, *_):
        self.server.close()
        pending = list(self.active)
        for task in pending:
            task.cancel()
        await asyncio.gather(*pending, return_exceptions=True)
        await self.server.wait_closed()
        self.path.unlink(missing_ok=True)
