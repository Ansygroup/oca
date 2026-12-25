#!/usr/bin/env python3
"""Build patched Windows extensions and wheels with the selected MSVC toolchain."""

import argparse
from contextlib import chdir
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tarfile
import zipfile

from fetch_native_sources import fetch_sources
from prepare_windows_runtime import SHA256 as RUNTIME_SHA256


ROOT = Path(__file__).resolve().parents[1]
NATIVE_INPUTS = ('python', 'zlib', 'zlib-patch', 'expat', 'libxml2', 'libxslt',
                 'openjpeg', 'openjpeg-patch', 'libjpeg-turbo')


def source_inputs():
    native = json.loads((ROOT / 'security/native-sources.json').read_text())
    wheels = json.loads((ROOT / 'security/windows-sources.json').read_text())
    return {**{name: native[name] for name in NATIVE_INPUTS}, **wheels}


def run(arguments, cwd=None, env=None):
    subprocess.run([str(value) for value in arguments], cwd=cwd, env=env, check=True)


def unpack(archive, destination):
    if destination.exists():
        shutil.rmtree(destination)
    destination.mkdir(parents=True)
    # fetch_sources verifies every archive before this function is called.
    with tarfile.open(archive) as source:
        members = source.getmembers()
        roots = {Path(member.name).parts[0] for member in members}
        if len(roots) != 1:
            raise ValueError(f'Expected one source directory in {archive}')
        source.extractall(destination)
    return destination / roots.pop()


def apply_patch(source, patch):
    env = os.environ.copy()
    # Keep git apply independent of the parent GitLab checkout and its index.
    for variable in ('GIT_DIR', 'GIT_WORK_TREE', 'GIT_INDEX_FILE'):
        env.pop(variable, None)
    env['GIT_CEILING_DIRECTORIES'] = str(source.parent)
    run(['git', 'apply', '--check', patch], cwd=source, env=env)
    run(['git', 'apply', patch], cwd=source, env=env)


def cmake(source, build, prefix, options, tests=False):
    run(['cmake', '-S', source, '-B', build, '-G', 'NMake Makefiles',
         '-DCMAKE_BUILD_TYPE=Release', f'-DCMAKE_INSTALL_PREFIX={prefix}',
         '-DCMAKE_INSTALL_LIBDIR=lib', f'-DCMAKE_PREFIX_PATH={prefix}',
         '-DCMAKE_MSVC_RUNTIME_LIBRARY=MultiThreadedDLL', *options])
    run(['cmake', '--build', build])
    if tests:
        run(['ctest', '--test-dir', build, '--output-on-failure'])
    run(['cmake', '--install', build])


def alias_library(prefix, pattern, destination):
    candidates = list((prefix / 'lib').glob(pattern))
    if len(candidates) != 1:
        raise ValueError(f'Expected one {pattern} library; found {candidates}')
    target = prefix / 'lib' / destination
    if candidates[0] != target:
        shutil.copyfile(candidates[0], target)
    return target.stem


def alias_lxml_libraries(prefix):
    # These CMake projects append "s" to MSVC Release static libraries;
    # lxml's static build expects the "_a" suffix instead.
    for name in ('libxml2', 'libxslt', 'libexslt'):
        alias_library(prefix, name + 's.lib', name + '_a.lib')


def build_zlib_libraries(source, prefix, build):
    cmake(source, build / 'cmake/zlib', prefix,
          ['-DZLIB_BUILD_SHARED=OFF', '-DZLIB_BUILD_STATIC=ON', '-DZLIB_BUILD_TESTING=ON'], tests=True)
    zlib_library = alias_library(prefix, 'zs.lib', 'zlib.lib')
    # Pillow prefers z.lib. Make that name select our static library too.
    alias_library(prefix, 'zs.lib', 'z.lib')
    # Keep the shared import library out of all wheel library search paths.
    shared_prefix = build / 'shared-zlib'
    cmake(source, build / 'cmake/zlib-shared', shared_prefix,
          ['-DZLIB_BUILD_SHARED=ON', '-DZLIB_BUILD_STATIC=OFF', '-DZLIB_BUILD_TESTING=ON'], tests=True)
    (prefix / 'bin').mkdir(parents=True, exist_ok=True)
    # The pinned CMake build names its DLL z.dll; consumers expect zlib1.dll.
    shutil.copyfile(shared_prefix / 'bin/z.dll', prefix / 'bin/zlib1.dll')
    return zlib_library


def replace_dynamic_zlib(analysis, prefix):
    replacement = prefix / 'bin/zlib1.dll'
    if not replacement.is_file():
        raise FileNotFoundError(f'Patched shared zlib is missing: {replacement}')
    # Keep each dependency's destination, including copies in subdirectories.
    analysis.binaries = [
        (destination, str(replacement), typecode)
        if destination.replace('\\', '/').rsplit('/', 1)[-1].lower() == 'zlib1.dll'
        else (destination, source, typecode)
        for destination, source, typecode in analysis.binaries
    ]


def build_stdlib(python_source, prefix, overlay, expat_library, zlib_library, build):
    from setuptools import Distribution, Extension

    python_source = python_source.resolve()
    prefix = prefix.resolve()
    overlay = overlay.resolve()
    build = build.resolve()
    include = [str(prefix / 'include'), str(python_source / 'Include/internal'),
               str(python_source / 'Modules/expat')]
    # _elementtree checks the exact Expat C API version exported by pyexpat.
    # Build both modules against the same headers and library.
    modules = []
    for name, filename, library in (
        ('pyexpat', 'pyexpat.c', expat_library),
        ('_elementtree', '_elementtree.c', expat_library),
        ('zlib', 'zlibmodule.c', zlib_library),
    ):
        modules.append(Extension(
            name, sources=[str(Path('Modules') / filename)],
            include_dirs=include, library_dirs=[str(prefix / 'lib')],
            libraries=[library], define_macros=[('Py_BUILD_CORE_MODULE', '1'), ('XML_STATIC', '1')],
        ))
    # Setuptools embeds source paths in object paths. Absolute source paths
    # repeat the checkout directory and exceed MSVC's path length limit.
    with chdir(python_source):
        distribution = Distribution({'name': 'noca-patched-stdlib', 'ext_modules': modules})
        command = distribution.get_command_obj('build_ext')
        command.build_lib = str(overlay)
        command.build_temp = str(build)
        command.ensure_finalized()
        command.run()


def configure_lxml(source):
    # libxml2 uses its built-in Unicode/ISO-8859 codecs. Do not link an unrelated
    # iconv installation from the Windows runner. bcrypt provides libxml2 entropy.
    setupinfo = source / 'setupinfo.py'
    text = setupinfo.read_text(encoding='utf-8')
    old = "libs = ['libxslt', 'libexslt', 'libxml2', 'iconv']"
    if text.count(old) != 1:
        raise ValueError('The pinned lxml Windows library list changed')
    text = text.replace(old, "libs = ['libxslt', 'libexslt', 'libxml2']")
    old = "libs.extend(['zlib', 'WS2_32'])"
    if text.count(old) != 1:
        raise ValueError('The pinned lxml Windows system library list changed')
    setupinfo.write_text(text.replace(old, "libs.extend(['zlib', 'WS2_32', 'bcrypt'])"), encoding='utf-8')


def wheel_extensions(wheel):
    result = {}
    with zipfile.ZipFile(wheel) as archive:
        for name in archive.namelist():
            if name.endswith('.pyd'):
                parts = name.split('/')
                module = '.'.join([*parts[:-1], parts[-1].split('.')[0]])
                result[module] = hashlib.sha256(archive.read(name)).hexdigest()
    return result


def smoke_test(overlay, wheels, build):
    run([sys.executable, '-m', 'venv', build / 'smoke-env'])
    python = build / 'smoke-env/Scripts/python.exe'
    run([python, '-m', 'pip', 'install', '--no-deps', *wheels])
    env = os.environ.copy()
    env['PYTHONPATH'] = str(overlay)
    env['NOCA_ZLIB_DLL'] = str(build / 'native/bin/zlib1.dll')
    code = '''
import ctypes, io, os, zlib, pyexpat, _elementtree, xml.etree.ElementTree as ET
from pathlib import Path
from lxml import etree
from PIL import Image, features
data = b'patched Windows native build' * 100
shared_zlib = ctypes.CDLL(os.environ['NOCA_ZLIB_DLL'])
shared_zlib.zlibVersion.restype = ctypes.c_char_p
assert shared_zlib.zlibVersion() == b'1.3.2'
for module in (zlib, pyexpat, _elementtree):
    assert Path(module.__file__).resolve().parent == Path(os.environ['PYTHONPATH']).resolve()
assert ET.Element is _elementtree.Element
assert zlib.decompress(zlib.compress(data)) == data
assert ET.fromstring('<root><item>ok</item></root>')[0].text == 'ok'
parser = pyexpat.ParserCreate()
parser.Parse('<root/>', True)
assert etree.LIBXML_VERSION >= (2, 15, 4)
assert etree.LIBXSLT_VERSION >= (1, 1, 45)
assert features.check_codec('jpg_2000')
for format in ('PNG', 'JPEG', 'JPEG2000'):
    stream = io.BytesIO()
    Image.new('RGB', (8, 8), 'red').save(stream, format=format)
    stream.seek(0)
    with Image.open(stream) as image:
        image.load()
        assert image.size == (8, 8)
print('Patched XML, compression, and image codec smoke tests passed')
'''
    run([python, '-c', code], env=env)


def build(build_root):
    if sys.platform != 'win32' or sys.version_info[:3] != (3, 11, 18):
        raise RuntimeError('Use the pinned Windows x64 Python 3.11.18 interpreter')
    if os.environ.get('VSCMD_ARG_TGT_ARCH') != 'x64':
        raise RuntimeError('Initialize the MSVC x64 build environment first')
    inputs = source_inputs()
    cache = build_root / 'downloads'
    fetch_sources(inputs, cache)
    sources = {name: unpack(cache / name, build_root / 'sources' / name)
               for name in inputs if not name.endswith('-patch')}
    prefix = build_root / 'native'
    # Windows locks loaded .pyd files. Keep rebuilt modules separate and select
    # them through PYTHONPATH in subsequent test and packaging processes.
    overlay = build_root / 'stdlib'
    wheels = build_root / 'wheels'
    wheels.mkdir(parents=True, exist_ok=True)
    apply_patch(sources['zlib'], cache / 'zlib-patch')
    apply_patch(sources['openjpeg'], cache / 'openjpeg-patch')

    def compile_library(name, options, tests=False, subdirectory=''):
        cmake(sources[name] / subdirectory, build_root / 'cmake' / name,
              prefix, options, tests=tests)

    zlib_library = build_zlib_libraries(sources['zlib'], prefix, build_root)
    compile_library('expat', ['-DEXPAT_SHARED_LIBS=OFF', '-DEXPAT_MSVC_STATIC_CRT=OFF',
                             '-DEXPAT_BUILD_DOCS=OFF', '-DEXPAT_BUILD_TESTS=ON',
                             '-DEXPAT_BUILD_EXAMPLES=OFF'], tests=True, subdirectory='expat')
    expat_library = alias_library(prefix, '*expat*.lib', 'patched-expat.lib')
    compile_library('libxml2', ['-DBUILD_SHARED_LIBS=OFF', '-DLIBXML2_WITH_ICONV=OFF',
                               '-DLIBXML2_WITH_PROGRAMS=OFF', '-DLIBXML2_WITH_TESTS=OFF',
                               '-DLIBXML2_WITH_PYTHON=OFF', '-DLIBXML2_WITH_ZLIB=ON',
                               f'-DZLIB_LIBRARY={prefix / "lib/zlib.lib"}',
                               f'-DZLIB_INCLUDE_DIR={prefix / "include"}'])
    compile_library('libxslt', ['-DBUILD_SHARED_LIBS=OFF', '-DLIBXSLT_WITH_PYTHON=OFF',
                               '-DLIBXSLT_WITH_PROGRAMS=OFF', '-DLIBXSLT_WITH_TESTS=OFF'])
    alias_lxml_libraries(prefix)
    compile_library('libjpeg-turbo', ['-DENABLE_SHARED=OFF', '-DENABLE_STATIC=ON',
                                     '-DWITH_CRT_DLL=ON', '-DWITH_TURBOJPEG=OFF',
                                     '-DWITH_TOOLS=OFF', '-DWITH_TESTS=OFF'])
    alias_library(prefix, 'jpeg-static.lib', 'jpeg.lib')
    compile_library('openjpeg', ['-DBUILD_SHARED_LIBS=OFF', '-DBUILD_CODEC=OFF', '-DBUILD_TESTING=OFF'])
    build_stdlib(sources['python'], prefix, overlay, expat_library, zlib_library,
                 build_root / 'stdlib-objects')
    # PYTHONPATH alone cannot override built-ins in the standalone runtime.
    shutil.copyfile(ROOT / 'scripts/windows_native_bootstrap.py', overlay / 'sitecustomize.py')

    env = os.environ.copy()
    env['INCLUDE'] = os.pathsep.join([str(prefix / 'include'), str(prefix / 'include/libxml2'),
                                       env.get('INCLUDE', '')])
    env['LIB'] = os.pathsep.join([str(prefix / 'lib'), env.get('LIB', '')])
    env['LIBRARY'] = env['LIB']
    # STATIC selects lxml's existing static libraries; STATICBUILD would download
    # separate prebuilt libraries and must remain unset.
    env.pop('STATICBUILD', None)
    env['STATIC'] = 'true'
    env['WITHOUT_CYTHON'] = 'true'
    env['CFLAGS'] = '/DLIBXML_STATIC /DLIBXSLT_STATIC /DLIBEXSLT_STATIC'
    configure_lxml(sources['lxml'])
    run([sys.executable, 'setup.py', 'bdist_wheel', '--dist-dir', wheels], cwd=sources['lxml'], env=env)
    pillow_env = env.copy()
    pillow_env.pop('STATIC', None)
    pillow_env.pop('CFLAGS', None)
    for root in ('JPEG_ROOT', 'JPEG2K_ROOT', 'ZLIB_ROOT'):
        pillow_env[root] = str(prefix)
    run([sys.executable, 'setup.py', 'bdist_wheel', '--dist-dir', wheels], cwd=sources['pillow'], env=pillow_env)
    built_wheels = sorted(wheels.glob('*.whl'))
    if len(built_wheels) != 2:
        raise ValueError(f'Expected exactly two patched wheels: {built_wheels}')
    smoke_test(overlay, built_wheels, build_root)
    extensions = {path.name.split('.')[0]: hashlib.sha256(path.read_bytes()).hexdigest()
                  for path in overlay.glob('*.pyd')}
    constraints = []
    wheel_hashes = {}
    for wheel in built_wheels:
        extensions.update(wheel_extensions(wheel))
        package = wheel.name.split('-')[0]
        constraints.append(f'{package} @ {wheel.as_uri()}')
        wheel_hashes[wheel.name] = hashlib.sha256(wheel.read_bytes()).hexdigest()
    (build_root / 'constraints.txt').write_text('\n'.join(constraints) + '\n')
    dlls = {'zlib1.dll': hashlib.sha256((prefix / 'bin/zlib1.dll').read_bytes()).hexdigest()}
    for pattern in ('python3*.dll', 'libcrypto*.dll', 'libssl*.dll', '*lzma*.dll',
                    'sqlite3.dll', 'tcl*.dll', 'tk*.dll'):
        for path in Path(sys.base_prefix).rglob(pattern):
            digest = hashlib.sha256(path.read_bytes()).hexdigest()
            if path.name.lower() in dlls and dlls[path.name.lower()] != digest:
                raise ValueError(f'Conflicting runtime DLLs: {path.name}')
            dlls[path.name.lower()] = digest
    evidence = {'sources': inputs, 'runtime_archive_sha256': RUNTIME_SHA256,
                'extensions': extensions, 'wheels': wheel_hashes, 'dlls': dlls}
    (prefix / 'build-evidence.json').write_text(json.dumps(evidence, indent=2) + '\n')


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('build_root', type=Path)
    build(parser.parse_args().build_root.resolve())
