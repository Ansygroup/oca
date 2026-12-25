"""macOS platform adapters."""

from .semantic import (
    MACOS_AX_PROVIDER,
    MacAxAttribute,
    MacAxBackend,
    MacAxNativeError,
    MacAxSemanticWorker,
    PyObjCMacAxBackend,
    mac_ax_semantic_handler_factory,
)

__all__ = [
    "MACOS_AX_PROVIDER",
    "MacAxAttribute",
    "MacAxBackend",
    "MacAxNativeError",
    "MacAxSemanticWorker",
    "PyObjCMacAxBackend",
    "mac_ax_semantic_handler_factory",
]
