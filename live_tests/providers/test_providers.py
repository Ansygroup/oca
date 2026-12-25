# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Offline contracts for the public CLI workflow and independent file scorer."""
from contextlib import nullcontext
import io
import json
import subprocess
from pathlib import Path
import tempfile
import unittest
from unittest.mock import Mock, patch

import run
import scorer


class ProviderTests(unittest.TestCase):
    def setUp(self):
        sockets = patch('run.socket.socket')
        self.socket = sockets.start()
        self.addCleanup(sockets.stop)

    def test_fixed_router_port_conflict_fails_before_mutation(self):
        with tempfile.TemporaryDirectory() as directory:
            state = Path(directory)
            listener = self.socket.return_value.__enter__.return_value
            listener.bind.side_effect = OSError('occupied')
            with self.assertRaisesRegex(RuntimeError, 'port 8090 is unavailable'):
                run.preflight(state)
            listener.bind.assert_called_once_with(('0.0.0.0', 8090))
            self.assertEqual(list(state.iterdir()), [])

    def test_fixed_router_port_check_allows_recently_closed_connections(self):
        run.require_router_port_available()
        listener = self.socket.return_value.__enter__.return_value
        listener.setsockopt.assert_called_once_with(run.socket.SOL_SOCKET, run.socket.SO_REUSEADDR, 1)
        listener.bind.assert_called_once_with(('0.0.0.0', 8090))

    def test_commands_share_one_redacted_log(self):
        with tempfile.TemporaryDirectory() as directory:
            output = Path(directory)
            secret = "private'key"
            runner = run.Runner('/fake/noca', {'OPENAI_API_KEY': secret}, output)
            results = [subprocess.CompletedProcess([], 0, 'first ' + secret, ''),
                       subprocess.CompletedProcess([], 1, '', 'failed ' + secret)]
            with patch('run.subprocess.run', side_effect=results) as execute:
                self.assertEqual(runner.command(['echo', secret]), 'first [REDACTED]')
                with self.assertRaisesRegex(RuntimeError, r'commands.log, command #2'):
                    runner.cli_command('task', 'status')
            self.assertEqual(execute.call_args_list[0].args[0], ['echo', secret])
            self.assertEqual([p.name for p in output.iterdir()], ['commands.log'])
            log = (output / 'commands.log').read_text()
            self.assertNotIn(secret, log)
            self.assertIn("$ echo '[REDACTED]'", log)
            self.assertIn('stdout:\nfirst [REDACTED]', log)
            self.assertIn('stderr:\nfailed [REDACTED]', log)
            self.assertIn('exit: 0', log)
            self.assertIn('exit: 1', log)
            self.assertLess(log.index('Command #1'), log.index('Command #2'))

    def test_command_timeout_preserves_partial_redacted_output(self):
        with tempfile.TemporaryDirectory() as directory:
            runner = run.Runner('/fake/noca', {'NVIDIA_API_KEY': 'secret'}, Path(directory))
            failure = subprocess.TimeoutExpired(['echo'], 3, output=b'partial secret', stderr=b'error secret')
            with patch('run.subprocess.run', side_effect=failure):
                with self.assertRaisesRegex(RuntimeError, r'commands.log, command #1'):
                    runner.command(['echo'], timeout=3)
            log = (Path(directory) / 'commands.log').read_text()
            self.assertIn('partial [REDACTED]', log)
            self.assertIn('error [REDACTED]', log)
            self.assertIn('timeout after 3s', log)
            self.assertNotIn('secret', log)

    def test_command_launch_failure_is_logged(self):
        with tempfile.TemporaryDirectory() as directory:
            runner = run.Runner('/missing/noca', {}, Path(directory))
            with patch('run.subprocess.run', side_effect=FileNotFoundError('missing executable')):
                with self.assertRaisesRegex(RuntimeError, 'could not start'):
                    runner.cli_command('version')
            log = (Path(directory) / 'commands.log').read_text()
            self.assertIn('$ /missing/noca version', log)
            self.assertIn('missing executable', log)
            self.assertIn('exit: could not start', log)

    def test_dotenv_precedence_and_no_execution(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            providers = root / 'live_tests' / 'providers'
            providers.mkdir(parents=True)
            parent, local = root / '.env', providers / '.env'
            parent.write_text('export NVIDIA_API_KEY="parent"\nOPENAI_API_KEY=parent\nIGNORED=secret\n')
            local.write_text("NVIDIA_API_KEY='$(touch never)' # literal\nANTHROPIC_API_KEY=local\n")
            env = run.load_env({'OPENAI_API_KEY': 'exported'}, [parent, local])
            self.assertEqual(env, {'NVIDIA_API_KEY': '$(touch never)',
                                  'OPENAI_API_KEY': 'exported', 'ANTHROPIC_API_KEY': 'local'})
            self.assertEqual(run.load_env({}, [parent, local])['OPENAI_API_KEY'], 'parent')
            self.assertFalse((root / 'never').exists())

    def test_dotenv_missing_files_and_empty_environment_values(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / '.env'
            path.write_text('OPENAI_API_KEY=file-value\n')
            environ = {'OPENAI_API_KEY': '', 'UNRELATED': 'preserved'}
            self.assertEqual(run.load_env(environ, [path, path.with_name('missing.env')]),
                             {'OPENAI_API_KEY': 'file-value', 'UNRELATED': 'preserved'})
            self.assertEqual(environ['OPENAI_API_KEY'], '')

    def test_dotenv_unquoted_spaces_report_location_without_secret(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / '.env'
            path.write_text('# comment\nOPENAI_API_KEY=private secret\n')
            with self.assertRaises(ValueError) as caught:
                run.load_env({}, [path])
            self.assertEqual(str(caught.exception), f'{path}:2: quote values containing spaces')

    def test_dotenv_error_does_not_echo_secret(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / '.env'
            path.write_text('OPENAI_API_KEY="private-secret')
            with self.assertRaises(ValueError) as caught:
                run.load_env({}, [path])
            self.assertNotIn('private-secret', str(caught.exception))

    def test_dotenv_whitespace_and_long_malformed_input(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / '.env'
            path.write_text(' ' * 100000 + '!\n' +
                            'export ' + ' ' * 100000 + '!\n' +
                            '  export\t OPENAI_API_KEY = "a=b" # comment\n' +
                            'exportOPENAI_API_KEY=ignored\n' +
                            'ANTHROPIC_API_KEY=\n')
            self.assertEqual(run.load_env({}, [path]),
                             {'OPENAI_API_KEY': 'a=b', 'ANTHROPIC_API_KEY': ''})

    def test_manifest_cli_scalar_is_bounded_to_one_line(self):
        for value, expected in (('/opt/openshell', '/opt/openshell'),
                                ('/Users/Test User/.noca/openshell', '/Users/Test User/.noca/openshell'),
                                ("/Users/O'Neil/.noca/openshell", "/Users/O'Neil/.noca/openshell"),
                                ('/Users/dev#1/openshell', '/Users/dev#1/openshell'),
                                ("'/Users/O''Neil/openshell'", "/Users/O'Neil/openshell"),
                                ("'/Users/Test #1/openshell'", '/Users/Test #1/openshell'),
                                ('"/Users/Test\\tUser/openshell"', '/Users/Test\tUser/openshell'),
                                ('"/Users/dev#1/openshell"', '/Users/dev#1/openshell'),
                                ('"/path with spaces/openshell"', '/path with spaces/openshell')):
            self.assertEqual(run.manifest_cli_path('other: ignored\ncli_path: ' + value + '\n'), expected)
        for value in ('', ' ' * 100000, "''", '# comment', '#comment',
                      '"/unterminated', "'/unterminated", "'/unescaped'quote'", 'relative/path'):
            with self.subTest(value=value[:20]), self.assertRaisesRegex(RuntimeError, 'pinned CLI'):
                run.manifest_cli_path('cli_path: ' + value + '\nother: /wrong\n')

    def test_scorer_requires_native_evidence_and_exact_file(self):
        with tempfile.TemporaryDirectory() as directory:
            marker = Path(directory) / 'proof.txt'
            fixture = {'filename': marker.name, 'expected_content': 'token\n'}
            task = {'state': 'completed', 'status': 'succeeded', 'used_requests': 3,
                    'steps': [{'observations': [
                        {'tool': 'task_command', 'result': {'return_code': 0, 'cwd': directory}}]}]}
            marker.write_text('token\n')
            self.assertTrue(scorer.score(fixture, task)['passed'])
            marker.write_text('wrong\n')
            self.assertFalse(scorer.score(fixture, task)['passed'])
            marker.write_text('token\n')
            for state in ('failed', 'awaiting_feedback', 'running'):
                task['state'] = state
                self.assertFalse(scorer.score(fixture, task)['passed'])
            task['state'] = 'completed'
            task['steps'] = []
            self.assertFalse(scorer.score(fixture, task)['passed'])
            marker.unlink()
            self.assertFalse(scorer.score(fixture, task)['passed'])

    def test_scorer_waits_for_agent_process_exit(self):
        events = {'events': [{'kind': 'runner_acquired', 'data': {'pid': 123}}]}
        with patch('scorer.os.kill', side_effect=[None, ProcessLookupError]), patch('scorer.time.sleep'):
            scorer.wait_for_exit(events)
        with self.assertRaisesRegex(RuntimeError, 'No valid'):
            scorer.wait_for_exit({'events': []})
        with self.assertRaisesRegex(RuntimeError, 'not exited'):
            scorer.wait_for_exit(events, timeout=0)

    def test_existing_gateway_rejected_before_mutation(self):
        with tempfile.TemporaryDirectory() as directory:
            state = Path(directory)
            manifest = state / 'openshell/gateway/manifest.yaml'
            manifest.parent.mkdir(parents=True)
            manifest.write_text('existing gateway')
            with self.assertRaisesRegex(RuntimeError, 'already exists'):
                run.preflight(state)
            self.assertEqual(manifest.read_text(), 'existing gateway')

    def test_configs_preserve_models(self):
        expected = {'nvidia': 'nvidia/nemotron-3.5-lightning-30b-a3b',
                    'openai': 'gpt-6-luna', 'anthropic': 'claude-sonnet-5-5'}
        for provider, model in expected.items():
            config = json.loads((run.HERE / 'configs' / f'{provider}.json').read_text())
            self.assertEqual(list(config['routes']), ['live-test/file-writer'])
            self.assertEqual(config['routes']['live-test/file-writer']['model'], model)
            self.assertEqual(config['providers'][provider]['api_key_env'], provider.upper() + '_API_KEY')

    def test_unexpected_feedback_and_timeout_fail(self):
        runner = Mock()
        runner.cli_command.return_value = json.dumps({'state': 'awaiting_feedback', 'requests': [
            {'id': 'r1', 'status': 'pending', 'payload': {'approvals': [
                {'tool': 'task_command', 'args': {'command': 'cat proof'}}]}}]})
        with self.assertRaisesRegex(RuntimeError, 'unexpectedly requested'):
            run.wait_for_task(runner, 'sb', 'task')
        runner.cli_command.assert_called_once_with('task', 'status', 'sb', '--task-id', 'task')
        with self.assertRaisesRegex(RuntimeError, 'exceeded'):
            run.wait_for_task(runner, 'sb', 'task', timeout=0)

    def test_cleanup_failure_retains_backup_and_gateway_until_recovery(self):
        with tempfile.TemporaryDirectory() as directory:
            home = Path(directory)
            state = home / '.noca'
            state.mkdir(mode=0o700)
            router = state / 'router.yaml'
            router.write_text('original config')
            manifest = state / 'openshell/gateway/manifest.yaml'

            def command(_runner, args, timeout=300):
                if list(args[-2:]) == ['gateway', 'start']:
                    manifest.parent.mkdir(parents=True)
                    manifest.write_text('partial gateway')
                    raise RuntimeError('gateway startup failed')
                if list(args[-2:]) == ['gateway', 'status']:
                    return json.dumps({'gateway': 'partial-gateway'})
                if list(args[-3:]) == ['gateway', 'destroy', '--yes']:
                    raise RuntimeError('gateway cleanup failed')
                return ''

            with patch('run.Path.home', return_value=home), patch('run.shutil.which', return_value=None), \
                    patch('run.socket.socket') as sock, patch.object(run.Runner, 'command', command):
                sock.return_value.__enter__.return_value.getsockname.return_value = ('127.0.0.1', 12345)
                with self.assertRaisesRegex(RuntimeError, 'backup retained'):
                    run.run_provider('/fake/noca', {}, run.HERE / 'configs/openai.json', home / 'output', 'local-mac')
            self.assertTrue(manifest.exists())
            self.assertNotEqual(router.read_text(), 'original config')
            backup = run.StateBackup(state)
            self.assertTrue((backup.root / 'manifest.json').exists())
            with self.assertRaisesRegex(RuntimeError, 'Unrestored'):
                run.preflight(state)
            manifest.unlink()  # Simulate successful manual gateway cleanup.
            backup.restore(lambda state: run.preflight(state, restoring=True), Mock())
            self.assertEqual(router.read_text(), 'original config')
            self.assertFalse(backup.root.exists())

    def test_main_stops_after_cleanup_failure(self):
        with tempfile.TemporaryDirectory() as directory:
            home = Path(directory)
            def failed_provider(*args):
                (home / '.noca' / run.BACKUP_NAME).mkdir(parents=True)
                raise RuntimeError('cleanup failed')
            argv = ['run.py', 'anthropic', 'nvidia', '--vm', 'local', '--cli', '/fake/noca',
                    '--output', str(home / 'output')]
            with patch('run.Path.home', return_value=home), patch('run.sys.argv', argv), \
                    patch('run.load_env', return_value={'ANTHROPIC_API_KEY': 'fake', 'NVIDIA_API_KEY': 'fake'}) as load_env, \
                    patch('run.run_provider', side_effect=failed_provider) as provider:
                self.assertEqual(run.main(), 1)
            self.assertEqual(load_env.call_args.args[1], [run.REPO / '.env', run.HERE / '.env'])
            self.assertEqual(provider.call_count, 1)
            summary = json.loads((home / 'output/summary.json').read_text())
            self.assertEqual(set(summary), {'anthropic'})
            self.assertFalse(summary['anthropic']['passed'])

    def test_invalid_cli_arguments_fail_before_build_or_provider_calls(self):
        cases = ([], ['--vm', 'local', 'unknown'],
                 ['--vm', 'local', '--env-file', '/missing/provider-test.env'],
                 ['--vm', 'local', 'openai'])
        for args in cases:
            with self.subTest(args=args), patch('run.sys.argv', ['run.py', *args]), \
                    patch('run.load_env', return_value={}), patch('run.sys.stderr', new_callable=io.StringIO), \
                    patch('run.subprocess.run') as build, patch('run.run_provider') as provider:
                with self.assertRaises(SystemExit) as caught:
                    run.main()
                self.assertEqual(caught.exception.code, 2)
                build.assert_not_called()
                provider.assert_not_called()

    def test_main_deduplicates_providers_and_removes_gateway_overrides(self):
        with tempfile.TemporaryDirectory() as directory:
            home = Path(directory)
            argv = ['run.py', 'openai', 'nvidia', 'openai', '--vm', 'local',
                    '--cli', '/fake/noca', '--output', str(home / 'output')]
            env = {'OPENAI_API_KEY': 'fake', 'NVIDIA_API_KEY': 'fake',
                   'OPENSHELL_GATEWAY': 'old', 'OPENSHELL_GATEWAY_ENDPOINT': 'old',
                   'OPENSHELL_WORKSPACE': 'old'}
            with patch('run.Path.home', return_value=home), patch('run.sys.argv', argv), \
                    patch('run.load_env', return_value=env), patch('run.subprocess.run') as build, \
                    patch('run.run_provider') as provider:
                self.assertEqual(run.main(), 0)
            self.assertEqual([call.args[2].stem for call in provider.call_args_list], ['openai', 'nvidia'])
            self.assertEqual(set(provider.call_args.args[1]), {'OPENAI_API_KEY', 'NVIDIA_API_KEY'})
            build.assert_not_called()
            self.assertEqual(json.loads((home / 'output/summary.json').read_text()),
                             {'openai': {'passed': True}, 'nvidia': {'passed': True}})

    def _workflow_command(self, manifest, commands, failure, args):
        args = list(map(str, args))
        commands.append(args)
        if args[-2:] == ['gateway', 'start']:
            manifest.parent.mkdir(parents=True)
            manifest.write_text('cli_path: /fake/openshell\n')
            return json.dumps({'gateway': 'fresh', 'server': 'http://localhost:1234'})
        if args[-2:] == ['sandbox', 'list']:
            return json.dumps({'sandboxes': [{'name': 'fresh-sandbox', 'state': 'ready'}]})
        if args[1:3] == ['task', 'start'] and failure == 'task':
            raise RuntimeError('task failed to start')
        if args[1:3] == ['task', 'status']:
            return json.dumps({'state': 'completed'})
        if args[1:3] in (['task', 'result'], ['task', 'events']):
            return '{}'
        if 'exec' in args:
            if args[-1] == '/app/config/config.toml':
                self.assertEqual(args[-3], 'import os, sys; os.replace(sys.argv[1], sys.argv[2])')
                self.assertRegex(args[-2], r'^/app/config/router-e2e-[a-f0-9]{32}\.toml$')
                return ''
            self.assertIn('/sandbox/workspace/scorer.py', args)
            return json.dumps({'passed': True})
        if args[-2:] == ['router', 'stop'] and failure == 'router':
            raise RuntimeError('router stop failed')
        if args[-3:] == ['gateway', 'destroy', '--yes']:
            if failure == 'gateway':
                raise RuntimeError('gateway cleanup failed')
            manifest.unlink()
        return ''

    def _assert_workflow_commands(self, commands, output, failure):
        task_fails = failure == 'task'
        execs = [cmd for cmd in commands if 'exec' in cmd]
        self.assertEqual(len(execs), 1 if task_fails else 2)
        uploads = [cmd for cmd in commands if cmd[1:3] == ['sandbox', 'upload']]
        self.assertEqual(len(uploads), 2 if task_fails else 5)
        for upload in uploads:
            self.assertIn('--no-git-ignore', upload)
        self.assertNotEqual(Path(uploads[0][-2]).name, 'config.toml')
        self.assertEqual(Path(uploads[0][-2]).read_text(), (output / 'config.toml').read_text())
        self.assertLess(commands.index(uploads[0]), commands.index(execs[0]))
        self.assertLess(commands.index(execs[0]), commands.index(uploads[1]))
        self.assertIn('reasoning_effort = "none"', (output / 'config.toml').read_text())
        start = next(cmd for cmd in commands if cmd[1:3] == ['task', 'start'])
        self.assertNotIn('--local', start)
        self.assertIn(['/fake/noca', 'sandbox', 'link', 'fresh-sandbox', 'local-mac'], commands)
        self.assertLess(commands.index(uploads[1]), commands.index(start))
        self.assertTrue(any(cmd[1:4] == ['router', 'provider', 'create'] for cmd in commands))
        self.assertTrue(any(cmd[1:4] == ['router', 'route', 'add'] for cmd in commands))
        self.assertIn('--approve-tools', start)
        self.assertFalse(any('noca_agent' in cmd for cmd in commands))
        destroy_index = next(i for i, cmd in enumerate(commands) if cmd[-3:] == ['gateway', 'destroy', '--yes'])
        self.assertEqual(commands[destroy_index - 1][-2:], ['router', 'stop'])
        self.assertEqual(destroy_index, len(commands) - 1)
        self.assertFalse(any(cmd[:2] == ['docker', 'network'] for cmd in commands))

    def _check_provider_workflow(self, home, failure):
        state = home / run.STATE_DIR_NAME
        state.mkdir()
        router = state / 'router.yaml'
        router.write_text('original router config')
        manifest = state / run.GATEWAY_MANIFEST
        commands = []

        def command(_runner, args, timeout=300):
            return self._workflow_command(manifest, commands, failure, args)

        expected_error = 'task failed' if failure == 'task' else 'backup retained'
        outcome = self.assertRaisesRegex(RuntimeError, expected_error) if failure else nullcontext()
        with patch('run.Path.home', return_value=home), patch('run.shutil.which', return_value=None), \
                patch('run.socket.socket') as sock, patch.object(run.Runner, 'command', command):
            sock.return_value.__enter__.return_value.getsockname.return_value = ('127.0.0.1', 12345)
            with outcome:
                run.run_provider('/fake/noca', {}, run.HERE / 'configs/openai.json', home / 'output', 'local-mac')
        self._assert_workflow_commands(commands, home / 'output', failure)
        if failure in ('gateway', 'router'):
            self.assertNotEqual(router.read_text(), 'original router config')
            self.assertTrue((state / run.BACKUP_NAME / 'manifest.json').exists())
        else:
            self.assertEqual(router.read_text(), 'original router config')
            self.assertFalse((state / run.BACKUP_NAME).exists())
        self.assertEqual(manifest.exists(), failure == 'gateway')

    def test_public_setup_upload_task_score_and_failure_cleanup(self):
        for failure in (None, 'task', 'gateway', 'router'):
            with self.subTest(failure=failure), tempfile.TemporaryDirectory() as directory:
                self._check_provider_workflow(Path(directory), failure)


if __name__ == '__main__':
    unittest.main()
