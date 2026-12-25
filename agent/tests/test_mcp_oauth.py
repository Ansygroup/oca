# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

from tests.fixtures.credential_backend import install_unit_credential_backend

from pathlib import Path
import asyncio
from contextlib import asynccontextmanager
import errno
import hashlib
import json
import socket
import stat
import subprocess
import sys
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import patch
from urllib.parse import parse_qs, urlsplit

import httpx2
from fastmcp.client.auth import OAuth
from noca_agent.config import ConfigurationError, MCPServerSettings, Settings, load_settings
from noca_agent.mcp import MCPConnectionError, check_server
from noca_agent.mcp_oauth import (DISCOVERY_KEY, METADATA_COLLECTION, METADATA_KEY, LoopbackCallback,
                                    PrivateOAuthStore, login_server, logout_server, oauth_provider, open_browser)
from noca_agent.mcp_host import windows_host
from tests.fixtures.oauth_server import oauth_server


install_unit_credential_backend()


def browser_visit(url, **kwargs):
    with httpx2.Client(follow_redirects=True, timeout=10, **kwargs) as client:
        response = client.get(url)
        response.raise_for_status()
    return True


class MCPOAuthTests(unittest.IsolatedAsyncioTestCase):
    async def asyncSetUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name).resolve()

    def settings(self, endpoint, **oauth):
        return Settings(mcp={'registry_file': self.root / 'servers.yaml', 'servers': {
            'documents': {'url': endpoint, 'summary': 'Read documents', 'oauth': oauth}}})

    def require_ipv6_loopback(self):
        try:
            with socket.socket(socket.AF_INET6, socket.SOCK_STREAM) as probe:
                probe.bind(('::1', 0))
        except OSError:
            self.skipTest('IPv6 loopback is unavailable on this host')

    async def test_browser_pkce_cache_refresh_logout_and_no_tool_calls(self):
        with oauth_server() as (endpoint, state):
            settings = self.settings(endpoint, client_id='custom-client', scopes=['documents.read'])
            urls = []
            with patch('noca_agent.mcp_oauth.open_browser', side_effect=browser_visit):
                result = await login_server(settings, 'documents', timeout=15, progress=urls.append)
            self.assertTrue(result['authenticated'])
            self.assertEqual(urls[1], {'event': 'mcp_oauth_browser_status', 'opened': True})
            self.assertEqual(result['tool_count'], 1)
            query = parse_qs(urlsplit(urls[0]['authorization_url']).query)
            self.assertEqual(query['client_id'], ['custom-client'])
            self.assertEqual(query['code_challenge_method'], ['S256'])
            self.assertEqual(query['scope'], ['documents.read'])
            self.assertEqual(state['authorization_requests'], 1)
            self.assertEqual(urlsplit(query['redirect_uri'][0]).hostname, '127.0.0.1')
            store = PrivateOAuthStore(settings, 'documents', settings.mcp.servers['documents'])
            if not windows_host():
                self.assertEqual(store.directory.stat().st_mode & 0o777, 0o700)
            for path in store.directory.iterdir():
                if not windows_host():
                    self.assertEqual(path.stat().st_mode & 0o777, 0o600)
                self.assertNotIn(b'TEST_ACCESS_SECRET', path.read_bytes())
                self.assertNotIn(b'TEST_REFRESH_SECRET', path.read_bytes())
            with patch('noca_agent.mcp_oauth.open_browser', side_effect=AssertionError('noninteractive check opened a browser')):
                self.assertEqual((await check_server(settings, 'documents'))['tool_count'], 1)
                await store.put(endpoint + '/token_expiry', {'expires_at': 1}, collection='mcp-oauth-token-expiry')
                self.assertEqual((await check_server(settings, 'documents'))['tool_count'], 1)
            self.assertEqual(state['refreshes'], 1)
            self.assertEqual(state['tool_calls'], 0)
            changed = self.settings(endpoint, client_id='different-client', scopes=['documents.read'])
            with self.assertRaises(MCPConnectionError) as caught:
                await check_server(changed, 'documents')
            self.assertEqual(caught.exception.code, 'mcp_auth_required')
            self.assertTrue(logout_server(settings, 'documents')['credentials_cleared'])
            self.assertFalse(store.directory.exists())
            with self.assertRaises(MCPConnectionError) as caught:
                await check_server(settings, 'documents')
            self.assertEqual(caught.exception.code, 'mcp_auth_required')

    async def test_later_process_refreshes_at_the_discovered_token_endpoint(self):
        # Authorization servers often publish a token endpoint below the origin. A new
        # process must refresh there, not at the SDK's <origin>/token fallback.
        with oauth_server(token_path='/oauth/v2/token') as (endpoint, state):
            settings = self.settings(endpoint, client_id='custom-client', scopes=['documents.read'])
            with patch('noca_agent.mcp_oauth.open_browser', side_effect=browser_visit):
                self.assertTrue((await login_server(settings, 'documents', timeout=15))['authenticated'])
            store = PrivateOAuthStore(settings, 'documents', settings.mcp.servers['documents'])
            await store.put(endpoint + '/token_expiry', {'expires_at': 1}, collection='mcp-oauth-token-expiry')
            with patch('noca_agent.mcp_oauth.open_browser', side_effect=AssertionError('noninteractive check opened a browser')):
                self.assertEqual((await check_server(settings, 'documents'))['tool_count'], 1)
            self.assertEqual(state['refreshes'], 1)
            self.assertEqual(state['authorization_requests'], 1)

    async def test_scope_step_up_after_a_cached_login_rediscovers_the_protected_resource(self):
        # Restoring only authorization-server metadata would make the SDK skip discovery
        # on a step-up and request the /mcp URL instead of the advertised resource.
        with oauth_server(token_path='/oauth/v2/token', parent_resource=True) as (endpoint, state):
            settings = self.settings(endpoint, client_id='custom-client')
            with patch('noca_agent.mcp_oauth.open_browser', side_effect=browser_visit):
                self.assertTrue((await login_server(settings, 'documents', timeout=15))['authenticated'])
                state['required_scope'] = 'documents.write'
                self.assertTrue((await login_server(settings, 'documents', timeout=15))['authenticated'])
            base = endpoint.removesuffix('/mcp')
            self.assertEqual([a['resource'] for a in state['authorizations']], [base + '/', base + '/'])
            self.assertIn('documents.write', state['authorizations'][-1]['scope'].split())
            # The stepped-up login still refreshes at the discovered token endpoint later.
            store = PrivateOAuthStore(settings, 'documents', settings.mcp.servers['documents'])
            await store.put(endpoint + '/token_expiry', {'expires_at': 1}, collection='mcp-oauth-token-expiry')
            state['required_scope'] = None
            with patch('noca_agent.mcp_oauth.open_browser', side_effect=AssertionError('noninteractive check opened a browser')):
                self.assertEqual((await check_server(settings, 'documents'))['tool_count'], 1)
            self.assertEqual(state['refreshes'], 1)

    async def test_fresh_process_refresh_preserves_the_advertised_parent_resource(self):
        with oauth_server(token_path='/oauth/v2/token', parent_resource=True) as (endpoint, state):
            settings = self.settings(endpoint, client_id='custom-client', scopes=['documents.read'])
            with patch('noca_agent.mcp_oauth.open_browser', side_effect=browser_visit):
                await login_server(settings, 'documents', timeout=15)
            store = PrivateOAuthStore(settings, 'documents', settings.mcp.servers['documents'])
            await store.put(endpoint + '/token_expiry', {'expires_at': 1}, collection='mcp-oauth-token-expiry')
            registry = settings.mcp.registry_file
            registry.write_text(json.dumps({'servers': {'documents': settings.mcp.servers['documents'].model_dump(mode='json')}}))
            registry.chmod(0o600)
            # Start a real child interpreter with the same package under test. No
            # provider context or in-memory tokens can survive this process boundary.
            package_root = str(Path(sys.modules['noca_agent'].__file__).parent.parent)
            bootstrap = f'import sys; sys.path.insert(0, {package_root!r}); from noca_agent.cli import main; main()'
            result = await asyncio.to_thread(subprocess.run, [sys.executable, '-I', '-B', '-c', bootstrap,
                '--state-dir', str(self.root / 'state'), '--mcp-registry', str(registry),
                'mcp-check', '--server', 'documents'], capture_output=True, text=True, timeout=30)
            self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
            self.assertTrue(json.loads(result.stdout)['ok'])
            self.assertEqual([r['resource'] for r in state['token_requests']],
                             [[endpoint.removesuffix('/mcp') + '/']] * 2)
            self.assertEqual(state['refreshes'], 1)
            self.assertEqual(state['authorization_requests'], 1)
            self.assertEqual(state['tool_calls'], 0)

    async def test_scope_step_up_after_cached_refresh_still_rediscovers(self):
        with oauth_server(parent_resource=True) as (endpoint, state):
            settings = self.settings(endpoint, client_id='custom-client')
            with patch('noca_agent.mcp_oauth.open_browser', side_effect=browser_visit):
                await login_server(settings, 'documents', timeout=15)
                store = PrivateOAuthStore(settings, 'documents', settings.mcp.servers['documents'])
                await store.put(endpoint + '/token_expiry', {'expires_at': 1}, collection='mcp-oauth-token-expiry')
                state['required_scope'] = 'documents.write'
                await login_server(settings, 'documents', timeout=15)
            self.assertEqual(state['refreshes'], 1)
            self.assertEqual(len(state['discovery_requests']), 2)
            self.assertEqual([a['resource'] for a in state['authorizations']],
                             [endpoint.removesuffix('/mcp') + '/'] * 2)
            self.assertIn('documents.write', state['authorizations'][-1]['scope'].split())

    async def test_legacy_endpoint_cache_rediscovers_resource_without_a_browser(self):
        with oauth_server(token_path='/oauth/v2/token', parent_resource=True) as (endpoint, state):
            settings = self.settings(endpoint, client_id='custom-client')
            with patch('noca_agent.mcp_oauth.open_browser', side_effect=browser_visit):
                await login_server(settings, 'documents', timeout=15)
            store = PrivateOAuthStore(settings, 'documents', settings.mcp.servers['documents'])
            saved = await store.get(DISCOVERY_KEY, collection=METADATA_COLLECTION)
            await store.put(METADATA_KEY, saved['authorization_server'], collection=METADATA_COLLECTION)
            store._path(DISCOVERY_KEY, METADATA_COLLECTION).unlink()
            await store.put(endpoint + '/token_expiry', {'expires_at': 1}, collection='mcp-oauth-token-expiry')
            with patch('noca_agent.mcp_oauth.open_browser', side_effect=AssertionError('migration opened a browser')):
                self.assertEqual((await check_server(settings, 'documents'))['tool_count'], 1)
            migrated = await store.get(DISCOVERY_KEY, collection=METADATA_COLLECTION)
            self.assertEqual(migrated['protected_resource']['resource'], endpoint.removesuffix('/mcp') + '/')
            self.assertEqual(state['refreshes'], 1)
            self.assertEqual(state['authorization_requests'], 1)

    async def test_invalid_cached_resource_never_sends_a_refresh_token(self):
        with oauth_server(parent_resource=True) as (endpoint, state):
            settings = self.settings(endpoint, client_id='custom-client')
            with patch('noca_agent.mcp_oauth.open_browser', side_effect=browser_visit):
                await login_server(settings, 'documents', timeout=15)
            store = PrivateOAuthStore(settings, 'documents', settings.mcp.servers['documents'])
            saved = await store.get(DISCOVERY_KEY, collection=METADATA_COLLECTION)
            saved['protected_resource']['resource'] = 'https://another-resource.invalid/'
            await store.put(DISCOVERY_KEY, saved, collection=METADATA_COLLECTION)
            await store.put(endpoint + '/token_expiry', {'expires_at': 1}, collection='mcp-oauth-token-expiry')
            with self.assertRaises(MCPConnectionError):
                await check_server(settings, 'documents')
            self.assertEqual(len(state['token_requests']), 1)
            self.assertEqual(state['refreshes'], 0)

    async def test_refresh_builder_failure_restores_the_previous_context(self):
        with oauth_server(parent_resource=True) as (endpoint, _):
            settings = self.settings(endpoint, client_id='custom-client')
            with patch('noca_agent.mcp_oauth.open_browser', side_effect=browser_visit):
                await login_server(settings, 'documents', timeout=15)
            provider = oauth_provider(settings, 'documents', settings.mcp.servers['documents'])
            await provider._initialize()
            previous = provider.context.oauth_metadata, provider.context.protected_resource_metadata
            with patch.object(OAuth, '_refresh_token', side_effect=RuntimeError('request construction failed')):
                with self.assertRaisesRegex(RuntimeError, 'request construction failed'):
                    await provider._refresh_token()
            self.assertEqual((provider.context.oauth_metadata, provider.context.protected_resource_metadata), previous)

    async def test_dynamic_registration_and_denied_login_are_generic(self):
        with oauth_server() as (endpoint, state):
            settings = self.settings(endpoint)
            with patch('noca_agent.mcp_oauth.open_browser', side_effect=browser_visit):
                await login_server(settings, 'documents', timeout=15)
            self.assertTrue(any(name.startswith('dynamic-') for name in state['clients']))
        with oauth_server(deny=True) as (endpoint, _):
            settings = self.settings(endpoint, client_id='custom-client')
            with patch('noca_agent.mcp_oauth.open_browser', side_effect=browser_visit), self.assertRaises(MCPConnectionError) as caught:
                await login_server(settings, 'documents', timeout=15)
            self.assertEqual(caught.exception.code, 'mcp_oauth_denied')

    async def test_sso_authorization_uses_browser_session_without_background_request(self):
        with oauth_server(browser_session_required=True) as (endpoint, state):
            settings = self.settings(endpoint)
            with patch('noca_agent.mcp_oauth.open_browser', side_effect=lambda url: browser_visit(url, cookies={'fixture_sso': 'active'})) as browser:
                result = await login_server(settings, 'documents', timeout=15)
            self.assertTrue(result['authenticated'])
            browser.assert_called_once()
            self.assertEqual(state['authorization_requests'], 1)
            self.assertEqual(state['tool_calls'], 0)

    async def test_explicit_scopes_do_not_expand_to_all_advertised_scopes(self):
        with oauth_server(scopes=('documents.read', 'documents.write')) as (endpoint, _):
            settings = self.settings(endpoint, scopes=['documents.read'])
            urls = []
            with patch('noca_agent.mcp_oauth.open_browser', side_effect=browser_visit):
                await login_server(settings, 'documents', timeout=15, progress=urls.append)
            self.assertEqual(parse_qs(urlsplit(urls[0]['authorization_url']).query)['scope'], ['documents.read'])

    async def test_localhost_callback_for_pre_registered_client(self):
        with oauth_server(dynamic=False, redirect_host='localhost') as (endpoint, state):
            settings = self.settings(endpoint, client_id='custom-client', callback_host='localhost')
            events = []
            with patch('noca_agent.mcp_oauth.open_browser', side_effect=browser_visit):
                result = await login_server(settings, 'documents', timeout=15, progress=events.append)
            self.assertTrue(result['authenticated'])
            query = parse_qs(urlsplit(events[0]['authorization_url']).query)
            self.assertEqual(urlsplit(query['redirect_uri'][0]).hostname, 'localhost')
            with patch('noca_agent.mcp_oauth.open_browser', side_effect=AssertionError('check opened a browser')):
                self.assertEqual((await check_server(settings, 'documents'))['tool_count'], 1)
            self.assertEqual(state['tool_calls'], 0)

    async def test_localhost_login_accepts_an_ipv6_browser_redirect(self):
        self.require_ipv6_loopback()

        def ipv6_browser(url):
            with httpx2.Client(follow_redirects=False, timeout=10) as client:
                response = client.get(url)
                self.assertEqual(response.status_code, 302)
                redirect = urlsplit(response.headers['location'])
                self.assertEqual(redirect.hostname, 'localhost')
                target = redirect._replace(netloc=f'[::1]:{redirect.port}').geturl()
                response = client.get(target, headers={'Host': redirect.netloc})
                response.raise_for_status()
            return True

        with oauth_server(dynamic=False, redirect_host='localhost') as (endpoint, state):
            settings = self.settings(endpoint, client_id='custom-client', callback_host='localhost')
            with patch('noca_agent.mcp_oauth.open_browser', side_effect=ipv6_browser):
                result = await login_server(settings, 'documents', timeout=3)
            self.assertTrue(result['authenticated'])
            self.assertEqual(state['authorization_requests'], 1)
            self.assertEqual(state['tool_calls'], 0)

    async def test_localhost_callbacks_share_one_port_for_both_address_families(self):
        self.require_ipv6_loopback()
        with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as reservation:
            reservation.bind(('127.0.0.1', 0))
            fixed_port = reservation.getsockname()[1]
        for requested_port in (0, fixed_port):
            with self.subTest(port=requested_port):
                callback = LoopbackCallback()
                callback.state = 'expected-state'
                async with callback.listen(requested_port, 'localhost') as port:
                    self.assertGreater(port, 0)
                    if requested_port:
                        self.assertEqual(port, requested_port)
                    async with httpx2.AsyncClient(timeout=2) as client:
                        for host in ('127.0.0.1', '[::1]'):
                            response = await client.get(f'http://{host}:{port}/callback?code=test&state=wrong')
                            self.assertEqual(response.status_code, 400)
                            self.assertFalse(callback.result.done())
                        response = await client.get(f'http://[::1]:{port}/callback?code=test&state=expected-state')
                        self.assertEqual(response.status_code, 200)
                        self.assertEqual((await callback.result).code, 'test')
                for host in ('127.0.0.1', '::1'):
                    with self.assertRaises(OSError):
                        await asyncio.wait_for(asyncio.open_connection(host, port), 2)

    async def test_localhost_callback_supports_an_unavailable_address_family(self):
        original_socket = socket.socket
        for unavailable_family, supported_host in ((socket.AF_INET6, '127.0.0.1'), (socket.AF_INET, '[::1]')):
            if unavailable_family == socket.AF_INET:
                self.require_ipv6_loopback()
            with self.subTest(unavailable_family=unavailable_family):
                def create_socket(family, *args, **kwargs):
                    if family == unavailable_family:
                        raise OSError(errno.EAFNOSUPPORT, 'Address family unavailable')
                    return original_socket(family, *args, **kwargs)

                callback = LoopbackCallback()
                callback.state = 'expected-state'
                with patch('noca_agent.mcp_oauth.socket.socket', side_effect=create_socket):
                    async with callback.listen(0, 'localhost') as port:
                        # The client needs ordinary sockets; simulate unsupported
                        # families only during listener initialization.
                        with patch('noca_agent.mcp_oauth.socket.socket', original_socket):
                            async with httpx2.AsyncClient(timeout=2) as client:
                                response = await client.get(f'http://{supported_host}:{port}/callback?code=test&state=expected-state')
                                self.assertEqual(response.status_code, 200)
                                self.assertEqual((await callback.result).code, 'test')

    async def test_localhost_bind_failure_closes_the_other_family_listener(self):
        self.require_ipv6_loopback()
        occupied = await asyncio.start_server(lambda *args: None, '::1', 0)
        try:
            port = occupied.sockets[0].getsockname()[1]
            callback = LoopbackCallback()
            with self.assertRaises(OSError):
                async with callback.listen(port, 'localhost'):
                    self.fail('An occupied IPv6 callback port was ignored')
            self.assertTrue(callback.result.cancelled())
            retry = await asyncio.start_server(lambda *args: None, '127.0.0.1', port)
            retry.close()
            await retry.wait_closed()
        finally:
            occupied.close()
            await occupied.wait_closed()

    def test_default_callback_preserves_legacy_credential_binding(self):
        endpoint = 'https://documents.example/mcp'
        settings = self.settings(endpoint, client_id='custom-client', scopes=['documents.read'])
        legacy_settings = {'client_id': 'custom-client', 'scopes': ['documents.read'], 'callback_port': 0}
        digest = hashlib.sha256(json.dumps(['documents', endpoint, legacy_settings], sort_keys=True).encode()).hexdigest()
        store = PrivateOAuthStore(settings, 'documents', settings.mcp.servers['documents'])
        self.assertEqual(store.directory.name, digest)
        custom = self.settings(endpoint, client_id='custom-client', scopes=['documents.read'], callback_host='localhost')
        self.assertNotEqual(PrivateOAuthStore(custom, 'documents', custom.mcp.servers['documents']).directory, store.directory)
        for host in ['0.0.0.0', 'identity.example']:
            with self.assertRaises(ValueError):
                self.settings(endpoint, callback_host=host)

    def test_registry_linked_ancestors_rejected_before_credential_creation(self):
        target = self.root / 'redirected'
        target.mkdir()
        (target / 'existing').mkdir()
        link, dangling = self.root / 'linked', self.root / 'dangling'
        try:
            link.symlink_to(target, target_is_directory=True)
            dangling.symlink_to(self.root / 'absent', target_is_directory=True)
        except OSError:
            self.skipTest('Directory symlinks are unavailable on this host')
        paths = (link / 'servers.yaml', link / 'existing/servers.yaml',
                 link / 'missing/deep/servers.yaml', link / '../servers.yaml',
                 Path('linked/servers.yaml'), dangling / 'servers.yaml')
        for registry in paths:
            with self.subTest(registry=registry), patch('os.getcwd', return_value=str(self.root)):
                settings = self.settings('https://documents.example/mcp')
                settings.mcp.registry_file = registry
                with self.assertRaisesRegex(ConfigurationError, 'MCP registry directories must not be symbolic links or reparse points'):
                    PrivateOAuthStore(settings, 'documents', settings.mcp.servers['documents'])
        self.assertFalse((target / 'auth').exists())
        self.assertFalse((target / 'existing/auth').exists())
        self.assertFalse((target / 'missing').exists())
        self.assertFalse((self.root / 'auth').exists())

    def test_configuration_preserves_registry_links_for_oauth_validation(self):
        target = self.root / 'actual'
        target.mkdir()
        (target / 'servers.yaml').write_text('servers:\n  documents:\n    url: https://documents.example/mcp\n    oauth: {}\n')
        link = self.root / 'PRIVATE_REDIRECT'
        try:
            link.symlink_to(target, target_is_directory=True)
        except OSError:
            self.skipTest('Directory symlinks are unavailable on this host')
        registry = link / 'servers.yaml'
        config = self.root / 'agent.toml'
        config.write_text(f'[mcp]\nregistry_file = {json.dumps(str(registry.relative_to(self.root)))}\n')
        sources = {'TOML': {'config_path': config, 'environ': {}},
                   'environment': {'environ': {'NOCA_AGENT_MCP__REGISTRY_FILE': str(registry)}},
                   'CLI': {'mcp_registry_file': registry, 'environ': {}},
                   'relative CLI': {'mcp_registry_file': registry.relative_to(self.root), 'environ': {}}}
        for source, arguments in sources.items():
            with self.subTest(source=source), patch('os.getcwd', return_value=str(self.root)):
                settings = load_settings(**arguments)
                self.assertEqual(settings.mcp.registry_file, registry)
                with self.assertRaises(ConfigurationError) as caught:
                    PrivateOAuthStore(settings, 'documents', settings.mcp.servers['documents'])
                self.assertNotIn('PRIVATE_REDIRECT', str(caught.exception))
        self.assertFalse((target / 'auth').exists())

    def test_registry_ancestor_reparse_points_are_rejected(self):
        parent = self.root / 'config'
        parent.mkdir()
        settings = self.settings('https://documents.example/mcp')
        settings.mcp.registry_file = parent / 'mcp/servers.yaml'
        original_lstat = Path.lstat

        def lstat(path, *args, **kwargs):
            if path == parent:
                return SimpleNamespace(st_mode=stat.S_IFDIR, st_file_attributes=0x400)
            return original_lstat(path, *args, **kwargs)

        with patch('pathlib.Path.lstat', new=lstat), self.assertRaisesRegex(ConfigurationError, 'reparse points'):
            PrivateOAuthStore(settings, 'documents', settings.mcp.servers['documents'])
        self.assertEqual(list(parent.iterdir()), [])

    def test_registry_ancestor_inspection_errors_fail_safely(self):
        settings = self.settings('https://documents.example/mcp')
        with patch('noca_agent.mcp_oauth.linked_path', side_effect=PermissionError('PRIVATE_PATH')), \
                self.assertRaisesRegex(ConfigurationError, 'Cannot inspect MCP registry directories') as caught:
            PrivateOAuthStore(settings, 'documents', settings.mcp.servers['documents'])
        self.assertNotIn('PRIVATE_PATH', str(caught.exception))
        self.assertFalse((self.root / 'auth').exists())

    async def test_canonical_and_relative_registry_paths_support_missing_directories(self):
        settings = self.settings('https://documents.example/mcp')
        settings.mcp.registry_file = self.root / 'new/mcp/servers.yaml'
        store = PrivateOAuthStore(settings, 'documents', settings.mcp.servers['documents'])
        self.assertFalse((self.root / 'new').exists())
        settings.mcp.registry_file = Path('new/mcp/servers.yaml')
        with patch('os.getcwd', return_value=str(self.root)):
            relative_store = PrivateOAuthStore(settings, 'documents', settings.mcp.servers['documents'])
        self.assertEqual(relative_store.directory, store.directory)
        await store.put('token', {'secret': 'TEST_LOCAL_SECRET'})
        self.assertEqual(await relative_store.get('token'), {'secret': 'TEST_LOCAL_SECRET'})
        self.assertNotIn(b'TEST_LOCAL_SECRET', store._path('token', None).read_bytes())
        relative_store.clear()
        self.assertFalse(store.directory.exists())

    @unittest.skipUnless(sys.platform == 'win32', 'requires native Windows junctions')
    def test_native_windows_registry_junction_is_rejected(self):
        target = self.root / 'actual'
        target.mkdir()
        junction = self.root / 'junction'
        subprocess.run(['cmd', '/c', 'mklink', '/J', str(junction), str(target)],
                       check=True, capture_output=True)
        self.addCleanup(junction.rmdir)
        settings = self.settings('https://documents.example/mcp')
        settings.mcp.registry_file = junction / 'mcp/servers.yaml'
        with self.assertRaisesRegex(ConfigurationError, 'reparse points'):
            PrivateOAuthStore(settings, 'documents', settings.mcp.servers['documents'])
        self.assertEqual(list(target.iterdir()), [])

    async def test_callback_ignores_wrong_state_then_accepts_valid_state(self):
        callback = LoopbackCallback()
        callback.state = 'expected-state'
        async with callback.listen(0) as port:
            async with httpx2.AsyncClient() as client:
                bad = await client.get(f'http://127.0.0.1:{port}/callback?code=PRIVATE_CODE&state=wrong')
                self.assertEqual(bad.status_code, 400)
                self.assertFalse(callback.result.done())
                good = await client.get(f'http://127.0.0.1:{port}/callback?code=valid&state=expected-state')
                self.assertEqual(good.status_code, 200)
                self.assertEqual((await callback.result).code, 'valid')

    async def test_missing_client_is_safe(self):
        with oauth_server(dynamic=False) as (endpoint, _):
            settings = self.settings(endpoint)
            with patch('noca_agent.mcp_oauth.open_browser', side_effect=AssertionError('unsupported registration opened a browser')), self.assertRaises(MCPConnectionError) as caught:
                await login_server(settings, 'documents', timeout=10)
            self.assertEqual(caught.exception.code, 'mcp_oauth_client_id_required')

    async def test_timeout_before_authorization_is_safe(self):
        @asynccontextmanager
        async def blocked_source():
            # The deadline must also cover setup before any browser event.
            await asyncio.Event().wait()
            yield

        settings = self.settings('https://documents.example/PRIVATE', client_id='custom-client')
        events = []
        with patch('noca_agent.mcp.server_toolset', return_value=blocked_source()), \
                patch('noca_agent.mcp_oauth.open_browser') as browser, \
                self.assertRaises(MCPConnectionError) as caught:
            await login_server(settings, 'documents', timeout=0.1, progress=events.append)
        self.assertEqual(caught.exception.code, 'mcp_oauth_timeout')
        self.assertEqual(events, [])
        self.assertNotIn('PRIVATE', str(caught.exception))
        browser.assert_not_called()

    async def test_browser_launch_failure_reports_manual_authorization(self):
        settings = self.settings('https://documents.example/mcp', client_id='custom-client')
        callback = LoopbackCallback()
        self.addCleanup(callback.result.cancel)
        events = []
        provider = oauth_provider(settings, 'documents', settings.mcp.servers['documents'],
                                  callback=callback, port=8123, progress=events.append)
        url = 'https://identity.example/authorize?state=expected-state'
        with patch('noca_agent.mcp_oauth.open_browser', return_value=False) as browser:
            await provider.redirect_handler(url)
        browser.assert_called_once_with(url)
        self.assertEqual(callback.state, 'expected-state')
        self.assertEqual(events, [
            {'event': 'mcp_oauth_authorize', 'authorization_url': url},
            {'event': 'mcp_oauth_browser_status', 'opened': False},
        ])

    def test_macos_uses_native_url_launcher_and_reports_failures(self):
        url = 'https://identity.example/authorize?state=public-state'
        with patch('noca_agent.mcp_host.sys.platform', 'darwin'), patch.dict('os.environ', {'BROWSER': ''}), \
                patch('noca_agent.mcp_host.subprocess.run') as launch, patch('webbrowser.open') as browser:
            launch.return_value.returncode = 0
            self.assertTrue(open_browser(url))
            self.assertEqual(launch.call_args.args, (['/usr/bin/open', url],))
            launch.return_value.returncode = 1
            self.assertFalse(open_browser(url))
            launch.side_effect = subprocess.TimeoutExpired('open', 10)
            self.assertFalse(open_browser(url))
            browser.assert_not_called()
        with patch('noca_agent.mcp_host.sys.platform', 'darwin'), patch.dict('os.environ', {'BROWSER': 'test-browser %s'}), \
                patch('noca_agent.mcp_host.subprocess.run') as launch, patch('webbrowser.open', return_value=True) as browser:
            self.assertTrue(open_browser(url))
            browser.assert_called_once_with(url)
            launch.assert_not_called()

    @unittest.skipIf(sys.platform == 'win32', 'POSIX permissions; Windows uses user-scoped DPAPI')
    async def test_unsafe_credential_permissions_and_corruption_fail_closed(self):
        settings = self.settings('https://documents.example/mcp', client_id='custom-client')
        store = PrivateOAuthStore(settings, 'documents', settings.mcp.servers['documents'])
        await store.put('k', {'secret': 'PRIVATE_ACCESS'}, collection='test')
        key = store.directory / 'key'
        key.chmod(0o644)
        with self.assertRaises(ConfigurationError):
            await store.get('k', collection='test')
        key.chmod(0o600)
        store._path('k', 'test').write_bytes(b'PRIVATE_INVALID_TOKEN')
        with self.assertRaises(ConfigurationError) as caught:
            await store.get('k', collection='test')
        self.assertNotIn('PRIVATE', str(caught.exception))

    @unittest.skipUnless(sys.platform == 'linux', 'requires Linux credential reference retirement')
    async def test_interrupted_cleanup_reports_force_login_and_recovers(self):
        """Keep interrupted retirement actionable and recover through forced login."""
        from noca_agent import credentials

        with oauth_server() as (endpoint, state):
            settings = self.settings(endpoint, client_id='custom-client')
            store = PrivateOAuthStore(settings, 'documents', settings.mcp.servers['documents'])
            await store.put('token', {'secret': 'PRIVATE_CACHED_SECRET'})
            key = store.directory / 'key'
            marker = key.read_bytes()
            original_unlink = Path.unlink

            def interrupt_cleanup(path, *args, **kwargs):
                """Stop the first cache unlink after the backend key is retired."""
                if path.parent == store.directory:
                    raise InterruptedError('PRIVATE_CLEANUP_DETAIL')
                return original_unlink(path, *args, **kwargs)

            with patch.object(Path, 'unlink', autospec=True, side_effect=interrupt_cleanup):
                with self.assertRaisesRegex(ConfigurationError, 'Cannot clear') as caught:
                    store.clear()
            self.assertNotIn('PRIVATE', str(caught.exception))
            self.assertEqual(key.read_bytes(), marker)
            with self.assertRaisesRegex(ConfigurationError, '^credential_missing$'):
                credentials.unprotect_key(marker)

            for operation in ('read', 'write'):
                with self.subTest(operation=operation):
                    with self.assertRaisesRegex(ConfigurationError, 'mcp-login --force') as caught:
                        if operation == 'read':
                            await store.get('token')
                        else:
                            await store.put('token', {'secret': 'PRIVATE_NEW_SECRET'})
                    self.assertNotIn('PRIVATE', str(caught.exception))
            with patch('noca_agent.mcp_oauth.open_browser') as browser:
                with self.assertRaisesRegex(ConfigurationError, 'mcp-login --force'):
                    await login_server(settings, 'documents', timeout=15)
                browser.assert_not_called()
            with patch('noca_agent.mcp_oauth.open_browser', side_effect=browser_visit):
                result = await login_server(settings, 'documents', timeout=15, force=True)
            self.assertTrue(result['authenticated'])
            self.assertEqual(state['authorization_requests'], 1)
            self.assertNotEqual(key.read_bytes(), marker)
            self.assertIsNone(await store.get('token'))
            self.assertTrue(logout_server(settings, 'documents')['credentials_cleared'])
            self.assertFalse(store.directory.exists())

    @unittest.skipIf(sys.platform == 'win32', 'requires POSIX symbolic links')
    async def test_force_login_rejects_linked_credential_directories_and_keys(self):
        """Forced cleanup must leave linked credential files and targets untouched."""
        for kind in ('directory', 'key'):
            with self.subTest(kind=kind):
                settings = self.settings('https://documents.example/mcp', client_id=kind)
                store = PrivateOAuthStore(settings, 'documents', settings.mcp.servers['documents'])
                await store.put('token', {'secret': 'PRIVATE_CACHED_SECRET'})
                source = store.directory if kind == 'directory' else store.directory / 'key'
                target = self.root / ('PRIVATE_TARGET_' + kind)
                source.rename(target)
                source.symlink_to(target, target_is_directory=kind == 'directory')
                saved = {p.name: p.read_bytes() for p in target.iterdir()} if kind == 'directory' else target.read_bytes()
                with patch('noca_agent.mcp_oauth.oauth_provider') as provider:
                    with self.assertRaises(ConfigurationError) as caught:
                        await login_server(settings, 'documents', timeout=1, force=True)
                    provider.assert_not_called()
                self.assertNotIn('PRIVATE', str(caught.exception))
                self.assertTrue(source.is_symlink())
                actual = {p.name: p.read_bytes() for p in target.iterdir()} if kind == 'directory' else target.read_bytes()
                self.assertEqual(actual, saved)

    async def test_windows_store_protects_key_and_supports_login_refresh_and_logout(self):
        from cryptography.fernet import Fernet
        # Exercise the Windows storage branch on any host, with a synthetic OS
        # key protector. Native DPAPI is covered separately on Windows runners.
        protector = Fernet(Fernet.generate_key())
        def protect(value, *, decrypt):
            return protector.decrypt(value) if decrypt else protector.encrypt(value)
        with patch('noca_agent.mcp_host.windows_host', return_value=True), \
                patch('noca_agent.mcp_host._windows_data_protection', side_effect=protect) as native:
            await self.test_browser_pkce_cache_refresh_logout_and_no_tool_calls()
            settings = self.settings('https://documents.example/mcp', client_id='custom-client')
            store = PrivateOAuthStore(settings, 'documents', settings.mcp.servers['documents'])
            await store.put('token', {'secret': 'TEST_WINDOWS_SECRET'})
            protected_key = (store.directory / 'key').read_bytes()
            self.assertNotEqual(protected_key, protector.decrypt(protected_key))
            self.assertEqual((await store.get('token'))['secret'], 'TEST_WINDOWS_SECRET')
            self.assertTrue(any(not call.kwargs['decrypt'] for call in native.call_args_list))
            self.assertTrue(any(call.kwargs['decrypt'] for call in native.call_args_list))
            with patch('noca_agent.mcp_host._windows_data_protection', side_effect=ConfigurationError('Cannot unlock Windows key')):
                with self.assertRaises(ConfigurationError):
                    await store.get('token')
            store._path('token', None).write_bytes(b'invalid-encrypted-record')
            with self.assertRaises(ConfigurationError):
                await store.get('token')

    async def test_windows_protection_failure_never_saves_a_plain_key(self):
        settings = self.settings('https://documents.example/mcp', client_id='custom-client')
        store = PrivateOAuthStore(settings, 'documents', settings.mcp.servers['documents'])
        with patch('noca_agent.mcp_host.windows_host', return_value=True), \
                patch('noca_agent.mcp_host._windows_data_protection', side_effect=ConfigurationError('Windows protection unavailable')):
            with self.assertRaises(ConfigurationError):
                await store.put('token', {'secret': 'TEST_WINDOWS_SECRET'})
        self.assertEqual(list(store.directory.iterdir()), [])

    def test_oauth_rejects_stdio_unsafe_http_and_conflicting_authorization(self):
        for values in [{'command': 'python'}, {'url': 'http://public.example/mcp'},
                       {'url': 'https://documents.example', 'authorization': 'PRIVATE'},
                       {'url': 'https://documents.example', 'headers_env': {'authorization': 'TOKEN'}}]:
            with self.subTest(values=values), self.assertRaises(ValueError):
                MCPServerSettings(**values, oauth={})
