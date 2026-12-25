# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Persistent, private snapshots of the host files modified by provider E2Es."""
from contextlib import contextmanager
import fcntl
import hashlib
import json
import os
from pathlib import Path
import shutil
import stat
import tempfile
import uuid

FILES = ('router.yaml', 'router.log', 'router.pid', 'sandboxes.yaml', 'mcp/servers.yaml')
BACKUP_NAME = 'provider-live-backup'


def atomic_write(path, data, mode):
    """Never expose a partially restored file or temporarily broaden its mode."""
    fd, temporary = tempfile.mkstemp(dir=path.parent)
    try:
        with os.fdopen(fd, 'wb') as stream:
            os.fchmod(stream.fileno(), mode)
            stream.write(data)
            stream.flush()
            os.fsync(stream.fileno())
        os.replace(temporary, path)
        sync_directory(path.parent)
    finally:
        Path(temporary).unlink(missing_ok=True)


def sync_directory(path):
    fd = os.open(path, os.O_RDONLY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def check_path(state, name):
    path = state / name
    if state.is_symlink() or path.parent.is_symlink() or path.is_symlink():
        raise RuntimeError(f'Refusing symlink in host state path: {path}')
    if path.exists() and not path.is_file():
        raise RuntimeError(f'Expected a regular host state file: {path}')
    return path


class StateBackup:
    def __init__(self, state):
        self.state = Path(state)
        self.root = self.state / BACKUP_NAME

    @contextmanager
    def operation(self):
        self.state.mkdir(mode=0o700, parents=True, exist_ok=True)
        # Serialize publication/recovery and safely reclaim interrupted work.
        fd = os.open(self.state / (BACKUP_NAME + '.lock'), os.O_CREAT | os.O_RDWR, 0o600)
        try:
            try:
                fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
            except BlockingIOError:
                raise RuntimeError('Another host backup operation is running') from None
            for phase in ('preparing', 'retired'):
                for path in self.state.glob(BACKUP_NAME + '.' + phase + '-*'):
                    if path.is_symlink():
                        raise RuntimeError('Refusing symlinked backup work directory')
                    shutil.rmtree(path)
            yield
        finally:
            os.close(fd)

    def create(self, openshell=None, active_gateway=None):
        with self.operation():
            self._create(openshell, active_gateway)

    def _create(self, openshell, active_gateway):
        if self.root.exists() or self.root.is_symlink():
            raise FileExistsError(f'Host backup already exists: {self.root}')
        staging = Path(tempfile.mkdtemp(prefix=BACKUP_NAME + '.preparing-', dir=self.state))
        try:
            staging.chmod(0o700)
            entries = {}
            for index, name in enumerate(FILES):
                path = check_path(self.state, name)
                if not path.exists():
                    entries[name] = None
                    continue
                data = path.read_bytes()
                mode = stat.S_IMODE(path.stat().st_mode)
                atomic_write(staging / str(index), data, mode)
                entries[name] = {'mode': mode, 'sha256': hashlib.sha256(data).hexdigest()}
            record = {'version': 1, 'state': str(self.state.resolve()), 'files': entries,
                      'openshell': openshell, 'active_gateway': active_gateway}
            atomic_write(staging / 'manifest.json', json.dumps(record).encode(), 0o600)
            os.rename(staging, self.root)
            sync_directory(self.state)
        finally:
            # Once published, retain the complete snapshot even if fsync fails.
            if staging.exists():
                shutil.rmtree(staging)

    def restore(self, ensure_clean, command):
        """Retryable after process exit; retain the snapshot until fully restored."""
        with self.operation():
            self._restore(ensure_clean, command)

    def _restore(self, ensure_clean, command):
        if self.root.is_symlink():
            raise RuntimeError('Refusing symlinked host backup')
        if not self.root.exists():
            ensure_clean(self.state)
            return  # No published snapshot: interrupted preparation or retirement.
        if (self.root / 'restored').exists():
            self.discard_restored()
            return
        ensure_clean(self.state)
        record = json.loads((self.root / 'manifest.json').read_text())
        if (record.get('version') != 1 or record.get('state') != str(self.state.resolve())
                or set(record.get('files', {})) != set(FILES)):
            raise RuntimeError('Invalid host backup manifest')
        originals = self._validated_originals(record)
        if record['active_gateway']:
            if not record['openshell']:
                raise RuntimeError('Missing OpenShell executable in backup')
            command([record['openshell'], 'gateway', 'select', record['active_gateway']])
        self._restore_files(originals)
        # Mark completion before deleting snapshots so interrupted deletion can
        # be retried without needing already-deleted backup files.
        atomic_write(self.root / 'restored', b'', 0o600)
        self.discard_restored()

    def _validated_originals(self, record):
        # Validate every snapshot before restoring any file.
        originals = {}
        for index, name in enumerate(FILES):
            check_path(self.state, name)
            entry = record['files'][name]
            if entry is None:
                originals[name] = None
                continue
            data = (self.root / str(index)).read_bytes()
            if hashlib.sha256(data).hexdigest() != entry['sha256']:
                raise RuntimeError(f'Host backup checksum mismatch: {name}')
            mode = entry['mode']
            if type(mode) is not int or not 0 <= mode <= 0o7777:
                raise RuntimeError(f'Invalid backup permissions: {name}')
            originals[name] = (data, mode)
        return originals

    def _restore_files(self, originals):
        for name, original in originals.items():
            path = check_path(self.state, name)
            if original is None:
                path.unlink(missing_ok=True)
                if path.parent.exists():
                    sync_directory(path.parent)
            else:
                path.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
                atomic_write(path, *original)

    def discard_restored(self):
        # Retire the complete directory atomically before deleting any marker.
        retired = self.state / (BACKUP_NAME + '.retired-' + uuid.uuid4().hex)
        os.rename(self.root, retired)
        sync_directory(self.state)
        shutil.rmtree(retired)
        sync_directory(self.state)
