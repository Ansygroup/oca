"""Universal typed errors and their normative transport behavior."""

from __future__ import annotations

from collections.abc import Mapping
from copy import deepcopy
from enum import Enum
from typing import Annotated, Any, TypeAlias, Union

from pydantic import Field, GetJsonSchemaHandler, model_validator
from pydantic.json_schema import JsonSchemaValue

from .base import UNSET, Omittable, StrictModel, UnsetType
from .scalars import IntRect, Timestamp


Text64 = Annotated[str, Field(min_length=1, max_length=64)]
Text128 = Annotated[str, Field(min_length=1, max_length=128)]
Text256 = Annotated[str, Field(min_length=1, max_length=256)]
Text512 = Annotated[str, Field(min_length=1, max_length=512)]
Digest = Annotated[
    str,
    Field(min_length=8, max_length=64, pattern=r"^[a-f0-9]+$"),
]
PositiveMilliseconds = Annotated[int, Field(ge=0, le=120_000)]
PositiveCount = Annotated[int, Field(ge=0, le=1_000_000)]
Generation = Annotated[int, Field(ge=0)]
BoundedNames = Annotated[list[Text128], Field(min_length=1, max_length=128)]


class ErrorCode(str, Enum):
    INVALID_REQUEST = "invalid_request"
    INVALID_TARGET = "invalid_target"
    CONTINUATION_MISMATCH = "continuation_mismatch"
    MIXED_EXPECTATION_PLACEMENT = "mixed_expectation_placement"
    AUTHENTICATION_REQUIRED = "authentication_required"
    INVALID_BEARER = "invalid_bearer"
    SCOPE_REQUIRED = "scope_required"
    POLICY_REFUSED = "policy_refused"
    PROTECTED_TARGET = "protected_target"
    ROOT_NOT_FOUND = "root_not_found"
    STATE_NOT_FOUND = "state_not_found"
    BROWSER_TARGET_NOT_FOUND = "browser_target_not_found"
    RECORDING_NOT_FOUND = "recording_not_found"
    ARTIFACT_NOT_FOUND = "artifact_not_found"
    STATE_STALE = "state_stale"
    TARGET_AMBIGUOUS = "target_ambiguous"
    IDEMPOTENCY_CONFLICT = "idempotency_conflict"
    RESOURCE_CONFLICT = "resource_conflict"
    VISUAL_TARGET_STALE = "visual_target_stale"
    VISUAL_TARGET_OCCLUDED = "visual_target_occluded"
    VISUAL_GEOMETRY_CHANGED = "visual_geometry_changed"
    VISUAL_FOCUS_PRECONDITION_FAILED = "visual_focus_precondition_failed"
    TARGET_GONE = "target_gone"
    STATE_EXPIRED = "state_expired"
    NATIVE_LOOK_STALE = "native_look_stale"
    WRONG_SERVICE_INSTANCE = "wrong_service_instance"
    ROOT_GONE = "root_gone"
    BROWSER_TARGET_REPLACED = "browser_target_replaced"
    VALIDATION_ERROR = "validation_error"
    STATE_TOO_LARGE = "state_too_large"
    UNSUPPORTED_CAPABILITY = "unsupported_capability"
    RATE_LIMITED = "rate_limited"
    RESOURCE_QUEUE_FULL = "resource_queue_full"
    WORKER_BUSY = "worker_busy"
    RESOURCE_BUSY = "resource_busy"
    DESKTOP_UNAVAILABLE = "desktop_unavailable"
    WORKER_UNAVAILABLE = "worker_unavailable"
    CAPTURE_UNAVAILABLE = "capture_unavailable"
    BROWSER_ADAPTER_UNAVAILABLE = "browser_adapter_unavailable"
    RECORDING_UNAVAILABLE = "recording_unavailable"
    DEADLINE_EXCEEDED = "deadline_exceeded"
    WORKER_TIMEOUT = "worker_timeout"
    VERIFICATION_TIMEOUT = "verification_timeout"
    INTERNAL_ERROR = "internal_error"
    REQUEST_TOO_LARGE = "request_too_large"
    UNSUPPORTED_MEDIA_TYPE = "unsupported_media_type"
    WORKER_RESTARTED = "worker_restarted"


class EmptyErrorDetails(StrictModel):
    pass


class ReasonErrorDetails(StrictModel):
    reason: Text512


class InvalidTargetErrorDetails(StrictModel):
    target_kind: Text64
    reason: Text512


class ContinuationMismatchErrorDetails(StrictModel):
    changed_fields: BoundedNames


class ScopeRequiredErrorDetails(StrictModel):
    required_scope: Text128


class PolicyRefusedErrorDetails(StrictModel):
    policy_category: Text64


class ProtectedTargetErrorDetails(StrictModel):
    target_class: Text64


class RootErrorDetails(StrictModel):
    root_id: Text128


class StateErrorDetails(StrictModel):
    state_id: Text128


class BrowserTargetErrorDetails(StrictModel):
    browser_session_id: Text256
    browser_target_id: Text256


class RecordingErrorDetails(StrictModel):
    recording_id: Text128


class ArtifactErrorDetails(StrictModel):
    artifact_id: Text128


class StateStaleErrorDetails(StrictModel):
    resource_key: Text512
    state_epoch: Generation
    current_epoch: Generation


class TargetAmbiguousErrorDetails(StrictModel):
    candidate_count: PositiveCount
    reason: Text512


class IdempotencyConflictErrorDetails(StrictModel):
    route: Annotated[str, Field(min_length=1, max_length=256)]
    stored_request_hash: Digest
    new_request_hash: Digest


class ResourceClassesErrorDetails(StrictModel):
    resource_keys: Annotated[list[Text512], Field(min_length=1, max_length=128)]


class VisualOcclusionErrorDetails(StrictModel):
    root_id: Text128
    occluder_class: Text64


class VisualGeometryChangedErrorDetails(StrictModel):
    captured_bounds: IntRect
    current_bounds: IntRect


class VisualFocusErrorDetails(StrictModel):
    intended_root_id: Omittable[Text128] = Field(
        default_factory=lambda: UNSET
    )
    current_root_id: Omittable[Text128] = Field(
        default_factory=lambda: UNSET
    )

    @model_validator(mode="after")
    def authorized_root_ids_are_paired(self):
        intended_omitted = isinstance(self.intended_root_id, UnsetType)
        current_omitted = isinstance(self.current_root_id, UnsetType)
        if intended_omitted != current_omitted:
            raise ValueError(
                "authorized focus details require both root identifiers"
            )
        return self


class TargetGoneErrorDetails(StrictModel):
    root_id: Text128
    ref: Text128


class StateExpiredErrorDetails(StrictModel):
    state_id: Text128
    expired_at: Omittable[Timestamp] = Field(
        default_factory=lambda: UNSET
    )


class NativeLookStaleErrorDetails(StrictModel):
    owner_slot_id: Annotated[int, Field(ge=0, le=31)]
    expected_generation: Generation
    current_generation: Generation


class WrongServiceInstanceErrorDetails(StrictModel):
    expected_service_id: Text128
    current_service_id: Text128


class RootGoneErrorDetails(StrictModel):
    root_id: Text128
    root_generation: Annotated[int, Field(ge=1)]


class BrowserTargetReplacedErrorDetails(StrictModel):
    expected_generation: Generation
    current_generation: Generation


class ValidationErrorDetails(StrictModel):
    fields: BoundedNames


class StateTooLargeErrorDetails(StrictModel):
    estimated_bytes: Annotated[int, Field(ge=0, le=1_073_741_824)]
    configured_ceiling_bytes: Annotated[int, Field(ge=1, le=1_073_741_824)]


class CapabilityErrorDetails(StrictModel):
    capability: Text128
    provider: Text64


class RateLimitedErrorDetails(StrictModel):
    retry_after_ms: Annotated[int, Field(ge=0, le=3_600_000)]


class QueueFullErrorDetails(StrictModel):
    resource_classes: BoundedNames
    retry_after_ms: Annotated[int, Field(ge=0, le=3_600_000)]


class WorkerBusyErrorDetails(StrictModel):
    provider: Text64
    queue_category: Text64


class ResourceBusyErrorDetails(StrictModel):
    resource_classes: BoundedNames


class BackendErrorDetails(StrictModel):
    backend_category: Text64


class WorkerUnavailableErrorDetails(StrictModel):
    provider: Text64
    ready_count: Annotated[int, Field(ge=0, le=32)]
    configured_count: Annotated[int, Field(ge=0, le=32)]


class CategoryErrorDetails(StrictModel):
    category: Text64


class DeadlineErrorDetails(StrictModel):
    elapsed_ms: PositiveMilliseconds
    deadline_ms: PositiveMilliseconds


class WorkerTimeoutErrorDetails(StrictModel):
    slot_id: Annotated[int, Field(ge=0, le=31)]
    worker_generation: Generation
    native_call_started: bool


class VerificationTimeoutErrorDetails(StrictModel):
    effective_timeout_ms: PositiveMilliseconds


class InternalErrorDetails(StrictModel):
    category: Text64
    correlation_id: Text128


class RequestTooLargeErrorDetails(StrictModel):
    configured_maximum_bytes: Annotated[
        int, Field(ge=1, le=134_217_728)
    ]


class UnsupportedMediaTypeErrorDetails(StrictModel):
    received_media_type: Annotated[str, Field(min_length=1, max_length=128)]
    accepted_media_types: Annotated[
        list[Annotated[str, Field(min_length=1, max_length=128)]],
        Field(min_length=1, max_length=32),
    ]


class WorkerRestartedErrorDetails(StrictModel):
    slot_id: Annotated[int, Field(ge=0, le=31)]
    old_generation: Generation
    new_generation: Generation


ErrorDetails: TypeAlias = Union[
    EmptyErrorDetails,
    ReasonErrorDetails,
    InvalidTargetErrorDetails,
    ContinuationMismatchErrorDetails,
    ScopeRequiredErrorDetails,
    PolicyRefusedErrorDetails,
    ProtectedTargetErrorDetails,
    RootErrorDetails,
    StateErrorDetails,
    BrowserTargetErrorDetails,
    RecordingErrorDetails,
    ArtifactErrorDetails,
    StateStaleErrorDetails,
    TargetAmbiguousErrorDetails,
    IdempotencyConflictErrorDetails,
    ResourceClassesErrorDetails,
    VisualOcclusionErrorDetails,
    VisualGeometryChangedErrorDetails,
    VisualFocusErrorDetails,
    TargetGoneErrorDetails,
    StateExpiredErrorDetails,
    NativeLookStaleErrorDetails,
    WrongServiceInstanceErrorDetails,
    RootGoneErrorDetails,
    BrowserTargetReplacedErrorDetails,
    ValidationErrorDetails,
    StateTooLargeErrorDetails,
    CapabilityErrorDetails,
    RateLimitedErrorDetails,
    QueueFullErrorDetails,
    WorkerBusyErrorDetails,
    ResourceBusyErrorDetails,
    BackendErrorDetails,
    WorkerUnavailableErrorDetails,
    CategoryErrorDetails,
    DeadlineErrorDetails,
    WorkerTimeoutErrorDetails,
    VerificationTimeoutErrorDetails,
    InternalErrorDetails,
    RequestTooLargeErrorDetails,
    UnsupportedMediaTypeErrorDetails,
    WorkerRestartedErrorDetails,
]


ERROR_DETAIL_MODELS: dict[ErrorCode, type[StrictModel]] = {
    ErrorCode.INVALID_REQUEST: ReasonErrorDetails,
    ErrorCode.INVALID_TARGET: InvalidTargetErrorDetails,
    ErrorCode.CONTINUATION_MISMATCH: ContinuationMismatchErrorDetails,
    ErrorCode.MIXED_EXPECTATION_PLACEMENT: EmptyErrorDetails,
    ErrorCode.AUTHENTICATION_REQUIRED: EmptyErrorDetails,
    ErrorCode.INVALID_BEARER: EmptyErrorDetails,
    ErrorCode.SCOPE_REQUIRED: ScopeRequiredErrorDetails,
    ErrorCode.POLICY_REFUSED: PolicyRefusedErrorDetails,
    ErrorCode.PROTECTED_TARGET: ProtectedTargetErrorDetails,
    ErrorCode.ROOT_NOT_FOUND: RootErrorDetails,
    ErrorCode.STATE_NOT_FOUND: StateErrorDetails,
    ErrorCode.BROWSER_TARGET_NOT_FOUND: BrowserTargetErrorDetails,
    ErrorCode.RECORDING_NOT_FOUND: RecordingErrorDetails,
    ErrorCode.ARTIFACT_NOT_FOUND: ArtifactErrorDetails,
    ErrorCode.STATE_STALE: StateStaleErrorDetails,
    ErrorCode.TARGET_AMBIGUOUS: TargetAmbiguousErrorDetails,
    ErrorCode.IDEMPOTENCY_CONFLICT: IdempotencyConflictErrorDetails,
    ErrorCode.RESOURCE_CONFLICT: ResourceClassesErrorDetails,
    ErrorCode.VISUAL_TARGET_STALE: ReasonErrorDetails,
    ErrorCode.VISUAL_TARGET_OCCLUDED: VisualOcclusionErrorDetails,
    ErrorCode.VISUAL_GEOMETRY_CHANGED: VisualGeometryChangedErrorDetails,
    ErrorCode.VISUAL_FOCUS_PRECONDITION_FAILED: VisualFocusErrorDetails,
    ErrorCode.TARGET_GONE: TargetGoneErrorDetails,
    ErrorCode.STATE_EXPIRED: StateExpiredErrorDetails,
    ErrorCode.NATIVE_LOOK_STALE: NativeLookStaleErrorDetails,
    ErrorCode.WRONG_SERVICE_INSTANCE: WrongServiceInstanceErrorDetails,
    ErrorCode.ROOT_GONE: RootGoneErrorDetails,
    ErrorCode.BROWSER_TARGET_REPLACED: BrowserTargetReplacedErrorDetails,
    ErrorCode.VALIDATION_ERROR: ValidationErrorDetails,
    ErrorCode.STATE_TOO_LARGE: StateTooLargeErrorDetails,
    ErrorCode.UNSUPPORTED_CAPABILITY: CapabilityErrorDetails,
    ErrorCode.RATE_LIMITED: RateLimitedErrorDetails,
    ErrorCode.RESOURCE_QUEUE_FULL: QueueFullErrorDetails,
    ErrorCode.WORKER_BUSY: WorkerBusyErrorDetails,
    ErrorCode.RESOURCE_BUSY: ResourceBusyErrorDetails,
    ErrorCode.DESKTOP_UNAVAILABLE: BackendErrorDetails,
    ErrorCode.WORKER_UNAVAILABLE: WorkerUnavailableErrorDetails,
    ErrorCode.CAPTURE_UNAVAILABLE: BackendErrorDetails,
    ErrorCode.BROWSER_ADAPTER_UNAVAILABLE: CategoryErrorDetails,
    ErrorCode.RECORDING_UNAVAILABLE: CategoryErrorDetails,
    ErrorCode.DEADLINE_EXCEEDED: DeadlineErrorDetails,
    ErrorCode.WORKER_TIMEOUT: WorkerTimeoutErrorDetails,
    ErrorCode.VERIFICATION_TIMEOUT: VerificationTimeoutErrorDetails,
    ErrorCode.INTERNAL_ERROR: InternalErrorDetails,
    ErrorCode.REQUEST_TOO_LARGE: RequestTooLargeErrorDetails,
    ErrorCode.UNSUPPORTED_MEDIA_TYPE: UnsupportedMediaTypeErrorDetails,
    ErrorCode.WORKER_RESTARTED: WorkerRestartedErrorDetails,
}


ERROR_HTTP_STATUS: dict[ErrorCode, int] = {
    ErrorCode.INVALID_REQUEST: 400,
    ErrorCode.INVALID_TARGET: 400,
    ErrorCode.CONTINUATION_MISMATCH: 400,
    ErrorCode.MIXED_EXPECTATION_PLACEMENT: 400,
    ErrorCode.AUTHENTICATION_REQUIRED: 401,
    ErrorCode.INVALID_BEARER: 401,
    ErrorCode.SCOPE_REQUIRED: 403,
    ErrorCode.POLICY_REFUSED: 403,
    ErrorCode.PROTECTED_TARGET: 403,
    ErrorCode.ROOT_NOT_FOUND: 404,
    ErrorCode.STATE_NOT_FOUND: 404,
    ErrorCode.BROWSER_TARGET_NOT_FOUND: 404,
    ErrorCode.RECORDING_NOT_FOUND: 404,
    ErrorCode.ARTIFACT_NOT_FOUND: 404,
    ErrorCode.STATE_STALE: 409,
    ErrorCode.TARGET_AMBIGUOUS: 409,
    ErrorCode.IDEMPOTENCY_CONFLICT: 409,
    ErrorCode.RESOURCE_CONFLICT: 409,
    ErrorCode.VISUAL_TARGET_STALE: 409,
    ErrorCode.VISUAL_TARGET_OCCLUDED: 409,
    ErrorCode.VISUAL_GEOMETRY_CHANGED: 409,
    ErrorCode.VISUAL_FOCUS_PRECONDITION_FAILED: 409,
    ErrorCode.TARGET_GONE: 410,
    ErrorCode.STATE_EXPIRED: 410,
    ErrorCode.NATIVE_LOOK_STALE: 410,
    ErrorCode.WRONG_SERVICE_INSTANCE: 410,
    ErrorCode.ROOT_GONE: 410,
    ErrorCode.BROWSER_TARGET_REPLACED: 410,
    ErrorCode.VALIDATION_ERROR: 422,
    ErrorCode.STATE_TOO_LARGE: 422,
    ErrorCode.UNSUPPORTED_CAPABILITY: 422,
    ErrorCode.RATE_LIMITED: 429,
    ErrorCode.RESOURCE_QUEUE_FULL: 429,
    ErrorCode.WORKER_BUSY: 429,
    ErrorCode.RESOURCE_BUSY: 429,
    ErrorCode.INTERNAL_ERROR: 500,
    ErrorCode.DESKTOP_UNAVAILABLE: 503,
    ErrorCode.WORKER_UNAVAILABLE: 503,
    ErrorCode.CAPTURE_UNAVAILABLE: 503,
    ErrorCode.BROWSER_ADAPTER_UNAVAILABLE: 503,
    ErrorCode.RECORDING_UNAVAILABLE: 503,
    ErrorCode.WORKER_RESTARTED: 503,
    ErrorCode.DEADLINE_EXCEEDED: 504,
    ErrorCode.WORKER_TIMEOUT: 504,
    ErrorCode.VERIFICATION_TIMEOUT: 504,
    ErrorCode.REQUEST_TOO_LARGE: 413,
    ErrorCode.UNSUPPORTED_MEDIA_TYPE: 415,
}

CONDITIONAL_RETRYABILITY = {
    ErrorCode.ROOT_NOT_FOUND,
    ErrorCode.BROWSER_TARGET_NOT_FOUND,
    ErrorCode.RESOURCE_CONFLICT,
    ErrorCode.ROOT_GONE,
    ErrorCode.RECORDING_UNAVAILABLE,
    ErrorCode.DEADLINE_EXCEEDED,
    ErrorCode.WORKER_TIMEOUT,
    ErrorCode.INTERNAL_ERROR,
    ErrorCode.WORKER_RESTARTED,
}
RETRYABLE_ERROR_CODES = {
    ErrorCode.RATE_LIMITED,
    ErrorCode.RESOURCE_QUEUE_FULL,
    ErrorCode.WORKER_BUSY,
    ErrorCode.RESOURCE_BUSY,
    ErrorCode.DESKTOP_UNAVAILABLE,
    ErrorCode.WORKER_UNAVAILABLE,
    ErrorCode.CAPTURE_UNAVAILABLE,
    ErrorCode.BROWSER_ADAPTER_UNAVAILABLE,
}


class ErrorObject(StrictModel):
    code: ErrorCode
    message: Annotated[str, Field(min_length=1, max_length=2_048)]
    retryable: bool
    details: ErrorDetails

    @classmethod
    def __get_pydantic_json_schema__(
        cls,
        core_schema: Any,
        handler: GetJsonSchemaHandler,
    ) -> JsonSchemaValue:
        """Publish the same code/detail/retryability matrix as runtime."""

        base_schema = handler(core_schema)
        properties = base_schema["properties"]
        branches: list[JsonSchemaValue] = []
        for code, details_model in ERROR_DETAIL_MODELS.items():
            if code in CONDITIONAL_RETRYABILITY:
                retryable_schema: JsonSchemaValue = {
                    "title": "Retryable",
                    "type": "boolean",
                }
            else:
                required_retryability = code in RETRYABLE_ERROR_CODES
                retryable_schema = {
                    "const": required_retryability,
                    "title": "Retryable",
                    "type": "boolean",
                }
            branches.append(
                {
                    "additionalProperties": False,
                    "properties": {
                        "code": {
                            "const": code.value,
                            "title": "Code",
                            "type": "string",
                        },
                        "message": deepcopy(properties["message"]),
                        "retryable": retryable_schema,
                        "details": handler(
                            details_model.__pydantic_core_schema__
                        ),
                    },
                    "required": [
                        "code",
                        "message",
                        "retryable",
                        "details",
                    ],
                    "type": "object",
                }
            )
        return {"oneOf": branches, "title": "ErrorObject"}

    @model_validator(mode="before")
    @classmethod
    def validate_details_for_code(cls, value):
        if not isinstance(value, Mapping):
            return value
        try:
            code = ErrorCode(value.get("code"))
        except (TypeError, ValueError):
            return value
        details_model = ERROR_DETAIL_MODELS[code]
        validated_details = details_model.model_validate(value.get("details"))
        normalized = dict(value)
        normalized["code"] = code
        normalized["details"] = validated_details
        return normalized

    @model_validator(mode="after")
    def retryability_matches_catalog(self):
        if self.code in CONDITIONAL_RETRYABILITY:
            return self
        required = self.code in RETRYABLE_ERROR_CODES
        if self.retryable != required:
            raise ValueError(
                f"retryable must be {required!r} for {self.code.value}"
            )
        return self


def build_error(
    *,
    code: ErrorCode,
    message: str,
    details: Mapping[str, object],
    retryable: bool | None = None,
) -> ErrorObject:
    """Construct one error using the normative retryability contract."""

    if code in CONDITIONAL_RETRYABILITY:
        if retryable is None:
            raise ValueError(
                f"conditional error {code.value} requires retryable"
            )
        effective_retryable = retryable
    else:
        required = code in RETRYABLE_ERROR_CODES
        if retryable is not None and retryable != required:
            raise ValueError(
                f"retryable must be {required!r} for {code.value}"
            )
        effective_retryable = required
    return ErrorObject(
        code=code,
        message=message,
        retryable=effective_retryable,
        details=dict(details),
    )


def error_http_status(code: ErrorCode) -> int:
    return ERROR_HTTP_STATUS[code]
