# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Real tool permission checks; CI runs these in the deployed Linux image."""
import asyncio
import json
import os
from pathlib import Path
import shlex
import shutil
import sys
import tempfile
import unittest
from unittest.mock import patch
from contextlib import redirect_stderr
from io import StringIO

from pydantic_ai import ModelRetry
from noca_agent.clients import ServiceClients, ServiceError
from noca_agent.config import load_settings
from noca_agent.profiles import profile_tools
from noca_agent.task_command import prepare_workspace, task_workspace, run_local_command


class TaskWorkspaceTests(unittest.TestCase):
    def test_task_identity_is_not_a_model_selected_path(self):
        self.assertEqual(task_workspace(Path('/state/a')), task_workspace(Path('/state/a')))
        self.assertNotEqual(task_workspace(Path('/state/a')), task_workspace(Path('/state/b')))
        self.assertNotEqual(task_workspace(Path('/other/a')), task_workspace(Path('/state/a')))
        self.assertEqual(task_workspace(Path('/state/a')).parent.parent, Path('/tmp').resolve())

    def test_symlink_workspace_is_rejected(self):
        with tempfile.TemporaryDirectory() as directory:
            identity = Path(directory) / 'identity'
            root = prepare_workspace(identity)
            root.rmdir()
            root.symlink_to(directory, target_is_directory=True)
            try:
                with self.assertRaises(ServiceError):
                    prepare_workspace(identity)
            finally:
                root.unlink()


class UnsupportedPlatformTests(unittest.IsolatedAsyncioTestCase):
    async def test_no_unrestricted_fallback(self):
        with patch('noca_agent.task_command.sys.platform', 'unsupported'):
            with self.assertRaisesRegex(ServiceError, 'task_write_guard_unavailable'):
                await run_local_command(Path('/state/a'), 'echo unsafe', 1)

    async def test_failed_guard_reports_underlying_error(self):
        from noca_agent import _write_guard
        captured = StringIO()
        with (patch.object(sys, 'argv', ['guard', '/tmp', 'command', 'echo unsafe']),
              patch.object(_write_guard, 'restrict_writes', side_effect=OSError(1, 'Landlock restrict_self')),
              redirect_stderr(captured)):
            self.assertEqual(_write_guard.main(), 125)
        self.assertIn('Landlock restrict_self', captured.getvalue())
        self.assertIn('[Errno 1]', captured.getvalue())

    async def test_failed_guard_never_executes_command(self):
        from noca_agent import _write_guard
        with (patch.object(sys, 'argv', ['guard', '/tmp', 'command', 'echo unsafe']),
              patch.object(_write_guard, 'restrict_writes', side_effect=OSError('blocked')),
              patch.object(_write_guard.os, 'execv') as execute,
              redirect_stderr(StringIO())):
            self.assertEqual(_write_guard.main(), 125)
            execute.assert_not_called()


class TaskCommandEnvironmentTests(unittest.IsolatedAsyncioTestCase):
    async def test_terminal_profile_only_inherits_allowed_environment(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory) / 'task'
            async with ServiceClients(load_settings(environ={})) as clients:
                tools = {tool.__name__: tool for tool in
                         profile_tools('terminal_use', clients, Path(directory) / 'identity')}
                inherited = {
                    'PATH': os.defpath, 'LANG': 'C', 'LC_ALL': 'C', 'OPENSHELL': 'true',
                    'HOME': '/parent-home', 'TMPDIR': '/parent-tmp',
                    'XDG_CACHE_HOME': '/parent-cache', 'PYTHONDONTWRITEBYTECODE': '0',
                    'API_TOKEN': 'secret', 'NOCA_AGENT_AUTH_TOKEN': 'agent-secret',
                }
                # Exercise a real Bash child on every platform; Linux guard behavior
                # is covered separately by TaskCommandTests.
                with (patch.dict(os.environ, inherited, clear=True),
                      patch('noca_agent.task_command.task_workspace', return_value=root),
                      patch('noca_agent.task_command.guarded_argv',
                            side_effect=lambda root, action, command:
                            ['/bin/bash', '--noprofile', '--norc', '-c', command])):
                    result = await tools['task_command'](
                        shlex.quote(sys.executable) + ' -c ' +
                        shlex.quote('import json, os; print(json.dumps(dict(os.environ)))'))
                self.assertEqual(result['return_code'], 0, result)
                environment = json.loads(result['stdout'])
                for key in ('PATH', 'LANG', 'LC_ALL', 'OPENSHELL'):
                    self.assertEqual(environment[key], inherited[key])
                for key in ('HOME', 'TMPDIR'):
                    self.assertEqual(environment[key], str(root))
                self.assertEqual(environment['XDG_CACHE_HOME'], str(root / '.cache'))
                self.assertEqual(environment['PYTHONDONTWRITEBYTECODE'], '1')
                self.assertNotIn('API_TOKEN', environment)
                self.assertFalse(any(key.startswith('NOCA_AGENT_') for key in environment))


@unittest.skipUnless(sys.platform == 'linux', 'requires deployed Linux write guard')
class TaskCommandTests(unittest.IsolatedAsyncioTestCase):
    async def asyncSetUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.outside = Path(temporary.name)
        self.identities = [self.outside / name for name in ('task-a', 'task-b')]
        self.roots = [prepare_workspace(identity) for identity in self.identities]
        for root in self.roots:
            self.addCleanup(shutil.rmtree, root)
        self.clients = ServiceClients(load_settings(environ={}))
        self.addAsyncCleanup(self.clients.aclose)
        self.tools = [{tool.__name__: tool for tool in profile_tools('terminal_use', self.clients, identity)}
                      for identity in self.identities]
        self.secret = self.outside / 'outside.txt'
        self.secret.write_text('readable-outside')

    async def command(self, command, task=0):
        return await self.tools[task]['task_command'](command)

    async def python(self, code, task=0):
        return await self.command('python -c ' + shlex.quote(code), task)

    async def test_file_and_bash_python_share_the_active_task_directory(self):
        for task in (0, 1):
            with self.subTest(task=task):
                await self.tools[task]['local_file']('mkdir', 'nested')
                await self.tools[task]['local_file']('write', 'nested/input.txt', 'Résumé — 日本語')
                result = await self.command(
                    "set -e; [[ -n $BASH_VERSION ]]; "
                    "python -c 'from pathlib import Path; "
                    "p=Path(\"nested/input.txt\"); Path(\"output.txt\").write_text(p.read_text()+\" done\")'; "
                    "printf 'stderr-test' >&2", task)
                self.assertEqual(result['return_code'], 0, result)
                self.assertEqual(result['cwd'], str(self.roots[task]))
                self.assertEqual(result['stderr'], 'stderr-test')
                self.assertEqual((await self.tools[task]['local_file']('read', 'output.txt'))['content'],
                                 'Résumé — 日本語 done')
        self.assertNotEqual(self.roots[0], self.roots[1])

    async def test_reads_anywhere_including_other_task_are_allowed(self):
        other = self.roots[1] / 'result.txt'
        other.write_text('other-task')
        for path in (self.secret, other):
            self.assertEqual((await self.tools[0]['local_file']('read', str(path)))['content'], path.read_text())
            result = await self.command('cat ' + shlex.quote(str(path)))
            self.assertEqual(result['return_code'], 0, result)
            self.assertEqual(result['stdout'], path.read_text())
        self.assertTrue((await self.tools[0]['local_file']('exists', str(self.secret)))['exists'])
        self.assertIn(self.secret.name, (await self.tools[0]['local_file']('list', str(self.outside)))['entries'])

    async def test_devnull_redirects_and_python_subprocess(self):
        result = await self.command("set -e; printf 'needle\\n' > input.txt; "
                                    "grep needle input.txt 2>/dev/null; command -v python >/dev/null")
        self.assertEqual(result['return_code'], 0, result)
        self.assertEqual(result['stdout'], 'needle\n')
        result = await self.python('import subprocess; '
                                  'subprocess.run(["python", "-c", "print(123)"], '
                                  'stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, '
                                  'stderr=subprocess.DEVNULL, check=True)')
        self.assertEqual(result['return_code'], 0, result)
        self.assertEqual(result['stdout'], '')

    async def test_python_multiprocessing(self):
        # A real module is required for spawn to import the worker. Forkserver
        # needs descriptor transfer, which the guard intentionally still denies.
        script = '''
import multiprocessing as mp
from multiprocessing import shared_memory
import sys

def worker(queue, value, lock, name):
    memory = shared_memory.SharedMemory(name=name)
    try:
        with lock:
            value.value += 1
            memory.buf[0] = 42
        queue.put(123)
    finally:
        memory.close()

def square(value):
    return value * value

if __name__ == '__main__':
    ctx = mp.get_context(sys.argv[1])
    memory = shared_memory.SharedMemory(create=True, size=1)
    try:
        queue, value, lock = ctx.Queue(), ctx.Value('i', 0), ctx.Lock()
        process = ctx.Process(target=worker, args=(queue, value, lock, memory.name))
        process.start()
        assert queue.get(timeout=10) == 123
        process.join(10)
        assert process.exitcode == 0, process.exitcode
        assert value.value == 1 and memory.buf[0] == 42
        queue.close()
        queue.join_thread()
        with ctx.Pool(2) as pool:
            assert pool.map(square, [1, 2, 3]) == [1, 4, 9]
    finally:
        memory.close()
        memory.unlink()
'''
        await self.tools[0]['local_file']('write', 'mp_check.py', script)
        for method in ('fork', 'spawn'):
            with self.subTest(method=method):
                result = await self.command('python mp_check.py ' + method)
                self.assertEqual(result['return_code'], 0, result)
                self.assertEqual(result['stderr'], '', result)

    async def test_device_exceptions_do_not_allow_other_devices_or_symlink_escapes(self):
        result = await self.command('printf bad > /dev/full')
        self.assertNotEqual(result['return_code'], 0, result)
        self.assertIn('Permission denied', result['stderr'])
        result = await self.python(
            'import os, uuid; from pathlib import Path; '
            'p = Path("/dev/shm") / ("noca-test-" + uuid.uuid4().hex); '
            f'p.symlink_to({str(self.secret)!r}); '
            '\ntry:\n    p.write_text("bad")\n'
            'except PermissionError:\n    pass\n'
            'else:\n    raise AssertionError("symlink escaped guard")\n'
            'finally:\n    p.unlink()')
        self.assertEqual(result['return_code'], 0, result)
        self.assertEqual(self.secret.read_text(), 'readable-outside')

    async def test_writes_outside_active_task_are_denied_for_all_tools(self):
        other = self.roots[1] / 'result.txt'
        other.write_text('other-task')
        for path in (self.secret, other, self.outside / 'new.txt', self.roots[0] / '../escape.txt'):
            with self.subTest(path=path):
                for operation in ('write', 'mkdir'):
                    with self.assertRaises(ModelRetry):
                        await self.tools[0]['local_file'](operation, str(path), 'bad')
                for tool in ('task_command', 'local_command'):
                    result = await self.tools[0][tool]('printf bad > ' + shlex.quote(str(path)))
                    self.assertNotEqual(result['return_code'], 0, result)
        self.assertEqual(self.secret.read_text(), 'readable-outside')
        self.assertEqual(other.read_text(), 'other-task')
        self.assertFalse((self.outside / 'new.txt').exists())

    async def test_symlinks_are_readable_but_cannot_redirect_writes(self):
        link = self.roots[0] / 'link'
        link.symlink_to(self.secret)
        directory_link = self.roots[0] / 'directory-link'
        directory_link.symlink_to(self.outside, target_is_directory=True)
        self.assertEqual((await self.tools[0]['local_file']('read', 'link'))['content'], 'readable-outside')
        for path in ('link', 'directory-link/new.txt'):
            with self.assertRaises(ModelRetry):
                await self.tools[0]['local_file']('write', path, 'bad')
            self.assertNotEqual((await self.command('echo bad > ' + path))['return_code'], 0)
        self.assertEqual(self.secret.read_text(), 'readable-outside')

    async def test_python_children_cannot_mutate_outside_paths(self):
        path = repr(str(self.secret))
        attacks = [
            f'open({path}, "a").write("bad")',
            f'os.truncate({path}, 0)',
            f'os.unlink({path})',
            f'os.rename({path}, "stolen")',
            f'os.link({path}, "hardlink")',
            f'subprocess.run(["bash", "-c", "echo bad > {self.secret}"], check=True)',
        ]
        before = self.secret.stat()
        for code in attacks:
            with self.subTest(code=code):
                result = await self.python('import os, subprocess; ' + code)
                self.assertNotEqual(result['return_code'], 0, result)
        self.assertEqual(self.secret.read_text(), 'readable-outside')
        self.assertEqual(self.secret.stat().st_mode, before.st_mode)
        self.assertEqual(self.secret.stat().st_mtime_ns, before.st_mtime_ns)

    async def test_metadata_follows_os_permissions_including_outside_task(self):
        result = await self.python(
            f'import os; p={str(self.secret)!r}; os.chmod(p, 0o600); '
            'os.utime(p, (123, 123)); os.setxattr(p, "user.test", b"ok"); '
            'assert os.getxattr(p, "user.test") == b"ok"; '
            'os.removexattr(p, "user.test")')
        self.assertEqual(result['return_code'], 0, result)
        self.assertEqual(self.secret.stat().st_mode & 0o777, 0o600)
        self.assertEqual(self.secret.stat().st_mtime, 123)
        self.assertEqual(self.secret.read_text(), 'readable-outside')

    async def test_artifact_preparation_shell_and_python(self):
        result = await self.command('''
set -e
printf '#!/bin/bash\\nprintf executed\\n' > script.sh
chmod +x script.sh
bash script.sh
touch -t 202001020304.05 script.sh
cp -p script.sh copied.sh
tar -cf files.tar script.sh
mkdir extracted
tar -xf files.tar -C extracted
python - <<'PY'
import os, shutil
from pathlib import Path
source = Path('script.sh')
shutil.copy(source, 'python-copy.sh')
shutil.copy2(source, 'python-copy2.sh')
for name in ('copied.sh', 'extracted/script.sh', 'python-copy.sh', 'python-copy2.sh'):
    path = Path(name)
    assert path.read_bytes() == source.read_bytes(), name
    assert path.stat().st_mode == source.stat().st_mode, name
for name in ('copied.sh', 'extracted/script.sh', 'python-copy2.sh'):
    assert Path(name).stat().st_mtime_ns == source.stat().st_mtime_ns, name
os.chown(source, os.getuid(), os.getgid())
PY
python -m venv environment
environment/bin/python -c 'import sys; assert sys.prefix != sys.base_prefix'
environment/bin/python -m pip --version
''')
        self.assertEqual(result['return_code'], 0, result)
        self.assertIn('executed', result['stdout'])
        self.assertEqual(result['stderr'], '', result)

    async def test_guard_applies_at_write_time_after_symlink_swap(self):
        # Exercise the helper independently of the preliminary path check.
        target = self.roots[0] / 'swapped'
        target.symlink_to(self.secret)
        result = await run_local_command(self.identities[0], str(target), 10, action='write', content='bad')
        self.assertNotEqual(result['return_code'], 0, result)
        self.assertEqual(self.secret.read_text(), 'readable-outside')

    async def test_output_limit_and_timeout(self):
        with self.assertRaisesRegex(ServiceError, 'local_command_output_limit'):
            await self.command("python -c 'print(\"x\" * 1100000)'")
        with self.assertRaises(TimeoutError):
            await self.tools[0]['task_command']('sleep 30', timeout=0.2)
        result = await self.command('echo still-usable; exit 7')
        self.assertEqual(result['return_code'], 7)
        self.assertEqual(result['stdout'], 'still-usable\n')

    async def test_command_cannot_change_task_or_escape_process_group(self):
        result = await self.command('cd ' + shlex.quote(str(self.roots[1])) + '; echo bad > foreign')
        self.assertNotEqual(result['return_code'], 0)
        self.assertFalse((self.roots[1] / 'foreign').exists())
        result = await self.python('import os; os.setsid()')
        self.assertNotEqual(result['return_code'], 0)

    async def test_cancellation_reaps_command_children(self):
        running = asyncio.create_task(self.tools[0]['task_command'](
            'sleep 30 & echo $! > child.pid; wait', timeout=30))
        try:
            for _ in range(200):
                if (self.roots[0] / 'child.pid').exists():
                    break
                await asyncio.sleep(0.05)
            self.assertTrue((self.roots[0] / 'child.pid').exists())
            pid = int((self.roots[0] / 'child.pid').read_text())
        finally:
            running.cancel()
            with self.assertRaises(asyncio.CancelledError):
                await running
        for _ in range(100):
            status = Path(f'/proc/{pid}/stat')
            if not status.exists() or status.read_text().split()[2] == 'Z':
                break
            await asyncio.sleep(0.01)
        else:
            self.fail('cancelled command left a running child')


@unittest.skipUnless(sys.platform == 'linux', 'requires Linux Landlock')
class OpenShellModeTests(unittest.IsolatedAsyncioTestCase):
    async def test_explicit_mode_keeps_landlock_and_delegates_seccomp(self):
        with tempfile.TemporaryDirectory() as directory:
            identity = Path(directory) / 'identity'
            outside = Path(directory) / 'input.txt'
            outside.write_text('uploaded-content')
            root = prepare_workspace(identity)
            self.addCleanup(shutil.rmtree, root)
            with patch.dict(os.environ, {'OPENSHELL': 'true'}):
                result = await run_local_command(identity, 'cat ' + shlex.quote(str(outside)), 10)
                self.assertEqual(result['stdout'], 'uploaded-content')
                self.assertEqual(result['return_code'], 0)
                result = await run_local_command(identity, 'printf allowed > local.txt', 10)
                self.assertEqual(result['return_code'], 0)
                self.assertEqual((root / 'local.txt').read_text(), 'allowed')
                result = await run_local_command(identity, 'printf denied > ' + shlex.quote(str(outside)), 10)
                self.assertNotEqual(result['return_code'], 0)
                self.assertEqual(outside.read_text(), 'uploaded-content')
                # This syscall is denied by our standalone filter. Success proves
                # the explicit mode didn't install it (OpenShell owns that policy).
                result = await run_local_command(identity,
                    "python -c 'import os; os.setsid()'; command_result=$?; exit \"$command_result\"", 10)
                self.assertEqual(result['return_code'], 0, result)

    async def test_other_flag_values_do_not_disable_seccomp(self):
        with tempfile.TemporaryDirectory() as directory:
            identity = Path(directory) / 'identity'
            root = prepare_workspace(identity)
            self.addCleanup(shutil.rmtree, root)
            for value in ('', 'false', '1', 'TRUE'):
                with self.subTest(value=value), patch.dict(os.environ, {'OPENSHELL': value}):
                    result = await run_local_command(identity,
                        "python -c 'import os; os.setsid()'; command_result=$?; exit \"$command_result\"", 10)
                    self.assertNotEqual(result['return_code'], 0)
