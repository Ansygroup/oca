"""Synthetic, non-sensitive builders for common contract fixtures."""

from __future__ import annotations

import hashlib

from ..actions import ClickAction
from ..adapters import AdapterContext, AdapterDispatchResult, AdapterPlatform
from ..outcomes import (
    ActionResult,
    CleanupResult,
    CleanupStatus,
    DispatchStatus,
    ExecutionFacts,
    VerificationResult,
    VerificationStatus,
    VerificationTrigger,
)
from ..roots import (
    NativeRootDescriptor,
    RootCapability,
    RootDescriptor,
    RootDiscoveryBatch,
)
from ..scalars import (
    AffineTransform,
    CoordinateSpace,
    IntPoint,
    IntRect,
    Lane,
    LeaseMode,
    MouseButton,
    RoundingRule,
    RootKind,
)
from ..scheduler import EpochPolicy, LeaseEpoch, LeaseGrant, ResourceClaim
from ..states import (
    CursorMetadata,
    InlinePayload,
    ImageMediaType,
    SemanticCounts,
    SemanticStateSummary,
    SemanticTruncation,
    SemanticView,
    StateHeader,
    VisualGeometry,
    VisualStateSummary,
)
from ..stores import RootLifecycle, RootRecord
from ..targets import CoordinatePoint, SemanticRefTarget, VisualPointTarget
from ..workers import AxCommand, AxProbePayload, AxRequestEnvelope


def synthetic_timestamp(second: int = 0) -> str:
    return f"2026-01-01T00:00:{second:02d}.000Z"


def synthetic_ids(index: int = 1) -> dict[str, str]:
    suffix = f"synthetic_{index}"
    return {
        "request_id": f"req_{suffix}",
        "service_id": f"svc_{suffix}",
        "root_id": f"root_{suffix}",
        "state_id": f"state_{suffix}",
        "transaction_id": f"txn_{suffix}",
        "run_id": f"run_{suffix}",
        "recording_id": f"rec_{suffix}",
        "artifact_id": f"artifact_{suffix}",
    }


def build_root(index: int = 1, *, lane: Lane = Lane.SEMANTIC) -> RootDescriptor:
    ids = synthetic_ids(index)
    capabilities = (
        [RootCapability.SEMANTIC_OBSERVE, RootCapability.SEMANTIC_ACTION]
        if lane == Lane.SEMANTIC
        else [RootCapability.VISUAL_OBSERVE, RootCapability.VISUAL_ACTION]
    )
    return RootDescriptor(
        root_id=ids["root_id"],
        root_generation=1,
        kind=RootKind.WINDOW,
        provider="synthetic",
        active=True,
        focused=True,
        transient=False,
        capabilities=capabilities,
        discovered_at=synthetic_timestamp(),
        last_seen_at=synthetic_timestamp(),
    )


def build_root_record(
    index: int = 1,
    *,
    lane: Lane = Lane.SEMANTIC,
) -> RootRecord:
    ids = synthetic_ids(index)
    return RootRecord(
        contract_version=1,
        descriptor=build_root(index, lane=lane),
        principal_hash="0" * 16,
        service_instance_id=ids["service_id"],
        provider_identity=f"provider_root_synthetic_{index}",
        native_surface_identity=f"surface_synthetic_{index}",
        provider_generation=1,
        lifecycle=RootLifecycle.ACTIVE,
    )


def build_native_root(
    index: int = 1,
    *,
    kind: RootKind = RootKind.WINDOW,
    transient: bool = False,
) -> NativeRootDescriptor:
    return NativeRootDescriptor(
        provider="synthetic",
        provider_identity=f"provider_root_synthetic_{index}",
        native_surface_identity=f"surface_synthetic_{index}",
        pid=1_000 + index,
        process_generation=1,
        kind=kind,
        title=f"Synthetic root {index}",
        app_name="Synthetic application",
        bundle_id="org.synthetic.application",
        active=True,
        focused=index == 1,
        transient=transient,
        capabilities=[
            RootCapability.SEMANTIC_OBSERVE,
            RootCapability.SEMANTIC_ACTION,
        ],
    )


def build_root_discovery(
    index: int = 1,
    *,
    descriptors: list[NativeRootDescriptor] | None = None,
    authoritative: bool = True,
) -> RootDiscoveryBatch:
    ids = synthetic_ids(index)
    return RootDiscoveryBatch(
        contract_version=1,
        principal_hash="0" * 16,
        service_instance_id=ids["service_id"],
        provider="synthetic",
        provider_generation=1,
        authoritative=authoritative,
        discovered_at=synthetic_timestamp(),
        descriptors=(
            descriptors
            if descriptors is not None
            else [build_native_root(index)]
        ),
    )


def build_state_header(index: int = 1, *, lane: Lane = Lane.SEMANTIC) -> StateHeader:
    ids = synthetic_ids(index)
    return StateHeader(
        state_id=ids["state_id"],
        lane=lane,
        root_id=ids["root_id"],
        root_generation=1,
        resource_key=f"window:synthetic:{index}:1",
        resource_epoch=0,
        created_at=synthetic_timestamp(),
        expires_at=synthetic_timestamp(30),
        service_instance_id=ids["service_id"],
    )


def build_semantic_state(index: int = 1) -> SemanticStateSummary:
    return SemanticStateSummary(
        retained=True,
        header=build_state_header(index, lane=Lane.SEMANTIC),
        view=SemanticView.ACTIONABLE,
        outline=[],
        counts=SemanticCounts(
            retained_nodes=0,
            returned_nodes=0,
            filtered_nodes=0,
            truncated_nodes=0,
        ),
        truncation=SemanticTruncation(truncated=False, frontier_refs=[]),
    )


def build_visual_state(index: int = 1) -> VisualStateSummary:
    payload = b"synthetic-image"
    image = InlinePayload(
        disposition="inline",
        media_type=ImageMediaType.PNG,
        base64="c3ludGhldGljLWltYWdl",
        decoded_bytes=len(payload),
        sha256=hashlib.sha256(payload).hexdigest(),
    )
    geometry = VisualGeometry(
        image_width_px=100,
        image_height_px=100,
        capture_origin_desktop_px=IntPoint(x=0, y=0),
        capture_bounds_desktop_px=IntRect(x=0, y=0, width=100, height=100),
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
    )
    return VisualStateSummary(
        header=build_state_header(index, lane=Lane.VISUAL),
        image=image,
        geometry=geometry,
        capture_backend="synthetic",
        cursor=CursorMetadata(
            system_cursor_included=True,
            cursor_position_desktop_px=IntPoint(x=1, y=1),
            composition_confirmed=True,
        ),
    )


def build_action(*, lane: Lane = Lane.SEMANTIC) -> ClickAction:
    target = (
        SemanticRefTarget(ref="@e1")
        if lane == Lane.SEMANTIC
        else VisualPointTarget(
            point=CoordinatePoint(
                space=CoordinateSpace.DESKTOP_PX,
                x=10.0,
                y=20.0,
            )
        )
    )
    return ClickAction(action="click", target=target)


def build_cleanup() -> CleanupResult:
    return CleanupResult(
        status=CleanupStatus.COMPLETED,
        released_buttons=[],
        released_keys=[],
        attempted=False,
        completed_at=synthetic_timestamp(),
    )


def build_execution_facts(*, lane: Lane = Lane.SEMANTIC) -> ExecutionFacts:
    return ExecutionFacts(
        lane=lane,
        path="synthetic",
        provider="synthetic",
        status=DispatchStatus.NOT_DISPATCHED,
        native_call_started=False,
        native_call_returned=False,
        provider_accepted=False,
        system_pointer_moved=False,
    )


def build_verification_result() -> VerificationResult:
    return VerificationResult(
        trigger=VerificationTrigger.NOT_REQUESTED,
        status=VerificationStatus.NOT_REQUESTED,
        baseline_state_ids=[],
        evidence_state_ids=[],
        evidence=[],
        preexisting=False,
    )


def build_outcome(*, lane: Lane = Lane.SEMANTIC) -> ActionResult:
    return ActionResult(
        index=0,
        action="click",
        admitted=True,
        grounded=True,
        dispatched=False,
        execution=build_execution_facts(lane=lane),
        verification=build_verification_result(),
        cleanup=build_cleanup(),
        resource_epochs=[],
    )


def build_resource_claim(index: int = 1) -> ResourceClaim:
    return ResourceClaim(
        resource_key=f"window:synthetic:{index}:1",
        mode=LeaseMode.WRITE,
        expected_epoch=0,
        epoch_policy=EpochPolicy.EQUAL,
        mutation=True,
    )


def build_lease(index: int = 1) -> LeaseGrant:
    key = f"window:synthetic:{index}:1"
    return LeaseGrant(
        contract_version=1,
        lease_id=f"lease_synthetic_{index}",
        granted_at_monotonic_ns=1_000_000_000,
        epochs=[LeaseEpoch(resource_key=key, mode=LeaseMode.WRITE, epoch=0)],
    )


def build_worker_request(index: int = 1) -> AxRequestEnvelope:
    return AxRequestEnvelope(
        contract_version=1,
        request_id=synthetic_ids(index)["request_id"],
        command=AxCommand.PROBE,
        absolute_deadline_monotonic_ns=2_000_000_000,
        worker_generation=1,
        payload=AxProbePayload(provider="synthetic"),
    )


def build_adapter_context(index: int = 1, *, physical: bool = False) -> AdapterContext:
    ids = synthetic_ids(index)
    values = dict(
        contract_version=1,
        request_id=ids["request_id"],
        absolute_deadline_monotonic_ns=2_000_000_000,
        platform=AdapterPlatform.LINUX,
        provider="synthetic",
        lease_id=f"lease_synthetic_{index}",
    )
    if physical:
        values["physical_input_token_id"] = f"pit_synthetic_{index}"
    return AdapterContext(**values)


def build_adapter_result() -> AdapterDispatchResult:
    return AdapterDispatchResult(
        path_name="synthetic",
        call_started=False,
        call_returned=False,
        provider_accepted=False,
        cleanup_status=CleanupStatus.NOT_NEEDED,
        emitted_event_count=0,
        emitted_events=[],
        emitted_events_truncated=False,
        system_pointer_moved=False,
    )
