"""Internal verifier job, baseline, observation, and completion messages."""

from __future__ import annotations

from enum import Enum
from typing import Annotated, Literal

from pydantic import Field, model_validator

from .base import CONTRACT_VERSION, UNSET, Omittable, StrictModel, UnsetType
from .outcomes import VerificationResult
from .scalars import (
    BrowserSessionId,
    BrowserTargetId,
    Lane,
    RequestId,
    RootId,
    StateId,
    Timestamp,
    TransactionId,
)
from .verification import Expectation


class VerifierTrigger(str, Enum):
    EXPLICIT_EXPECT = "explicit_expect"
    LOW_CONFIDENCE = "low_confidence"


class VerifierBoundary(str, Enum):
    ACTION = "action"
    BATCH = "batch"


class VerifierJobStatus(str, Enum):
    CREATED = "created"
    BASELINE = "baseline"
    WATCHING = "watching"
    EVALUATING = "evaluating"
    COMPLETED = "completed"
    CANCELLED = "cancelled"


class VerifierJob(StrictModel):
    contract_version: Literal[1]
    job_id: Annotated[str, Field(min_length=1, max_length=128)]
    request_id: RequestId
    transaction_id: TransactionId
    action_index: Omittable[Annotated[int, Field(ge=0, le=19)]] = Field(default_factory=lambda: UNSET)
    boundary: VerifierBoundary
    trigger: VerifierTrigger
    base_state_id: StateId
    base_lane: Lane
    expectation: Omittable[Expectation] = Field(default_factory=lambda: UNSET)
    confidence: Omittable[Annotated[float, Field(ge=0, le=1)]] = Field(default_factory=lambda: UNSET)
    absolute_deadline_monotonic_ns: Annotated[int, Field(ge=1)]
    cancellation_id: Annotated[str, Field(min_length=1, max_length=128)]
    status: VerifierJobStatus

    @model_validator(mode="after")
    def validate_job_shape(self):
        action_index = not isinstance(self.action_index, UnsetType)
        if action_index != (self.boundary == VerifierBoundary.ACTION):
            raise ValueError("action verifier jobs require action_index")
        expectation = not isinstance(self.expectation, UnsetType)
        confidence = not isinstance(self.confidence, UnsetType)
        if self.trigger == VerifierTrigger.EXPLICIT_EXPECT:
            if not expectation or confidence:
                raise ValueError("explicit verifier job requires only expectation")
        elif expectation or not confidence:
            raise ValueError("low-confidence verifier job requires only confidence")
        return self


class VerifierBaseline(StrictModel):
    job_id: Annotated[str, Field(min_length=1, max_length=128)]
    captured_at: Timestamp
    state_ids: Annotated[list[StateId], Field(max_length=8)]
    condition_preexisting: Annotated[list[bool], Field(max_length=20)]
    provider_event_tokens: Annotated[list[Annotated[str, Field(min_length=1, max_length=256)]], Field(max_length=64)]
    unavailable_sources: Annotated[list[Annotated[str, Field(min_length=1, max_length=128)]], Field(max_length=8)]


class VerifierObservationRequest(StrictModel):
    contract_version: Literal[1]
    job_id: Annotated[str, Field(min_length=1, max_length=128)]
    source: Literal["semantic", "visual", "browser"]
    root_id: RootId
    base_state_id: StateId
    browser_session_id: Omittable[BrowserSessionId] = Field(default_factory=lambda: UNSET)
    target_id: Omittable[BrowserTargetId] = Field(default_factory=lambda: UNSET)
    absolute_deadline_monotonic_ns: Annotated[int, Field(ge=1)]

    @model_validator(mode="after")
    def browser_binding(self):
        session = not isinstance(self.browser_session_id, UnsetType)
        target = not isinstance(self.target_id, UnsetType)
        if session != target:
            raise ValueError("browser binding fields must be supplied together")
        if (session or target) != (self.source == "browser"):
            raise ValueError("browser binding is required only for browser observations")
        return self


class VerifierCompletion(StrictModel):
    contract_version: Literal[1]
    job_id: Annotated[str, Field(min_length=1, max_length=128)]
    result: VerificationResult
