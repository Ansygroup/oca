"""Bounded, principal-bound root discovery reconciliation."""

from __future__ import annotations

import threading
import time
from collections import Counter, defaultdict, deque
from collections.abc import Callable
from dataclasses import dataclass
from datetime import datetime, timezone

from computer_controller.contracts.base import UNSET, UnsetType
from computer_controller.contracts.health import (
    ComponentStatus,
    HealthComponent,
)
from computer_controller.contracts.protocols import Cancellation, Clock
from computer_controller.contracts.roots import (
    NativeRootDescriptor,
    RootDescriptor,
    RootDiscoveryBatch,
    RootListData,
    RootObservationUpdate,
    RootQuery,
)
from computer_controller.contracts.scalars import RootId, RootKind
from computer_controller.contracts.stores import (
    RootInvalidationReason,
    RootLifecycle,
    RootLifecycleEvent,
    RootRecord,
    RootRegistryDiagnostics,
)
from computer_controller.core.identities import OpaqueIdAuthority, OpaqueIdKind


class RootRegistryError(RuntimeError):
    """Base error for deterministic root-registry refusal."""


class RootRegistryServiceMismatch(RootRegistryError):
    """A discovery batch belongs to another service generation."""


class RootRegistryCapacityError(RootRegistryError):
    """A discovery cannot fit without violating the configured bound."""


class UnsupportedRootKindError(RootRegistryError):
    """A later-phase root kind reached the Phase 1 native registry."""


@dataclass
class _RootEntry:
    record: RootRecord
    identity_key: tuple[object, ...]
    surface_key: tuple[str, str, str]
    parent_provider_identity: str | None
    retired_at_ns: int | None = None
    last_observed_at: str | None = None


class SystemClock:
    def monotonic_ns(self) -> int:
        return time.monotonic_ns()

    def wall_timestamp(self) -> str:
        return (
            datetime.now(timezone.utc)
            .isoformat(timespec="milliseconds")
            .replace("+00:00", "Z")
        )


class BoundedRootRegistry:
    """Thread-safe in-memory authority for public native root mappings."""

    def __init__(
        self,
        *,
        identities: OpaqueIdAuthority,
        clock: Clock,
        max_entries: int,
        retired_ttl_ms: int,
        durable_grace_ms: int,
        lifecycle_sink: Callable[[RootRecord], None] | None = None,
    ) -> None:
        if max_entries < 1:
            raise ValueError("max_entries must be positive")
        if retired_ttl_ms < 1:
            raise ValueError("retired_ttl_ms must be positive")
        if durable_grace_ms < 0:
            raise ValueError("durable_grace_ms cannot be negative")
        self._identities = identities
        self._clock = clock
        self._service_instance_id = identities.service_instance_id
        self._max_entries = max_entries
        self._retired_ttl_ns = retired_ttl_ms * 1_000_000
        self._durable_grace_ns = durable_grace_ms * 1_000_000
        self._lifecycle_sink = lifecycle_sink
        self._entries: dict[str, _RootEntry] = {}
        self._application_ids: dict[tuple[object, ...], str] = {}
        self._lock = threading.RLock()
        self._events: deque[RootLifecycleEvent] = deque(
            maxlen=max(32, max_entries * 2)
        )
        self._dropped_event_count = 0
        self._cleanup_count = 0
        self._invalidation_counts: Counter[RootInvalidationReason] = Counter()

    @property
    def service_instance_id(self) -> str:
        return self._service_instance_id

    def reconcile(
        self,
        discovery: RootDiscoveryBatch,
        absolute_deadline_monotonic_ns: int,
        cancellation: Cancellation,
    ) -> tuple[RootRecord, ...]:
        cancellation.checkpoint(absolute_deadline_monotonic_ns)
        if discovery.service_instance_id != self._service_instance_id:
            raise RootRegistryServiceMismatch(
                "root discovery belongs to another service instance"
            )
        native = tuple(discovery.descriptors)
        if any(item.kind == RootKind.BROWSER_PAGE for item in native):
            raise UnsupportedRootKindError(
                "browser_page roots require Browser Use delegation"
            )

        with self._lock:
            now_ns = self._clock.monotonic_ns()
            self._cleanup_locked(now_ns)
            cancellation.checkpoint(absolute_deadline_monotonic_ns)
            exact_index = self._active_identity_index_locked(
                discovery.principal_hash,
                discovery.provider,
            )
            key_counts = Counter(
                self._identity_key(item, discovery.provider_generation)
                for item in native
            )
            decisions: list[tuple[NativeRootDescriptor, str | None]] = []
            used: set[str] = set()
            for item in native:
                key = self._identity_key(item, discovery.provider_generation)
                candidates = [
                    root_id
                    for root_id in exact_index.get(key, ())
                    if root_id not in used
                ]
                matched = (
                    candidates[0]
                    if key_counts[key] == 1 and len(candidates) == 1
                    else None
                )
                if matched is not None:
                    used.add(matched)
                decisions.append((item, matched))

            required = sum(1 for _, root_id in decisions if root_id is None)
            if len(self._entries) + required > self._max_entries:
                raise RootRegistryCapacityError(
                    "root discovery would exceed ROOT_REGISTRY_ENTRIES_MAX"
                )

            replacement_reasons = self._replacement_reasons_locked(
                discovery,
                decisions,
            )
            results: list[RootRecord] = []
            result_native: list[tuple[str, NativeRootDescriptor]] = []
            seen: set[str] = set()
            for item, matched in decisions:
                if matched is None:
                    record = self._new_record(discovery, item)
                    self._publish_lifecycle_locked(record)
                    entry = _RootEntry(
                        record=record,
                        identity_key=self._identity_key(
                            item, discovery.provider_generation
                        ),
                        surface_key=self._surface_key(item),
                        parent_provider_identity=self._optional_text(
                            item.parent_provider_identity
                        ),
                    )
                    self._entries[record.descriptor.root_id] = entry
                else:
                    entry = self._entries[matched]
                    record = self._refresh_record(discovery, item, entry.record)
                    self._publish_lifecycle_locked(record)
                    entry.record = record
                    entry.identity_key = self._identity_key(
                        item, discovery.provider_generation
                    )
                    entry.surface_key = self._surface_key(item)
                    entry.parent_provider_identity = self._optional_text(
                        item.parent_provider_identity
                    )
                    entry.retired_at_ns = None
                root_id = record.descriptor.root_id
                seen.add(root_id)
                results.append(record)
                result_native.append((root_id, item))

            if discovery.authoritative:
                self._retire_missing_locked(
                    discovery,
                    seen,
                    replacement_reasons,
                    now_ns,
                )
            self._apply_parent_links_locked(discovery, result_native)
            results = [self._entries[item.descriptor.root_id].record for item in results]
            self._remove_orphan_application_ids_locked()
            return tuple(results)

    def lookup(self, root_id: RootId, principal_hash: str) -> RootRecord | None:
        if not self._identities.verify(
            OpaqueIdKind.ROOT,
            root_id,
            principal_hash,
        ):
            return None
        with self._lock:
            self._cleanup_locked(self._clock.monotonic_ns())
            entry = self._entries.get(root_id)
            if entry is None or entry.record.principal_hash != principal_hash:
                return None
            return entry.record

    def query(self, query: RootQuery, principal_hash: str) -> RootListData:
        with self._lock:
            self._cleanup_locked(self._clock.monotonic_ns())
            ranked: list[tuple[tuple[object, ...], RootDescriptor]] = []
            for entry in self._entries.values():
                record = entry.record
                if (
                    record.principal_hash != principal_hash
                    or record.service_instance_id != self._service_instance_id
                    or record.lifecycle != RootLifecycle.ACTIVE
                ):
                    continue
                descriptor = record.descriptor
                if not self._matches_query(descriptor, query):
                    continue
                reason, rank = self._rank(
                    descriptor,
                    query,
                    entry.last_observed_at,
                )
                ranked.append(
                    (
                        rank,
                        descriptor.model_copy(update={"rank_reason": reason}),
                    )
                )
            ranked.sort(key=lambda item: item[0])
            limit = query.limit
            return RootListData(
                roots=[item[1] for item in ranked[:limit]],
                truncated=len(ranked) > limit,
            )

    def note_observed(self, update: RootObservationUpdate) -> bool:
        if not self._identities.verify(
            OpaqueIdKind.ROOT,
            update.root_id,
            update.principal_hash,
        ):
            return False
        with self._lock:
            self._cleanup_locked(self._clock.monotonic_ns())
            entry = self._entries.get(update.root_id)
            if (
                entry is None
                or entry.record.principal_hash != update.principal_hash
                or entry.record.lifecycle != RootLifecycle.ACTIVE
            ):
                return False
            entry.last_observed_at = update.observed_at
            return True

    def retire(
        self,
        root_id: RootId,
        principal_hash: str,
        absolute_deadline_monotonic_ns: int,
        cancellation: Cancellation,
    ) -> RootRecord | None:
        cancellation.checkpoint(absolute_deadline_monotonic_ns)
        if not self._identities.verify(
            OpaqueIdKind.ROOT,
            root_id,
            principal_hash,
        ):
            return None
        with self._lock:
            now_ns = self._clock.monotonic_ns()
            self._cleanup_locked(now_ns)
            cancellation.checkpoint(absolute_deadline_monotonic_ns)
            entry = self._entries.get(root_id)
            if entry is None or entry.record.principal_hash != principal_hash:
                return None
            if entry.record.lifecycle != RootLifecycle.RETIRED:
                self._transition_locked(
                    entry,
                    RootLifecycle.RETIRED,
                    RootInvalidationReason.EXPLICIT,
                    now_ns,
                )
            return entry.record

    def readiness(self) -> HealthComponent:
        with self._lock:
            self._cleanup_locked(self._clock.monotonic_ns())
            full = len(self._entries) >= self._max_entries
            return HealthComponent(
                name="root_registry",
                status=(
                    ComponentStatus.DEGRADED if full else ComponentStatus.READY
                ),
                checked_at=self._clock.wall_timestamp(),
                **(
                    {
                        "code": "capacity_reached",
                        "message": (
                            "root registry is at its configured entry bound"
                        ),
                    }
                    if full
                    else {}
                ),
            )

    def diagnostics(self) -> RootRegistryDiagnostics:
        with self._lock:
            self._cleanup_locked(self._clock.monotonic_ns())
            lifecycle = Counter(
                entry.record.lifecycle for entry in self._entries.values()
            )
            return RootRegistryDiagnostics(
                entries=len(self._entries),
                active=lifecycle[RootLifecycle.ACTIVE],
                retiring=lifecycle[RootLifecycle.RETIRING],
                retired=lifecycle[RootLifecycle.RETIRED],
                capacity=self._max_entries,
                cleanup_count=self._cleanup_count,
                dropped_event_count=self._dropped_event_count,
                invalidation_counts=dict(self._invalidation_counts),
            )

    def drain_events(self) -> tuple[RootLifecycleEvent, ...]:
        with self._lock:
            events = tuple(self._events)
            self._events.clear()
            return events

    def _new_record(
        self,
        discovery: RootDiscoveryBatch,
        native: NativeRootDescriptor,
    ) -> RootRecord:
        root_id = self._identities.new_root_id(discovery.principal_hash)
        descriptor = self._public_descriptor(
            discovery,
            native,
            root_id=root_id,
            root_generation=1,
            discovered_at=discovery.discovered_at,
        )
        return RootRecord(
            contract_version=1,
            descriptor=descriptor,
            principal_hash=discovery.principal_hash,
            service_instance_id=self._service_instance_id,
            provider_identity=native.provider_identity,
            native_surface_identity=native.native_surface_identity,
            process_generation=native.process_generation,
            provider_generation=discovery.provider_generation,
            lifecycle=RootLifecycle.ACTIVE,
        )

    def _refresh_record(
        self,
        discovery: RootDiscoveryBatch,
        native: NativeRootDescriptor,
        existing: RootRecord,
    ) -> RootRecord:
        descriptor = self._public_descriptor(
            discovery,
            native,
            root_id=existing.descriptor.root_id,
            root_generation=existing.descriptor.root_generation,
            discovered_at=existing.descriptor.discovered_at,
            application_id=self._optional_text(existing.descriptor.application_id),
        )
        return existing.model_copy(
            update={
                "descriptor": descriptor,
                "provider_identity": native.provider_identity,
                "native_surface_identity": native.native_surface_identity,
                "process_generation": native.process_generation,
                "provider_generation": discovery.provider_generation,
                "lifecycle": RootLifecycle.ACTIVE,
                "retire_after_monotonic_ns": UNSET,
            }
        )

    def _public_descriptor(
        self,
        discovery: RootDiscoveryBatch,
        native: NativeRootDescriptor,
        *,
        root_id: str,
        root_generation: int,
        discovered_at: str,
        application_id: str | None = None,
    ) -> RootDescriptor:
        resolved_application_id = application_id
        if resolved_application_id is None:
            application_key = self._application_key(
                native,
                discovery.provider_generation,
            )
            if application_key is not None:
                resolved_application_id = self._application_ids.get(application_key)
                if resolved_application_id is None:
                    resolved_application_id = self._identities.new_application_id(
                        discovery.principal_hash
                    )
                    self._application_ids[application_key] = resolved_application_id
        capabilities = sorted(set(native.capabilities), key=lambda item: item.value)
        return RootDescriptor(
            root_id=root_id,
            root_generation=root_generation,
            kind=native.kind,
            provider=native.provider,
            title=native.title,
            app_name=native.app_name,
            application_id=(resolved_application_id or UNSET),
            bundle_id=native.bundle_id,
            pid=native.pid,
            bounds=native.bounds,
            active=native.active,
            focused=native.focused,
            transient=native.transient,
            capabilities=capabilities,
            discovered_at=discovered_at,
            last_seen_at=discovery.discovered_at,
        )

    def _apply_parent_links_locked(
        self,
        discovery: RootDiscoveryBatch,
        result_native: list[tuple[str, NativeRootDescriptor]],
    ) -> None:
        parents: dict[str, list[str]] = defaultdict(list)
        for root_id, entry in self._entries.items():
            record = entry.record
            if (
                record.principal_hash == discovery.principal_hash
                and record.descriptor.provider == discovery.provider
                and record.provider_generation == discovery.provider_generation
                and record.lifecycle == RootLifecycle.ACTIVE
            ):
                parents[record.provider_identity].append(root_id)
        for root_id, native in result_native:
            parent_identity = self._optional_text(native.parent_provider_identity)
            candidates = parents.get(parent_identity or "", ())
            parent_root_id = (
                candidates[0]
                if len(candidates) == 1 and candidates[0] != root_id
                else UNSET
            )
            entry = self._entries[root_id]
            entry.record = entry.record.model_copy(
                update={
                    "descriptor": entry.record.descriptor.model_copy(
                        update={"parent_root_id": parent_root_id}
                    )
                }
            )

    def _retire_missing_locked(
        self,
        discovery: RootDiscoveryBatch,
        seen: set[str],
        replacement_reasons: dict[str, RootInvalidationReason],
        now_ns: int,
    ) -> None:
        for root_id, entry in tuple(self._entries.items()):
            record = entry.record
            if (
                root_id in seen
                or record.principal_hash != discovery.principal_hash
                or record.descriptor.provider != discovery.provider
                or record.lifecycle == RootLifecycle.RETIRED
            ):
                continue
            if record.lifecycle == RootLifecycle.RETIRING:
                retire_after = record.retire_after_monotonic_ns
                if (
                    not isinstance(retire_after, UnsetType)
                    and now_ns >= retire_after
                ):
                    self._transition_locked(
                        entry,
                        RootLifecycle.RETIRED,
                        RootInvalidationReason.RETIREMENT_GRACE_EXPIRED,
                        now_ns,
                    )
                continue
            reason = replacement_reasons.get(
                root_id,
                RootInvalidationReason.DISAPPEARED,
            )
            if record.descriptor.transient or self._durable_grace_ns == 0:
                self._transition_locked(
                    entry,
                    RootLifecycle.RETIRED,
                    reason,
                    now_ns,
                )
            else:
                self._transition_locked(
                    entry,
                    RootLifecycle.RETIRING,
                    reason,
                    now_ns,
                )

    def _transition_locked(
        self,
        entry: _RootEntry,
        lifecycle: RootLifecycle,
        reason: RootInvalidationReason,
        now_ns: int,
    ) -> None:
        previous = entry.record.lifecycle
        if previous == lifecycle:
            return
        retire_after = (
            now_ns + self._durable_grace_ns
            if lifecycle == RootLifecycle.RETIRING
            else UNSET
        )
        updated = entry.record.model_copy(
            update={
                "lifecycle": lifecycle,
                "retire_after_monotonic_ns": retire_after,
            }
        )
        self._publish_lifecycle_locked(updated)
        entry.record = updated
        if lifecycle == RootLifecycle.RETIRED:
            entry.retired_at_ns = now_ns
        event = RootLifecycleEvent(
            root_id=entry.record.descriptor.root_id,
            root_generation=entry.record.descriptor.root_generation,
            principal_hash=entry.record.principal_hash,
            service_instance_id=entry.record.service_instance_id,
            provider=entry.record.descriptor.provider,
            previous_lifecycle=previous,
            lifecycle=lifecycle,
            reason=reason,
            occurred_at=self._clock.wall_timestamp(),
        )
        if len(self._events) == self._events.maxlen:
            self._dropped_event_count += 1
        self._events.append(event)
        self._invalidation_counts[reason] += 1

    def _publish_lifecycle_locked(self, record: RootRecord) -> None:
        if self._lifecycle_sink is not None:
            self._lifecycle_sink(record)

    def _cleanup_locked(self, now_ns: int) -> None:
        for entry in tuple(self._entries.values()):
            retire_after = entry.record.retire_after_monotonic_ns
            if (
                entry.record.lifecycle == RootLifecycle.RETIRING
                and not isinstance(retire_after, UnsetType)
                and now_ns >= retire_after
            ):
                self._transition_locked(
                    entry,
                    RootLifecycle.RETIRED,
                    RootInvalidationReason.RETIREMENT_GRACE_EXPIRED,
                    now_ns,
                )
        expired = [
            root_id
            for root_id, entry in self._entries.items()
            if entry.record.lifecycle == RootLifecycle.RETIRED
            and entry.retired_at_ns is not None
            and now_ns - entry.retired_at_ns >= self._retired_ttl_ns
        ]
        for root_id in sorted(expired):
            del self._entries[root_id]
            self._cleanup_count += 1
        if expired:
            self._remove_orphan_application_ids_locked()

    def _active_identity_index_locked(
        self,
        principal_hash: str,
        provider: str,
    ) -> dict[tuple[object, ...], list[str]]:
        result: dict[tuple[object, ...], list[str]] = defaultdict(list)
        for root_id, entry in self._entries.items():
            if (
                entry.record.principal_hash == principal_hash
                and entry.record.descriptor.provider == provider
                and entry.record.lifecycle != RootLifecycle.RETIRED
            ):
                result[entry.identity_key].append(root_id)
        for root_ids in result.values():
            root_ids.sort()
        return result

    def _replacement_reasons_locked(
        self,
        discovery: RootDiscoveryBatch,
        decisions: list[tuple[NativeRootDescriptor, str | None]],
    ) -> dict[str, RootInvalidationReason]:
        result: dict[str, RootInvalidationReason] = {}
        new_items = [item for item, matched in decisions if matched is None]
        counts = Counter(
            self._identity_key(item, discovery.provider_generation)
            for item, _ in decisions
        )
        ambiguous_keys = {key for key, count in counts.items() if count > 1}
        by_surface: dict[
            tuple[str, str, str], list[NativeRootDescriptor]
        ] = defaultdict(list)
        by_provider_identity: dict[str, list[NativeRootDescriptor]] = defaultdict(
            list
        )
        for native in new_items:
            by_surface[self._surface_key(native)].append(native)
            by_provider_identity[native.provider_identity].append(native)
        for root_id, entry in self._entries.items():
            record = entry.record
            if (
                record.principal_hash != discovery.principal_hash
                or record.descriptor.provider != discovery.provider
                or record.lifecycle == RootLifecycle.RETIRED
            ):
                continue
            if record.provider_generation != discovery.provider_generation:
                result[root_id] = (
                    RootInvalidationReason.PROVIDER_GENERATION_CHANGED
                )
                continue
            if entry.identity_key in ambiguous_keys:
                result[root_id] = RootInvalidationReason.AMBIGUOUS_IDENTITY
                continue
            surface_candidates = by_surface.get(entry.surface_key, ())
            if surface_candidates:
                if len(surface_candidates) != 1:
                    result[root_id] = RootInvalidationReason.AMBIGUOUS_IDENTITY
                    continue
                native = surface_candidates[0]
                if record.provider_generation != discovery.provider_generation:
                    result[root_id] = (
                        RootInvalidationReason.PROVIDER_GENERATION_CHANGED
                    )
                elif (
                    self._optional_int(record.descriptor.pid)
                    == self._optional_int(native.pid)
                    and self._optional_int(record.process_generation)
                    != self._optional_int(native.process_generation)
                ):
                    result[root_id] = (
                        RootInvalidationReason.PROCESS_GENERATION_CHANGED
                    )
                else:
                    result[root_id] = RootInvalidationReason.NATIVE_REPLACED
                continue
            provider_candidates = by_provider_identity.get(
                record.provider_identity,
                (),
            )
            if provider_candidates:
                result[root_id] = (
                    RootInvalidationReason.NATIVE_REPLACED
                    if len(provider_candidates) == 1
                    else RootInvalidationReason.AMBIGUOUS_IDENTITY
                )
        return result

    def _remove_orphan_application_ids_locked(self) -> None:
        used = {
            self._application_key_from_record(entry.record)
            for entry in self._entries.values()
        }
        used.discard(None)
        self._application_ids = {
            key: value
            for key, value in self._application_ids.items()
            if key in used
        }

    @staticmethod
    def _identity_key(
        native: NativeRootDescriptor,
        provider_generation: int,
    ) -> tuple[object, ...]:
        return (
            native.provider,
            provider_generation,
            native.provider_identity,
            native.native_surface_identity,
            BoundedRootRegistry._optional_int(native.pid),
            BoundedRootRegistry._optional_int(native.process_generation),
            native.kind.value,
        )

    @staticmethod
    def _surface_key(native: NativeRootDescriptor) -> tuple[str, str, str]:
        return (
            native.provider,
            native.provider_identity,
            native.native_surface_identity,
        )

    @staticmethod
    def _application_key(
        native: NativeRootDescriptor,
        provider_generation: int,
    ) -> tuple[object, ...] | None:
        pid = BoundedRootRegistry._optional_int(native.pid)
        process_generation = BoundedRootRegistry._optional_int(
            native.process_generation
        )
        if pid is not None:
            return (
                native.provider,
                provider_generation,
                pid,
                process_generation,
            )
        if native.kind == RootKind.APPLICATION:
            return (
                native.provider,
                provider_generation,
                native.provider_identity,
                native.native_surface_identity,
            )
        return None

    @staticmethod
    def _application_key_from_record(
        record: RootRecord,
    ) -> tuple[object, ...] | None:
        pid = BoundedRootRegistry._optional_int(record.descriptor.pid)
        process_generation = BoundedRootRegistry._optional_int(
            record.process_generation
        )
        if pid is not None:
            return (
                record.descriptor.provider,
                record.provider_generation,
                pid,
                process_generation,
            )
        if record.descriptor.kind == RootKind.APPLICATION:
            return (
                record.descriptor.provider,
                record.provider_generation,
                record.provider_identity,
                record.native_surface_identity,
            )
        return None

    @staticmethod
    def _matches_query(descriptor: RootDescriptor, query: RootQuery) -> bool:
        if not query.include_transient and descriptor.transient:
            return False
        if not isinstance(query.kind, UnsetType) and descriptor.kind != query.kind:
            return False
        if not isinstance(query.pid, UnsetType) and descriptor.pid != query.pid:
            return False
        if (
            not isinstance(query.bundle_id, UnsetType)
            and descriptor.bundle_id != query.bundle_id
        ):
            return False
        if not isinstance(query.app, UnsetType):
            app_name = BoundedRootRegistry._optional_text(descriptor.app_name)
            if app_name is None or app_name.casefold() != query.app.casefold():
                return False
        if not isinstance(query.query, UnsetType):
            needle = query.query.casefold()
            values = (
                BoundedRootRegistry._optional_text(descriptor.title),
                BoundedRootRegistry._optional_text(descriptor.app_name),
                BoundedRootRegistry._optional_text(descriptor.bundle_id),
            )
            if not any(value and needle in value.casefold() for value in values):
                return False
        if (
            not isinstance(query.browser_session_id, UnsetType)
            or not isinstance(query.browser_target_id, UnsetType)
        ):
            return False
        return True

    @staticmethod
    def _rank(
        descriptor: RootDescriptor,
        query: RootQuery,
        last_observed_at: str | None,
    ) -> tuple[str, tuple[object, ...]]:
        title = BoundedRootRegistry._optional_text(descriptor.title) or ""
        app_name = BoundedRootRegistry._optional_text(descriptor.app_name) or ""
        query_text = (
            "" if isinstance(query.query, UnsetType) else query.query.casefold()
        )
        exact_title = bool(query_text and title.casefold() == query_text)
        exact_bundle_title = bool(
            exact_title
            and not isinstance(query.bundle_id, UnsetType)
            and descriptor.bundle_id == query.bundle_id
        )
        exact_pid_title = bool(
            exact_title
            and not isinstance(query.pid, UnsetType)
            and descriptor.pid == query.pid
        )
        exact_app = bool(
            not isinstance(query.app, UnsetType)
            and app_name.casefold() == query.app.casefold()
        )
        substring_position = (
            title.casefold().find(query_text)
            if query_text and query_text in title.casefold()
            else 1_000_000
        )
        if exact_bundle_title:
            reason = "exact_bundle_and_title"
        elif exact_pid_title:
            reason = "exact_pid_and_title"
        elif descriptor.active:
            reason = "active_surface"
        elif exact_app:
            reason = "exact_application_name"
        elif substring_position != 1_000_000:
            reason = "title_substring"
        elif last_observed_at is not None:
            reason = "recent_observation"
        else:
            reason = "stable_root_id"
        rank = (
            -int(exact_bundle_title),
            -int(exact_pid_title),
            -int(descriptor.active),
            -int(exact_app),
            substring_position,
            (
                BoundedRootRegistry._timestamp_rank(last_observed_at)
                if last_observed_at is not None
                else 0.0
            ),
            descriptor.root_id,
        )
        return reason, rank

    @staticmethod
    def _timestamp_rank(value: str) -> float:
        parsed = datetime.fromisoformat(value[:-1] + "+00:00")
        return -parsed.timestamp()

    @staticmethod
    def _optional_text(value: object) -> str | None:
        return None if isinstance(value, UnsetType) else str(value)

    @staticmethod
    def _optional_int(value: object) -> int | None:
        return None if isinstance(value, UnsetType) else int(value)
