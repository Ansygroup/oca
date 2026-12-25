"""Idempotency records, stored responses, and reserve outcomes."""

from __future__ import annotations

import hashlib
import json
from enum import Enum
from typing import Annotated, Literal, Union

from pydantic import Field, model_validator

from .base import CONTRACT_VERSION, UNSET, Omittable, StrictModel, UnsetType
from .errors import ErrorObject
from .scalars import (
    IdempotencyKey,
    ServiceId,
    Sha256Hex,
    Timestamp,
    TransactionId,
)


MAX_STORED_JSON_RESPONSE_BYTES = 67_108_864


class IdempotencyStatus(str, Enum):
    RESERVED = "reserved"
    RUNNING = "running"
    COMPLETED = "completed"


def _reject_non_json_constant(_value: str):
    raise ValueError("non-standard numeric constants are not valid JSON")


class StoredJsonResponse(StrictModel):
    http_status: Annotated[int, Field(ge=200, le=599)]
    content_type: Literal["application/json"]
    body_utf8: str
    encoded_bytes: Annotated[
        int, Field(ge=1, le=MAX_STORED_JSON_RESPONSE_BYTES)
    ]
    sha256: Sha256Hex

    @model_validator(mode="after")
    def validate_body_metadata(self):
        encoded = self.body_utf8.encode("utf-8")
        if not encoded or len(encoded) != self.encoded_bytes:
            raise ValueError("encoded_bytes must match response body")
        if len(encoded) > MAX_STORED_JSON_RESPONSE_BYTES:
            raise ValueError("stored response exceeds size limit")
        if hashlib.sha256(encoded).hexdigest() != self.sha256:
            raise ValueError("sha256 must match response body")
        if self.content_type == "application/json":
            try:
                json.loads(
                    self.body_utf8,
                    parse_constant=_reject_non_json_constant,
                )
            except ValueError as exc:
                raise ValueError(
                    "application/json response body must contain valid JSON"
                ) from exc
        return self


class IdempotencyRecord(StrictModel):
    contract_version: Literal[1]
    principal_hash: Annotated[str, Field(min_length=16, max_length=128)]
    route: Annotated[str, Field(min_length=1, max_length=256)]
    idempotency_key: IdempotencyKey
    canonical_request_hash: Sha256Hex
    service_instance_id: ServiceId
    reservation_id: Annotated[str, Field(min_length=1, max_length=128)]
    status: IdempotencyStatus
    transaction_id: Omittable[TransactionId] = Field(default_factory=lambda: UNSET)
    created_at: Timestamp
    expires_at: Timestamp
    completed_response: Omittable[StoredJsonResponse] = Field(default_factory=lambda: UNSET)

    @model_validator(mode="after")
    def completed_response_matches_status(self):
        completed = self.status == IdempotencyStatus.COMPLETED
        if completed == isinstance(self.completed_response, UnsetType):
            raise ValueError("completed records require the stored response")
        return self


class NewReservation(StrictModel):
    outcome: Literal["new"]
    record: IdempotencyRecord


class JoinExisting(StrictModel):
    outcome: Literal["join"]
    reservation_id: Annotated[str, Field(min_length=1, max_length=128)]
    transaction_id: Omittable[TransactionId] = Field(default_factory=lambda: UNSET)


class ReplayCompleted(StrictModel):
    outcome: Literal["replay"]
    response: StoredJsonResponse


class Conflict(StrictModel):
    outcome: Literal["conflict"]
    error: ErrorObject


IdempotencyReserveResult = Annotated[
    Union[NewReservation, JoinExisting, ReplayCompleted, Conflict],
    Field(discriminator="outcome"),
]


class IdempotencyReserveRequest(StrictModel):
    principal_hash: Annotated[str, Field(min_length=16, max_length=128)]
    route: Annotated[str, Field(min_length=1, max_length=256)]
    idempotency_key: IdempotencyKey
    canonical_request_hash: Sha256Hex
    service_instance_id: ServiceId
    reservation_id: Annotated[str, Field(min_length=1, max_length=128)]
    created_at: Timestamp
    expires_at: Timestamp


class IdempotencyJoinRequest(StrictModel):
    reservation_id: Annotated[str, Field(min_length=1, max_length=128)]
    absolute_deadline_monotonic_ns: Annotated[int, Field(ge=1)]
    cancellation_id: Annotated[str, Field(min_length=1, max_length=128)]


class IdempotencyRunningUpdate(StrictModel):
    reservation_id: Annotated[str, Field(min_length=1, max_length=128)]
    transaction_id: TransactionId


class IdempotencyCompleteUpdate(StrictModel):
    reservation_id: Annotated[str, Field(min_length=1, max_length=128)]
    response: StoredJsonResponse


class IdempotencyExpireRequest(StrictModel):
    now: Timestamp
    limit: Annotated[int, Field(ge=1, le=10_000)] = 1_000
