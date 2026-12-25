# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Run Linux protection fixtures with the capabilities of the shipped agent."""
from contextlib import contextmanager
import ctypes
from pathlib import Path


class _Header(ctypes.Structure):
    _fields_ = [("version", ctypes.c_uint32), ("pid", ctypes.c_int)]


class _Data(ctypes.Structure):
    _fields_ = [("effective", ctypes.c_uint32), ("permitted", ctypes.c_uint32),
                ("inheritable", ctypes.c_uint32)]


def _capabilities():
    library = ctypes.CDLL(None, use_errno=True)
    for name in ("capget", "capset"):
        function = getattr(library, name)
        function.argtypes = [ctypes.POINTER(_Header), ctypes.POINTER(_Data)]
        function.restype = ctypes.c_int
    header = _Header(0x20080522, 0)  # Linux capability ABI v3 uses two words.
    data = (_Data * 2)()
    _call(library.capget, header, data)
    return library, header, data


def _call(function, header, data):
    if function(ctypes.byref(header), data) != 0:
        code = ctypes.get_errno()
        raise OSError(code, f"{function.__name__} failed in Linux test fixture")


def capability_free_source(source):
    # An explicit fixture path also works in isolated Python, where the tests
    # package is not on sys.path. Only test subprocesses lose capabilities.
    path = str(Path(__file__).resolve())
    return f"import runpy; runpy.run_path({path!r}, run_name='__main__')\n" + source


@contextmanager
def without_effective_capabilities():
    """Test an ordinary same-UID attacker, even on a privileged CI runner.

    Keep permitted bits so the test thread can restore its effective set.
    The signing subprocess drops all three sets before it starts.
    """
    library, header, data = _capabilities()
    if not any(word.effective for word in data):
        # OpenShell already removes capabilities and denies capset itself.
        yield
        return
    original = (_Data * 2).from_buffer_copy(data)
    for word in data:
        word.effective = 0
    _call(library.capset, header, data)
    try:
        yield
    finally:
        _call(library.capset, header, original)


if __name__ == "__main__":
    library, header, data = _capabilities()
    if any(word.effective or word.permitted or word.inheritable for word in data):
        _call(library.capset, header, (_Data * 2)())
    _, _, remaining = _capabilities()
    if any(word.effective or word.permitted or word.inheritable for word in remaining):
        raise RuntimeError("Linux test fixture still has capabilities")
