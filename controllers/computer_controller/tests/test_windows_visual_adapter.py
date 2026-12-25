from __future__ import annotations

import json
import time
import unittest
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import Mock, patch

from PIL import Image

from computer_controller.contracts.adapters import (
    AdapterEnumerateRootsRequest,
    AdapterKeyboardRequest,
    AdapterMethod,
    AdapterPointerRequest,
    AdapterReleaseInputRequest,
    AdapterPlatform,
    KeyboardOperation,
    PointerOperation,
    VisualPreflightCheck,
)
from computer_controller.contracts.config import RuntimeConfig
from computer_controller.contracts.health import ComponentStatus, HealthComponent
from computer_controller.contracts.outcomes import CleanupStatus
from computer_controller.contracts.scalars import MouseButton, Rect, RootKind
from computer_controller.contracts.scheduler import PhysicalInputAcquire
from computer_controller.contracts.testing.builders import build_adapter_context
from computer_controller.contracts.testing.controls import ManualClock
from computer_controller.contracts.testing.visual_conformance import (
    VisualAdapterConformanceFixture,
    VisualAdapterConformanceMixin,
    VisualConformanceScenario,
    build_visual_adapter_conformance_fixture,
)
from computer_controller.core import runtime
from computer_controller.core.physical_input import PhysicalInputAuthority
from computer_controller.platforms.windows.native import (
    CtypesWindowsApi,
    MAX_ROOTS,
    NativeDisplay,
    NativeRect,
    NativeRoot,
    NativeScreenGeometry,
    WINDOWS_PROVIDER,
    WindowsSessionSnapshot,
    WindowsVisualNative,
    WindowsVisualUnavailable,
)
from computer_controller.platforms.windows.visual import (
    WindowsVisualAdapter,
    WindowsVisualUnsupported,
)
from computer_controller.scripts import qualify_windows_visual_adapter
from computer_controller.services import input_controller
from computer_controller.services.http_health import Phase1HealthService
from computer_controller.services.visual_capture import validate_capture_result


WINDOW_HANDLE = 0x100
OTHER_HANDLE = 0x200


def deadline() -> int:
    return time.monotonic_ns() + 5_000_000_000


def windows_context(context):
    return context.model_copy(
        update={
            "platform": AdapterPlatform.WINDOWS,
            "provider": WINDOWS_PROVIDER,
            "absolute_deadline_monotonic_ns": deadline(),
        }
    )


def windows_fixture() -> VisualAdapterConformanceFixture:
    fixture = build_visual_adapter_conformance_fixture()
    root = fixture.capture.root.model_copy(
        update={
            "descriptor": fixture.capture.root.descriptor.model_copy(
                update={"pid": 1000 + WINDOW_HANDLE}
            ),
            "provider_identity": f"win32-window:{WINDOW_HANDLE:x}",
            "native_surface_identity": f"win32:hwnd:{WINDOW_HANDLE:x}",
            "process_generation": 123456 + WINDOW_HANDLE,
        }
    )
    capture = fixture.capture.model_copy(
        update={"context": windows_context(fixture.capture.context), "root": root}
    )
    pointer_preflight = fixture.pointer_preflight.model_copy(
        update={
            "context": windows_context(fixture.pointer_preflight.context),
            "target": fixture.pointer_preflight.target.model_copy(
                update={"root": root}
            ),
        }
    )
    focus_preflight = fixture.focus_preflight.model_copy(
        update={
            "context": windows_context(fixture.focus_preflight.context),
            "target": fixture.focus_preflight.target.model_copy(update={"root": root}),
        }
    )
    return VisualAdapterConformanceFixture(
        capture=capture,
        pointer_preflight=pointer_preflight,
        focus_preflight=focus_preflight,
        pointer=fixture.pointer.model_copy(
            update={"context": windows_context(fixture.pointer.context)}
        ),
        keyboard=fixture.keyboard.model_copy(
            update={"context": windows_context(fixture.keyboard.context)}
        ),
    )


def pointer_request(operation: PointerOperation, **values) -> AdapterPointerRequest:
    fixture = windows_fixture().pointer
    return AdapterPointerRequest(
        context=fixture.context,
        operation=operation,
        preconditions=list(fixture.preconditions),
        **values,
    )


def keyboard_request(
    operation: KeyboardOperation,
    **values,
) -> AdapterKeyboardRequest:
    fixture = windows_fixture().keyboard
    return AdapterKeyboardRequest(
        context=fixture.context,
        operation=operation,
        expected_focus_root_id=fixture.expected_focus_root_id,
        preconditions=list(fixture.preconditions),
        **values,
    )


class FakeWindowsApi:
    def __init__(
        self,
        scenario: VisualConformanceScenario = VisualConformanceScenario.HAPPY_PATH,
    ) -> None:
        self.scenario = scenario
        self.mutations: list[str] = []
        self.process_generation_offset = 0
        self.root_bounds_override: NativeRect | None = None
        self.session = WindowsSessionSnapshot(7, "Default", True)
        self.geometry = NativeScreenGeometry(
            virtual_bounds=NativeRect(x=-200, y=-100, width=1000, height=700),
            displays=(
                NativeDisplay(
                    display_id=r"\\.\DISPLAY2",
                    bounds=NativeRect(x=-200, y=0, width=200, height=400),
                    scale=1.5,
                    primary=False,
                ),
                NativeDisplay(
                    display_id=r"\\.\DISPLAY1",
                    bounds=NativeRect(x=0, y=-100, width=800, height=700),
                    scale=1.0,
                    primary=True,
                ),
            ),
        )

    def ensure_dpi_awareness(self) -> str:
        return "per_monitor_v2"

    def session_snapshot(self) -> WindowsSessionSnapshot:
        return self.session

    def screen_geometry(self) -> NativeScreenGeometry:
        return self.geometry

    @staticmethod
    def cursor_position() -> tuple[int, int]:
        return 10, 20

    @staticmethod
    def capture_screen(bounds: NativeRect):
        return (
            Image.new("RGB", (bounds.width, bounds.height), (12, 34, 56)),
            (10, 20),
            True,
        )

    def root(
        self,
        handle: int = WINDOW_HANDLE,
        *,
        transient: bool = False,
    ) -> NativeRoot:
        bounds = self.root_bounds_override or NativeRect(
            x=-20,
            y=10,
            width=100,
            height=80,
        )
        if (
            self.root_bounds_override is None
            and self.scenario == VisualConformanceScenario.GEOMETRY_CHANGED
        ):
            bounds = NativeRect(x=-15, y=10, width=100, height=80)
        return NativeRoot(
            provider_identity=f"win32-window:{handle:x}",
            surface_identity=f"win32:hwnd:{handle:x}",
            surface_handle=handle,
            kind=RootKind.DIALOG if transient else RootKind.WINDOW,
            title="Synthetic window",
            app_name="synthetic.exe",
            pid=1000 + handle,
            process_generation=(
                123456 + handle + self.process_generation_offset
            ),
            bounds=bounds,
            scale=1.5,
            active=handle == WINDOW_HANDLE,
            focused=handle == WINDOW_HANDLE,
            visible=True,
            minimized=False,
            transient=transient,
        )

    def enumerate_windows(self) -> tuple[NativeRoot, ...]:
        return self.root(), self.root(OTHER_HANDLE, transient=True)

    def window_snapshot(self, handle: int) -> NativeRoot | None:
        if handle == WINDOW_HANDLE:
            return self.root()
        if handle == OTHER_HANDLE:
            return self.root(OTHER_HANDLE, transient=True)
        return None

    @staticmethod
    def active_root_handle() -> int | None:
        return WINDOW_HANDLE

    def focus_root_handle(self) -> int | None:
        if self.scenario == VisualConformanceScenario.FOCUS_MISMATCH:
            return OTHER_HANDLE
        return WINDOW_HANDLE

    def window_at_point(self, _x: int, _y: int) -> tuple[int | None, str | None]:
        if self.scenario == VisualConformanceScenario.OCCLUDED:
            return OTHER_HANDLE, "SyntheticOccluder"
        return WINDOW_HANDLE, "SyntheticWindow"


class FakeScheduler:
    @staticmethod
    def physical_session(_token_id: str, _lease_id: str):
        return object()


class FakeInputExecutor:
    def __init__(
        self,
        api: FakeWindowsApi,
        scenario: VisualConformanceScenario,
    ) -> None:
        self.api = api
        self.scenario = scenario

    @staticmethod
    def available() -> bool:
        return True

    def dispatch_pointer(self, _session, request, trace) -> None:
        if self.scenario == VisualConformanceScenario.FAULT_BEFORE_NATIVE_START:
            raise RuntimeError("synthetic before-native fault")
        self.api.mutations.append("SendInput")
        trace.backend_name = "sendinput"
        trace.call_started = True
        if self.scenario == VisualConformanceScenario.FAULT_AFTER_NATIVE_START:
            trace.native_error_category = "synthetic_after_native_start"
            raise RuntimeError("synthetic native fault")
        trace.record_attempt("pointer_move", True)
        trace.system_pointer_moved = True
        trace.final_cursor_position = (
            request.end_desktop_px.x,
            request.end_desktop_px.y,
        )
        if self.scenario == VisualConformanceScenario.FAULT_AFTER_FIRST_EVENT:
            trace.native_error_category = "synthetic_after_first_event"
            raise RuntimeError("synthetic partial native fault")
        trace.call_returned = True
        trace.provider_accepted = True

    def dispatch_keyboard(self, _session, _request, trace) -> None:
        self.api.mutations.append("SendInput")
        trace.backend_name = "sendinput"
        trace.call_started = True
        trace.call_returned = True
        trace.provider_accepted = True
        trace.record_attempt("text_key_down", True)

    @staticmethod
    def release(_session, _deadline):
        raise AssertionError("release is not used by the conformance fixture")


class ScenarioWindowsVisualAdapter(WindowsVisualAdapter):
    def __init__(self, *, scenario: VisualConformanceScenario, **kwargs) -> None:
        super().__init__(**kwargs)
        self.scenario = scenario

    def capabilities(self):
        capabilities = super().capabilities()
        if self.scenario != VisualConformanceScenario.MISSING_PREFLIGHT_CHECK:
            return capabilities
        return capabilities.model_copy(
            update={
                "visual_preflight_checks": [
                    item
                    for item in capabilities.visual_preflight_checks
                    if item != VisualPreflightCheck.NOT_OCCLUDED
                ]
            }
        )


class WindowsVisualConformanceTests(
    VisualAdapterConformanceMixin,
    unittest.TestCase,
):
    def make_visual_adapter(
        self,
        scenario: VisualConformanceScenario = VisualConformanceScenario.HAPPY_PATH,
    ) -> WindowsVisualAdapter:
        api = FakeWindowsApi(scenario)
        return ScenarioWindowsVisualAdapter(
            scenario=scenario,
            native=WindowsVisualNative(api=api),
            scheduler=FakeScheduler(),
            input_executor=FakeInputExecutor(api, scenario),
        )

    @staticmethod
    def visual_native_mutations(adapter: WindowsVisualAdapter):
        return adapter._native._api.mutations

    @staticmethod
    def visual_fixture() -> VisualAdapterConformanceFixture:
        return windows_fixture()

    def test_keyboard_expected_focus_root_must_match_precondition(self):
        fixture = windows_fixture()
        request = fixture.keyboard.model_copy(
            update={"expected_focus_root_id": "root_synthetic_2"}
        )
        adapter = self.make_visual_adapter()

        result = adapter.dispatch_keyboard(request)

        self.assertFalse(result.call_started)
        self.assertFalse(result.focus_owner_precheck_passed)
        self.assertEqual(
            result.native_error_category,
            "visual_focus_precondition_failed",
        )


class WindowsNativeObservationTests(unittest.TestCase):
    def test_capture_only_binds_focus_stable_across_capture(self):
        api = FakeWindowsApi()
        api.focus_root_handle = Mock(
            side_effect=[WINDOW_HANDLE, OTHER_HANDLE]
        )
        api.active_root_handle = Mock(
            side_effect=[WINDOW_HANDLE, OTHER_HANDLE]
        )

        capture = WindowsVisualNative(api=api).capture(
            absolute_deadline_monotonic_ns=deadline(),
            media_type="image/png",
        )

        self.assertIsNone(capture.focused_window)

    def test_capture_rejects_reused_focus_handle_identity(self):
        api = FakeWindowsApi()
        capture_screen = api.capture_screen

        def capture_after_replacement(bounds: NativeRect):
            result = capture_screen(bounds)
            api.process_generation_offset = 1
            return result

        api.capture_screen = capture_after_replacement

        capture = WindowsVisualNative(api=api).capture(
            absolute_deadline_monotonic_ns=deadline(),
            media_type="image/png",
        )

        self.assertIsNone(capture.focused_window)

    def test_desktop_capture_binds_focus_and_refuses_changed_window(self):
        api = FakeWindowsApi()
        adapter = WindowsVisualAdapter(
            native=WindowsVisualNative(api=api), scheduler=FakeScheduler(),
            input_executor=FakeInputExecutor(api, VisualConformanceScenario.HAPPY_PATH),
        )
        fixture = windows_fixture()
        root = fixture.capture.root.model_copy(update={
            "descriptor": fixture.capture.root.descriptor.model_copy(update={"kind": RootKind.DESKTOP}),
        })
        capture = adapter.capture(fixture.capture.model_copy(update={"root": root}))
        request = fixture.focus_preflight.model_copy(update={
            "target": fixture.focus_preflight.target.model_copy(update={
                "root": root, "focused_window": capture.focused_window,
            }),
        })
        self.assertEqual(adapter.preflight_visual(request).facts.focus_root_id, root.descriptor.root_id)
        api.scenario = VisualConformanceScenario.FOCUS_MISMATCH
        self.assertNotEqual(adapter.preflight_visual(request).facts.focus_root_id, root.descriptor.root_id)
        api.scenario = VisualConformanceScenario.HAPPY_PATH
        api.process_generation_offset = 1
        self.assertNotEqual(adapter.preflight_visual(request).facts.focus_root_id, root.descriptor.root_id)

    def test_mixed_dpi_geometry_capture_and_roots_are_physical(self):
        api = FakeWindowsApi()
        native = WindowsVisualNative(api=api)
        snapshot = native.capabilities()
        self.assertTrue(snapshot.capture_ready)
        self.assertEqual(snapshot.dpi_awareness, "per_monitor_v2")
        self.assertEqual(snapshot.platform_details["virtual_origin_x"], -200)

        capture = native.capture(
            absolute_deadline_monotonic_ns=deadline(),
            media_type="image/png",
            surface_handle=WINDOW_HANDLE,
        )
        self.assertEqual((capture.bounds.x, capture.bounds.y), (-20, 10))
        self.assertEqual(capture.scale, 1.5)
        self.assertTrue(capture.image_bytes.startswith(b"\x89PNG"))
        self.assertTrue(capture.cursor_composition_confirmed)

        api.root_bounds_override = NativeRect(
            x=-250,
            y=10,
            width=100,
            height=80,
        )
        clipped = native.capture(
            absolute_deadline_monotonic_ns=deadline(),
            media_type="image/png",
            surface_handle=WINDOW_HANDLE,
        )
        self.assertEqual(clipped.bounds, NativeRect(-200, 10, 50, 80))
        api.root_bounds_override = None

        generation, roots = native.enumerate_roots_with_generation(
            absolute_deadline_monotonic_ns=deadline(),
            include_transient=False,
            pid=None,
        )
        self.assertEqual(generation, 1)
        self.assertEqual(
            [root.kind for root in roots],
            [RootKind.DESKTOP, RootKind.DISPLAY, RootKind.DISPLAY, RootKind.WINDOW],
        )
        self.assertEqual(roots[1].scale, 1.5)

    def test_session_loss_invalidates_capabilities_and_advances_generation(self):
        api = FakeWindowsApi()
        native = WindowsVisualNative(api=api)
        self.assertEqual(native.provider_generation(), 1)
        api.session = WindowsSessionSnapshot(
            7,
            "Winlogon",
            False,
            "interactive_desktop_unavailable",
        )
        self.assertFalse(native.capabilities().capture_ready)
        self.assertEqual(
            native.capabilities().platform_details["unavailable_reason"],
            "interactive_desktop_unavailable",
        )
        api.session = WindowsSessionSnapshot(7, "Default", True)
        self.assertTrue(native.capabilities().capture_ready)
        self.assertEqual(native.provider_generation(), 2)

    def test_capture_rejects_root_from_replaced_windows_session(self):
        api = FakeWindowsApi()
        native = WindowsVisualNative(api=api)
        adapter = WindowsVisualAdapter(
            native=native,
            scheduler=FakeScheduler(),
            input_executor=FakeInputExecutor(
                api,
                VisualConformanceScenario.HAPPY_PATH,
            ),
        )
        fixture = windows_fixture()
        self.assertEqual(native.provider_generation(), 1)
        api.session = WindowsSessionSnapshot(
            7,
            "Winlogon",
            False,
            "interactive_desktop_unavailable",
        )
        self.assertFalse(native.capabilities().capture_ready)
        api.session = WindowsSessionSnapshot(7, "Default", True)
        self.assertEqual(native.provider_generation(), 2)

        with self.assertRaises(WindowsVisualUnavailable) as raised:
            adapter.capture(fixture.capture)

        self.assertEqual(raised.exception.reason, "provider_generation_changed")

    def test_preflight_rejects_root_from_replaced_windows_session(self):
        api = FakeWindowsApi()
        native = WindowsVisualNative(api=api)
        adapter = WindowsVisualAdapter(
            native=native,
            scheduler=FakeScheduler(),
            input_executor=FakeInputExecutor(
                api,
                VisualConformanceScenario.HAPPY_PATH,
            ),
        )
        fixture = windows_fixture()
        self.assertEqual(native.provider_generation(), 1)
        api.session = WindowsSessionSnapshot(
            7,
            "Winlogon",
            False,
            "interactive_desktop_unavailable",
        )
        self.assertFalse(native.capabilities().preflight_ready)
        api.session = WindowsSessionSnapshot(7, "Default", True)
        self.assertEqual(native.provider_generation(), 2)

        for request in (
            fixture.pointer_preflight,
            fixture.focus_preflight,
        ):
            with self.subTest(kind=request.target.kind):
                with self.assertRaises(WindowsVisualUnavailable) as raised:
                    adapter.preflight_visual(request)
                self.assertEqual(
                    raised.exception.reason,
                    "provider_generation_changed",
                )

    def test_pidless_hwnd_identity_is_not_actionable(self):
        api = FakeWindowsApi()
        adapter = WindowsVisualAdapter(
            native=WindowsVisualNative(api=api),
            scheduler=FakeScheduler(),
            input_executor=FakeInputExecutor(
                api,
                VisualConformanceScenario.HAPPY_PATH,
            ),
        )
        fixture = windows_fixture()
        root_values = fixture.capture.root.model_dump(
            mode="python",
            exclude_unset=True,
        )
        root_values.pop("process_generation")
        root_values["descriptor"].pop("pid")
        weak_root = type(fixture.capture.root).model_validate(root_values)
        capture_request = fixture.capture.model_copy(update={"root": weak_root})
        preflight_request = fixture.pointer_preflight.model_copy(
            update={
                "target": fixture.pointer_preflight.target.model_copy(
                    update={"root": weak_root}
                )
            }
        )

        with self.subTest(operation="capture"):
            with self.assertRaises(WindowsVisualUnavailable):
                adapter.capture(capture_request)
        with self.subTest(operation="preflight"):
            with self.assertRaises(WindowsVisualUnavailable):
                adapter.preflight_visual(preflight_request)

    def test_partially_offscreen_window_capture_is_valid_visible_intersection(self):
        api = FakeWindowsApi()
        api.root_bounds_override = NativeRect(
            x=-250,
            y=10,
            width=100,
            height=80,
        )
        adapter = WindowsVisualAdapter(
            native=WindowsVisualNative(api=api),
            scheduler=FakeScheduler(),
            input_executor=FakeInputExecutor(
                api,
                VisualConformanceScenario.HAPPY_PATH,
            ),
        )
        fixture = windows_fixture()
        root = fixture.capture.root.model_copy(
            update={
                "descriptor": fixture.capture.root.descriptor.model_copy(
                    update={
                        "bounds": Rect(x=-250, y=10, width=100, height=80)
                    }
                )
            }
        )
        request = fixture.capture.model_copy(update={"root": root})

        result = adapter.capture(request)
        self.assertEqual(result.root_bounds, Rect(x=-250, y=10, width=100, height=80))

        self.assertEqual(
            result.geometry.capture_bounds_desktop_px.model_dump(),
            {"x": -200, "y": 10, "width": 50, "height": 80},
        )
        capabilities = adapter.capabilities()
        validate_capture_result(
            result,
            request=request,
            expected_backend=capabilities.capture_backend,
            expected_rounding=capabilities.rounding_rule,
            config=RuntimeConfig(),
        )

    def test_native_window_enumeration_stops_at_contract_root_limit(self):
        class EnumeratingUser32:
            def __init__(self) -> None:
                self.callback_count = 0

            def EnumWindows(self, callback, data):
                for handle in range(1, MAX_ROOTS + 2):
                    self.callback_count += 1
                    if not callback(handle, data):
                        return False
                return True

        user32 = EnumeratingUser32()
        api = object.__new__(CtypesWindowsApi)
        api._user32 = user32
        root = FakeWindowsApi().root()
        api.window_snapshot = lambda _handle: root

        roots = api.enumerate_windows()

        self.assertEqual(len(roots), MAX_ROOTS)
        self.assertEqual(user32.callback_count, MAX_ROOTS)

    def test_adapter_enumeration_filters_pid_and_transients(self):
        api = FakeWindowsApi()
        adapter = WindowsVisualAdapter(
            native=WindowsVisualNative(api=api),
            scheduler=FakeScheduler(),
            input_executor=FakeInputExecutor(api, VisualConformanceScenario.HAPPY_PATH),
        )
        context = windows_context(build_adapter_context())
        result = adapter.enumerate_roots(
            AdapterEnumerateRootsRequest(
                context=context,
                include_transient=True,
                pid=1000 + OTHER_HANDLE,
            )
        )
        self.assertEqual(len(result.roots), 1)
        self.assertEqual(result.roots[0].kind, RootKind.DIALOG)
        self.assertTrue(result.roots[0].transient)

    def test_reused_window_handle_fails_capture_and_preflight_as_stale(self):
        api = FakeWindowsApi()
        adapter = WindowsVisualAdapter(
            native=WindowsVisualNative(api=api),
            scheduler=FakeScheduler(),
            input_executor=FakeInputExecutor(
                api,
                VisualConformanceScenario.HAPPY_PATH,
            ),
        )
        fixture = windows_fixture()
        api.process_generation_offset = 1

        with self.assertRaises(WindowsVisualUnavailable) as raised:
            adapter.capture(fixture.capture)
        self.assertEqual(raised.exception.reason, "root_replaced")
        result = adapter.preflight_visual(fixture.pointer_preflight)
        self.assertFalse(result.facts.root_exists)

    def test_focus_preflight_distinguishes_malformed_from_missing_identity(self):
        api = FakeWindowsApi()
        adapter = WindowsVisualAdapter(
            native=WindowsVisualNative(api=api),
            scheduler=FakeScheduler(),
            input_executor=FakeInputExecutor(
                api,
                VisualConformanceScenario.HAPPY_PATH,
            ),
        )
        fixture = windows_fixture()
        target = fixture.focus_preflight.target

        def request(surface_identity: str):
            root = target.root.model_copy(
                update={"native_surface_identity": surface_identity}
            )
            return fixture.focus_preflight.model_copy(
                update={"target": target.model_copy(update={"root": root})}
            )

        with self.assertRaises(WindowsVisualUnsupported) as raised:
            adapter.preflight_visual(request("malformed"))

        self.assertEqual(raised.exception.capability, "preflight_visual:root_identity")
        result = adapter.preflight_visual(request("win32:hwnd:300"))

        self.assertFalse(result.facts.root_exists)

    def test_visual_module_has_no_uia_or_message_input_fallback(self):
        source = (
            Path(__file__).resolve().parents[1]
            / "platforms"
            / "windows"
            / "visual.py"
        ).read_text(encoding="utf-8")
        for forbidden in ("PostMessage", "SendMessage", "IUIAutomation", "win32com"):
            with self.subTest(forbidden=forbidden):
                self.assertNotIn(forbidden, source)


class FakeUser32:
    def __init__(self) -> None:
        self.cursor = [-100, -50]
        self.metrics = {
            input_controller._SM_XVIRTUALSCREEN: -100,
            input_controller._SM_YVIRTUALSCREEN: -50,
            input_controller._SM_CXVIRTUALSCREEN: 400,
            input_controller._SM_CYVIRTUALSCREEN: 300,
        }

    def GetSystemMetrics(self, index):
        return self.metrics[index]

    @staticmethod
    def MapVirtualKeyW(virtual_key, _mode):
        return virtual_key

    def GetCursorPos(self, pointer):
        pointer._obj.x = self.cursor[0]
        pointer._obj.y = self.cursor[1]
        return 1


class RecordingSendInput:
    def __init__(
        self,
        api: FakeUser32,
        accepted_limit: int | None = None,
        failures_remaining: int = 0,
    ) -> None:
        self.api = api
        self.accepted_limit = accepted_limit
        self.failures_remaining = failures_remaining
        self.batches: list[list[tuple[int, int, int, int]]] = []
        self.mouse_data_batches: list[list[int]] = []

    def __call__(self, count, records, _size):
        if self.failures_remaining:
            self.failures_remaining -= 1
            raise OSError("synthetic SendInput failure")
        batch = []
        mouse_data = []
        for index in range(count):
            record = records[index] if hasattr(records, "__getitem__") else records._obj
            if record.type == input_controller._INPUT_MOUSE:
                batch.append(
                    (record.type, record.mi.dx, record.mi.dy, record.mi.dwFlags)
                )
                mouse_data.append(record.mi.mouseData)
            else:
                batch.append(
                    (record.type, record.ki.wScan, 0, record.ki.dwFlags)
                )
                mouse_data.append(0)
        accepted = (
            count
            if self.accepted_limit is None
            else min(count, self.accepted_limit)
        )
        for index in range(accepted):
            record = (
                records[index]
                if hasattr(records, "__getitem__")
                else records._obj
            )
            if (
                record.type == input_controller._INPUT_MOUSE
                and record.mi.dwFlags & input_controller._MOUSEEVENTF_MOVE
            ):
                width = self.api.metrics[input_controller._SM_CXVIRTUALSCREEN]
                height = self.api.metrics[input_controller._SM_CYVIRTUALSCREEN]
                left = self.api.metrics[input_controller._SM_XVIRTUALSCREEN]
                top = self.api.metrics[input_controller._SM_YVIRTUALSCREEN]
                self.api.cursor[0] = left + round(record.mi.dx * (width - 1) / 65_535)
                self.api.cursor[1] = top + round(record.mi.dy * (height - 1) / 65_535)
        self.batches.append(batch)
        self.mouse_data_batches.append(mouse_data)
        return accepted


class WindowsSendInputExecutorTests(unittest.TestCase):
    def session(self):
        authority = PhysicalInputAuthority()
        return authority, authority.acquire(
            PhysicalInputAcquire(
                contract_version=1,
                lease_id="lease_windows_batch",
                desktop_resource_key="desktop:windows-test",
                owner_id="owner_windows_batch",
                absolute_deadline_monotonic_ns=deadline(),
            )
        )

    @staticmethod
    def backend(
        accepted_limit: int | None = None,
        failures_remaining: int = 0,
    ):
        api = FakeUser32()
        sender = RecordingSendInput(
            api,
            accepted_limit=accepted_limit,
            failures_remaining=failures_remaining,
        )
        backend = input_controller._WindowsSendInputBackend(
            user32=api,
            send_input=sender,
        )
        return backend, sender

    def test_click_uses_one_ordered_batch_and_real_cursor_readback(self):
        backend, sender = self.backend()
        executor = input_controller.WindowsSendInputExecutor(backend=backend)
        _authority, session = self.session()
        request = pointer_request(
            PointerOperation.CLICK,
            end_desktop_px=windows_fixture().pointer.end_desktop_px,
            button=MouseButton.LEFT,
            click_count=1,
            interval_ms=0,
        )
        trace = input_controller.InputExecutionTrace()
        executor.dispatch_pointer(session, request, trace)
        cleanup = session.release()

        self.assertEqual([len(batch) for batch in sender.batches], [3])
        self.assertEqual(
            [event.kind for event in trace.emitted_events],
            ["pointer_move", "button_down", "button_up"],
        )
        self.assertTrue(trace.provider_accepted)
        self.assertTrue(trace.system_pointer_moved)
        self.assertEqual(trace.final_cursor_position, (10, 20))
        self.assertEqual(cleanup.status, CleanupStatus.NOT_NEEDED)

    def test_missing_initial_cursor_readback_keeps_movement_unknown(self):
        backend, _sender = self.backend()
        reads = 0

        def pointer_position():
            nonlocal reads
            reads += 1
            if reads == 1:
                raise RuntimeError("initial cursor unavailable")
            return (10, 20)

        backend.pointer_position = pointer_position
        executor = input_controller.WindowsSendInputExecutor(backend=backend)
        _authority, session = self.session()
        request = pointer_request(
            PointerOperation.CLICK,
            end_desktop_px=windows_fixture().pointer.end_desktop_px,
            button=MouseButton.LEFT,
            click_count=1,
            interval_ms=0,
        )
        trace = input_controller.InputExecutionTrace()

        executor.dispatch_pointer(session, request, trace)

        self.assertIsNone(trace.final_cursor_position)
        self.assertIsNone(trace.system_pointer_moved)
        self.assertEqual(reads, 2)
        session.release()

    def test_partial_drag_keeps_button_owned_until_same_backend_cleanup(self):
        backend, sender = self.backend(accepted_limit=2)
        executor = input_controller.WindowsSendInputExecutor(backend=backend)
        authority, session = self.session()
        point = windows_fixture().pointer.end_desktop_px
        request = pointer_request(
            PointerOperation.DRAG,
            start_desktop_px=point,
            end_desktop_px=point.model_copy(update={"x": 30, "y": 40}),
            button=MouseButton.LEFT,
            duration_ms=0,
            steps=1,
        )
        trace = input_controller.InputExecutionTrace()
        with self.assertRaises(input_controller._InputSubmissionError):
            executor.dispatch_pointer(session, request, trace)
        self.assertEqual(authority.status()["held_button_count"], 1)
        self.assertTrue(trace.call_returned)
        self.assertFalse(trace.provider_accepted)
        self.assertEqual(
            [event.submitted for event in trace.emitted_events],
            [True, True, False, False],
        )

        cleanup = session.release()
        self.assertEqual(cleanup.status, CleanupStatus.COMPLETED)
        self.assertEqual(authority.status()["held_button_count"], 0)
        self.assertEqual(len(sender.batches[-1]), 1)

    def test_unicode_text_and_bounded_large_event_evidence(self):
        backend, sender = self.backend()
        executor = input_controller.WindowsSendInputExecutor(backend=backend)
        _authority, session = self.session()
        request = keyboard_request(
            KeyboardOperation.TYPE_TEXT,
            text="A😀",
            interval_ms=0,
        )
        trace = input_controller.InputExecutionTrace()
        executor.dispatch_keyboard(session, request, trace)
        self.assertEqual([len(batch) for batch in sender.batches], [6])
        self.assertEqual(trace.emitted_event_count, 6)
        self.assertEqual(len(trace.emitted_events), 6)
        self.assertFalse(trace.emitted_events_truncated)
        self.assertNotIn("A😀", repr(trace.emitted_events))
        session.release()

        backend, sender = self.backend()
        executor = input_controller.WindowsSendInputExecutor(backend=backend)
        _authority, session = self.session()
        oversized = keyboard_request(
            KeyboardOperation.TYPE_TEXT,
            text="a" * 5001,
            interval_ms=0,
        )
        trace = input_controller.InputExecutionTrace()
        executor.dispatch_keyboard(session, oversized, trace)
        self.assertEqual([len(batch) for batch in sender.batches], [10_002])
        self.assertEqual(trace.emitted_event_count, 10_002)
        self.assertEqual(len(trace.emitted_events), 10_000)
        self.assertTrue(trace.emitted_events_truncated)
        self.assertEqual(trace.emitted_events[0].ordinal, 0)
        self.assertEqual(trace.emitted_events[-2].ordinal, 9_998)
        self.assertEqual(trace.emitted_events[-1].ordinal, 10_001)
        session.release()

    def test_type_text_maps_control_characters_to_named_keys(self):
        backend, sender = self.backend()
        executor = input_controller.WindowsSendInputExecutor(backend=backend)
        _authority, session = self.session()
        request = keyboard_request(
            KeyboardOperation.TYPE_TEXT,
            text="\b\t\n\r\x1b",
            interval_ms=0,
        )
        trace = input_controller.InputExecutionTrace()

        executor.dispatch_keyboard(session, request, trace)
        cleanup = session.release()

        self.assertEqual([len(batch) for batch in sender.batches], [10])
        self.assertEqual(
            [record[1] for record in sender.batches[0]],
            [0x08, 0x08, 0x09, 0x09, 0x0D, 0x0D, 0x0D, 0x0D, 0x1B, 0x1B],
        )
        self.assertEqual(
            [event.kind for event in trace.emitted_events],
            ["key_down", "key_up"] * 5,
        )
        self.assertEqual(cleanup.status, CleanupStatus.NOT_NEEDED)

    def test_scroll_preserves_vertical_and_horizontal_wheel_detents(self):
        backend, sender = self.backend()
        executor = input_controller.WindowsSendInputExecutor(backend=backend)
        _authority, session = self.session()
        request = pointer_request(
            PointerOperation.SCROLL,
            end_desktop_px=windows_fixture().pointer.end_desktop_px,
            scroll_delta_y=-2,
            scroll_delta_x=3,
        )
        trace = input_controller.InputExecutionTrace()
        executor.dispatch_pointer(session, request, trace)
        session.release()

        self.assertEqual([len(batch) for batch in sender.batches], [3])
        self.assertEqual(
            [event.kind for event in trace.emitted_events],
            ["pointer_move", "vertical_scroll", "horizontal_scroll"],
        )
        self.assertEqual(
            [record[3] for record in sender.batches[0][1:]],
            [
                input_controller._MOUSEEVENTF_WHEEL,
                input_controller._MOUSEEVENTF_HWHEEL,
            ],
        )
        self.assertEqual(
            sender.mouse_data_batches[0][1:],
            [
                (-2 * input_controller._WHEEL_DELTA) & 0xFFFFFFFF,
                3 * input_controller._WHEEL_DELTA,
            ],
        )

    def test_hotkey_is_one_batch_with_reverse_key_up_order(self):
        backend, sender = self.backend()
        executor = input_controller.WindowsSendInputExecutor(backend=backend)
        _authority, session = self.session()
        request = keyboard_request(
            KeyboardOperation.HOTKEY,
            keys=["ctrl", "a"],
        )
        trace = input_controller.InputExecutionTrace()
        executor.dispatch_keyboard(session, request, trace)
        cleanup = session.release()

        self.assertEqual([len(batch) for batch in sender.batches], [4])
        self.assertEqual(
            [event.kind for event in trace.emitted_events],
            ["key_down", "key_down", "key_up", "key_up"],
        )
        scans = [record[1] for record in sender.batches[0]]
        self.assertEqual(scans, [0xA2, 0x41, 0x41, 0xA2])
        self.assertEqual(cleanup.status, CleanupStatus.NOT_NEEDED)

    def test_duplicate_hotkey_aliases_refuse_before_sendinput(self):
        backend, sender = self.backend()
        executor = input_controller.WindowsSendInputExecutor(backend=backend)
        authority, session = self.session()
        request = keyboard_request(
            KeyboardOperation.HOTKEY,
            keys=["ctrl", "control"],
        )

        with self.assertRaisesRegex(RuntimeError, "duplicate"):
            executor.dispatch_keyboard(
                session,
                request,
                input_controller.InputExecutionTrace(),
            )

        self.assertEqual(sender.batches, [])
        self.assertEqual(authority.status()["held_key_count"], 0)

    def test_partial_hotkey_cleans_nonmodifier_then_modifier(self):
        backend, sender = self.backend(accepted_limit=2)
        executor = input_controller.WindowsSendInputExecutor(backend=backend)
        authority, session = self.session()
        request = keyboard_request(
            KeyboardOperation.HOTKEY,
            keys=["control", "a"],
        )
        trace = input_controller.InputExecutionTrace()
        with self.assertRaises(input_controller._InputSubmissionError):
            executor.dispatch_keyboard(session, request, trace)

        self.assertEqual(authority.status()["held_key_count"], 2)
        self.assertEqual(
            [event.submitted for event in trace.emitted_events],
            [True, True, False, False],
        )
        cleanup = session.release()
        self.assertEqual(cleanup.status, CleanupStatus.COMPLETED)
        self.assertEqual(cleanup.released_keys, ["a", "ctrl"])
        self.assertEqual(authority.status()["held_key_count"], 0)
        self.assertEqual(
            [batch[0][1] for batch in sender.batches[-2:]],
            [0x41, 0xA2],
        )

    def test_unknown_batch_keeps_ownership_until_cleanup_retries_same_backend(self):
        backend, sender = self.backend(failures_remaining=1)
        executor = input_controller.WindowsSendInputExecutor(backend=backend)
        authority, session = self.session()
        request = pointer_request(
            PointerOperation.MOUSE_DOWN,
            end_desktop_px=windows_fixture().pointer.end_desktop_px,
            button=MouseButton.LEFT,
        )
        trace = input_controller.InputExecutionTrace()
        with self.assertRaises(OSError):
            executor.dispatch_pointer(session, request, trace)

        self.assertTrue(trace.call_started)
        self.assertFalse(trace.call_returned)
        self.assertIsNone(trace.provider_accepted)
        self.assertEqual(trace.emitted_event_count, 2)
        self.assertEqual(
            [event.submitted for event in trace.emitted_events],
            [None, None],
        )
        self.assertFalse(trace.emitted_events_truncated)
        self.assertEqual(authority.status()["held_button_count"], 1)
        cleanup = session.release()
        self.assertEqual(cleanup.status, CleanupStatus.COMPLETED)
        self.assertEqual(authority.status()["held_button_count"], 0)
        self.assertEqual(len(sender.batches), 1)

    def test_adapter_release_validates_inventory_and_runs_owner_cleanup(self):
        backend, sender = self.backend()
        executor = input_controller.WindowsSendInputExecutor(backend=backend)
        authority, session = self.session()

        class BoundScheduler:
            @staticmethod
            def physical_session(_token_id: str, _lease_id: str):
                return session

        api = FakeWindowsApi()
        adapter = WindowsVisualAdapter(
            native=WindowsVisualNative(api=api),
            scheduler=BoundScheduler(),
            input_executor=executor,
        )
        context = windows_fixture().pointer.context.model_copy(
            update={
                "lease_id": "lease_windows_batch",
                "physical_input_token_id": session.token.token_id,
            }
        )
        down = AdapterPointerRequest(
            context=context,
            operation=PointerOperation.MOUSE_DOWN,
            end_desktop_px=windows_fixture().pointer.end_desktop_px,
            button=MouseButton.LEFT,
            preconditions=list(windows_fixture().pointer.preconditions),
        )
        dispatch = adapter.dispatch_pointer(down)
        self.assertTrue(dispatch.provider_accepted)
        self.assertEqual(authority.status()["held_button_count"], 1)

        api.session = WindowsSessionSnapshot(
            7,
            "Winlogon",
            False,
            "interactive_desktop_unavailable",
        )
        methods = set(adapter.capabilities().methods)
        self.assertNotIn(AdapterMethod.DISPATCH_VISUAL_POINTER, methods)
        self.assertIn(AdapterMethod.RELEASE_HELD_INPUT, methods)

        released = adapter.release_held_input(
            AdapterReleaseInputRequest(
                context=context,
                buttons=[MouseButton.LEFT],
                non_modifier_keys=[],
                modifier_keys_reverse_order=[],
            )
        )
        self.assertEqual(released.cleanup.status, CleanupStatus.COMPLETED)
        self.assertEqual(released.cleanup.released_buttons, [MouseButton.LEFT])
        self.assertEqual(authority.status()["held_button_count"], 0)
        self.assertEqual(len(sender.batches[-1]), 1)


class WindowsReadinessTests(unittest.TestCase):
    def test_complete_visual_adapter_satisfies_input_backend_readiness(self):
        api = FakeWindowsApi()
        adapter = WindowsVisualAdapter(
            native=WindowsVisualNative(api=api),
            scheduler=FakeScheduler(),
            input_executor=FakeInputExecutor(
                api,
                VisualConformanceScenario.HAPPY_PATH,
            ),
        )

        class Registry:
            @staticmethod
            def readiness():
                return HealthComponent(
                    name="root_registry",
                    status=ComponentStatus.READY,
                    checked_at="2026-08-18T00:00:00.000Z",
                )

        authority = SimpleNamespace(
            status=lambda: {"ready": True, "cleanup_unknown": False}
        )

        def legacy_input_backend():
            raise AssertionError(
                "complete adapter must not probe the legacy fallback"
            )

        result = Phase1HealthService(
            clock=ManualClock(),
            service_instance_id="svc_windows_health_test",
            root_registry=Registry(),
            visual_adapter=adapter,
            physical_authority=authority,
            desktop_resource_key=lambda: "desktop:windows:7:Default",
            input_backend_status=legacy_input_backend,
        ).ready()

        components = {component.name: component for component in result.components}
        self.assertTrue(result.ready)
        self.assertEqual(
            components["input_backend"].status,
            ComponentStatus.READY,
        )
        self.assertEqual(
            components["visual_adapter"].status,
            ComponentStatus.READY,
        )


class FakeNativeFunction:
    def __init__(self, result) -> None:
        self.result = result
        self.calls: list[tuple[object, ...]] = []

    def __call__(self, *args):
        self.calls.append(args)
        return self.result


class FakeDpiUser32:
    def __init__(self) -> None:
        self.SetProcessDpiAwarenessContext = FakeNativeFunction(1)
        self.GetThreadDpiAwarenessContext = FakeNativeFunction(-4)
        self.AreDpiAwarenessContextsEqual = FakeNativeFunction(1)


class WindowsStartupTests(unittest.TestCase):
    def test_startup_requests_and_confirms_per_monitor_v2(self):
        user32 = FakeDpiUser32()
        with (
            patch.object(runtime.platform, "system", return_value="Windows"),
            patch.object(
                runtime.ctypes,
                "WinDLL",
                return_value=user32,
                create=True,
            ),
        ):
            result = runtime.configure_windows_dpi_awareness()

        self.assertTrue(result)
        self.assertEqual(len(user32.SetProcessDpiAwarenessContext.calls), 1)
        requested = user32.SetProcessDpiAwarenessContext.calls[0][0]
        self.assertEqual(requested.value, runtime.ctypes.c_void_p(-4).value)

    def test_launchers_configure_dpi_before_other_gui_startup(self):
        root = Path(__file__).resolve().parents[1]
        for filename in ("launcher.py", "run_server.py"):
            with self.subTest(filename=filename):
                source = (root / filename).read_text(encoding="utf-8")
                main = source[source.index("def main()") :]
                self.assertLess(
                    main.index("configure_windows_dpi_awareness()"),
                    main.index("hide_console_window()"),
                )


class WindowsQualificationTests(unittest.TestCase):
    def test_native_probe_is_read_only_and_redacts_root_identity(self):
        api = FakeWindowsApi()
        native = WindowsVisualNative(api=api)

        class AvailableInput:
            @staticmethod
            def available() -> bool:
                return True

        exit_code, report = qualify_windows_visual_adapter.run_qualification(
            platform_name="Windows",
            dpi_configurer=lambda: True,
            native_factory=lambda: native,
            input_executor_factory=AvailableInput,
        )

        self.assertEqual(exit_code, qualify_windows_visual_adapter.EXIT_PASSED)
        self.assertEqual(report["status"], "passed")
        self.assertFalse(report["mutating_input_exercised"])
        self.assertEqual(report["geometry"]["display_count"], 2)
        self.assertEqual(len(report["captures"]), 2)
        self.assertEqual(report["roots"]["by_kind"]["window"], 1)
        serialized = json.dumps(report, sort_keys=True)
        for sensitive in (
            "Synthetic window",
            "synthetic.exe",
            "win32:hwnd",
            "win32-window:",
        ):
            with self.subTest(sensitive=sensitive):
                self.assertNotIn(sensitive, serialized)

    def test_native_probe_reports_non_windows_without_loading_backends(self):
        factory_called = False

        def forbidden_factory():
            nonlocal factory_called
            factory_called = True
            raise AssertionError("backend factory must not run")

        exit_code, report = qualify_windows_visual_adapter.run_qualification(
            platform_name="Linux",
            native_factory=forbidden_factory,
            input_executor_factory=forbidden_factory,
        )

        self.assertEqual(
            exit_code,
            qualify_windows_visual_adapter.EXIT_UNAVAILABLE,
        )
        self.assertEqual(report["status"], "unavailable")
        self.assertEqual(report["failure_category"], "windows_platform_required")
        self.assertFalse(factory_called)

    def test_native_probe_redacts_exception_messages(self):
        class FailingNative:
            @staticmethod
            def capabilities():
                raise RuntimeError(r"C:\\Users\\private\\secret.txt")

            @staticmethod
            def close() -> None:
                return None

        exit_code, report = qualify_windows_visual_adapter.run_qualification(
            platform_name="Windows",
            dpi_configurer=lambda: True,
            native_factory=FailingNative,
            input_executor_factory=lambda: None,
        )

        self.assertEqual(exit_code, qualify_windows_visual_adapter.EXIT_FAILED)
        self.assertEqual(report["failure_category"], "RuntimeError")
        self.assertNotIn("private", json.dumps(report))


if __name__ == "__main__":
    unittest.main()
