"""
Runtime helpers for desktop-session execution and background mode.
"""

from __future__ import annotations

import ctypes
import logging
import os
import platform
from pathlib import Path
from typing import Mapping, Optional


TRUTHY_VALUES = {"1", "true", "yes", "on"}
FALSEY_VALUES = {"0", "false", "no", "off", ""}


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
        effective_env.get("BROWSER_USE_HIDE_CONSOLE"), default=False
    )


def resolve_log_file(
    base_dir: Optional[Path] = None, service_name: str = "browser_controller"
) -> Path:
    """Resolve the service log file in the current working directory."""
    effective_base_dir = Path(base_dir or Path.cwd())
    return effective_base_dir / "logs" / f"{service_name}.log"


def configure_logging(
    base_dir: Optional[Path] = None, service_name: str = "browser_controller"
) -> Path:
    """Configure stream and file logging once, returning the log file path."""
    log_file = resolve_log_file(base_dir=base_dir, service_name=service_name)
    log_file.parent.mkdir(parents=True, exist_ok=True)

    level_name = os.getenv("BROWSER_USE_LOG_LEVEL", "INFO").upper()
    level = getattr(logging, level_name, logging.INFO)
    formatter = logging.Formatter(
        "%(asctime)s - %(name)s - %(levelname)s - %(message)s"
    )

    root_logger = logging.getLogger()
    root_logger.setLevel(level)

    if not any(
        getattr(handler, "_browser_use_stream", False)
        for handler in root_logger.handlers
    ):
        stream_handler = logging.StreamHandler()
        stream_handler.setFormatter(formatter)
        stream_handler._browser_use_stream = True
        root_logger.addHandler(stream_handler)

    if not any(
        getattr(handler, "_browser_use_log_path", None) == str(log_file)
        for handler in root_logger.handlers
    ):
        file_handler = logging.FileHandler(log_file, encoding="utf-8")
        file_handler.setFormatter(formatter)
        file_handler._browser_use_log_path = str(log_file)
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
        logger.info("Hid the Browser Use console window for background mode")

    return True


def get_runtime_context() -> dict:
    """Return diagnostics for the current runtime environment."""
    context = {
        "platform": platform.system(),
        "pid": os.getpid(),
        "cwd": str(Path.cwd()),
        "username": os.getenv("USERNAME") or os.getenv("USER") or "unknown",
        "hide_console_requested": should_hide_console(),
        "browser_executable_path": os.getenv("BROWSER_EXECUTABLE_PATH"),
        "browser_user_data_dir": os.getenv("BROWSER_USER_DATA_DIR"),
        "browser_cdp_url": os.getenv("BROWSER_CDP_URL"),
        "noca_browser_root": os.getenv("NOCA_BROWSER_ROOT"),
    }

    if platform.system() == "Windows":
        context["has_console_window"] = _get_console_window_handle() is not None

    return context


def log_runtime_context(logger: logging.Logger) -> None:
    """Log a compact summary of the current runtime context."""
    logger.info("Browser Use runtime context: %s", get_runtime_context())
