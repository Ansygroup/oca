# -*- mode: python ; coding: utf-8 -*-

import sys
from pathlib import Path

# Get the current directory
current_dir = Path.cwd()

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
    ['../computer_controller/legacy/launcher.py'],
    pathex=[str(current_dir), str(current_dir / 'computer_controller' / 'legacy')],
    binaries=[],
    datas=[
        ('../computer_controller/legacy/main.py', '.'),
        ('../computer_controller/legacy/__init__.py', '.'),
        ('../computer_controller/legacy/api', 'api'),
        ('../computer_controller/legacy/core', 'core'),
        ('../computer_controller/legacy/models', 'models'),
        ('../computer_controller/legacy/services', 'services'),
        ('../computer_controller/legacy/utils', 'utils'),
        ('../http_auth', 'http_auth'),
    ],
    hiddenimports=[
        'http_auth',
        'http_auth.middleware',
        'uvicorn.lifespan.on',
        'uvicorn.lifespan.off',
        'uvicorn.protocols.websockets.auto',
        'uvicorn.protocols.http.auto',
        'uvicorn.protocols.websockets.websockets_impl',
        'uvicorn.protocols.http.httptools_impl',
        'uvicorn.protocols.http.h11_impl',
        'uvicorn.loops.auto',
        'uvicorn.loops.asyncio',
        'pyautogui',
        'pyautogui._pyautogui_win' if sys.platform == 'win32' else 'pyautogui._pyautogui_x11',
        'pyscreeze',
        'PIL',
        'PIL.Image',
        'PIL.ImageGrab',
        'PIL.ImageTk',
        'tkinter',
        'tkinter.ttk',
        '_tkinter',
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
    runtime_hooks=[],
    excludes=[],
    win_no_prefer_redirects=False,
    win_private_assemblies=False,
    cipher=None,
    noarchive=False,
)

remove_incompatible_linux_runtime_binaries(a)

pyz = PYZ(a.pure, a.zipped_data, cipher=None)

exe = EXE(
    pyz,
    a.scripts,
    a.binaries,
    a.zipfiles,
    a.datas,
    [],
    name='computer-use-service',
    debug=False,
    bootloader_ignore_signals=False,
    strip=False,
    upx=True,
    upx_exclude=[],
    runtime_tmpdir=None,
    console=True,
    disable_windowed_traceback=False,
    argv_emulation=False,
    target_arch=None,
    codesign_identity=None,
    entitlements_file=None,
)
