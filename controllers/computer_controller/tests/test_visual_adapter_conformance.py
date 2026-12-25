import io
import unittest

from PIL import Image

from computer_controller.contracts.adapters import (
    AdapterCapabilities,
    AdapterCaptureResult,
    AdapterDispatchResult,
    AdapterFocusPreflightFacts,
    AdapterKeyboardResult,
    AdapterMethod,
    AdapterPointPreflightFacts,
    AdapterPointerPreflightFacts,
    AdapterVisualPreflightResult,
    NativeEventRecord,
    VisualPreflightCheck,
)
from computer_controller.contracts.outcomes import CleanupStatus
from computer_controller.contracts.scalars import RoundingRule
from computer_controller.contracts.states import CursorMetadata, VisualGeometry
from computer_controller.contracts.testing.builders import synthetic_timestamp
from computer_controller.contracts.testing.fakes import RecordingVisualAdapter
from computer_controller.contracts.testing.visual_conformance import (
    VisualAdapterConformanceMixin,
    VisualConformanceScenario,
    build_visual_adapter_conformance_fixture,
)


class RecordingAdapterVisualConformanceTests(
    VisualAdapterConformanceMixin,
    unittest.TestCase,
):
    def make_visual_adapter(
        self,
        scenario=VisualConformanceScenario.HAPPY_PATH,
    ):
        fixture = build_visual_adapter_conformance_fixture()
        root_id = fixture.pointer_preflight.target.root.descriptor.root_id
        point = fixture.pointer.end_desktop_px
        native_event = NativeEventRecord(
            kind="pointer_move",
            ordinal=0,
            submitted=True,
            timestamp_monotonic_ns=1,
        )
        dispatch = {
            "path_name": "synthetic:synthetic-pointer:move",
            "call_started": True,
            "call_returned": True,
            "provider_accepted": True,
            "cleanup_status": CleanupStatus.NOT_NEEDED,
            "emitted_event_count": 1,
            "emitted_events": [native_event],
            "emitted_events_truncated": False,
            "system_pointer_moved": True,
            "final_cursor_position": point,
        }
        keyboard_dispatch = dispatch | {
            "path_name": "synthetic:synthetic-keyboard:type_text",
            "emitted_events": [
                native_event.model_copy(update={"kind": "keyboard_text"})
            ],
            "system_pointer_moved": False,
        }
        keyboard_dispatch.pop("final_cursor_position")
        pointer_facts = AdapterPointerPreflightFacts(
            kind="pointer",
            root_exists=True,
            root_visible=True,
            root_minimized=False,
            current_bounds=fixture.pointer_preflight.target.captured_root_bounds,
            points=[
                AdapterPointPreflightFacts(
                    desktop_point=point,
                    inside_root=True,
                    hit_root_id=root_id,
                    occluded=False,
                )
            ],
            observed_at=synthetic_timestamp(),
        )
        focus_facts = AdapterFocusPreflightFacts(
            kind="focus",
            root_exists=True,
            active_root_id=root_id,
            focus_root_id=root_id,
            observed_at=synthetic_timestamp(),
        )
        checks = list(VisualPreflightCheck)

        if scenario == VisualConformanceScenario.MISSING_PREFLIGHT_CHECK:
            checks.remove(VisualPreflightCheck.NOT_OCCLUDED)
        elif scenario == VisualConformanceScenario.GEOMETRY_CHANGED:
            pointer_facts = pointer_facts.model_copy(
                update={
                    "current_bounds": (
                        fixture.pointer_preflight.target.captured_root_bounds.model_copy(
                            update={"x": -17}
                        )
                    )
                }
            )
        elif scenario == VisualConformanceScenario.OCCLUDED:
            pointer_facts = pointer_facts.model_copy(
                update={
                    "points": [
                        AdapterPointPreflightFacts(
                            desktop_point=point,
                            inside_root=True,
                            hit_root_id=root_id,
                            occluded=True,
                            occluder_class="window",
                        )
                    ]
                }
            )
        elif scenario == VisualConformanceScenario.FOCUS_MISMATCH:
            focus_facts = focus_facts.model_copy(
                update={
                    "active_root_id": "root_synthetic_2",
                    "focus_root_id": "root_synthetic_2",
                }
            )
        elif scenario == VisualConformanceScenario.FAULT_BEFORE_NATIVE_START:
            dispatch = self._fault_dispatch(
                started=False,
                events=[],
                moved=False,
            )
        elif scenario == VisualConformanceScenario.FAULT_AFTER_NATIVE_START:
            dispatch = self._fault_dispatch(
                started=True,
                events=[],
                moved=None,
            )
        elif scenario == VisualConformanceScenario.FAULT_AFTER_FIRST_EVENT:
            dispatch = self._fault_dispatch(
                started=True,
                events=[native_event],
                moved=True,
                final_cursor_position=point,
            )

        return RecordingVisualAdapter(
            capabilities=AdapterCapabilities(
                methods=[
                    AdapterMethod.CAPTURE_VISUAL,
                    AdapterMethod.PREFLIGHT_VISUAL,
                    AdapterMethod.DISPATCH_VISUAL_POINTER,
                    AdapterMethod.DISPATCH_VISUAL_KEYBOARD,
                ],
                pointer_backend="synthetic-pointer",
                keyboard_backend="synthetic-keyboard",
                capture_backend="synthetic-capture",
                visual_preflight_checks=checks,
                rounding_rule=RoundingRule.NEAREST_HALF_AWAY_FROM_ZERO,
                platform_details={},
            ),
            capture=AdapterCaptureResult(
                backend="synthetic-capture",
                image_bytes=self._png_bytes(100, 80),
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
                    cursor_position_desktop_px=point,
                    composition_confirmed=True,
                ),
                captured_at=synthetic_timestamp(),
            ),
            preflight_visual=lambda request: AdapterVisualPreflightResult(
                facts=(
                    pointer_facts
                    if request.target.kind == "pointer"
                    else focus_facts
                )
            ),
            dispatch_pointer=AdapterDispatchResult(**dispatch),
            dispatch_keyboard=AdapterKeyboardResult(
                **keyboard_dispatch,
                normalized_keys=[],
                focus_owner_precheck_passed=True,
                released_keys=[],
            ),
        )

    def visual_native_mutations(self, adapter):
        return tuple(
            call.method for call in adapter.calls if call.method == "manage_window"
        )

    @staticmethod
    def _png_bytes(width, height):
        output = io.BytesIO()
        Image.new("RGB", (width, height), color=(20, 40, 60)).save(
            output,
            format="PNG",
        )
        return output.getvalue()

    @staticmethod
    def _fault_dispatch(
        *,
        started,
        events,
        moved,
        final_cursor_position=None,
    ):
        result = {
            "path_name": "synthetic:synthetic-pointer:move",
            "call_started": started,
            "call_returned": False,
            "provider_accepted": None,
            "native_error_category": "synthetic_fault",
            "cleanup_status": CleanupStatus.NOT_NEEDED,
            "emitted_event_count": len(events),
            "emitted_events": events,
            "emitted_events_truncated": False,
            "system_pointer_moved": moved,
        }
        if final_cursor_position is not None:
            result["final_cursor_position"] = final_cursor_position
        return result


if __name__ == "__main__":
    unittest.main()
