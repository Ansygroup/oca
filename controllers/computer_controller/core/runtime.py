"""Service-local runtime helpers for the independent executable."""

from __future__ import annotations

import ctypes
import logging
import os
import platform
from collections.abc import Callable
from dataclasses import dataclass
from pathlib import Path

from computer_controller.contracts.config import (
    RuntimeConfig,
    get_runtime_config,
    load_runtime_config,
)

DEFAULT_HOST = "0.0.0.0"
DEFAULT_PORT = RuntimeConfig.model_fields[
    "computer_interaction_port"
].default
TRUTHY_VALUES = {"1", "true", "yes", "on"}
FALSEY_VALUES = {"0", "false", "no", "off", ""}
_ERROR_ACCESS_DENIED = 5
_DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 = -4


class WindowsDpiAwarenessError(RuntimeError):
    """The process cannot satisfy the Windows desktop-coordinate contract."""


def configure_windows_dpi_awareness(
    *,
    required: bool = True,
    platform_name: str | None = None,
    user32: object | None = None,
    last_error: Callable[[], int] | None = None,
) -> bool:
    """Establish and verify per-monitor-v2 awareness before native geometry.

    Executable entrypoints use the strict default. Embedded application and
    provider-probe contexts may set ``required=False`` to report an unavailable
    native lane without making otherwise safe imports fail.
    """

    current_platform = platform_name or platform.system()
    if current_platform != "Windows":
        return False
    api = user32
    try:
        if api is None:
            api = ctypes.WinDLL("user32", use_last_error=True)
            api.SetProcessDpiAwarenessContext.argtypes = (ctypes.c_void_p,)
            api.SetProcessDpiAwarenessContext.restype = ctypes.c_int
            api.GetThreadDpiAwarenessContext.argtypes = ()
            api.GetThreadDpiAwarenessContext.restype = ctypes.c_void_p
            api.AreDpiAwarenessContextsEqual.argtypes = (
                ctypes.c_void_p,
                ctypes.c_void_p,
            )
            api.AreDpiAwarenessContextsEqual.restype = ctypes.c_int
        context = ctypes.c_void_p(_DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2)
        configured = bool(api.SetProcessDpiAwarenessContext(context))
        error = 0 if configured else int((last_error or ctypes.get_last_error)())
        if not configured and error != _ERROR_ACCESS_DENIED:
            if not required:
                return False
            raise WindowsDpiAwarenessError(
                "Windows per-monitor-v2 DPI awareness could not be established"
            )
        active = api.GetThreadDpiAwarenessContext()
        if not active or not api.AreDpiAwarenessContextsEqual(active, context):
            if not required:
                return False
            raise WindowsDpiAwarenessError(
                "Windows process is not per-monitor-v2 DPI aware"
            )
        return True
    except WindowsDpiAwarenessError:
        raise
    except (AttributeError, OSError, TypeError, ValueError) as exc:
        if not required:
            return False
        raise WindowsDpiAwarenessError(
            "Windows per-monitor-v2 DPI APIs are unavailable"
        ) from exc


def parse_env_flag(value: str | None, *, default: bool = False) -> bool:
    if value is None:
        return default
    normalized = value.strip().lower()
    if normalized in TRUTHY_VALUES:
        return True
    if normalized in FALSEY_VALUES:
        return False
    raise ValueError(f"invalid boolean environment value: {value!r}")


def parse_port(value: str | None) -> int:
    env = (
        {}
        if value is None
        else {"COMPUTER_INTERACTION_PORT": value}
    )
    return load_runtime_config(env).computer_interaction_port


@dataclass(frozen=True)
class ServerSettings:
    host: str
    port: int
    reload: bool


def server_settings(config: RuntimeConfig | None = None) -> ServerSettings:
    runtime = config or get_runtime_config()
    return ServerSettings(
        host=os.getenv("COMPUTER_INTERACTION_HOST", DEFAULT_HOST).strip()
        or DEFAULT_HOST,
        port=runtime.computer_interaction_port,
        reload=parse_env_flag(
            os.getenv("COMPUTER_INTERACTION_RELOAD"), default=False
        ),
    )


def configure_logging(base_dir: Path | None = None) -> Path:
    root = Path(base_dir or Path.cwd())
    log_file = root / "logs" / "computer_controller.log"
    log_file.parent.mkdir(parents=True, exist_ok=True)
    level_name = os.getenv("COMPUTER_INTERACTION_LOG_LEVEL", "INFO").upper()
    level = getattr(logging, level_name, logging.INFO)
    formatter = logging.Formatter(
        "%(asctime)s - %(name)s - %(levelname)s - %(message)s"
    )
    root_logger = logging.getLogger()
    root_logger.setLevel(level)
    if not any(
        getattr(handler, "_computer_interaction_stream", False)
        for handler in root_logger.handlers
    ):
        stream = logging.StreamHandler()
        stream.setFormatter(formatter)
        stream._computer_interaction_stream = True
        root_logger.addHandler(stream)
    if not any(
        getattr(handler, "_computer_interaction_log_path", None) == str(log_file)
        for handler in root_logger.handlers
    ):
        file_handler = logging.FileHandler(log_file, encoding="utf-8")
        file_handler.setFormatter(formatter)
        file_handler._computer_interaction_log_path = str(log_file)
        root_logger.addHandler(file_handler)
    return log_file


def should_hide_console() -> bool:
    return platform.system() == "Windows" and parse_env_flag(
        os.getenv("COMPUTER_INTERACTION_HIDE_CONSOLE"), default=False
    )


def hide_console_window() -> bool:
    if not should_hide_console():
        return False
    kernel32 = ctypes.WinDLL("kernel32", use_last_error=True)
    kernel32.GetConsoleWindow.restype = ctypes.c_void_p
    handle = kernel32.GetConsoleWindow()
    if not handle:
        return False
    user32 = ctypes.WinDLL("user32", use_last_error=True)
    user32.ShowWindow(ctypes.c_void_p(handle), 0)
    return True
