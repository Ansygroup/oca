"""Check Windows source-build inputs and admission of frozen native binaries."""

import ast
import hashlib
from contextlib import nullcontext
import importlib.util
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
from types import ModuleType, SimpleNamespace
import unittest
from unittest.mock import Mock, patch
import zipfile


ROOT = Path(__file__).resolve().parents[1]
with patch.object(sys, 'path', [str(ROOT / 'scripts'), *sys.path]):
    import build_secure_windows as builder
    import fetch_native_sources as fetch
    import verify_build_security as security
    import prepare_windows_runtime as runtime
    from prepare_windows_runtime import SHA256 as RUNTIME_SHA256


class WindowsSourceBuildTests(unittest.TestCase):
    def test_wheels_get_static_zlib_libraries_and_shared_imports_stay_separate(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            prefix = root / 'native'

            def compile_zlib(source, build, installation, options, tests):
                libraries = installation / 'lib'
                libraries.mkdir(parents=True)
                if '-DZLIB_BUILD_STATIC=ON' in options:
                    (libraries / 'zs.lib').write_bytes(b'patched static zlib')
                if '-DZLIB_BUILD_SHARED=ON' in options:
                    (libraries / 'z.lib').write_bytes(b'shared import library')
                    (installation / 'bin').mkdir()
                    (installation / 'bin/z.dll').write_bytes(b'patched shared zlib')

            with patch.object(builder, 'cmake', side_effect=compile_zlib):
                self.assertEqual(builder.build_zlib_libraries(root / 'source', prefix, root), 'zlib')
            for name in ('z.lib', 'zlib.lib', 'zs.lib'):
                self.assertEqual((prefix / 'lib' / name).read_bytes(), b'patched static zlib')
            self.assertEqual((prefix / 'bin/zlib1.dll').read_bytes(), b'patched shared zlib')
            self.assertFalse((prefix / 'bin/z.dll').exists())
            self.assertEqual((root / 'shared-zlib/lib/z.lib').read_bytes(), b'shared import library')

    def test_packaging_replaces_root_and_nested_zlib_dlls(self):
        with tempfile.TemporaryDirectory() as directory:
            prefix = Path(directory)
            replacement = prefix / 'bin/zlib1.dll'
            replacement.parent.mkdir()
            replacement.write_bytes(b'patched shared zlib')
            analysis = SimpleNamespace(binaries=[
                ('zlib1.dll', 'runtime/DLLs/zlib1.dll', 'BINARY'),
                ('tk/ZLIB1.DLL', 'runtime/tk/zlib1.dll', 'BINARY'),
                ('other.dll', 'runtime/other.dll', 'BINARY'),
            ])
            builder.replace_dynamic_zlib(analysis, prefix)
            self.assertEqual(analysis.binaries, [
                ('zlib1.dll', str(replacement), 'BINARY'),
                ('tk/ZLIB1.DLL', str(replacement), 'BINARY'),
                ('other.dll', 'runtime/other.dll', 'BINARY'),
            ])
            replacement.unlink()
            with self.assertRaisesRegex(FileNotFoundError, 'Patched shared zlib is missing'):
                builder.replace_dynamic_zlib(analysis, prefix)

    def test_service_specs_bundle_patched_modules_and_startup_hook_on_windows(self):
        specs = ('scripts/browser_controller.spec', 'scripts/terminal_controller.spec',
                 'computer_controller/packaging/computer_controller.spec')
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory).resolve()
            overlay = root / 'stdlib'
            overlay.mkdir()
            zlib_dll = root / 'native/bin/zlib1.dll'
            zlib_dll.parent.mkdir(parents=True)
            zlib_dll.write_bytes(b'patched shared zlib')
            for name in ('zlib', 'pyexpat', '_elementtree'):
                (overlay / (name + '.pyd')).touch()
            expected_binaries = {(str(path), '.') for path in overlay.glob('*.pyd')}
            for relative in specs:
                spec = ROOT / relative
                tree = ast.parse(spec.read_text())
                setup = [node for node in tree.body if isinstance(node, ast.Assign)
                         and any(isinstance(target, ast.Name) and target.id in
                                 {'native_prefix', 'native_overlay', 'patched_native_binaries'}
                                 for target in node.targets)]
                analysis = next(node.value for node in tree.body if isinstance(node, ast.Assign)
                                and isinstance(node.value, ast.Call)
                                and isinstance(node.value.func, ast.Name) and node.value.func.id == 'Analysis')
                keywords = {keyword.arg: keyword.value for keyword in analysis.keywords}
                replacements = [node for node in tree.body if isinstance(node, ast.If)
                                and isinstance(node.test, ast.Name) and node.test.id == 'native_prefix']
                self.assertTrue(replacements)
                for platform in ('win32', 'linux', 'darwin'):
                    with self.subTest(spec=relative, platform=platform), \
                            patch.object(sys, 'platform', platform), \
                            patch.object(sys, 'path', list(sys.path)), \
                            patch.dict(os.environ, NOCA_NATIVE_PREFIX=str(root / 'native')):
                        namespace = dict(os=os, sys=sys, Path=Path, SPECPATH=str(spec.parent),
                                         repo_root=ROOT, native_binaries=[], node_executables=[])
                        exec(compile(ast.Module(body=setup, type_ignores=[]), str(spec), 'exec'), namespace)
                        binaries = eval(compile(ast.Expression(keywords['binaries']), str(spec), 'eval'), namespace)
                        hooks = eval(compile(ast.Expression(keywords['runtime_hooks']), str(spec), 'eval'), namespace)
                        original_dll = ('zlib1.dll', 'runtime/DLLs/zlib1.dll', 'BINARY')
                        namespace['a'] = SimpleNamespace(binaries=[original_dll])
                        exec(compile(ast.Module(body=replacements, type_ignores=[]), str(spec), 'exec'), namespace)
                        if platform == 'win32':
                            self.assertEqual(set(binaries), expected_binaries)
                            self.assertEqual(hooks, [str(ROOT / 'scripts/windows_native_bootstrap.py')])
                            self.assertEqual(namespace['a'].binaries, [('zlib1.dll', str(zlib_dll), 'BINARY')])
                        else:
                            self.assertEqual(binaries, [])
                            self.assertEqual(hooks, [])
                            self.assertEqual(namespace['a'].binaries, [original_dll])

    def test_native_bootstrap_replaces_builtins_and_rejects_missing_extensions(self):
        from importlib.machinery import ExtensionFileLoader, PathFinder

        names = ('zlib', 'pyexpat', '_elementtree')
        bootstrap = (ROOT / 'scripts/windows_native_bootstrap.py').read_text()

        class PatchedLoader(ExtensionFileLoader):
            def create_module(self, spec):
                return None

            def exec_module(self, module):
                module.patched = True

        for frozen in (False, True):
            for missing in (None, *names):
                with self.subTest(frozen=frozen, missing=missing), tempfile.TemporaryDirectory() as directory:
                    root = Path(directory).resolve()
                    native = root / 'bundle' if frozen else root
                    original = {name: ModuleType(name) for name in names}

                    def find_spec(name, paths):
                        self.assertEqual(paths, [str(native)])
                        if name == missing:
                            return None
                        filename = str(native / (name + '.pyd'))
                        return importlib.util.spec_from_file_location(name, filename,
                                                                     loader=PatchedLoader(name, filename))

                    with patch.dict(sys.modules, original), \
                            patch.object(sys, 'meta_path', list(sys.meta_path)), \
                            patch.object(PathFinder, 'find_spec', side_effect=find_spec), \
                            (patch.object(sys, '_MEIPASS', str(native), create=True) if frozen else nullcontext()):
                        namespace = {'__file__': str(root / 'sitecustomize.py')}
                        if missing:
                            with self.assertRaisesRegex(SystemExit, f'extension is missing: {missing}'):
                                exec(compile(bootstrap, namespace['__file__'], 'exec'), namespace)
                        else:
                            exec(compile(bootstrap, namespace['__file__'], 'exec'), namespace)
                            for name in names:
                                module = sys.modules[name]
                                self.assertIsNot(module, original[name])
                                self.assertTrue(module.patched)
                                self.assertEqual(Path(module.__file__).parent, native)
                                self.assertTrue(importlib.reload(module).patched)

    def test_stdlib_build_uses_short_object_paths_and_restores_working_directory(self):
        original_directory = Path.cwd()
        for configuration, fail in (('', False), ('', True), ('Release', False), ('Release', True)):
            with self.subTest(configuration=configuration, fail=fail), tempfile.TemporaryDirectory() as directory:
                root = Path(directory).resolve()
                source = root / 'sources/python/Python-3.11.18'
                source.mkdir(parents=True)
                overlay = root / 'stdlib'
                objects = root / 'stdlib-objects'
                expected = ['pyexpat', '_elementtree', 'zlib']

                def finalize_command():
                    self.assertEqual(Path(command.build_temp), objects)
                    # Windows setuptools can append the build configuration.
                    command.build_temp = str(objects / configuration)

                def compile_extensions():
                    self.assertEqual(Path.cwd(), source)
                    self.assertEqual(Path(command.build_lib), overlay)
                    self.assertTrue(Path(command.build_temp).is_relative_to(objects))
                    command.ensure_finalized.assert_called_once_with()
                    self.assertEqual([extension.name for extension in command.extensions], expected)
                    for extension in command.extensions:
                        for filename in extension.sources:
                            self.assertFalse(Path(filename).is_absolute())
                            self.assertEqual(Path(filename).parent, Path('Modules'))
                        self.assertTrue(all(Path(item).is_absolute() for item in extension.include_dirs))
                        self.assertEqual(extension.library_dirs, [str(root / 'native/lib')])
                    if fail:
                        raise RuntimeError('simulated compiler failure')

                command = SimpleNamespace(
                    ensure_finalized=Mock(side_effect=finalize_command),
                    run=Mock(side_effect=compile_extensions),
                )

                def make_distribution(options):
                    command.extensions = options['ext_modules']
                    return SimpleNamespace(get_command_obj=Mock(return_value=command))

                # This test checks our build setup and directory handling. It
                # does not need setuptools installed or a working compiler.
                setuptools = SimpleNamespace(
                    Distribution=make_distribution,
                    Extension=lambda name, **options: SimpleNamespace(name=name, **options),
                )
                with patch.dict(sys.modules, setuptools=setuptools):
                    if fail:
                        with self.assertRaisesRegex(RuntimeError, 'simulated compiler failure'):
                            builder.build_stdlib(source, root / 'native', overlay, 'expat', 'zlib', objects)
                    else:
                        builder.build_stdlib(source, root / 'native', overlay, 'expat', 'zlib', objects)
                self.assertEqual(Path.cwd(), original_directory)
                command.run.assert_called_once_with()

    def test_lxml_aliases_use_msvc_release_static_libraries(self):
        with tempfile.TemporaryDirectory() as directory:
            prefix = Path(directory)
            libraries = prefix / 'lib'
            libraries.mkdir()
            for name in ('libxml2', 'libxslt', 'libexslt'):
                (libraries / (name + 's.lib')).write_bytes(name.encode() + b' static library')
                # An unsuffixed DLL import library must not be selected.
                (libraries / (name + '.lib')).write_bytes(b'import library')
            builder.alias_lxml_libraries(prefix)
            for name in ('libxml2', 'libxslt', 'libexslt'):
                expected = name.encode() + b' static library'
                self.assertEqual((libraries / (name + '_a.lib')).read_bytes(), expected)
                self.assertEqual((libraries / (name + 's.lib')).read_bytes(), expected)

    def test_lxml_aliases_reject_missing_static_libraries(self):
        with tempfile.TemporaryDirectory() as directory:
            prefix = Path(directory)
            libraries = prefix / 'lib'
            libraries.mkdir()
            (libraries / 'libxml2.lib').write_bytes(b'import library')
            with self.assertRaisesRegex(ValueError, 'Expected one libxml2s.lib library'):
                builder.alias_lxml_libraries(prefix)
            self.assertFalse((libraries / 'libxml2_a.lib').exists())

    def test_windows_download_passes_url_as_data_to_powershell(self):
        url = "https://example.invalid/source?a=1&b=';throw 'untrusted'"

        def download(arguments, check):
            self.assertTrue(check)
            self.assertEqual(arguments[:4], ['powershell.exe', '-NoProfile', '-NonInteractive', '-File'])
            self.assertEqual(Path(arguments[4]), ROOT / 'scripts/download_windows.ps1')
            self.assertEqual(arguments[5:8], ['-Url', url, '-Destination'])
            Path(arguments[8]).write_bytes(b'downloaded archive')

        with patch.object(fetch.sys, 'platform', 'win32'), \
                patch.object(fetch.subprocess, 'run', side_effect=download), \
                patch.object(fetch.urllib.request, 'urlopen', side_effect=AssertionError('urllib used')):
            self.assertEqual(fetch.download_bytes(url), b'downloaded archive')

    def test_windows_download_failure_stops_without_a_fallback(self):
        failure = subprocess.CalledProcessError(1, ['powershell.exe'])
        with patch.object(fetch.sys, 'platform', 'win32'), \
                patch.object(fetch.subprocess, 'run', side_effect=failure), \
                patch.object(fetch.urllib.request, 'urlopen', side_effect=AssertionError('urllib used')):
            with self.assertRaises(subprocess.CalledProcessError):
                fetch.download_bytes('https://example.invalid/source')

    def test_failed_runtime_download_can_be_retried_without_a_stale_directory(self):
        with tempfile.TemporaryDirectory() as directory:
            destination = Path(directory) / 'runtime'
            with patch.object(runtime, 'download_bytes',
                              side_effect=subprocess.CalledProcessError(1, ['powershell.exe'])):
                with self.assertRaises(subprocess.CalledProcessError):
                    runtime.prepare(destination)
            self.assertFalse(destination.exists())
            # A retry must reach the download and still reject an unapproved archive.
            with patch.object(runtime, 'download_bytes', return_value=b'changed'):
                with self.assertRaisesRegex(ValueError, 'SHA-256 mismatch'):
                    runtime.prepare(destination)
            self.assertFalse(destination.exists())

    def test_runtime_preparation_does_not_overwrite_an_existing_directory(self):
        with tempfile.TemporaryDirectory() as directory:
            destination = Path(directory)
            marker = destination / 'keep'
            marker.write_bytes(b'existing runtime')
            with patch.object(runtime, 'download_bytes', side_effect=AssertionError('network used')):
                with self.assertRaises(FileExistsError):
                    runtime.prepare(destination)
            self.assertEqual(marker.read_bytes(), b'existing runtime')

    def test_lxml_uses_the_built_static_libraries_without_downloading_others(self):
        with tempfile.TemporaryDirectory() as directory:
            source = Path(directory)
            setup = source / 'setupinfo.py'
            setup.write_text("libs = ['libxslt', 'libexslt', 'libxml2', 'iconv']\n"
                             "libs.extend(['zlib', 'WS2_32'])\n")
            builder.configure_lxml(source)
            self.assertNotIn('iconv', setup.read_text())
            self.assertIn('bcrypt', setup.read_text())
            setup.write_text('unexpected upstream library configuration')
            with self.assertRaisesRegex(ValueError, 'library list changed'):
                builder.configure_lxml(source)

    @unittest.skipUnless(__import__('shutil').which('git'), 'requires Git')
    def test_security_patch_does_not_depend_on_the_parent_checkout_index(self):
        with tempfile.TemporaryDirectory() as directory:
            checkout = Path(directory)
            subprocess.run(['git', 'init', '-q', str(checkout)], check=True)
            source = checkout / 'build/source'
            source.mkdir(parents=True)
            target = source / 'example.c'
            target.write_text('affected\n')
            change = checkout / 'fix.patch'
            change.write_text('diff --git a/example.c b/example.c\n'
                              '--- a/example.c\n+++ b/example.c\n@@ -1 +1 @@\n'
                              '-affected\n+patched\n')
            builder.apply_patch(source, change)
            self.assertEqual(target.read_text(), 'patched\n')
            self.assertFalse((checkout / 'example.c').exists())

    def test_wheel_evidence_covers_the_compiled_modules(self):
        with tempfile.TemporaryDirectory() as directory:
            wheel = Path(directory) / 'pillow.whl'
            with zipfile.ZipFile(wheel, 'w') as archive:
                archive.writestr('PIL/_imaging.cp311-win_amd64.pyd', b'patched codec')
                archive.writestr('PIL/__init__.py', b'')
            self.assertEqual(builder.wheel_extensions(wheel), {
                'PIL._imaging': hashlib.sha256(b'patched codec').hexdigest(),
            })

    def test_windows_evidence_rejects_an_affected_replacement_module(self):
        with tempfile.TemporaryDirectory() as directory:
            prefix = Path(directory)
            extension = prefix / 'module.pyd'
            extension.write_bytes(b'patched module')
            modules = ('pyexpat', '_elementtree', 'zlib', 'lxml.etree', 'lxml.objectify', 'PIL._imaging')
            evidence = {
                'sources': builder.source_inputs(), 'runtime_archive_sha256': RUNTIME_SHA256,
                'extensions': {name: hashlib.sha256(extension.read_bytes()).hexdigest() for name in modules},
            }
            zlib_dll = prefix / 'bin/zlib1.dll'
            zlib_dll.parent.mkdir()
            zlib_dll.write_bytes(b'patched shared zlib')
            evidence['dlls'] = {'zlib1.dll': hashlib.sha256(zlib_dll.read_bytes()).hexdigest()}
            (prefix / 'build-evidence.json').write_text(json.dumps(evidence))
            with patch.dict(os.environ, NOCA_NATIVE_PREFIX=str(prefix)), \
                    patch.object(security, 'find_spec', return_value=SimpleNamespace(origin=str(extension))):
                self.assertEqual(security.verify_windows_patch_evidence({}), evidence)
                zlib_dll.write_bytes(b'old shared zlib')
                with self.assertRaisesRegex(ValueError, 'zlib1.dll does not match'):
                    security.verify_windows_patch_evidence({})
                zlib_dll.write_bytes(b'patched shared zlib')
                extension.write_bytes(b'affected module')
                with self.assertRaisesRegex(ValueError, 'does not match'):
                    security.verify_windows_patch_evidence({})


@unittest.skipIf(importlib.util.find_spec('PyInstaller') is None, 'requires build dependencies')
class WindowsArtifactSecurityTests(unittest.TestCase):
    def test_frozen_archives_reject_old_extensions_dlls_and_node(self):
        from PyInstaller.archive.writers import CArchiveWriter

        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            patched = root / 'patched'
            patched.write_bytes(b'approved Windows binary')
            old = root / 'old'
            old.write_bytes(b'affected Windows binary')
            digest = hashlib.sha256(patched.read_bytes()).hexdigest()
            evidence = {'extensions': {'zlib': digest, 'pyexpat': digest, '_elementtree': digest,
                                       'lxml.etree': digest, 'PIL._imaging': digest},
                        'dlls': {'python311.dll': digest, 'zlib1.dll': digest}}
            for replacement in (None, 'zlib.pyd', '_elementtree.pyd', 'pyexpat.pyd', 'lxml\\etree.cp311-win_amd64.pyd',
                                'PIL\\_imaging.cp311-win_amd64.pyd', 'python311.dll',
                                'playwright\\driver\\node.exe', 'zlib1.dll', 'tk\\zlib1.dll', 'z.dll', 'libxml2.dll'):
                with self.subTest(replacement=replacement):
                    names = ['zlib.pyd', '_elementtree.pyd', 'pyexpat.pyd', 'lxml\\etree.cp311-win_amd64.pyd',
                             'PIL\\_imaging.cp311-win_amd64.pyd', 'python311.dll',
                             'zlib1.dll', 'tk\\zlib1.dll']
                    if replacement in ('z.dll', 'libxml2.dll', 'playwright\\driver\\node.exe'):
                        names.append(replacement)
                    entries = [(name, str(old if name == replacement else patched), True, 'b') for name in names]
                    if replacement == 'playwright\\driver\\node.exe':
                        # Even a driver matching the approved build-tool hash
                        # must be excluded from the release archive.
                        entries = [(name, str(patched), True, 'b') for name in names]
                    entries.append(('windows_native_bootstrap', str(ROOT / 'scripts/windows_native_bootstrap.py'), True, 's'))
                    for service in ('browser_controller', 'computer_controller', 'terminal_controller'):
                        CArchiveWriter(str(root / (service + '.exe')), entries, 'python311.dll')
                    if replacement is None:
                        self.assertEqual(len(security.check_windows_artifacts(root, evidence)), 3)
                    else:
                        with self.assertRaisesRegex(ValueError, 'unapproved Windows binary|unexpected native DLL|unused Playwright/Node runtime'):
                            security.check_windows_artifacts(root, evidence)
            for missing in ('zlib.pyd', 'pyexpat.pyd', '_elementtree.pyd'):
                with self.subTest(missing=missing):
                    entries = [(name, str(patched), True, 'b') for name in names
                               if name not in (missing, 'libxml2.dll')]
                    entries.append(('windows_native_bootstrap', str(ROOT / 'scripts/windows_native_bootstrap.py'), True, 's'))
                    for service in ('browser_controller', 'computer_controller', 'terminal_controller'):
                        CArchiveWriter(str(root / (service + '.exe')), entries, 'python311.dll')
                    with self.assertRaisesRegex(ValueError, 'missing patched standard library modules'):
                        security.check_windows_artifacts(root, evidence)
            entries = [(name, str(patched), True, 'b') for name in names if name != 'libxml2.dll']
            for service in ('browser_controller', 'computer_controller', 'terminal_controller'):
                CArchiveWriter(str(root / (service + '.exe')), entries, 'python311.dll')
            with self.assertRaisesRegex(ValueError, 'missing the patched native startup hook'):
                security.check_windows_artifacts(root, evidence)


if __name__ == '__main__':
    unittest.main()
