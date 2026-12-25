"""Windows native, visual, and semantic platform adapters."""

from .semantic import (
    WINDOWS_UIA_PROVIDER,
    ComtypesUiaBackend,
    WindowsUiaSemanticWorker,
    windows_uia_semantic_handler_factory,
)

__all__ = [
    "WINDOWS_UIA_PROVIDER",
    "ComtypesUiaBackend",
    "WindowsUiaSemanticWorker",
    "windows_uia_semantic_handler_factory",
]
