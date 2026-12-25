# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

import ctypes
from pathlib import Path
import stat
import sys
from types import SimpleNamespace
import unittest
from unittest.mock import Mock, patch

from noca_agent.config import ConfigurationError
from noca_agent.mcp_host import (
    _DataBlob, _windows_data_protection, linked_path, open_browser,
    owner_only_permissions, protect_key, restrict_permissions, unprotect_key,
)


class MCPHostTests(unittest.TestCase):
    def test_linux_and_windows_browser_launch_and_manual_fallback(self):
        url = 'https://identity.example/authorize?state=public-state'
        for platform in ('linux', 'win32'):
            with self.subTest(platform=platform), patch('noca_agent.mcp_host.sys.platform', platform), \
                    patch('noca_agent.mcp_host.webbrowser.open', return_value=True) as browser, \
                    patch('noca_agent.mcp_host.subprocess.run') as launch:
                self.assertTrue(open_browser(url))
                browser.assert_called_once_with(url)
                launch.assert_not_called()
                browser.return_value = False
                self.assertFalse(open_browser(url))
                browser.side_effect = OSError('no desktop browser')
                self.assertFalse(open_browser(url))

    def test_windows_uses_key_protection_instead_of_posix_mode_bits(self):
        path = Mock(spec=Path)
        with patch('noca_agent.mcp_host.windows_host', return_value=True), \
                patch('noca_agent.mcp_host._windows_data_protection', return_value=b'protected') as protect:
            restrict_permissions(path, 0o700)
            path.chmod.assert_not_called()
            self.assertTrue(owner_only_permissions(SimpleNamespace(st_mode=0o777)))
            self.assertEqual(protect_key(b'key'), b'protected')
            protect.assert_called_once_with(b'key', decrypt=False)
            unprotect_key(b'protected')
            self.assertEqual(protect.call_args.kwargs, {'decrypt': True})
        with patch('noca_agent.mcp_host.windows_host', return_value=False), \
                patch('noca_agent.mcp_host.sys.platform', 'darwin'):
            restrict_permissions(path, 0o700)
            path.chmod.assert_called_once_with(0o700)
            self.assertFalse(owner_only_permissions(SimpleNamespace(st_mode=0o644)))
            self.assertTrue(owner_only_permissions(SimpleNamespace(st_mode=0o600)))
            self.assertEqual(protect_key(b'key'), b'key')
            self.assertEqual(unprotect_key(b'key'), b'key')

    def test_windows_reparse_points_and_posix_links_are_rejected(self):
        path = Mock(spec=Path)
        for info in (SimpleNamespace(st_mode=stat.S_IFLNK),
                     SimpleNamespace(st_mode=stat.S_IFDIR, st_file_attributes=0x400)):
            path.lstat.return_value = info
            self.assertTrue(linked_path(path))
        path.lstat.return_value = SimpleNamespace(st_mode=stat.S_IFREG)
        self.assertFalse(linked_path(path))

    def test_dpapi_flags_buffer_ownership_and_safe_failures(self):
        for decrypt in (False, True):
            with self.subTest(decrypt=decrypt):
                buffers = []
                def operation(source, description, entropy, reserved, prompt, flags, destination):
                    self.assertIsNone(description)
                    self.assertIsNone(entropy)
                    self.assertIsNone(reserved)
                    self.assertIsNone(prompt)
                    self.assertEqual(flags, 1)  # UI forbidden; no machine-wide key.
                    blob = ctypes.cast(source, ctypes.POINTER(_DataBlob)).contents
                    self.assertEqual(ctypes.string_at(blob.pbData, blob.cbData), b'PRIVATE_KEY')
                    buffer = ctypes.create_string_buffer(b'protected-result')
                    buffers.append(buffer)
                    output = ctypes.cast(destination, ctypes.POINTER(_DataBlob)).contents
                    output.cbData = len(b'protected-result')
                    output.pbData = ctypes.cast(buffer, ctypes.POINTER(ctypes.c_ubyte))
                    return True
                protect, unprotect = Mock(side_effect=operation), Mock(side_effect=operation)
                free = Mock()
                with patch('noca_agent.mcp_host._load_windows_crypto', return_value=(
                        SimpleNamespace(CryptProtectData=protect, CryptUnprotectData=unprotect),
                        SimpleNamespace(LocalFree=free))):
                    self.assertEqual(_windows_data_protection(b'PRIVATE_KEY', decrypt=decrypt), b'protected-result')
                    (unprotect if decrypt else protect).assert_called_once()
                    (protect if decrypt else unprotect).assert_not_called()
                    self.assertEqual(ctypes.string_at(buffers[0], len(b'protected-result')), bytes(len(b'protected-result')))
                    free.assert_called_once()
                    (unprotect if decrypt else protect).return_value = False
                    (unprotect if decrypt else protect).side_effect = None
                    with self.assertRaises(ConfigurationError) as caught:
                        _windows_data_protection(b'PRIVATE_KEY', decrypt=decrypt)
                    self.assertNotIn('PRIVATE_KEY', str(caught.exception))
                    self.assertEqual(free.call_count, 1)
        with patch('noca_agent.mcp_host._load_windows_crypto', side_effect=OSError('PRIVATE_NATIVE_ERROR')):
            with self.assertRaises(ConfigurationError) as caught:
                _windows_data_protection(b'key', decrypt=False)
            self.assertNotIn('PRIVATE_NATIVE_ERROR', str(caught.exception))

    @unittest.skipUnless(sys.platform == 'win32', 'requires native Windows DPAPI')
    def test_native_windows_key_roundtrip_and_tampering(self):
        from cryptography.fernet import Fernet
        key = Fernet.generate_key()
        protected = protect_key(key)
        self.assertNotEqual(protected, key)
        self.assertEqual(unprotect_key(protected), key)
        with self.assertRaises(ConfigurationError):
            unprotect_key(b'invalid-dpapi-key')
