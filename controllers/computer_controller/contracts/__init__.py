"""Executable contract version 1 for the Computer Interaction service.

The package contains data-only models and protocols.  It intentionally does
not import FastAPI routers, PyAutoGUI, or platform-native libraries.
"""

from .base import CONTRACT_VERSION, UNSET, Omittable, StrictModel, UnsetType
from .actions import (
    Action,
    ActionTransactionRequest,
    ClipboardContent,
    UnsupportedRequirement,
    find_unsupported_requirements,
)
from .config import RuntimeConfig, get_runtime_config, load_runtime_config
from .envelopes import ErrorEnvelope, SuccessEnvelope, WarningObject
from .errors import (
    ERROR_HTTP_STATUS,
    ErrorCode,
    ErrorObject,
    build_error,
    error_http_status,
)
from .execution import (
    CoordinatorCompleted,
    CoordinatorExecutionResult,
    CoordinatorRejected,
    ReconcileResult,
    TransactionExecutionPlan,
)
from .outcomes import (
    ActionTransactionData,
    CleanupResult,
    CleanupStatus,
)
from .scalars import AuthContext, Lane, MouseButton
from .serialization import canonical_request_bytes, canonical_request_hash
from .scheduler import (
    PhysicalInputAcquire,
    PhysicalInputRelease,
    PhysicalInputToken,
)

__all__ = [
    "CONTRACT_VERSION",
    "UNSET",
    "Action",
    "ActionTransactionData",
    "ActionTransactionRequest",
    "AuthContext",
    "ClipboardContent",
    "CleanupResult",
    "CleanupStatus",
    "CoordinatorCompleted",
    "CoordinatorExecutionResult",
    "CoordinatorRejected",
    "ErrorCode",
    "ErrorEnvelope",
    "ErrorObject",
    "ERROR_HTTP_STATUS",
    "Lane",
    "MouseButton",
    "Omittable",
    "PhysicalInputAcquire",
    "PhysicalInputRelease",
    "PhysicalInputToken",
    "ReconcileResult",
    "RuntimeConfig",
    "StrictModel",
    "SuccessEnvelope",
    "TransactionExecutionPlan",
    "UnsupportedRequirement",
    "UnsetType",
    "WarningObject",
    "canonical_request_bytes",
    "canonical_request_hash",
    "find_unsupported_requirements",
    "build_error",
    "error_http_status",
    "get_runtime_config",
    "load_runtime_config",
]
