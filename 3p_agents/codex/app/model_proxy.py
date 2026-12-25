"""Audit and account for actual Responses requests before forwarding them.

The loopback HTTP connection stays inside the sandbox; upstream TLS uses the
normal trust store (including OpenShell's certificate environment). Closing the
proxy cancels in-flight requests so pause/stop cannot hang on a model response.
"""
from __future__ import annotations

import asyncio
from contextlib import asynccontextmanager
import json

import httpx
from noca_agent.clients import model_headers, tls_context


@asynccontextmanager
async def model_proxy(base_url, before_request, audit, model_settings=None):
    active = set()

    async def handle(reader, writer):
        task = asyncio.current_task()
        active.add(task)
        sent_headers = False
        started = False
        try:
            header = await asyncio.wait_for(reader.readuntil(b'\r\n\r\n'), 30)
            lines = header.decode('latin1').split('\r\n')
            method, path, _ = lines[0].split(' ')
            header_pairs = [line.split(':', 1) for line in lines[1:] if ':' in line]
            headers = {k.lower(): v.strip() for k, v in header_pairs}
            if method != 'POST' or path not in ('/v1/responses', '/v1/responses/compact'):
                writer.write(b'HTTP/1.1 404 Not Found\r\nContent-Length: 0\r\n\r\n')
                await writer.drain()
                return
            length = int(headers.get('content-length', '0'))
            if not 0 < length <= 32 * 1024 * 1024 or 'transfer-encoding' in headers:
                raise ValueError('Unsupported model request body')
            body = await asyncio.wait_for(reader.readexactly(length), 30)
            payload = json.loads(body)
            if model_settings:
                if model_settings.max_output_tokens is not None:
                    payload['max_output_tokens'] = model_settings.max_output_tokens
                if model_settings.temperature is not None:
                    payload['temperature'] = model_settings.temperature
                body = json.dumps(payload).encode()
            before_request()
            started = True
            audit({'event': 'model_request', 'source': 'model', 'request': payload})
            excluded_headers = {'host', 'content-length', 'accept-encoding', 'connection',
                                'keep-alive', 'proxy-authenticate', 'proxy-authorization',
                                'proxy-connection', 'te', 'trailer', 'transfer-encoding', 'upgrade'}
            excluded_headers.update(token.strip().lower() for k, v in header_pairs
                                    if k.lower() == 'connection' for token in v.split(','))
            headers = {k: v for k, v in headers.items() if k not in excluded_headers}
            headers['accept-encoding'] = 'identity'
            headers.update(model_headers(base_url, payload.get('model', '')))
            async with httpx.AsyncClient(timeout=180, follow_redirects=False,
                    verify=tls_context(model_settings.ca_file) if model_settings and model_settings.ca_file else True) as client:
                async with client.stream('POST', base_url.rstrip('/') + path.removeprefix('/v1'),
                                         headers=headers, content=body) as response:
                    content_type = response.headers.get('content-type', 'application/json')
                    writer.write((f'HTTP/1.1 {response.status_code} {response.reason_phrase}\r\n'
                                  f'Content-Type: {content_type}\r\nConnection: close\r\n\r\n').encode('latin1'))
                    sent_headers = True
                    pending = b''
                    async for chunk in response.aiter_bytes():
                        writer.write(chunk)
                        await writer.drain()
                        pending += chunk
                        if 'text/event-stream' in content_type:
                            while b'\n' in pending:
                                line, pending = pending.split(b'\n', 1)
                                if not line.startswith(b'data: '):
                                    continue
                                try:
                                    event = json.loads(line[6:])
                                except ValueError:
                                    continue
                                if event.get('type') in ('response.completed', 'response.failed', 'response.incomplete', 'error'):
                                    audit({'event': 'model_response', 'source': 'model',
                                           'status_code': response.status_code, 'response': event})
                    if pending:
                        try:
                            data = json.loads(pending)
                        except ValueError:
                            data = {'text': pending.decode(errors='replace')[:4000]}
                        audit({'event': 'model_response', 'source': 'model',
                               'status_code': response.status_code, 'response': data})
        except asyncio.CancelledError:
            if started:
                audit({'event': 'model_interrupted', 'source': 'model'})
            raise
        except Exception as error:
            if started:
                audit({'event': 'model_error', 'source': 'model', 'error': str(error)})
            if not sent_headers:
                writer.write(b'HTTP/1.1 503 Service Unavailable\r\nContent-Length: 0\r\nConnection: close\r\n\r\n')
                await writer.drain()
        finally:
            writer.close()
            try:
                await writer.wait_closed()
            except (ConnectionError, OSError):
                pass
            active.discard(task)

    server = await asyncio.start_server(handle, '127.0.0.1', 0)
    try:
        yield f'http://127.0.0.1:{server.sockets[0].getsockname()[1]}/v1'
    finally:
        server.close()
        pending = list(active)
        for task in pending:
            task.cancel()
        await asyncio.gather(*pending, return_exceptions=True)
        await server.wait_closed()
