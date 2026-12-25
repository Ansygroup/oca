"""Redacted audit and recording-correlation event contracts."""

from __future__ import annotations

from typing import Annotated, Literal

from pydantic import Field

from .base import CONTRACT_VERSION, UNSET, Omittable, StrictModel
from .outcomes import DispatchStatus, VerificationStatus
from .scalars import (
    Lane,
    RecordingId,
    RequestId,
    StateId,
    Timestamp,
    TransactionId,
    JsonSafeObject,
)


class AuditEvent(StrictModel):
    contract_version: Literal[1]
    event_id: Annotated[str, Field(min_length=1, max_length=128)]
    timestamp: Timestamp
    principal_hash: Annotated[str, Field(min_length=16, max_length=128)]
    request_id: RequestId
    transaction_id: Omittable[TransactionId] = Field(default_factory=lambda: UNSET)
    action_index: Omittable[Annotated[int, Field(ge=0, le=19)]] = Field(default_factory=lambda: UNSET)
    route: Annotated[str, Field(min_length=1, max_length=256)]
    target_class: Omittable[Annotated[str, Field(min_length=1, max_length=64)]] = Field(default_factory=lambda: UNSET)
    lane: Omittable[Lane] = Field(default_factory=lambda: UNSET)
    execution_path: Omittable[Annotated[str, Field(min_length=1, max_length=128)]] = Field(default_factory=lambda: UNSET)
    result_category: Annotated[str, Field(min_length=1, max_length=128)]
    state_ids: Annotated[list[StateId], Field(max_length=32)]
    recording_ids: Annotated[list[RecordingId], Field(max_length=32)]
    redaction_status: Literal["redacted"]
    safe_details: JsonSafeObject


class RecordingActionEvent(StrictModel):
    contract_version: Literal[1]
    recording_id: RecordingId
    request_id: RequestId
    transaction_id: TransactionId
    action_index: Annotated[int, Field(ge=0, le=19)]
    action: Annotated[str, Field(min_length=1, max_length=64)]
    target_class: Annotated[str, Field(min_length=1, max_length=64)]
    target_digest: Omittable[Annotated[str, Field(min_length=16, max_length=128)]] = Field(default_factory=lambda: UNSET)
    base_state_id: StateId
    successor_state_id: Omittable[StateId] = Field(default_factory=lambda: UNSET)
    dispatched_at: Omittable[Timestamp] = Field(default_factory=lambda: UNSET)
    lane: Lane
    execution_path: Annotated[str, Field(min_length=1, max_length=128)]
    dispatch_status: DispatchStatus
    verification_status: VerificationStatus
    confidence: Omittable[Annotated[float, Field(ge=0, le=1)]] = Field(default_factory=lambda: UNSET)
    expectation_types: Annotated[list[Annotated[str, Field(min_length=1, max_length=64)]], Field(max_length=20)]
    media_time_ms: Omittable[Annotated[int, Field(ge=0)]] = Field(default_factory=lambda: UNSET)
    sensitive_payload_redacted: Literal[True]
