"""Bounded fair scheduler for live Computer Interaction resources."""

from __future__ import annotations

import secrets
import threading
import time
from collections import Counter, deque
from collections.abc import Callable
from dataclasses import dataclass, field

from computer_controller.contracts.base import CONTRACT_VERSION, UnsetType
from computer_controller.contracts.errors import ErrorCode, ErrorObject, build_error
from computer_controller.contracts.outcomes import (
    CleanupResult,
    CleanupStatus,
    ResourceEpochTransition,
)
from computer_controller.contracts.protocols import Cancellation, Clock
from computer_controller.contracts.scalars import LeaseMode
from computer_controller.contracts.scheduler import (
    EpochAdvanceRequest,
    EpochAdvanceResult,
    EpochDispatchState,
    EpochPolicy,
    LeaseEpoch,
    LeaseGrant,
    LeaseRelease,
    LeaseRequest,
    PhysicalInputAcquire,
    PhysicalInputRelease,
    PhysicalInputToken,
    ResourceClaim,
    ResourceAdmissionSnapshot,
    SchedulerCancellation,
)
from computer_controller.core.physical_input import (
    DEFAULT_CLEANUP_TIMEOUT_NS,
    CancellationState,
    PhysicalInputAuthority,
    PhysicalInputCancelled,
    PhysicalInputDeadlineExceeded,
    PhysicalInputError,
    PhysicalInputSession,
    PhysicalInputTokenError,
    PhysicalInputUnavailable,
)
from computer_controller.core.resource_keys import resource_class

_WAIT_POLL_SECONDS = 0.05
_ERROR_MILLISECONDS_MAX = 120_000
OwnerKey = tuple[str, str | None]
LeaseIdFactory = Callable[[], str]


class SchedulerError(RuntimeError):
    """Base error for deterministic scheduler failures."""


class SchedulerRejected(SchedulerError):
    """A typed pre-dispatch refusal suitable for coordinator translation."""

    def __init__(self, error: ErrorObject) -> None:
        super().__init__(error.message)
        self.error = error


class SchedulerCancelled(SchedulerError):
    """Queued work was cancelled without acquiring any resource."""

    def __init__(self, cancellation_id: str, reason: str) -> None:
        super().__init__(
            f"scheduler request {cancellation_id!r} was cancelled: {reason}"
        )
        self.cancellation_id = cancellation_id
        self.reason = reason


class SchedulerLeaseError(SchedulerError):
    """An internal caller supplied a stale or inconsistent lease operation."""


class SchedulerResourceCapacityError(SchedulerError):
    """The authoritative resource table reached its configured bound."""


class SchedulerClosed(SchedulerError):
    """The scheduler is shutting down and accepts no new work."""


@dataclass(frozen=True)
class SchedulerSnapshot:
    pending_count: int
    pending_owner_count: int
    oldest_pending_age_ms: int
    active_lease_count: int
    physical_pending_count: int
    physical_token_count: int
    resource_count: int
    resource_binding_count: int
    non_admitting_resource_count: int
    closed: bool
    pending_by_resource_class: tuple[tuple[str, int], ...]
    active_by_resource_class: tuple[tuple[str, int], ...]
    epochs_by_resource_class: tuple[tuple[str, int], ...]
    cleanup_by_status: tuple[tuple[str, int], ...]


@dataclass
class _ResourceRegistration:
    principal_hash: str | None
    active: bool = True


@dataclass
class _ResourceState:
    epoch: int = 0
    readers: set[str] = field(default_factory=set)
    writer: str | None = None
    registrations: dict[str, _ResourceRegistration] = field(default_factory=dict)


@dataclass
class _EpochRecord:
    dispatch_state: EpochDispatchState
    transition: ResourceEpochTransition


@dataclass
class _Lease:
    lease_id: str
    request: LeaseRequest
    owner: OwnerKey
    claims: tuple[ResourceClaim, ...]
    granted_at_ns: int
    advances: dict[tuple[str, int], _EpochRecord] = field(default_factory=dict)
    releasing: bool = False


@dataclass
class _Waiter:
    sequence: int
    request: LeaseRequest
    cancellation: Cancellation
    owner: OwnerKey
    claims: tuple[ResourceClaim, ...]
    enqueued_at_ns: int
    grant: LeaseGrant | None = None
    error: BaseException | None = None
    cancellation_reason: str | None = None


class _CancellationBridge(CancellationState):
    def __init__(self, upstream: Cancellation) -> None:
        super().__init__()
        self._upstream = upstream

    @property
    def cancelled(self) -> bool:
        return super().cancelled or self._upstream.is_cancelled()


@dataclass
class _PhysicalPending:
    lease_id: str
    cancellation_id: str
    owner: OwnerKey
    desktop_resource_key: str
    bridge: _CancellationBridge
    cancellation_reason: str | None = None


@dataclass
class _PhysicalBinding:
    lease_id: str
    owner_id: str
    session: PhysicalInputSession
    releasing: bool = False
    cleanup: CleanupResult | None = None


def _default_lease_id() -> str:
    return f"lease_{secrets.token_urlsafe(24)}"


def _optional_string(value: object) -> str | None:
    return None if isinstance(value, UnsetType) else str(value)


def _optional_integer(value: object) -> int | None:
    return None if isinstance(value, UnsetType) else int(value)


def _bounded_ms(value_ns: int) -> int:
    return min(_ERROR_MILLISECONDS_MAX, max(0, value_ns // 1_000_000))


class BoundedResourceScheduler:
    """One process-local authority for leases, epochs, and input tokens."""

    def __init__(
        self,
        *,
        clock: Clock,
        physical_input: PhysicalInputAuthority,
        pending_global_max: int,
        pending_owner_max: int,
        pending_resource_max: int,
        resource_entries_max: int,
        lease_id_factory: LeaseIdFactory = _default_lease_id,
        wait_poll_seconds: float = _WAIT_POLL_SECONDS,
    ) -> None:
        limits = (
            pending_global_max,
            pending_owner_max,
            pending_resource_max,
            resource_entries_max,
        )
        if any(isinstance(value, bool) or value < 1 for value in limits):
            raise ValueError("scheduler limits must be positive")
        if wait_poll_seconds <= 0:
            raise ValueError("wait_poll_seconds must be positive")
        self._clock = clock
        self._physical_input = physical_input
        self._pending_global_max = pending_global_max
        self._pending_owner_max = pending_owner_max
        self._pending_resource_max = pending_resource_max
        self._resource_entries_max = resource_entries_max
        self._lease_id_factory = lease_id_factory
        self._wait_poll_seconds = wait_poll_seconds
        self._condition = threading.Condition(threading.RLock())
        self._resources: dict[str, _ResourceState] = {}
        self._resource_binding_count = 0
        self._leases: dict[str, _Lease] = {}
        self._pending: list[_Waiter] = []
        self._owner_rotation: deque[OwnerKey] = deque()
        self._cancelled: dict[str, str] = {}
        self._cancelled_order: deque[str] = deque()
        self._physical_pending: list[_PhysicalPending] = []
        self._physical_tokens: dict[str, _PhysicalBinding] = {}
        self._sequence = 0
        self._closed = False
        self._cleanup_counts: Counter[CleanupStatus] = Counter()

    def startup(self) -> None:
        with self._condition:
            if (
                self._pending
                or self._leases
                or self._physical_pending
                or self._physical_tokens
            ):
                raise SchedulerLeaseError("scheduler cannot start with retained work")
            self._closed = False

    def register_resource(
        self,
        resource_key: str,
        lifecycle_id: str,
        principal_hash: str | None = None,
    ) -> None:
        """Register an authoritative lifecycle binding for a scheduling key."""

        resource_class(resource_key)
        if not isinstance(lifecycle_id, str) or not 1 <= len(lifecycle_id) <= 512:
            raise ValueError("resource lifecycle_id must contain 1 to 512 characters")
        if principal_hash is not None and (
            not isinstance(principal_hash, str)
            or not 16 <= len(principal_hash) <= 128
            or not principal_hash.isascii()
        ):
            raise ValueError(
                "resource principal_hash must contain 16 to 128 ASCII characters"
            )
        with self._condition:
            state = self._resources.get(resource_key)
            if state is not None and lifecycle_id in state.registrations:
                registration = state.registrations[lifecycle_id]
                if registration.principal_hash != principal_hash:
                    raise SchedulerLeaseError(
                        "resource lifecycle binding changed principal scope"
                    )
                if not registration.active:
                    registration.active = True
                    self._dispatch_locked()
                    self._condition.notify_all()
                return
            if (
                state is None and len(self._resources) >= self._resource_entries_max
            ) or self._resource_binding_count >= self._resource_entries_max:
                raise SchedulerResourceCapacityError(
                    "scheduler resource lifecycle capacity was reached"
                )
            if state is None:
                state = _ResourceState()
                self._resources[resource_key] = state
            state.registrations[lifecycle_id] = _ResourceRegistration(
                principal_hash=principal_hash
            )
            self._resource_binding_count += 1

    def suspend_resource(self, resource_key: str, lifecycle_id: str) -> bool:
        """Block new work during a recoverable lifecycle grace period."""

        resource_class(resource_key)
        with self._condition:
            state = self._resources.get(resource_key)
            if state is None:
                return False
            registration = state.registrations.get(lifecycle_id)
            if registration is None or not registration.active:
                return False
            registration.active = False
            self._reject_unauthorized_waiters_locked()
            self._dispatch_locked()
            self._condition.notify_all()
            return True

    def retire_resource(self, resource_key: str, lifecycle_id: str) -> bool:
        """Retire one binding and remove quiescent epoch state when safe."""

        resource_class(resource_key)
        with self._condition:
            state = self._resources.get(resource_key)
            if state is None or lifecycle_id not in state.registrations:
                return False
            del state.registrations[lifecycle_id]
            self._resource_binding_count -= 1
            self._reject_unauthorized_waiters_locked()
            self._cleanup_resource_if_retired_locked(resource_key)
            self._dispatch_locked()
            self._condition.notify_all()
            return True

    def inspect_resource_binding(
        self,
        resource_key: str,
        principal_hash: str,
    ) -> ResourceAdmissionSnapshot | None:
        """Read an active admission binding without creating scheduler state."""

        resource_class(resource_key)
        if (
            not isinstance(principal_hash, str)
            or not 16 <= len(principal_hash) <= 128
            or not principal_hash.isascii()
        ):
            raise ValueError(
                "resource principal_hash must contain 16 to 128 ASCII characters"
            )
        with self._condition:
            state = self._resources.get(resource_key)
            if state is None or not any(
                registration.active
                and (
                    registration.principal_hash is None
                    or registration.principal_hash == principal_hash
                )
                for registration in state.registrations.values()
            ):
                return None
            return ResourceAdmissionSnapshot(
                contract_version=CONTRACT_VERSION,
                resource_key=resource_key,
                current_epoch=state.epoch,
            )

    def acquire(
        self,
        request: LeaseRequest,
        cancellation: Cancellation,
    ) -> LeaseGrant:
        claims = self._normalize_claims(request.claims)
        if request.cancellation_id != cancellation.cancellation_id:
            raise SchedulerRejected(
                build_error(
                    code=ErrorCode.INVALID_REQUEST,
                    message="Lease request and cancellation identity must match.",
                    details={"reason": "cancellation_id mismatch"},
                )
            )
        owner = (
            request.principal_hash,
            _optional_string(request.run_id),
        )
        now = self._clock.monotonic_ns()
        if cancellation.is_cancelled():
            raise SchedulerCancelled(request.cancellation_id, "client")
        if now >= request.absolute_deadline_monotonic_ns:
            raise self._deadline_error(
                started_at_ns=now,
                deadline_ns=request.absolute_deadline_monotonic_ns,
                now_ns=now,
            )

        with self._condition:
            if self._closed:
                raise SchedulerClosed("scheduler is shutting down")
            self._require_registered_claims_locked(
                claims,
                request.principal_hash,
            )
            pre_cancelled = self._consume_cancellation_locked(request.cancellation_id)
            if pre_cancelled is not None:
                raise SchedulerCancelled(
                    request.cancellation_id,
                    pre_cancelled,
                )
            waiter = _Waiter(
                sequence=self._sequence,
                request=request,
                cancellation=cancellation,
                owner=owner,
                claims=claims,
                enqueued_at_ns=now,
            )
            self._sequence += 1

            if self._can_grant_locked(waiter):
                return self._grant_locked(waiter)

            self._check_queue_capacity_locked(waiter)
            self._pending.append(waiter)
            if owner not in self._owner_rotation:
                self._owner_rotation.append(owner)
            self._dispatch_locked()

            while waiter.grant is None and waiter.error is None:
                if cancellation.is_cancelled():
                    waiter.cancellation_reason = "client"
                if waiter.cancellation_reason is not None:
                    self._remove_waiter_locked(waiter)
                    waiter.error = SchedulerCancelled(
                        request.cancellation_id,
                        waiter.cancellation_reason,
                    )
                    self._dispatch_locked()
                    self._condition.notify_all()
                    break
                now = self._clock.monotonic_ns()
                if now >= request.absolute_deadline_monotonic_ns:
                    self._remove_waiter_locked(waiter)
                    waiter.error = self._deadline_error(
                        started_at_ns=waiter.enqueued_at_ns,
                        deadline_ns=request.absolute_deadline_monotonic_ns,
                        now_ns=now,
                    )
                    self._dispatch_locked()
                    self._condition.notify_all()
                    break
                remaining_seconds = (
                    request.absolute_deadline_monotonic_ns - now
                ) / 1_000_000_000
                self._condition.wait(
                    timeout=min(remaining_seconds, self._wait_poll_seconds)
                )
                self._dispatch_locked()

            if waiter.error is not None:
                raise waiter.error
            if waiter.grant is None:
                raise SchedulerLeaseError("scheduler waiter completed without a result")
            return waiter.grant

    def advance_epoch(self, request: EpochAdvanceRequest) -> EpochAdvanceResult:
        return self._advance_epoch_authoritatively(request)

    def ensure_epoch_advance(
        self,
        request: EpochAdvanceRequest,
    ) -> EpochAdvanceResult:
        """Resolve an idempotent marker without trusting a lost caller response."""

        return self._advance_epoch_authoritatively(request)

    def _advance_epoch_authoritatively(
        self,
        request: EpochAdvanceRequest,
    ) -> EpochAdvanceResult:
        with self._condition:
            lease = self._active_lease_locked(request.lease_id)
            keys = tuple(request.resource_keys)
            if len(keys) != len(set(keys)):
                raise SchedulerLeaseError("epoch resource keys must be unique")
            claim_by_key = {claim.resource_key: claim for claim in lease.claims}
            for key in keys:
                claim = claim_by_key.get(key)
                if claim is None:
                    raise SchedulerLeaseError("epoch key is not owned by the lease")
                if claim.mode != LeaseMode.WRITE or not claim.mutation:
                    raise SchedulerLeaseError(
                        "epoch advancement requires a mutating write claim"
                    )
            if request.occurred_at_monotonic_ns < lease.granted_at_ns:
                raise SchedulerLeaseError("epoch advancement predates lease grant")
            if request.request_id != lease.request.request_id:
                raise SchedulerLeaseError("epoch request_id does not match the lease")
            if _optional_string(request.transaction_id) != _optional_string(
                lease.request.transaction_id
            ):
                raise SchedulerLeaseError(
                    "epoch transaction_id does not match the lease"
                )

            action_index = _optional_integer(request.action_index) or 0
            transitions: list[ResourceEpochTransition] = []
            planned: list[tuple[str, tuple[str, int], _EpochRecord]] = []
            for key in keys:
                marker = (key, action_index)
                previous = lease.advances.get(marker)
                if previous is not None:
                    if previous.dispatch_state != request.dispatch_state:
                        raise SchedulerLeaseError(
                            "duplicate epoch advancement changed dispatch state"
                        )
                    transitions.append(previous.transition)
                    continue
                state = self._state_locked(key)
                before = state.epoch
                transition = ResourceEpochTransition(
                    resource_key=key,
                    mode=LeaseMode.WRITE,
                    before=before,
                    after=before + 1,
                    mutation_dispatched=True,
                )
                record = _EpochRecord(
                    dispatch_state=request.dispatch_state,
                    transition=transition,
                )
                planned.append((key, marker, record))
                transitions.append(transition)

            for key, marker, record in planned:
                self._state_locked(key).epoch = record.transition.after
                lease.advances[marker] = record
            return EpochAdvanceResult(transitions=transitions)

    def release(self, release: LeaseRelease) -> None:
        self._release_lease(release, cleanup_deadline_ns=None)

    def cancel(self, cancellation: SchedulerCancellation) -> None:
        with self._condition:
            matched = False
            for waiter in self._pending:
                if waiter.request.cancellation_id == cancellation.cancellation_id:
                    waiter.cancellation_reason = cancellation.reason.value
                    matched = True
            for pending in self._physical_pending:
                if pending.cancellation_id == cancellation.cancellation_id:
                    pending.cancellation_reason = cancellation.reason.value
                    pending.bridge.cancel()
                    matched = True
            if not matched:
                self._remember_cancellation_locked(
                    cancellation.cancellation_id,
                    cancellation.reason.value,
                )
            self._dispatch_locked()
            self._condition.notify_all()

    def acquire_physical_token(
        self,
        request: PhysicalInputAcquire,
        cancellation: Cancellation,
    ) -> PhysicalInputToken:
        with self._condition:
            lease = self._active_lease_locked(request.lease_id)
            self._validate_physical_claim(lease, request.desktop_resource_key)
            if self._closed:
                raise SchedulerClosed("scheduler is shutting down")
            started_at = self._clock.monotonic_ns()
            if started_at >= request.absolute_deadline_monotonic_ns:
                raise self._deadline_error(
                    started_at_ns=started_at,
                    deadline_ns=request.absolute_deadline_monotonic_ns,
                    now_ns=started_at,
                )
            pre_cancelled = self._consume_cancellation_locked(
                cancellation.cancellation_id
            )
            if pre_cancelled is not None:
                raise SchedulerCancelled(
                    cancellation.cancellation_id,
                    pre_cancelled,
                )
            self._check_physical_capacity_locked(lease, request)
            bridge = _CancellationBridge(cancellation)
            pending = _PhysicalPending(
                lease_id=request.lease_id,
                cancellation_id=cancellation.cancellation_id,
                owner=lease.owner,
                desktop_resource_key=request.desktop_resource_key,
                bridge=bridge,
            )
            self._physical_pending.append(pending)
        session: PhysicalInputSession | None = None
        bound = False
        try:
            try:
                session = self._physical_input.acquire(
                    request,
                    cancellation=bridge,
                )
            except (
                PhysicalInputCancelled,
                PhysicalInputDeadlineExceeded,
                PhysicalInputUnavailable,
            ) as exc:
                self._raise_physical_acquire_error(
                    exc,
                    request=request,
                    started_at_ns=started_at,
                    cancellation=cancellation,
                    cancellation_reason=pending.cancellation_reason,
                )
                raise
            with self._condition:
                lease = self._leases.get(request.lease_id)
                if lease is None or lease.releasing or self._closed:
                    stale = True
                else:
                    self._validate_physical_claim(
                        lease,
                        request.desktop_resource_key,
                    )
                    stale = False
                    token_id = session.token.token_id
                    if token_id in self._physical_tokens:
                        stale = True
                    else:
                        self._physical_tokens[token_id] = _PhysicalBinding(
                            lease_id=request.lease_id,
                            owner_id=request.owner_id,
                            session=session,
                        )
                        bound = True
                if not stale:
                    return session.token
            raise SchedulerLeaseError("lease ended during physical-input acquisition")
        except BaseException:
            if not bound and session is not None:
                try:
                    session.release()
                except PhysicalInputError:
                    pass
            raise
        finally:
            with self._condition:
                if pending in self._physical_pending:
                    self._physical_pending.remove(pending)
                self._condition.notify_all()

    def physical_session(
        self,
        token_id: str,
        lease_id: str,
    ) -> PhysicalInputSession:
        """Resolve a token for a trusted platform adapter using its lease."""

        with self._condition:
            binding = self._physical_tokens.get(token_id)
            if binding is None or binding.lease_id != lease_id or binding.releasing:
                raise SchedulerLeaseError("physical-input token is stale or foreign")
            self._active_lease_locked(lease_id)
            self._physical_input.validate(binding.session)
            return binding.session

    def release_physical_token(
        self,
        release: PhysicalInputRelease,
    ) -> CleanupResult:
        with self._condition:
            binding = self._physical_tokens.get(release.token_id)
            if binding is None or binding.releasing:
                raise SchedulerLeaseError("physical-input token is stale or releasing")
            binding.releasing = True
        try:
            actual = self._release_physical_binding(
                binding,
                cleanup_deadline_ns=None,
            )
        except BaseException:
            with self._condition:
                self._physical_tokens.pop(release.token_id, None)
                self._condition.notify_all()
            raise
        with self._condition:
            binding.cleanup = actual or release.cleanup
            self._cleanup_counts[binding.cleanup.status] += 1
            self._physical_tokens.pop(release.token_id, None)
            self._condition.notify_all()
        return binding.cleanup

    def current_epoch(self, resource_key: str) -> int:
        resource_class(resource_key)
        with self._condition:
            state = self._resources.get(resource_key)
            return 0 if state is None else state.epoch

    def snapshot(self) -> SchedulerSnapshot:
        with self._condition:
            pending_classes: Counter[str] = Counter()
            for waiter in self._pending:
                pending_classes.update(
                    resource_class(claim.resource_key) for claim in waiter.claims
                )
            active_classes: Counter[str] = Counter()
            for lease in self._leases.values():
                active_classes.update(
                    resource_class(claim.resource_key) for claim in lease.claims
                )
            epoch_classes: dict[str, int] = {}
            for key, state in self._resources.items():
                kind = resource_class(key)
                epoch_classes[kind] = max(epoch_classes.get(kind, 0), state.epoch)
            now = self._clock.monotonic_ns()
            oldest_pending_age_ms = (
                0
                if not self._pending
                else max(
                    0,
                    (now - min(item.enqueued_at_ns for item in self._pending))
                    // 1_000_000,
                )
            )
            return SchedulerSnapshot(
                pending_count=len(self._pending),
                pending_owner_count=len({item.owner for item in self._pending}),
                oldest_pending_age_ms=oldest_pending_age_ms,
                active_lease_count=len(self._leases),
                physical_pending_count=len(self._physical_pending),
                physical_token_count=len(self._physical_tokens),
                resource_count=len(self._resources),
                resource_binding_count=self._resource_binding_count,
                non_admitting_resource_count=sum(
                    not any(
                        registration.active
                        for registration in state.registrations.values()
                    )
                    for state in self._resources.values()
                ),
                closed=self._closed,
                pending_by_resource_class=tuple(sorted(pending_classes.items())),
                active_by_resource_class=tuple(sorted(active_classes.items())),
                epochs_by_resource_class=tuple(sorted(epoch_classes.items())),
                cleanup_by_status=tuple(
                    sorted(
                        (status.value, count)
                        for status, count in self._cleanup_counts.items()
                    )
                ),
            )

    def shutdown(self, absolute_deadline_monotonic_ns: int) -> SchedulerSnapshot:
        remaining_ns = max(
            0,
            absolute_deadline_monotonic_ns - self._clock.monotonic_ns(),
        )
        real_deadline_ns = time.monotonic_ns() + remaining_ns
        with self._condition:
            self._closed = True
            for waiter in tuple(self._pending):
                self._remove_waiter_locked(waiter)
                waiter.error = SchedulerCancelled(
                    waiter.request.cancellation_id,
                    "shutdown",
                )
            for pending in self._physical_pending:
                pending.cancellation_reason = "shutdown"
                pending.bridge.cancel()
            lease_ids = tuple(self._leases)
            self._condition.notify_all()
        for lease_id in lease_ids:
            try:
                self._release_lease(
                    LeaseRelease(
                        contract_version=1,
                        lease_id=lease_id,
                        cleanup_status=CleanupStatus.UNKNOWN,
                        released_at_monotonic_ns=max(1, self._clock.monotonic_ns()),
                    ),
                    cleanup_deadline_ns=absolute_deadline_monotonic_ns,
                )
            except SchedulerLeaseError:
                pass
        with self._condition:
            while self._physical_pending:
                remaining_ns = min(
                    absolute_deadline_monotonic_ns - self._clock.monotonic_ns(),
                    real_deadline_ns - time.monotonic_ns(),
                )
                if remaining_ns <= 0:
                    break
                self._condition.wait(
                    timeout=min(remaining_ns / 1_000_000_000, _WAIT_POLL_SECONDS)
                )
        return self.snapshot()

    def _normalize_claims(
        self,
        claims: object,
    ) -> tuple[ResourceClaim, ...]:
        normalized: dict[str, ResourceClaim] = {}
        for claim in claims:
            try:
                resource_class(claim.resource_key)
            except ValueError as exc:
                raise SchedulerRejected(
                    build_error(
                        code=ErrorCode.INVALID_REQUEST,
                        message="Resource claim uses a non-canonical key.",
                        details={"reason": str(exc)},
                    )
                ) from exc
            if claim.epoch_policy == EpochPolicy.AUTHORIZED_BOUNDED_GAP:
                raise SchedulerRejected(
                    build_error(
                        code=ErrorCode.UNSUPPORTED_CAPABILITY,
                        message="Bounded epoch gaps are unavailable in Phase 1.",
                        details={
                            "capability": "authorized_bounded_epoch_gap",
                            "provider": "scheduler",
                        },
                    )
                )
            if claim.epoch_policy == EpochPolicy.IGNORE_FOR_READ and (
                claim.mode != LeaseMode.READ
                or claim.mutation
                or not isinstance(claim.expected_epoch, UnsetType)
            ):
                raise SchedulerRejected(
                    build_error(
                        code=ErrorCode.INVALID_REQUEST,
                        message=(
                            "ignore_for_read requires a non-mutating read claim "
                            "without expected_epoch."
                        ),
                        details={"reason": "invalid ignore_for_read claim"},
                    )
                )
            previous = normalized.get(claim.resource_key)
            if previous is not None and previous != claim:
                raise SchedulerRejected(
                    build_error(
                        code=ErrorCode.INVALID_REQUEST,
                        message="Duplicate resource claims must be exactly identical.",
                        details={"reason": "inconsistent duplicate resource claim"},
                    )
                )
            normalized[claim.resource_key] = claim
        return tuple(normalized[key] for key in sorted(normalized))

    def _claims_are_registered_locked(
        self,
        claims: tuple[ResourceClaim, ...],
        principal_hash: str,
    ) -> bool:
        for claim in claims:
            state = self._resources.get(claim.resource_key)
            if state is None or not any(
                registration.active
                and (
                    registration.principal_hash is None
                    or registration.principal_hash == principal_hash
                )
                for registration in state.registrations.values()
            ):
                return False
        return True

    def _resource_lifecycle_error(
        self,
        claims: tuple[ResourceClaim, ...],
        principal_hash: str,
    ) -> SchedulerRejected:
        unavailable = []
        for claim in claims:
            state = self._resources.get(claim.resource_key)
            if state is None or not any(
                registration.active
                and (
                    registration.principal_hash is None
                    or registration.principal_hash == principal_hash
                )
                for registration in state.registrations.values()
            ):
                unavailable.append(claim.resource_key)
        return SchedulerRejected(
            build_error(
                code=ErrorCode.RESOURCE_CONFLICT,
                message="Resource lifecycle is not active for this principal.",
                details={"resource_keys": sorted(unavailable)},
                retryable=False,
            )
        )

    def _require_registered_claims_locked(
        self,
        claims: tuple[ResourceClaim, ...],
        principal_hash: str,
    ) -> None:
        if not self._claims_are_registered_locked(claims, principal_hash):
            raise self._resource_lifecycle_error(claims, principal_hash)

    def _reject_unauthorized_waiters_locked(self) -> None:
        for waiter in tuple(self._pending):
            if self._claims_are_registered_locked(
                waiter.claims,
                waiter.request.principal_hash,
            ):
                continue
            self._remove_waiter_locked(waiter)
            waiter.error = self._resource_lifecycle_error(
                waiter.claims,
                waiter.request.principal_hash,
            )

    def _check_queue_capacity_locked(self, waiter: _Waiter) -> None:
        pending_count, owner_counts, resource_counts = self._pending_accounting_locked()
        full = (
            pending_count >= self._pending_global_max
            or owner_counts[waiter.owner] >= self._pending_owner_max
            or any(
                resource_counts[claim.resource_key] >= self._pending_resource_max
                for claim in waiter.claims
            )
        )
        if full:
            classes = sorted(
                {resource_class(claim.resource_key) for claim in waiter.claims}
            )
            raise SchedulerRejected(
                build_error(
                    code=ErrorCode.RESOURCE_QUEUE_FULL,
                    message="Scheduler pending queue limit was reached.",
                    details={"resource_classes": classes, "retry_after_ms": 0},
                )
            )

    def _pending_accounting_locked(
        self,
    ) -> tuple[int, Counter[OwnerKey], Counter[str]]:
        owner_counts: Counter[OwnerKey] = Counter()
        resource_counts: Counter[str] = Counter()
        for item in self._pending:
            owner_counts[item.owner] += 1
            resource_counts.update(claim.resource_key for claim in item.claims)
        for item in self._physical_pending:
            owner_counts[item.owner] += 1
            resource_counts[item.desktop_resource_key] += 1
        return (
            len(self._pending) + len(self._physical_pending),
            owner_counts,
            resource_counts,
        )

    def _check_physical_capacity_locked(
        self,
        lease: _Lease,
        request: PhysicalInputAcquire,
    ) -> None:
        if any(
            pending.lease_id == lease.lease_id for pending in self._physical_pending
        ) or any(
            binding.lease_id == lease.lease_id
            for binding in self._physical_tokens.values()
        ):
            raise SchedulerRejected(
                build_error(
                    code=ErrorCode.RESOURCE_BUSY,
                    message=(
                        "Lease already has a pending or active physical-input token."
                    ),
                    details={"resource_classes": ["desktop"]},
                )
            )

        pending_count, owner_counts, resource_counts = self._pending_accounting_locked()
        if (
            pending_count >= self._pending_global_max
            or owner_counts[lease.owner] >= self._pending_owner_max
            or resource_counts[request.desktop_resource_key]
            >= self._pending_resource_max
        ):
            raise SchedulerRejected(
                build_error(
                    code=ErrorCode.RESOURCE_QUEUE_FULL,
                    message="Scheduler physical-input pending limit was reached.",
                    details={
                        "resource_classes": ["desktop"],
                        "retry_after_ms": 0,
                    },
                )
            )

    def _dispatch_locked(self) -> None:
        while self._pending:
            progressed = False
            for owner in tuple(self._owner_rotation):
                waiter = next(
                    (item for item in self._pending if item.owner == owner),
                    None,
                )
                if waiter is None:
                    self._remove_owner_locked(owner)
                    progressed = True
                    break
                now = self._clock.monotonic_ns()
                if waiter.cancellation_reason is not None:
                    self._remove_waiter_locked(waiter)
                    waiter.error = SchedulerCancelled(
                        waiter.request.cancellation_id,
                        waiter.cancellation_reason,
                    )
                    self._rotate_owner_locked(owner)
                    progressed = True
                    break
                if now >= waiter.request.absolute_deadline_monotonic_ns:
                    self._remove_waiter_locked(waiter)
                    waiter.error = self._deadline_error(
                        started_at_ns=waiter.enqueued_at_ns,
                        deadline_ns=waiter.request.absolute_deadline_monotonic_ns,
                        now_ns=now,
                    )
                    self._rotate_owner_locked(owner)
                    progressed = True
                    break
                if not self._claims_are_registered_locked(
                    waiter.claims,
                    waiter.request.principal_hash,
                ):
                    self._remove_waiter_locked(waiter)
                    waiter.error = self._resource_lifecycle_error(
                        waiter.claims,
                        waiter.request.principal_hash,
                    )
                    self._rotate_owner_locked(owner)
                    progressed = True
                    break
                if not self._can_grant_locked(waiter):
                    continue
                self._remove_waiter_locked(waiter)
                try:
                    waiter.grant = self._grant_locked(waiter)
                except SchedulerRejected as exc:
                    waiter.error = exc
                self._rotate_owner_locked(owner)
                progressed = True
                break
            if not progressed:
                break
            self._condition.notify_all()

    def _can_grant_locked(self, waiter: _Waiter) -> bool:
        earlier_owner_work = any(
            item.owner == waiter.owner and item.sequence < waiter.sequence
            for item in self._pending
        )
        if earlier_owner_work:
            return False
        for claim in waiter.claims:
            state = self._state_locked(claim.resource_key)
            if claim.mode == LeaseMode.READ:
                if state.writer is not None:
                    return False
            elif state.writer is not None or state.readers:
                return False
            for earlier in self._pending:
                if earlier.sequence >= waiter.sequence:
                    continue
                previous = next(
                    (
                        item
                        for item in earlier.claims
                        if item.resource_key == claim.resource_key
                    ),
                    None,
                )
                if previous is None:
                    continue
                if claim.mode != previous.mode:
                    return False
                if claim.mode == LeaseMode.WRITE and {
                    item.resource_key for item in waiter.claims
                } != {item.resource_key for item in earlier.claims}:
                    return False
        return True

    def _grant_locked(self, waiter: _Waiter) -> LeaseGrant:
        epochs: list[LeaseEpoch] = []
        for claim in waiter.claims:
            state = self._state_locked(claim.resource_key)
            if claim.epoch_policy == EpochPolicy.EQUAL:
                expected = int(claim.expected_epoch)
                if expected != state.epoch:
                    raise SchedulerRejected(
                        build_error(
                            code=ErrorCode.STATE_STALE,
                            message="Resource epoch no longer matches the observation.",
                            details={
                                "resource_key": claim.resource_key,
                                "state_epoch": expected,
                                "current_epoch": state.epoch,
                            },
                        )
                    )
            epochs.append(
                LeaseEpoch(
                    resource_key=claim.resource_key,
                    mode=claim.mode,
                    epoch=state.epoch,
                )
            )
        lease_id = self._new_lease_id_locked()
        granted_at = max(1, self._clock.monotonic_ns())
        lease = _Lease(
            lease_id=lease_id,
            request=waiter.request,
            owner=waiter.owner,
            claims=waiter.claims,
            granted_at_ns=granted_at,
        )
        for claim in waiter.claims:
            state = self._state_locked(claim.resource_key)
            if claim.mode == LeaseMode.READ:
                state.readers.add(lease_id)
            else:
                state.writer = lease_id
        self._leases[lease_id] = lease
        return LeaseGrant(
            contract_version=1,
            lease_id=lease_id,
            granted_at_monotonic_ns=granted_at,
            epochs=epochs,
        )

    def _release_lease(
        self,
        release: LeaseRelease,
        *,
        cleanup_deadline_ns: int | None,
    ) -> None:
        with self._condition:
            lease = self._active_lease_locked(release.lease_id)
            lease.releasing = True
            for pending in self._physical_pending:
                if pending.lease_id == lease.lease_id:
                    if pending.cancellation_reason is None:
                        pending.cancellation_reason = "owner_cleanup"
                    pending.bridge.cancel()
            bindings = [
                binding
                for binding in self._physical_tokens.values()
                if binding.lease_id == lease.lease_id
                and not binding.releasing
            ]
            for binding in bindings:
                binding.releasing = True
        for binding in bindings:
            cleanup = self._release_physical_binding(
                binding,
                cleanup_deadline_ns=cleanup_deadline_ns,
            )
            with self._condition:
                binding.cleanup = cleanup
                if cleanup is not None:
                    self._cleanup_counts[cleanup.status] += 1
                self._physical_tokens.pop(binding.session.token.token_id, None)
                self._condition.notify_all()
        with self._condition:
            while any(
                binding.lease_id == release.lease_id
                for binding in self._physical_tokens.values()
            ):
                self._condition.wait(timeout=self._wait_poll_seconds)
            lease = self._leases.pop(release.lease_id, None)
            if lease is None:
                raise SchedulerLeaseError("lease disappeared during release")
            for claim in lease.claims:
                state = self._state_locked(claim.resource_key)
                if claim.mode == LeaseMode.READ:
                    state.readers.discard(lease.lease_id)
                elif state.writer == lease.lease_id:
                    state.writer = None
                self._cleanup_resource_if_retired_locked(claim.resource_key)
            self._cleanup_counts[release.cleanup_status] += 1
            self._dispatch_locked()
            self._condition.notify_all()

    def _release_physical_binding(
        self,
        binding: _PhysicalBinding,
        *,
        cleanup_deadline_ns: int | None,
    ) -> CleanupResult | None:
        try:
            self._physical_input.validate(binding.session)
        except PhysicalInputTokenError:
            return binding.cleanup
        deadline = cleanup_deadline_ns
        if deadline is None:
            deadline = self._physical_input.clock() + DEFAULT_CLEANUP_TIMEOUT_NS
        try:
            return binding.session.release(deadline)
        except PhysicalInputTokenError:
            return binding.cleanup
        except PhysicalInputError:
            return CleanupResult(
                status=CleanupStatus.UNKNOWN,
                released_buttons=[],
                released_keys=[],
                attempted=True,
                error_category="release_unknown",
            )

    def _active_lease_locked(self, lease_id: str) -> _Lease:
        lease = self._leases.get(lease_id)
        if lease is None or lease.releasing:
            raise SchedulerLeaseError("lease is stale, unknown, or releasing")
        return lease

    @staticmethod
    def _validate_physical_claim(lease: _Lease, desktop_key: str) -> None:
        try:
            kind = resource_class(desktop_key)
        except ValueError as exc:
            raise SchedulerLeaseError("physical-input key is not canonical") from exc
        if kind != "desktop":
            raise SchedulerLeaseError("physical input requires a desktop resource")
        claim = next(
            (item for item in lease.claims if item.resource_key == desktop_key),
            None,
        )
        if claim is None or claim.mode != LeaseMode.WRITE or not claim.mutation:
            raise SchedulerLeaseError(
                "physical input requires the lease's mutating desktop write claim"
            )

    def _state_locked(self, key: str) -> _ResourceState:
        state = self._resources.get(key)
        if state is None:
            raise SchedulerLeaseError("resource is not registered")
        return state

    def _cleanup_resource_if_retired_locked(self, key: str) -> None:
        state = self._resources.get(key)
        if (
            state is not None
            and not state.registrations
            and not state.readers
            and state.writer is None
        ):
            del self._resources[key]

    def _new_lease_id_locked(self) -> str:
        for _ in range(10):
            value = self._lease_id_factory()
            if not isinstance(value, str) or not 1 <= len(value) <= 128:
                raise SchedulerLeaseError("lease ID factory returned an invalid value")
            if value not in self._leases:
                return value
        raise SchedulerLeaseError("lease ID factory repeatedly returned duplicates")

    def _remove_waiter_locked(self, waiter: _Waiter) -> None:
        if waiter in self._pending:
            self._pending.remove(waiter)
        if not any(item.owner == waiter.owner for item in self._pending):
            self._remove_owner_locked(waiter.owner)

    def _remove_owner_locked(self, owner: OwnerKey) -> None:
        try:
            self._owner_rotation.remove(owner)
        except ValueError:
            pass

    def _rotate_owner_locked(self, owner: OwnerKey) -> None:
        self._remove_owner_locked(owner)
        if any(item.owner == owner for item in self._pending):
            self._owner_rotation.append(owner)

    def _remember_cancellation_locked(self, cancellation_id: str, reason: str) -> None:
        if cancellation_id not in self._cancelled:
            self._cancelled_order.append(cancellation_id)
        self._cancelled[cancellation_id] = reason
        maximum = max(32, self._pending_global_max * 2)
        while len(self._cancelled_order) > maximum:
            expired = self._cancelled_order.popleft()
            self._cancelled.pop(expired, None)

    def _consume_cancellation_locked(self, cancellation_id: str) -> str | None:
        reason = self._cancelled.pop(cancellation_id, None)
        if reason is not None:
            try:
                self._cancelled_order.remove(cancellation_id)
            except ValueError:
                pass
        return reason

    def _raise_physical_acquire_error(
        self,
        exc: PhysicalInputError,
        *,
        request: PhysicalInputAcquire,
        started_at_ns: int,
        cancellation: Cancellation,
        cancellation_reason: str | None,
    ) -> None:
        if isinstance(exc, PhysicalInputCancelled):
            raise SchedulerCancelled(
                cancellation.cancellation_id,
                cancellation_reason or "client",
            ) from exc
        if isinstance(exc, PhysicalInputDeadlineExceeded):
            raise self._deadline_error(
                started_at_ns=started_at_ns,
                deadline_ns=request.absolute_deadline_monotonic_ns,
                now_ns=self._clock.monotonic_ns(),
            ) from exc
        if isinstance(exc, PhysicalInputUnavailable):
            raise SchedulerRejected(
                build_error(
                    code=ErrorCode.DESKTOP_UNAVAILABLE,
                    message="Physical input is unavailable for this desktop.",
                    details={"backend_category": "physical_input"},
                )
            ) from exc
        raise SchedulerLeaseError("physical-input acquisition failed") from exc

    @staticmethod
    def _deadline_error(
        *,
        started_at_ns: int,
        deadline_ns: int,
        now_ns: int,
    ) -> SchedulerRejected:
        return SchedulerRejected(
            build_error(
                code=ErrorCode.DEADLINE_EXCEEDED,
                message="Scheduler deadline elapsed before dispatch.",
                details={
                    "elapsed_ms": _bounded_ms(now_ns - started_at_ns),
                    "deadline_ms": _bounded_ms(deadline_ns - started_at_ns),
                },
                retryable=True,
            )
        )


__all__ = [
    "BoundedResourceScheduler",
    "SchedulerCancelled",
    "SchedulerClosed",
    "SchedulerError",
    "SchedulerLeaseError",
    "SchedulerRejected",
    "SchedulerResourceCapacityError",
    "SchedulerSnapshot",
]
