import multiprocessing
import threading
import unittest
from unittest import mock

import computer_controller.core.semantic_worker as semantic_worker_module
from computer_controller.contracts.actions import ClickAction, PressAction
from computer_controller.contracts.base import UNSET, UnsetType
from computer_controller.contracts.outcomes import CleanupStatus
from computer_controller.contracts.roots import RootCapability, RootDescriptor
from computer_controller.contracts.scalars import LeaseMode, MouseButton, RootKind
from computer_controller.contracts.scheduler import (
    EpochPolicy,
    LeaseRelease,
    LeaseRequest,
    ResourceClaim,
)
from computer_controller.contracts.states import (
    InspectField,
    ProtectedFieldState,
    RootScope,
    SemanticActionName,
    SemanticExpandRequest,
    SemanticInspectRequest,
    SemanticObserveRequest,
    SemanticReadTextRequest,
    SemanticSearchRequest,
    SemanticView,
    TruncationReason,
)
from computer_controller.contracts.stores import (
    NativeLookOwner,
    RootLifecycle,
    RootRecord,
    StateFound,
    StatePurpose,
    StateStoreGet,
)
from computer_controller.contracts.targets import SemanticRefTarget
from computer_controller.contracts.testing import (
    ManualCancellation,
    ManualClock,
    SemanticProviderConformanceMixin,
    SyntheticSemanticWorkerClient,
    build_ax_node,
    build_ax_tree,
    semantic_text,
    synthetic_semantic_handler_factory,
)
from computer_controller.contracts.workers import (
    AxCommand,
    AxDispatchResult,
    AxDispatchSemanticPayload,
    AxProbePayload,
    AxRequestEnvelope,
    AxResponseEnvelope,
    AxSemanticTreeResult,
    NativeElementLocator,
)
from computer_controller.core.identities import OpaqueIdAuthority
from computer_controller.core.physical_input import PhysicalInputAuthority
from computer_controller.core.resource_lifecycle import root_resource_key
from computer_controller.core.scheduler import BoundedResourceScheduler
from computer_controller.core.semantic import (
    CachedSemanticReader,
    SemanticCapabilityError,
    SemanticContinuationError,
    SemanticCursorCodec,
    SemanticLiveReadUnsupported,
    SemanticReferenceError,
    SemanticStateUnavailable,
    SemanticTreeError,
)
from computer_controller.core.semantic_worker import (
    PipeSemanticWorkerClient,
    SemanticWorkerQueueFull,
    SemanticWorkerTerminationError,
    Slot0SemanticWorkerSupervisor,
)
from computer_controller.core.states import SemanticStateStore, StateStoreLimits
from computer_controller.services.semantic import (
    SemanticActionUnsupported,
    SemanticDispatchFailure,
    SemanticDispatchLease,
    SemanticObservationRefused,
    SemanticObservationService,
    semantic_action_name,
)


class LeaseIds:
    def __init__(self) -> None:
        self.next_value = 1

    def __call__(self) -> str:
        value = self.next_value
        self.next_value += 1
        return f"lease_semantic_{value}"


class SemanticFixture:
    def __init__(
        self,
        *,
        tree: AxSemanticTreeResult | None = None,
        outline_nodes_max: int = 3,
        native_look_ttl_ms: int = 60_000,
    ) -> None:
        self.clock = ManualClock()
        self.identities = OpaqueIdAuthority(key=b"i" * 32)
        self.principal = self.identities.principal_hash("semantic-test")
        self.root = RootRecord(
            contract_version=1,
            descriptor=RootDescriptor(
                root_id=self.identities.new_root_id(self.principal),
                root_generation=1,
                kind=RootKind.WINDOW,
                provider="synthetic",
                active=True,
                focused=True,
                transient=False,
                capabilities=[
                    RootCapability.SEMANTIC_OBSERVE,
                    RootCapability.SEMANTIC_ACTION,
                ],
                discovered_at="2026-01-01T00:00:00.000Z",
                last_seen_at="2026-01-01T00:00:00.000Z",
            ),
            principal_hash=self.principal,
            service_instance_id=self.identities.service_instance_id,
            provider_identity="synthetic-window-1",
            native_surface_identity="synthetic-surface-1",
            provider_generation=1,
            lifecycle=RootLifecycle.ACTIVE,
        )
        self.scheduler = BoundedResourceScheduler(
            clock=self.clock,
            physical_input=PhysicalInputAuthority(clock=self.clock.monotonic_ns),
            pending_global_max=8,
            pending_owner_max=4,
            pending_resource_max=4,
            resource_entries_max=32,
            lease_id_factory=LeaseIds(),
            wait_poll_seconds=0.002,
        )
        self.resource_key = root_resource_key(self.root)
        self.scheduler.register_resource(
            self.resource_key,
            self.root.descriptor.root_id,
            self.principal,
        )
        self.worker = SyntheticSemanticWorkerClient(tree=tree)
        self.store = SemanticStateStore(
            service_instance_id=self.identities.service_instance_id,
            clock=self.clock,
            limits=StateStoreLimits(
                ttl_ms=60_000,
                global_count=16,
                bytes_max=16_000_000,
                per_root_count=8,
                nodes_max=5_000,
                depth_max=100,
                native_looks_max=8,
                native_look_ttl_ms=native_look_ttl_ms,
            ),
            release_native_look=self.worker_release,
        )
        self.reader = CachedSemanticReader(
            self.store,
            SemanticCursorCodec(b"c" * 32),
            self.identities.service_instance_id,
        )
        self.service = SemanticObservationService(
            identities=self.identities,
            clock=self.clock,
            scheduler=self.scheduler,
            state_store=self.store,
            worker=self.worker,
            reader=self.reader,
            state_ttl_ms=60_000,
            nodes_max=5_000,
            depth_max=100,
            outline_nodes_max=outline_nodes_max,
        )
        self.cancellation = ManualCancellation(clock=self.clock)

    def worker_release(self, owner) -> None:
        self.service.release_native_look(owner)

    def observe(self, **updates):
        values = {
            "scope": RootScope(
                type="root",
                root_id=self.root.descriptor.root_id,
            ),
            "retain": True,
            "max_nodes": 5_000,
            "max_depth": 100,
        }
        values.update(updates)
        return self.service.observe(
            SemanticObserveRequest(**values),
            root=self.root,
            principal_hash=self.principal,
            absolute_deadline_monotonic_ns=(
                self.clock.monotonic_ns() + 5_000_000_000
            ),
            cancellation=self.cancellation,
        )

    def dispatch(self, state_id, action):
        deadline = self.clock.monotonic_ns() + 5_000_000_000
        transaction_id = self.identities.new_transaction_id(self.principal)
        request_id = self.identities.new_request_id()
        epoch = self.scheduler.current_epoch(self.resource_key)
        grant = self.scheduler.acquire(
            LeaseRequest(
                contract_version=1,
                request_id=request_id,
                transaction_id=transaction_id,
                principal_hash=self.principal,
                claims=[
                    ResourceClaim(
                        resource_key=self.resource_key,
                        mode=LeaseMode.WRITE,
                        expected_epoch=epoch,
                        epoch_policy=EpochPolicy.EQUAL,
                        mutation=True,
                    )
                ],
                absolute_deadline_monotonic_ns=deadline,
                cancellation_id=self.cancellation.cancellation_id,
            ),
            self.cancellation,
        )
        try:
            return self.service.dispatch(
                state_id=state_id,
                action=action,
                transaction_id=transaction_id,
                action_index=0,
                lease=SemanticDispatchLease(
                    lease_id=grant.lease_id,
                    request_id=request_id,
                    resource_key=self.resource_key,
                    base_resource_epoch=epoch,
                    resource_epoch=epoch,
                ),
                principal_hash=self.principal,
                absolute_deadline_monotonic_ns=deadline,
                cancellation=self.cancellation,
            )
        finally:
            self.scheduler.release(
                LeaseRelease(
                    contract_version=1,
                    lease_id=grant.lease_id,
                    cleanup_status=CleanupStatus.NOT_NEEDED,
                    released_at_monotonic_ns=self.clock.monotonic_ns(),
                )
            )


def wide_tree(count: int = 12) -> AxSemanticTreeResult:
    children = list(range(1, count))
    nodes = [build_ax_node(0, child_indices=children, role="application")]
    nodes.extend(
        build_ax_node(
            index,
            parent_index=0,
            name=("Needle target" if index == count - 1 else f"Item {index}"),
            text=("A😀BC" if index == 1 else None),
        )
        for index in children
    )
    return build_ax_tree(nodes)


def deep_tree(maximum_depth: int = 5) -> AxSemanticTreeResult:
    nodes = [
        build_ax_node(
            index,
            parent_index=(index - 1 if index else None),
            child_indices=([index + 1] if index < maximum_depth else []),
        )
        for index in range(maximum_depth + 1)
    ]
    return build_ax_tree(nodes)


def tamper_cursor(cursor: str) -> str:
    version, payload, tag = cursor.split(".", 2)
    replacement = "A" if tag[0] != "A" else "B"
    return f"{version}.{payload}.{replacement}{tag[1:]}"


class SyntheticSemanticProviderConformanceTests(
    SemanticProviderConformanceMixin,
    unittest.TestCase,
):
    def make_semantic_provider_client(self):
        return SyntheticSemanticWorkerClient(tree=wide_tree())


class SemanticPipelineTests(unittest.TestCase):
    def test_existing_lease_accepts_current_epoch_across_multiple_actions(self):
        fixture = SemanticFixture(
            tree=build_ax_tree(
                [build_ax_node(0, states=("enabled", "visible"))]
            )
        )
        state = fixture.observe().state
        deadline = fixture.clock.monotonic_ns() + 5_000_000_000
        transaction_id = fixture.identities.new_transaction_id(
            fixture.principal
        )
        request_id = fixture.identities.new_request_id()
        grant = fixture.scheduler.acquire(
            LeaseRequest(
                contract_version=1,
                request_id=request_id,
                transaction_id=transaction_id,
                principal_hash=fixture.principal,
                claims=[
                    ResourceClaim(
                        resource_key=fixture.resource_key,
                        mode=LeaseMode.WRITE,
                        expected_epoch=0,
                        epoch_policy=EpochPolicy.EQUAL,
                        mutation=True,
                    )
                ],
                absolute_deadline_monotonic_ns=deadline,
                cancellation_id=fixture.cancellation.cancellation_id,
            ),
            fixture.cancellation,
        )
        action = ClickAction(
            action="click",
            target=SemanticRefTarget(ref="@e1"),
        )

        try:
            first = fixture.service.dispatch_classified(
                state_id=state.header.state_id,
                action=action,
                transaction_id=transaction_id,
                action_index=0,
                lease=SemanticDispatchLease(
                    lease_id=grant.lease_id,
                    request_id=request_id,
                    resource_key=fixture.resource_key,
                    base_resource_epoch=0,
                    resource_epoch=0,
                ),
                principal_hash=fixture.principal,
                absolute_deadline_monotonic_ns=deadline,
                cancellation=fixture.cancellation,
            )
            self.assertTrue(first.result.provider_accepted)
            self.assertEqual(
                fixture.scheduler.current_epoch(fixture.resource_key),
                1,
            )

            second = fixture.service.dispatch_classified(
                state_id=state.header.state_id,
                action=action,
                transaction_id=transaction_id,
                action_index=1,
                lease=SemanticDispatchLease(
                    lease_id=grant.lease_id,
                    request_id=request_id,
                    resource_key=fixture.resource_key,
                    base_resource_epoch=0,
                    resource_epoch=1,
                ),
                principal_hash=fixture.principal,
                absolute_deadline_monotonic_ns=deadline,
                cancellation=fixture.cancellation,
            )

            self.assertTrue(second.result.provider_accepted)
            self.assertEqual(
                fixture.scheduler.current_epoch(fixture.resource_key),
                2,
            )
        finally:
            fixture.scheduler.release(
                LeaseRelease(
                    contract_version=1,
                    lease_id=grant.lease_id,
                    cleanup_status=CleanupStatus.NOT_NEEDED,
                    released_at_monotonic_ns=fixture.clock.monotonic_ns(),
                )
            )

    def test_successor_cancelled_after_worker_return_is_not_published(self):
        fixture = SemanticFixture(tree=wide_tree())
        base_summary = fixture.observe().state
        found = fixture.store.get(
            StateStoreGet(
                state_id=base_summary.header.state_id,
                principal_hash=fixture.principal,
                purpose=StatePurpose.READ,
            )
        )
        self.assertIsInstance(found, StateFound)
        fixture.worker.tree = fixture.worker.tree.model_copy(
            update={"look_id": "look_synthetic_successor"}
        )
        cancellation = ManualCancellation(
            "cancel_semantic_successor",
            clock=fixture.clock,
        )
        send = fixture.worker.send

        def send_then_cancel(request):
            response = send(request)
            if request.command == AxCommand.OBSERVE_SEMANTIC:
                cancellation.cancel()
            return response

        fixture.worker.send = send_then_cancel

        with self.assertRaisesRegex(RuntimeError, "cancelled"):
            fixture.service.capture_successor(
                base_state=found.record,
                root=fixture.root,
                lease=SemanticDispatchLease(
                    lease_id="lease_semantic_successor",
                    request_id="req_semantic_successor",
                    resource_key=fixture.resource_key,
                    base_resource_epoch=0,
                    resource_epoch=0,
                ),
                predecessor_state_id=base_summary.header.state_id,
                principal_hash=fixture.principal,
                absolute_deadline_monotonic_ns=(
                    fixture.clock.monotonic_ns() + 5_000_000_000
                ),
                cancellation=cancellation,
            )

        self.assertEqual(fixture.store.diagnostics().entries, 1)
        self.assertEqual(
            fixture.store.relations_from(base_summary.header.state_id),
            (),
        )
        self.assertIn(
            "look_synthetic_successor",
            fixture.worker.released_looks,
        )

    def test_successor_cancelled_after_store_put_is_evicted(self):
        fixture = SemanticFixture(tree=wide_tree())
        base_summary = fixture.observe().state
        found = fixture.store.get(
            StateStoreGet(
                state_id=base_summary.header.state_id,
                principal_hash=fixture.principal,
                purpose=StatePurpose.READ,
            )
        )
        self.assertIsInstance(found, StateFound)
        fixture.worker.tree = fixture.worker.tree.model_copy(
            update={"look_id": "look_synthetic_stored_successor"}
        )
        cancellation = ManualCancellation(
            "cancel_semantic_after_put",
            clock=fixture.clock,
        )
        put = fixture.store.put

        def put_then_cancel(request):
            put(request)
            cancellation.cancel()

        fixture.store.put = put_then_cancel

        with self.assertRaisesRegex(RuntimeError, "cancelled"):
            fixture.service.capture_successor(
                base_state=found.record,
                root=fixture.root,
                lease=SemanticDispatchLease(
                    lease_id="lease_semantic_stored_successor",
                    request_id="req_semantic_stored_successor",
                    resource_key=fixture.resource_key,
                    base_resource_epoch=0,
                    resource_epoch=0,
                ),
                predecessor_state_id=base_summary.header.state_id,
                principal_hash=fixture.principal,
                absolute_deadline_monotonic_ns=(
                    fixture.clock.monotonic_ns() + 5_000_000_000
                ),
                cancellation=cancellation,
            )

        self.assertEqual(fixture.store.diagnostics().entries, 1)
        self.assertEqual(
            fixture.store.relations_from(base_summary.header.state_id),
            (),
        )
        self.assertIn(
            "look_synthetic_stored_successor",
            fixture.worker.released_looks,
        )

    def test_successor_rollback_failure_is_surfaced_and_releases_look(self):
        fixture = SemanticFixture(tree=wide_tree())
        base_summary = fixture.observe().state
        found = fixture.store.get(
            StateStoreGet(
                state_id=base_summary.header.state_id,
                principal_hash=fixture.principal,
                purpose=StatePurpose.READ,
            )
        )
        self.assertIsInstance(found, StateFound)
        fixture.worker.tree = fixture.worker.tree.model_copy(
            update={"look_id": "look_synthetic_failed_rollback"}
        )
        cancellation = ManualCancellation(
            "cancel_semantic_failed_rollback",
            clock=fixture.clock,
        )
        put = fixture.store.put

        def put_then_cancel(request):
            put(request)
            cancellation.cancel()

        def fail_evict(event):
            del event
            raise RuntimeError("synthetic semantic rollback failure")

        fixture.store.put = put_then_cancel
        fixture.store.evict = fail_evict

        with self.assertRaisesRegex(RuntimeError, "semantic rollback failure"):
            fixture.service.capture_successor(
                base_state=found.record,
                root=fixture.root,
                lease=SemanticDispatchLease(
                    lease_id="lease_semantic_failed_rollback",
                    request_id="req_semantic_failed_rollback",
                    resource_key=fixture.resource_key,
                    base_resource_epoch=0,
                    resource_epoch=0,
                ),
                predecessor_state_id=base_summary.header.state_id,
                principal_hash=fixture.principal,
                absolute_deadline_monotonic_ns=(
                    fixture.clock.monotonic_ns() + 5_000_000_000
                ),
                cancellation=cancellation,
            )

        self.assertIn(
            "look_synthetic_failed_rollback",
            fixture.worker.released_looks,
        )

    def test_folded_outline_retains_omitted_nodes_for_cached_search(self):
        fixture = SemanticFixture(tree=wide_tree(250), outline_nodes_max=3)
        observed = fixture.observe()

        self.assertEqual(observed.state.counts.retained_nodes, 250)
        self.assertEqual(observed.state.counts.returned_nodes, 3)
        self.assertNotIn("@e250", [node.ref for node in observed.state.outline])
        result = fixture.service.search(
            SemanticSearchRequest(
                state_id=observed.state.header.state_id,
                query="needle",
            ),
            principal_hash=fixture.principal,
        )
        self.assertEqual([match.node.ref for match in result.matches], ["@e250"])
        self.assertEqual(fixture.scheduler.snapshot().active_lease_count, 0)

    def test_refs_and_folded_outline_are_deterministic(self):
        tree = wide_tree()
        first = SemanticFixture(tree=tree).observe().state
        second = SemanticFixture(tree=tree).observe().state

        self.assertEqual(
            [node.ref for node in first.outline],
            [node.ref for node in second.outline],
        )
        self.assertEqual([node.ref for node in first.outline], ["@e1", "@e2", "@e3"])

    def test_topology_and_requested_node_bounds_fail_before_publication(self):
        fixture = SemanticFixture(tree=wide_tree(4))
        with self.assertRaisesRegex(SemanticTreeError, "node limit"):
            fixture.observe(max_nodes=3)
        self.assertEqual(fixture.store.diagnostics().entries, 0)
        self.assertEqual(fixture.worker.released_looks, ["look_synthetic_1"])
        self.assertEqual(fixture.scheduler.snapshot().active_lease_count, 0)

        invalid_trees = {
            "cycle": build_ax_tree(
                [
                    build_ax_node(0, parent_index=1, child_indices=[1]),
                    build_ax_node(1, parent_index=0, child_indices=[0]),
                ]
            ),
            "parent mismatch": build_ax_tree(
                [
                    build_ax_node(0),
                    build_ax_node(1, parent_index=0),
                ]
            ),
            "duplicate identity": build_ax_tree(
                [
                    build_ax_node(0, child_indices=[1]),
                    build_ax_node(0, parent_index=0),
                ]
            ),
            "duplicate token": build_ax_tree(
                [
                    build_ax_node(0, child_indices=[1]),
                    build_ax_node(1, parent_index=0).model_copy(
                        update={"native_element_token": "native-token-0"}
                    ),
                ]
            ),
            "child out of range": build_ax_tree(
                [build_ax_node(0, child_indices=[3])]
            ),
        }
        for label, tree in invalid_trees.items():
            with self.subTest(label=label):
                isolated = SemanticFixture(tree=tree)
                with self.assertRaises(SemanticTreeError):
                    isolated.observe()
                self.assertEqual(isolated.store.diagnostics().entries, 0)

    def test_deep_tree_honors_collection_and_expand_depth_bounds(self):
        rejected = SemanticFixture(tree=deep_tree(5))
        with self.assertRaisesRegex(SemanticTreeError, "depth"):
            rejected.observe(max_depth=4)
        self.assertEqual(rejected.store.diagnostics().entries, 0)
        self.assertEqual(rejected.scheduler.snapshot().active_lease_count, 0)

        fixture = SemanticFixture(tree=deep_tree(5))
        state_id = fixture.observe(max_depth=5).state.header.state_id
        expanded = fixture.service.expand(
            SemanticExpandRequest(
                state_id=state_id,
                ref="@e1",
                depth=3,
                max_nodes=10,
            ),
            principal_hash=fixture.principal,
        )
        self.assertEqual([node.ref for node in expanded.nodes], ["@e2", "@e3", "@e4"])
        self.assertTrue(expanded.page.complete)

    def test_observation_scope_and_root_authority_fail_before_worker_use(self):
        fixture = SemanticFixture(tree=wide_tree())
        different_root_id = fixture.identities.new_root_id(fixture.principal)
        with self.assertRaises(SemanticObservationRefused):
            fixture.observe(
                scope=RootScope(type="root", root_id=different_root_id)
            )
        with self.assertRaises(SemanticObservationRefused):
            fixture.service.observe(
                SemanticObserveRequest(
                    scope=RootScope(
                        type="root",
                        root_id=fixture.root.descriptor.root_id,
                    )
                ),
                root=fixture.root,
                principal_hash="f" * 64,
                absolute_deadline_monotonic_ns=(
                    fixture.clock.monotonic_ns() + 5_000_000_000
                ),
                cancellation=fixture.cancellation,
            )
        self.assertEqual(fixture.worker.requests, [])
        self.assertEqual(fixture.scheduler.snapshot().active_lease_count, 0)

    def test_primary_observation_failure_survives_cleanup_failures(self):
        fixture = SemanticFixture(tree=wide_tree(4))
        scheduler_release = fixture.scheduler.release
        cleanup_calls: list[str] = []

        def fail_look_release(owner):
            del owner
            cleanup_calls.append("look")
            raise RuntimeError("synthetic look cleanup failure")

        def release_then_fail(request):
            cleanup_calls.append("lease")
            scheduler_release(request)
            raise RuntimeError("synthetic lease cleanup failure")

        fixture.service.release_native_look = fail_look_release
        fixture.scheduler.release = release_then_fail
        with self.assertRaisesRegex(SemanticTreeError, "node limit"):
            fixture.observe(max_nodes=3)
        self.assertEqual(cleanup_calls, ["look", "lease"])
        self.assertEqual(fixture.scheduler.snapshot().active_lease_count, 0)

    def test_cleanup_failure_propagates_after_successful_observation(self):
        fixture = SemanticFixture(tree=wide_tree())
        scheduler_release = fixture.scheduler.release

        def release_then_fail(request):
            scheduler_release(request)
            raise RuntimeError("synthetic lease cleanup failure")

        fixture.scheduler.release = release_then_fail
        with self.assertRaisesRegex(RuntimeError, "lease cleanup failure"):
            fixture.observe()
        self.assertEqual(fixture.store.diagnostics().entries, 1)
        self.assertEqual(fixture.scheduler.snapshot().active_lease_count, 0)

    def test_truncation_frontier_is_state_scoped_and_deterministic(self):
        tree = wide_tree(4).model_copy(
            update={
                "truncated": True,
                "truncation_reason": TruncationReason.NODE_LIMIT,
                "frontier_indices": [3],
            }
        )
        fixture = SemanticFixture(tree=tree)
        state = fixture.observe().state
        self.assertTrue(state.truncation.truncated)
        self.assertEqual(state.truncation.reason, TruncationReason.NODE_LIMIT)
        self.assertEqual(state.truncation.frontier_refs, ["@e4"])
        self.assertEqual(state.counts.truncated_nodes, 1)

        exported = SemanticFixture(tree=tree).observe(retain=False).export
        self.assertEqual(exported.truncation.frontier_refs, [])
        self.assertEqual(exported.counts.truncated_nodes, 1)
        self.assertNotIn("@e", str(exported.to_wire()))

    def test_field_limits_are_enforced_and_report_original_lengths(self):
        node = build_ax_node(
            0,
            name="abcdef",
            text="text-value",
            value="scalar-value",
        ).model_copy(
            update={
                "description": semantic_text("description-value")
            }
        )
        fixture = SemanticFixture(tree=build_ax_tree([node]))
        public = fixture.observe(
            name_limit=3,
            description_limit=4,
            value_limit=5,
            context_name_limit=2,
        ).state.outline[0]

        self.assertEqual(public.name.value, "abc")
        self.assertTrue(public.name.truncated)
        self.assertEqual(public.name.original_length, 6)
        self.assertEqual(public.description.value, "desc")
        self.assertEqual(public.description.original_length, 17)
        self.assertEqual(public.value.value, "scala")
        self.assertEqual(public.value.original_length, 12)
        self.assertEqual(public.text.value, "text-")
        self.assertEqual(public.text.original_length, 10)
        observe_payload = fixture.worker.requests[0].payload
        self.assertEqual(observe_payload.context_name_limit, 2)

    def test_progressive_reads_use_complete_retained_fields(self):
        node = build_ax_node(
            0,
            name="name-before-hidden-suffix",
            text="A😀BCDEF",
            value="value-before-hidden-suffix",
        ).model_copy(
            update={
                "description": semantic_text(
                    "description-before-hidden-suffix"
                )
            }
        )
        fixture = SemanticFixture(tree=build_ax_tree([node]))
        state = fixture.observe(
            name_limit=4,
            description_limit=5,
            value_limit=3,
        ).state
        self.assertEqual(state.outline[0].text.value, "A😀B")

        first = fixture.service.read_text(
            SemanticReadTextRequest(
                state_id=state.header.state_id,
                ref="@e1",
                offset=0,
                length=4,
            ),
            principal_hash=fixture.principal,
        )
        second = fixture.service.read_text(
            SemanticReadTextRequest(
                state_id=state.header.state_id,
                ref="@e1",
                offset=first.next_offset,
                length=4,
            ),
            principal_hash=fixture.principal,
        )
        self.assertEqual(first.text.value, "A😀BC")
        self.assertFalse(first.complete)
        self.assertEqual(second.text.value, "DEF")
        self.assertTrue(second.complete)

        inspected = fixture.service.inspect(
            SemanticInspectRequest(
                state_id=state.header.state_id,
                ref="@e1",
                fields=[
                    InspectField.NAME,
                    InspectField.DESCRIPTION,
                    InspectField.VALUE,
                    InspectField.TEXT,
                ],
            ),
            principal_hash=fixture.principal,
        )
        self.assertEqual(inspected.node.name.value, "name-before-hidden-suffix")
        self.assertEqual(
            inspected.node.description.value,
            "description-before-hidden-suffix",
        )
        self.assertEqual(
            inspected.node.value.value,
            "value-before-hidden-suffix",
        )
        self.assertEqual(inspected.node.text.value, "A😀BCDEF")

        hidden_match = fixture.service.search(
            SemanticSearchRequest(
                state_id=state.header.state_id,
                query="hidden-suffix",
            ),
            principal_hash=fixture.principal,
        )
        self.assertEqual([match.node.ref for match in hidden_match.matches], ["@e1"])

    def test_observation_filters_return_only_matches_and_required_ancestors(self):
        fixture = SemanticFixture(tree=wide_tree(), outline_nodes_max=3)
        state = fixture.observe(query="needle").state
        self.assertEqual([node.ref for node in state.outline], ["@e1", "@e12"])
        self.assertEqual(state.counts.filtered_nodes, 11)

        empty = SemanticFixture(tree=wide_tree(), outline_nodes_max=3).observe(
            query="does-not-exist"
        ).state
        self.assertEqual(empty.outline, [])
        self.assertEqual(empty.counts.returned_nodes, 0)

    def test_osworld_xml_view_fails_closed_until_implemented(self):
        fixture = SemanticFixture(tree=wide_tree())
        with self.assertRaisesRegex(
            SemanticObservationRefused,
            "not implemented",
        ):
            fixture.observe(view=SemanticView.OSWORLD_XML)
        self.assertEqual(fixture.worker.requests, [])

    def test_protected_values_remain_redacted_across_cached_reads(self):
        protected = build_ax_node(
            0,
            name="Password",
            value="secret-value",
            text="secret-text",
            protected=True,
        )
        fixture = SemanticFixture(tree=build_ax_tree([protected]))
        state = fixture.observe().state
        worker_calls = len(fixture.worker.requests)
        node = state.outline[0]
        self.assertEqual(node.value.status, ProtectedFieldState.REDACTED)
        self.assertEqual(node.text.status, ProtectedFieldState.REDACTED)

        search = fixture.service.search(
            SemanticSearchRequest(state_id=state.header.state_id, query="secret"),
            principal_hash=fixture.principal,
        )
        self.assertEqual(search.matches, [])
        inspect = fixture.service.inspect(
            SemanticInspectRequest(
                state_id=state.header.state_id,
                ref="@e1",
                fields=[InspectField.VALUE, InspectField.TEXT],
            ),
            principal_hash=fixture.principal,
        )
        self.assertEqual(inspect.node.value.status, ProtectedFieldState.REDACTED)
        self.assertEqual(inspect.node.text.status, ProtectedFieldState.REDACTED)
        read = fixture.service.read_text(
            SemanticReadTextRequest(
                state_id=state.header.state_id,
                ref="@e1",
            ),
            principal_hash=fixture.principal,
        )
        self.assertEqual(read.text.status, ProtectedFieldState.REDACTED)
        error = SemanticReferenceError("semantic reference is not in this state")
        self.assertNotIn("secret", str(error))
        self.assertEqual(len(fixture.worker.requests), worker_calls)

    def test_unicode_text_paging_uses_scalar_offsets(self):
        fixture = SemanticFixture(tree=wide_tree())
        state = fixture.observe().state
        first = fixture.service.read_text(
            SemanticReadTextRequest(
                state_id=state.header.state_id,
                ref="@e2",
                offset=1,
                length=2,
            ),
            principal_hash=fixture.principal,
        )
        self.assertEqual(first.text.value, "😀B")
        self.assertEqual(first.next_offset, 3)
        self.assertFalse(first.complete)

    def test_search_and_expand_cursors_are_authenticated_and_bound(self):
        fixture = SemanticFixture(tree=wide_tree())
        state_id = fixture.observe().state.header.state_id
        worker_calls = len(fixture.worker.requests)
        first = fixture.service.search(
            SemanticSearchRequest(state_id=state_id, query="item", limit=2),
            principal_hash=fixture.principal,
        )
        self.assertFalse(first.page.complete)
        cursor = first.page.next_cursor
        self.assertNotIsInstance(cursor, UnsetType)
        second = fixture.service.search(
            SemanticSearchRequest(
                state_id=state_id,
                query="item",
                limit=2,
                cursor=cursor,
            ),
            principal_hash=fixture.principal,
        )
        self.assertNotEqual(
            [item.node.ref for item in first.matches],
            [item.node.ref for item in second.matches],
        )
        with self.assertRaises(SemanticContinuationError):
            fixture.service.search(
                SemanticSearchRequest(
                    state_id=state_id,
                    query="different",
                    cursor=cursor,
                ),
                principal_hash=fixture.principal,
            )
        with self.assertRaises(SemanticContinuationError):
            fixture.service.search(
                SemanticSearchRequest(
                    state_id=state_id,
                    query="item",
                    cursor=tamper_cursor(cursor),
                ),
                principal_hash=fixture.principal,
            )

        expanded = fixture.service.expand(
            SemanticExpandRequest(
                state_id=state_id,
                ref="@e1",
                depth=1,
                max_nodes=2,
            ),
            principal_hash=fixture.principal,
        )
        self.assertEqual([node.ref for node in expanded.nodes], ["@e2", "@e3"])
        self.assertFalse(expanded.page.complete)
        expand_cursor = expanded.page.next_cursor
        self.assertNotIsInstance(expand_cursor, UnsetType)
        continued = fixture.service.expand(
            SemanticExpandRequest(
                state_id=state_id,
                ref="@e1",
                depth=1,
                max_nodes=2,
                cursor=expand_cursor,
            ),
            principal_hash=fixture.principal,
        )
        self.assertEqual([node.ref for node in continued.nodes], ["@e4", "@e5"])
        with self.assertRaises(SemanticContinuationError):
            fixture.service.expand(
                SemanticExpandRequest(
                    state_id=state_id,
                    ref="@e1",
                    depth=1,
                    max_nodes=2,
                    cursor=tamper_cursor(expand_cursor),
                ),
                principal_hash=fixture.principal,
            )
        self.assertEqual(len(fixture.worker.requests), worker_calls)

    def test_phase_one_live_progressive_reads_fail_closed(self):
        fixture = SemanticFixture(tree=wide_tree())
        state_id = fixture.observe().state.header.state_id
        with self.assertRaises(SemanticLiveReadUnsupported):
            fixture.service.expand(
                SemanticExpandRequest(
                    state_id=state_id,
                    ref="@e1",
                    refresh=True,
                ),
                principal_hash=fixture.principal,
            )
        with self.assertRaises(SemanticLiveReadUnsupported):
            fixture.service.read_text(
                SemanticReadTextRequest(
                    state_id=state_id,
                    ref="@e2",
                    source="live",
                ),
                principal_hash=fixture.principal,
            )

    def test_inspect_returns_only_requested_optional_fields(self):
        fixture = SemanticFixture(tree=wide_tree())
        state_id = fixture.observe().state.header.state_id
        result = fixture.service.inspect(
            SemanticInspectRequest(
                state_id=state_id,
                ref="@e2",
                fields=[InspectField.NAME],
            ),
            principal_hash=fixture.principal,
        )
        self.assertEqual(result.node.name.status, ProtectedFieldState.PRESENT)
        self.assertEqual(
            result.node.description.status,
            ProtectedFieldState.NOT_COLLECTED,
        )
        self.assertEqual(result.node.actions, [])

    def test_semantic_click_mapping_uses_advertised_actions(self):
        target = SemanticRefTarget(ref="@e1")
        left = ClickAction(action="click", target=target)
        right = ClickAction(
            action="click",
            target=target,
            button=MouseButton.RIGHT,
        )

        self.assertEqual(
            semantic_action_name(left, [SemanticActionName.PRESS]),
            SemanticActionName.PRESS,
        )
        self.assertEqual(
            semantic_action_name(left, [SemanticActionName.INVOKE]),
            SemanticActionName.INVOKE,
        )
        self.assertEqual(
            semantic_action_name(
                left,
                [SemanticActionName.INVOKE, SemanticActionName.PRESS],
            ),
            SemanticActionName.PRESS,
        )
        self.assertEqual(
            semantic_action_name(right, [SemanticActionName.SHOW_MENU]),
            SemanticActionName.SHOW_MENU,
        )

        with self.assertRaises(SemanticCapabilityError) as missing_normal:
            semantic_action_name(left, [SemanticActionName.FOCUS])
        self.assertEqual(
            missing_normal.exception.actions,
            (SemanticActionName.PRESS, SemanticActionName.INVOKE),
        )
        with self.assertRaises(SemanticCapabilityError) as missing_menu:
            semantic_action_name(right, [SemanticActionName.PRESS])
        self.assertEqual(missing_menu.exception.action, SemanticActionName.SHOW_MENU)

        for click, reason in (
            (
                ClickAction(
                    action="click",
                    target=target,
                    button=MouseButton.MIDDLE,
                ),
                "semantic middle-click is unsupported",
            ),
            (
                ClickAction(action="click", target=target, count=2),
                "semantic multi-click is unsupported; use count=1",
            ),
        ):
            with self.subTest(reason=reason), self.assertRaises(
                SemanticActionUnsupported
            ) as unsupported:
                semantic_action_name(click, [SemanticActionName.PRESS])
            self.assertEqual(unsupported.exception.reason, reason)

    def test_semantic_click_dispatch_preserves_selected_provider_operation(self):
        for button, advertised, expected in (
            (MouseButton.LEFT, SemanticActionName.INVOKE, SemanticActionName.INVOKE),
            (
                MouseButton.RIGHT,
                SemanticActionName.SHOW_MENU,
                SemanticActionName.SHOW_MENU,
            ),
        ):
            with self.subTest(button=button.value):
                fixture = SemanticFixture(
                    tree=build_ax_tree([build_ax_node(1, actions=[advertised])])
                )
                state_id = fixture.observe().state.header.state_id
                result = fixture.dispatch(
                    state_id,
                    ClickAction(
                        action="click",
                        target=SemanticRefTarget(ref="@e1"),
                        button=button,
                    ),
                )

                self.assertEqual(result.provider_operation, expected)
                resolve = fixture.worker.requests[-2].payload
                self.assertEqual(resolve.required_action, expected)

    def test_exact_dispatch_requires_capability_and_current_look_generation(self):
        fixture = SemanticFixture(tree=wide_tree())
        state_id = fixture.observe().state.header.state_id
        result = fixture.dispatch(
            state_id,
            PressAction(
                action="press",
                target=SemanticRefTarget(ref="@e2"),
            ),
        )
        deadline = fixture.clock.monotonic_ns() + 5_000_000_000
        self.assertTrue(result.call_started)
        self.assertTrue(result.call_returned)
        self.assertTrue(result.provider_accepted)
        self.assertEqual(result.provider_readback, {"accepted": True})
        self.assertEqual(result.provider_operation, SemanticActionName.PRESS)
        self.assertEqual(
            [request.command for request in fixture.worker.requests][-2:],
            [AxCommand.RESOLVE_TARGET, AxCommand.DISPATCH_SEMANTIC],
        )
        scheduler = fixture.scheduler.snapshot()
        self.assertEqual(scheduler.physical_pending_count, 0)
        self.assertEqual(scheduler.physical_token_count, 0)
        self.assertEqual(fixture.scheduler.current_epoch(fixture.resource_key), 1)

        with self.assertRaises(SemanticCapabilityError):
            fixture.service.resolve_target(
                state_id=state_id,
                ref="@e2",
                required_action=SemanticActionName.SET_TEXT,
                principal_hash=fixture.principal,
                absolute_deadline_monotonic_ns=deadline,
                cancellation=fixture.cancellation,
            )
        fixture.worker.generation += 1
        with self.assertRaisesRegex(SemanticStateUnavailable, "unavailable"):
            fixture.service.resolve_target(
                state_id=state_id,
                ref="@e2",
                required_action=SemanticActionName.PRESS,
                principal_hash=fixture.principal,
                absolute_deadline_monotonic_ns=deadline,
                cancellation=fixture.cancellation,
            )

    def test_contradictory_dispatch_facts_are_rejected_after_epoch_advance(self):
        with self.assertRaisesRegex(ValueError, "acceptance requires"):
            AxDispatchResult(
                path_name="synthetic.invalid",
                provider_operation=SemanticActionName.PRESS,
                call_started=False,
                call_returned=False,
                provider_accepted=True,
                cleanup_status=CleanupStatus.NOT_NEEDED,
            )
        valid = AxDispatchResult(
            path_name="synthetic.valid",
            provider_operation=SemanticActionName.PRESS,
            call_started=True,
            call_returned=True,
            provider_accepted=True,
            cleanup_status=CleanupStatus.NOT_NEEDED,
        )
        with self.assertRaisesRegex(ValueError, "must agree"):
            AxResponseEnvelope(
                contract_version=1,
                request_id="req_mismatched_facts",
                command=AxCommand.DISPATCH_SEMANTIC,
                ok=True,
                worker_generation=1,
                data=valid,
                native_call_started=False,
                native_call_completed=False,
            )

        fixture = SemanticFixture(tree=wide_tree())
        state_id = fixture.observe().state.header.state_id
        original_send = fixture.worker.send

        malformed = AxDispatchResult.model_construct(
            path_name="synthetic.invalid",
            provider_operation=SemanticActionName.PRESS,
            call_started=False,
            call_returned=False,
            provider_accepted=True,
            provider_readback={"accepted": True},
            native_error_category=UNSET,
            cleanup_status=CleanupStatus.NOT_NEEDED,
        )

        def send(request):
            if request.command != AxCommand.DISPATCH_SEMANTIC:
                return original_send(request)
            return AxResponseEnvelope.model_construct(
                contract_version=1,
                request_id=request.request_id,
                command=request.command,
                ok=True,
                worker_generation=fixture.worker.generation,
                data=malformed,
                error=UNSET,
                native_call_started=False,
                native_call_completed=False,
            )

        fixture.worker.send = send
        with self.assertRaisesRegex(
            RuntimeError,
            "contradictory native dispatch facts",
        ):
            fixture.dispatch(
                state_id,
                PressAction(
                    action="press",
                    target=SemanticRefTarget(ref="@e2"),
                ),
            )
        self.assertEqual(fixture.scheduler.current_epoch(fixture.resource_key), 1)

    def test_substituted_semantic_dispatch_path_is_rejected_after_epoch_advance(self):
        fixture = SemanticFixture(tree=wide_tree())
        state_id = fixture.observe().state.header.state_id
        original_send = fixture.worker.send

        def send(request):
            response = original_send(request)
            if request.command != AxCommand.DISPATCH_SEMANTIC:
                return response
            return response.model_copy(
                update={
                    "data": response.data.model_copy(
                        update={"path_name": "semantic_invoke"}
                    )
                }
            )

        fixture.worker.send = send

        with self.assertRaisesRegex(
            SemanticDispatchFailure,
            "different semantic operation or path",
        ):
            fixture.dispatch(
                state_id,
                PressAction(
                    action="press",
                    target=SemanticRefTarget(ref="@e2"),
                ),
            )
        self.assertEqual(fixture.scheduler.current_epoch(fixture.resource_key), 1)

    def test_stale_slot_and_expired_native_look_block_only_actions(self):
        fixture = SemanticFixture(tree=wide_tree(), native_look_ttl_ms=100)
        state_id = fixture.observe().state.header.state_id
        deadline = fixture.clock.monotonic_ns() + 5_000_000_000

        fixture.worker.slot_id = 1
        with self.assertRaisesRegex(SemanticStateUnavailable, "unavailable") as caught:
            fixture.service.resolve_target(
                state_id=state_id,
                ref="@e2",
                required_action=SemanticActionName.PRESS,
                principal_hash=fixture.principal,
                absolute_deadline_monotonic_ns=deadline,
                cancellation=fixture.cancellation,
            )
        self.assertEqual(caught.exception.reason, "native_look_owner_slot_stale")

        fixture.worker.slot_id = 0
        fixture.clock.advance_ms(101)
        cached = fixture.service.search(
            SemanticSearchRequest(state_id=state_id, query="needle"),
            principal_hash=fixture.principal,
        )
        self.assertEqual([item.node.ref for item in cached.matches], ["@e12"])
        with self.assertRaises(SemanticStateUnavailable) as expired:
            fixture.reader.exact_locator(
                state_id,
                "@e2",
                SemanticActionName.PRESS,
                principal_hash=fixture.principal,
            )
        self.assertEqual(expired.exception.reason, "native_look_stale")
        self.assertEqual(fixture.worker.released_looks, ["look_synthetic_1"])

    def test_nonretained_export_is_not_actionable_or_stored(self):
        fixture = SemanticFixture(tree=wide_tree())
        result = fixture.observe(retain=False)
        self.assertFalse(result.retained)
        self.assertEqual(result.export.counts.retained_nodes, 12)
        self.assertEqual(fixture.store.diagnostics().entries, 0)
        self.assertEqual(fixture.worker.released_looks, [])

    def test_wrong_principal_and_ref_fail_without_worker_calls(self):
        fixture = SemanticFixture(tree=wide_tree())
        state_id = fixture.observe().state.header.state_id
        calls = len(fixture.worker.requests)
        with self.assertRaises(SemanticStateUnavailable):
            fixture.reader.exact_locator(
                state_id,
                "@e2",
                SemanticActionName.PRESS,
                principal_hash="f" * 64,
            )
        with self.assertRaises(SemanticReferenceError):
            fixture.reader.exact_locator(
                state_id,
                "@e99",
                SemanticActionName.PRESS,
                principal_hash=fixture.principal,
            )
        self.assertEqual(len(fixture.worker.requests), calls)


class PipeSemanticWorkerClientTests(unittest.TestCase):
    class FakeConnection:
        def __init__(self):
            self.close_calls = 0

        def close(self):
            self.close_calls += 1

    class FakeProcess:
        def __init__(self, *, survives_terminate=False, survives_kill=False):
            self.alive = True
            self.survives_terminate = survives_terminate
            self.survives_kill = survives_kill
            self.terminate_calls = 0
            self.kill_calls = 0
            self.join_timeouts = []

        def is_alive(self):
            return self.alive

        def terminate(self):
            self.terminate_calls += 1
            if not self.survives_terminate:
                self.alive = False

        def kill(self):
            self.kill_calls += 1
            if not self.survives_kill:
                self.alive = False

        def join(self, timeout):
            self.join_timeouts.append(timeout)

    def client(self, process):
        client = object.__new__(PipeSemanticWorkerClient)
        client._connection = self.FakeConnection()
        client._process = process
        client._closed = False
        return client

    def test_close_escalates_from_terminate_to_kill(self):
        normal = self.FakeProcess()
        normal_client = self.client(normal)
        normal_client.close()
        self.assertEqual(normal.terminate_calls, 1)
        self.assertEqual(normal.kill_calls, 0)
        self.assertEqual(normal.join_timeouts, [1])

        stubborn = self.FakeProcess(survives_terminate=True)
        stubborn_client = self.client(stubborn)
        stubborn_client.close()
        self.assertEqual(stubborn.terminate_calls, 1)
        self.assertEqual(stubborn.kill_calls, 1)
        self.assertEqual(stubborn.join_timeouts, [1, 1])
        self.assertFalse(stubborn.is_alive())

    def test_failed_reap_is_typed_and_later_close_retries(self):
        process = self.FakeProcess(
            survives_terminate=True,
            survives_kill=True,
        )
        client = self.client(process)

        with self.assertRaises(SemanticWorkerTerminationError):
            client.close()
        self.assertEqual(client._connection.close_calls, 1)
        self.assertTrue(client._closed)
        self.assertTrue(process.is_alive())

        process.survives_kill = False
        client.close()
        self.assertEqual(client._connection.close_calls, 1)
        self.assertEqual(process.terminate_calls, 2)
        self.assertEqual(process.kill_calls, 2)
        self.assertFalse(process.is_alive())

    @unittest.skipUnless(hasattr(semantic_worker_module.signal, "SIGTERM"), "SIGTERM")
    def test_child_resets_sigterm_before_constructing_handler(self):
        events = []

        class EOFConnection:
            def recv(self):
                raise EOFError

            def close(self):
                events.append("close")

        def factory(generation):
            self.assertEqual(generation, 7)
            events.append("factory")
            return lambda request: request

        def reset_signal(signum, handler):
            self.assertEqual(signum, semantic_worker_module.signal.SIGTERM)
            self.assertEqual(handler, semantic_worker_module.signal.SIG_DFL)
            events.append("signal")

        with mock.patch.object(
            semantic_worker_module.signal,
            "signal",
            side_effect=reset_signal,
        ):
            semantic_worker_module._pipe_worker_main(
                EOFConnection(),
                factory,
                7,
            )

        self.assertEqual(events, ["signal", "factory", "close"])


class SemanticWorkerSupervisorTests(unittest.TestCase):
    def request(self, generation: int = 1) -> AxRequestEnvelope:
        return AxRequestEnvelope(
            contract_version=1,
            request_id=f"req_worker_{generation}",
            command=AxCommand.PROBE,
            absolute_deadline_monotonic_ns=10_000_000_000,
            worker_generation=generation,
            payload=AxProbePayload(),
        )

    def test_slot_zero_restart_rejects_stale_generation(self):
        clock = ManualClock()
        supervisor = Slot0SemanticWorkerSupervisor(
            clock=clock,
            client_factory=lambda generation: SyntheticSemanticWorkerClient(
                generation=generation
            ),
            pending_max=1,
        )
        self.assertTrue(supervisor.send(self.request()).ok)
        self.assertEqual(supervisor.restart(), 2)
        stale = supervisor.send(self.request())
        self.assertFalse(stale.ok)
        self.assertEqual(stale.error.code.value, "generation_mismatch")
        self.assertEqual(supervisor.diagnostics().slot_id, 0)
        supervisor.close()

    def test_worker_deadline_rotates_generation_with_typed_timeout(self):
        clock = ManualClock()

        class TimingOutClient(SyntheticSemanticWorkerClient):
            def send(self, request):
                remaining = (
                    request.absolute_deadline_monotonic_ns
                    - clock.monotonic_ns()
                )
                clock.advance_ns(max(1, remaining))
                raise TimeoutError("synthetic native deadline")

        supervisor = Slot0SemanticWorkerSupervisor(
            clock=clock,
            client_factory=lambda generation: TimingOutClient(generation=generation),
            pending_max=1,
        )
        response = supervisor.send(self.request())
        self.assertFalse(response.ok)
        self.assertEqual(response.error.code.value, "deadline_exceeded")
        self.assertEqual(response.error.category, "worker_transport_failure")
        self.assertFalse(response.native_call_started)
        self.assertEqual(supervisor.generation, 2)
        self.assertEqual(supervisor.diagnostics().restart_count, 1)
        supervisor.close()

    def test_private_pipe_round_trips_only_wire_contracts(self):
        clock = ManualClock()
        context = multiprocessing.get_context("spawn")
        client = PipeSemanticWorkerClient(
            generation=2,
            clock=clock,
            handler_factory=synthetic_semantic_handler_factory,
            transport_grace_ms=100,
            mp_context=context,
        )
        try:
            response = client.send(self.request(generation=2))
            self.assertTrue(response.ok)
            self.assertEqual(response.worker_generation, 2)
            self.assertEqual(response.data.provider, "synthetic")
        finally:
            client.close()

    def test_manual_restart_waits_for_active_send_before_closing_client(self):
        entered = threading.Event()
        release = threading.Event()
        clients = []

        class RestartClient(SyntheticSemanticWorkerClient):
            def __init__(self, generation):
                super().__init__(generation=generation)
                self.active = False
                self.closed_during_send = False

            def send(self, request):
                self.active = True
                entered.set()
                try:
                    release.wait(timeout=2)
                    return super().send(request)
                finally:
                    self.active = False

            def close(self):
                if self.active:
                    self.closed_during_send = True
                super().close()

        def factory(generation):
            client = RestartClient(generation)
            clients.append(client)
            return client

        supervisor = Slot0SemanticWorkerSupervisor(
            clock=ManualClock(),
            client_factory=factory,
            pending_max=1,
        )
        responses = []
        errors = []

        def send_request():
            try:
                responses.append(supervisor.send(self.request()))
            except BaseException as exc:
                errors.append(exc)

        restart_results = []
        restart_errors = []
        restart_entered = threading.Event()

        def restart_worker():
            with supervisor._condition:
                restart_entered.set()
                try:
                    restart_results.append(supervisor.restart())
                except BaseException as exc:
                    restart_errors.append(exc)

        sender = threading.Thread(target=send_request)
        sender.start()
        self.assertTrue(entered.wait(timeout=1))
        restarter = threading.Thread(target=restart_worker)
        restarter.start()
        self.assertTrue(restart_entered.wait(timeout=1))
        with supervisor._condition:
            self.assertTrue(supervisor._restart_pending)
        self.assertTrue(restarter.is_alive())
        self.assertFalse(clients[0].closed_during_send)
        release.set()
        sender.join(timeout=2)
        restarter.join(timeout=2)

        self.assertEqual(errors, [])
        self.assertEqual(restart_errors, [])
        self.assertEqual(len(responses), 1)
        self.assertEqual(restart_results, [2])
        self.assertFalse(clients[0].closed_during_send)
        self.assertTrue(clients[0].closed)
        supervisor.close()

    def test_failed_replacement_creation_preserves_live_generation(self):
        original = SyntheticSemanticWorkerClient(generation=1)

        def factory(generation):
            if generation == 2:
                raise RuntimeError("synthetic replacement failure")
            return original

        supervisor = Slot0SemanticWorkerSupervisor(
            clock=ManualClock(),
            client_factory=factory,
            pending_max=1,
        )
        with self.assertRaisesRegex(RuntimeError, "replacement failure"):
            supervisor.restart()
        self.assertEqual(supervisor.generation, 1)
        self.assertFalse(original.closed)
        self.assertEqual(supervisor.diagnostics().restart_count, 0)
        self.assertTrue(supervisor.send(self.request()).ok)
        supervisor.close()

    def test_automatic_restart_factory_failure_returns_worker_error(self):
        class FailingSendClient(SyntheticSemanticWorkerClient):
            def send(self, request):
                del request
                raise RuntimeError("synthetic transport failure")

        original = FailingSendClient(generation=1)

        def factory(generation):
            if generation == 1:
                return original
            raise RuntimeError("synthetic replacement failure")

        supervisor = Slot0SemanticWorkerSupervisor(
            clock=ManualClock(),
            client_factory=factory,
            pending_max=1,
        )
        response = supervisor.send(self.request())
        self.assertFalse(response.ok)
        self.assertEqual(response.error.category, "worker_transport_failure")
        self.assertEqual(supervisor.generation, 1)
        self.assertEqual(supervisor.diagnostics().protocol_failure_count, 1)
        supervisor.close()

    def test_automatic_restart_close_failure_returns_worker_error(self):
        replacements = []

        class CloseFailingClient(SyntheticSemanticWorkerClient):
            def send(self, request):
                del request
                raise RuntimeError("synthetic transport failure")

            def close(self):
                raise RuntimeError("synthetic close failure")

        original = CloseFailingClient(generation=1)

        def factory(generation):
            if generation == 1:
                return original
            replacement = SyntheticSemanticWorkerClient(generation=generation)
            replacements.append(replacement)
            return replacement

        supervisor = Slot0SemanticWorkerSupervisor(
            clock=ManualClock(),
            client_factory=factory,
            pending_max=1,
        )
        response = supervisor.send(self.request())
        self.assertFalse(response.ok)
        self.assertEqual(response.error.category, "worker_transport_failure")
        self.assertEqual(supervisor.generation, 1)
        self.assertEqual(supervisor.diagnostics().protocol_failure_count, 1)
        self.assertEqual(len(replacements), 1)
        self.assertTrue(replacements[0].closed)
        with self.assertRaisesRegex(RuntimeError, "close failure"):
            supervisor.close()

    def test_pending_queue_is_bounded(self):
        entered = threading.Event()
        release = threading.Event()

        class BlockingClient(SyntheticSemanticWorkerClient):
            def send(self, request):
                entered.set()
                release.wait(timeout=2)
                return super().send(request)

        clock = ManualClock()
        supervisor = Slot0SemanticWorkerSupervisor(
            clock=clock,
            client_factory=lambda generation: BlockingClient(generation=generation),
            pending_max=1,
        )
        results = []
        active = threading.Thread(
            target=lambda: results.append(supervisor.send(self.request())),
        )
        active.start()
        self.assertTrue(entered.wait(timeout=1))
        queued = threading.Thread(
            target=lambda: results.append(supervisor.send(self.request())),
        )
        queued.start()
        for _ in range(100):
            if supervisor.diagnostics().pending == 1:
                break
            threading.Event().wait(0.001)
        with self.assertRaises(SemanticWorkerQueueFull):
            supervisor.send(self.request())
        release.set()
        active.join(timeout=2)
        queued.join(timeout=2)
        self.assertFalse(active.is_alive())
        self.assertFalse(queued.is_alive())
        self.assertEqual(len(results), 2)
        supervisor.close()

    def test_dispatch_transport_fault_reports_uncertain_native_start(self):
        class CrashingClient(SyntheticSemanticWorkerClient):
            def send(self, request):
                if request.command == AxCommand.DISPATCH_SEMANTIC:
                    raise RuntimeError("synthetic native crash")
                return super().send(request)

        clock = ManualClock()
        supervisor = Slot0SemanticWorkerSupervisor(
            clock=clock,
            client_factory=lambda generation: CrashingClient(generation=generation),
            pending_max=1,
        )
        owner = NativeLookOwner(
            look_id="look_worker_1",
            owner_slot_id=0,
            owner_worker_generation=1,
            provider_generation=1,
            root_id="root_worker_1",
            root_generation=1,
            resource_epoch=0,
        )
        request = AxRequestEnvelope(
            contract_version=1,
            request_id="req_worker_dispatch",
            command=AxCommand.DISPATCH_SEMANTIC,
            absolute_deadline_monotonic_ns=10_000_000_000,
            worker_generation=1,
            payload=AxDispatchSemanticPayload(
                transaction_id="txn_worker_1",
                action_index=0,
                owner=owner,
                element=NativeElementLocator(
                    look_id=owner.look_id,
                    native_element_token="native-worker-1",
                    provider_node_identity="provider-worker-1",
                ),
                action=PressAction(
                    action="press",
                    target=SemanticRefTarget(ref="@e1"),
                ),
            ),
        )
        response = supervisor.send(request)
        self.assertFalse(response.ok)
        self.assertEqual(response.error.category, "worker_transport_failure")
        self.assertTrue(response.native_call_started)
        self.assertFalse(response.native_call_completed)
        self.assertEqual(supervisor.generation, 2)
        supervisor.close()


if __name__ == "__main__":
    unittest.main()
