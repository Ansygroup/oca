"""Typed accessibility-worker IPC envelopes, payloads, and results."""

from __future__ import annotations

from enum import Enum
from typing import Annotated, Literal, Union

from pydantic import Field, model_validator

from .actions import (
    Action,
    ClickAction,
    CollapseAction,
    DecrementAction,
    ExpandAction,
    FocusAction,
    IncrementAction,
    InvokeAction,
    PressAction,
    ScrollAction,
    SelectAction,
    SetTextAction,
    SetValueAction,
    action_lanes,
)
from .base import CONTRACT_VERSION, UNSET, Omittable, StrictModel, UnsetType
from .outcomes import CleanupStatus
from .roots import NativeRootDescriptor
from .scalars import (
    JsonSafeObject,
    Lane,
    LookId,
    Rect,
    RequestId,
    TransactionId,
)
from .states import (
    InspectField,
    ProtectedFieldState,
    SemanticActionName,
    SemanticFieldBoundedText4096,
    SemanticFieldBoundedText65536,
    SemanticFieldJsonSafeScalar,
    SemanticRole,
    SemanticStateName,
    SemanticView,
    TruncationReason,
)
from .stores import NativeLookOwner


class AxCommand(str, Enum):
    PROBE = "probe"
    ENUMERATE_ROOTS = "enumerate_roots"
    OBSERVE_SEMANTIC = "observe_semantic"
    EXPAND_LIVE = "expand_live"
    INSPECT_LIVE = "inspect_live"
    READ_TEXT_LIVE = "read_text_live"
    RESOLVE_TARGET = "resolve_target"
    DISPATCH_SEMANTIC = "dispatch_semantic"
    RELEASE_LOOK = "release_look"
    SHUTDOWN = "shutdown"


class AxWorkerErrorCode(str, Enum):
    INVALID_PAYLOAD = "invalid_payload"
    GENERATION_MISMATCH = "generation_mismatch"
    PROVIDER_UNAVAILABLE = "provider_unavailable"
    ROOT_NOT_FOUND = "root_not_found"
    LOOK_NOT_FOUND = "look_not_found"
    ELEMENT_NOT_FOUND = "element_not_found"
    TARGET_AMBIGUOUS = "target_ambiguous"
    OPERATION_UNSUPPORTED = "operation_unsupported"
    PROTECTED_VALUE = "protected_value"
    DEADLINE_EXCEEDED = "deadline_exceeded"
    NATIVE_ERROR = "native_error"
    CANCELLED = "cancelled"


class AxWorkerError(StrictModel):
    code: AxWorkerErrorCode
    category: Annotated[str, Field(min_length=1, max_length=128)]
    message: Annotated[str, Field(min_length=1, max_length=1_024)]
    retryable: bool
    safe_details: JsonSafeObject


class NativeRootLocator(StrictModel):
    provider: Annotated[str, Field(min_length=1, max_length=64)]
    provider_generation: Annotated[int, Field(ge=1)]
    provider_identity: Annotated[str, Field(min_length=1, max_length=512)]
    native_surface_identity: Annotated[str, Field(min_length=1, max_length=512)]
    pid: Omittable[Annotated[int, Field(ge=1)]] = Field(default_factory=lambda: UNSET)
    process_generation: Omittable[Annotated[int, Field(ge=1)]] = Field(default_factory=lambda: UNSET)

    @model_validator(mode="after")
    def process_identity_is_complete(self):
        if isinstance(self.pid, UnsetType) != isinstance(
            self.process_generation, UnsetType
        ):
            raise ValueError("pid and process_generation must be supplied together")
        return self


class NativeElementLocator(StrictModel):
    look_id: LookId
    native_element_token: Annotated[str, Field(min_length=1, max_length=256)]
    provider_node_identity: Annotated[str, Field(min_length=1, max_length=512)]


class AxProbePayload(StrictModel):
    provider: Omittable[Annotated[str, Field(min_length=1, max_length=64)]] = Field(default_factory=lambda: UNSET)


class AxEnumerateRootsPayload(StrictModel):
    provider: Annotated[str, Field(min_length=1, max_length=64)]
    include_transient: bool
    pid: Omittable[Annotated[int, Field(ge=1)]] = Field(default_factory=lambda: UNSET)


class AxObserveSemanticPayload(StrictModel):
    root: NativeRootLocator
    view: SemanticView
    query: Omittable[Annotated[str, Field(min_length=1, max_length=1_024)]] = Field(default_factory=lambda: UNSET)
    roles: Annotated[list[SemanticRole], Field(max_length=128)]
    states: Annotated[list[SemanticStateName], Field(max_length=128)]
    retain_look: bool
    max_nodes: Annotated[int, Field(ge=1, le=5_000)]
    max_depth: Annotated[int, Field(ge=1, le=100)]
    name_limit: Annotated[int, Field(ge=0, le=4_096)]
    description_limit: Annotated[int, Field(ge=0, le=65_536)]
    value_limit: Annotated[int, Field(ge=0, le=65_536)]
    context_name_limit: Annotated[int, Field(ge=0, le=4_096)]


class AxExpandLivePayload(StrictModel):
    owner: NativeLookOwner
    element: NativeElementLocator
    depth: Annotated[int, Field(ge=1, le=100)]
    max_nodes: Annotated[int, Field(ge=1, le=200)]


class AxInspectLivePayload(StrictModel):
    owner: NativeLookOwner
    element: NativeElementLocator
    fields: Annotated[list[InspectField], Field(min_length=1, max_length=32)]


class AxReadTextLivePayload(StrictModel):
    owner: NativeLookOwner
    element: NativeElementLocator
    offset: Annotated[int, Field(ge=0)]
    length: Annotated[int, Field(ge=1, le=65_536)]


class AxResolveTargetPayload(StrictModel):
    owner: NativeLookOwner
    element: NativeElementLocator
    required_action: SemanticActionName
    allow_safe_reresolution: bool


SemanticDispatchAction = Union[
    PressAction,
    FocusAction,
    SetValueAction,
    SetTextAction,
    IncrementAction,
    DecrementAction,
    SelectAction,
    ExpandAction,
    CollapseAction,
    InvokeAction,
    ScrollAction,
    ClickAction,
]


class AxDispatchSemanticPayload(StrictModel):
    transaction_id: TransactionId
    action_index: Annotated[int, Field(ge=0, le=19)]
    owner: NativeLookOwner
    element: NativeElementLocator
    action: SemanticDispatchAction

    @model_validator(mode="after")
    def semantic_action_only(self):
        if Lane.SEMANTIC not in action_lanes(self.action):
            raise ValueError("AX dispatch requires a semantic-compatible action")
        return self


class AxReleaseLookPayload(StrictModel):
    owner: NativeLookOwner


class AxShutdownReason(str, Enum):
    SERVICE_SHUTDOWN = "service_shutdown"
    RESTART = "restart"
    CONFIGURATION_ERROR = "configuration_error"


class AxShutdownPayload(StrictModel):
    reason: AxShutdownReason


AxCommandPayload = Union[
    AxProbePayload,
    AxEnumerateRootsPayload,
    AxObserveSemanticPayload,
    AxExpandLivePayload,
    AxInspectLivePayload,
    AxReadTextLivePayload,
    AxResolveTargetPayload,
    AxDispatchSemanticPayload,
    AxReleaseLookPayload,
    AxShutdownPayload,
]


class AxProbeResult(StrictModel):
    provider: Annotated[str, Field(min_length=1, max_length=64)]
    ready: bool
    capabilities: Annotated[list[Annotated[str, Field(min_length=1, max_length=128)]], Field(max_length=256)]


class AxEnumerateRootsResult(StrictModel):
    provider_generation: Annotated[int, Field(ge=1)]
    roots: Annotated[list[NativeRootDescriptor], Field(max_length=10_000)]


class AxNormalizedNode(StrictModel):
    provider_node_identity: Annotated[str, Field(min_length=1, max_length=512)]
    native_element_token: Omittable[Annotated[str, Field(min_length=1, max_length=256)]] = Field(default_factory=lambda: UNSET)
    parent_index: Omittable[Annotated[int, Field(ge=0, le=4_999)]] = Field(default_factory=lambda: UNSET)
    role: SemanticRole
    name: SemanticFieldBoundedText4096
    description: SemanticFieldBoundedText65536
    value: SemanticFieldJsonSafeScalar
    text: SemanticFieldBoundedText65536
    states: Annotated[list[SemanticStateName], Field(max_length=256)]
    actions: Annotated[list[SemanticActionName], Field(max_length=64)]
    bounds: Omittable[Rect] = Field(default_factory=lambda: UNSET)
    child_indices: Annotated[list[Annotated[int, Field(ge=0, le=4_999)]], Field(max_length=5_000)]
    protected: bool


class AxSemanticTreeResult(StrictModel):
    nodes: Annotated[list[AxNormalizedNode], Field(max_length=5_000)]
    root_indices: Annotated[list[Annotated[int, Field(ge=0, le=4_999)]], Field(max_length=5_000)]
    truncated: bool
    truncation_reason: Omittable[TruncationReason] = Field(default_factory=lambda: UNSET)
    frontier_indices: Annotated[list[Annotated[int, Field(ge=0, le=4_999)]], Field(max_length=200)]
    look_id: Omittable[LookId] = Field(default_factory=lambda: UNSET)


class AxInspectResult(StrictModel):
    node: AxNormalizedNode
    field_status: dict[str, ProtectedFieldState]


class AxReadTextResult(StrictModel):
    text: SemanticFieldBoundedText65536
    offset: Annotated[int, Field(ge=0)]
    next_offset: Annotated[int, Field(ge=0)]
    complete: bool


class AxResolveTargetResult(StrictModel):
    resolved: bool
    element: NativeElementLocator
    advertised_actions: Annotated[list[SemanticActionName], Field(max_length=64)]
    reresolved: bool


class AxDispatchResult(StrictModel):
    path_name: Annotated[str, Field(min_length=1, max_length=128)]
    provider_operation: SemanticActionName
    call_started: bool
    call_returned: bool
    provider_accepted: bool | None
    provider_readback: Omittable[JsonSafeObject] = Field(default_factory=lambda: UNSET)
    native_error_category: Omittable[Annotated[str, Field(min_length=1, max_length=128)]] = Field(default_factory=lambda: UNSET)
    cleanup_status: CleanupStatus

    @model_validator(mode="after")
    def native_facts_are_causal(self):
        if self.call_returned and not self.call_started:
            raise ValueError("a returned native call must have started")
        if self.provider_accepted is not None and not self.call_returned:
            raise ValueError("provider acceptance requires a returned native call")
        if (
            not isinstance(self.provider_readback, UnsetType)
            and not self.call_returned
        ):
            raise ValueError("provider readback requires a returned native call")
        return self


class AxReleaseLookResult(StrictModel):
    released: bool
    already_absent: bool


class AxShutdownResult(StrictModel):
    acknowledged: bool


AxCommandResult = Union[
    AxProbeResult,
    AxEnumerateRootsResult,
    AxSemanticTreeResult,
    AxInspectResult,
    AxReadTextResult,
    AxResolveTargetResult,
    AxDispatchResult,
    AxReleaseLookResult,
    AxShutdownResult,
]


_PAYLOAD_TYPES: dict[AxCommand, type[StrictModel]] = {
    AxCommand.PROBE: AxProbePayload,
    AxCommand.ENUMERATE_ROOTS: AxEnumerateRootsPayload,
    AxCommand.OBSERVE_SEMANTIC: AxObserveSemanticPayload,
    AxCommand.EXPAND_LIVE: AxExpandLivePayload,
    AxCommand.INSPECT_LIVE: AxInspectLivePayload,
    AxCommand.READ_TEXT_LIVE: AxReadTextLivePayload,
    AxCommand.RESOLVE_TARGET: AxResolveTargetPayload,
    AxCommand.DISPATCH_SEMANTIC: AxDispatchSemanticPayload,
    AxCommand.RELEASE_LOOK: AxReleaseLookPayload,
    AxCommand.SHUTDOWN: AxShutdownPayload,
}
_RESULT_TYPES: dict[AxCommand, type[StrictModel]] = {
    AxCommand.PROBE: AxProbeResult,
    AxCommand.ENUMERATE_ROOTS: AxEnumerateRootsResult,
    AxCommand.OBSERVE_SEMANTIC: AxSemanticTreeResult,
    AxCommand.EXPAND_LIVE: AxSemanticTreeResult,
    AxCommand.INSPECT_LIVE: AxInspectResult,
    AxCommand.READ_TEXT_LIVE: AxReadTextResult,
    AxCommand.RESOLVE_TARGET: AxResolveTargetResult,
    AxCommand.DISPATCH_SEMANTIC: AxDispatchResult,
    AxCommand.RELEASE_LOOK: AxReleaseLookResult,
    AxCommand.SHUTDOWN: AxShutdownResult,
}


class AxRequestEnvelope(StrictModel):
    contract_version: Literal[1]
    request_id: RequestId
    command: AxCommand
    absolute_deadline_monotonic_ns: Annotated[int, Field(ge=1)]
    worker_generation: Annotated[int, Field(ge=1)]
    payload: AxCommandPayload

    @model_validator(mode="after")
    def payload_matches_command(self):
        if not isinstance(self.payload, _PAYLOAD_TYPES[self.command]):
            raise ValueError("worker payload is incompatible with command")
        return self


class AxResponseEnvelope(StrictModel):
    contract_version: Literal[1]
    request_id: RequestId
    command: AxCommand
    ok: bool
    worker_generation: Annotated[int, Field(ge=1)]
    data: Omittable[AxCommandResult] = Field(default_factory=lambda: UNSET)
    error: Omittable[AxWorkerError] = Field(default_factory=lambda: UNSET)
    native_call_started: bool
    native_call_completed: bool

    @model_validator(mode="after")
    def response_matches_command(self):
        has_data = not isinstance(self.data, UnsetType)
        has_error = not isinstance(self.error, UnsetType)
        if self.ok:
            if not has_data or has_error:
                raise ValueError("successful worker response requires data only")
            if not isinstance(self.data, _RESULT_TYPES[self.command]):
                raise ValueError("worker result is incompatible with command")
            if self.command == AxCommand.DISPATCH_SEMANTIC:
                result = self.data
                if not isinstance(result, AxDispatchResult):
                    raise ValueError("dispatch response requires dispatch data")
                if (
                    result.call_started != self.native_call_started
                    or result.call_returned != self.native_call_completed
                ):
                    raise ValueError(
                        "dispatch facts must agree across result and envelope"
                    )
        elif has_data or not has_error:
            raise ValueError("failed worker response requires error only")
        if self.native_call_completed and not self.native_call_started:
            raise ValueError("a completed native call must have started")
        return self
