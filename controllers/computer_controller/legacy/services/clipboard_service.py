"""Bounded, stateless access to the current system text clipboard."""

from __future__ import annotations

import ctypes
import logging
import platform
import shutil
import subprocess
import time

from core.runtime import build_desktop_subprocess_env


logger = logging.getLogger(__name__)

MAX_CLIPBOARD_TEXT_CHARS = 1_048_576
CLIPBOARD_TIMEOUT_SECONDS = 3


class ClipboardUnavailableError(RuntimeError):
    """Raised when this runtime has no supported clipboard backend."""


class ClipboardOperationError(RuntimeError):
    """Raised when an available clipboard backend fails."""


def read_clipboard_text() -> str:
    """Return current text without retaining it in the service."""
    system = platform.system()
    if system == "Windows":
        text = _read_windows_clipboard()
    elif system == "Darwin":
        text = _run_clipboard_reader(["pbpaste"])
    elif system == "Linux":
        command = _linux_clipboard_command(read=True)
        text = _run_clipboard_reader(command)
    else:
        raise ClipboardUnavailableError(f"clipboard is unsupported on {system}")

    if len(text) > MAX_CLIPBOARD_TEXT_CHARS:
        raise ClipboardOperationError("clipboard text exceeds the service limit")
    return text


def write_clipboard_text(text: str) -> None:
    """Replace current text without saving or restoring prior contents."""
    if len(text) > MAX_CLIPBOARD_TEXT_CHARS:
        raise ValueError("clipboard text exceeds the service limit")

    system = platform.system()
    if system == "Windows":
        _write_windows_clipboard(text)
    elif system == "Darwin":
        _run_clipboard_writer(["pbcopy"], text)
    elif system == "Linux":
        command = _linux_clipboard_command(read=False)
        _run_clipboard_writer(command, text)
    else:
        raise ClipboardUnavailableError(f"clipboard is unsupported on {system}")


def clipboard_backend_name() -> str | None:
    """Return the selected backend name without reading clipboard contents."""
    system = platform.system()
    if system == "Windows":
        return "win32"
    if system == "Darwin":
        return "pbcopy" if shutil.which("pbcopy") and shutil.which("pbpaste") else None
    if system == "Linux":
        if shutil.which("xclip"):
            return "xclip"
        if shutil.which("xsel"):
            return "xsel"
    return None


def _linux_clipboard_command(*, read: bool) -> list[str]:
    if shutil.which("xclip"):
        return ["xclip", "-selection", "clipboard", "-o" if read else "-in"]
    if shutil.which("xsel"):
        return ["xsel", "--clipboard", "--output" if read else "--input"]
    raise ClipboardUnavailableError("install xclip or xsel for Linux clipboard access")


def _run_clipboard_reader(command: list[str]) -> str:
    try:
        result = subprocess.run(
            command,
            capture_output=True,
            check=False,
            timeout=CLIPBOARD_TIMEOUT_SECONDS,
            env=build_desktop_subprocess_env(),
        )
    except FileNotFoundError as exc:
        raise ClipboardUnavailableError("clipboard backend is not installed") from exc
    except subprocess.TimeoutExpired as exc:
        raise ClipboardOperationError("clipboard read timed out") from exc

    if result.returncode != 0:
        logger.warning("Clipboard read backend failed with code %s", result.returncode)
        raise ClipboardOperationError("clipboard read failed")
    try:
        return result.stdout.decode("utf-8")
    except UnicodeDecodeError as exc:
        raise ClipboardOperationError("clipboard text is not valid UTF-8") from exc


def _run_clipboard_writer(command: list[str], text: str) -> None:
    try:
        result = subprocess.run(
            command,
            input=text.encode("utf-8"),
            capture_output=True,
            check=False,
            timeout=CLIPBOARD_TIMEOUT_SECONDS,
            env=build_desktop_subprocess_env(),
        )
    except FileNotFoundError as exc:
        raise ClipboardUnavailableError("clipboard backend is not installed") from exc
    except subprocess.TimeoutExpired as exc:
        raise ClipboardOperationError("clipboard write timed out") from exc

    if result.returncode != 0:
        logger.warning("Clipboard write backend failed with code %s", result.returncode)
        raise ClipboardOperationError("clipboard write failed")


def _open_windows_clipboard(user32) -> None:
    for _ in range(10):
        if user32.OpenClipboard(None):
            return
        time.sleep(0.02)
    raise ClipboardOperationError("clipboard is busy")


def _read_windows_clipboard() -> str:
    user32 = ctypes.windll.user32
    kernel32 = ctypes.windll.kernel32
    cf_unicode_text = 13
    user32.IsClipboardFormatAvailable.argtypes = [ctypes.c_uint]
    user32.IsClipboardFormatAvailable.restype = ctypes.c_bool
    user32.GetClipboardData.argtypes = [ctypes.c_uint]
    user32.GetClipboardData.restype = ctypes.c_void_p
    kernel32.GlobalLock.argtypes = [ctypes.c_void_p]
    kernel32.GlobalLock.restype = ctypes.c_void_p
    kernel32.GlobalUnlock.argtypes = [ctypes.c_void_p]

    if not user32.IsClipboardFormatAvailable(cf_unicode_text):
        return ""

    _open_windows_clipboard(user32)
    try:
        handle = user32.GetClipboardData(cf_unicode_text)
        if not handle:
            raise ClipboardOperationError("clipboard text could not be read")
        pointer = kernel32.GlobalLock(handle)
        if not pointer:
            raise ClipboardOperationError("clipboard text could not be locked")
        try:
            return ctypes.wstring_at(pointer)
        finally:
            kernel32.GlobalUnlock(handle)
    finally:
        user32.CloseClipboard()


def _write_windows_clipboard(text: str) -> None:
    user32 = ctypes.windll.user32
    kernel32 = ctypes.windll.kernel32
    cf_unicode_text = 13
    gmem_moveable = 0x0002
    encoded = text.encode("utf-16-le") + b"\x00\x00"

    user32.SetClipboardData.argtypes = [ctypes.c_uint, ctypes.c_void_p]
    user32.SetClipboardData.restype = ctypes.c_void_p
    kernel32.GlobalAlloc.argtypes = [ctypes.c_uint, ctypes.c_size_t]
    kernel32.GlobalAlloc.restype = ctypes.c_void_p
    kernel32.GlobalLock.argtypes = [ctypes.c_void_p]
    kernel32.GlobalLock.restype = ctypes.c_void_p
    kernel32.GlobalUnlock.argtypes = [ctypes.c_void_p]
    kernel32.GlobalFree.argtypes = [ctypes.c_void_p]
    kernel32.GlobalFree.restype = ctypes.c_void_p
    handle = kernel32.GlobalAlloc(gmem_moveable, len(encoded))
    if not handle:
        raise ClipboardOperationError("clipboard memory allocation failed")

    transferred = False
    pointer = kernel32.GlobalLock(handle)
    if not pointer:
        kernel32.GlobalFree(handle)
        raise ClipboardOperationError("clipboard memory could not be locked")
    try:
        ctypes.memmove(pointer, encoded, len(encoded))
    finally:
        kernel32.GlobalUnlock(handle)

    _open_windows_clipboard(user32)
    try:
        if not user32.EmptyClipboard():
            raise ClipboardOperationError("clipboard could not be cleared")
        if not user32.SetClipboardData(cf_unicode_text, handle):
            raise ClipboardOperationError("clipboard text could not be written")
        transferred = True
    finally:
        user32.CloseClipboard()
        if not transferred:
            kernel32.GlobalFree(handle)
