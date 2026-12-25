#!/usr/bin/env python3
"""Record native component versions and reject affected release build inputs."""

import argparse
import ctypes
import hashlib
from importlib.metadata import version
from importlib.util import find_spec
import json
import os
from pathlib import Path
import platform
import re
import subprocess
import sys


def version_tuple(value):
    match = re.search(r'(\d+)\.(\d+)\.(\d+)', str(value))
    if match is None:
        raise ValueError(f'Cannot read version: {value!r}')
    return tuple(map(int, match.groups()))


def read_blkid_version(library):
    library.blkid_get_library_version.argtypes = [ctypes.POINTER(ctypes.c_char_p),
                                                  ctypes.POINTER(ctypes.c_char_p)]
    library.blkid_get_library_version.restype = ctypes.c_int
    release = ctypes.c_char_p()
    library.blkid_get_library_version(ctypes.byref(release), None)
    return release.value.decode('ascii')


def collect_inventory():
    import pyexpat
    import sqlite3
    import ssl
    import zlib
    from lxml import etree
    from PIL import features
    import playwright

    node = Path(playwright.__file__).parent / 'driver' / ('node.exe' if os.name == 'nt' else 'node')
    result = subprocess.run([str(node), '-p', 'JSON.stringify(process.versions)'],
                            check=True, text=True, capture_output=True, timeout=30)
    inventory = {
        'platform': sys.platform,
        'architecture': platform.machine(),
        'python': platform.python_version(),
        'openssl': ssl.OPENSSL_VERSION,
        'expat': pyexpat.EXPAT_VERSION,
        'sqlite': sqlite3.sqlite_version,
        'zlib': zlib.ZLIB_RUNTIME_VERSION,
        'libxml2': '.'.join(map(str, etree.LIBXML_VERSION)),
        'libxslt': '.'.join(map(str, etree.LIBXSLT_VERSION)),
        'openjpeg': features.version('jpg_2000'),
        'jpeg': features.version_feature('libjpeg_turbo'),
        'packages': {name: version(name) for name in ('playwright', 'lxml', 'Pillow', 'pyinstaller')},
        'node': json.loads(result.stdout),
        'node_sha256': hashlib.sha256(node.read_bytes()).hexdigest(),
    }
    if sys.platform.startswith('linux'):
        inventory['libblkid'] = read_blkid_version(ctypes.CDLL('libblkid.so.1'))
    return inventory


def check_versions(inventory):
    failures = []
    # Minimum versions selected from the October 2026 vendor advisories.
    minimums = {
        'python': (3, 11, 18),
        'openssl': (3, 5, 9),
        'expat': (2, 9, 0),
        'sqlite': (3, 50, 3),
        'libxml2': (2, 15, 4),
        'libxslt': (1, 1, 45),
    }
    python = version_tuple(inventory['python'])
    python_floors = {(3, 11): 18, (3, 12): 16, (3, 13): 18, (3, 14): 10, (3, 15): 2}
    if python[:2] not in python_floors or python[2] < python_floors[python[:2]]:
        failures.append('Python does not include the October 2026 security fixes')
    for name, minimum in minimums.items():
        if name != 'python' and version_tuple(inventory[name]) < minimum:
            failures.append(f'{name} {inventory[name]} is below {minimum}')
    if (1, 3, 1) < version_tuple(inventory['zlib']) <= (1, 3, 2):
        failures.append('zlib needs the CVE-2026-85091 patch')
    node = inventory['node']
    if version_tuple(node['node']) < (24, 22, 1):
        failures.append('The Playwright Node runtime needs version 24.22.1 or later')
    if version_tuple(node['openssl']) < (3, 5, 9):
        failures.append('The Playwright Node runtime contains affected OpenSSL')
    if version_tuple(node['sqlite']) < (3, 50, 3):
        failures.append('The Playwright Node runtime contains affected SQLite')
    if version_tuple(inventory['packages']['playwright']) < (1, 64, 1):
        failures.append('Playwright needs version 1.64.1 or later')
    if inventory.get('openjpeg') and version_tuple(inventory['openjpeg']) <= (2, 5, 4):
        failures.append('OpenJPEG needs the CVE-2026-6192 patch')
    if version_tuple(inventory['expat']) <= (2, 9, 0):
        failures.append('Expat needs the CVE-2026-115506 patch')
    if inventory.get('libblkid') and version_tuple(inventory['libblkid']) < (2, 41, 4):
        failures.append('libblkid needs version 2.41.4 or later for CVE-2026-53615')
    return failures


def verify_linux_patch_evidence(inventory):
    """Verify both the build inputs and the actual libraries loaded by Python."""
    prefix = Path(os.environ.get('NOCA_NATIVE_PREFIX', '/opt/noca-native'))
    evidence = json.loads((prefix / 'build-evidence.json').read_text())
    manifest_path = Path(__file__).resolve().parents[1] / 'security/native-sources.json'
    if evidence['sources'] != json.loads(manifest_path.read_text()):
        raise ValueError('Native source or patch evidence does not match the pinned inputs')
    # dladdr identifies the loaded copy, including copies loaded by extensions.
    libdl = ctypes.CDLL(None)

    class DlInfo(ctypes.Structure):
        _fields_ = [('name', ctypes.c_char_p), ('base', ctypes.c_void_p),
                    ('symbol', ctypes.c_char_p), ('address', ctypes.c_void_p)]

    libdl.dladdr.argtypes = [ctypes.c_void_p, ctypes.POINTER(DlInfo)]
    libdl.dladdr.restype = ctypes.c_int
    for library, symbol in (('libz.so.1', 'zlibVersion'),
                            ('libexpat.so.1', 'XML_ExpatVersion'),
                            ('libopenjp2.so.7', 'opj_version'),
                            ('libblkid.so.1', 'blkid_get_library_version'),
                            ('libfontconfig.so.1', 'FcGetVersion')):
        handle = ctypes.CDLL(library)
        info = DlInfo()
        if not libdl.dladdr(ctypes.cast(getattr(handle, symbol), ctypes.c_void_p), ctypes.byref(info)):
            raise ValueError(f'Cannot locate loaded {library}')
        path = Path(os.fsdecode(info.name)).resolve()
        digest = hashlib.sha256(path.read_bytes()).hexdigest()
        if digest != evidence['libraries'][library]:
            raise ValueError(f'{library} does not match the patched build')
    inventory['patch_evidence'] = evidence


def reject_unused_browser_runtime(archive, service):
    """The CDP browser service must not ship Playwright's unused Node runtime."""
    for entry in archive.toc:
        normalized = entry.replace('\\', '/').lower()
        if (normalized == 'playwright' or normalized.startswith('playwright/')
                or normalized.rsplit('/', 1)[-1] in ('node', 'node.exe')):
            raise ValueError(f'{service} bundles an unused Playwright/Node runtime: {entry}')


def check_linux_artifacts(directory):
    """Reject old system or wheel libraries copied into the frozen executables."""
    from PyInstaller.archive.readers import CArchiveReader

    prefix = Path(os.environ.get('NOCA_NATIVE_PREFIX', '/opt/noca-native'))
    expected = {path.name: hashlib.sha256(path.read_bytes()).hexdigest()
                for path in (prefix / 'lib').glob('*.so*') if path.is_file()}
    protected = tuple(stem + separator for stem in (
        'libz', 'liblzma', 'libexpat', 'libssl', 'libcrypto', 'libsqlite3',
        'libpng16', 'libjpeg', 'libxml2', 'libxslt', 'libexslt', 'libopenjp2', 'libblkid', 'libfontconfig'
    ) for separator in ('.', '-'))
    checked = {}
    for name in ('browser_controller', 'computer_controller', 'terminal_controller'):
        archive = CArchiveReader(str(directory / name))
        reject_unused_browser_runtime(archive, name)
        checked[name] = {}
        for entry in archive.toc:
            basename = Path(entry).name
            if not basename.startswith(protected) or archive.toc[entry][-1] == 'n':
                continue
            data = archive.extract(entry)
            digest = hashlib.sha256(data).hexdigest()
            if expected.get(basename) != digest:
                raise ValueError(f'{name} bundles an unapproved native library: {entry}')
            checked[name][entry] = digest
    return checked


def verify_windows_patch_evidence(inventory):
    from build_secure_windows import source_inputs
    from prepare_windows_runtime import SHA256 as runtime_sha256

    prefix = Path(os.environ['NOCA_NATIVE_PREFIX'])
    evidence = json.loads((prefix / 'build-evidence.json').read_text())
    if evidence['sources'] != source_inputs() or evidence['runtime_archive_sha256'] != runtime_sha256:
        raise ValueError('Windows build evidence does not match the pinned source inputs')
    zlib_dll = prefix / 'bin/zlib1.dll'
    if hashlib.sha256(zlib_dll.read_bytes()).hexdigest() != evidence.get('dlls', {}).get('zlib1.dll'):
        raise ValueError('zlib1.dll does not match the patched Windows build')
    required = {'pyexpat', '_elementtree', 'zlib', 'lxml.etree', 'lxml.objectify', 'PIL._imaging'}
    if not required.issubset(evidence['extensions']):
        raise ValueError('Windows build evidence is missing patched extension modules')
    for module, expected in evidence['extensions'].items():
        spec = find_spec(module)
        if spec is None or spec.origin is None:
            raise ValueError(f'Patched extension is missing: {module}')
        if hashlib.sha256(Path(spec.origin).read_bytes()).hexdigest() != expected:
            raise ValueError(f'{module} does not match the patched Windows build')
    inventory['patch_evidence'] = evidence
    return evidence


def check_windows_artifacts(directory, evidence):
    from PyInstaller.archive.readers import CArchiveReader

    checked = {}
    for service in ('browser_controller', 'computer_controller', 'terminal_controller'):
        archive = CArchiveReader(str(directory / (service + '.exe')))
        reject_unused_browser_runtime(archive, service)
        checked[service] = {}
        for entry in archive.toc:
            normalized = entry.replace('\\', '/').lower()
            basename = normalized.rsplit('/', 1)[-1]
            expected = None
            if basename.endswith('.pyd'):
                parts = normalized.split('/')
                module = '.'.join([*parts[:-1], parts[-1].split('.')[0]])
                protected = module in {'pyexpat', '_elementtree', 'zlib'} or module.startswith(('lxml.', 'pil.'))
                if not protected:
                    continue
                extensions = {key.lower(): value for key, value in evidence['extensions'].items()}
                expected = extensions.get(module)
            elif basename in evidence['dlls']:
                expected = evidence['dlls'][basename]
            elif basename.endswith('.dll') and (basename == 'z.dll' or basename.startswith((
                'libxml2', 'libxslt', 'libexslt', 'libexpat', 'expat', 'zlib',
                'openjp2', 'libopenjp2', 'jpeg', 'libjpeg',
            ))):
                # These libraries are linked into the verified extensions.
                raise ValueError(f'{service} bundles an unexpected native DLL: {entry}')
            else:
                continue
            digest = hashlib.sha256(archive.extract(entry)).hexdigest()
            if expected is None or digest != expected:
                raise ValueError(f'{service} bundles an unapproved Windows binary: {entry}')
            checked[service][entry] = digest
        bundled_stdlib = {
            name.replace('\\', '/').rsplit('/', 1)[-1].split('.')[0].lower()
            for name in checked[service] if name.lower().endswith('.pyd')
        }
        missing_stdlib = {'zlib', 'pyexpat', '_elementtree'} - bundled_stdlib
        if missing_stdlib:
            raise ValueError(f'{service} is missing patched standard library modules: {sorted(missing_stdlib)}')
        if ('windows_native_bootstrap' not in archive.toc
                or archive.toc['windows_native_bootstrap'][-1] != 's'):
            raise ValueError(f'{service} is missing the patched native startup hook')
        if 'python311.dll' not in {Path(name.replace('\\', '/')).name.lower() for name in checked[service]}:
            raise ValueError(f'{service} is missing the verified Python runtime')
    return checked


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--output', type=Path, required=True)
    parser.add_argument('--artifacts', type=Path)
    args = parser.parse_args()
    inventory = collect_inventory()
    failures = check_versions(inventory)
    if sys.platform.startswith('linux'):
        try:
            verify_linux_patch_evidence(inventory)
        except (OSError, ValueError, KeyError) as exc:
            failures.append(f'Cannot verify native patches: {exc}')
        else:
            failures = [failure for failure in failures if not failure.startswith(
                ('zlib needs', 'Expat needs', 'OpenJPEG needs'))]
        if args.artifacts:
            try:
                inventory['artifacts'] = check_linux_artifacts(args.artifacts)
            except (OSError, ValueError) as exc:
                failures.append(f'Artifact security check failed: {exc}')
    elif sys.platform == 'win32':
        try:
            evidence = verify_windows_patch_evidence(inventory)
        except (OSError, ValueError, KeyError) as exc:
            failures.append(f'Cannot verify Windows native patches: {exc}')
        else:
            failures = [failure for failure in failures if not failure.startswith(
                ('zlib needs', 'Expat needs', 'OpenJPEG needs'))]
            if args.artifacts:
                try:
                    inventory['artifacts'] = check_windows_artifacts(args.artifacts, evidence)
                except (OSError, ValueError, KeyError) as exc:
                    failures.append(f'Artifact security check failed: {exc}')
    elif sys.platform == 'darwin':
        from macos_build_security import verify_patch_evidence, check_artifacts
        try:
            evidence = verify_patch_evidence(inventory)
        except (OSError, ValueError, KeyError, AttributeError) as exc:
            failures.append(f'Cannot verify macOS native patches: {exc}')
        else:
            failures = [failure for failure in failures if not failure.startswith(
                ('zlib needs', 'Expat needs', 'OpenJPEG needs'))]
            if args.artifacts:
                try:
                    inventory['artifacts'] = check_artifacts(args.artifacts, evidence)
                except (OSError, ValueError, KeyError) as exc:
                    failures.append(f'Artifact security check failed: {exc}')
    inventory['failures'] = failures
    args.output.parent.mkdir(parents=True, exist_ok=True)
    args.output.write_text(json.dumps(inventory, indent=2) + '\n')
    if failures:
        print('\n'.join(failures), file=sys.stderr)
        return 1
    print(f'Security build checks passed; inventory: {args.output}')
    return 0


if __name__ == '__main__':
    raise SystemExit(main())
