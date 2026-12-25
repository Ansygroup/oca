"""Resource scheduler and physical-input message contracts."""

from __future__ import annotations

from enum import Enum
from typing import Annotated, Literal

from pydantic import Field, model_validator

from .base import CONTRACT_VERSION, UNSET, Omittable, StrictModel, UnsetType
from .outcomes import CleanupResult, CleanupStatus, ResourceEpochTransition
from .scalars import (
    LeaseMode,
    OwnerId,
    RequestId,
    ResourceKey,
    RunId,
    TokenId,
    TransactionId,
)


class EpochPolicy(str, Enum):
    IGNORE_FOR_READ = "ignore_for_read"
    EQUAL = "equal"
    AUTHORIZED_BOUNDED_GAP = "authorized_bounded_gap"


class ResourceClaim(StrictModel):
    resource_key: ResourceKey
    mode: LeaseMode
    expected_epoch: Omittable[Annotated[int, Field(ge=0)]] = Field(default_factory=lambda: UNSET)
    epoch_policy: EpochPolicy
    max_epoch_gap: Omittable[Annotated[int, Field(ge=0, le=100)]] = Field(default_factory=lambda: UNSET)
    mutation: bool

    @model_validator(mode="after")
    def validate_epoch_policy(self):
        compare = self.epoch_policy in {
            EpochPolicy.EQUAL,
            EpochPolicy.AUTHORIZED_BOUNDED_GAP,
        }
        if compare and isinstance(self.expected_epoch, UnsetType):
            raise ValueError("compare-based epoch policies require expected_epoch")
        bounded = self.epoch_policy == EpochPolicy.AUTHORIZED_BOUNDED_GAP
        if bounded == isinstance(self.max_epoch_gap, UnsetType):
            raise ValueError("max_epoch_gap is present only for authorized_bounded_gap")
        if self.mutation and self.mode != LeaseMode.WRITE:
            raise ValueError("mutations require a write lease")
        return self


class ResourceAdmissionSnapshot(StrictModel):
    """One currently active, principal-authorized scheduler binding."""

    contract_version: Literal[1]
    resource_key: ResourceKey
    current_epoch: Annotated[int, Field(ge=0)]


class LeaseRequest(StrictModel):
    contract_version: Literal[1]
    request_id: RequestId
    transaction_id: Omittable[TransactionId] = Field(default_factory=lambda: UNSET)
    principal_hash: Annotated[str, Field(min_length=16, max_length=128)]
    run_id: Omittable[RunId] = Field(default_factory=lambda: UNSET)
    claims: Annotated[list[ResourceClaim], Field(min_length=1, max_length=64)]
    absolute_deadline_monotonic_ns: Annotated[int, Field(ge=1)]
    cancellation_id: Annotated[str, Field(min_length=1, max_length=128)]

    @model_validator(mode="after")
    def validate_claims(self):
        seen: dict[str, LeaseMode] = {}
        for claim in self.claims:
            previous = seen.get(claim.resource_key)
            if previous is not None and previous != claim.mode:
                raise ValueError("duplicate resource keys cannot use conflicting modes")
            seen[claim.resource_key] = claim.mode
        return self


class LeaseEpoch(StrictModel):
    resource_key: ResourceKey
    mode: LeaseMode
    epoch: Annotated[int, Field(ge=0)]


class LeaseGrant(StrictModel):
    contract_version: Literal[1]
    lease_id: Annotated[str, Field(min_length=1, max_length=128)]
    granted_at_monotonic_ns: Annotated[int, Field(ge=1)]
    epochs: Annotated[list[LeaseEpoch], Field(min_length=1, max_length=64)]


class EpochDispatchState(str, Enum):
    STARTED = "started"
    OUTCOME_UNCERTAIN = "outcome_uncertain"


class EpochAdvanceRequest(StrictModel):
    contract_version: Literal[1]
    lease_id: Annotated[str, Field(min_length=1, max_length=128)]
    request_id: RequestId
    transaction_id: Omittable[TransactionId] = Field(default_factory=lambda: UNSET)
    action_index: Omittable[Annotated[int, Field(ge=0, le=19)]] = Field(default_factory=lambda: UNSET)
    resource_keys: Annotated[list[ResourceKey], Field(min_length=1, max_length=64)]
    dispatch_state: EpochDispatchState
    occurred_at_monotonic_ns: Annotated[int, Field(ge=1)]


class EpochAdvanceResult(StrictModel):
    transitions: Annotated[list[ResourceEpochTransition], Field(min_length=1, max_length=64)]


class LeaseRelease(StrictModel):
    contract_version: Literal[1]
    lease_id: Annotated[str, Field(min_length=1, max_length=128)]
    cleanup_status: CleanupStatus
    released_at_monotonic_ns: Annotated[int, Field(ge=1)]


class CancellationReason(str, Enum):
    CLIENT = "client"
    DEADLINE = "deadline"
    SHUTDOWN = "shutdown"
    OWNER_CLEANUP = "owner_cleanup"
    DEPENDENCY_FAILURE = "dependency_failure"


class SchedulerCancellation(StrictModel):
    contract_version: Literal[1]
    cancellation_id: Annotated[str, Field(min_length=1, max_length=128)]
    reason: CancellationReason


class PhysicalInputAcquire(StrictModel):
    contract_version: Literal[1]
    lease_id: Annotated[str, Field(min_length=1, max_length=128)]
    desktop_resource_key: ResourceKey
    owner_id: OwnerId
    absolute_deadline_monotonic_ns: Annotated[int, Field(ge=1)]


class PhysicalInputToken(StrictModel):
    token_id: TokenId
    desktop_resource_key: ResourceKey
    acquired_at_monotonic_ns: Annotated[int, Field(ge=1)]


class PhysicalInputRelease(StrictModel):
    token_id: TokenId
    cleanup: CleanupResult
