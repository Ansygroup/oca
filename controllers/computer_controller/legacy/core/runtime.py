"""
Runtime helpers for desktop-session execution and background mode.
"""

from __future__ import annotations

import ctypes
import logging
import os
import platform
import sys
from pathlib import Path, PurePosixPath
from typing import Mapping, Optional


TRUTHY_VALUES = {"1", "true", "yes", "on"}
FALSEY_VALUES = {"0", "false", "no", "off", ""}
LD_LIBRARY_PATH_SEPARATOR = ":"


def _is_bundle_library_path(path: str, bundle_dir: str) -> bool:
    candidate = PurePosixPath(path)
    bundle = PurePosixPath(bundle_dir)
    return candidate == bundle or bundle in candidate.parents


def parse_env_flag(value: Optional[str], default: bool = False) -> bool:
    """Parse a conventional boolean environment variable value."""
    if value is None:
        return default

    normalized = str(value).strip().lower()
    if normalized in TRUTHY_VALUES:
        return True
    if normalized in FALSEY_VALUES:
        return False
    return default


def should_hide_console(
    platform_name: Optional[str] = None, env: Optional[Mapping[str, str]] = None
) -> bool:
    """Only hide the console on Windows when explicitly requested."""
    effective_platform = platform_name or platform.system()
    effective_env = env or os.environ
    return effective_platform == "Windows" and parse_env_flag(
        effective_env.get("COMPUTER_USE_HIDE_CONSOLE"), default=False
    )


def resolve_log_file(
    base_dir: Optional[Path] = None, service_name: str = "computer_use"
) -> Path:
    """Resolve the service log file in the current working directory."""
    effective_base_dir = Path(base_dir or Path.cwd())
    return effective_base_dir / "logs" / f"{service_name}.log"


def build_desktop_subprocess_env(
    env: Optional[Mapping[str, str]] = None,
    display: Optional[str] = None,
    xauthority: Optional[str] = None,
) -> dict:
    """Build an environment for launching system desktop tools from a bundle."""
    subprocess_env = dict(env or os.environ)

    if display is not None:
        subprocess_env["DISPLAY"] = display
    if xauthority is not None:
        subprocess_env["XAUTHORITY"] = xauthority

    original_ld_library_path = subprocess_env.get("LD_LIBRARY_PATH_ORIG")
    if original_ld_library_path is not None:
        if original_ld_library_path:
            subprocess_env["LD_LIBRARY_PATH"] = original_ld_library_path
        else:
            subprocess_env.pop("LD_LIBRARY_PATH", None)
        return subprocess_env

    bundle_dir = getattr(sys, "_MEIPASS", None)
    current_ld_library_path = subprocess_env.get("LD_LIBRARY_PATH")
    if bundle_dir and current_ld_library_path:
        path_entries = [
            path
            for path in current_ld_library_path.split(LD_LIBRARY_PATH_SEPARATOR)
            if path and not _is_bundle_library_path(path, bundle_dir)
        ]
        if path_entries:
            subprocess_env["LD_LIBRARY_PATH"] = LD_LIBRARY_PATH_SEPARATOR.join(path_entries)
        else:
            subprocess_env.pop("LD_LIBRARY_PATH", None)

    return subprocess_env


def configure_logging(
    base_dir: Optional[Path] = None, service_name: str = "computer_use"
) -> Path:
    """Configure stream and file logging once, returning the log file path."""
    log_file = resolve_log_file(base_dir=base_dir, service_name=service_name)
    log_file.parent.mkdir(parents=True, exist_ok=True)

    level_name = os.getenv("COMPUTER_USE_LOG_LEVEL", "INFO").upper()
    level = getattr(logging, level_name, logging.INFO)
    formatter = logging.Formatter(
        "%(asctime)s - %(name)s - %(levelname)s - %(message)s"
    )

    root_logger = logging.getLogger()
    root_logger.setLevel(level)

    if not any(getattr(handler, "_computer_use_stream", False) for handler in root_logger.handlers):
        stream_handler = logging.StreamHandler()
        stream_handler.setFormatter(formatter)
        stream_handler._computer_use_stream = True
        root_logger.addHandler(stream_handler)

    if not any(
        getattr(handler, "_computer_use_log_path", None) == str(log_file)
        for handler in root_logger.handlers
    ):
        file_handler = logging.FileHandler(log_file, encoding="utf-8")
        file_handler.setFormatter(formatter)
        file_handler._computer_use_log_path = str(log_file)
        root_logger.addHandler(file_handler)

    return log_file


def _get_console_window_handle() -> Optional[int]:
    """Return the current console window handle on Windows, if any."""
    if platform.system() != "Windows":
        return None

    kernel32 = ctypes.WinDLL("kernel32", use_last_error=True)
    kernel32.GetConsoleWindow.restype = ctypes.c_void_p
    window_handle = kernel32.GetConsoleWindow()
    return int(window_handle) if window_handle else None


def hide_console_window(logger: Optional[logging.Logger] = None) -> bool:
    """Hide the Windows console window when background mode is enabled."""
    if not should_hide_console():
        return False

    window_handle = _get_console_window_handle()
    if not window_handle:
        return False

    user32 = ctypes.WinDLL("user32", use_last_error=True)
    user32.ShowWindow.argtypes = [ctypes.c_void_p, ctypes.c_int]
    user32.ShowWindow.restype = ctypes.c_bool
    user32.ShowWindow(ctypes.c_void_p(window_handle), 0)

    if logger:
        logger.info("Hid the Computer Use console window for background mode")

    return True


def _get_windows_session_id() -> Optional[int]:
    """Return the current process session ID on Windows."""
    if platform.system() != "Windows":
        return None

    kernel32 = ctypes.WinDLL("kernel32", use_last_error=True)
    kernel32.ProcessIdToSessionId.argtypes = [
        ctypes.c_uint,
        ctypes.POINTER(ctypes.c_uint),
    ]
    kernel32.ProcessIdToSessionId.restype = ctypes.c_bool

    session_id = ctypes.c_uint(0)
    success = kernel32.ProcessIdToSessionId(os.getpid(), ctypes.byref(session_id))
    return int(session_id.value) if success else None


def get_runtime_context() -> dict:
    """Return diagnostics for the current runtime environment."""
    context = {
        "platform": platform.system(),
        "pid": os.getpid(),
        "cwd": str(Path.cwd()),
        "username": os.getenv("USERNAME") or os.getenv("USER") or "unknown",
        "hide_console_requested": should_hide_console(),
    }

    if platform.system() == "Windows":
        context["session_id"] = _get_windows_session_id()
        context["has_console_window"] = _get_console_window_handle() is not None
    else:
        context["display"] = os.getenv("DISPLAY")
        context["xauthority"] = os.getenv("XAUTHORITY")

    return context


def log_runtime_context(logger: logging.Logger) -> None:
    """Log a compact summary of the current runtime context."""
    logger.info("Computer Use runtime context: %s", get_runtime_context())
