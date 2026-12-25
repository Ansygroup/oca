"""Exercise the actual Codex binary against a deterministic Responses endpoint."""
import asyncio
import json
import re
import shutil

import pytest
from noca_agent.config import ModelSettings
from noca_agent.store import Store

from app.config import config
from app.runtime import Runtime


@pytest.mark.skipif(not shutil.which('codex'), reason='requires the installed Codex image')
def test_installed_codex_executes_noca_wrapper_and_persists_result(tmp_path, monkeypatch):
    monkeypatch.setenv('NOCA_PROVIDER_API_KEY', 'local-fixture-key')
    monkeypatch.setenv('NOCA_WORKSPACE_ROOT', str(tmp_path / 'workspace'))
    monkeypatch.setenv('NOCA_CODEX_HOME', str(tmp_path / 'codex-home'))
    personal_home = tmp_path / 'personal-codex'
    personal_home.mkdir()
    personal_config = b'approval_policy = "on-request"\nsandbox_mode = "read-only"\n'
    (personal_home / 'config.toml').write_bytes(personal_config)
    monkeypatch.setenv('CODEX_HOME', str(personal_home))
    requests = []

    async def upstream(reader, writer):
        header = await reader.readuntil(b'\r\n\r\n')
        headers = dict(line.split(':', 1) for line in header.decode().split('\r\n')[1:] if ':' in line)
        length = int(next(value for key, value in headers.items() if key.lower() == 'content-length'))
        payload = json.loads(await reader.readexactly(length))
        requests.append(payload)
        response_id = f'resp_{len(requests)}'
        outputs = [item['output'] for item in payload.get('input', [])
                   if item.get('type') == 'function_call_output']
        session = re.search(r'Process running with session ID (\d+)', outputs[-1]) if outputs else None
        if len(requests) == 1:
            names = {tool['name'] for tool in payload['tools'] if tool.get('type') == 'function'}
            command = 'noca-progress report --message image-smoke; noca-task terminate --status success --message NOCA_CODEX_IMAGE_OK'
            if 'exec_command' in names:
                name, arguments = 'exec_command', {'cmd': command, 'yield_time_ms': 10000}
            else:
                assert 'shell_command' in names, names
                name, arguments = 'shell_command', {'command': command}
            item = {'id': 'fc_smoke', 'type': 'function_call', 'call_id': 'call_smoke',
                    'name': name, 'arguments': json.dumps(arguments), 'status': 'completed'}
        elif session:
            # Under CPU emulation the wrappers can outlive exec_command's yield.
            # Behave like a model: wait for the tool before finishing the turn.
            item = {'id': f'fc_wait_{len(requests)}', 'type': 'function_call',
                    'call_id': f'call_wait_{len(requests)}', 'name': 'write_stdin',
                    'arguments': json.dumps({'session_id': int(session[1]), 'chars': '', 'yield_time_ms': 10000}),
                    'status': 'completed'}
        else:
            item = {'id': 'msg_smoke', 'type': 'message', 'role': 'assistant', 'status': 'completed',
                    'content': [{'type': 'output_text', 'text': 'NOCA_CODEX_IMAGE_OK', 'annotations': []}]}
        response = {'id': response_id, 'object': 'response', 'status': 'completed', 'output': [item],
                    'usage': {'input_tokens': 10, 'output_tokens': 5, 'total_tokens': 15}}
        events = [
            {'type': 'response.created', 'response': {**response, 'status': 'in_progress', 'output': []}},
            {'type': 'response.output_item.added', 'output_index': 0, 'item': item},
            {'type': 'response.output_item.done', 'output_index': 0, 'item': item},
            {'type': 'response.completed', 'response': response},
        ]
        body = ''.join(f'event: {event["type"]}\ndata: {json.dumps(event)}\n\n' for event in events).encode()
        writer.write(b'HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\nContent-Length: '
                     + str(len(body)).encode() + b'\r\nConnection: close\r\n\r\n' + body)
        await writer.drain()
        writer.close()
        await writer.wait_closed()

    async def run():
        server = await asyncio.start_server(upstream, '127.0.0.1', 0)
        port = server.sockets[0].getsockname()[1]
        monkeypatch.setattr(config, 'models', {'default': ModelSettings(
            model='gpt-5.5', base_url=f'http://127.0.0.1:{port}/v1')})
        async with server:
            return await asyncio.wait_for(Runtime('image-smoke', tmp_path / 'state',
                'Report progress and finish the local image smoke test successfully.').run(), 120)

    result = asyncio.run(run())
    assert (personal_home / 'config.toml').read_bytes() == personal_config
    assert list(personal_home.iterdir()) == [personal_home / 'config.toml']
    assert result['status'] == 'succeeded', (result, {
        str(path.relative_to(tmp_path)): path.read_text()
        for path in (tmp_path / 'state').rglob('*.log')
    })
    assert result['final']['conclusion'] == 'NOCA_CODEX_IMAGE_OK'
    assert len(requests) >= 2
    assert result['used_requests'] == len(requests)
    events = Store(tmp_path / 'state').events('image-smoke', limit=1000)
    assert any(event['kind'] == 'audit' and event['data']['event'] == 'progress_reported' for event in events)
