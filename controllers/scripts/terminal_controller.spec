# -*- mode: python ; coding: utf-8 -*-

import os
import sys
from pathlib import Path

# Get the current directory
current_dir = Path.cwd()
native_prefix = os.environ.get('NOCA_NATIVE_PREFIX') if sys.platform == 'win32' else None
native_overlay = Path(native_prefix).parent / 'stdlib' if native_prefix else None
patched_native_binaries = [(str(path), '.') for path in native_overlay.glob('*.pyd')] if native_overlay else []

def remove_incompatible_linux_runtime_binaries(analysis):
    """Use target Linux runtime copies for libraries tied closely to glibc."""
    if not sys.platform.startswith('linux'):
        return

    blocked_names = {'libgcc_s.so.1'}
    analysis.binaries = [
        entry
        for entry in analysis.binaries
        if not any(Path(str(part)).name in blocked_names for part in entry[:2])
    ]

a = Analysis(
    ['../terminal_controller/launcher.py'],
    pathex=[str(current_dir), str(current_dir / 'terminal_controller')],
    binaries=patched_native_binaries,
    datas=[
        ('../terminal_controller/main.py', '.'),
        ('../terminal_controller/__init__.py', '.'),
        ('../terminal_controller/api', 'api'),
        ('../terminal_controller/core', 'core'),
        ('../terminal_controller/models', 'models'),
        ('../terminal_controller/services', 'services'),
        ('../terminal_controller/utils', 'utils'),
        ('../terminal_controller/config', 'config'),
        ('../http_auth', 'http_auth'),
    ],
    hiddenimports=[
        'main',
        'http_auth',
        'http_auth.middleware',
        'service_transport',
        'service_child_env',
        'uvicorn.lifespan.on',
        'uvicorn.lifespan.off',
        'uvicorn.protocols.websockets.auto',
        'uvicorn.protocols.http.auto',
        'uvicorn.protocols.websockets.websockets_impl',
        'uvicorn.protocols.http.httptools_impl',
        'uvicorn.protocols.http.h11_impl',
        'uvicorn.loops.auto',
        'uvicorn.loops.asyncio',
        'aiofiles',
        'aiofiles.os',
        'aiofiles.base',
        'asyncio',
        'tomllib',
        'fastapi.applications',
        'fastapi.routing',
        'fastapi.middleware',
        'fastapi.middleware.cors',
        'pydantic',
        'pydantic.main',
        'pydantic.fields',
        'starlette.applications',
        'starlette.routing',
        'starlette.middleware',
        'starlette.responses',
    ],
    hookspath=[],
    hooksconfig={},
    runtime_hooks=[str(Path(SPECPATH) / 'windows_native_bootstrap.py')] if native_overlay else [],
    excludes=[],
    win_no_prefer_redirects=False,
    win_private_assemblies=False,
    cipher=None,
    noarchive=False,
)

remove_incompatible_linux_runtime_binaries(a)

if native_prefix:
    sys.path.insert(0, str(Path(SPECPATH)))
    from build_secure_windows import replace_dynamic_zlib
    replace_dynamic_zlib(a, Path(native_prefix))

pyz = PYZ(a.pure, a.zipped_data, cipher=None)

exe = EXE(
    pyz,
    a.scripts,
    a.binaries,
    a.zipfiles,
    a.datas,
    [],
    name='terminal_controller',
    debug=False,
    bootloader_ignore_signals=False,
    strip=False,
    upx=False,  # Preserve native module hashes for security checks.
    upx_exclude=[],
    runtime_tmpdir=None,
    console=True,
    disable_windowed_traceback=False,
    argv_emulation=False,
    target_arch=None,
    codesign_identity=None,
    entitlements_file=None,
)
