"""Runtime-checkable Phase 1 module seams.

Blocking operations are deliberately synchronous for the service's FastAPI
thread-pool topology.  Live/native request messages carry absolute deadlines
and cancellation identities.
"""

from __future__ import annotations

from typing import Protocol, runtime_checkable

from .actions import ActionTransactionRequest
from .adapters import (
    AdapterCapabilities,
    AdapterCaptureRequest,
    AdapterCaptureResult,
    AdapterCursorRequest,
    AdapterCursorResult,
    AdapterDispatchResult,
    AdapterEnumerateRootsRequest,
    AdapterEnumerateRootsResult,
    AdapterGeometryRequest,
    AdapterGeometryResult,
    AdapterKeyboardRequest,
    AdapterKeyboardResult,
    AdapterPointerRequest,
    AdapterReadEvidenceRequest,
    AdapterReadEvidenceResult,
    AdapterReleaseInputRequest,
    AdapterReleaseInputResult,
    AdapterSemanticDispatchRequest,
    AdapterSemanticDispatchResult,
    AdapterSemanticObserveRequest,
    AdapterSemanticObserveResult,
    AdapterSemanticResolveRequest,
    AdapterSemanticResolveResult,
    AdapterWindowRequest,
    AdapterWindowResult,
    AdapterVisualPreflightRequest,
    AdapterVisualPreflightResult,
)
from .execution import (
    CoordinatorExecutionResult,
    ReconcileResult,
    RequestContext,
    TransactionExecutionPlan,
)
from .health import (
    AccessibilityCapabilitiesData,
    HealthComponent,
    ReadyData,
    VisualCapabilitiesData,
)
from .idempotency import (
    IdempotencyCompleteUpdate,
    IdempotencyExpireRequest,
    IdempotencyJoinRequest,
    IdempotencyRecord,
    IdempotencyReserveRequest,
    IdempotencyReserveResult,
    IdempotencyRunningUpdate,
)
from .observability import AuditEvent
from .outcomes import CleanupResult
from .roots import (
    RootDiscoveryBatch,
    RootListData,
    RootObservationUpdate,
    RootQuery,
)
from .scalars import RootId
from .scheduler import (
    EpochAdvanceRequest,
    EpochAdvanceResult,
    LeaseGrant,
    LeaseRelease,
    LeaseRequest,
    PhysicalInputAcquire,
    PhysicalInputRelease,
    PhysicalInputToken,
    ResourceAdmissionSnapshot,
    SchedulerCancellation,
)
from .stores import (
    RootRecord,
    StateEvictionEvent,
    StateRelationPut,
    StateRetentionHold,
    StateRetentionRelease,
    StateStoreGet,
    StateStoreGetResult,
    StateStorePut,
)
from .workers import AxRequestEnvelope, AxResponseEnvelope


@runtime_checkable
class Clock(Protocol):
    def monotonic_ns(self) -> int: ...

    def wall_timestamp(self) -> str: ...


@runtime_checkable
class Cancellation(Protocol):
    @property
    def cancellation_id(self) -> str: ...

    def is_cancelled(self) -> bool: ...

    def checkpoint(self, absolute_deadline_monotonic_ns: int) -> None: ...


@runtime_checkable
class RootRegistry(Protocol):
    def reconcile(
        self,
        discovery: RootDiscoveryBatch,
        absolute_deadline_monotonic_ns: int,
        cancellation: Cancellation,
    ) -> tuple[RootRecord, ...]: ...

    def lookup(self, root_id: RootId, principal_hash: str) -> RootRecord | None: ...

    def query(self, query: RootQuery, principal_hash: str) -> RootListData: ...

    def note_observed(self, update: RootObservationUpdate) -> bool: ...

    def retire(
        self,
        root_id: RootId,
        principal_hash: str,
        absolute_deadline_monotonic_ns: int,
        cancellation: Cancellation,
    ) -> RootRecord | None: ...

    def readiness(self) -> HealthComponent: ...


@runtime_checkable
class SemanticStateStore(Protocol):
    def get(self, request: StateStoreGet) -> StateStoreGetResult: ...

    def put(self, request: StateStorePut) -> None: ...

    def put_relation(self, request: StateRelationPut) -> None: ...

    def hold_retention(self, request: StateRetentionHold) -> None: ...

    def release_retention(self, request: StateRetentionRelease) -> None: ...

    def evict(self, event: StateEvictionEvent) -> None: ...


@runtime_checkable
class VisualStateStore(Protocol):
    def get(self, request: StateStoreGet) -> StateStoreGetResult: ...

    def put(self, request: StateStorePut) -> None: ...

    def put_relation(self, request: StateRelationPut) -> None: ...

    def hold_retention(self, request: StateRetentionHold) -> None: ...

    def release_retention(self, request: StateRetentionRelease) -> None: ...

    def evict(self, event: StateEvictionEvent) -> None: ...


@runtime_checkable
class ResourceScheduler(Protocol):
    def register_resource(
        self,
        resource_key: str,
        lifecycle_id: str,
        principal_hash: str | None = None,
    ) -> None: ...

    def suspend_resource(self, resource_key: str, lifecycle_id: str) -> bool: ...

    def retire_resource(self, resource_key: str, lifecycle_id: str) -> bool: ...

    def inspect_resource_binding(
        self,
        resource_key: str,
        principal_hash: str,
    ) -> ResourceAdmissionSnapshot | None: ...

    def acquire(self, request: LeaseRequest, cancellation: Cancellation) -> LeaseGrant: ...

    def advance_epoch(self, request: EpochAdvanceRequest) -> EpochAdvanceResult: ...

    def ensure_epoch_advance(
        self,
        request: EpochAdvanceRequest,
    ) -> EpochAdvanceResult:
        """Authoritatively resolve the same idempotent marker after response loss."""

        ...

    def release(self, release: LeaseRelease) -> None: ...

    def cancel(self, cancellation: SchedulerCancellation) -> None: ...

    def acquire_physical_token(
        self,
        request: PhysicalInputAcquire,
        cancellation: Cancellation,
    ) -> PhysicalInputToken: ...

    def release_physical_token(self, release: PhysicalInputRelease) -> CleanupResult: ...


@runtime_checkable
class Reconciler(Protocol):
    def reconcile(
        self,
        context: RequestContext,
        request: ActionTransactionRequest,
    ) -> ReconcileResult: ...


@runtime_checkable
class Coordinator(Protocol):
    def execute(
        self,
        plan: TransactionExecutionPlan,
        cancellation: Cancellation,
    ) -> CoordinatorExecutionResult: ...


@runtime_checkable
class IdempotencyStore(Protocol):
    def reserve(self, request: IdempotencyReserveRequest) -> IdempotencyReserveResult: ...

    def join(self, request: IdempotencyJoinRequest) -> IdempotencyRecord: ...

    def mark_running(self, update: IdempotencyRunningUpdate) -> IdempotencyRecord: ...

    def complete(self, update: IdempotencyCompleteUpdate) -> IdempotencyRecord: ...

    def replay(self, reservation_id: str) -> IdempotencyRecord | None: ...

    def expire(self, request: IdempotencyExpireRequest) -> int: ...


@runtime_checkable
class VisualAdapter(Protocol):
    def capabilities(self) -> AdapterCapabilities: ...

    def capture(self, request: AdapterCaptureRequest) -> AdapterCaptureResult: ...

    def get_screen_geometry(self, request: AdapterGeometryRequest) -> AdapterGeometryResult: ...

    def get_system_cursor_position(self, request: AdapterCursorRequest) -> AdapterCursorResult: ...

    def preflight_visual(
        self, request: AdapterVisualPreflightRequest
    ) -> AdapterVisualPreflightResult: ...

    def enumerate_roots(self, request: AdapterEnumerateRootsRequest) -> AdapterEnumerateRootsResult: ...

    def observe_semantic(self, request: AdapterSemanticObserveRequest) -> AdapterSemanticObserveResult: ...

    def resolve_semantic_target(self, request: AdapterSemanticResolveRequest) -> AdapterSemanticResolveResult: ...

    def dispatch_semantic(self, request: AdapterSemanticDispatchRequest) -> AdapterSemanticDispatchResult: ...

    def dispatch_pointer(self, request: AdapterPointerRequest) -> AdapterDispatchResult: ...

    def dispatch_keyboard(self, request: AdapterKeyboardRequest) -> AdapterKeyboardResult: ...

    def read_dispatch_evidence(self, request: AdapterReadEvidenceRequest) -> AdapterReadEvidenceResult: ...

    def manage_window(self, request: AdapterWindowRequest) -> AdapterWindowResult: ...

    def release_held_input(self, request: AdapterReleaseInputRequest) -> AdapterReleaseInputResult: ...


@runtime_checkable
class SemanticWorkerClient(Protocol):
    def send(self, request: AxRequestEnvelope) -> AxResponseEnvelope: ...


@runtime_checkable
class AuditSink(Protocol):
    def append(self, event: AuditEvent) -> None: ...


@runtime_checkable
class CapabilityAggregator(Protocol):
    def readiness(self) -> ReadyData: ...

    def semantic_capabilities(self) -> AccessibilityCapabilitiesData: ...

    def visual_capabilities(self) -> VisualCapabilitiesData: ...
