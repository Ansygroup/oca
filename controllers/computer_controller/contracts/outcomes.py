"""Action outcomes, execution facts, evidence, diffs, and successors."""

from __future__ import annotations

from enum import Enum
from typing import Annotated, Literal

from pydantic import Field, model_validator

from .base import UNSET, Omittable, StrictModel, UnsetType
from .errors import ErrorObject
from .scalars import (
    ElementRef,
    IdempotencyKey,
    IntPoint,
    IntRect,
    JsonSafeObject,
    Lane,
    LeaseMode,
    MouseButton,
    Point,
    ResourceKey,
    RunId,
    StateId,
    Timestamp,
    TransactionId,
)
from .states import (
    CursorMetadata,
    ImageOrArtifactPayload,
    SemanticCounts,
    SemanticNode,
    VisualGeometry,
)
from .targets import CoordinatePoint


class DispatchStatus(str, Enum):
    DISPATCHED = "dispatched"
    NOT_DISPATCHED = "not_dispatched"
    UNKNOWN = "unknown"
    REFUSED = "refused"
    FAILED = "failed"
    NOT_RUN = "not_run"


class VerificationStatus(str, Enum):
    NOT_REQUESTED = "not_requested"
    VERIFIED_EXPECTATION = "verified_expectation"
    VERIFIED_EXECUTION = "verified_execution"
    PREEXISTING = "preexisting"
    FAILED = "failed"
    INCONCLUSIVE = "inconclusive"
    CANCELLED = "cancelled"


class CleanupStatus(str, Enum):
    NOT_NEEDED = "not_needed"
    COMPLETED = "completed"
    PARTIAL = "partial"
    FAILED = "failed"
    UNKNOWN = "unknown"


class CleanupResult(StrictModel):
    status: CleanupStatus
    released_buttons: Annotated[list[MouseButton], Field(max_length=3)]
    released_keys: Annotated[
        list[Annotated[str, Field(min_length=1, max_length=64)]],
        Field(max_length=128),
    ]
    attempted: bool
    completed_at: Omittable[Timestamp] = Field(default_factory=lambda: UNSET)
    error_category: Omittable[
        Annotated[str, Field(min_length=1, max_length=128)]
    ] = Field(default_factory=lambda: UNSET)


class DiffStatus(str, Enum):
    NOT_REQUESTED = "not_requested"
    COMPLETE = "complete"
    UNRELIABLE = "unreliable"
    UNAVAILABLE = "unavailable"


class ResourceEpochTransition(StrictModel):
    resource_key: ResourceKey
    mode: LeaseMode
    before: Annotated[int, Field(ge=0)]
    after: Annotated[int, Field(ge=0)]
    mutation_dispatched: bool

    @model_validator(mode="after")
    def validate_transition(self):
        if self.mutation_dispatched:
            if self.after <= self.before:
                raise ValueError("dispatched mutation must advance the epoch")
        elif self.after != self.before:
            raise ValueError("non-dispatched operation cannot advance the epoch")
        return self


class ScrollUnit(str, Enum):
    SEMANTIC_INCREMENT = "semantic_increment"
    DETENT = "detent"
    LINE = "line"
    PIXEL = "pixel"
    PROVIDER_DEFINED = "provider_defined"


class ExecutionFacts(StrictModel):
    lane: Lane
    path: Annotated[str, Field(min_length=1, max_length=128)]
    provider: Annotated[str, Field(min_length=1, max_length=64)]
    status: DispatchStatus
    native_call_started: bool | None
    native_call_returned: bool | None
    provider_accepted: bool | None
    provider_readback: Omittable[JsonSafeObject] = Field(default_factory=lambda: UNSET)
    native_error_category: Omittable[Annotated[str, Field(min_length=1, max_length=128)]] = Field(default_factory=lambda: UNSET)
    source_coordinates: Omittable[CoordinatePoint] = Field(default_factory=lambda: UNSET)
    capture_coordinates: Omittable[Point] = Field(default_factory=lambda: UNSET)
    desktop_coordinates: Omittable[IntPoint] = Field(default_factory=lambda: UNSET)
    emitted_event_count: Omittable[Annotated[int, Field(ge=0)]] = Field(default_factory=lambda: UNSET)
    system_pointer_moved: bool | None
    scroll_unit: Omittable[ScrollUnit] = Field(default_factory=lambda: UNSET)


class EvidenceSource(str, Enum):
    SEMANTIC = "semantic"
    VISUAL = "visual"
    BROWSER = "browser"
    PROVIDER_READBACK = "provider_readback"
    SYSTEM = "system"


class EvidenceItem(StrictModel):
    evidence_id: Annotated[str, Field(min_length=1, max_length=128)]
    source: EvidenceSource
    kind: Annotated[str, Field(min_length=1, max_length=128)]
    observed_at: Timestamp
    state_id: Omittable[StateId] = Field(default_factory=lambda: UNSET)
    condition_index: Omittable[Annotated[int, Field(ge=0, le=19)]] = Field(default_factory=lambda: UNSET)
    satisfied: Omittable[bool] = Field(default_factory=lambda: UNSET)
    summary: Annotated[str, Field(max_length=1_024)]
    details: Omittable[JsonSafeObject] = Field(default_factory=lambda: UNSET)
    redacted: bool


class VerificationTrigger(str, Enum):
    NOT_REQUESTED = "not_requested"
    EXPLICIT_EXPECT = "explicit_expect"
    LOW_CONFIDENCE = "low_confidence"


class VerificationResult(StrictModel):
    trigger: VerificationTrigger
    status: VerificationStatus
    source_lane: Omittable[Literal["semantic", "visual", "browser"]] = Field(default_factory=lambda: UNSET)
    baseline_state_ids: Annotated[list[StateId], Field(max_length=8)]
    evidence_state_ids: Annotated[list[StateId], Field(max_length=32)]
    evidence: Annotated[list[EvidenceItem], Field(max_length=100)]
    started_at: Omittable[Timestamp] = Field(default_factory=lambda: UNSET)
    completed_at: Omittable[Timestamp] = Field(default_factory=lambda: UNSET)
    effective_timeout_ms: Omittable[Annotated[int, Field(ge=0, le=120_000)]] = Field(default_factory=lambda: UNSET)
    preexisting: bool
    error_category: Omittable[Annotated[str, Field(min_length=1, max_length=128)]] = Field(default_factory=lambda: UNSET)


class SemanticChangeKind(str, Enum):
    ADDED = "added"
    REMOVED = "removed"
    CHANGED = "changed"
    MOVED = "moved"
    FOCUSED = "focused"
    SELECTED = "selected"
    VALUE_CHANGED = "value_changed"


class SemanticNodeChange(StrictModel):
    ref: ElementRef
    change: SemanticChangeKind
    changed_fields: Annotated[list[Annotated[str, Field(max_length=128)]], Field(max_length=32)]
    ancestor_refs: Annotated[list[ElementRef], Field(max_length=100)]


class SemanticDiff(StrictModel):
    status: DiffStatus
    reason: Omittable[Annotated[str, Field(min_length=1, max_length=256)]] = Field(default_factory=lambda: UNSET)
    changes: Annotated[list[SemanticNodeChange], Field(max_length=5_000)]
    folded_outline: Omittable[Annotated[list[SemanticNode], Field(max_length=5_000)]] = Field(default_factory=lambda: UNSET)


class VisualDiff(StrictModel):
    status: DiffStatus
    geometry_changed: bool
    changed_regions: Annotated[list[IntRect], Field(max_length=256)]
    change_metric: Omittable[Annotated[str, Field(min_length=1, max_length=64)]] = Field(default_factory=lambda: UNSET)
    change_score: Omittable[Annotated[float, Field(ge=0, le=1)]] = Field(default_factory=lambda: UNSET)


class SemanticSuccessorPayload(StrictModel):
    counts: SemanticCounts
    diff: SemanticDiff


class VisualSuccessorPayload(StrictModel):
    image: ImageOrArtifactPayload
    geometry: VisualGeometry
    cursor: CursorMetadata
    diff: VisualDiff


class SuccessorSummary(StrictModel):
    state_id: StateId
    lane: Lane
    created_at: Timestamp
    predecessor_state_id: StateId
    semantic: Omittable[SemanticSuccessorPayload] = Field(default_factory=lambda: UNSET)
    visual: Omittable[VisualSuccessorPayload] = Field(default_factory=lambda: UNSET)

    @model_validator(mode="after")
    def exactly_matching_lane_payload(self):
        semantic = not isinstance(self.semantic, UnsetType)
        visual = not isinstance(self.visual, UnsetType)
        if semantic == visual:
            raise ValueError("successor requires exactly one lane payload")
        if semantic != (self.lane == Lane.SEMANTIC):
            raise ValueError("successor payload must match lane")
        return self


class ActionResult(StrictModel):
    index: Annotated[int, Field(ge=0, le=19)]
    action: Annotated[str, Field(min_length=1, max_length=64)]
    admitted: bool
    grounded: bool
    dispatched: bool
    execution: ExecutionFacts
    verification: VerificationResult
    cleanup: CleanupResult
    successor_state_id: Omittable[StateId] = Field(default_factory=lambda: UNSET)
    successor: Omittable[SuccessorSummary] = Field(default_factory=lambda: UNSET)
    resource_epochs: Annotated[list[ResourceEpochTransition], Field(max_length=32)]
    error: Omittable[ErrorObject] = Field(default_factory=lambda: UNSET)

    @model_validator(mode="after")
    def validate_result_shape(self):
        if isinstance(self.successor_state_id, UnsetType) != isinstance(self.successor, UnsetType):
            raise ValueError("successor ID and summary must be present together")
        if not isinstance(self.successor, UnsetType) and self.successor.state_id != self.successor_state_id:
            raise ValueError("successor ID must match successor summary")
        if self.execution.status == DispatchStatus.NOT_RUN:
            if self.grounded or self.dispatched or not isinstance(self.successor, UnsetType):
                raise ValueError("not_run results cannot be grounded, dispatched, or have successors")
        return self


class ActionTransactionData(StrictModel):
    transaction_id: TransactionId
    base_state_id: StateId
    lane: Lane
    run_id: Omittable[RunId] = Field(default_factory=lambda: UNSET)
    idempotency_key: Omittable[IdempotencyKey] = Field(default_factory=lambda: UNSET)
    replayed_result: bool
    admitted_at: Timestamp
    completed_at: Timestamp
    results: Annotated[list[ActionResult], Field(min_length=1, max_length=20)]
    batch_verification: Omittable[VerificationResult] = Field(default_factory=lambda: UNSET)
    final_successor_state_id: Omittable[StateId] = Field(default_factory=lambda: UNSET)
    final_successor: Omittable[SuccessorSummary] = Field(default_factory=lambda: UNSET)
    resource_epochs: Annotated[list[ResourceEpochTransition], Field(min_length=1, max_length=64)]
    stopped_after: Annotated[int, Field(ge=0, le=19)]
    stop_reason: Omittable[Annotated[str, Field(min_length=1, max_length=128)]] = Field(default_factory=lambda: UNSET)

    @model_validator(mode="after")
    def validate_transaction_result(self):
        if isinstance(self.final_successor_state_id, UnsetType) != isinstance(self.final_successor, UnsetType):
            raise ValueError("final successor ID and summary must be present together")
        if not isinstance(self.final_successor, UnsetType) and self.final_successor.state_id != self.final_successor_state_id:
            raise ValueError("final successor ID must match summary")
        has_not_run = any(item.execution.status == DispatchStatus.NOT_RUN for item in self.results)
        if has_not_run == isinstance(self.stop_reason, UnsetType):
            raise ValueError("stop_reason is present exactly when later actions were not_run")
        last_reached_index = None
        not_run_started = False
        for item in self.results:
            if item.execution.status == DispatchStatus.NOT_RUN:
                not_run_started = True
            elif not_run_started:
                raise ValueError("not_run results must form the final result suffix")
            else:
                last_reached_index = item.index
        if last_reached_index is None:
            raise ValueError("at least one action boundary must be reached")
        if self.stopped_after != last_reached_index:
            raise ValueError("stopped_after must identify the last reached action")
        return self
