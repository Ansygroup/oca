# -*- mode: python ; coding: utf-8 -*-

import os
import sys
from pathlib import Path
import browser_use

# Get the current directory
current_dir = Path.cwd()
native_prefix = os.environ.get('NOCA_NATIVE_PREFIX') if sys.platform == 'win32' else None
native_overlay = Path(native_prefix).parent / 'stdlib' if native_prefix else None
patched_native_binaries = [(str(path), '.') for path in native_overlay.glob('*.pyd')] if native_overlay else []

# Get browser_use package path
browser_use_path = Path(browser_use.__file__).parent

print("Browser binaries are host-provisioned at runtime and are not bundled.")

a = Analysis(
    ['../browser_controller/launcher.py'],
    pathex=[str(current_dir.parent), str(current_dir.parent / 'browser_controller')],
    binaries=patched_native_binaries,
    datas=[
        ('../browser_controller/main.py', '.'),
        ('../browser_controller/__init__.py', '.'),
        ('../browser_controller/api', 'api'),
        ('../browser_controller/core', 'core'),
        ('../browser_controller/models', 'models'),
        ('../browser_controller/services', 'services'),
        ('../browser_controller/utils', 'utils'),
        ('../browser_controller/config', 'config'),
        ('../http_auth', 'http_auth'),
        # Include the entire browser_use package with all JS files
        (str(browser_use_path), 'browser_use/'),
    ],
    hiddenimports=[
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
        'browser_use',
        'browser_use.browser',
        'browser_use.browser.browser',
        'browser_use.browser.context',
        'browser_use.browser.service',
        'browser_use.browser.session',
        'browser_use.dom',
        'browser_use.dom.service',
        'browser_use.controller',
        'browser_use.controller.service',
        'browser_use.agent',
        'browser_use.agent.service',
        'browser_use.agent.views',
        'browser_use.utils',
        'browser_use.telemetry',
        'browser_use.telemetry.service',
        'markdownify',
        'cleantext',
        'beautifulsoup4',
        'lxml',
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
    # browser-use uses CDP directly; Chromium is provisioned on the host.
    excludes=['playwright'],
    win_no_prefer_redirects=False,
    win_private_assemblies=False,
    cipher=None,
    noarchive=False,
)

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
    name='browser_controller',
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
