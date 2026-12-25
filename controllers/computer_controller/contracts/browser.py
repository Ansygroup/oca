"""Computer Interaction to Browser Use typed adapter contracts."""

from __future__ import annotations

import json
from enum import Enum
from typing import Annotated, Literal, Union

from pydantic import Field, field_validator, model_validator

from .actions import (
    ClickAction,
    CollapseAction,
    ExpandAction,
    FocusAction,
    InvokeAction,
    PressAction,
    ScrollAction,
    SelectAction,
    SetTextAction,
    SetValueAction,
    TypeTextAction,
)
from .adapters import AdapterCaptureResult
from .base import CONTRACT_VERSION, UNSET, Omittable, StrictModel, UnsetType
from .outcomes import EvidenceItem
from .scalars import (
    BrowserSessionId,
    BrowserTargetId,
    IdempotencyKey,
    JsonSafeObject,
    Rect,
    RequestId,
    TransactionId,
)
from .states import (
    BoundedText4096,
    SemanticField,
    SemanticRole,
)
from .verification import BrowserVerificationCondition
from .workers import AxSemanticTreeResult


class BrowserTargetBinding(StrictModel):
    browser_session_id: BrowserSessionId
    target_id: BrowserTargetId
    target_generation: Annotated[int, Field(ge=1)]
    principal_hash: Annotated[str, Field(min_length=16, max_length=128)]


class BrowserAdapterOperation(str, Enum):
    DESCRIBE_TARGET = "describe_target"
    OBSERVE_SEMANTIC = "observe_semantic"
    CAPTURE_VISUAL = "capture_visual"
    DISPATCH_DOM_ACTION = "dispatch_dom_action"
    EVALUATE_JAVASCRIPT = "evaluate_javascript"
    VERIFY_CONDITION = "verify_condition"


class BrowserDescribePayload(StrictModel):
    include_url: bool


class BrowserObserveSemanticPayload(StrictModel):
    max_nodes: Annotated[int, Field(ge=1, le=5_000)]
    max_depth: Annotated[int, Field(ge=1, le=100)]
    query: Omittable[Annotated[str, Field(min_length=1, max_length=1_024)]] = Field(default_factory=lambda: UNSET)
    roles: Annotated[list[SemanticRole], Field(max_length=128)]


class BrowserCaptureVisualPayload(StrictModel):
    media_type: Literal["image/png", "image/jpeg"]


BrowserDomAction = Union[
    ClickAction,
    TypeTextAction,
    PressAction,
    FocusAction,
    SetValueAction,
    SetTextAction,
    SelectAction,
    ExpandAction,
    CollapseAction,
    InvokeAction,
    ScrollAction,
]


class BrowserDomActionPayload(StrictModel):
    transaction_id: TransactionId
    action_index: Annotated[int, Field(ge=0, le=19)]
    provider_node_identity: Annotated[str, Field(min_length=1, max_length=512)]
    action: BrowserDomAction


class BrowserJavascriptPayload(StrictModel):
    transaction_id: TransactionId
    action_index: Annotated[int, Field(ge=0, le=19)]
    script: str
    await_promise: bool
    result_limit_bytes: Annotated[int, Field(ge=1_024, le=1_048_576)]
    timeout_ms: Annotated[int, Field(ge=100, le=120_000)]

    @field_validator("script")
    @classmethod
    def script_limit(cls, value: str) -> str:
        if not 1 <= len(value.encode("utf-8")) <= 262_144:
            raise ValueError("script UTF-8 size must be 1..262144 bytes")
        return value


class BrowserVerifyPayload(StrictModel):
    condition: BrowserVerificationCondition


BrowserOperationPayload = Union[
    BrowserDescribePayload,
    BrowserObserveSemanticPayload,
    BrowserCaptureVisualPayload,
    BrowserDomActionPayload,
    BrowserJavascriptPayload,
    BrowserVerifyPayload,
]


_PAYLOAD_TYPES: dict[BrowserAdapterOperation, type[StrictModel]] = {
    BrowserAdapterOperation.DESCRIBE_TARGET: BrowserDescribePayload,
    BrowserAdapterOperation.OBSERVE_SEMANTIC: BrowserObserveSemanticPayload,
    BrowserAdapterOperation.CAPTURE_VISUAL: BrowserCaptureVisualPayload,
    BrowserAdapterOperation.DISPATCH_DOM_ACTION: BrowserDomActionPayload,
    BrowserAdapterOperation.EVALUATE_JAVASCRIPT: BrowserJavascriptPayload,
    BrowserAdapterOperation.VERIFY_CONDITION: BrowserVerifyPayload,
}


class BrowserAdapterRequest(StrictModel):
    contract_version: Literal[1]
    request_id: RequestId
    operation: BrowserAdapterOperation
    binding: BrowserTargetBinding
    absolute_deadline_monotonic_ns: Annotated[int, Field(ge=1)]
    idempotency_key: Omittable[IdempotencyKey] = Field(default_factory=lambda: UNSET)
    payload: BrowserOperationPayload
    delegated_scopes: Annotated[
        list[Annotated[str, Field(min_length=1, max_length=128)]],
        Field(min_length=1, max_length=32, json_schema_extra={"set_like": True}),
    ]

    @model_validator(mode="after")
    def payload_matches_operation(self):
        if not isinstance(self.payload, _PAYLOAD_TYPES[self.operation]):
            raise ValueError("browser payload is incompatible with operation")
        return self


class BrowserAdapterErrorCode(str, Enum):
    SESSION_NOT_FOUND = "session_not_found"
    TARGET_NOT_FOUND = "target_not_found"
    TARGET_REPLACED = "target_replaced"
    AUTHORIZATION_DENIED = "authorization_denied"
    OPERATION_UNSUPPORTED = "operation_unsupported"
    DEADLINE_EXCEEDED = "deadline_exceeded"
    PROTOCOL_ERROR = "protocol_error"
    RESULT_TOO_LARGE = "result_too_large"
    UNKNOWN_OUTCOME = "unknown_outcome"


class BrowserAdapterError(StrictModel):
    code: BrowserAdapterErrorCode
    message: Annotated[str, Field(min_length=1, max_length=1_024)]
    retryable: bool
    safe_details: JsonSafeObject


class BrowserTargetDescription(StrictModel):
    binding: BrowserTargetBinding
    title: Omittable[BoundedText4096] = Field(default_factory=lambda: UNSET)
    url: Omittable[SemanticField[Annotated[str, Field(max_length=8_192)]]] = Field(default_factory=lambda: UNSET)
    bounds: Omittable[Rect] = Field(default_factory=lambda: UNSET)
    active: bool
    capabilities: Annotated[
        list[Annotated[str, Field(min_length=1, max_length=128)]],
        Field(max_length=256, json_schema_extra={"set_like": True}),
    ]


class BrowserSemanticResult(StrictModel):
    tree: AxSemanticTreeResult


class BrowserVisualResult(StrictModel):
    capture: AdapterCaptureResult


class BrowserDispatchResult(StrictModel):
    path_name: Annotated[str, Field(min_length=1, max_length=128)]
    provider_accepted: bool | None
    page_evidence: Annotated[list[EvidenceItem], Field(max_length=100)]


class BrowserSerializedType(str, Enum):
    NULL = "null"
    BOOLEAN = "boolean"
    NUMBER = "number"
    STRING = "string"
    ARRAY = "array"
    OBJECT = "object"
    UNDEFINED = "undefined"
    UNSUPPORTED = "unsupported"


_JSON_SERIALIZED_TYPES = {
    type(None): BrowserSerializedType.NULL,
    bool: BrowserSerializedType.BOOLEAN,
    int: BrowserSerializedType.NUMBER,
    float: BrowserSerializedType.NUMBER,
    str: BrowserSerializedType.STRING,
    list: BrowserSerializedType.ARRAY,
    dict: BrowserSerializedType.OBJECT,
}


class BrowserJavascriptResult(StrictModel):
    serialized_type: BrowserSerializedType
    value_json_utf8: Omittable[str] = Field(default_factory=lambda: UNSET)
    encoded_bytes: Annotated[int, Field(ge=0, le=1_048_576)]
    truncated: Literal[False]
    redacted_in_telemetry: Literal[True]

    @model_validator(mode="after")
    def validate_json_result(self):
        omitted_type = self.serialized_type in {
            BrowserSerializedType.UNDEFINED,
            BrowserSerializedType.UNSUPPORTED,
        }
        omitted = isinstance(self.value_json_utf8, UnsetType)
        if omitted != omitted_type:
            raise ValueError("value_json_utf8 presence must match serialized type")
        if omitted:
            if self.encoded_bytes != 0:
                raise ValueError("omitted JavaScript values have zero encoded bytes")
            return self
        encoded = self.value_json_utf8.encode("utf-8")
        if not encoded or len(encoded) != self.encoded_bytes:
            raise ValueError("encoded_bytes must match the complete JSON value")
        if len(encoded) > 1_048_576:
            raise ValueError("JavaScript result is too large")
        try:
            parsed = json.loads(self.value_json_utf8)
        except json.JSONDecodeError as exc:
            raise ValueError("value_json_utf8 must contain one complete JSON value") from exc
        if _JSON_SERIALIZED_TYPES[type(parsed)] != self.serialized_type:
            raise ValueError("serialized_type must match value_json_utf8")
        return self


class BrowserVerifyResult(StrictModel):
    satisfied: bool
    evidence: Annotated[list[EvidenceItem], Field(max_length=100)]


BrowserOperationResult = Union[
    BrowserTargetDescription,
    BrowserSemanticResult,
    BrowserVisualResult,
    BrowserDispatchResult,
    BrowserJavascriptResult,
    BrowserVerifyResult,
]


_RESULT_TYPES: dict[BrowserAdapterOperation, type[StrictModel]] = {
    BrowserAdapterOperation.DESCRIBE_TARGET: BrowserTargetDescription,
    BrowserAdapterOperation.OBSERVE_SEMANTIC: BrowserSemanticResult,
    BrowserAdapterOperation.CAPTURE_VISUAL: BrowserVisualResult,
    BrowserAdapterOperation.DISPATCH_DOM_ACTION: BrowserDispatchResult,
    BrowserAdapterOperation.EVALUATE_JAVASCRIPT: BrowserJavascriptResult,
    BrowserAdapterOperation.VERIFY_CONDITION: BrowserVerifyResult,
}


class BrowserAdapterResponse(StrictModel):
    contract_version: Literal[1]
    request_id: RequestId
    operation: BrowserAdapterOperation
    ok: bool
    target_generation: Annotated[int, Field(ge=1)]
    protocol_call_started: bool
    protocol_call_returned: bool
    protocol_accepted: bool | None
    data: Omittable[BrowserOperationResult] = Field(default_factory=lambda: UNSET)
    error: Omittable[BrowserAdapterError] = Field(default_factory=lambda: UNSET)

    @model_validator(mode="after")
    def validate_response(self):
        data = not isinstance(self.data, UnsetType)
        error = not isinstance(self.error, UnsetType)
        if self.ok:
            if not data or error or not isinstance(self.data, _RESULT_TYPES[self.operation]):
                raise ValueError("successful browser response requires matching data only")
        elif data or not error:
            raise ValueError("failed browser response requires error only")
        return self
