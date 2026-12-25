"""Linux platform adapters."""

from .semantic import (
    LINUX_ATSPI_PROVIDER,
    AtspiActionDescriptor,
    AtspiChildren,
    AtspiTextValue,
    LinuxAtspiBackend,
    LinuxAtspiDeadlineExceeded,
    LinuxAtspiNativeError,
    LinuxAtspiSemanticWorker,
    PyGObjectAtspiBackend,
    linux_atspi_semantic_handler_factory,
)

__all__ = [
    "LINUX_ATSPI_PROVIDER",
    "AtspiActionDescriptor",
    "AtspiChildren",
    "AtspiTextValue",
    "LinuxAtspiBackend",
    "LinuxAtspiDeadlineExceeded",
    "LinuxAtspiNativeError",
    "LinuxAtspiSemanticWorker",
    "PyGObjectAtspiBackend",
    "linux_atspi_semantic_handler_factory",
]
