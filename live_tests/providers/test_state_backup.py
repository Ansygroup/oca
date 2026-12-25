# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Exercise real disk snapshots/restores; Docker and providers are not needed."""
import json
import os
from pathlib import Path
import stat
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import Mock, patch

import run
import state_backup
from state_backup import StateBackup


class BackupTests(unittest.TestCase):
    def setUp(self):
        sockets = patch('run.socket.socket')
        sockets.start()
        self.addCleanup(sockets.stop)
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.home = Path(self.temp.name)
        self.state = self.home / '.noca'
        self.state.mkdir(mode=0o700)
        self.router = self.state / 'router.yaml'
        self.router.write_bytes(b'original\x00router\n')
        self.router.chmod(0o640)
        self.backup = StateBackup(self.state)
        self.command = Mock()

    def clean(self, state):
        run.preflight(state, restoring=True)

    def test_disk_restore_preserves_bytes_permissions_absence_and_unrelated_files(self):
        mcp = self.state / 'mcp'
        mcp.mkdir(mode=0o755)
        (mcp / 'servers.yaml').write_text('original mcp')
        (mcp / 'servers.yaml').chmod(0o600)
        self.backup.create('/test/openshell', 'original-gateway')
        self.assertEqual(stat.S_IMODE(self.backup.root.stat().st_mode), 0o700)
        self.assertEqual(stat.S_IMODE((self.backup.root / '0').stat().st_mode), 0o640)
        self.assertEqual(stat.S_IMODE((self.backup.root / 'manifest.json').stat().st_mode), 0o600)
        self.router.write_text('test router')
        (mcp / 'servers.yaml').unlink()
        (self.state / 'router.log').write_text('test log')
        unrelated = self.state / 'vms.yaml'
        unrelated.write_text('untouched registry')
        # Recreate the object to prove restoration does not depend on memory.
        StateBackup(self.state).restore(self.clean, self.command)
        self.assertEqual(self.router.read_bytes(), b'original\x00router\n')
        self.assertEqual(stat.S_IMODE(self.router.stat().st_mode), 0o640)
        self.assertEqual((mcp / 'servers.yaml').read_text(), 'original mcp')
        self.assertEqual(stat.S_IMODE(mcp.stat().st_mode), 0o755)
        self.assertFalse((self.state / 'router.log').exists())
        self.assertEqual(unrelated.read_text(), 'untouched registry')
        self.command.assert_called_once_with(['/test/openshell', 'gateway', 'select', 'original-gateway'])
        self.assertFalse(self.backup.root.exists())

    def test_pending_backup_blocks_new_runs_and_cannot_be_overwritten(self):
        self.backup.create()
        with self.assertRaisesRegex(RuntimeError, 'Unrestored'):
            run.preflight(self.state)
        with self.assertRaises(FileExistsError):
            StateBackup(self.state).create()
        self.assertEqual((self.backup.root / '0').read_bytes(), b'original\x00router\n')

    def test_restore_refuses_gateway_journal_sandboxes_and_running_router(self):
        self.backup.create()
        self.router.write_text('test router')
        for name, content in (
            ('openshell/gateway/manifest.yaml', 'gateway'),
            ('operations/openshell-gateway/test.yaml', 'in progress'),
            ('sandboxes.yaml', 'sandboxes:\n- id: test\n'),
            ('router.pid', str(os.getpid())),
        ):
            with self.subTest(name=name):
                path = self.state / name
                path.parent.mkdir(parents=True, exist_ok=True)
                path.write_text(content)
                with self.assertRaises(RuntimeError):
                    self.backup.restore(self.clean, self.command)
                self.assertEqual(self.router.read_text(), 'test router')
                self.assertTrue(self.backup.root.exists())
                path.unlink()
        self.backup.restore(self.clean, self.command)

    def test_incomplete_snapshot_never_changes_host_files(self):
        with patch('state_backup.atomic_write', side_effect=OSError('disk full')):
            with self.assertRaisesRegex(OSError, 'disk full'):
                self.backup.create()
        self.assertEqual(self.router.read_bytes(), b'original\x00router\n')
        self.assertFalse(self.backup.root.exists())

    def test_corrupt_backup_is_rejected_before_any_restore(self):
        mcp = self.state / 'mcp'
        mcp.mkdir()
        (mcp / 'servers.yaml').write_text('original mcp')
        self.backup.create()
        self.router.write_text('test router')
        # Corrupt the last snapshot: even the valid first file must stay untouched.
        (self.backup.root / '4').write_text('corrupt')
        with self.assertRaisesRegex(RuntimeError, 'checksum'):
            self.backup.restore(self.clean, self.command)
        self.assertEqual(self.router.read_text(), 'test router')
        self.assertTrue(self.backup.root.exists())

    def test_invalid_manifest_is_rejected_before_restoration(self):
        self.backup.create()
        self.router.write_text('test router')
        manifest = self.backup.root / 'manifest.json'
        record = json.loads(manifest.read_text())
        for field, invalid in (('version', 2), ('state', '/wrong/state'), ('files', {})):
            with self.subTest(field=field):
                manifest.write_text(json.dumps({**record, field: invalid}))
                with self.assertRaisesRegex(RuntimeError, 'Invalid host backup manifest'):
                    self.backup.restore(self.clean, self.command)
                self.assertEqual(self.router.read_text(), 'test router')
                self.assertTrue(self.backup.root.exists())
                self.command.assert_not_called()

    def test_invalid_permissions_are_rejected_before_restoration(self):
        self.backup.create()
        self.router.write_text('test router')
        manifest = self.backup.root / 'manifest.json'
        record = json.loads(manifest.read_text())
        for mode in ('600', -1, 0o10000, True):
            with self.subTest(mode=mode):
                record['files']['router.yaml']['mode'] = mode
                with manifest.open('w', encoding='utf-8') as stream:
                    json.dump(record, stream)
                with self.assertRaisesRegex(RuntimeError, 'Invalid backup permissions'):
                    self.backup.restore(self.clean, self.command)
                self.assertEqual(self.router.read_text(), 'test router')
                self.assertTrue(self.backup.root.exists())

    def test_missing_gateway_executable_retains_files_and_backup(self):
        self.backup.create(active_gateway='original')
        self.router.write_text('test router')
        with self.assertRaisesRegex(RuntimeError, 'Missing OpenShell executable'):
            self.backup.restore(self.clean, self.command)
        self.command.assert_not_called()
        self.assertEqual(self.router.read_text(), 'test router')
        self.assertTrue(self.backup.root.exists())

    def test_partial_restore_is_retryable(self):
        mcp = self.state / 'mcp'
        mcp.mkdir()
        (mcp / 'servers.yaml').write_text('original mcp')
        self.backup.create()
        self.router.write_text('test router')
        (mcp / 'servers.yaml').write_text('test mcp')
        real_write = state_backup.atomic_write
        def fail_mcp(path, *args):
            if path.name == 'servers.yaml':
                raise OSError('write failed')
            real_write(path, *args)
        with patch('state_backup.atomic_write', side_effect=fail_mcp):
            with self.assertRaisesRegex(OSError, 'write failed'):
                self.backup.restore(self.clean, self.command)
        self.assertTrue(self.backup.root.exists())
        StateBackup(self.state).restore(self.clean, self.command)
        self.assertEqual((mcp / 'servers.yaml').read_text(), 'original mcp')
        self.assertFalse(self.backup.root.exists())

    def test_selection_failure_retains_files_and_backup(self):
        self.backup.create('/test/openshell', 'original')
        self.router.write_text('test router')
        self.command.side_effect = RuntimeError('selection failed')
        with self.assertRaisesRegex(RuntimeError, 'selection failed'):
            self.backup.restore(self.clean, self.command)
        self.assertEqual(self.router.read_text(), 'test router')
        self.assertTrue(self.backup.root.exists())

    def test_symlink_destination_does_not_overwrite_another_file(self):
        self.backup.create()
        elsewhere = self.home / 'elsewhere'
        elsewhere.write_text('untouched')
        self.router.unlink()
        self.router.symlink_to(elsewhere)
        with self.assertRaisesRegex(RuntimeError, 'symlink'):
            self.backup.restore(self.clean, self.command)
        self.assertEqual(elsewhere.read_text(), 'untouched')
        self.assertTrue(self.backup.root.exists())

    def test_recovery_command_in_new_process_needs_no_keys_or_vm(self):
        self.backup.create()
        self.router.write_text('test router')
        result = subprocess.run([sys.executable, '-B', str(run.HERE / 'run.py'), '--restore-backup'],
                                env=dict(os.environ, HOME=str(self.home)), capture_output=True, text=True)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.router.read_bytes(), b'original\x00router\n')
        self.assertFalse(self.backup.root.exists())

    def test_hard_exit_during_snapshot_and_disposal_is_recoverable(self):
        child = r"""
import os, sys
from pathlib import Path
import state_backup as module
state, phase = Path(sys.argv[1]), sys.argv[2]
backup = module.StateBackup(state)
real_write, real_rename, real_rmtree = module.atomic_write, module.os.rename, module.shutil.rmtree
if phase == 'snapshot':
    def write(path, *args):
        if path.name == 'manifest.json': os._exit(77)
        real_write(path, *args)
    module.atomic_write = write
elif phase in ('before_publish', 'after_publish'):
    def rename(source, destination):
        if Path(destination) == backup.root:
            if phase == 'before_publish': os._exit(77)
            real_rename(source, destination)
            os._exit(77)
        real_rename(source, destination)
    module.os.rename = rename
else:
    def remove(path, *args, **kwargs):
        if '.retired-' in Path(path).name:
            if phase == 'empty_retired':
                for entry in Path(path).iterdir(): entry.unlink()
            os._exit(77)
        real_rmtree(path, *args, **kwargs)
    module.shutil.rmtree = remove
if phase in ('retire', 'empty_retired'):
    backup.restore(lambda _: None, lambda _: None)
else:
    backup.create()
"""
        for phase in ('snapshot', 'before_publish', 'after_publish', 'retire', 'empty_retired'):
            with self.subTest(phase=phase), tempfile.TemporaryDirectory() as directory:
                state = Path(directory) / '.noca'
                state.mkdir()
                router = state / 'router.yaml'
                router.write_text('original')
                backup = StateBackup(state)
                if phase in ('retire', 'empty_retired'):
                    backup.create()
                    router.write_text('test router')
                result = subprocess.run([sys.executable, '-B', '-c', child, str(state), phase],
                                        env=dict(os.environ, PYTHONPATH=str(run.HERE)))
                self.assertEqual(result.returncode, 77)
                self.assertEqual(backup.root.exists(), phase == 'after_publish')
                backup.restore(self.clean, self.command)
                self.assertEqual(router.read_text(), 'original')
                self.assertFalse(backup.root.exists())
                self.assertFalse(list(state.glob(state_backup.BACKUP_NAME + '.preparing-*')))
                self.assertFalse(list(state.glob(state_backup.BACKUP_NAME + '.retired-*')))
                run.preflight(state)

    def test_active_backup_operation_cannot_be_reclaimed(self):
        with self.backup.operation():
            staging = self.state / (state_backup.BACKUP_NAME + '.preparing-active')
            staging.mkdir()
            (staging / '0').write_text('being copied')
            with self.assertRaisesRegex(RuntimeError, 'Another host backup operation'):
                StateBackup(self.state).restore(self.clean, self.command)
            self.assertTrue(staging.exists())
        self.backup.restore(self.clean, self.command)
        self.assertFalse(staging.exists())

    def test_interrupted_backup_disposal_can_finish(self):
        self.backup.create()
        with patch.object(StateBackup, 'discard_restored', side_effect=OSError('interrupted')):
            with self.assertRaises(OSError):
                self.backup.restore(self.clean, self.command)
        (self.backup.root / '0').unlink()
        StateBackup(self.state).restore(self.clean, self.command)
        self.assertFalse(self.backup.root.exists())


if __name__ == '__main__':
    unittest.main()
