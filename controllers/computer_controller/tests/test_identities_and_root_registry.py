import concurrent.futures
import re
import threading
import unittest

from computer_controller.contracts.adapters import AdapterEnumerateRootsResult
from computer_controller.contracts.base import UnsetType
from computer_controller.contracts.health import ComponentStatus
from computer_controller.contracts.roots import (
    NativeRootDescriptor,
    RootCapability,
    RootDiscoveryBatch,
    RootQuery,
)
from computer_controller.contracts.scalars import RootKind
from computer_controller.contracts.stores import (
    RootInvalidationReason,
    RootLifecycle,
)
from computer_controller.contracts.testing import (
    ManualCancellation,
    ManualClock,
    RecordingResourceScheduler,
)
from computer_controller.core.identities import OpaqueIdAuthority, OpaqueIdKind
from computer_controller.core.physical_input import PhysicalInputAuthority
from computer_controller.core.resource_lifecycle import (
    RootSchedulerLifecycle,
    root_resource_key,
)
from computer_controller.core.root_registry import (
    BoundedRootRegistry,
    RootRegistryCapacityError,
    RootRegistryServiceMismatch,
    UnsupportedRootKindError,
)
from computer_controller.core.scheduler import BoundedResourceScheduler
from computer_controller.services.root_discovery import (
    RootDiscoveryService,
    RootGoneError,
    RootNotFoundError,
    normalize_root_discovery,
)


PRINCIPAL_A = "a" * 64
PRINCIPAL_B = "b" * 64
ID_PATTERN = re.compile(r"^[A-Za-z0-9_-]{8,128}$")


class CounterNonce:
    def __init__(self) -> None:
        self._value = 0
        self._lock = threading.Lock()

    def __call__(self, size: int) -> bytes:
        with self._lock:
            value = self._value
            self._value += 1
        return value.to_bytes(size, "big")


def authority(seed: bytes = b"a" * 32) -> OpaqueIdAuthority:
    return OpaqueIdAuthority(key=seed, nonce_source=CounterNonce())


def descriptor(
    identity: str = "window-1",
    *,
    surface: str | None = None,
    pid: int | None = 100,
    process_generation: int | None = 1,
    kind: RootKind = RootKind.WINDOW,
    title: str = "Editor",
    app_name: str = "Synthetic Editor",
    bundle_id: str = "org.synthetic.editor",
    active: bool = True,
    focused: bool = True,
    transient: bool = False,
    parent_provider_identity: str | None = None,
) -> NativeRootDescriptor:
    values = {
        "provider": "synthetic",
        "provider_identity": identity,
        "native_surface_identity": surface or f"surface-{identity}",
        "kind": kind,
        "title": title,
        "app_name": app_name,
        "bundle_id": bundle_id,
        "active": active,
        "focused": focused,
        "transient": transient,
        "capabilities": [
            RootCapability.SEMANTIC_ACTION,
            RootCapability.SEMANTIC_OBSERVE,
        ],
    }
    if pid is not None:
        values["pid"] = pid
        values["process_generation"] = process_generation
    if parent_provider_identity is not None:
        values["parent_provider_identity"] = parent_provider_identity
    return NativeRootDescriptor(**values)


class RegistryFixture:
    def __init__(
        self,
        *,
        max_entries: int = 100,
        retired_ttl_ms: int = 1_000,
        durable_grace_ms: int = 100,
        lifecycle_sink=None,
    ) -> None:
        self.identities = authority()
        self.clock = ManualClock()
        self.cancellation = ManualCancellation(clock=self.clock)
        self.registry = BoundedRootRegistry(
            identities=self.identities,
            clock=self.clock,
            max_entries=max_entries,
            retired_ttl_ms=retired_ttl_ms,
            durable_grace_ms=durable_grace_ms,
            lifecycle_sink=lifecycle_sink,
        )

    @property
    def deadline(self) -> int:
        return self.clock.monotonic_ns() + 1_000_000_000

    def batch(
        self,
        roots,
        *,
        principal_hash: str = PRINCIPAL_A,
        provider_generation: int = 1,
        authoritative: bool = True,
        service_instance_id: str | None = None,
    ) -> RootDiscoveryBatch:
        return RootDiscoveryBatch(
            contract_version=1,
            principal_hash=principal_hash,
            service_instance_id=(
                service_instance_id or self.identities.service_instance_id
            ),
            provider="synthetic",
            provider_generation=provider_generation,
            authoritative=authoritative,
            discovered_at=self.clock.wall_timestamp(),
            descriptors=list(roots),
        )

    def reconcile(self, roots, **kwargs):
        return self.registry.reconcile(
            self.batch(roots, **kwargs),
            self.deadline,
            self.cancellation,
        )


class OpaqueIdentityTests(unittest.TestCase):
    def test_all_owned_id_kinds_are_bounded_authenticated_and_unique(self):
        ids = authority()
        unbound = {OpaqueIdKind.SERVICE, OpaqueIdKind.REQUEST}
        generated = []
        for kind in OpaqueIdKind:
            principal = None if kind in unbound else PRINCIPAL_A
            value = ids.new(kind, principal)
            generated.append(value)
            with self.subTest(kind=kind):
                self.assertRegex(value, ID_PATTERN)
                self.assertTrue(ids.verify(kind, value, principal))
                if principal is not None:
                    self.assertFalse(ids.verify(kind, value, PRINCIPAL_B))
        self.assertEqual(len(generated), len(set(generated)))

    def test_service_restart_and_tampering_invalidate_ids(self):
        first = authority(b"a" * 32)
        second = authority(b"b" * 32)
        root_id = first.new_root_id(PRINCIPAL_A)
        self.assertFalse(
            second.verify(OpaqueIdKind.ROOT, root_id, PRINCIPAL_A)
        )
        replacement = root_id[:-1] + ("A" if root_id[-1] != "A" else "B")
        self.assertFalse(
            first.verify(OpaqueIdKind.ROOT, replacement, PRINCIPAL_A)
        )

    def test_principal_hash_is_keyed_stable_and_nonrevealing(self):
        ids = authority()
        first = ids.principal_hash("principal@example.test")
        self.assertEqual(first, ids.principal_hash("principal@example.test"))
        self.assertNotEqual(first, ids.principal_hash("other@example.test"))
        self.assertNotIn("principal", first)
        self.assertEqual(len(first), 64)

    def test_short_hmac_key_and_bad_nonce_source_are_rejected(self):
        with self.assertRaises(ValueError):
            OpaqueIdAuthority(key=b"short")
        with self.assertRaises(ValueError):
            OpaqueIdAuthority(key=b"a" * 32, nonce_source=lambda size: b"x")

    def test_concurrent_generation_never_duplicates(self):
        ids = OpaqueIdAuthority(key=b"a" * 32)
        with concurrent.futures.ThreadPoolExecutor(max_workers=8) as executor:
            values = list(
                executor.map(
                    lambda _: ids.new_transaction_id(PRINCIPAL_A),
                    range(500),
                )
            )
        self.assertEqual(len(values), len(set(values)))


class RootRegistryReconciliationTests(unittest.TestCase):
    def test_metadata_refresh_preserves_identity_generation_and_discovery(self):
        fixture = RegistryFixture()
        first = fixture.reconcile([descriptor(title="Old title")])[0]
        fixture.clock.advance_ms(10)
        refreshed = fixture.reconcile(
            [descriptor(title="New title", focused=False)]
        )[0]
        self.assertEqual(first.descriptor.root_id, refreshed.descriptor.root_id)
        self.assertEqual(first.descriptor.root_generation, 1)
        self.assertEqual(refreshed.descriptor.root_generation, 1)
        self.assertEqual(
            first.descriptor.discovered_at,
            refreshed.descriptor.discovered_at,
        )
        self.assertNotEqual(
            first.descriptor.last_seen_at,
            refreshed.descriptor.last_seen_at,
        )
        self.assertEqual(refreshed.descriptor.title, "New title")
        self.assertFalse(refreshed.descriptor.focused)
        self.assertEqual(
            first.descriptor.application_id,
            refreshed.descriptor.application_id,
        )

    def test_process_generation_replacement_gets_new_id_at_generation_one(self):
        fixture = RegistryFixture()
        old = fixture.reconcile([descriptor(process_generation=1)])[0]
        new = fixture.reconcile([descriptor(process_generation=2)])[0]
        self.assertNotEqual(old.descriptor.root_id, new.descriptor.root_id)
        self.assertEqual(new.descriptor.root_generation, 1)
        retired = fixture.registry.lookup(
            old.descriptor.root_id,
            PRINCIPAL_A,
        )
        self.assertEqual(retired.lifecycle, RootLifecycle.RETIRING)
        event = fixture.registry.drain_events()[0]
        self.assertEqual(
            event.reason,
            RootInvalidationReason.PROCESS_GENERATION_CHANGED,
        )

    def test_provider_generation_and_native_replacement_get_new_ids(self):
        fixture = RegistryFixture()
        first = fixture.reconcile([descriptor()])[0]
        provider_replacement = fixture.reconcile(
            [descriptor()],
            provider_generation=2,
        )[0]
        self.assertNotEqual(
            first.descriptor.root_id,
            provider_replacement.descriptor.root_id,
        )
        reasons = {event.reason for event in fixture.registry.drain_events()}
        self.assertIn(
            RootInvalidationReason.PROVIDER_GENERATION_CHANGED,
            reasons,
        )

        native_replacement = fixture.reconcile(
            [descriptor(surface="new-native-surface")],
            provider_generation=2,
        )[0]
        self.assertNotEqual(
            provider_replacement.descriptor.root_id,
            native_replacement.descriptor.root_id,
        )
        reasons = {event.reason for event in fixture.registry.drain_events()}
        self.assertIn(RootInvalidationReason.NATIVE_REPLACED, reasons)

    def test_empty_new_provider_generation_invalidates_old_generation(self):
        fixture = RegistryFixture()
        old = fixture.reconcile([descriptor()])[0]
        fixture.reconcile([], provider_generation=2)
        current = fixture.registry.lookup(old.descriptor.root_id, PRINCIPAL_A)
        self.assertEqual(current.lifecycle, RootLifecycle.RETIRING)
        reasons = {event.reason for event in fixture.registry.drain_events()}
        self.assertIn(
            RootInvalidationReason.PROVIDER_GENERATION_CHANGED,
            reasons,
        )

    def test_ambiguous_duplicate_identity_never_matches_an_old_mapping(self):
        fixture = RegistryFixture()
        old = fixture.reconcile([descriptor()])[0]
        ambiguous = fixture.reconcile([descriptor(), descriptor()])
        ids = {item.descriptor.root_id for item in ambiguous}
        self.assertEqual(len(ids), 2)
        self.assertNotIn(old.descriptor.root_id, ids)
        self.assertTrue(
            all(item.descriptor.root_generation == 1 for item in ambiguous)
        )
        event = fixture.registry.drain_events()[0]
        self.assertEqual(
            event.reason,
            RootInvalidationReason.AMBIGUOUS_IDENTITY,
        )

    def test_identical_titles_and_reordered_discovery_match_native_identity(self):
        fixture = RegistryFixture()
        first = fixture.reconcile(
            [
                descriptor("window-1", title="Untitled", pid=100),
                descriptor("window-2", title="Untitled", pid=100),
            ]
        )
        refreshed = fixture.reconcile(
            [
                descriptor("window-2", title="Untitled", pid=100),
                descriptor("window-1", title="Untitled", pid=100),
            ]
        )
        original = {
            item.provider_identity: item.descriptor.root_id for item in first
        }
        current = {
            item.provider_identity: item.descriptor.root_id for item in refreshed
        }
        self.assertEqual(original, current)

    def test_durable_disappearance_can_recover_during_grace(self):
        fixture = RegistryFixture(durable_grace_ms=100)
        first = fixture.reconcile([descriptor()])[0]
        fixture.reconcile([])
        retiring = fixture.registry.lookup(first.descriptor.root_id, PRINCIPAL_A)
        self.assertEqual(retiring.lifecycle, RootLifecycle.RETIRING)
        fixture.clock.advance_ms(99)
        recovered = fixture.reconcile([descriptor()])[0]
        self.assertEqual(first.descriptor.root_id, recovered.descriptor.root_id)
        self.assertEqual(recovered.lifecycle, RootLifecycle.ACTIVE)
        self.assertIsInstance(recovered.retire_after_monotonic_ns, UnsetType)

    def test_partial_discovery_does_not_retire_unrelated_roots(self):
        fixture = RegistryFixture()
        first, second = fixture.reconcile(
            [descriptor("window-1"), descriptor("window-2", pid=200)]
        )
        refreshed = fixture.reconcile(
            [descriptor("window-1", title="Updated")],
            authoritative=False,
        )[0]
        self.assertEqual(first.descriptor.root_id, refreshed.descriptor.root_id)
        untouched = fixture.registry.lookup(
            second.descriptor.root_id,
            PRINCIPAL_A,
        )
        self.assertEqual(untouched.lifecycle, RootLifecycle.ACTIVE)
        self.assertEqual(fixture.registry.drain_events(), ())

    def test_expired_grace_retires_and_reappearance_gets_new_identity(self):
        fixture = RegistryFixture(durable_grace_ms=100)
        first = fixture.reconcile([descriptor()])[0]
        fixture.reconcile([])
        fixture.clock.advance_ms(100)
        retired = fixture.registry.lookup(first.descriptor.root_id, PRINCIPAL_A)
        self.assertEqual(retired.lifecycle, RootLifecycle.RETIRED)
        replacement = fixture.reconcile([descriptor()])[0]
        self.assertNotEqual(first.descriptor.root_id, replacement.descriptor.root_id)
        self.assertEqual(replacement.descriptor.root_generation, 1)

    def test_transient_roots_retire_immediately(self):
        fixture = RegistryFixture()
        transient = fixture.reconcile(
            [
                descriptor(
                    "menu-1",
                    kind=RootKind.MENU,
                    transient=True,
                )
            ]
        )[0]
        fixture.reconcile([])
        record = fixture.registry.lookup(
            transient.descriptor.root_id,
            PRINCIPAL_A,
        )
        self.assertEqual(record.lifecycle, RootLifecycle.RETIRED)

    def test_retired_metadata_is_readable_but_not_live_or_listed(self):
        fixture = RegistryFixture()
        service = RootDiscoveryService(
            fixture.registry,
            fixture.identities.service_instance_id,
        )
        root = fixture.reconcile([descriptor()])[0]
        service.retire(
            root.descriptor.root_id,
            principal_hash=PRINCIPAL_A,
            absolute_deadline_monotonic_ns=fixture.deadline,
            cancellation=fixture.cancellation,
        )
        cached = service.cached_metadata(
            root.descriptor.root_id,
            principal_hash=PRINCIPAL_A,
        )
        self.assertEqual(cached.lifecycle, RootLifecycle.RETIRED)
        with self.assertRaises(RootGoneError):
            service.require_live(
                root.descriptor.root_id,
                principal_hash=PRINCIPAL_A,
            )
        self.assertEqual(
            service.list_roots(RootQuery(), principal_hash=PRINCIPAL_A).roots,
            [],
        )

    def test_retired_metadata_expires_independently(self):
        fixture = RegistryFixture(retired_ttl_ms=50)
        root = fixture.reconcile([descriptor()])[0]
        fixture.registry.retire(
            root.descriptor.root_id,
            PRINCIPAL_A,
            fixture.deadline,
            fixture.cancellation,
        )
        fixture.clock.advance_ms(49)
        self.assertIsNotNone(
            fixture.registry.lookup(root.descriptor.root_id, PRINCIPAL_A)
        )
        fixture.clock.advance_ms(1)
        self.assertIsNone(
            fixture.registry.lookup(root.descriptor.root_id, PRINCIPAL_A)
        )
        self.assertEqual(fixture.registry.diagnostics().cleanup_count, 1)

    def test_cross_principal_and_old_service_access_are_rejected(self):
        fixture = RegistryFixture()
        root = fixture.reconcile([descriptor()])[0]
        self.assertIsNone(
            fixture.registry.lookup(root.descriptor.root_id, PRINCIPAL_B)
        )
        self.assertEqual(fixture.registry.query(RootQuery(), PRINCIPAL_B).roots, [])
        self.assertIsNone(
            fixture.registry.retire(
                root.descriptor.root_id,
                PRINCIPAL_B,
                fixture.deadline,
                fixture.cancellation,
            )
        )
        other_service = authority(b"b" * 32)
        old_root_id = other_service.new_root_id(PRINCIPAL_A)
        self.assertIsNone(fixture.registry.lookup(old_root_id, PRINCIPAL_A))
        with self.assertRaises(RootRegistryServiceMismatch):
            fixture.reconcile(
                [descriptor()],
                service_instance_id=other_service.service_instance_id,
            )

    def test_cancelled_or_expired_discovery_does_not_mutate_the_registry(self):
        fixture = RegistryFixture()
        cancelled = ManualCancellation(clock=fixture.clock)
        cancelled.cancel()
        with self.assertRaises(RuntimeError):
            fixture.registry.reconcile(
                fixture.batch([descriptor()]),
                fixture.deadline,
                cancelled,
            )
        with self.assertRaises(TimeoutError):
            fixture.registry.reconcile(
                fixture.batch([descriptor()]),
                fixture.clock.monotonic_ns(),
                fixture.cancellation,
            )
        self.assertEqual(fixture.registry.diagnostics().entries, 0)

    def test_capacity_is_refused_without_exceeding_the_bound(self):
        fixture = RegistryFixture(max_entries=1)
        first = fixture.reconcile([descriptor("window-1")])[0]
        with self.assertRaises(RootRegistryCapacityError):
            fixture.reconcile([descriptor("window-1"), descriptor("window-2")])
        diagnostics = fixture.registry.diagnostics()
        self.assertEqual(diagnostics.entries, 1)
        self.assertEqual(diagnostics.capacity, 1)
        self.assertEqual(
            fixture.registry.readiness().status,
            ComponentStatus.DEGRADED,
        )
        self.assertEqual(
            fixture.registry.lookup(first.descriptor.root_id, PRINCIPAL_A),
            first,
        )

    def test_invalidation_event_buffer_is_bounded_and_reports_drops(self):
        fixture = RegistryFixture(
            max_entries=1,
            retired_ttl_ms=1,
            durable_grace_ms=0,
        )
        for index in range(40):
            root = fixture.reconcile(
                [descriptor(f"window-{index}", pid=1_000 + index)]
            )[0]
            fixture.registry.retire(
                root.descriptor.root_id,
                PRINCIPAL_A,
                fixture.deadline,
                fixture.cancellation,
            )
            fixture.clock.advance_ms(1)
        diagnostics = fixture.registry.diagnostics()
        self.assertEqual(diagnostics.dropped_event_count, 8)
        self.assertEqual(len(fixture.registry.drain_events()), 32)

    def test_parent_and_application_identity_normalization(self):
        fixture = RegistryFixture()
        application = descriptor(
            "app-1",
            kind=RootKind.APPLICATION,
            surface="process-app-1",
        )
        window = descriptor(
            "window-1",
            parent_provider_identity="app-1",
        )
        app_record, window_record = fixture.reconcile([application, window])
        self.assertEqual(
            window_record.descriptor.parent_root_id,
            app_record.descriptor.root_id,
        )
        self.assertEqual(
            window_record.descriptor.application_id,
            app_record.descriptor.application_id,
        )

    def test_replaced_parent_is_settled_before_child_links_are_resolved(self):
        fixture = RegistryFixture()
        old_parent, _ = fixture.reconcile(
            [
                descriptor(
                    "app-1",
                    surface="old-process",
                    kind=RootKind.APPLICATION,
                ),
                descriptor(
                    "window-1",
                    parent_provider_identity="app-1",
                ),
            ]
        )
        new_parent, child = fixture.reconcile(
            [
                descriptor(
                    "app-1",
                    surface="new-process",
                    kind=RootKind.APPLICATION,
                ),
                descriptor(
                    "window-1",
                    parent_provider_identity="app-1",
                ),
            ]
        )

        old_record = fixture.registry.lookup(
            old_parent.descriptor.root_id,
            PRINCIPAL_A,
        )
        self.assertEqual(old_record.lifecycle, RootLifecycle.RETIRING)
        self.assertEqual(
            child.descriptor.parent_root_id,
            new_parent.descriptor.root_id,
        )

    def test_supported_root_forest_shapes_normalize_without_identity_churn(self):
        fixture = RegistryFixture()
        roots = [
            descriptor(
                "desktop",
                pid=None,
                kind=RootKind.DESKTOP,
                title="Desktop",
            ),
            descriptor(
                "display",
                pid=None,
                kind=RootKind.DISPLAY,
                title="Display 1",
            ),
            descriptor("application", kind=RootKind.APPLICATION),
            descriptor("window", kind=RootKind.WINDOW),
            descriptor(
                "menu",
                kind=RootKind.MENU,
                transient=True,
                parent_provider_identity="window",
            ),
            descriptor(
                "sheet",
                kind=RootKind.SHEET,
                transient=True,
                parent_provider_identity="window",
            ),
            descriptor(
                "popover",
                kind=RootKind.POPOVER,
                transient=True,
                parent_provider_identity="window",
            ),
            descriptor(
                "dialog",
                kind=RootKind.DIALOG,
                transient=True,
                parent_provider_identity="window",
            ),
        ]
        first = fixture.reconcile(roots)
        refreshed = fixture.reconcile(roots)
        self.assertEqual(
            [item.descriptor.root_id for item in first],
            [item.descriptor.root_id for item in refreshed],
        )
        window_id = first[3].descriptor.root_id
        self.assertTrue(
            all(
                item.descriptor.parent_root_id == window_id
                for item in first[4:]
            )
        )

    def test_capabilities_are_deduplicated_and_normalized(self):
        fixture = RegistryFixture()
        native = descriptor().model_copy(
            update={
                "capabilities": [
                    RootCapability.SEMANTIC_OBSERVE,
                    RootCapability.SEMANTIC_ACTION,
                    RootCapability.SEMANTIC_OBSERVE,
                ]
            }
        )
        record = fixture.reconcile([native])[0]
        self.assertEqual(
            list(record.descriptor.capabilities),
            [
                RootCapability.SEMANTIC_ACTION,
                RootCapability.SEMANTIC_OBSERVE,
            ],
        )

    def test_query_filters_ranks_limits_and_marks_reason(self):
        fixture = RegistryFixture()
        fixture.reconcile(
            [
                descriptor("inactive", title="Editor", active=False),
                descriptor("active", title="Editor", pid=200, active=True),
                descriptor("other", title="Terminal", pid=300),
            ]
        )
        result = fixture.registry.query(
            RootQuery(query="Editor", limit=1),
            PRINCIPAL_A,
        )
        self.assertTrue(result.truncated)
        self.assertEqual(len(result.roots), 1)
        self.assertEqual(result.roots[0].pid, 200)
        self.assertEqual(result.roots[0].rank_reason, "active_surface")

    def test_successful_observation_recency_breaks_otherwise_equal_ranks(self):
        fixture = RegistryFixture()
        first, second = fixture.reconcile(
            [
                descriptor("window-1", title="Editor", pid=100),
                descriptor("window-2", title="Editor", pid=200),
            ]
        )
        fixture.clock.advance_ms(10)
        service = RootDiscoveryService(
            fixture.registry,
            fixture.identities.service_instance_id,
        )
        self.assertTrue(
            service.note_observed(
                second.descriptor.root_id,
                principal_hash=PRINCIPAL_A,
                observed_at=fixture.clock.wall_timestamp(),
            )
        )
        self.assertFalse(
            service.note_observed(
                second.descriptor.root_id,
                principal_hash=PRINCIPAL_B,
                observed_at=fixture.clock.wall_timestamp(),
            )
        )
        ranked = fixture.registry.query(RootQuery(), PRINCIPAL_A)
        self.assertEqual(ranked.roots[0].root_id, second.descriptor.root_id)
        self.assertIn(first.descriptor.root_id, [item.root_id for item in ranked.roots])

    def test_concurrent_discovery_converges_on_one_mapping(self):
        fixture = RegistryFixture()
        barrier = threading.Barrier(8)

        def discover(_):
            cancellation = ManualCancellation(clock=fixture.clock)
            barrier.wait()
            return fixture.registry.reconcile(
                fixture.batch([descriptor()]),
                fixture.deadline,
                cancellation,
            )[0].descriptor.root_id

        with concurrent.futures.ThreadPoolExecutor(max_workers=8) as executor:
            root_ids = list(executor.map(discover, range(8)))
        self.assertEqual(len(set(root_ids)), 1)
        self.assertEqual(fixture.registry.diagnostics().entries, 1)

    def test_browser_page_is_refused_until_delegation_exists(self):
        fixture = RegistryFixture()
        with self.assertRaises(UnsupportedRootKindError):
            fixture.reconcile(
                [descriptor("page", kind=RootKind.BROWSER_PAGE, pid=None)]
            )


class RootSchedulerLifecycleTests(unittest.TestCase):
    def test_registry_transitions_bound_and_release_real_scheduler_state(self):
        clock = ManualClock()
        scheduler = BoundedResourceScheduler(
            clock=clock,
            physical_input=PhysicalInputAuthority(clock=clock.monotonic_ns),
            pending_global_max=4,
            pending_owner_max=4,
            pending_resource_max=4,
            resource_entries_max=4,
        )
        fixture = RegistryFixture(
            lifecycle_sink=RootSchedulerLifecycle(scheduler),
        )

        fixture.reconcile([descriptor(transient=True)])
        self.assertEqual(scheduler.snapshot().resource_count, 1)
        self.assertEqual(scheduler.snapshot().resource_binding_count, 1)

        fixture.reconcile([])
        self.assertEqual(scheduler.snapshot().resource_count, 0)
        self.assertEqual(scheduler.snapshot().resource_binding_count, 0)

    def test_registry_publishes_active_retiring_and_retired_transitions(self):
        published = []
        fixture = RegistryFixture(
            durable_grace_ms=10,
            lifecycle_sink=published.append,
        )
        active = fixture.reconcile([descriptor()])[0]
        self.assertEqual(published[-1].lifecycle, RootLifecycle.ACTIVE)

        fixture.reconcile([])
        self.assertEqual(published[-1].lifecycle, RootLifecycle.RETIRING)
        fixture.clock.advance_ms(10)
        retired = fixture.registry.lookup(
            active.descriptor.root_id,
            PRINCIPAL_A,
        )
        self.assertEqual(retired.lifecycle, RootLifecycle.RETIRED)
        self.assertEqual(published[-1].lifecycle, RootLifecycle.RETIRED)

    def test_root_lifecycle_bridge_registers_and_retires_exact_scheduler_key(self):
        fixture = RegistryFixture()
        active = fixture.reconcile([descriptor()])[0]
        scheduler = RecordingResourceScheduler()
        lifecycle = RootSchedulerLifecycle(scheduler)

        lifecycle(active)
        lifecycle(active.model_copy(update={"lifecycle": RootLifecycle.RETIRING}))
        lifecycle(active.model_copy(update={"lifecycle": RootLifecycle.RETIRED}))

        key = root_resource_key(active)
        self.assertEqual(
            scheduler.calls[0].args,
            (key, active.descriptor.root_id, PRINCIPAL_A),
        )
        self.assertEqual(
            scheduler.calls[1].args,
            (key, active.descriptor.root_id),
        )
        self.assertEqual(scheduler.calls[1].method, "suspend_resource")
        self.assertEqual(
            scheduler.calls[2].args,
            (key, active.descriptor.root_id),
        )
        self.assertEqual(scheduler.calls[2].method, "retire_resource")


class RootDiscoveryServiceTests(unittest.TestCase):
    def test_visual_desktop_uses_the_physical_input_session_resource(self):
        for identity in ("x11::1", "windows-session:1", "macos-uid:501"):
            with self.subTest(identity=identity):
                from computer_controller.core.resource_keys import desktop_resource_key
                fixture = RegistryFixture()
                key = desktop_resource_key(identity)
                service = RootDiscoveryService(fixture.registry, fixture.identities.service_instance_id,
                                               desktop_resource_key=key)
                native = descriptor().model_copy(update={"kind": RootKind.DESKTOP})
                records = service.reconcile_provider_result(
                    AdapterEnumerateRootsResult(provider_generation=1, roots=[native]),
                    principal_hash=PRINCIPAL_A, provider="synthetic", authoritative=True,
                    discovered_at=fixture.clock.wall_timestamp(),
                    absolute_deadline_monotonic_ns=fixture.deadline, cancellation=fixture.cancellation,
                )
                self.assertEqual(root_resource_key(records[0]), key)
                self.assertEqual(records[0].native_surface_identity, identity)
                self.assertNotEqual(native.native_surface_identity, identity)

    def test_normalization_and_service_methods_share_the_registry(self):
        fixture = RegistryFixture()
        result = AdapterEnumerateRootsResult(
            provider_generation=1,
            roots=[descriptor()],
        )
        batch = normalize_root_discovery(
            result,
            principal_hash=PRINCIPAL_A,
            service_instance_id=fixture.identities.service_instance_id,
            provider="synthetic",
            authoritative=True,
            discovered_at=fixture.clock.wall_timestamp(),
        )
        self.assertEqual(batch.provider_generation, 1)
        self.assertFalse(hasattr(batch.descriptors[0], "root_id"))

        service = RootDiscoveryService(
            fixture.registry,
            fixture.identities.service_instance_id,
        )
        record = service.reconcile_provider_result(
            result,
            principal_hash=PRINCIPAL_A,
            provider="synthetic",
            authoritative=True,
            discovered_at=fixture.clock.wall_timestamp(),
            absolute_deadline_monotonic_ns=fixture.deadline,
            cancellation=fixture.cancellation,
        )[0]
        self.assertEqual(
            service.require_live(
                record.descriptor.root_id,
                principal_hash=PRINCIPAL_A,
            ),
            record,
        )
        with self.assertRaises(RootNotFoundError):
            service.cached_metadata(
                record.descriptor.root_id,
                principal_hash=PRINCIPAL_B,
            )


if __name__ == "__main__":
    unittest.main()
