"""Bounded immutable semantic and visual observation stores."""

from __future__ import annotations

import json
import threading
from collections import Counter, OrderedDict, deque
from collections.abc import Callable, Iterable, Sequence
from contextlib import contextmanager
from dataclasses import dataclass
from datetime import datetime, timezone
from typing import Generic, TypeVar

from computer_controller.contracts.base import UNSET, UnsetType, wire_value
from computer_controller.contracts.config import RuntimeConfig
from computer_controller.contracts.protocols import Clock
from computer_controller.contracts.scalars import Lane
from computer_controller.contracts.states import (
    ArtifactPayload,
    ProtectedFieldState,
    RootScope,
)
from computer_controller.contracts.stores import (
    NativeLookOwner,
    SemanticStateRecord,
    StateEvictionEvent,
    StateEvictionReason,
    StateFound,
    StateMissing,
    StateMissingReason,
    StateRecord,
    StateRelationPut,
    StateRelationRecord,
    StateRetentionHold,
    StateRetentionRelease,
    StateStoreGet,
    StateStoreGetResult,
    StateStorePut,
    VisualStateRecord,
)


_BOOKKEEPING_BYTES = 256
_TOMBSTONE_MINIMUM = 32
_EVENT_MINIMUM = 32
_UNIX_EPOCH = datetime(1970, 1, 1, tzinfo=timezone.utc)


class StateStoreError(RuntimeError):
    """Base class for deterministic state-store refusals."""


class StateStoreValidationError(StateStoreError):
    """A complete record violates store-owned invariants."""


class StateTooLargeError(StateStoreError):
    def __init__(self, estimated_bytes: int, byte_capacity: int) -> None:
        super().__init__(
            f"state requires {estimated_bytes} bytes; store limit is {byte_capacity}"
        )
        self.estimated_bytes = estimated_bytes
        self.byte_capacity = byte_capacity


class StateStoreCapacityError(StateStoreError):
    """Active retention holds prevent an otherwise valid insertion."""


class StateConflictError(StateStoreError):
    """An immutable ID was reused for different content."""


class StateRelationError(StateStoreError):
    """A successor relation violates lane or lineage ownership."""


class StateRetentionError(StateStoreError):
    """A retention hold cannot be established safely."""


class StateRetentionUnavailable(StateRetentionError):
    """The requested state disappeared before its hold was established."""

    def __init__(self, reason: StateMissingReason) -> None:
        if reason not in {
            StateMissingReason.NOT_FOUND,
            StateMissingReason.EXPIRED,
            StateMissingReason.EVICTED,
        }:
            raise ValueError("retention unavailability reason is not ownership-safe")
        super().__init__(f"cannot hold unavailable state: {reason.value}")
        self.reason = reason


@dataclass(frozen=True)
class StateStoreLimits:
    ttl_ms: int
    global_count: int
    bytes_max: int
    per_root_count: int | None = None
    nodes_max: int | None = None
    depth_max: int | None = None
    native_looks_max: int | None = None
    native_look_ttl_ms: int | None = None
    relations_max: int | None = None
    retention_holds_max: int | None = None

    def __post_init__(self) -> None:
        positive = (self.ttl_ms, self.global_count, self.bytes_max)
        if any(value < 1 for value in positive):
            raise ValueError("state-store limits must be positive")
        optional_positive = (
            self.per_root_count,
            self.nodes_max,
            self.depth_max,
            self.native_looks_max,
            self.native_look_ttl_ms,
            self.relations_max,
            self.retention_holds_max,
        )
        if any(value is not None and value < 1 for value in optional_positive):
            raise ValueError("optional state-store limits must be positive")
        if (self.native_looks_max is None) != (
            self.native_look_ttl_ms is None
        ):
            raise ValueError("native-look count and TTL must be configured together")


@dataclass(frozen=True)
class StateStoreDiagnostics:
    lane: Lane
    entries: int
    bytes_used: int
    count_capacity: int
    byte_capacity: int
    held_states: int
    retention_holds: int
    relations: int
    relation_capacity: int
    native_looks: int
    native_look_capacity: int
    eviction_counts: tuple[tuple[str, int], ...]
    native_release_count: int
    callback_failure_count: int
    dropped_event_count: int
    underreported_size_count: int


@dataclass
class _Entry:
    record: StateRecord
    accounted_bytes: int
    inserted_order: int
    expires_monotonic_ns: int
    native_release: NativeLookOwner | None
    native_look_available: bool
    pending_eviction: StateEvictionReason | None = None


@dataclass(frozen=True)
class _Tombstone:
    principal_hash: str
    service_instance_id: str
    reason: StateMissingReason


@dataclass(frozen=True)
class _LookEntry:
    owner: NativeLookOwner
    state_id: str
    inserted_order: int
    expires_monotonic_ns: int


R = TypeVar("R", SemanticStateRecord, VisualStateRecord)
ActionabilityResolver = Callable[[StateRecord], Sequence[str]]
RootValidator = Callable[[str, str, int], bool]
EvictionCallback = Callable[[StateEvictionEvent], None]
NativeReleaseCallback = Callable[[NativeLookOwner], None]


class BoundedStateStore(Generic[R]):
    """One lane's atomic, immutable, independently bounded state store."""

    def __init__(
        self,
        *,
        lane: Lane,
        record_type: type[R],
        service_instance_id: str,
        clock: Clock,
        limits: StateStoreLimits,
        root_validator: RootValidator | None = None,
        actionability_resolver: ActionabilityResolver | None = None,
        on_eviction: EvictionCallback | None = None,
        release_native_look: NativeReleaseCallback | None = None,
        expose_ownership_diagnostics: bool = False,
    ) -> None:
        if lane == Lane.SEMANTIC and record_type is not SemanticStateRecord:
            raise ValueError("semantic stores require SemanticStateRecord")
        if lane == Lane.VISUAL and record_type is not VisualStateRecord:
            raise ValueError("visual stores require VisualStateRecord")
        if lane == Lane.VISUAL and any(
            value is not None
            for value in (
                limits.per_root_count,
                limits.nodes_max,
                limits.depth_max,
                limits.native_looks_max,
                limits.native_look_ttl_ms,
            )
        ):
            raise ValueError("semantic-only limits cannot be set on a visual store")

        self._lane = lane
        self._record_type = record_type
        self._service_instance_id = service_instance_id
        self._clock = clock
        self._limits = limits
        self._relation_capacity = limits.relations_max or limits.global_count * 4
        self._retention_hold_capacity = (
            limits.retention_holds_max or limits.global_count * 8
        )
        self._root_validator = root_validator
        self._actionability_resolver = actionability_resolver
        self._on_eviction = on_eviction
        self._release_native_look = release_native_look
        self._expose_ownership_diagnostics = expose_ownership_diagnostics
        self._entries: dict[str, _Entry] = {}
        self._tombstones: OrderedDict[str, _Tombstone] = OrderedDict()
        self._relations: dict[tuple[str, str], StateRelationRecord] = {}
        self._holds: dict[str, StateRetentionHold] = {}
        self._hold_ids_by_state: dict[str, set[str]] = {}
        self._looks: dict[tuple[object, ...], _LookEntry] = {}
        self._events: deque[StateEvictionEvent] = deque(
            maxlen=max(_EVENT_MINIMUM, limits.global_count * 2)
        )
        self._sequence = 0
        self._bytes_used = 0
        self._eviction_counts: Counter[StateEvictionReason] = Counter()
        self._native_release_count = 0
        self._callback_failure_count = 0
        self._underreported_size_count = 0
        self._dropped_event_count = 0
        self._lock = threading.RLock()

    @property
    def lane(self) -> Lane:
        return self._lane

    @property
    def service_instance_id(self) -> str:
        return self._service_instance_id

    def put(self, request: StateStorePut) -> None:
        record = self._copy_and_validate_record(request.record)
        native_release = self._validate_native_release(
            record,
            request.native_release_on_eviction,
        )
        accounted_bytes = estimate_state_bytes(record)
        if record.estimated_bytes < accounted_bytes:
            underreported = True
        else:
            accounted_bytes = record.estimated_bytes
            underreported = False
        if accounted_bytes > self._limits.bytes_max:
            raise StateTooLargeError(accounted_bytes, self._limits.bytes_max)

        now_ns = self._clock.monotonic_ns()
        now_wall_ns = _timestamp_ns(self._clock.wall_timestamp())
        expires_ns = self._validate_timestamps(record, now_ns, now_wall_ns)
        state_id = record.header.state_id
        events: list[StateEvictionEvent] = []
        releases: list[NativeLookOwner] = []
        idempotent = False

        with self._callback_batch(events, releases), self._lock:
            self._cleanup_locked(now_ns, events, releases)
            existing = self._entries.get(state_id)
            if existing is not None:
                if existing.record == record:
                    idempotent = True
                else:
                    raise StateConflictError(
                        "state_id already identifies different immutable content"
                    )
            elif state_id in self._tombstones:
                raise StateConflictError("an evicted state_id cannot be reused")
            else:
                self._validate_predecessors_locked(record)
                self._validate_new_native_look_locked(state_id, native_release)
                eviction_plan = self._plan_insert_evictions_locked(
                    record,
                    accounted_bytes,
                )
                for evicted_state_id, reason in eviction_plan:
                    self._evict_state_locked(
                        evicted_state_id,
                        reason,
                        events,
                        releases,
                    )

                self._sequence += 1
                entry = _Entry(
                    record=record,
                    accounted_bytes=accounted_bytes,
                    inserted_order=self._sequence,
                    expires_monotonic_ns=expires_ns,
                    native_release=native_release,
                    native_look_available=native_release is not None,
                )
                self._entries[state_id] = entry
                self._bytes_used += accounted_bytes
                if underreported:
                    self._underreported_size_count += 1
                if native_release is not None:
                    self._register_native_look_locked(
                        entry,
                        now_ns,
                        releases,
                    )

        if idempotent:
            return

    def get(self, request: StateStoreGet) -> StateStoreGetResult:
        events: list[StateEvictionEvent] = []
        releases: list[NativeLookOwner] = []
        now_ns = self._clock.monotonic_ns()
        record: StateRecord | None = None
        local_reasons: list[str] = []

        with self._callback_batch(events, releases), self._lock:
            self._cleanup_locked(now_ns, events, releases)
            entry = self._entries.get(request.state_id)
            hold = (
                None
                if isinstance(request.retention_hold_id, UnsetType)
                else self._holds.get(request.retention_hold_id)
            )
            held_for_request = bool(
                hold is not None and hold.state_id == request.state_id
            )
            if (
                not isinstance(request.retention_hold_id, UnsetType)
                and not held_for_request
            ):
                result = StateMissing(
                    found=False,
                    reason=StateMissingReason.NOT_FOUND,
                )
            elif entry is None:
                result = self._missing_result_locked(request)
            elif entry.record.principal_hash != request.principal_hash:
                result = StateMissing(
                    found=False,
                    reason=(
                        StateMissingReason.WRONG_PRINCIPAL
                        if self._expose_ownership_diagnostics
                        else StateMissingReason.NOT_FOUND
                    ),
                )
            elif entry.record.header.service_instance_id != self._service_instance_id:
                result = StateMissing(
                    found=False,
                    reason=StateMissingReason.WRONG_SERVICE,
                )
            elif now_ns >= entry.expires_monotonic_ns and not held_for_request:
                result = StateMissing(
                    found=False,
                    reason=StateMissingReason.EXPIRED,
                )
            elif entry.pending_eviction is not None and not held_for_request:
                result = StateMissing(
                    found=False,
                    reason=StateMissingReason.EVICTED,
                )
            else:
                record = entry.record
                if entry.native_release is not None and not entry.native_look_available:
                    local_reasons.append("native_look_stale")
                result = None

        if result is not None:
            return result
        assert record is not None
        if self._actionability_resolver is not None:
            local_reasons.extend(self._actionability_resolver(record))
        reasons = _bounded_reasons(local_reasons)
        return StateFound(
            found=True,
            record=record,
            readable=True,
            actionable=not reasons,
            invalidation_reasons=reasons,
        )

    def put_relation(self, request: StateRelationPut) -> None:
        relation = _validated_copy(request.relation)
        events: list[StateEvictionEvent] = []
        releases: list[NativeLookOwner] = []
        try:
            with self._lock:
                now_ns = self._clock.monotonic_ns()
                self._cleanup_locked(now_ns, events, releases)
                predecessor = self._entries.get(relation.predecessor_state_id)
                successor = self._entries.get(relation.successor_state_id)
                hold = (
                    None
                    if isinstance(
                        request.predecessor_retention_hold_id,
                        UnsetType,
                    )
                    else self._holds.get(request.predecessor_retention_hold_id)
                )
                predecessor_held = bool(
                    hold is not None
                    and hold.state_id == relation.predecessor_state_id
                )
                if (
                    not isinstance(
                        request.predecessor_retention_hold_id,
                        UnsetType,
                    )
                    and not predecessor_held
                ):
                    raise StateRelationError(
                        "predecessor retention hold is not active"
                    )
                if (
                    predecessor is None
                    or successor is None
                    or (
                        predecessor.pending_eviction is not None
                        and not predecessor_held
                    )
                    or successor.pending_eviction is not None
                    or (
                        now_ns >= predecessor.expires_monotonic_ns
                        and not predecessor_held
                    )
                    or now_ns >= successor.expires_monotonic_ns
                ):
                    raise StateRelationError(
                        "both relation endpoints must be retained"
                    )
                self._validate_lineage_pair(
                    predecessor.record,
                    successor.record,
                    relation.lane,
                )
                declared_predecessor = successor.record.predecessor_state_id
                if (
                    not isinstance(declared_predecessor, UnsetType)
                    and declared_predecessor != relation.predecessor_state_id
                ):
                    raise StateRelationError(
                        "relation disagrees with successor predecessor_state_id"
                    )
                key = (
                    relation.predecessor_state_id,
                    relation.successor_state_id,
                )
                existing = self._relations.get(key)
                if existing is not None and existing != relation:
                    raise StateConflictError(
                        "an immutable state relation was replaced with different content"
                    )
                if (
                    existing is None
                    and len(self._relations) >= self._relation_capacity
                ):
                    raise StateStoreCapacityError("state relation capacity is full")
                self._relations[key] = relation
        finally:
            self._publish_callbacks(events, releases)

    def hold_retention(self, request: StateRetentionHold) -> None:
        events: list[StateEvictionEvent] = []
        releases: list[NativeLookOwner] = []
        now_ns = self._clock.monotonic_ns()
        with self._callback_batch(events, releases), self._lock:
            self._cleanup_locked(now_ns, events, releases)
            existing = self._holds.get(request.hold_id)
            if existing is not None:
                if existing == request:
                    return
                raise StateRetentionError("hold_id is already bound to another state")
            entry = self._entries.get(request.state_id)
            if entry is None:
                tombstone = self._tombstones.get(request.state_id)
                reason = (
                    tombstone.reason
                    if tombstone is not None
                    and tombstone.reason
                    in {StateMissingReason.EXPIRED, StateMissingReason.EVICTED}
                    else StateMissingReason.NOT_FOUND
                )
                raise StateRetentionUnavailable(reason)
            if now_ns >= entry.expires_monotonic_ns:
                raise StateRetentionUnavailable(StateMissingReason.EXPIRED)
            if entry.pending_eviction is not None:
                reason = (
                    StateMissingReason.EXPIRED
                    if entry.pending_eviction == StateEvictionReason.EXPIRED
                    else StateMissingReason.EVICTED
                )
                raise StateRetentionUnavailable(reason)
            if len(self._holds) >= self._retention_hold_capacity:
                raise StateStoreCapacityError("state retention hold capacity is full")
            copied = _validated_copy(request)
            self._holds[copied.hold_id] = copied
            self._hold_ids_by_state.setdefault(copied.state_id, set()).add(
                copied.hold_id
            )

    def release_retention(self, request: StateRetentionRelease) -> None:
        events: list[StateEvictionEvent] = []
        releases: list[NativeLookOwner] = []
        with self._lock:
            hold = self._holds.pop(request.hold_id, None)
            if hold is None:
                return
            state_holds = self._hold_ids_by_state.get(hold.state_id)
            if state_holds is not None:
                state_holds.discard(hold.hold_id)
                if not state_holds:
                    del self._hold_ids_by_state[hold.state_id]
            entry = self._entries.get(hold.state_id)
            if entry is not None and not self._is_held_locked(hold.state_id):
                now_ns = self._clock.monotonic_ns()
                reason = entry.pending_eviction
                if reason is None and now_ns >= entry.expires_monotonic_ns:
                    reason = StateEvictionReason.EXPIRED
                if reason is not None:
                    self._evict_state_locked(
                        hold.state_id,
                        reason,
                        events,
                        releases,
                    )
        self._publish_callbacks(events, releases)

    def release_cancellation(self, cancellation_id: str) -> None:
        with self._lock:
            hold_ids = sorted(
                hold_id
                for hold_id, hold in self._holds.items()
                if hold.cancellation_id == cancellation_id
            )
        for hold_id in hold_ids:
            self.release_retention(StateRetentionRelease(hold_id=hold_id))

    def evict(self, event: StateEvictionEvent) -> None:
        if event.lane != self._lane:
            raise StateStoreValidationError("eviction lane does not match store lane")
        events: list[StateEvictionEvent] = []
        releases: list[NativeLookOwner] = []
        with self._lock:
            entry = self._entries.get(event.state_id)
            if entry is None:
                return
            if self._is_held_locked(event.state_id):
                entry.pending_eviction = event.reason
            else:
                self._evict_state_locked(
                    event.state_id,
                    event.reason,
                    events,
                    releases,
                )
        self._publish_callbacks(events, releases)

    def evict_native_look(self, owner: NativeLookOwner, *, release: bool = True) -> bool:
        releases: list[NativeLookOwner] = []
        with self._lock:
            removed = self._evict_native_look_locked(owner, releases if release else None)
        self._publish_callbacks([], releases)
        return removed

    def relations_from(self, state_id: str) -> tuple[StateRelationRecord, ...]:
        events: list[StateEvictionEvent] = []
        releases: list[NativeLookOwner] = []
        with self._callback_batch(events, releases), self._lock:
            self._cleanup_locked(self._clock.monotonic_ns(), events, releases)
            relations = tuple(
                relation
                for key, relation in sorted(self._relations.items())
                if key[0] == state_id
            )
        return relations

    def drain_events(self) -> tuple[StateEvictionEvent, ...]:
        with self._lock:
            events = tuple(self._events)
            self._events.clear()
            return events

    def diagnostics(self) -> StateStoreDiagnostics:
        events: list[StateEvictionEvent] = []
        releases: list[NativeLookOwner] = []
        with self._lock:
            self._cleanup_locked(self._clock.monotonic_ns(), events, releases)
            diagnostics = StateStoreDiagnostics(
                lane=self._lane,
                entries=len(self._entries),
                bytes_used=self._bytes_used,
                count_capacity=self._limits.global_count,
                byte_capacity=self._limits.bytes_max,
                held_states=len(self._hold_ids_by_state),
                retention_holds=len(self._holds),
                relations=len(self._relations),
                relation_capacity=self._relation_capacity,
                native_looks=len(self._looks),
                native_look_capacity=self._limits.native_looks_max or 0,
                eviction_counts=tuple(
                    sorted(
                        (reason.value, count)
                        for reason, count in self._eviction_counts.items()
                    )
                ),
                native_release_count=self._native_release_count,
                callback_failure_count=self._callback_failure_count,
                dropped_event_count=self._dropped_event_count,
                underreported_size_count=self._underreported_size_count,
            )
        self._publish_callbacks(events, releases)
        return diagnostics

    def shutdown(self) -> None:
        events: list[StateEvictionEvent] = []
        releases: list[NativeLookOwner] = []
        with self._lock:
            self._holds.clear()
            self._hold_ids_by_state.clear()
            for state_id in self._oldest_state_ids_locked():
                self._evict_state_locked(
                    state_id,
                    StateEvictionReason.SHUTDOWN,
                    events,
                    releases,
                )
        self._publish_callbacks(events, releases)

    def _copy_and_validate_record(self, record: StateRecord) -> R:
        if not isinstance(record, self._record_type):
            raise StateStoreValidationError(
                f"{self._lane.value} store rejects {record.header.lane.value} records"
            )
        copied = self._record_type.model_validate_json(
            json.dumps(
                wire_value(record),
                ensure_ascii=False,
                allow_nan=False,
                separators=(",", ":"),
            )
        )
        header = copied.header
        if header.lane != self._lane:
            raise StateStoreValidationError("record header lane does not match store")
        if header.service_instance_id != self._service_instance_id:
            raise StateStoreValidationError("record belongs to another service instance")
        if not copied.principal_hash.isascii():
            raise StateStoreValidationError("principal_hash must contain only ASCII")
        if self._root_validator is not None and not self._root_validator(
            header.root_id,
            copied.principal_hash,
            header.root_generation,
        ):
            raise StateStoreValidationError("record root identity is not live and owned")
        if isinstance(copied, SemanticStateRecord):
            self._validate_semantic_record(copied)
        else:
            self._validate_visual_record(copied)
        return copied

    def _validate_semantic_record(self, record: SemanticStateRecord) -> None:
        nodes_max = self._limits.nodes_max
        depth_max = self._limits.depth_max
        if nodes_max is not None and len(record.nodes) > nodes_max:
            raise StateStoreValidationError("semantic node count exceeds store limit")
        if depth_max is not None and any(
            node.public.depth > depth_max for node in record.nodes
        ):
            raise StateStoreValidationError("semantic depth exceeds store limit")
        if record.counts.retained_nodes != len(record.nodes):
            raise StateStoreValidationError(
                "semantic retained_nodes must equal the complete node table"
            )
        if record.counts.returned_nodes != len(record.outline_node_indices):
            raise StateStoreValidationError(
                "semantic returned_nodes must equal the outline index table"
            )
        if isinstance(record.collection_request.scope, RootScope) and (
            record.collection_request.scope.root_id != record.header.root_id
        ):
            raise StateStoreValidationError(
                "semantic collection scope differs from its state root"
            )
        node_count = len(record.nodes)
        for index in (*record.root_node_indices, *record.outline_node_indices):
            if index >= node_count:
                raise StateStoreValidationError("semantic node index is out of range")
        self._validate_semantic_topology(record)
        for index, node in enumerate(record.nodes):
            if node.public.protected and (
                node.retained_value.status != ProtectedFieldState.REDACTED
                or node.retained_text.status != ProtectedFieldState.REDACTED
            ):
                raise StateStoreValidationError(
                    "protected semantic values must remain redacted in retained state"
                )
            reference = record.references.get(node.public.ref)
            if reference is None or reference.node_index != index:
                raise StateStoreValidationError(
                    "semantic node and reference tables must agree"
                )
        for ref, reference in record.references.items():
            if ref != reference.ref or reference.node_index >= node_count:
                raise StateStoreValidationError("semantic reference is inconsistent")
            if (
                reference.root_id != record.header.root_id
                or reference.root_generation != record.header.root_generation
                or reference.resource_epoch != record.header.resource_epoch
                or reference.provider != record.provider
            ):
                raise StateStoreValidationError(
                    "semantic reference ownership differs from its state header"
                )
        native = record.native_look
        expected_worker_generation = (
            native.owner_worker_generation
            if not isinstance(native, UnsetType)
            else None
        )
        for reference in record.references.values():
            worker_generation = (
                None
                if isinstance(reference.owner_worker_generation, UnsetType)
                else reference.owner_worker_generation
            )
            if worker_generation != expected_worker_generation:
                raise StateStoreValidationError(
                    "semantic reference worker ownership differs from its native look"
                )
        if not isinstance(native, UnsetType):
            if (
                native.root_id != record.header.root_id
                or native.root_generation != record.header.root_generation
                or native.resource_epoch != record.header.resource_epoch
                or native.provider_generation != record.provider_generation
            ):
                raise StateStoreValidationError(
                    "native look ownership differs from its semantic state"
                )

    @staticmethod
    def _validate_semantic_topology(record: SemanticStateRecord) -> None:
        node_count = len(record.nodes)
        root_indices = record.root_node_indices
        if len(set(root_indices)) != len(root_indices):
            raise StateStoreValidationError("semantic root indices must be unique")
        if len(set(record.outline_node_indices)) != len(
            record.outline_node_indices
        ):
            raise StateStoreValidationError("semantic outline indices must be unique")

        parent_indices: list[int | None] = [None] * node_count
        for parent_index, node in enumerate(record.nodes):
            child_indices = node.retained_child_indices
            if len(set(child_indices)) != len(child_indices):
                raise StateStoreValidationError(
                    "semantic retained child indices must be unique"
                )
            if node.public.child_count < len(child_indices):
                raise StateStoreValidationError(
                    "semantic child count is smaller than retained children"
                )
            if node.public.has_retained_children != bool(child_indices):
                raise StateStoreValidationError(
                    "semantic retained-child flag disagrees with topology"
                )
            for child_index in child_indices:
                if child_index >= node_count:
                    raise StateStoreValidationError(
                        "retained child index is out of range"
                    )
                if child_index == parent_index:
                    raise StateStoreValidationError(
                        "semantic node cannot be its own child"
                    )
                if parent_indices[child_index] is not None:
                    raise StateStoreValidationError(
                        "semantic node cannot have multiple retained parents"
                    )
                parent_indices[child_index] = parent_index

        declared_roots = set(root_indices)
        actual_roots = {
            index
            for index, parent_index in enumerate(parent_indices)
            if parent_index is None
        }
        if declared_roots != actual_roots:
            raise StateStoreValidationError(
                "semantic roots disagree with retained parent relationships"
            )

        visited: set[int] = set()
        pending = list(reversed(root_indices))
        while pending:
            node_index = pending.pop()
            if node_index in visited:
                raise StateStoreValidationError("semantic topology contains a cycle")
            visited.add(node_index)
            pending.extend(
                reversed(record.nodes[node_index].retained_child_indices)
            )
        if len(visited) != node_count:
            raise StateStoreValidationError(
                "semantic topology contains a cycle or unreachable node"
            )

        for node_index, node in enumerate(record.nodes):
            parent_index = parent_indices[node_index]
            if parent_index is None:
                if not isinstance(node.public.parent_ref, UnsetType):
                    raise StateStoreValidationError(
                        "semantic root cannot declare a parent"
                    )
                if node.public.depth != 0:
                    raise StateStoreValidationError(
                        "semantic root depth must be zero"
                    )
                continue
            parent = record.nodes[parent_index]
            if node.public.parent_ref != parent.public.ref:
                raise StateStoreValidationError(
                    "semantic parent reference disagrees with retained topology"
                )
            if node.public.depth != parent.public.depth + 1:
                raise StateStoreValidationError(
                    "semantic depth disagrees with retained topology"
                )

    def _validate_visual_record(self, record: VisualStateRecord) -> None:
        derived = (
            record.base_state_id,
            record.base_region_capture_px,
            record.derived_to_base_transform,
        )
        supplied = [not isinstance(value, UnsetType) for value in derived]
        if len(set(supplied)) != 1:
            raise StateStoreValidationError(
                "derived visual lineage fields must be supplied together"
            )

    def _validate_native_release(
        self,
        record: R,
        requested: NativeLookOwner | UnsetType,
    ) -> NativeLookOwner | None:
        declared = (
            record.native_look
            if isinstance(record, SemanticStateRecord)
            else UNSET
        )
        if isinstance(requested, UnsetType):
            requested = declared
        if isinstance(requested, UnsetType):
            return None
        if not isinstance(record, SemanticStateRecord):
            raise StateStoreValidationError(
                "visual states cannot own worker-native semantic looks"
            )
        if not isinstance(declared, UnsetType) and requested != declared:
            raise StateStoreValidationError(
                "eviction release owner must match the semantic native look"
            )
        if (
            requested.root_id != record.header.root_id
            or requested.root_generation != record.header.root_generation
            or requested.resource_epoch != record.header.resource_epoch
            or requested.provider_generation != record.provider_generation
        ):
            raise StateStoreValidationError(
                "eviction release ownership differs from its semantic state"
            )
        return _validated_copy(requested)

    def _validate_timestamps(
        self,
        record: R,
        now_ns: int,
        now_wall_ns: int,
    ) -> int:
        created_ns = _timestamp_ns(record.header.created_at)
        expires_wall_ns = _timestamp_ns(record.header.expires_at)
        if created_ns > now_wall_ns:
            raise StateStoreValidationError("state creation cannot be in the future")
        if expires_wall_ns <= created_ns:
            raise StateStoreValidationError("state expiry must follow creation")
        if expires_wall_ns - created_ns > self._limits.ttl_ms * 1_000_000:
            raise StateStoreValidationError("state TTL exceeds the configured limit")
        if expires_wall_ns <= now_wall_ns:
            raise StateStoreValidationError("cannot insert an already expired state")
        return now_ns + (expires_wall_ns - now_wall_ns)

    def _validate_predecessors_locked(self, record: R) -> None:
        predecessor_id = record.predecessor_state_id
        if not isinstance(predecessor_id, UnsetType):
            predecessor = self._entries.get(predecessor_id)
            if predecessor is None:
                raise StateRelationError("predecessor state must still be retained")
            self._validate_lineage_pair(
                predecessor.record,
                record,
                self._lane,
            )
        if isinstance(record, VisualStateRecord) and not isinstance(
            record.base_state_id, UnsetType
        ):
            base = self._entries.get(record.base_state_id)
            if base is None:
                raise StateRelationError("visual base state must still be retained")
            self._validate_lineage_pair(base.record, record, Lane.VISUAL)

    def _validate_lineage_pair(
        self,
        predecessor: StateRecord,
        successor: StateRecord,
        lane: Lane,
    ) -> None:
        if predecessor.header.state_id == successor.header.state_id:
            raise StateRelationError("a state cannot succeed itself")
        if predecessor.header.lane != lane or successor.header.lane != lane:
            raise StateRelationError("state relation cannot change lanes")
        if predecessor.principal_hash != successor.principal_hash:
            raise StateRelationError("state relation cannot cross principals")
        if (
            predecessor.header.service_instance_id
            != successor.header.service_instance_id
        ):
            raise StateRelationError("state relation cannot cross service instances")
        if (
            predecessor.header.root_id != successor.header.root_id
            or predecessor.header.root_generation
            != successor.header.root_generation
        ):
            raise StateRelationError("state relation cannot cross root generations")
        if predecessor.header.resource_key != successor.header.resource_key:
            raise StateRelationError("state relation cannot change resource identity")
        if isinstance(predecessor, SemanticStateRecord) and isinstance(
            successor, SemanticStateRecord
        ):
            if (
                predecessor.provider != successor.provider
                or predecessor.provider_generation != successor.provider_generation
            ):
                raise StateRelationError(
                    "semantic lineage cannot cross provider generations"
                )

    def _plan_insert_evictions_locked(
        self,
        record: R,
        accounted_bytes: int,
    ) -> list[tuple[str, StateEvictionReason]]:
        planned: dict[str, StateEvictionReason] = {}

        def eligible_entries() -> list[tuple[str, _Entry]]:
            return [
                (state_id, entry)
                for state_id, entry in sorted(
                    self._entries.items(),
                    key=lambda item: (item[1].inserted_order, item[0]),
                )
                if state_id not in planned and not self._is_held_locked(state_id)
            ]

        per_root = self._limits.per_root_count
        if per_root is not None:
            same_root = [
                (state_id, entry)
                for state_id, entry in eligible_entries()
                if entry.record.header.root_id == record.header.root_id
            ]
            retained_for_root = sum(
                1
                for entry in self._entries.values()
                if entry.record.header.root_id == record.header.root_id
            )
            needed = max(0, retained_for_root - per_root + 1)
            if len(same_root) < needed:
                raise StateStoreCapacityError(
                    "per-root capacity is protected by active retention holds"
                )
            for state_id, _ in same_root[:needed]:
                planned[state_id] = StateEvictionReason.PER_ROOT_COUNT

        remaining_count = len(self._entries) - len(planned)
        count_needed = max(0, remaining_count - self._limits.global_count + 1)
        candidates = eligible_entries()
        if len(candidates) < count_needed:
            raise StateStoreCapacityError(
                "global capacity is protected by active retention holds"
            )
        for state_id, _ in candidates[:count_needed]:
            planned[state_id] = StateEvictionReason.GLOBAL_COUNT

        planned_bytes = sum(
            self._entries[state_id].accounted_bytes for state_id in planned
        )
        projected = self._bytes_used - planned_bytes + accounted_bytes
        if projected > self._limits.bytes_max:
            for state_id, entry in eligible_entries():
                planned[state_id] = StateEvictionReason.BYTE_PRESSURE
                projected -= entry.accounted_bytes
                if projected <= self._limits.bytes_max:
                    break
        if projected > self._limits.bytes_max:
            raise StateStoreCapacityError(
                "byte capacity is protected by active retention holds"
            )
        return [
            (state_id, reason)
            for state_id, reason in sorted(
                planned.items(),
                key=lambda item: (
                    self._entries[item[0]].inserted_order,
                    item[0],
                ),
            )
        ]

    def _register_native_look_locked(
        self,
        entry: _Entry,
        now_ns: int,
        releases: list[NativeLookOwner],
    ) -> None:
        owner = entry.native_release
        assert owner is not None
        key = _look_key(owner)
        existing = self._looks.get(key)
        assert existing is None or existing.state_id == entry.record.header.state_id
        assert self._limits.native_look_ttl_ms is not None
        self._looks[key] = _LookEntry(
            owner=owner,
            state_id=entry.record.header.state_id,
            inserted_order=entry.inserted_order,
            expires_monotonic_ns=(
                now_ns + self._limits.native_look_ttl_ms * 1_000_000
            ),
        )
        maximum = self._limits.native_looks_max
        assert maximum is not None
        while len(self._looks) > maximum:
            oldest = min(
                self._looks.values(),
                key=lambda item: (item.inserted_order, item.state_id),
            )
            self._evict_native_look_locked(oldest.owner, releases)

    def _validate_new_native_look_locked(
        self,
        state_id: str,
        owner: NativeLookOwner | None,
    ) -> None:
        if owner is None:
            return
        existing = self._looks.get(_look_key(owner))
        if existing is not None and existing.state_id != state_id:
            raise StateConflictError("native look is already owned by another state")

    def _evict_native_look_locked(
        self,
        owner: NativeLookOwner,
        releases: list[NativeLookOwner] | None,
    ) -> bool:
        look = self._looks.pop(_look_key(owner), None)
        if look is None:
            return False
        state = self._entries.get(look.state_id)
        if state is not None:
            state.native_look_available = False
        if releases is not None:
            releases.append(look.owner)
            self._native_release_count += 1
        return True

    def _cleanup_locked(
        self,
        now_ns: int,
        events: list[StateEvictionEvent],
        releases: list[NativeLookOwner],
    ) -> None:
        expired_looks = [
            look
            for look in self._looks.values()
            if now_ns >= look.expires_monotonic_ns
        ]
        for look in sorted(
            expired_looks,
            key=lambda item: (item.inserted_order, item.state_id),
        ):
            self._evict_native_look_locked(look.owner, releases)
        for state_id in self._oldest_state_ids_locked():
            entry = self._entries.get(state_id)
            if entry is None or now_ns < entry.expires_monotonic_ns:
                continue
            if self._is_held_locked(state_id):
                entry.pending_eviction = StateEvictionReason.EXPIRED
                continue
            self._evict_state_locked(
                state_id,
                StateEvictionReason.EXPIRED,
                events,
                releases,
            )

    def _evict_state_locked(
        self,
        state_id: str,
        reason: StateEvictionReason,
        events: list[StateEvictionEvent],
        releases: list[NativeLookOwner],
    ) -> None:
        entry = self._entries.pop(state_id, None)
        if entry is None:
            return
        self._bytes_used -= entry.accounted_bytes
        native_release: NativeLookOwner | UnsetType = UNSET
        if entry.native_release is not None:
            look_releases: list[NativeLookOwner] = []
            if self._evict_native_look_locked(entry.native_release, look_releases):
                native_release = entry.native_release
                releases.extend(look_releases)
        artifact_ids = _artifact_ids(entry.record)
        event = StateEvictionEvent(
            state_id=state_id,
            lane=self._lane,
            reason=reason,
            native_release=native_release,
            media_artifact_ids=artifact_ids,
        )
        events.append(event)
        if len(self._events) == self._events.maxlen:
            self._dropped_event_count += 1
        self._events.append(event)
        self._eviction_counts[reason] += 1
        missing_reason = (
            StateMissingReason.EXPIRED
            if reason == StateEvictionReason.EXPIRED
            else StateMissingReason.EVICTED
        )
        self._remember_tombstone_locked(
            state_id,
            _Tombstone(
                principal_hash=entry.record.principal_hash,
                service_instance_id=entry.record.header.service_instance_id,
                reason=missing_reason,
            ),
        )
        self._relations = {
            key: relation
            for key, relation in self._relations.items()
            if state_id not in key
        }
        hold_ids = self._hold_ids_by_state.pop(state_id, set())
        for hold_id in hold_ids:
            self._holds.pop(hold_id, None)

    def _remember_tombstone_locked(
        self,
        state_id: str,
        tombstone: _Tombstone,
    ) -> None:
        self._tombstones[state_id] = tombstone
        self._tombstones.move_to_end(state_id)
        maximum = max(_TOMBSTONE_MINIMUM, self._limits.global_count * 2)
        while len(self._tombstones) > maximum:
            self._tombstones.popitem(last=False)

    def _missing_result_locked(self, request: StateStoreGet) -> StateMissing:
        tombstone = self._tombstones.get(request.state_id)
        if tombstone is None:
            return StateMissing(found=False, reason=StateMissingReason.NOT_FOUND)
        if tombstone.principal_hash != request.principal_hash:
            return StateMissing(
                found=False,
                reason=(
                    StateMissingReason.WRONG_PRINCIPAL
                    if self._expose_ownership_diagnostics
                    else StateMissingReason.NOT_FOUND
                ),
            )
        if tombstone.service_instance_id != self._service_instance_id:
            return StateMissing(
                found=False,
                reason=StateMissingReason.WRONG_SERVICE,
            )
        return StateMissing(found=False, reason=tombstone.reason)

    def _oldest_state_ids_locked(self) -> list[str]:
        return [
            state_id
            for state_id, _ in sorted(
                self._entries.items(),
                key=lambda item: (item[1].inserted_order, item[0]),
            )
        ]

    def _is_held_locked(self, state_id: str) -> bool:
        return bool(self._hold_ids_by_state.get(state_id))

    def _publish_callbacks(
        self,
        events: Iterable[StateEvictionEvent],
        releases: Iterable[NativeLookOwner],
    ) -> None:
        for owner in releases:
            if self._release_native_look is None:
                continue
            try:
                self._release_native_look(owner)
            except Exception:
                with self._lock:
                    self._callback_failure_count += 1
        for event in events:
            if self._on_eviction is None:
                continue
            try:
                self._on_eviction(event)
            except Exception:
                with self._lock:
                    self._callback_failure_count += 1

    @contextmanager
    def _callback_batch(
        self,
        events: list[StateEvictionEvent],
        releases: list[NativeLookOwner],
    ):
        try:
            yield
        finally:
            self._publish_callbacks(events, releases)


class SemanticStateStore(BoundedStateStore[SemanticStateRecord]):
    def __init__(
        self,
        *,
        service_instance_id: str,
        clock: Clock,
        limits: StateStoreLimits,
        root_validator: RootValidator | None = None,
        actionability_resolver: ActionabilityResolver | None = None,
        on_eviction: EvictionCallback | None = None,
        release_native_look: NativeReleaseCallback | None = None,
        expose_ownership_diagnostics: bool = False,
    ) -> None:
        super().__init__(
            lane=Lane.SEMANTIC,
            record_type=SemanticStateRecord,
            service_instance_id=service_instance_id,
            clock=clock,
            limits=limits,
            root_validator=root_validator,
            actionability_resolver=actionability_resolver,
            on_eviction=on_eviction,
            release_native_look=release_native_look,
            expose_ownership_diagnostics=expose_ownership_diagnostics,
        )


class VisualStateStore(BoundedStateStore[VisualStateRecord]):
    def __init__(
        self,
        *,
        service_instance_id: str,
        clock: Clock,
        limits: StateStoreLimits,
        root_validator: RootValidator | None = None,
        actionability_resolver: ActionabilityResolver | None = None,
        on_eviction: EvictionCallback | None = None,
        expose_ownership_diagnostics: bool = False,
    ) -> None:
        super().__init__(
            lane=Lane.VISUAL,
            record_type=VisualStateRecord,
            service_instance_id=service_instance_id,
            clock=clock,
            limits=limits,
            root_validator=root_validator,
            actionability_resolver=actionability_resolver,
            on_eviction=on_eviction,
            expose_ownership_diagnostics=expose_ownership_diagnostics,
        )


def semantic_state_limits(config: RuntimeConfig) -> StateStoreLimits:
    return StateStoreLimits(
        ttl_ms=config.semantic_state_ttl_ms,
        global_count=config.semantic_states_global,
        bytes_max=config.semantic_bytes_max,
        per_root_count=config.semantic_states_per_root,
        nodes_max=config.semantic_nodes_max,
        depth_max=config.semantic_depth_max,
        native_looks_max=config.native_looks_global_max,
        native_look_ttl_ms=config.native_look_ttl_ms,
    )


def visual_state_limits(config: RuntimeConfig) -> StateStoreLimits:
    return StateStoreLimits(
        ttl_ms=config.visual_state_ttl_ms,
        global_count=config.visual_states_global,
        bytes_max=config.visual_bytes_max,
    )


def estimate_state_bytes(record: StateRecord) -> int:
    """Return a deterministic lower-bound estimate including bookkeeping."""

    value = wire_value(record)
    if not isinstance(value, dict):
        raise TypeError("state record must serialize to an object")
    value = dict(value)
    value.pop("estimated_bytes", None)
    payload = json.dumps(
        value,
        ensure_ascii=False,
        allow_nan=False,
        sort_keys=True,
        separators=(",", ":"),
    ).encode("utf-8")
    return len(payload) + _BOOKKEEPING_BYTES


def _timestamp_ns(value: str) -> int:
    parsed = datetime.fromisoformat(value[:-1] + "+00:00")
    whole_seconds = parsed.replace(microsecond=0) - _UNIX_EPOCH
    fractional_ns = int(value.rsplit(".", 1)[1][:-1].ljust(9, "0"))
    return (
        whole_seconds.days * 86_400 + whole_seconds.seconds
    ) * 1_000_000_000 + fractional_ns


def _look_key(owner: NativeLookOwner) -> tuple[object, ...]:
    return (
        owner.look_id,
        owner.owner_slot_id,
        owner.owner_worker_generation,
        owner.provider_generation,
        owner.root_id,
        owner.root_generation,
        owner.resource_epoch,
    )


def _artifact_ids(record: StateRecord) -> list[str]:
    if isinstance(record, VisualStateRecord) and isinstance(
        record.image, ArtifactPayload
    ):
        return [record.image.artifact_id]
    return []


def _bounded_reasons(values: Iterable[str]) -> list[str]:
    result: list[str] = []
    seen: set[str] = set()
    for value in values:
        normalized = str(value)[:128]
        if not normalized or normalized in seen:
            continue
        seen.add(normalized)
        result.append(normalized)
        if len(result) == 32:
            break
    return result


def _validated_copy(model):
    return type(model).model_validate_json(
        json.dumps(
            wire_value(model),
            ensure_ascii=False,
            allow_nan=False,
            separators=(",", ":"),
        )
    )
