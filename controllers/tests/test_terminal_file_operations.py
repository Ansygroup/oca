import asyncio
import os
import shlex
import sys
import tempfile
import types
import unittest
from unittest import mock
from pathlib import Path


REPO_ROOT = Path(__file__).resolve().parents[1]
TERMINAL_USE_ROOT = REPO_ROOT / "terminal_controller"

if str(TERMINAL_USE_ROOT) not in sys.path:
    sys.path.insert(0, str(TERMINAL_USE_ROOT))


class TerminalResponse:
    def __init__(
        self,
        success=True,
        output=None,
        error=None,
        return_code=None,
        working_directory=None,
    ):
        self.success = success
        self.output = output
        self.error = error
        self.return_code = return_code
        self.working_directory = working_directory

    def __repr__(self):
        return f"TerminalResponse({vars(self)!r})"


fake_models = types.ModuleType("models")
fake_schemas = types.ModuleType("models.schemas")
fake_schemas.TerminalResponse = TerminalResponse
sys.modules.setdefault("models", fake_models)
sys.modules["models.schemas"] = fake_schemas


from services.terminal_service import TerminalService


class TerminalFilePredicateTests(unittest.TestCase):
    def make_service(self, working_directory: Path) -> TerminalService:
        service = TerminalService.__new__(TerminalService)
        service._working_directory = str(working_directory)
        service._process = None
        service._operation_count = 0
        service.encoding = "utf-8"

        async def fail_run_command(*_args, **_kwargs):
            raise AssertionError("file predicates should not shell out")

        service.run_command = fail_run_command
        return service

    def test_exact_unicode_roundtrip_without_shell_interpolation(self):
        with tempfile.TemporaryDirectory() as temp_dir:
            root = Path(temp_dir)
            service = self.make_service(root)
            content = 'café ✓ "quoted" $HOME $(echo danger)\r\nnext\n'
            written = asyncio.run(service.write_file("unicode.txt", content, "utf-8"))
            self.assertTrue(written.success, written.error)
            self.assertEqual((root / "unicode.txt").read_bytes(), content.encode("utf-8"))
            read = asyncio.run(service.read_file("unicode.txt", "utf-8"))
            self.assertTrue(read.success)
            self.assertEqual(read.output, content)

    def test_missing_file_and_invalid_encoding_report_failure(self):
        with tempfile.TemporaryDirectory() as temp_dir:
            root = Path(temp_dir)
            service = self.make_service(root)
            missing = asyncio.run(service.read_file("absent.txt"))
            self.assertFalse(missing.success)
            self.assertNotEqual(missing.return_code, 0)
            (root / "existing.txt").write_bytes(b"keep")
            bad = asyncio.run(service.write_file("existing.txt", "✓", "ascii"))
            self.assertFalse(bad.success)
            self.assertEqual((root / "existing.txt").read_bytes(), b"keep")

    def test_exists_uses_filesystem_result_without_shell_output_parsing(self):
        with tempfile.TemporaryDirectory() as temp_dir:
            root = Path(temp_dir)
            sample = root / "sample.txt"
            sample.write_text("ok", encoding="utf-8")
            service = self.make_service(root)

            result = asyncio.run(service.exists(sample))

        self.assertTrue(result.success)
        self.assertEqual(result.output, "True")
        self.assertEqual(result.return_code, 0)

    def test_exists_resolves_relative_paths_against_working_directory(self):
        with tempfile.TemporaryDirectory() as temp_dir:
            root = Path(temp_dir)
            (root / "relative.txt").write_text("ok", encoding="utf-8")
            service = self.make_service(root)

            result = asyncio.run(service.exists("relative.txt"))

        self.assertTrue(result.success)
        self.assertEqual(result.output, "True")

    def test_is_directory_uses_filesystem_result_without_shell_output_parsing(self):
        with tempfile.TemporaryDirectory() as temp_dir:
            root = Path(temp_dir)
            child_dir = root / "child"
            child_dir.mkdir()
            service = self.make_service(root)

            directory_result = asyncio.run(service.is_directory(child_dir))
            file_result = asyncio.run(service.is_directory(root / "missing"))

        self.assertTrue(directory_result.success)
        self.assertEqual(directory_result.output, "True")
        self.assertTrue(file_result.success)
        self.assertEqual(file_result.output, "False")


class TerminalCommandStatusTests(unittest.TestCase):
    def test_exact_output_without_newline_and_persistent_shell(self):
        async def exercise():
            service = TerminalService()
            windows = sys.platform == 'win32'
            cases = [
                ('Write-Host -NoNewline "café ✓"' if windows else "printf 'café ✓'", 'café ✓'),
                ('Write-Output "one"; Write-Output ""; Write-Output "two"' if windows else "printf 'one\\n\\ntwo\\n'", 'one\n\ntwo'),
                ('$noca_test_value = "kept"' if windows else 'noca_test_value=kept', ''),
                ('Write-Output $noca_test_value' if windows else 'printf "$noca_test_value"', 'kept'),
                ('Write-Output recovered' if windows else 'echo recovered', 'recovered'),
            ]
            try:
                for command, expected in cases:
                    with self.subTest(command=command):
                        # Use the normal service budget on Windows CI, where
                        # even an established PowerShell session can be delayed.
                        timeout = 30 if windows else 5
                        result = await service.run_command(command, timeout=timeout)
                        self.assertTrue(result.success, result)
                        self.assertEqual(result.output, expected)
                        self.assertEqual(result.return_code, 0)
            finally:
                service.__del__()
        asyncio.run(exercise())

    def test_timeout_discards_session_and_late_output(self):
        async def exercise():
            service = TerminalService()
            windows = sys.platform == 'win32'
            try:
                ready = await service.run_command('echo ready', timeout=30)
                self.assertTrue(ready.success, ready)
                previous_queue = service._output_queue
                previous_reader = service._reader_thread
                command = ('Start-Sleep -Seconds 1; Write-Output stale' if windows
                           else 'sleep 1; echo stale')
                result = await service.run_command(command, timeout=0.2)
                self.assertFalse(result.success, result)
                self.assertIn('timed out', result.error)
                self.assertIsNone(service._process)
                self.assertFalse(previous_reader.is_alive())
                self.assertIsNot(service._output_queue, previous_queue)
                # A late write to the old reader's queue must stay isolated.
                previous_queue.put('stale\n___COMMAND_DONE_old___0')
                recovered = await service.run_command('echo recovered', timeout=30)
                self.assertTrue(recovered.success, recovered)
                self.assertEqual(recovered.output, 'recovered')
            finally:
                service.__del__()
        asyncio.run(exercise())

    def test_exit_status_shell_exit_recovery_and_serialization(self):
        async def exercise():
            service = TerminalService()
            try:
                # Use the normal service budget for all Windows commands,
                # including commands in a recovered PowerShell session.
                command_timeout = 30 if sys.platform == 'win32' else 5
                command = 'cmd /c exit 7' if sys.platform == 'win32' else 'false'
                expected = 7 if sys.platform == 'win32' else 1
                failed = await service.run_command(command, timeout=command_timeout)
                self.assertFalse(failed.success, failed)
                self.assertEqual(failed.return_code, expected, failed)
                exited = await service.run_command('exit 7', timeout=command_timeout)
                self.assertEqual(exited.return_code, 7, exited)
                command = 'Write-Output recovered' if sys.platform == 'win32' else 'echo recovered'
                # Recovery also starts a fresh shell before running commands.
                results = await asyncio.gather(*(service.run_command(command, timeout=command_timeout) for _ in range(2)))
                self.assertTrue(all(result.success and 'recovered' in result.output for result in results), results)
                if sys.platform == 'win32':
                    result = await service.run_command('Write-Output "café ✓"', timeout=command_timeout)
                    self.assertTrue(result.success, result)
                    self.assertEqual(result.output, 'café ✓', result)
                    result = await service.run_command('Get-Item C:\\nonexistent-noca-unit-file', timeout=command_timeout)
                    self.assertFalse(result.success, result)
                    self.assertEqual(result.error, 'Command exited with status 1', result)
            finally:
                service.__del__()
        asyncio.run(exercise())

    @unittest.skipIf(sys.platform == 'win32', 'the bash session is Unix-only')
    def test_per_command_working_directory_is_validated_and_quoted(self):
        async def exercise():
            with tempfile.TemporaryDirectory() as temp_dir:
                root = Path(temp_dir).resolve()
                quoted = root / "it's here"
                quoted.mkdir()
                (root / 'child').mkdir()
                service = TerminalService()
                try:
                    service._working_directory = str(root)
                    missing = await service.run_command('pwd', timeout=5, working_directory=str(root / 'missing'))
                    self.assertFalse(missing.success)
                    self.assertIn('does not exist', missing.error)
                    self.assertEqual(service._working_directory, str(root))

                    result = await service.run_command('pwd', timeout=5, working_directory=str(quoted))
                    self.assertEqual(result.output, str(quoted))
                    result = await service.run_command('pwd', timeout=5, working_directory='../child')
                    self.assertEqual(result.output, str(root / 'child'))
                    self.assertEqual(service._working_directory, str(root / 'child'))

                    # A cd inside a command moves the session, so relative paths follow it.
                    result = await service.run_command(f'cd {shlex.quote(str(root))}', timeout=5)
                    self.assertEqual(result.working_directory, str(root))
                    result = await service.run_command('pwd', timeout=5, working_directory='child')
                    self.assertEqual(result.output, str(root / 'child'))

                    with mock.patch.dict('os.environ', {'HOME': str(root)}):
                        result = await service.run_command('pwd', timeout=5, working_directory='~/child')
                    self.assertEqual(result.output, str(root / 'child'))

                    # Setting the session directory moves the shell before its next command.
                    self.assertTrue(service.set_working_directory(str(quoted)))
                    result = await service.run_command('pwd', timeout=5)
                    self.assertEqual(result.output, str(quoted))
                    self.assertEqual(result.working_directory, str(quoted))
                    await service.run_command('cd child-of-nothing 2>/dev/null; true', timeout=5)
                    result = await service.run_command('pwd', timeout=5, working_directory=str(root / 'child'))
                    self.assertEqual(result.output, str(root / 'child'))

                    locked = root / 'locked'
                    locked.mkdir(mode=0o600)
                    if os.geteuid() != 0:  # root may enter any directory
                        refused = await service.run_command('pwd', timeout=5, working_directory=str(locked))
                        self.assertFalse(refused.success)
                        self.assertIn('not accessible', refused.error)
                        self.assertEqual(service._working_directory, str(root / 'child'))
                finally:
                    service.__del__()
        asyncio.run(exercise())

    @unittest.skipIf(sys.platform == 'win32', 'the bash session is Unix-only')
    def test_session_restart_survives_a_removed_working_directory(self):
        async def exercise():
            service = TerminalService()
            try:
                with tempfile.TemporaryDirectory() as temp_dir:
                    await service.run_command('true', timeout=5, working_directory=temp_dir)
                # The directory is gone; a restart (after a timeout here) must still work.
                timed_out = await service.run_command('sleep 1', timeout=0.2)
                self.assertFalse(timed_out.success)
                result = await service.run_command('echo alive', timeout=10)
                self.assertTrue(result.success, result)
                self.assertEqual(result.output, 'alive')
                self.assertEqual(service._working_directory, str(Path.home()))
            finally:
                service.__del__()
        asyncio.run(exercise())

    @unittest.skipIf(sys.platform == 'win32', 'the bash session is Unix-only')
    def test_frozen_shell_gets_the_hosts_library_path(self):
        bundle_env = {
            'LD_LIBRARY_PATH': '/tmp/_MEIbundle',
            'LD_LIBRARY_PATH_ORIG': '/opt/host-lib',
            '_PYI_APPLICATION_HOME_DIR': '/tmp/_MEIbundle',
        }

        async def exercise():
            with mock.patch.dict('os.environ', bundle_env), \
                    mock.patch.object(sys, 'frozen', True, create=True):
                service = TerminalService()
            try:
                result = await service.run_command(
                    'printf "%s|%s" "$LD_LIBRARY_PATH" "${_PYI_APPLICATION_HOME_DIR-unset}"', timeout=5)
                self.assertEqual(result.output, '/opt/host-lib|unset')
            finally:
                service.__del__()
        asyncio.run(exercise())


if __name__ == "__main__":
    unittest.main()
