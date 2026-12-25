"""Reusable contract suite for Linux, Windows, and macOS visual adapters."""

from __future__ import annotations

from dataclasses import dataclass
from enum import Enum
from typing import Sequence

from ..adapters import (
    AdapterCaptureRequest,
    AdapterFocusPreflightTarget,
    AdapterKeyboardRequest,
    AdapterMethod,
    AdapterPointerPreflightTarget,
    AdapterPointerRequest,
    AdapterVisualPreflightRequest,
    KeyboardOperation,
    PointerOperation,
    VisualPreflightCheck,
)
from ..base import UnsetType, wire_value
from ..config import RuntimeConfig
from ..errors import ErrorCode
from ..execution import (
    PreconditionCheck,
    PreconditionKind,
    PreconditionPhase,
    PreconditionStatus,
)
from ..protocols import VisualAdapter
from ..scalars import IntPoint, Lane, Rect
from .builders import build_adapter_context, build_root_record


@dataclass(frozen=True)
class VisualAdapterConformanceFixture:
    capture: AdapterCaptureRequest
    pointer_preflight: AdapterVisualPreflightRequest
    focus_preflight: AdapterVisualPreflightRequest
    pointer: AdapterPointerRequest
    keyboard: AdapterKeyboardRequest


class VisualConformanceScenario(str, Enum):
    HAPPY_PATH = "happy_path"
    MISSING_PREFLIGHT_CHECK = "missing_preflight_check"
    GEOMETRY_CHANGED = "geometry_changed"
    OCCLUDED = "occluded"
    FOCUS_MISMATCH = "focus_mismatch"
    FAULT_BEFORE_NATIVE_START = "fault_before_native_start"
    FAULT_AFTER_NATIVE_START = "fault_after_native_start"
    FAULT_AFTER_FIRST_EVENT = "fault_after_first_event"


def build_visual_adapter_conformance_fixture() -> VisualAdapterConformanceFixture:
    """Build non-sensitive requests shared by all native adapter test suites."""

    root = build_root_record(lane=Lane.VISUAL)
    bounds = Rect(x=-20, y=10, width=100, height=80)
    root = root.model_copy(
        update={
            "descriptor": root.descriptor.model_copy(update={"bounds": bounds})
        }
    )
    observe_context = build_adapter_context()
    input_context = build_adapter_context(physical=True)
    point = IntPoint(x=10, y=20)
    geometry_check = PreconditionCheck(
        kind=PreconditionKind.GEOMETRY,
        phase=PreconditionPhase.UNDER_INPUT_LOCK,
        required=True,
        status=PreconditionStatus.PASSED,
    )
    focus_check = PreconditionCheck(
        kind=PreconditionKind.FOCUS_OWNER,
        phase=PreconditionPhase.UNDER_INPUT_LOCK,
        required=True,
        status=PreconditionStatus.PASSED,
        safe_details={"focus_root_id": root.descriptor.root_id},
    )
    return VisualAdapterConformanceFixture(
        capture=AdapterCaptureRequest(
            context=observe_context,
            root=root,
            media_type="image/png",
            include_system_cursor=True,
        ),
        pointer_preflight=AdapterVisualPreflightRequest(
            context=input_context,
            target=AdapterPointerPreflightTarget(
                kind="pointer",
                root=root,
                captured_root_bounds=bounds,
                desktop_points=[point],
                geometry_tolerance_px=2,
                checks=[
                    VisualPreflightCheck.ROOT_EXISTS,
                    VisualPreflightCheck.ROOT_VISIBLE,
                    VisualPreflightCheck.ROOT_NOT_MINIMIZED,
                    VisualPreflightCheck.CURRENT_BOUNDS,
                    VisualPreflightCheck.INSIDE_ROOT,
                    VisualPreflightCheck.HIT_TEST,
                    VisualPreflightCheck.NOT_OCCLUDED,
                ],
            ),
        ),
        focus_preflight=AdapterVisualPreflightRequest(
            context=input_context,
            target=AdapterFocusPreflightTarget(
                kind="focus",
                root=root,
                checks=[
                    VisualPreflightCheck.ROOT_EXISTS,
                    VisualPreflightCheck.FOCUS_OWNER,
                ],
            ),
        ),
        pointer=AdapterPointerRequest(
            context=input_context,
            operation=PointerOperation.MOVE,
            end_desktop_px=point,
            duration_ms=0,
            preconditions=[geometry_check],
        ),
        keyboard=AdapterKeyboardRequest(
            context=input_context,
            operation=KeyboardOperation.TYPE_TEXT,
            expected_focus_root_id=root.descriptor.root_id,
            text="synthetic-conformance-text",
            interval_ms=0,
            preconditions=[focus_check],
        ),
    )


class VisualAdapterConformanceMixin:
    """Unittest mixin consumed by each platform adapter implementation.

    Subclasses implement ``make_visual_adapter`` and may override
    ``visual_fixture`` when their isolated VM fixture needs native identities.
    The mixin intentionally is not a TestCase, so it is collected only through
    a concrete platform test class.
    """

    def make_visual_adapter(
        self,
        scenario: VisualConformanceScenario = VisualConformanceScenario.HAPPY_PATH,
    ) -> VisualAdapter:  # pragma: no cover - hook
        raise NotImplementedError

    def visual_native_mutations(
        self,
        adapter: VisualAdapter,
    ) -> Sequence[str]:  # pragma: no cover - hook
        """Return native mutation/activation operations observed by the fixture."""

        raise NotImplementedError

    def visual_fixture(self) -> VisualAdapterConformanceFixture:
        return build_visual_adapter_conformance_fixture()

    def test_visual_adapter_declares_every_exercised_capability(self):
        adapter = self.make_visual_adapter()
        capabilities = adapter.capabilities()
        required_methods = {
            AdapterMethod.CAPTURE_VISUAL,
            AdapterMethod.PREFLIGHT_VISUAL,
            AdapterMethod.DISPATCH_VISUAL_POINTER,
            AdapterMethod.DISPATCH_VISUAL_KEYBOARD,
        }
        self.assertTrue(required_methods <= set(capabilities.methods))
        self.assertFalse(isinstance(capabilities.capture_backend, UnsetType))
        self.assertFalse(isinstance(capabilities.pointer_backend, UnsetType))
        self.assertFalse(isinstance(capabilities.keyboard_backend, UnsetType))
        self.assertEqual(
            set(capabilities.visual_preflight_checks),
            set(VisualPreflightCheck),
        )

    def test_visual_adapter_capture_is_honest_and_geometrically_typed(self):
        adapter = self.make_visual_adapter()
        fixture = self.visual_fixture()
        capabilities = adapter.capabilities()
        result = adapter.capture(fixture.capture)
        self.assertEqual(result.backend, capabilities.capture_backend)
        self.assertEqual(result.media_type, fixture.capture.media_type)
        self.assertEqual(
            result.geometry.rounding_rule,
            capabilities.rounding_rule,
        )
        self.assertTrue(result.cursor.system_cursor_included)
        self.assertTrue(result.cursor.composition_confirmed)
        from computer_controller.services.visual_capture import (
            validate_capture_result,
        )

        validate_capture_result(
            result,
            request=fixture.capture,
            expected_backend=capabilities.capture_backend,
            expected_rounding=capabilities.rounding_rule,
            config=RuntimeConfig(),
        )

    def test_visual_adapter_preflight_passes_common_policy_without_activation(self):
        from computer_controller.services.visual_preflight import (
            VisualPreflightService,
        )

        adapter = self.make_visual_adapter()
        fixture = self.visual_fixture()
        service = VisualPreflightService(adapter=adapter, config=RuntimeConfig())
        pointer = service.pointer(
            context=fixture.pointer_preflight.context,
            root=fixture.pointer_preflight.target.root,
            captured_root_bounds=(
                fixture.pointer_preflight.target.captured_root_bounds
            ),
            desktop_points=list(fixture.pointer_preflight.target.desktop_points),
        )
        focus = service.focus(
            context=fixture.focus_preflight.context,
            root=fixture.focus_preflight.target.root,
        )
        self.assertTrue(
            all(check.status == PreconditionStatus.PASSED for check in pointer.checks)
        )
        self.assertTrue(
            all(check.status == PreconditionStatus.PASSED for check in focus.checks)
        )
        self.assertEqual(tuple(self.visual_native_mutations(adapter)), ())

    def test_visual_adapter_missing_preflight_check_fails_before_native_query(self):
        from computer_controller.services.visual_preflight import (
            VisualPreflightRejected,
            VisualPreflightService,
        )

        adapter = self.make_visual_adapter(
            VisualConformanceScenario.MISSING_PREFLIGHT_CHECK
        )
        fixture = self.visual_fixture()
        service = VisualPreflightService(adapter=adapter, config=RuntimeConfig())
        with self.assertRaises(VisualPreflightRejected) as raised:
            service.pointer(
                context=fixture.pointer_preflight.context,
                root=fixture.pointer_preflight.target.root,
                captured_root_bounds=(
                    fixture.pointer_preflight.target.captured_root_bounds
                ),
                desktop_points=list(
                    fixture.pointer_preflight.target.desktop_points
                ),
            )
        self.assertEqual(raised.exception.error.code, ErrorCode.UNSUPPORTED_CAPABILITY)
        self.assertEqual(tuple(self.visual_native_mutations(adapter)), ())

    def test_visual_adapter_unsafe_preflight_facts_fail_closed_without_activation(self):
        from computer_controller.services.visual_preflight import (
            VisualPreflightRejected,
            VisualPreflightService,
        )

        cases = (
            (
                VisualConformanceScenario.GEOMETRY_CHANGED,
                "pointer",
                ErrorCode.VISUAL_GEOMETRY_CHANGED,
            ),
            (
                VisualConformanceScenario.OCCLUDED,
                "pointer",
                ErrorCode.VISUAL_TARGET_OCCLUDED,
            ),
            (
                VisualConformanceScenario.FOCUS_MISMATCH,
                "focus",
                ErrorCode.VISUAL_FOCUS_PRECONDITION_FAILED,
            ),
        )
        fixture = self.visual_fixture()
        for scenario, operation, expected_code in cases:
            with self.subTest(scenario=scenario):
                adapter = self.make_visual_adapter(scenario)
                service = VisualPreflightService(
                    adapter=adapter,
                    config=RuntimeConfig(),
                )
                with self.assertRaises(VisualPreflightRejected) as raised:
                    if operation == "pointer":
                        service.pointer(
                            context=fixture.pointer_preflight.context,
                            root=fixture.pointer_preflight.target.root,
                            captured_root_bounds=(
                                fixture.pointer_preflight.target.captured_root_bounds
                            ),
                            desktop_points=list(
                                fixture.pointer_preflight.target.desktop_points
                            ),
                        )
                    else:
                        service.focus(
                            context=fixture.focus_preflight.context,
                            root=fixture.focus_preflight.target.root,
                        )
                self.assertEqual(raised.exception.error.code, expected_code)
                self.assertEqual(tuple(self.visual_native_mutations(adapter)), ())

    def test_visual_adapter_dispatch_preserves_native_facts_and_redaction(self):
        adapter = self.make_visual_adapter()
        fixture = self.visual_fixture()
        capabilities = adapter.capabilities()
        pointer = adapter.dispatch_pointer(fixture.pointer)
        keyboard = adapter.dispatch_keyboard(fixture.keyboard)
        self._assert_dispatch_consistency(pointer)
        self._assert_dispatch_consistency(keyboard)
        self.assertEqual(
            pointer.path_name,
            (
                f"{fixture.pointer.context.provider}:"
                f"{capabilities.pointer_backend}:"
                f"{fixture.pointer.operation.value}"
            ),
        )
        self.assertEqual(
            keyboard.path_name,
            (
                f"{fixture.keyboard.context.provider}:"
                f"{capabilities.keyboard_backend}:"
                f"{fixture.keyboard.operation.value}"
            ),
        )
        self.assertFalse(keyboard.system_pointer_moved)
        if pointer.provider_accepted:
            self.assertTrue(pointer.system_pointer_moved)
            self.assertEqual(
                pointer.final_cursor_position,
                fixture.pointer.end_desktop_px,
            )
        self.assertNotIn(fixture.keyboard.text, repr(wire_value(keyboard)))

    def test_visual_adapter_fault_injection_preserves_native_boundaries(self):
        cases = (
            (
                VisualConformanceScenario.FAULT_BEFORE_NATIVE_START,
                False,
                False,
                0,
                False,
            ),
            (
                VisualConformanceScenario.FAULT_AFTER_NATIVE_START,
                True,
                False,
                0,
                None,
            ),
            (
                VisualConformanceScenario.FAULT_AFTER_FIRST_EVENT,
                True,
                False,
                1,
                True,
            ),
        )
        fixture = self.visual_fixture()
        for scenario, started, returned, events, moved in cases:
            with self.subTest(scenario=scenario):
                adapter = self.make_visual_adapter(scenario)
                result = adapter.dispatch_pointer(fixture.pointer)
                self._assert_dispatch_consistency(result)
                self.assertEqual(result.call_started, started)
                self.assertEqual(result.call_returned, returned)
                self.assertEqual(result.emitted_event_count, events)
                self.assertEqual(len(result.emitted_events), events)
                self.assertFalse(result.emitted_events_truncated)
                self.assertEqual(result.system_pointer_moved, moved)
                self.assertIsNone(result.provider_accepted)
                self.assertFalse(isinstance(result.native_error_category, UnsetType))

    def _assert_dispatch_consistency(self, result) -> None:
        if result.call_returned:
            self.assertTrue(result.call_started)
        if result.emitted_events:
            self.assertTrue(result.call_started)
        if result.emitted_event_count:
            self.assertTrue(result.call_started)
        if result.provider_accepted is not None:
            self.assertTrue(result.call_returned)
        if not result.call_started:
            self.assertEqual(result.emitted_event_count, 0)
            self.assertFalse(result.emitted_events)
            self.assertFalse(result.emitted_events_truncated)
            self.assertFalse(result.system_pointer_moved)
            self.assertTrue(isinstance(result.final_cursor_position, UnsetType))
        if result.system_pointer_moved:
            self.assertTrue(result.call_started)
        if not isinstance(result.final_cursor_position, UnsetType):
            self.assertTrue(result.call_started)
            self.assertTrue(result.system_pointer_moved)


__all__ = [
    "VisualAdapterConformanceFixture",
    "VisualAdapterConformanceMixin",
    "VisualConformanceScenario",
    "build_visual_adapter_conformance_fixture",
]
