# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Check patched macOS libraries before and after PyInstaller packaging."""

import ctypes
import hashlib
from importlib.util import find_spec
import json
import os
from pathlib import Path
import struct


def fingerprint(data):
    """Hash Mach-O code/data; packaging rewrites load commands and signatures."""
    if len(data) < 32 or data[:4] != b'\xcf\xfa\xed\xfe':
        raise ValueError('Expected a thin 64-bit Mach-O library')
    cpu, _, filetype, commands, size = struct.unpack_from('<IIIII', data, 4)
    if cpu != 0x0100000C or filetype != 6 or size > len(data) - 32:
        raise ValueError('Expected an ARM64 Mach-O library')
    offset = 32
    sections = []
    for _ in range(commands):
        if offset + 8 > 32 + size:
            raise ValueError('Truncated Mach-O load command')
        command, length = struct.unpack_from('<II', data, offset)
        if length < 8 or offset + length > 32 + size:
            raise ValueError('Invalid Mach-O load command')
        if command == 0x19:
            if length < 72:
                raise ValueError('Invalid Mach-O segment')
            name = data[offset + 8:offset + 24].rstrip(b'\0')
            file_offset, file_size = struct.unpack_from('<QQ', data, offset + 40)
            if file_offset + file_size > len(data):
                raise ValueError('Truncated Mach-O segment')
            if name != b'__LINKEDIT' and file_size:
                start = max(file_offset, 32 + size)
                # Exclude header padding too: load-command growth consumes it.
                count = struct.unpack_from('<I', data, offset + 64)[0]
                if 72 + count * 80 > length:
                    raise ValueError('Invalid Mach-O section table')
                starts = [struct.unpack_from('<I', data, offset + 72 + i * 80 + 48)[0]
                          for i in range(count)]
                if file_offset == 0 and any(starts):
                    start = min(x for x in starts if x)
                if start < file_offset or start > file_offset + file_size:
                    raise ValueError('Invalid Mach-O section offset')
                sections.append((name, data[start:file_offset + file_size]))
        offset += length
    if offset != 32 + size or not sections:
        raise ValueError('Invalid Mach-O library segments')
    digest = hashlib.sha256()
    for name, content in sections:
        digest.update(struct.pack('<I', len(name)) + name + struct.pack('<Q', len(content)) + content)
    return digest.hexdigest()


def verify_patch_evidence(inventory):
    prefix = Path(os.environ['NOCA_NATIVE_PREFIX']).resolve()
    evidence = json.loads((prefix / 'build-evidence.json').read_text())
    manifest = Path(__file__).resolve().parents[1] / 'security/native-sources.json'
    if evidence['sources'] != json.loads(manifest.read_text()):
        raise ValueError('macOS build evidence does not match pinned native sources')
    system = ctypes.CDLL(None)

    class DlInfo(ctypes.Structure):
        _fields_ = [('name', ctypes.c_char_p), ('base', ctypes.c_void_p),
                    ('symbol', ctypes.c_char_p), ('address', ctypes.c_void_p)]

    system.dladdr.argtypes = [ctypes.c_void_p, ctypes.POINTER(DlInfo)]
    system.dladdr.restype = ctypes.c_int
    for module, symbol in (
        ('zlib', 'zlibVersion'), ('pyexpat', 'XML_ExpatVersion'),
        ('PIL._imaging', 'opj_version'), ('lxml.etree', 'xmlCheckVersion'),
        ('lxml.etree', 'xsltEngineVersion'), ('_ssl', 'OpenSSL_version'),
        ('_sqlite3', 'sqlite3_libversion'),
    ):
        handle = ctypes.CDLL(find_spec(module).origin)
        info = DlInfo()
        if not system.dladdr(ctypes.cast(getattr(handle, symbol), ctypes.c_void_p), ctypes.byref(info)):
            raise ValueError(f'Cannot locate macOS native dependency: {module}')
        path = Path(os.fsdecode(info.name)).resolve()
        if path.parent != (prefix / 'lib').resolve():
            raise ValueError(f'{module} loaded a native library outside the patched prefix')
        if hashlib.sha256(path.read_bytes()).hexdigest() != evidence['libraries'].get(path.name):
            raise ValueError(f'{module} does not match the patched macOS build')
    inventory['patch_evidence'] = evidence
    return evidence


def check_artifacts(directory, evidence):
    from PyInstaller.archive.readers import CArchiveReader
    if __package__:
        from .verify_build_security import reject_unused_browser_runtime
    else:
        from verify_build_security import reject_unused_browser_runtime

    protected = ('libz.', 'liblzma.', 'libexpat.', 'libssl.', 'libcrypto.',
                 'libsqlite3.', 'libpng', 'libjpeg.', 'libxml2.', 'libxslt.',
                 'libexslt.', 'libopenjp2.')
    checked = {}
    for name in ('browser_controller', 'computer_controller', 'terminal_controller'):
        archive = CArchiveReader(str(directory / name))
        reject_unused_browser_runtime(archive, name)
        checked[name] = {}
        for entry in archive.toc:
            basename = Path(entry).name
            if (not basename.endswith('.dylib') or not basename.startswith(protected)
                    or archive.toc[entry][-1] == 'n'):
                continue
            actual = fingerprint(archive.extract(entry))
            if actual != evidence['fingerprints'].get(basename):
                raise ValueError(f'{name} bundles an unapproved macOS native library: {entry}')
            checked[name][entry] = actual
        if not checked[name]:
            raise ValueError(f'{name} has no verified macOS native libraries')
    return checked
