import unittest

from pydantic import ValidationError

from computer_controller.contracts.actions import (
    ClipboardWriteAndPasteAction,
    ClipboardEncoding,
    ClickAction,
    DragAction,
    HoldKeyAction,
    HotkeyAction,
    KeyPressAction,
    MouseDownAction,
    MouseUpAction,
    MovePointerAction,
    ScrollAction,
    ScrollDeltaAction,
    ScrollDirection,
    TypeTextAction,
)
from computer_controller.contracts.adapters import (
    AdapterCapabilities,
    AdapterDispatchResult,
    AdapterKeyboardResult,
    KeyboardOperation,
    NativeEventRecord,
    PointerOperation,
    AdapterMethod,
)
from computer_controller.contracts.execution import (
    PreconditionCheck,
    PreconditionKind,
    PreconditionPhase,
    PreconditionStatus,
)
from computer_controller.contracts.outcomes import CleanupStatus, DispatchStatus, ScrollUnit
from computer_controller.contracts.scalars import (
    CoordinateSpace,
    IntPoint,
    MouseButton,
    Point,
    RoundingRule,
)
from computer_controller.contracts.base import wire_value
from computer_controller.contracts.targets import CoordinatePoint, VisualPointTarget
from computer_controller.contracts.testing.builders import build_adapter_context
from computer_controller.core.visual_transforms import ResolvedVisualPoint
from computer_controller.services.visual_commands import (
    VisualCommandError,
    VisualCommandUnsupported,
    build_keyboard_request,
    build_pointer_request,
    dispatch_cleanup_result,
    keyboard_execution_facts,
    pointer_execution_facts,
)


TARGET = VisualPointTarget(
    point=CoordinatePoint(
        space=CoordinateSpace.CAPTURE_PX,
        x=10,
        y=20,
    )
)


def resolved(x: int, y: int) -> ResolvedVisualPoint:
    return ResolvedVisualPoint(
        source=CoordinatePoint(
            space=CoordinateSpace.CAPTURE_PX,
            x=float(x),
            y=float(y),
        ),
        model=None,
        capture=Point(x=float(x), y=float(y)),
        desktop_unrounded=Point(x=float(x - 20), y=float(y + 10)),
        desktop=IntPoint(x=x - 20, y=y + 10),
    )


def preconditions() -> list[PreconditionCheck]:
    return [
        PreconditionCheck(
            kind=PreconditionKind.GEOMETRY,
            phase=PreconditionPhase.UNDER_INPUT_LOCK,
            required=True,
            status=PreconditionStatus.PASSED,
        )
    ]


def dispatch_result(
    *,
    started: bool,
    returned: bool,
    accepted: bool | None,
) -> AdapterDispatchResult:
    return AdapterDispatchResult(
        path_name="synthetic-input",
        call_started=started,
        call_returned=returned,
        provider_accepted=accepted,
        provider_readback={"synthetic": True},
        cleanup_status=CleanupStatus.NOT_NEEDED,
        emitted_event_count=0,
        emitted_events=[],
        emitted_events_truncated=False,
        system_pointer_moved=started,
    )


class VisualCommandTranslationTests(unittest.TestCase):
    def setUp(self):
        self.context = build_adapter_context(physical=True)
        self.target = resolved(10, 20)
        self.checks = preconditions()
        self.capabilities = AdapterCapabilities(
            methods=[
                AdapterMethod.DISPATCH_VISUAL_POINTER,
                AdapterMethod.DISPATCH_VISUAL_KEYBOARD,
            ],
            pointer_backend="synthetic-pointer",
            keyboard_backend="synthetic-keyboard",
            rounding_rule=RoundingRule.NEAREST_HALF_AWAY_FROM_ZERO,
            platform_details={},
        )

    def pointer(self, action, **targets):
        return build_pointer_request(
            action,
            capabilities=self.capabilities,
            context=self.context,
            preconditions=self.checks,
            **targets,
        )

    def test_pointer_actions_translate_complete_normalized_fields(self):
        click = self.pointer(
            ClickAction(action="click", target=TARGET, count=2, interval_ms=25),
            target=self.target,
        )
        self.assertEqual(click.operation, PointerOperation.CLICK)
        self.assertEqual(click.end_desktop_px, self.target.desktop)
        self.assertEqual(click.click_count, 2)

        move = self.pointer(
            MovePointerAction(
                action="move_pointer",
                target=TARGET,
                duration_ms=250,
            ),
            target=self.target,
        )
        self.assertEqual(move.operation, PointerOperation.MOVE)
        self.assertEqual(move.duration_ms, 250)

        drag = self.pointer(
            DragAction(
                action="drag",
                from_=TARGET,
                to=TARGET,
                duration_ms=800,
                steps=20,
            ),
            start=resolved(1, 2),
            end=self.target,
        )
        self.assertEqual(drag.operation, PointerOperation.DRAG)
        self.assertEqual(drag.start_desktop_px, IntPoint(x=-19, y=12))
        self.assertEqual(drag.end_desktop_px, self.target.desktop)

        down = self.pointer(
            MouseDownAction(
                action="mouse_down",
                target=TARGET,
                button=MouseButton.RIGHT,
            ),
            target=self.target,
        )
        self.assertEqual(down.operation, PointerOperation.MOUSE_DOWN)
        self.assertEqual(down.end_desktop_px, self.target.desktop)
        self.assertEqual(down.button.value, "right")

        up = self.pointer(
            MouseUpAction(action="mouse_up", button=MouseButton.RIGHT),
        )
        self.assertEqual(up.operation, PointerOperation.MOUSE_UP)
        self.assertEqual(up.button.value, "right")

    def test_scroll_direction_and_delta_preserve_explicit_signs(self):
        expected = {
            ScrollDirection.UP: (0, 3),
            ScrollDirection.DOWN: (0, -3),
            ScrollDirection.LEFT: (-3, 0),
            ScrollDirection.RIGHT: (3, 0),
        }
        for direction, deltas in expected.items():
            with self.subTest(direction=direction):
                request = self.pointer(
                    ScrollAction(
                        action="scroll",
                        target=TARGET,
                        direction=direction,
                        amount=3,
                    ),
                    target=self.target,
                )
                self.assertEqual(
                    (request.scroll_delta_x, request.scroll_delta_y),
                    deltas,
                )
        delta = self.pointer(
            ScrollDeltaAction(
                action="scroll_delta",
                target=TARGET,
                delta_x=17,
                delta_y=-29,
            ),
            target=self.target,
        )
        self.assertEqual(delta.operation, PointerOperation.SCROLL)
        self.assertEqual((delta.scroll_delta_x, delta.scroll_delta_y), (17, -29))

    def test_missing_grounded_pointer_target_is_refused(self):
        with self.assertRaises(VisualCommandError):
            self.pointer(ClickAction(action="click", target=TARGET))

    def test_keyboard_actions_translate_without_copying_text_to_facts(self):
        typed = build_keyboard_request(
            TypeTextAction(
                action="type_text",
                target={"focused": True},
                text="sensitive synthetic text",
                interval_ms=15,
            ),
            capabilities=self.capabilities,
            context=self.context,
            expected_focus_root_id="root_synthetic_1",
            preconditions=self.checks,
        )
        self.assertEqual(typed.operation, KeyboardOperation.TYPE_TEXT)
        self.assertEqual(typed.text, "sensitive synthetic text")
        self.assertEqual(typed.interval_ms, 15)

        actions = (
            (
                KeyPressAction(
                    action="key_press",
                    target={"focused": True},
                    key="ENTER",
                    presses=2,
                    interval_ms=10,
                ),
                KeyboardOperation.KEY_PRESS,
            ),
            (
                HotkeyAction(
                    action="hotkey",
                    target={"focused": True},
                    keys=["CTRL", "S"],
                ),
                KeyboardOperation.HOTKEY,
            ),
            (
                HoldKeyAction(
                    action="hold_key",
                    target={"focused": True},
                    key="SHIFT",
                    duration_ms=100,
                ),
                KeyboardOperation.HOLD_KEY,
            ),
        )
        for action, operation in actions:
            with self.subTest(operation=operation):
                request = build_keyboard_request(
                    action,
                    capabilities=self.capabilities,
                    context=self.context,
                    expected_focus_root_id="root_synthetic_1",
                    preconditions=self.checks,
                )
                self.assertEqual(request.operation, operation)

        result = AdapterKeyboardResult(
            **dispatch_result(started=True, returned=True, accepted=True).model_dump(),
            normalized_keys=[],
            focus_owner_precheck_passed=True,
            released_keys=[],
        )
        facts = keyboard_execution_facts(result, provider="synthetic")
        self.assertNotIn("sensitive synthetic text", repr(wire_value(facts)))

    def test_clipboard_write_and_paste_is_refused_before_content_is_dropped(self):
        action = ClipboardWriteAndPasteAction(
            action="clipboard_write_and_paste",
            target={"focused": True},
            content={
                "media_type": "text/plain",
                "encoding": ClipboardEncoding.UTF8,
                "data": "synthetic clipboard content",
                "decoded_bytes": 27,
            },
        )
        with self.assertRaisesRegex(
            VisualCommandError,
            "multi-command coordinator plan",
        ):
            build_keyboard_request(
                action,
                capabilities=self.capabilities,
                context=self.context,
                expected_focus_root_id="root_synthetic_1",
                preconditions=self.checks,
            )

    def test_replace_text_is_left_to_multi_command_coordination(self):
        with self.assertRaises(VisualCommandError):
            build_keyboard_request(
                TypeTextAction(
                    action="type_text",
                    target={"focused": True},
                    text="synthetic",
                    replace=True,
                ),
                capabilities=self.capabilities,
                context=self.context,
                expected_focus_root_id="root_synthetic_1",
                preconditions=self.checks,
            )

    def test_unadvertised_input_capability_is_refused_before_translation(self):
        unavailable = AdapterCapabilities(
            methods=[],
            rounding_rule=RoundingRule.NEAREST_HALF_AWAY_FROM_ZERO,
            platform_details={},
        )
        with self.assertRaises(VisualCommandUnsupported) as raised:
            build_pointer_request(
                ClickAction(action="click", target=TARGET),
                capabilities=unavailable,
                context=self.context,
                preconditions=self.checks,
                target=self.target,
            )
        self.assertEqual(
            raised.exception.capability,
            AdapterMethod.DISPATCH_VISUAL_POINTER.value,
        )

    def test_input_requests_require_the_scheduler_physical_token(self):
        without_token = build_adapter_context()
        with self.assertRaises(ValidationError):
            build_pointer_request(
                MovePointerAction(action="move_pointer", target=TARGET),
                capabilities=self.capabilities,
                context=without_token,
                preconditions=self.checks,
                target=self.target,
            )
        with self.assertRaises(ValidationError):
            build_keyboard_request(
                KeyPressAction(
                    action="key_press",
                    target={"focused": True},
                    key="ENTER",
                ),
                capabilities=self.capabilities,
                context=without_token,
                expected_focus_root_id="root_synthetic_1",
                preconditions=self.checks,
            )

    def test_dispatch_facts_preserve_adapter_uncertainty(self):
        cases = (
            (False, False, False, DispatchStatus.NOT_DISPATCHED),
            (True, False, None, DispatchStatus.UNKNOWN),
            (True, True, None, DispatchStatus.UNKNOWN),
            (True, True, True, DispatchStatus.DISPATCHED),
            (True, True, False, DispatchStatus.NOT_DISPATCHED),
        )
        for started, returned, accepted, expected in cases:
            with self.subTest(expected=expected):
                facts = pointer_execution_facts(
                    dispatch_result(
                        started=started,
                        returned=returned,
                        accepted=accepted,
                    ),
                    provider="synthetic",
                    target=self.target,
                    scroll_unit=ScrollUnit.DETENT,
                )
                self.assertEqual(facts.status, expected)
                self.assertEqual(facts.native_call_started, started)
                self.assertEqual(facts.native_call_returned, returned)
                self.assertEqual(facts.provider_accepted, accepted)
                self.assertEqual(facts.capture_coordinates, self.target.capture)
                self.assertEqual(facts.desktop_coordinates, self.target.desktop)
                self.assertEqual(facts.scroll_unit, ScrollUnit.DETENT)

    def test_dispatch_evidence_contract_and_public_total(self):
        prefix = [
            NativeEventRecord(
                kind="pointer_drag",
                ordinal=ordinal,
                submitted=True,
                timestamp_monotonic_ns=ordinal + 1,
            )
            for ordinal in range(9_999)
        ]
        terminal = NativeEventRecord(
            kind="pointer_up",
            ordinal=10_002,
            submitted=None,
            timestamp_monotonic_ns=10_003,
        )
        values = dispatch_result(
            started=True,
            returned=False,
            accepted=None,
        ).model_dump()
        values.update(
            emitted_event_count=10_003,
            emitted_events=[*prefix, terminal],
            emitted_events_truncated=True,
        )
        result = AdapterDispatchResult(**values)

        facts = pointer_execution_facts(result, provider="synthetic")

        self.assertEqual(facts.emitted_event_count, 10_003)
        self.assertIsNone(result.emitted_events[-1].submitted)

        invalid_updates = (
            {
                "emitted_event_count": 0,
                "emitted_events": [prefix[0]],
                "emitted_events_truncated": False,
            },
            {
                "emitted_event_count": 2,
                "emitted_events": [prefix[0]],
                "emitted_events_truncated": False,
            },
            {
                "emitted_event_count": 1,
                "emitted_events": [prefix[0]],
                "emitted_events_truncated": True,
            },
            {
                "emitted_event_count": 10_003,
                "emitted_events": [*prefix, terminal],
                "emitted_events_truncated": False,
            },
            {
                "emitted_event_count": 10_003,
                "emitted_events": [*prefix[1:], prefix[0], terminal],
                "emitted_events_truncated": True,
            },
            {
                "emitted_event_count": 10_002,
                "emitted_events": [*prefix, terminal],
                "emitted_events_truncated": True,
            },
        )
        for update in invalid_updates:
            with self.subTest(update=update["emitted_event_count"]):
                with self.assertRaises(ValidationError):
                    AdapterDispatchResult(**(values | update))

    def test_cleanup_status_and_releases_are_preserved_separately(self):
        result_values = dispatch_result(
            started=True,
            returned=True,
            accepted=True,
        ).model_dump()
        result_values["cleanup_status"] = CleanupStatus.COMPLETED
        result = AdapterKeyboardResult(
            **result_values,
            normalized_keys=["CTRL"],
            focus_owner_precheck_passed=True,
            released_keys=["CTRL"],
        )
        cleanup = dispatch_cleanup_result(result)
        self.assertEqual(cleanup.status, CleanupStatus.COMPLETED)
        self.assertTrue(cleanup.attempted)
        self.assertEqual(cleanup.released_keys, ["CTRL"])


if __name__ == "__main__":
    unittest.main()
