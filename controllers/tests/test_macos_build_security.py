# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

import struct
from pathlib import Path
import unittest
from unittest.mock import patch
from scripts.macos_build_security import check_artifacts, fingerprint


def library(payload=b'compiled native code'):
    size = 152
    header = struct.pack('<IIIIIIII', 0xFEEDFACF, 0x0100000C, 0, 6, 1, size, 0, 0)
    segment = struct.pack('<II16sQQQQIIII', 0x19, size, b'__TEXT', 0, 512 + len(payload), 0,
                          512 + len(payload), 7, 5, 1, 0)
    section = struct.pack('<16s16sQQIIIIIIII', b'__text', b'__TEXT', 512, len(payload),
                          512, 0, 0, 0, 0, 0, 0, 0)
    return (header + segment + section).ljust(512, b'\0') + payload


class MachOSecurityTests(unittest.TestCase):
    def test_packaging_header_changes_preserve_code_but_code_changes_do_not(self):
        original = library()
        metadata_change = bytearray(original)
        struct.pack_into('<I', metadata_change, 24, 42)
        self.assertEqual(fingerprint(original), fingerprint(metadata_change))
        self.assertNotEqual(fingerprint(original), fingerprint(library(b'modified native code')))

    def test_wrong_architecture_or_truncated_commands_fail_closed(self):
        wrong_arch = bytearray(library())
        struct.pack_into('<I', wrong_arch, 4, 0x01000007)
        for data in (b'not Mach-O', wrong_arch, library()[:40]):
            with self.subTest(data=bytes(data[:16])), self.assertRaises(ValueError):
                fingerprint(data)

    def test_packaged_libraries_must_match_the_patched_build(self):
        data = library()

        class Archive:
            toc = {'libz.1.dylib': (0, 0, 0, 0, 'b'),
                   'alias/libz.1.dylib': (0, 0, 0, 0, 'n')}

            def extract(self, name):
                return data

        evidence = {'fingerprints': {'libz.1.dylib': fingerprint(data)}}
        with patch('PyInstaller.archive.readers.CArchiveReader', return_value=Archive()):
            checked = check_artifacts(Path('dist'), evidence)
            self.assertEqual(len(checked), 3)
            self.assertTrue(all(len(entries) == 1 for entries in checked.values()))
            with self.assertRaisesRegex(ValueError, 'unapproved macOS native library'):
                check_artifacts(Path('dist'), {'fingerprints': {}})

    def test_missing_native_libraries_and_unused_node_are_rejected(self):
        for entries, message in (({}, 'no verified macOS native libraries'),
                                 ({'playwright/driver/node': (0, 0, 0, 0, 'b')}, 'unused Playwright/Node')):
            archive = type('Archive', (), {'toc': entries})()
            with patch('PyInstaller.archive.readers.CArchiveReader', return_value=archive):
                with self.assertRaisesRegex(ValueError, message):
                    check_artifacts(Path('dist'), {'fingerprints': {}})
