"""Check release admission against vulnerable and patched component inventories."""

import copy
import ctypes
import hashlib
import importlib.util
import io
import json
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch
import os
import shutil
import struct
import subprocess
import sys


ROOT = Path(__file__).resolve().parents[1]


def load_script(name):
    spec = importlib.util.spec_from_file_location(name, ROOT / 'scripts' / f'{name}.py')
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


security = load_script('verify_build_security')
fetch = load_script('fetch_native_sources')


@unittest.skipIf(os.name == 'nt', 'requires Bash')
class NativeBuildLoggingTests(unittest.TestCase):
    def test_linux_wrapper_selects_native_openssl_after_child_builder_exits(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            scripts, tools, prefix = root / 'scripts', root / 'tools', root / 'native'
            scripts.mkdir()
            tools.mkdir()
            (prefix / 'bin').mkdir(parents=True)
            wrapper = scripts / 'ci-linux-build.sh'
            text = (ROOT / 'scripts/ci-linux-build.sh').read_text()
            text = text.replace('/opt/noca-native', str(prefix))
            text = text.replace('/opt/rh/gcc-toolset-14/root/usr/bin/sudo', str(root / 'unused-sudo'))
            wrapper.write_text(text)
            commands = {
                tools / 'dnf': '#!/bin/sh\nexit 0\n',
                tools / 'openssl': '#!/bin/sh\necho "wrong OpenSSL executable" >&2\nexit 127\n',
                prefix / 'bin/openssl': '#!/bin/sh\necho "native OpenSSL fixture"\n',
            }
            for path, contents in commands.items():
                path.write_text(contents)
                path.chmod(0o700)
            # A child process cannot select the parent's executable path.
            (scripts / 'build_secure_linux_runtime.sh').write_text('export PATH="$FIXTURE_PREFIX/bin:$PATH"\n')
            (root / 'setup.sh').write_text(
                'set -e\ncommand -v openssl > "$OPENSSL_OBSERVED"\nopenssl version\nexit 23\n'
            )
            env = dict(os.environ, PATH=str(tools) + os.pathsep + os.environ['PATH'],
                       FIXTURE_PREFIX=str(prefix), OPENSSL_OBSERVED=str(root / 'selected-openssl'))
            result = subprocess.run(['bash', str(wrapper)], env=env, capture_output=True, text=True)
            self.assertEqual(result.returncode, 23, result.stdout + result.stderr)
            self.assertEqual((root / 'selected-openssl').read_text().strip(), str(prefix / 'bin/openssl'))
            self.assertIn('native OpenSSL fixture', result.stdout)
            self.assertNotIn('wrong OpenSSL executable', result.stderr)

    def test_macos_build_uses_homebrew_python_and_rebuilds_native_wheels(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            scripts, tools = root / 'scripts', root / 'tools'
            scripts.mkdir()
            tools.mkdir()
            bootstrap = root / 'Homebrew Python with spaces/bin/python3.12'
            bootstrap.parent.mkdir(parents=True)
            commands = {
                tools / 'uname': '#!/bin/sh\nif [ "$1" = -s ]; then echo Darwin; else echo arm64; fi\n',
                tools / 'brew': (
                    '#!/bin/sh\n'
                    'if [ "$1" = install ]; then printf "%s\\n" "$*" > "$BREW_REQUEST"; exit 0; fi\n'
                    'if [ "$2" = python@3.12 ]; then printf "%s\\n" "$BOOTSTRAP_PREFIX"; '
                    'else printf "%s\\n" "$FIXTURE_ROOT"; fi\n'
                ),
                tools / 'pkg-config': '#!/bin/sh\nexit 0\n',
                bootstrap: '#!/bin/sh\n[ "$1" = --version ] || exit 1\necho "Homebrew bootstrap Python"\n',
            }
            for path, text in commands.items():
                path.write_text(text)
                path.chmod(0o700)
            wrapper = scripts / 'ci-macos-build.sh'
            shutil.copyfile(ROOT / 'scripts/ci-macos-build.sh', wrapper)
            (scripts / 'build_secure_macos_runtime.sh').write_text(
                'printf "%s\\n" "$NOCA_BOOTSTRAP_PYTHON" > "$BOOTSTRAP_OBSERVED"\n'
            )
            (root / 'setup.sh').write_text(
                'printf "%s\\n" "$PIP_NO_BINARY" "$PIP_NO_CACHE_DIR" > "$FIXTURE_ROOT/pip-options"\nexit 23\n'
            )
            env = dict(os.environ, PATH=str(tools) + os.pathsep + os.environ['PATH'],
                       FIXTURE_ROOT=str(root), BOOTSTRAP_PREFIX=str(bootstrap.parent.parent),
                       BREW_REQUEST=str(root / 'brew-request'), BOOTSTRAP_OBSERVED=str(root / 'bootstrap-path'))
            env.pop('PIP_NO_CACHE_DIR', None)
            result = subprocess.run(['bash', str(wrapper)], env=env, capture_output=True, text=True)
            self.assertEqual(result.returncode, 23, result.stdout + result.stderr)
            self.assertEqual((root / 'bootstrap-path').read_text().strip(), str(bootstrap))
            self.assertEqual((root / 'pip-options').read_text().splitlines(), ['lxml,pillow', '1'])
            self.assertIn('Homebrew bootstrap Python', result.stdout)
            self.assertIn('python@3.12', (root / 'brew-request').read_text())

    def test_large_native_build_failure_keeps_full_log_and_bounds_console_output(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            scripts = root / 'scripts'
            scripts.mkdir()
            build = scripts / 'build_secure_linux_runtime.sh'
            build.write_text((ROOT / 'scripts/build_secure_linux_runtime.sh').read_text())
            # Fail at the bootstrap step, before downloads or native builds.
            (scripts / 'fetch_native_sources.py').write_text(
                "import sys\n"
                "sys.stdout.write('compile-output-start\\n' + 'x' * 5_000_000 + '\\n')\n"
                "sys.stdout.flush()\n"
                "print('FINAL NATIVE BUILD ERROR', file=sys.stderr)\n"
                "sys.exit(23)\n"
            )
            env = dict(os.environ, NOCA_NATIVE_BUILD_ROOT=str(root / 'native-build'),
                       NOCA_NATIVE_PREFIX=str(root / 'prefix'), NOCA_BUILD_JOBS='1',
                       NOCA_BOOTSTRAP_PYTHON=sys.executable)
            result = subprocess.run(['bash', str(build)], env=env, capture_output=True, text=True)
            self.assertEqual(result.returncode, 23, result.stdout + result.stderr)
            console = result.stdout + result.stderr
            self.assertIn('Native build failed (exit 23)', console)
            self.assertIn('FINAL NATIVE BUILD ERROR', console)
            self.assertLess(len(console.encode()), 67_000)
            log = root / 'build/logs/linux-native-build.log'
            self.assertIn(str(log), console)
            self.assertGreater(log.stat().st_size, 4_194_304)
            contents = log.read_text()
            self.assertTrue(contents.startswith('compile-output-start\n'))
            self.assertTrue(contents.endswith('FINAL NATIVE BUILD ERROR\n'))


class BuildSecurityTests(unittest.TestCase):
    def test_windows_archive_failure_does_not_undo_validated_runtime_patches(self):
        self.inventory.update(zlib='1.3.2', expat='expat_2.9.0', openjpeg='2.5.4', node_sha256='node-digest')
        with tempfile.TemporaryDirectory() as directory:
            output = Path(directory) / 'inventory.json'
            with patch.object(sys, 'platform', 'win32'), \
                    patch.object(sys, 'argv', ['verify_build_security.py', '--output', str(output), '--artifacts', directory]), \
                    patch.object(sys, 'stderr', io.StringIO()), \
                    patch.object(security, 'collect_inventory', return_value=self.inventory), \
                    patch.object(security, 'verify_windows_patch_evidence', return_value={}), \
                    patch.object(security, 'check_windows_artifacts', side_effect=ValueError('unapproved zlib1.dll')):
                self.assertEqual(security.main(), 1)
            self.assertEqual(json.loads(output.read_text())['failures'],
                             ['Artifact security check failed: unapproved zlib1.dll'])

    def test_linux_download_keeps_the_existing_https_backend(self):
        url = 'https://example.invalid/source'
        with patch.object(fetch.sys, 'platform', 'linux'), \
                patch.object(fetch.urllib.request, 'urlopen', return_value=io.BytesIO(b'archive')) as request, \
                patch.object(fetch.subprocess, 'run', side_effect=AssertionError('PowerShell used')):
            self.assertEqual(fetch.download_bytes(url), b'archive')
            request.assert_called_once_with(url, timeout=120)

    def setUp(self):
        self.inventory = {
            'python': '3.11.18', 'openssl': 'OpenSSL 3.5.9 29 Sep 2026',
            'expat': 'expat_2.9.1', 'sqlite': '3.53.4', 'zlib': '1.3.1',
            'libxml2': '2.15.4', 'libxslt': '1.1.45', 'openjpeg': '2.5.5',
            'packages': {'playwright': '1.64.1'},
            'node': {'node': '24.22.1', 'openssl': '3.5.9', 'sqlite': '3.53.4'},
        }

    def test_reported_runtime_versions_are_rejected(self):
        inventory = copy.deepcopy(self.inventory)
        inventory.update(python='3.11.0', openssl='OpenSSL 1.1.1q',
                         expat='expat_2.4.7', libxml2='2.14.6',
                         libxslt='1.1.43', openjpeg='2.5.4', zlib='1.3.2')
        inventory['node'].update(node='22.18.0', openssl='3.0.16', sqlite='3.50.2')
        failures = security.check_versions(inventory)
        for component in ('Python', 'openssl', 'libxml2', 'libxslt', 'zlib', 'Expat', 'OpenJPEG', 'Node'):
            with self.subTest(component=component):
                self.assertTrue(any(component in failure for failure in failures), failures)

    def test_newer_python_minor_still_needs_its_security_patch(self):
        self.inventory['python'] = '3.13.17'
        self.assertTrue(security.check_versions(self.inventory))
        self.inventory['python'] = '3.13.18'
        self.assertEqual(security.check_versions(self.inventory), [])

    def test_current_wheel_versions_still_require_native_patches(self):
        self.inventory.update(expat='expat_2.9.0', openjpeg='2.5.4', zlib='1.3.2')
        failures = security.check_versions(self.inventory)
        for cve in ('CVE-2026-115506', 'CVE-2026-6192', 'CVE-2026-85091'):
            self.assertTrue(any(cve in failure for failure in failures), failures)

    def test_old_libblkid_is_rejected(self):
        self.inventory['libblkid'] = '2.37.4'
        self.assertTrue(any('CVE-2026-53615' in failure for failure in security.check_versions(self.inventory)))
        self.inventory['libblkid'] = '2.41.6'
        self.assertEqual(security.check_versions(self.inventory), [])

    def test_source_digest_mismatch_stops_download(self):
        manifest = {'example': {'version': '1.0.0', 'url': 'https://example.invalid/source',
                                'sha256': hashlib.sha256(b'expected').hexdigest()}}
        with tempfile.TemporaryDirectory() as directory:
            destination = Path(directory)
            with patch.object(fetch, 'download_bytes', return_value=b'changed'):
                with self.assertRaisesRegex(ValueError, 'SHA-256 mismatch'):
                    fetch.fetch_sources(manifest, destination)
            self.assertFalse((destination / 'example').exists())

    def test_verified_sources_can_be_reused_without_network(self):
        data = b'verified archive'
        manifest = {'example': {'version': '1.0.0', 'url': 'https://example.invalid/source',
                                'sha256': hashlib.sha256(data).hexdigest()}}
        with tempfile.TemporaryDirectory() as directory:
            destination = Path(directory)
            (destination / 'example').write_bytes(data)
            with patch.object(fetch, 'download_bytes', side_effect=AssertionError('network used')):
                fetch.fetch_sources(manifest, destination)


@unittest.skipIf(importlib.util.find_spec('PyInstaller') is None, 'requires build dependencies')
class ArtifactSecurityTests(unittest.TestCase):
    def test_old_system_and_wheel_libraries_are_rejected_after_freezing(self):
        from PyInstaller.archive.writers import CArchiveWriter

        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            prefix = root / 'native'
            (prefix / 'lib').mkdir(parents=True)
            approved = prefix / 'lib' / 'libxml2.so.16'
            approved.write_bytes(b'patched libxml2')
            approved_fonts = prefix / 'lib' / 'libfontconfig.so.1'
            approved_fonts.write_bytes(b'fontconfig using patched expat')
            old = root / 'old-library'
            old.write_bytes(b'affected libxml2')
            artifacts = root / 'dist'
            artifacts.mkdir()
            for entry, source, accepted in (
                ('libxml2.so.16', approved, True),
                ('libxml2.so.16', old, False),
                ('libfontconfig.so.1', approved_fonts, True),
                ('libfontconfig.so.1', old, False),
                ('libxml2.so.2', old, False),
                ('lxml.libs/libxml2-oldhash.so.2', old, False),
                ('libblkid.so.1', old, False),
                ('playwright/driver/node', approved, False),
                ('playwright/driver/package/index.js', approved, False),
                ('node', approved, False),
            ):
                with self.subTest(entry=entry, accepted=accepted):
                    for service in ('browser_controller', 'computer_controller', 'terminal_controller'):
                        CArchiveWriter(str(artifacts / service), [(entry, str(source), True, 'b')], 'python')
                    with patch.dict(os.environ, NOCA_NATIVE_PREFIX=str(prefix)):
                        if accepted:
                            self.assertEqual(len(security.check_linux_artifacts(artifacts)), 3)
                        else:
                            with self.assertRaisesRegex(ValueError, 'unapproved native library|unused Playwright/Node runtime'):
                                security.check_linux_artifacts(artifacts)


@unittest.skipUnless((sys.platform.startswith('linux') or sys.platform == 'darwin') and os.environ.get('NOCA_NATIVE_PREFIX'),
                     'requires the patched native Expat')
class NativeExpatTests(unittest.TestCase):
    def test_entity_amplification_is_rejected_before_expansion(self):
        library_name = 'libexpat.1.dylib' if sys.platform == 'darwin' else 'libexpat.so.1'
        library = ctypes.CDLL(str(Path(os.environ['NOCA_NATIVE_PREFIX']) / 'lib' / library_name))
        library.XML_ParserCreate.argtypes = [ctypes.c_char_p]
        library.XML_ParserCreate.restype = ctypes.c_void_p
        library.XML_ParserFree.argtypes = [ctypes.c_void_p]
        library.XML_Parse.argtypes = [ctypes.c_void_p, ctypes.c_char_p, ctypes.c_int, ctypes.c_int]
        library.XML_GetErrorCode.argtypes = [ctypes.c_void_p]
        library.XML_SetBillionLaughsAttackProtectionMaximumAmplification.argtypes = [ctypes.c_void_p, ctypes.c_float]
        library.XML_SetBillionLaughsAttackProtectionMaximumAmplification.restype = ctypes.c_ubyte
        library.XML_SetBillionLaughsAttackProtectionActivationThreshold.argtypes = [ctypes.c_void_p, ctypes.c_ulonglong]
        library.XML_SetBillionLaughsAttackProtectionActivationThreshold.restype = ctypes.c_ubyte
        handler_type = ctypes.CFUNCTYPE(None, ctypes.c_void_p, ctypes.c_char_p, ctypes.c_int)
        library.XML_SetCharacterDataHandler.argtypes = [ctypes.c_void_p, handler_type]
        emitted = []
        handler = handler_type(lambda user, data, size: emitted.append(size))
        parser = library.XML_ParserCreate(None)
        self.assertTrue(parser)
        try:
            self.assertTrue(library.XML_SetBillionLaughsAttackProtectionMaximumAmplification(parser, 1.0))
            self.assertTrue(library.XML_SetBillionLaughsAttackProtectionActivationThreshold(parser, 1024))
            library.XML_SetCharacterDataHandler(parser, handler)
            declarations = ['<!ENTITY e0 "0123456789">']
            for n in range(1, 6):
                declarations.append(f'<!ENTITY e{n} "' + f'&e{n-1};' * 10 + '">')
            data = ('<!DOCTYPE r [' + ''.join(declarations) + ']><r>&e5;</r>').encode()
            self.assertEqual(library.XML_Parse(parser, data, len(data), 1), 0)
            self.assertEqual(library.XML_GetErrorCode(parser), 43)  # amplification limit breach
            self.assertEqual(emitted, [], 'The parser expanded entity data before rejection')
        finally:
            library.XML_ParserFree(parser)


@unittest.skipUnless(sys.platform.startswith('linux') and os.environ.get('NOCA_NATIVE_PREFIX'),
                     'requires the rebuilt Linux Fontconfig')
class NativeFontconfigTests(unittest.TestCase):
    def setUp(self):
        self.path = Path(os.environ['NOCA_NATIVE_PREFIX']) / 'lib/libfontconfig.so.1'
        self.library = ctypes.CDLL(str(self.path))

    def test_fontconfig_uses_expat_without_old_libxml2(self):
        self.library.FcGetVersion.restype = ctypes.c_int
        self.assertEqual(self.library.FcGetVersion(), 21701)
        dynamic = subprocess.run(['readelf', '-d', str(self.path)], check=True, capture_output=True, text=True).stdout
        self.assertIn('libexpat.so.1', dynamic)
        self.assertNotIn('libxml2.so', dynamic)

    def test_font_configuration_xml_parses(self):
        self.library.FcConfigCreate.restype = ctypes.c_void_p
        self.library.FcConfigDestroy.argtypes = [ctypes.c_void_p]
        self.library.FcConfigParseAndLoad.argtypes = [ctypes.c_void_p, ctypes.c_char_p, ctypes.c_int]
        self.library.FcConfigParseAndLoad.restype = ctypes.c_int
        config = self.library.FcConfigCreate()
        self.assertTrue(config)
        try:
            with tempfile.TemporaryDirectory() as directory:
                path = Path(directory) / 'fonts.conf'
                path.write_text('<fontconfig><alias><family>probe</family><prefer>'
                                '<family>sans-serif</family></prefer></alias></fontconfig>')
                self.assertEqual(self.library.FcConfigParseAndLoad(config, os.fsencode(path), 1), 1)
        finally:
            self.library.FcConfigDestroy(config)


@unittest.skipUnless(sys.platform.startswith('linux') and os.environ.get('NOCA_NATIVE_PREFIX'),
                     'requires the patched Linux native build')
class NativeBlockidTests(unittest.TestCase):
    def setUp(self):
        path = Path(os.environ['NOCA_NATIVE_PREFIX']) / 'lib/libblkid.so.1'
        self.library = ctypes.CDLL(str(path))
        signatures = {
            'blkid_new_probe_from_filename': ([ctypes.c_char_p], ctypes.c_void_p),
            'blkid_probe_enable_superblocks': ([ctypes.c_void_p, ctypes.c_int], ctypes.c_int),
            'blkid_probe_enable_partitions': ([ctypes.c_void_p, ctypes.c_int], ctypes.c_int),
            'blkid_probe_set_partitions_flags': ([ctypes.c_void_p, ctypes.c_int], ctypes.c_int),
            'blkid_do_fullprobe': ([ctypes.c_void_p], ctypes.c_int),
            'blkid_probe_get_partitions': ([ctypes.c_void_p], ctypes.c_void_p),
            'blkid_partlist_numof_partitions': ([ctypes.c_void_p], ctypes.c_int),
            'blkid_partlist_get_partition': ([ctypes.c_void_p, ctypes.c_int], ctypes.c_void_p),
            'blkid_partition_get_start': ([ctypes.c_void_p], ctypes.c_longlong),
            'blkid_free_probe': ([ctypes.c_void_p], None),
        }
        for name, (arguments, result) in signatures.items():
            function = getattr(self.library, name)
            function.argtypes = arguments
            function.restype = result

    def test_library_version_includes_the_partition_fix(self):
        self.assertGreaterEqual(security.version_tuple(security.read_blkid_version(self.library)), (2, 41, 4))

    def partition_starts(self, relative_start):
        # A small regular file contains an MBR and one extended boot record.
        # Probing this fixture does not open or modify a host block device.
        data = bytearray(129 * 512)
        for sector, partition_type, start, length in (
            (0, 0x05, 1, 128), (1, 0x83, relative_start, 32),
        ):
            offset = sector * 512
            data[offset + 510:offset + 512] = b'\x55\xaa'
            data[offset + 446 + 4] = partition_type
            struct.pack_into('<II', data, offset + 446 + 8, start, length)
        with tempfile.TemporaryDirectory() as directory:
            image = Path(directory) / 'partitions.img'
            image.write_bytes(data)
            probe = self.library.blkid_new_probe_from_filename(os.fsencode(image))
            self.assertTrue(probe)
            try:
                self.assertEqual(self.library.blkid_probe_enable_superblocks(probe, 0), 0)
                self.assertEqual(self.library.blkid_probe_enable_partitions(probe, 1), 0)
                self.assertEqual(self.library.blkid_probe_set_partitions_flags(probe, 1 << 2), 0)
                self.assertEqual(self.library.blkid_do_fullprobe(probe), 0)
                partitions = self.library.blkid_probe_get_partitions(probe)
                self.assertTrue(partitions)
                return [self.library.blkid_partition_get_start(
                    self.library.blkid_partlist_get_partition(partitions, index))
                    for index in range(self.library.blkid_partlist_numof_partitions(partitions))]
            finally:
                self.library.blkid_free_probe(probe)

    def test_valid_extended_partition_is_reported(self):
        self.assertIn(2, self.partition_starts(1))

    def test_extended_partition_cannot_wrap_to_the_mbr(self):
        self.assertNotIn(0, self.partition_starts(0xffffffff))


if __name__ == '__main__':
    unittest.main()
