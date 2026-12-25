import base64
import concurrent.futures
import hashlib
import unittest
from datetime import datetime, timedelta

from computer_controller.contracts.base import UNSET, UnsetType
from computer_controller.contracts.config import RuntimeConfig
from computer_controller.contracts.protocols import (
    SemanticStateStore as SemanticStateStoreProtocol,
)
from computer_controller.contracts.protocols import (
    VisualStateStore as VisualStateStoreProtocol,
)
from computer_controller.contracts.scalars import (
    AffineTransform,
    IntPoint,
    IntRect,
    Lane,
    RoundingRule,
)
from computer_controller.contracts.states import (
    ArtifactKind,
    ArtifactPayload,
    CursorMetadata,
    ImageMediaType,
    InlinePayload,
    ProtectedFieldState,
    RootScope,
    SemanticCounts,
    SemanticFieldBoundedText4096,
    SemanticFieldBoundedText65536,
    SemanticFieldJsonSafeScalar,
    SemanticNode,
    SemanticObserveRequest,
    SemanticTruncation,
    StateHeader,
    VisualGeometry,
)
from computer_controller.contracts.stores import (
    InternalSemanticNode,
    NativeLookOwner,
    ReferenceRecord,
    SemanticStateRecord,
    StateEvictionEvent,
    StateEvictionReason,
    StateMissingReason,
    StatePurpose,
    StateRelationPut,
    StateRelationRecord,
    StateRetentionHold,
    StateRetentionRelease,
    StateStoreGet,
    StateStorePut,
    VisualStateRecord,
)
from computer_controller.contracts.testing import ManualClock
from computer_controller.core.states import (
    SemanticStateStore,
    StateConflictError,
    StateRelationError,
    StateRetentionError,
    StateRetentionUnavailable,
    StateStoreCapacityError,
    StateStoreLimits,
    StateStoreValidationError,
    StateTooLargeError,
    VisualStateStore,
    _timestamp_ns,
    estimate_state_bytes,
    semantic_state_limits,
    visual_state_limits,
)


PRINCIPAL_A = "a" * 64
PRINCIPAL_B = "b" * 64
SERVICE_ID = "svc_state_store"


def timestamp_after(clock: ManualClock, milliseconds: int) -> str:
    current = datetime.fromisoformat(clock.wall_timestamp()[:-1] + "+00:00")
    return (current + timedelta(milliseconds=milliseconds)).isoformat(
        timespec="milliseconds"
    ).replace("+00:00", "Z")


def state_header(
    clock: ManualClock,
    index: int,
    *,
    lane: Lane,
    root_index: int = 1,
    expires_ms: int = 1_000,
    service_instance_id: str = SERVICE_ID,
) -> StateHeader:
    return StateHeader(
        state_id=f"state_synthetic_{index}",
        lane=lane,
        root_id=f"root_synthetic_{root_index}",
        root_generation=1,
        resource_key=f"window:synthetic:{root_index}:1",
        resource_epoch=0,
        created_at=clock.wall_timestamp(),
        expires_at=timestamp_after(clock, expires_ms),
        service_instance_id=service_instance_id,
    )


def native_look(index: int, *, root_index: int = 1) -> NativeLookOwner:
    return NativeLookOwner(
        look_id=f"look_synthetic_{index}",
        owner_slot_id=index % 4,
        owner_worker_generation=1,
        provider_generation=1,
        root_id=f"root_synthetic_{root_index}",
        root_generation=1,
        resource_epoch=0,
    )


def public_node(
    index: int,
    *,
    parent_ref: str | UnsetType = UNSET,
    depth: int = 0,
    child_count: int = 0,
    has_retained_children: bool = False,
) -> SemanticNode:
    return SemanticNode(
        ref=f"@e{index}",
        parent_ref=parent_ref,
        depth=depth,
        role="button",
        name=SemanticFieldBoundedText4096(
            status=ProtectedFieldState.PRESENT,
            value=f"Button {index}",
        ),
        description=SemanticFieldBoundedText65536(
            status=ProtectedFieldState.NOT_COLLECTED,
        ),
        value=SemanticFieldJsonSafeScalar(
            status=ProtectedFieldState.NOT_COLLECTED,
        ),
        text=SemanticFieldBoundedText65536(
            status=ProtectedFieldState.NOT_COLLECTED,
        ),
        states=[],
        actions=[],
        child_count=child_count,
        returned_child_refs=[],
        has_retained_children=has_retained_children,
        protected=False,
    )


def internal_node(
    index: int,
    *,
    parent_ref: str | UnsetType = UNSET,
    depth: int = 0,
    child_indices: list[int] | None = None,
    child_count: int | None = None,
) -> InternalSemanticNode:
    retained_children = list(child_indices or [])
    public = public_node(
        index,
        parent_ref=parent_ref,
        depth=depth,
        child_count=(
            len(retained_children) if child_count is None else child_count
        ),
        has_retained_children=bool(retained_children),
    )
    return InternalSemanticNode(
        public=public,
        retained_name=public.name,
        retained_description=public.description,
        retained_value=public.value,
        retained_text=public.text,
        provider_node_identity=f"provider-node-{index}",
        structural_fingerprint=hashlib.sha256(
            f"node-{index}".encode("ascii")
        ).hexdigest(),
        retained_child_indices=retained_children,
    )


def semantic_record(
    clock: ManualClock,
    index: int,
    *,
    root_index: int = 1,
    expires_ms: int = 1_000,
    principal_hash: str = PRINCIPAL_A,
    service_instance_id: str = SERVICE_ID,
    look: NativeLookOwner | None = None,
    predecessor_state_id: str | None = None,
    nodes: list[InternalSemanticNode] | None = None,
) -> SemanticStateRecord:
    retained_nodes = list(nodes or [])
    references = {
        node.public.ref: ReferenceRecord(
            ref=node.public.ref,
            node_index=node_index,
            root_id=f"root_synthetic_{root_index}",
            root_generation=1,
            resource_epoch=0,
            provider="synthetic",
            owner_worker_generation=(
                look.owner_worker_generation if look is not None else UNSET
            ),
        )
        for node_index, node in enumerate(retained_nodes)
    }
    return SemanticStateRecord(
        contract_version=1,
        header=state_header(
            clock,
            index,
            lane=Lane.SEMANTIC,
            root_index=root_index,
            expires_ms=expires_ms,
            service_instance_id=service_instance_id,
        ),
        principal_hash=principal_hash,
        provider="synthetic",
        provider_generation=1,
        nodes=retained_nodes,
        root_node_indices=([0] if retained_nodes else []),
        outline_node_indices=list(range(len(retained_nodes))),
        references=references,
        native_look=(look or UNSET),
        collection_request=SemanticObserveRequest(
            scope=RootScope(
                type="root",
                root_id=f"root_synthetic_{root_index}",
            )
        ),
        counts=SemanticCounts(
            retained_nodes=len(retained_nodes),
            returned_nodes=len(retained_nodes),
            filtered_nodes=0,
            truncated_nodes=0,
        ),
        truncation=SemanticTruncation(truncated=False, frontier_refs=[]),
        stabilization_from_predecessor={},
        predecessor_state_id=(predecessor_state_id or UNSET),
        estimated_bytes=0,
    )


def inline_image(index: int, *, size: int = 32) -> InlinePayload:
    payload = bytes([index % 251]) * size
    return InlinePayload(
        disposition="inline",
        media_type=ImageMediaType.PNG,
        base64=base64.b64encode(payload).decode("ascii"),
        decoded_bytes=len(payload),
        sha256=hashlib.sha256(payload).hexdigest(),
    )


def visual_record(
    clock: ManualClock,
    index: int,
    *,
    root_index: int = 1,
    expires_ms: int = 1_000,
    principal_hash: str = PRINCIPAL_A,
    service_instance_id: str = SERVICE_ID,
    image_size: int = 32,
    image: InlinePayload | ArtifactPayload | None = None,
    predecessor_state_id: str | None = None,
    base_state_id: str | None = None,
) -> VisualStateRecord:
    derived = base_state_id is not None
    return VisualStateRecord(
        contract_version=1,
        header=state_header(
            clock,
            index,
            lane=Lane.VISUAL,
            root_index=root_index,
            expires_ms=expires_ms,
            service_instance_id=service_instance_id,
        ),
        principal_hash=principal_hash,
        image=(image or inline_image(index, size=image_size)),
        geometry=VisualGeometry(
            image_width_px=100,
            image_height_px=100,
            capture_origin_desktop_px=IntPoint(x=0, y=0),
            capture_bounds_desktop_px=IntRect(
                x=0,
                y=0,
                width=100,
                height=100,
            ),
            display_scale=1.0,
            capture_to_desktop_transform=AffineTransform(
                a=1.0,
                b=0.0,
                c=0.0,
                d=1.0,
                tx=0.0,
                ty=0.0,
            ),
            rounding_rule=RoundingRule.NEAREST_HALF_AWAY_FROM_ZERO,
        ),
        capture_backend="synthetic",
        cursor=CursorMetadata(
            system_cursor_included=True,
            cursor_position_desktop_px=IntPoint(x=1, y=1),
            composition_confirmed=True,
        ),
        base_state_id=(base_state_id or UNSET),
        base_region_capture_px=(
            IntRect(x=0, y=0, width=50, height=50) if derived else UNSET
        ),
        derived_to_base_transform=(
            AffineTransform(a=1, b=0, c=0, d=1, tx=0, ty=0)
            if derived
            else UNSET
        ),
        predecessor_state_id=(predecessor_state_id or UNSET),
        estimated_bytes=0,
    )


def semantic_limits(**overrides) -> StateStoreLimits:
    values = {
        "ttl_ms": 1_000,
        "global_count": 8,
        "bytes_max": 1_000_000,
        "per_root_count": 4,
        "nodes_max": 5_000,
        "depth_max": 100,
        "native_looks_max": 8,
        "native_look_ttl_ms": 1_000,
    }
    values.update(overrides)
    return StateStoreLimits(**values)


def visual_limits(**overrides) -> StateStoreLimits:
    values = {
        "ttl_ms": 1_000,
        "global_count": 8,
        "bytes_max": 1_000_000,
    }
    values.update(overrides)
    return StateStoreLimits(**values)


def get_request(record, principal_hash: str = PRINCIPAL_A, purpose=StatePurpose.READ):
    return StateStoreGet(
        state_id=record.header.state_id,
        principal_hash=principal_hash,
        purpose=purpose,
    )


class StateStoreContractTests(unittest.TestCase):
    def setUp(self):
        self.clock = ManualClock()

    def test_lane_stores_satisfy_frozen_protocols(self):
        semantic = SemanticStateStore(
            service_instance_id=SERVICE_ID,
            clock=self.clock,
            limits=semantic_limits(),
        )
        visual = VisualStateStore(
            service_instance_id=SERVICE_ID,
            clock=self.clock,
            limits=visual_limits(),
        )
        self.assertIsInstance(semantic, SemanticStateStoreProtocol)
        self.assertIsInstance(visual, VisualStateStoreProtocol)

    def test_publication_copies_and_freezes_nested_content(self):
        store = SemanticStateStore(
            service_instance_id=SERVICE_ID,
            clock=self.clock,
            limits=semantic_limits(),
        )
        public = public_node(1)
        node = InternalSemanticNode(
            public=public,
            retained_name=public.name,
            retained_description=public.description,
            retained_value=public.value,
            retained_text=public.text,
            provider_node_identity="provider-node-1",
            structural_fingerprint="0" * 64,
            retained_child_indices=[],
        )
        record = semantic_record(self.clock, 1, nodes=[node])
        store.put(StateStorePut(record=record))
        found = store.get(get_request(record))

        self.assertTrue(found.found)
        self.assertIsNot(found.record, record)
        with self.assertRaises(TypeError):
            found.record.nodes.append(node)
        with self.assertRaises(TypeError):
            found.record.references.update({"@e2": found.record.references["@e1"]})

    def test_wrong_lane_old_service_and_root_identity_are_rejected(self):
        semantic = SemanticStateStore(
            service_instance_id=SERVICE_ID,
            clock=self.clock,
            limits=semantic_limits(),
            root_validator=lambda root_id, principal, generation: root_id.endswith(
                "_1"
            ),
        )
        with self.assertRaises(StateStoreValidationError):
            semantic.put(StateStorePut(record=visual_record(self.clock, 1)))
        with self.assertRaises(StateStoreValidationError):
            semantic.put(
                StateStorePut(
                    record=semantic_record(
                        self.clock,
                        2,
                        service_instance_id="svc_old_instance",
                    )
                )
            )
        with self.assertRaises(StateStoreValidationError):
            semantic.put(
                StateStorePut(
                    record=semantic_record(self.clock, 3, root_index=2)
                )
            )

    def test_cross_principal_reads_are_hidden_by_default(self):
        store = SemanticStateStore(
            service_instance_id=SERVICE_ID,
            clock=self.clock,
            limits=semantic_limits(),
        )
        record = semantic_record(self.clock, 1)
        store.put(StateStorePut(record=record))
        hidden = store.get(get_request(record, PRINCIPAL_B))
        self.assertFalse(hidden.found)
        self.assertEqual(hidden.reason, StateMissingReason.NOT_FOUND)

        diagnostic_store = SemanticStateStore(
            service_instance_id=SERVICE_ID,
            clock=self.clock,
            limits=semantic_limits(),
            expose_ownership_diagnostics=True,
        )
        diagnostic_store.put(StateStorePut(record=record))
        diagnostic = diagnostic_store.get(get_request(record, PRINCIPAL_B))
        self.assertEqual(diagnostic.reason, StateMissingReason.WRONG_PRINCIPAL)

    def test_invalid_complete_semantic_record_is_rejected_atomically(self):
        store = SemanticStateStore(
            service_instance_id=SERVICE_ID,
            clock=self.clock,
            limits=semantic_limits(depth_max=1),
        )
        public = public_node(1, depth=2)
        node = InternalSemanticNode(
            public=public,
            retained_name=public.name,
            retained_description=public.description,
            retained_value=public.value,
            retained_text=public.text,
            provider_node_identity="provider-node-1",
            structural_fingerprint="0" * 64,
            retained_child_indices=[],
        )
        with self.assertRaises(StateStoreValidationError):
            store.put(
                StateStorePut(record=semantic_record(self.clock, 1, nodes=[node]))
            )
        self.assertEqual(store.diagnostics().entries, 0)

    def test_protected_retained_values_are_rejected_atomically(self):
        store = SemanticStateStore(
            service_instance_id=SERVICE_ID,
            clock=self.clock,
            limits=semantic_limits(),
        )
        node = internal_node(1)
        protected_public = node.public.model_copy(
            update={
                "protected": True,
                "value": SemanticFieldJsonSafeScalar(
                    status=ProtectedFieldState.REDACTED
                ),
                "text": SemanticFieldBoundedText65536(
                    status=ProtectedFieldState.REDACTED
                ),
            }
        )
        unsafe = node.model_copy(
            update={
                "public": protected_public,
                "retained_value": SemanticFieldJsonSafeScalar(
                    status=ProtectedFieldState.PRESENT,
                    value="secret",
                ),
                "retained_text": SemanticFieldBoundedText65536(
                    status=ProtectedFieldState.REDACTED
                ),
            }
        )
        with self.assertRaisesRegex(
            StateStoreValidationError,
            "must remain redacted",
        ):
            store.put(
                StateStorePut(record=semantic_record(self.clock, 1, nodes=[unsafe]))
            )
        self.assertEqual(store.diagnostics().entries, 0)

    def test_complete_semantic_tree_topology_is_validated_atomically(self):
        valid_nodes = [
            internal_node(1, child_indices=[1, 2], child_count=4),
            internal_node(2, parent_ref="@e1", depth=1),
            internal_node(3, parent_ref="@e1", depth=1),
        ]
        valid_store = SemanticStateStore(
            service_instance_id=SERVICE_ID,
            clock=self.clock,
            limits=semantic_limits(),
        )
        valid = semantic_record(self.clock, 1, nodes=valid_nodes)
        valid_store.put(StateStorePut(record=valid))
        self.assertTrue(valid_store.get(get_request(valid)).found)

        retained_flag_mismatch = internal_node(1, child_indices=[1])
        retained_flag_mismatch = retained_flag_mismatch.model_copy(
            update={
                "public": retained_flag_mismatch.public.model_copy(
                    update={"has_retained_children": False}
                )
            }
        )
        malformed = {
            "duplicate roots": valid.model_copy(
                update={"root_node_indices": [0, 0]}
            ),
            "duplicate outline nodes": valid.model_copy(
                update={"outline_node_indices": [0, 0]}
            ),
            "duplicate children": semantic_record(
                self.clock,
                2,
                nodes=[
                    internal_node(1, child_indices=[1, 1]),
                    internal_node(2, parent_ref="@e1", depth=1),
                ],
            ),
            "multiple parents": semantic_record(
                self.clock,
                3,
                nodes=[
                    internal_node(1, child_indices=[1, 2]),
                    internal_node(
                        2,
                        parent_ref="@e1",
                        depth=1,
                        child_indices=[2],
                    ),
                    internal_node(3, parent_ref="@e1", depth=1),
                ],
            ),
            "out-of-range child": semantic_record(
                self.clock,
                4,
                nodes=[
                    internal_node(1, child_indices=[2]),
                    internal_node(2),
                ],
            ),
            "self child": semantic_record(
                self.clock,
                5,
                nodes=[internal_node(1, child_indices=[0])],
            ),
            "disconnected cycle": semantic_record(
                self.clock,
                6,
                nodes=[
                    internal_node(1),
                    internal_node(
                        2,
                        parent_ref="@e3",
                        depth=1,
                        child_indices=[2],
                    ),
                    internal_node(
                        3,
                        parent_ref="@e2",
                        depth=2,
                        child_indices=[1],
                    ),
                ],
            ),
            "orphan node": semantic_record(
                self.clock,
                7,
                nodes=[internal_node(1), internal_node(2)],
            ),
            "root parent ref": semantic_record(
                self.clock,
                8,
                nodes=[internal_node(1, parent_ref="@e9")],
            ),
            "root nonzero depth": semantic_record(
                self.clock,
                9,
                nodes=[internal_node(1, depth=1)],
            ),
            "wrong parent ref": semantic_record(
                self.clock,
                10,
                nodes=[
                    internal_node(1, child_indices=[1]),
                    internal_node(2, parent_ref="@e9", depth=1),
                ],
            ),
            "wrong depth": semantic_record(
                self.clock,
                11,
                nodes=[
                    internal_node(1, child_indices=[1]),
                    internal_node(2, parent_ref="@e1", depth=2),
                ],
            ),
            "underreported child count": semantic_record(
                self.clock,
                12,
                nodes=[
                    internal_node(1, child_indices=[1], child_count=0),
                    internal_node(2, parent_ref="@e1", depth=1),
                ],
            ),
            "retained-child flag mismatch": semantic_record(
                self.clock,
                13,
                nodes=[
                    retained_flag_mismatch,
                    internal_node(2, parent_ref="@e1", depth=1),
                ],
            ),
        }
        for name, record in malformed.items():
            with self.subTest(name=name):
                store = SemanticStateStore(
                    service_instance_id=SERVICE_ID,
                    clock=self.clock,
                    limits=semantic_limits(),
                )
                with self.assertRaises(StateStoreValidationError):
                    store.put(StateStorePut(record=record))
                self.assertEqual(store.diagnostics().entries, 0)

    def test_principal_timestamp_and_configured_ttl_boundaries(self):
        store = SemanticStateStore(
            service_instance_id=SERVICE_ID,
            clock=self.clock,
            limits=semantic_limits(ttl_ms=100),
        )
        with self.assertRaises(StateStoreValidationError):
            store.put(
                StateStorePut(
                    record=semantic_record(
                        self.clock,
                        1,
                        principal_hash="é" * 16,
                        expires_ms=100,
                    )
                )
            )
        with self.assertRaises(StateStoreValidationError):
            store.put(
                StateStorePut(
                    record=semantic_record(self.clock, 2, expires_ms=101)
                )
            )
        future = semantic_record(self.clock, 3, expires_ms=200)
        future = future.model_copy(
            update={
                "header": future.header.model_copy(
                    update={"created_at": timestamp_after(self.clock, 100)}
                )
            }
        )
        with self.assertRaises(StateStoreValidationError):
            store.put(StateStorePut(record=future))

    def test_runtime_configuration_maps_to_independent_lane_limits(self):
        config = RuntimeConfig()
        semantic = semantic_state_limits(config)
        visual = visual_state_limits(config)
        self.assertEqual(semantic.global_count, config.semantic_states_global)
        self.assertEqual(semantic.per_root_count, config.semantic_states_per_root)
        self.assertEqual(semantic.native_looks_max, config.native_looks_global_max)
        self.assertEqual(visual.global_count, config.visual_states_global)
        self.assertEqual(visual.bytes_max, config.visual_bytes_max)
        self.assertIsNone(visual.per_root_count)


class StateRetentionTests(unittest.TestCase):
    def setUp(self):
        self.clock = ManualClock()

    def test_ttl_eviction_returns_typed_expired_result(self):
        store = SemanticStateStore(
            service_instance_id=SERVICE_ID,
            clock=self.clock,
            limits=semantic_limits(ttl_ms=100),
        )
        record = semantic_record(self.clock, 1, expires_ms=100)
        store.put(StateStorePut(record=record))
        self.clock.advance_ms(100)

        result = store.get(get_request(record))
        self.assertFalse(result.found)
        self.assertEqual(result.reason, StateMissingReason.EXPIRED)
        event = store.drain_events()[0]
        self.assertEqual(event.reason, StateEvictionReason.EXPIRED)

    def test_relations_from_cleans_expired_lineage_and_preserves_reason(self):
        callbacks = []
        store = SemanticStateStore(
            service_instance_id=SERVICE_ID,
            clock=self.clock,
            limits=semantic_limits(ttl_ms=100),
            on_eviction=callbacks.append,
        )
        first = semantic_record(self.clock, 1, expires_ms=100)
        successor = semantic_record(
            self.clock,
            2,
            expires_ms=100,
            predecessor_state_id=first.header.state_id,
        )
        relation = StateRelationRecord(
            contract_version=1,
            predecessor_state_id=first.header.state_id,
            successor_state_id=successor.header.state_id,
            lane=Lane.SEMANTIC,
            created_at=self.clock.wall_timestamp(),
        )
        store.put(StateStorePut(record=first))
        store.put(StateStorePut(record=successor))
        store.put_relation(StateRelationPut(relation=relation))
        self.clock.advance_ms(100)

        self.assertEqual(store.relations_from(first.header.state_id), ())
        expired = store.get(get_request(first))
        self.assertFalse(expired.found)
        self.assertEqual(expired.reason, StateMissingReason.EXPIRED)
        self.assertEqual(
            [event.reason for event in callbacks],
            [StateEvictionReason.EXPIRED, StateEvictionReason.EXPIRED],
        )

    def test_ttl_boundary_preserves_nanosecond_precision(self):
        store = SemanticStateStore(
            service_instance_id=SERVICE_ID,
            clock=self.clock,
            limits=semantic_limits(ttl_ms=101),
        )
        record = semantic_record(self.clock, 1, expires_ms=101)
        exact_expiry = "2026-01-01T00:00:00.100000001Z"
        record = record.model_copy(
            update={
                "header": record.header.model_copy(
                    update={"expires_at": exact_expiry}
                )
            }
        )
        lifetime_ns = _timestamp_ns(exact_expiry) - _timestamp_ns(
            record.header.created_at
        )
        self.assertEqual(lifetime_ns, 100_000_001)
        store.put(StateStorePut(record=record))

        self.clock.advance_ns(lifetime_ns - 1)
        self.assertTrue(store.get(get_request(record)).found)
        self.clock.advance_ns(1)
        expired = store.get(get_request(record))
        self.assertFalse(expired.found)
        self.assertEqual(expired.reason, StateMissingReason.EXPIRED)

    def test_retention_hold_defers_physical_expiry_without_extending_readability(self):
        store = SemanticStateStore(
            service_instance_id=SERVICE_ID,
            clock=self.clock,
            limits=semantic_limits(ttl_ms=100),
        )
        record = semantic_record(self.clock, 1, expires_ms=100)
        store.put(StateStorePut(record=record))
        store.hold_retention(
            StateRetentionHold(
                hold_id="hold_synthetic_1",
                state_id=record.header.state_id,
                cancellation_id="cancel_synthetic_1",
            )
        )
        self.clock.advance_ms(100)

        expired = store.get(get_request(record))
        self.assertEqual(expired.reason, StateMissingReason.EXPIRED)
        held = store.get(
            StateStoreGet(
                state_id=record.header.state_id,
                principal_hash=record.principal_hash,
                purpose=StatePurpose.ACTION,
                retention_hold_id="hold_synthetic_1",
            )
        )
        self.assertTrue(held.found)
        self.assertEqual(held.record, record)
        wrong_hold = store.get(
            StateStoreGet(
                state_id=record.header.state_id,
                principal_hash=record.principal_hash,
                purpose=StatePurpose.ACTION,
                retention_hold_id="hold_synthetic_wrong",
            )
        )
        self.assertFalse(wrong_hold.found)
        self.assertEqual(wrong_hold.reason, StateMissingReason.NOT_FOUND)
        self.assertEqual(store.diagnostics().entries, 1)
        store.release_retention(StateRetentionRelease(hold_id="hold_synthetic_1"))
        self.assertEqual(store.diagnostics().entries, 0)
        self.assertEqual(store.drain_events()[0].reason, StateEvictionReason.EXPIRED)

    def test_held_expired_predecessor_accepts_owning_transaction_relation(self):
        store = SemanticStateStore(
            service_instance_id=SERVICE_ID,
            clock=self.clock,
            limits=semantic_limits(ttl_ms=100),
        )
        base = semantic_record(self.clock, 1, expires_ms=100)
        store.put(StateStorePut(record=base))
        store.hold_retention(
            StateRetentionHold(
                hold_id="hold_synthetic_relation",
                state_id=base.header.state_id,
                cancellation_id="cancel_synthetic_relation",
            )
        )
        self.clock.advance_ms(90)
        successor = semantic_record(
            self.clock,
            2,
            expires_ms=100,
            predecessor_state_id=base.header.state_id,
        )
        store.put(StateStorePut(record=successor))
        self.clock.advance_ms(10)
        relation = StateRelationRecord(
            contract_version=1,
            predecessor_state_id=base.header.state_id,
            successor_state_id=successor.header.state_id,
            lane=Lane.SEMANTIC,
            created_at=self.clock.wall_timestamp(),
        )

        store.put_relation(
            StateRelationPut(
                relation=relation,
                predecessor_retention_hold_id="hold_synthetic_relation",
            )
        )

        self.assertEqual(store.relations_from(base.header.state_id), (relation,))

    def test_held_state_blocks_capacity_until_release(self):
        store = SemanticStateStore(
            service_instance_id=SERVICE_ID,
            clock=self.clock,
            limits=semantic_limits(global_count=1, per_root_count=1),
        )
        first = semantic_record(self.clock, 1)
        second = semantic_record(self.clock, 2)
        store.put(StateStorePut(record=first))
        store.hold_retention(
            StateRetentionHold(
                hold_id="hold_synthetic_1",
                state_id=first.header.state_id,
                cancellation_id="cancel_synthetic_1",
            )
        )
        with self.assertRaises(StateStoreCapacityError):
            store.put(StateStorePut(record=second))
        self.assertTrue(store.get(get_request(first)).found)

        store.release_cancellation("cancel_synthetic_1")
        store.put(StateStorePut(record=second))
        self.assertFalse(store.get(get_request(first)).found)
        self.assertTrue(store.get(get_request(second)).found)

    def test_hold_ids_are_idempotent_but_cannot_be_rebound(self):
        store = SemanticStateStore(
            service_instance_id=SERVICE_ID,
            clock=self.clock,
            limits=semantic_limits(),
        )
        first = semantic_record(self.clock, 1)
        second = semantic_record(self.clock, 2, root_index=2)
        store.put(StateStorePut(record=first))
        store.put(StateStorePut(record=second))
        hold = StateRetentionHold(
            hold_id="hold_synthetic_1",
            state_id=first.header.state_id,
            cancellation_id="cancel_synthetic_1",
        )
        store.hold_retention(hold)
        store.hold_retention(hold)
        with self.assertRaises(StateRetentionError):
            store.hold_retention(
                StateRetentionHold(
                    hold_id=hold.hold_id,
                    state_id=second.header.state_id,
                    cancellation_id="cancel_synthetic_2",
                )
            )

    def test_unavailable_retention_hold_preserves_safe_missing_reason(self):
        missing_store = SemanticStateStore(
            service_instance_id=SERVICE_ID,
            clock=self.clock,
            limits=semantic_limits(),
        )
        missing = semantic_record(self.clock, 1)
        with self.assertRaises(StateRetentionUnavailable) as raised:
            missing_store.hold_retention(
                StateRetentionHold(
                    hold_id="hold_missing",
                    state_id=missing.header.state_id,
                    cancellation_id="cancel_missing",
                )
            )
        self.assertEqual(raised.exception.reason, StateMissingReason.NOT_FOUND)

        expired_store = SemanticStateStore(
            service_instance_id=SERVICE_ID,
            clock=self.clock,
            limits=semantic_limits(ttl_ms=100),
        )
        expired = semantic_record(self.clock, 2, expires_ms=100)
        expired_store.put(StateStorePut(record=expired))
        self.clock.advance_ms(100)
        with self.assertRaises(StateRetentionUnavailable) as raised:
            expired_store.hold_retention(
                StateRetentionHold(
                    hold_id="hold_expired",
                    state_id=expired.header.state_id,
                    cancellation_id="cancel_expired",
                )
            )
        self.assertEqual(raised.exception.reason, StateMissingReason.EXPIRED)

        evicted_store = SemanticStateStore(
            service_instance_id=SERVICE_ID,
            clock=self.clock,
            limits=semantic_limits(global_count=1, per_root_count=1),
        )
        evicted = semantic_record(self.clock, 3)
        replacement = semantic_record(self.clock, 4)
        evicted_store.put(StateStorePut(record=evicted))
        evicted_store.put(StateStorePut(record=replacement))
        with self.assertRaises(StateRetentionUnavailable) as raised:
            evicted_store.hold_retention(
                StateRetentionHold(
                    hold_id="hold_evicted",
                    state_id=evicted.header.state_id,
                    cancellation_id="cancel_evicted",
                )
            )
        self.assertEqual(raised.exception.reason, StateMissingReason.EVICTED)

    def test_hold_capacity_is_bounded(self):
        store = SemanticStateStore(
            service_instance_id=SERVICE_ID,
            clock=self.clock,
            limits=semantic_limits(retention_holds_max=1),
        )
        first = semantic_record(self.clock, 1)
        second = semantic_record(self.clock, 2, root_index=2)
        store.put(StateStorePut(record=first))
        store.put(StateStorePut(record=second))
        store.hold_retention(
            StateRetentionHold(
                hold_id="hold_synthetic_1",
                state_id=first.header.state_id,
                cancellation_id="cancel_synthetic_1",
            )
        )
        with self.assertRaises(StateStoreCapacityError):
            store.hold_retention(
                StateRetentionHold(
                    hold_id="hold_synthetic_2",
                    state_id=second.header.state_id,
                    cancellation_id="cancel_synthetic_2",
                )
            )

    def test_per_root_and_global_eviction_are_oldest_first(self):
        store = SemanticStateStore(
            service_instance_id=SERVICE_ID,
            clock=self.clock,
            limits=semantic_limits(global_count=2, per_root_count=1),
        )
        first = semantic_record(self.clock, 1, root_index=1)
        second = semantic_record(self.clock, 2, root_index=1)
        third = semantic_record(self.clock, 3, root_index=2)
        fourth = semantic_record(self.clock, 4, root_index=3)
        for record in (first, second, third, fourth):
            store.put(StateStorePut(record=record))

        events = store.drain_events()
        self.assertEqual(events[0].state_id, first.header.state_id)
        self.assertEqual(events[0].reason, StateEvictionReason.PER_ROOT_COUNT)
        self.assertEqual(events[1].state_id, second.header.state_id)
        self.assertEqual(events[1].reason, StateEvictionReason.GLOBAL_COUNT)
        self.assertTrue(store.get(get_request(third)).found)
        self.assertTrue(store.get(get_request(fourth)).found)

    def test_byte_pressure_uses_measured_size_and_single_too_large_is_non_destructive(self):
        small = visual_record(self.clock, 1, image_size=16)
        medium = visual_record(self.clock, 2, image_size=64)
        large = visual_record(self.clock, 3, image_size=4_096)
        byte_limit = estimate_state_bytes(small) + estimate_state_bytes(medium) - 1
        store = VisualStateStore(
            service_instance_id=SERVICE_ID,
            clock=self.clock,
            limits=visual_limits(bytes_max=byte_limit),
        )
        store.put(StateStorePut(record=small))
        store.put(StateStorePut(record=medium))
        self.assertFalse(store.get(get_request(small)).found)
        self.assertEqual(
            store.drain_events()[0].reason,
            StateEvictionReason.BYTE_PRESSURE,
        )
        with self.assertRaises(StateTooLargeError):
            store.put(StateStorePut(record=large))
        self.assertTrue(store.get(get_request(medium)).found)
        self.assertGreater(store.diagnostics().underreported_size_count, 0)


class NativeLookAndEvictionTests(unittest.TestCase):
    def setUp(self):
        self.clock = ManualClock()

    def test_native_look_expiry_preserves_cached_semantics_but_blocks_action(self):
        releases = []
        store = SemanticStateStore(
            service_instance_id=SERVICE_ID,
            clock=self.clock,
            limits=semantic_limits(native_look_ttl_ms=50),
            release_native_look=releases.append,
        )
        look = native_look(1)
        record = semantic_record(self.clock, 1, look=look)
        store.put(StateStorePut(record=record))
        self.clock.advance_ms(50)

        found = store.get(get_request(record, purpose=StatePurpose.ACTION))
        self.assertTrue(found.found)
        self.assertTrue(found.readable)
        self.assertFalse(found.actionable)
        self.assertEqual(found.invalidation_reasons, ["native_look_stale"])
        self.assertEqual(releases, [look])
        self.assertEqual(store.diagnostics().entries, 1)
        self.assertEqual(store.diagnostics().native_looks, 0)

    def test_native_look_capacity_is_independent_of_state_retention(self):
        releases = []
        store = SemanticStateStore(
            service_instance_id=SERVICE_ID,
            clock=self.clock,
            limits=semantic_limits(native_looks_max=1),
            release_native_look=releases.append,
        )
        first = semantic_record(self.clock, 1, look=native_look(1))
        second = semantic_record(
            self.clock,
            2,
            root_index=2,
            look=native_look(2, root_index=2),
        )
        store.put(StateStorePut(record=first))
        store.put(StateStorePut(record=second))

        first_result = store.get(get_request(first, purpose=StatePurpose.ACTION))
        second_result = store.get(get_request(second, purpose=StatePurpose.ACTION))
        self.assertTrue(first_result.readable)
        self.assertFalse(first_result.actionable)
        self.assertTrue(second_result.actionable)
        self.assertEqual(releases, [native_look(1)])

    def test_state_eviction_releases_native_owner_exactly_once(self):
        releases = []
        callbacks = []
        store = SemanticStateStore(
            service_instance_id=SERVICE_ID,
            clock=self.clock,
            limits=semantic_limits(),
            release_native_look=releases.append,
            on_eviction=callbacks.append,
        )
        look = native_look(1)
        record = semantic_record(self.clock, 1, look=look)
        store.put(StateStorePut(record=record))
        command = StateEvictionEvent(
            state_id=record.header.state_id,
            lane=Lane.SEMANTIC,
            reason=StateEvictionReason.EXPLICIT_CLEANUP,
            media_artifact_ids=[],
        )
        store.evict(command)
        store.evict(command)

        self.assertEqual(releases, [look])
        self.assertEqual(len(callbacks), 1)
        self.assertEqual(callbacks[0].native_release, look)

    def test_visual_artifact_cleanup_is_derived_from_stored_record(self):
        artifact = ArtifactPayload(
            disposition="artifact",
            artifact_id="artifact_synthetic_1",
            kind=ArtifactKind.SCREENSHOT,
            media_type="image/png",
            decoded_bytes=1_024,
            sha256="0" * 64,
            expires_at=timestamp_after(self.clock, 1_000),
        )
        store = VisualStateStore(
            service_instance_id=SERVICE_ID,
            clock=self.clock,
            limits=visual_limits(),
        )
        record = visual_record(self.clock, 1, image=artifact)
        store.put(StateStorePut(record=record))
        store.evict(
            StateEvictionEvent(
                state_id=record.header.state_id,
                lane=Lane.VISUAL,
                reason=StateEvictionReason.EXPLICIT_CLEANUP,
                media_artifact_ids=[],
            )
        )
        event = store.drain_events()[0]
        self.assertEqual(event.media_artifact_ids, [artifact.artifact_id])

    def test_shutdown_releases_held_native_states(self):
        releases = []
        store = SemanticStateStore(
            service_instance_id=SERVICE_ID,
            clock=self.clock,
            limits=semantic_limits(),
            release_native_look=releases.append,
        )
        look = native_look(1)
        record = semantic_record(self.clock, 1, look=look)
        store.put(StateStorePut(record=record))
        store.hold_retention(
            StateRetentionHold(
                hold_id="hold_synthetic_1",
                state_id=record.header.state_id,
                cancellation_id="cancel_synthetic_1",
            )
        )
        store.shutdown()
        self.assertEqual(store.diagnostics().entries, 0)
        self.assertEqual(releases, [look])
        self.assertEqual(store.drain_events()[0].reason, StateEvictionReason.SHUTDOWN)


class StateLineageAndConcurrencyTests(unittest.TestCase):
    def setUp(self):
        self.clock = ManualClock()

    def test_successor_lineage_and_relations_cannot_cross_roots_or_lanes(self):
        store = SemanticStateStore(
            service_instance_id=SERVICE_ID,
            clock=self.clock,
            limits=semantic_limits(),
        )
        first = semantic_record(self.clock, 1, root_index=1)
        successor = semantic_record(
            self.clock,
            2,
            root_index=1,
            predecessor_state_id=first.header.state_id,
        )
        store.put(StateStorePut(record=first))
        store.put(StateStorePut(record=successor))
        relation = StateRelationRecord(
            contract_version=1,
            predecessor_state_id=first.header.state_id,
            successor_state_id=successor.header.state_id,
            lane=Lane.SEMANTIC,
            created_at=self.clock.wall_timestamp(),
        )
        store.put_relation(StateRelationPut(relation=relation))
        self.assertEqual(store.relations_from(first.header.state_id), (relation,))

        crossing = semantic_record(
            self.clock,
            3,
            root_index=2,
            predecessor_state_id=first.header.state_id,
        )
        with self.assertRaises(StateRelationError):
            store.put(StateStorePut(record=crossing))
        wrong_lane = relation.model_copy(update={"lane": Lane.VISUAL})
        with self.assertRaises(StateRelationError):
            store.put_relation(StateRelationPut(relation=wrong_lane))

    def test_visual_base_lineage_requires_retained_same_root_state(self):
        store = VisualStateStore(
            service_instance_id=SERVICE_ID,
            clock=self.clock,
            limits=visual_limits(),
        )
        base = visual_record(self.clock, 1, root_index=1)
        store.put(StateStorePut(record=base))
        derived = visual_record(
            self.clock,
            2,
            root_index=1,
            base_state_id=base.header.state_id,
        )
        store.put(StateStorePut(record=derived))
        self.assertTrue(store.get(get_request(derived)).found)

        crossing = visual_record(
            self.clock,
            3,
            root_index=2,
            base_state_id=base.header.state_id,
        )
        with self.assertRaises(StateRelationError):
            store.put(StateStorePut(record=crossing))

    def test_actionability_resolver_does_not_remove_cached_readability(self):
        store = VisualStateStore(
            service_instance_id=SERVICE_ID,
            clock=self.clock,
            limits=visual_limits(),
            actionability_resolver=lambda record: ["resource_epoch_stale"],
        )
        record = visual_record(self.clock, 1)
        store.put(StateStorePut(record=record))
        result = store.get(get_request(record, purpose=StatePurpose.ACTION))
        self.assertTrue(result.readable)
        self.assertFalse(result.actionable)
        self.assertEqual(result.invalidation_reasons, ["resource_epoch_stale"])

    def test_concurrent_put_get_and_explicit_evict_remain_bounded(self):
        store = SemanticStateStore(
            service_instance_id=SERVICE_ID,
            clock=self.clock,
            limits=semantic_limits(global_count=32, per_root_count=4),
        )

        def publish(index):
            record = semantic_record(self.clock, index, root_index=index)
            store.put(StateStorePut(record=record))
            return store.get(get_request(record)).found

        with concurrent.futures.ThreadPoolExecutor(max_workers=8) as executor:
            results = list(executor.map(publish, range(1, 25)))
        self.assertTrue(all(results))
        self.assertEqual(store.diagnostics().entries, 24)

        def remove(index):
            store.evict(
                StateEvictionEvent(
                    state_id=f"state_synthetic_{index}",
                    lane=Lane.SEMANTIC,
                    reason=StateEvictionReason.EXPLICIT_CLEANUP,
                    media_artifact_ids=[],
                )
            )

        with concurrent.futures.ThreadPoolExecutor(max_workers=8) as executor:
            list(executor.map(remove, range(1, 25)))
        diagnostics = store.diagnostics()
        self.assertEqual(diagnostics.entries, 0)
        self.assertEqual(diagnostics.bytes_used, 0)

    def test_eviction_removes_relation_index_without_mutating_records(self):
        store = SemanticStateStore(
            service_instance_id=SERVICE_ID,
            clock=self.clock,
            limits=semantic_limits(),
        )
        first = semantic_record(self.clock, 1)
        second = semantic_record(
            self.clock,
            2,
            predecessor_state_id=first.header.state_id,
        )
        store.put(StateStorePut(record=first))
        store.put(StateStorePut(record=second))
        relation = StateRelationRecord(
            contract_version=1,
            predecessor_state_id=first.header.state_id,
            successor_state_id=second.header.state_id,
            lane=Lane.SEMANTIC,
            created_at=self.clock.wall_timestamp(),
        )
        store.put_relation(StateRelationPut(relation=relation))
        store.evict(
            StateEvictionEvent(
                state_id=first.header.state_id,
                lane=Lane.SEMANTIC,
                reason=StateEvictionReason.EXPLICIT_CLEANUP,
                media_artifact_ids=[],
            )
        )
        self.assertEqual(store.relations_from(first.header.state_id), ())
        self.assertEqual(second.predecessor_state_id, first.header.state_id)

    def test_relation_and_event_buffers_are_bounded_and_observable(self):
        relation_store = SemanticStateStore(
            service_instance_id=SERVICE_ID,
            clock=self.clock,
            limits=semantic_limits(relations_max=1),
        )
        base = semantic_record(self.clock, 1)
        first = semantic_record(
            self.clock,
            2,
            predecessor_state_id=base.header.state_id,
        )
        second = semantic_record(
            self.clock,
            3,
            predecessor_state_id=base.header.state_id,
        )
        for record in (base, first, second):
            relation_store.put(StateStorePut(record=record))
        relation_store.put_relation(
            StateRelationPut(
                relation=StateRelationRecord(
                    contract_version=1,
                    predecessor_state_id=base.header.state_id,
                    successor_state_id=first.header.state_id,
                    lane=Lane.SEMANTIC,
                    created_at=self.clock.wall_timestamp(),
                )
            )
        )
        with self.assertRaises(StateStoreCapacityError):
            relation_store.put_relation(
                StateRelationPut(
                    relation=StateRelationRecord(
                        contract_version=1,
                        predecessor_state_id=base.header.state_id,
                        successor_state_id=second.header.state_id,
                        lane=Lane.SEMANTIC,
                        created_at=self.clock.wall_timestamp(),
                    )
                )
            )

        event_store = SemanticStateStore(
            service_instance_id=SERVICE_ID,
            clock=self.clock,
            limits=semantic_limits(global_count=1, per_root_count=1),
        )
        for index in range(1, 42):
            event_store.put(
                StateStorePut(
                    record=semantic_record(self.clock, 100 + index, root_index=index)
                )
            )
        self.assertEqual(len(event_store.drain_events()), 32)
        self.assertEqual(event_store.diagnostics().dropped_event_count, 8)


if __name__ == "__main__":
    unittest.main()
