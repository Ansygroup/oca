"""Regression coverage for the composed P1-06 visual pipeline."""

import io
import unittest

from PIL import Image

from computer_controller.contracts.actions import ClickAction
from computer_controller.contracts.adapters import (
    AdapterCapabilities,
    AdapterCaptureResult,
    AdapterDispatchResult,
    AdapterMethod,
    AdapterPointPreflightFacts,
    AdapterPointerPreflightFacts,
    AdapterVisualPreflightResult,
    NativeEventRecord,
    VisualPreflightCheck,
)
from computer_controller.contracts.config import RuntimeConfig
from computer_controller.contracts.execution import PreconditionStatus
from computer_controller.contracts.outcomes import CleanupStatus, DispatchStatus
from computer_controller.contracts.scalars import (
    CoordinateSpace,
    Lane,
    Rect,
    RoundingRule,
)
from computer_controller.contracts.states import (
    CursorMetadata,
    VisualCaptureQuery,
    VisualGeometry,
)
from computer_controller.contracts.stores import (
    StateFound,
    StatePurpose,
    StateStoreGet,
)
from computer_controller.contracts.targets import (
    CoordinatePoint,
    VisualPointTarget,
)
from computer_controller.contracts.testing.builders import (
    build_adapter_context,
    build_root_record,
    synthetic_timestamp,
)
from computer_controller.contracts.testing.controls import ManualClock
from computer_controller.contracts.testing.fakes import RecordingVisualAdapter
from computer_controller.core.identities import OpaqueIdAuthority
from computer_controller.core.states import StateStoreLimits, VisualStateStore
from computer_controller.core.visual_transforms import resolve_visual_point
from computer_controller.services.visual_capture import VisualCaptureService
from computer_controller.services.visual_commands import (
    build_pointer_request,
    dispatch_cleanup_result,
    pointer_execution_facts,
)
from computer_controller.services.visual_preflight import VisualPreflightService


_PRINCIPAL = "0" * 16


def _png_bytes() -> bytes:
    output = io.BytesIO()
    Image.new("RGB", (100, 80), color=(20, 40, 60)).save(
        output,
        format="PNG",
    )
    return output.getvalue()


class VisualPipelineSmokeTests(unittest.TestCase):
    def test_gui_free_common_visual_pipeline_smoke(self):
        passed: list[str] = []

        def check(name: str, condition: bool) -> None:
            with self.subTest(checkpoint=name):
                self.assertTrue(condition)
            passed.append(name)

        clock = ManualClock()
        identities = OpaqueIdAuthority(
            key=b"v" * 32,
            nonce_source=lambda size: b"p" * size,
        )
        bounds = Rect(x=-20, y=10, width=100, height=80)
        root = build_root_record(lane=Lane.VISUAL)
        root = root.model_copy(
            update={
                "descriptor": root.descriptor.model_copy(update={"bounds": bounds}),
                "service_instance_id": identities.service_instance_id,
            }
        )
        point_target = VisualPointTarget(
            point=CoordinatePoint(
                space=CoordinateSpace.CAPTURE_PX,
                x=30,
                y=20,
            )
        )
        desktop_point = {"x": 10, "y": 30}
        capabilities = AdapterCapabilities(
            methods=[
                AdapterMethod.CAPTURE_VISUAL,
                AdapterMethod.PREFLIGHT_VISUAL,
                AdapterMethod.DISPATCH_VISUAL_POINTER,
            ],
            capture_backend="synthetic-capture",
            pointer_backend="synthetic-pointer",
            visual_preflight_checks=list(VisualPreflightCheck),
            rounding_rule=RoundingRule.NEAREST_HALF_AWAY_FROM_ZERO,
            platform_details={"smoke": True},
        )

        def preflight(request):
            target = request.target
            if target.kind != "pointer":
                raise AssertionError(
                    "visual smoke requested an unexpected focus preflight"
                )
            return AdapterVisualPreflightResult(
                facts=AdapterPointerPreflightFacts(
                    kind="pointer",
                    root_exists=True,
                    root_visible=True,
                    root_minimized=False,
                    current_bounds=bounds,
                    points=[
                        AdapterPointPreflightFacts(
                            desktop_point=target.desktop_points[0],
                            inside_root=True,
                            hit_root_id=root.descriptor.root_id,
                            occluded=False,
                        )
                    ],
                    observed_at=synthetic_timestamp(),
                )
            )

        event = NativeEventRecord(
            kind="pointer_click",
            ordinal=0,
            submitted=True,
            timestamp_monotonic_ns=1,
        )
        adapter = RecordingVisualAdapter(
            capabilities=capabilities,
            capture=AdapterCaptureResult(
                backend="synthetic-capture",
                image_bytes=_png_bytes(),
                media_type="image/png",
                geometry=VisualGeometry(
                    image_width_px=100,
                    image_height_px=80,
                    capture_origin_desktop_px={"x": -20, "y": 10},
                    capture_bounds_desktop_px={
                        "x": -20,
                        "y": 10,
                        "width": 100,
                        "height": 80,
                    },
                    display_scale=1,
                    capture_to_desktop_transform={
                        "a": 1,
                        "b": 0,
                        "c": 0,
                        "d": 1,
                        "tx": -20,
                        "ty": 10,
                    },
                    rounding_rule=RoundingRule.NEAREST_HALF_AWAY_FROM_ZERO,
                ),
                cursor=CursorMetadata(
                    system_cursor_included=True,
                    cursor_position_desktop_px=desktop_point,
                    composition_confirmed=True,
                ),
                captured_at=synthetic_timestamp(),
            ),
            preflight_visual=preflight,
            dispatch_pointer=AdapterDispatchResult(
                path_name="synthetic-pointer",
                call_started=True,
                call_returned=True,
                provider_accepted=True,
                cleanup_status=CleanupStatus.NOT_NEEDED,
                emitted_event_count=1,
                emitted_events=[event],
                emitted_events_truncated=False,
                system_pointer_moved=True,
                final_cursor_position=desktop_point,
            ),
            observe_semantic=AssertionError(
                "common visual smoke must not read semantic state"
            ),
            resolve_semantic_target=AssertionError(
                "common visual smoke must not resolve a semantic target"
            ),
        )
        state_store = VisualStateStore(
            service_instance_id=identities.service_instance_id,
            clock=clock,
            limits=StateStoreLimits(
                ttl_ms=30_000,
                global_count=4,
                bytes_max=1_000_000,
            ),
        )
        capture_service = VisualCaptureService(
            adapter=adapter,
            state_store=state_store,
            artifact_store=None,
            identities=identities,
            clock=clock,
            config=RuntimeConfig(),
        )
        captured = capture_service.capture(
            VisualCaptureQuery(root_id=root.descriptor.root_id),
            context=build_adapter_context(),
            principal_hash=_PRINCIPAL,
            root=root,
            resource_epoch=3,
        )
        stored = state_store.get(
            StateStoreGet(
                state_id=captured.state.header.state_id,
                principal_hash=_PRINCIPAL,
                purpose=StatePurpose.READ,
            )
        )
        check("capture_published", isinstance(stored, StateFound))

        resolved = resolve_visual_point(point_target, captured.state.geometry)
        check(
            "point_grounded",
            resolved.desktop.x == desktop_point["x"]
            and resolved.desktop.y == desktop_point["y"],
        )

        input_context = build_adapter_context(physical=True)
        preflight_result = VisualPreflightService(
            adapter=adapter,
            config=RuntimeConfig(),
        ).pointer(
            context=input_context,
            root=root,
            captured_root_bounds=bounds,
            desktop_points=[resolved.desktop],
        )
        check(
            "preflight_accepted",
            bool(preflight_result.checks)
            and all(
                item.status == PreconditionStatus.PASSED
                for item in preflight_result.checks
            ),
        )

        request = build_pointer_request(
            ClickAction(action="click", target=point_target),
            capabilities=capabilities,
            context=input_context,
            preconditions=list(preflight_result.checks),
            target=resolved,
        )
        check("command_normalized", request.end_desktop_px == resolved.desktop)

        dispatch = adapter.dispatch_pointer(request)
        facts = pointer_execution_facts(
            dispatch,
            provider="synthetic",
            target=resolved,
        )
        check(
            "dispatch_facts_preserved",
            facts.status == DispatchStatus.DISPATCHED
            and facts.native_call_started
            and facts.provider_accepted == dispatch.provider_accepted
            and facts.emitted_event_count == 1
            and facts.system_pointer_moved == dispatch.system_pointer_moved
            and facts.capture_coordinates == resolved.capture
            and facts.desktop_coordinates == resolved.desktop,
        )

        cleanup = dispatch_cleanup_result(dispatch)
        check(
            "cleanup_preserved",
            cleanup.status == CleanupStatus.NOT_NEEDED and not cleanup.attempted,
        )
        semantic_methods = {"observe_semantic", "resolve_semantic_target"}
        check(
            "semantic_isolation",
            not semantic_methods.intersection(call.method for call in adapter.calls),
        )
        self.assertEqual(
            passed,
            [
                "capture_published",
                "point_grounded",
                "preflight_accepted",
                "command_normalized",
                "dispatch_facts_preserved",
                "cleanup_preserved",
                "semantic_isolation",
            ],
        )


if __name__ == "__main__":
    unittest.main()
