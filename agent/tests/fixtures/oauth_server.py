# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Loopback MCP/OAuth fixture; verifies PKCE without enterprise credentials."""
import base64
from contextlib import contextmanager
import hashlib
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
import secrets
import threading
from urllib.parse import parse_qs, urlencode, urlsplit


@contextmanager
def oauth_server(*, dynamic=True, deny=False, browser_session_required=False, scopes=('documents.read',), redirect_host=None,
                 token_path='/token', parent_resource=False):
    # parent_resource advertises the server origin as the protected resource, as some
    # deployments do; authorization and refresh reject other RFC 8707 resources. Setting
    # state['required_scope'] later makes the MCP endpoint demand a scope step-up.
    state = {'clients': {'custom-client'}, 'codes': {}, 'access': set(), 'refreshes': 0, 'tool_calls': 0, 'lists': 0,
             'authorization_requests': 0, 'authorizations': [], 'token_requests': [], 'discovery_requests': [],
             'granted': {}, 'required_scope': None}

    class Handler(BaseHTTPRequestHandler):
        def log_message(self, *_):
            pass

        def reply(self, status, value=None, **headers):
            data = json.dumps(value).encode() if value is not None else b''
            self.send_response(status)
            self.send_header('Content-Type', 'application/json')
            self.send_header('Content-Length', str(len(data)))
            for key, val in headers.items():
                self.send_header(key.replace('_', '-'), val)
            self.end_headers()
            self.wfile.write(data)

        def do_GET(self):
            url = urlsplit(self.path)
            params = parse_qs(url.query)
            if url.path == '/.well-known/oauth-protected-resource/mcp':
                state['discovery_requests'].append(url.path)
                resource = base + '/' if parent_resource else endpoint
                return self.reply(200, {'resource': resource, 'authorization_servers': [base], 'scopes_supported': list(scopes)})
            if url.path == '/.well-known/oauth-authorization-server':
                metadata = {'issuer': base, 'authorization_endpoint': base + '/authorize', 'token_endpoint': base + token_path,
                            'response_types_supported': ['code'], 'grant_types_supported': ['authorization_code', 'refresh_token'],
                            'code_challenge_methods_supported': ['S256'], 'token_endpoint_auth_methods_supported': ['none'],
                            'authorization_response_iss_parameter_supported': True}
                if dynamic:
                    metadata['registration_endpoint'] = base + '/register'
                return self.reply(200, metadata)
            if url.path == '/authorize':
                state['authorization_requests'] += 1
                state['authorizations'].append({'resource': params.get('resource', [None])[0], 'scope': params.get('scope', [''])[0]})
                if parent_resource and params.get('resource') != [base + '/']:
                    return self.reply(400, {'error': 'invalid_target'})
                if redirect_host and urlsplit(params['redirect_uri'][0]).hostname != redirect_host:
                    return self.reply(400, {'error': 'invalid_request', 'error_description': 'redirect_uri not allowed for this client'})
                if browser_session_required and self.headers.get('Cookie') != 'fixture_sso=active':
                    return self.reply(403, {'error': 'browser_session_required'})
                if params['client_id'][0] not in state['clients']:
                    return self.reply(400, {'error': 'invalid_client', 'error_description': 'PRIVATE_PROVIDER_DETAIL'})
                assert params['code_challenge_method'] == ['S256']
                values = {'state': params['state'][0], 'iss': base}
                if deny:
                    values['error'] = 'access_denied'
                else:
                    code = secrets.token_urlsafe(24)
                    state['codes'][code] = (params['code_challenge'][0], params['redirect_uri'][0], params.get('scope', [''])[0])
                    values['code'] = code
                return self.reply(302, Location=params['redirect_uri'][0] + '?' + urlencode(values))
            return self.reply(405)

        def do_POST(self):
            raw = self.rfile.read(int(self.headers.get('Content-Length', 0)))
            if self.path == '/register':
                if not dynamic:
                    return self.reply(404, {'error': 'registration_not_supported', 'error_description': 'PRIVATE_PROVIDER_DETAIL'})
                metadata = json.loads(raw)
                client = 'dynamic-' + secrets.token_hex(8)
                state['clients'].add(client)
                return self.reply(201, {**metadata, 'client_id': client})
            if self.path == token_path:
                params = parse_qs(raw.decode())
                # Retain only public request fields; credentials never enter receipts.
                state['token_requests'].append({'path': self.path, 'grant_type': params.get('grant_type'),
                                                'resource': params.get('resource')})
                if parent_resource and params.get('resource') != [base + '/']:
                    return self.reply(400, {'error': 'invalid_target'})
                if params['grant_type'] == ['authorization_code']:
                    challenge, redirect, granted = state['codes'].pop(params['code'][0])
                    actual = base64.urlsafe_b64encode(hashlib.sha256(params['code_verifier'][0].encode()).digest()).rstrip(b'=').decode()
                    assert actual == challenge and params['redirect_uri'][0] == redirect
                else:
                    assert params['grant_type'] == ['refresh_token'] and params['refresh_token'] == ['TEST_REFRESH_SECRET']
                    state['refreshes'] += 1
                    granted = 'documents.read'
                access = 'TEST_ACCESS_SECRET_' + secrets.token_hex(8)
                state['access'].add(access)
                state['granted'][access] = set((granted or 'documents.read').split())
                return self.reply(200, {'access_token': access, 'refresh_token': 'TEST_REFRESH_SECRET', 'token_type': 'Bearer', 'expires_in': 3600, 'scope': granted or 'documents.read'})
            if self.path != '/mcp':
                return self.reply(404)
            if self.headers.get('Authorization', '').removeprefix('Bearer ') not in state['access']:
                return self.reply(401, {'error': 'auth_required'}, WWW_Authenticate=f'Bearer resource_metadata="{base}/.well-known/oauth-protected-resource/mcp"')
            token = self.headers.get('Authorization', '').removeprefix('Bearer ')
            required = state['required_scope']
            if required and required not in state['granted'].get(token, set()):
                challenge = (f'Bearer error="insufficient_scope", scope="documents.read {required}", '
                             f'resource_metadata="{base}/.well-known/oauth-protected-resource/mcp"')
                return self.reply(403, {'error': 'insufficient_scope'}, WWW_Authenticate=challenge)
            request = json.loads(raw)
            method = request['method']
            if 'id' not in request:
                return self.reply(202)
            if method == 'initialize':
                result = {'protocolVersion': request['params']['protocolVersion'], 'capabilities': {'tools': {}}, 'serverInfo': {'name': 'oauth-fixture', 'version': '1'}}
            elif method == 'tools/list':
                state['lists'] += 1
                result = {'tools': [{'name': 'read_document', 'description': 'Read a document', 'inputSchema': {'type': 'object', 'properties': {}}}]}
            elif method == 'tools/call':
                state['tool_calls'] += 1
                result = {'content': [{'type': 'text', 'text': 'fixture document'}]}
            else:
                result = {}
            return self.reply(200, {'jsonrpc': '2.0', 'id': request['id'], 'result': result})

    server = ThreadingHTTPServer(('127.0.0.1', 0), Handler)
    base = f'http://127.0.0.1:{server.server_port}'
    endpoint = base + '/mcp'
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    try:
        yield endpoint, state
    finally:
        server.shutdown()
        server.server_close()
        thread.join(timeout=5)
