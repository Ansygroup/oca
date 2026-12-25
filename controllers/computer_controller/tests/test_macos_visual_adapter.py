import io
import time
import unittest
from dataclasses import replace
from types import SimpleNamespace
from unittest import mock
from unittest.mock import patch

from PIL import Image

from computer_controller.contracts.adapters import (
    AdapterCaptureRequest,
    AdapterMethod,
    AdapterEnumerateRootsRequest,
    AdapterKeyboardRequest,
    AdapterPointerRequest,
    AdapterReleaseInputRequest,
    KeyboardOperation,
    PointerOperation,
    VisualPreflightCheck,
)
from computer_controller.contracts.adapters import AdapterPlatform
from computer_controller.contracts.base import UNSET, UnsetType
from computer_controller.contracts.outcomes import CleanupResult, CleanupStatus
from computer_controller.contracts.scalars import IntPoint, MouseButton, RootKind
from computer_controller.contracts.scheduler import PhysicalInputAcquire
from computer_controller.core.physical_input import (
    CancellationState,
    PhysicalInputAuthority,
    PhysicalInputCancelled,
    PhysicalInputDeadlineExceeded,
)
from computer_controller.platforms.macos.native import (
    MAX_CAPTURE_PIXELS,
    MacCursorSnapshot,
    MacCapture,
    MacDisplay,
    MacPermissionSnapshot,
    MacRect,
    MacScreenGeometry,
    MacShareableSnapshot,
    MacVisualNative,
    MacVisualUnavailable,
    MacNativeCapabilities,
    MacPointFact,
    MacWindowPreflight,
    MacWindow,
    PyObjCMacNativeApi,
    _int_rect,
)
from computer_controller.platforms.macos.visual import (
    MACOS_CAPTURE_BACKEND,
    MACOS_INPUT_BACKEND,
    MACOS_PROVIDER,
    MacVisualAdapter,
)
from computer_controller.services import input_controller
from computer_controller.scripts import qualify_macos_visual_adapter
from computer_controller.contracts.testing.visual_conformance import (
    VisualAdapterConformanceFixture,
    VisualAdapterConformanceMixin,
    VisualConformanceScenario,
    build_visual_adapter_conformance_fixture,
)


def deadline():
    return time.monotonic_ns() + 5_000_000_000


def png(color=(255, 255, 255, 255), size=(8, 8)):
    output = io.BytesIO()
    Image.new("RGBA", size, color).save(output, "PNG")
    return output.getvalue()


class NativeDisplay:
    def __init__(self, display_id):
        self._id = display_id

    def displayID(self):
        return self._id


class NativeWindow:
    def __init__(self, window_id):
        self._id = window_id

    def windowID(self):
        return self._id


class Content:
    def __init__(self, display_ids=(1,), window_ids=()):
        self._displays = tuple(NativeDisplay(value) for value in display_ids)
        self._windows = tuple(NativeWindow(value) for value in window_ids)

    def displays(self):
        return self._displays

    def windows(self):
        return self._windows


class FakeMacApi:
    def __init__(self):
        self.fingerprint = "session-a"
        self.permission = MacPermissionSnapshot(True, True, True, False)
        self.geometry_value = MacScreenGeometry(
            MacRect(0, 0, 100, 50),
            (MacDisplay(1, MacRect(0, 0, 100, 50), 2.0, True),),
        )
        self.content = Content()
        self.windows_value = ()
        self.focus = None
        self.late = False
        self.capture_calls = []
        self.shareable_calls = 0
        self.released_tokens = []
        self.windows_error = None
        self.cursor_value = MacCursorSnapshot(10, 10, False, png(), 1, 1)

    def session_fingerprint(self, deadline_ns):
        return self.fingerprint

    def permissions(self, deadline_ns):
        return self.permission

    def screen_geometry(self, deadline_ns):
        return self.geometry_value

    def shareable_content(self, deadline_ns):
        self.shareable_calls += 1
        if self.late:
            raise MacVisualUnavailable("screen_capture_live_probe_failed")
        return MacShareableSnapshot(
            "snapshot",
            tuple(item.displayID() for item in self.content.displays()),
            tuple(item.windowID() for item in self.content.windows()),
        )

    def release_shareable(self, token):
        self.released_tokens.append(token)

    def display_filter(self, native_display):
        return ("display", native_display.displayID())

    def window_filter(self, native_window):
        return ("window", native_window.windowID())

    def capture_image(self, content_filter, width, height, deadline_ns):
        self.capture_calls.append((content_filter, width, height))
        color = (255, 0, 0, 255) if content_filter[-1] == 1 else (0, 255, 0, 255)
        return Image.new("RGBA", (width, height), color)

    def capture_display(self, token, display_id, width, height, deadline_ns):
        return self.image_png(
            self.capture_image(("display", display_id), width, height, deadline_ns)
        )

    def capture_window(self, token, window_id, width, height, deadline_ns):
        return self.image_png(
            self.capture_image(("window", window_id), width, height, deadline_ns)
        )

    def image_png(self, image):
        output = io.BytesIO()
        image.save(output, "PNG")
        return output.getvalue()

    def windows(self, deadline_ns, on_screen_only=True):
        if self.windows_error is not None:
            raise self.windows_error
        return self.windows_value

    def cursor(self, deadline_ns):
        return self.cursor_value

    def focused_window(self, deadline_ns):
        return self.focus


class FakeInput:
    def available(self):
        return True


class ConformanceSession:
    def held_input_inventory(self):
        from computer_controller.core.physical_input import HeldInputInventory
        return HeldInputInventory((), (), ())

    def release(self, deadline=None):
        return CleanupResult(status=CleanupStatus.NOT_NEEDED, released_buttons=[], released_keys=[], attempted=False)


class ConformanceScheduler:
    def __init__(self):
        self.session = ConformanceSession()

    def physical_session(self, token_id, lease_id):
        return self.session


class ConformanceInput(FakeInput):
    def __init__(self, scenario):
        self.scenario = scenario

    def dispatch_pointer(self, session, request, trace):
        if self.scenario == VisualConformanceScenario.FAULT_BEFORE_NATIVE_START:
            raise RuntimeError("synthetic fault")
        trace.backend_name = MACOS_INPUT_BACKEND
        trace.call_started = True
        if self.scenario == VisualConformanceScenario.FAULT_AFTER_NATIVE_START:
            raise RuntimeError("synthetic fault")
        trace.record_attempt("pointer_move", True)
        trace.system_pointer_moved = True
        trace.final_cursor_position = (request.end_desktop_px.x, request.end_desktop_px.y)
        if self.scenario == VisualConformanceScenario.FAULT_AFTER_FIRST_EVENT:
            raise RuntimeError("synthetic fault")
        trace.call_returned = True
        trace.provider_accepted = True

    def dispatch_keyboard(self, session, request, trace):
        trace.backend_name = MACOS_INPUT_BACKEND
        trace.call_started = True
        trace.call_returned = True
        trace.provider_accepted = True
        trace.record_attempt("text_down", True)
        trace.record_attempt("text_up", True)

    def release(self, session, deadline):
        return session.release(deadline)


class ConformanceNative:
    provider_generation = 1

    def __init__(self, scenario):
        self.scenario = scenario
        self.mutations = []
        self.bounds = MacRect(-20, 10, 100, 80)

    def capabilities(self, deadline_ns=None):
        preflight = self.scenario != VisualConformanceScenario.MISSING_PREFLIGHT_CHECK
        return MacNativeCapabilities(
            True, True, True, True, True, True, True, preflight, preflight,
            True, True, False, None, 1,
        )

    def close(self):
        pass

    def capture(self, **kwargs):
        return MacCapture(
            png(size=(100, 80)), "image/png", 100, 80, self.bounds, 1, None,
            10, 20, False, False, False, True,
            "2026-01-01T00:00:00.000Z",
        )

    def geometry(self, deadline_ns):
        return MacScreenGeometry(self.bounds, (MacDisplay(1, self.bounds, 1, True),))

    def cursor_position(self, deadline_ns):
        return MacCursorSnapshot(10, 20, False, png(), 1, 1)

    def roots(self, deadline_ns, pid=None):
        return ()

    def preflight_window(self, root, points, deadline_ns):
        bounds = self.bounds
        if self.scenario == VisualConformanceScenario.GEOMETRY_CHANGED:
            bounds = MacRect(-10, 10, 100, 80)
        occluded = self.scenario == VisualConformanceScenario.OCCLUDED
        return MacWindowPreflight(
            True, True, False, bounds,
            tuple(MacPointFact(x, y, True, "macos:window:101:pid:1001:start:1" if not occluded else "other", occluded, "window" if occluded else None) for x, y in points),
        )

    def focus_window_exists(self, root, deadline_ns):
        return True

    def focus_identity(self, root, deadline_ns):
        if self.scenario == VisualConformanceScenario.FOCUS_MISMATCH:
            return None
        return root.provider_identity


def conformance_fixture():
    fixture = build_visual_adapter_conformance_fixture()
    context = fixture.capture.context.model_copy(update={"platform": AdapterPlatform.MACOS, "provider": MACOS_PROVIDER})
    input_context = fixture.pointer.context.model_copy(update={"platform": AdapterPlatform.MACOS, "provider": MACOS_PROVIDER})
    root = fixture.capture.root.model_copy(update={
        "provider_identity": "macos:window:101:pid:1001:start:1",
        "native_surface_identity": "macos:window:101",
        "process_generation": 1,
        "descriptor": fixture.capture.root.descriptor.model_copy(update={"provider": MACOS_PROVIDER, "pid": 1001}),
    })
    return VisualAdapterConformanceFixture(
        capture=fixture.capture.model_copy(update={"context": context, "root": root}),
        pointer_preflight=fixture.pointer_preflight.model_copy(update={"context": input_context, "target": fixture.pointer_preflight.target.model_copy(update={"root": root})}),
        focus_preflight=fixture.focus_preflight.model_copy(update={"context": input_context, "target": fixture.focus_preflight.target.model_copy(update={"root": root})}),
        pointer=fixture.pointer.model_copy(update={"context": input_context}),
        keyboard=fixture.keyboard.model_copy(update={"context": input_context}),
    )


class MacVisualAdapterConformanceTests(VisualAdapterConformanceMixin, unittest.TestCase):
    def make_visual_adapter(self, scenario=VisualConformanceScenario.HAPPY_PATH):
        native = ConformanceNative(scenario)
        self.last_native = native
        return MacVisualAdapter(native=native, scheduler=ConformanceScheduler(), input_executor=ConformanceInput(scenario))

    def visual_native_mutations(self, adapter):
        return tuple(self.last_native.mutations)

    def visual_fixture(self):
        return conformance_fixture()


class MacNativeTests(unittest.TestCase):
    def test_qualification_reports_unavailable_when_geometry_is_not_ready(self):
        facts = SimpleNamespace(
            session_ready=True,
            screen_recording_preflight=True,
            accessibility_authorized=True,
            event_post_authorized=True,
            input_monitoring_authorized=False,
            geometry_ready=False,
            cursor_ready=True,
            screen_recording_live=True,
            capture_ready=True,
            roots_ready=True,
            pointer_preflight_ready=True,
            focus_preflight_ready=True,
            provider_generation=1,
            reason="screen_geometry_unavailable",
        )

        class Native:
            def capabilities(self, deadline_ns):
                return facts

            def geometry(self, deadline_ns):
                raise AssertionError("geometry must not be queried")

            def close(self):
                pass

        with patch.object(
            qualify_macos_visual_adapter, "MacVisualNative", Native
        ):
            report, code = qualify_macos_visual_adapter.default_report()
        self.assertEqual(code, 2)
        self.assertEqual(report["status"], "unavailable")
        self.assertEqual(report["reason"], "screen_geometry_unavailable")

    def test_qualification_does_not_enumerate_unready_roots(self):
        facts = SimpleNamespace(
            session_ready=True,
            screen_recording_preflight=True,
            accessibility_authorized=True,
            event_post_authorized=True,
            input_monitoring_authorized=False,
            geometry_ready=True,
            cursor_ready=True,
            screen_recording_live=True,
            capture_ready=True,
            roots_ready=False,
            pointer_preflight_ready=True,
            focus_preflight_ready=True,
            provider_generation=1,
            reason="roots_unavailable",
        )

        class Native:
            def capabilities(self, deadline_ns):
                return facts

            def geometry(self, deadline_ns):
                return MacScreenGeometry(
                    MacRect(0, 0, 8, 8),
                    (MacDisplay(1, MacRect(0, 0, 8, 8), 1, True),),
                )

            def capture(self, **kwargs):
                return SimpleNamespace(
                    image_bytes=png(size=(8, 8)),
                    cursor_composition_confirmed=True,
                )

            def roots(self, deadline_ns):
                raise AssertionError("roots must not be queried")

            def close(self):
                pass

        class Input:
            def available(self):
                return True

        with (
            patch.object(qualify_macos_visual_adapter, "MacVisualNative", Native),
            patch.object(
                qualify_macos_visual_adapter, "MacQuartzInputExecutor", Input
            ),
        ):
            report, code = qualify_macos_visual_adapter.default_report()
        self.assertEqual(code, 2)
        self.assertEqual(report["status"], "unavailable")
        self.assertEqual(report["reason"], "roots_unavailable")
        self.assertIn("capture", report)
        self.assertNotIn("roots", report)

    def test_input_qualification_cleans_resources_acquired_before_failure(self):
        events = []

        class Window:
            def orderOut_(self, sender):
                events.append("order_out")

            def close(self):
                events.append("close")

        def fail_after_window(resources):
            resources.window = Window()
            raise RuntimeError("synthetic setup failure")

        with patch.object(
            qualify_macos_visual_adapter, "_exercise_input", fail_after_window
        ):
            with self.assertRaisesRegex(RuntimeError, "synthetic setup failure"):
                qualify_macos_visual_adapter.exercise_input()
        self.assertEqual(events, ["order_out", "close"])

    def test_input_qualification_attempts_all_cleanup_steps(self):
        events = []

        class Authority:
            def status(self):
                return {"owner_present": True}

        class Session:
            def release(self, deadline_ns):
                events.append("session_release")
                raise RuntimeError("release failed")

        class CleanupSession:
            def release(self, deadline_ns):
                events.append("restore_release")

        class CleanupAuthority:
            def acquire(self, request):
                events.append("restore_acquire")
                return CleanupSession()

        class Executor:
            def dispatch_pointer(self, session, request, trace):
                events.append("restore_pointer")
                raise RuntimeError("restore failed")

        class Window:
            def orderOut_(self, sender):
                events.append("order_out")
                raise RuntimeError("order out failed")

            def close(self):
                events.append("window_close")

        class Native:
            def close(self):
                events.append("native_close")

        resources = SimpleNamespace(
            cleanup_started=False,
            authority=Authority(),
            session=Session(),
            executor=Executor(),
            original=(1, 2),
            cleanup_session=None,
            window=Window(),
            native=Native(),
        )
        with (
            patch.object(
                qualify_macos_visual_adapter,
                "PhysicalInputAuthority",
                return_value=CleanupAuthority(),
            ),
            patch.object(
                qualify_macos_visual_adapter,
                "resolve_desktop_resource_key",
                return_value="desktop:qualification-test",
            ),
        ):
            with self.assertRaisesRegex(RuntimeError, "release failed"):
                qualify_macos_visual_adapter._cleanup_exercise_input(resources)
        self.assertEqual(
            events,
            [
                "session_release",
                "restore_acquire",
                "restore_pointer",
                "restore_release",
                "order_out",
                "window_close",
                "native_close",
            ],
        )

    def test_capability_matrix_keeps_input_monitoring_informational(self):
        native = MacVisualNative(FakeMacApi())
        facts = native.capabilities(deadline())
        self.assertTrue(facts.capture_ready)
        self.assertTrue(facts.focus_preflight_ready)
        self.assertFalse(facts.input_monitoring_authorized)

    def test_live_probe_is_authoritative_over_tcc_preflight(self):
        api = FakeMacApi()
        api.late = True
        facts = MacVisualNative(api).capabilities(deadline())
        self.assertTrue(facts.screen_recording_preflight)
        self.assertFalse(facts.screen_recording_live)
        self.assertFalse(facts.capture_ready)
        self.assertEqual(facts.reason, "screen_capture_live_probe_failed")

    def test_provider_generation_changes_only_with_session(self):
        api = FakeMacApi()
        native = MacVisualNative(api)
        native.geometry(deadline())
        self.assertEqual(native.provider_generation, 1)
        native.geometry(deadline())
        self.assertEqual(native.provider_generation, 1)
        api.fingerprint = "session-b"
        native.geometry(deadline())
        self.assertEqual(native.provider_generation, 2)

    def test_retina_capture_has_physical_dimensions_and_logical_bounds(self):
        native = MacVisualNative(FakeMacApi())
        result = native.capture(deadline_ns=deadline(), media_type="image/png", display_id=1)
        self.assertEqual((result.width, result.height), (200, 100))
        self.assertEqual(result.logical_bounds, MacRect(0, 0, 100, 50))
        self.assertEqual(result.display_scale, 2)

    def test_invalid_capture_inputs_are_rejected_before_native_calls(self):
        class RejectNativeCalls:
            def __getattr__(self, name):
                raise AssertionError(f"unexpected native call: {name}")

        native = MacVisualNative(RejectNativeCalls())
        cases = (
            ({"media_type": "image/gif"}, "unsupported_media_type"),
            (
                {"media_type": "image/png", "display_id": 1, "window": object()},
                "ambiguous_capture_target",
            ),
        )
        for arguments, reason in cases:
            with self.subTest(reason=reason):
                with self.assertRaises(MacVisualUnavailable) as raised:
                    native.capture(deadline_ns=deadline(), **arguments)
                self.assertEqual(raised.exception.reason, reason)

    def test_fractional_capture_scale_uses_half_away_rounding(self):
        api = FakeMacApi()
        api.geometry_value = MacScreenGeometry(
            MacRect(0, 0, 3, 3),
            (MacDisplay(1, MacRect(0, 0, 3, 3), 1.5, True),),
        )
        result = MacVisualNative(api).capture(
            deadline_ns=deadline(), media_type="image/png", display_id=1
        )
        self.assertEqual((result.width, result.height), (5, 5))
        self.assertEqual(api.capture_calls[0][1:], (5, 5))

    def test_mixed_scale_aggregate_uses_maximum_scale_and_preserves_gap(self):
        api = FakeMacApi()
        api.geometry_value = MacScreenGeometry(
            MacRect(-50, 0, 250, 100),
            (
                MacDisplay(1, MacRect(-50, 0, 50, 50), 1, False),
                MacDisplay(2, MacRect(100, 0, 100, 100), 2, True),
            ),
        )
        api.content = Content((1, 2))
        result = MacVisualNative(api).capture(deadline_ns=deadline(), media_type="image/png")
        image = Image.open(io.BytesIO(result.image_bytes)).convert("RGBA")
        self.assertEqual(image.size, (500, 200))
        self.assertEqual(image.getpixel((200, 20)), (0, 0, 0, 255))
        self.assertEqual(api.capture_calls[0][1:], (100, 100))
        self.assertEqual(api.capture_calls[1][1:], (200, 200))

    def test_visible_real_cursor_is_composited_once(self):
        api = FakeMacApi()
        api.cursor_value = MacCursorSnapshot(10, 10, True, png((0, 0, 255, 255), (4, 4)), 1, 1, 4, 4)
        result = MacVisualNative(api).capture(deadline_ns=deadline(), media_type="image/png")
        image = Image.open(io.BytesIO(result.image_bytes)).convert("RGBA")
        self.assertEqual(image.getpixel((18, 18)), (0, 0, 255, 255))
        self.assertTrue(result.cursor_pixels_composited)
        self.assertTrue(result.cursor_composition_confirmed)

    def test_hidden_cursor_is_confirmed_without_image_change(self):
        api = FakeMacApi()
        api.cursor_value = MacCursorSnapshot(
            10, 10, False, png((0, 0, 255, 255), (4, 4)), 1, 1, 4, 4
        )
        result = MacVisualNative(api).capture(
            deadline_ns=deadline(), media_type="image/png", display_id=1
        )
        image = Image.open(io.BytesIO(result.image_bytes)).convert("RGBA")
        self.assertEqual(image.getpixel((18, 18)), (255, 0, 0, 255))
        self.assertFalse(result.cursor_intersects_capture)
        self.assertFalse(result.cursor_pixels_composited)
        self.assertTrue(result.cursor_composition_confirmed)

    def test_visible_cursor_outside_capture_is_confirmed_absent(self):
        api = FakeMacApi()
        api.cursor_value = MacCursorSnapshot(
            500, 500, True, png((0, 0, 255, 255), (4, 4)), 1, 1, 4, 4
        )
        result = MacVisualNative(api).capture(
            deadline_ns=deadline(), media_type="image/png", display_id=1
        )
        image = Image.open(io.BytesIO(result.image_bytes)).convert("RGBA")
        self.assertEqual(image.getpixel((20, 20)), (255, 0, 0, 255))
        self.assertFalse(result.cursor_intersects_capture)
        self.assertFalse(result.cursor_pixels_composited)
        self.assertTrue(result.cursor_composition_confirmed)

    def test_visible_cursor_partially_clipped_at_each_capture_edge(self):
        for position in ((0, 10), (100, 10), (10, 0), (10, 50)):
            with self.subTest(position=position):
                api = FakeMacApi()
                api.cursor_value = MacCursorSnapshot(
                    position[0], position[1], True,
                    png((0, 0, 255, 255), (4, 4)), 1, 1, 4, 4,
                )
                result = MacVisualNative(api).capture(
                    deadline_ns=deadline(), media_type="image/png",
                    display_id=1,
                )
                self.assertTrue(result.cursor_intersects_capture)
                self.assertTrue(result.cursor_pixels_composited)
                self.assertTrue(result.cursor_composition_confirmed)

    def test_visible_cursor_requires_complete_sprite_geometry(self):
        base = MacCursorSnapshot(
            10, 10, True, png((0, 0, 255, 255), (4, 4)), 1, 1, 4, 4
        )
        for field in (
            "png_bytes", "hotspot_x", "hotspot_y",
            "logical_width", "logical_height",
        ):
            with self.subTest(field=field):
                api = FakeMacApi()
                api.cursor_value = replace(base, **{field: None})
                with self.assertRaises(MacVisualUnavailable):
                    MacVisualNative(api).capture(
                        deadline_ns=deadline(), media_type="image/png",
                        display_id=1,
                    )

    def test_jpeg_is_opaque_rgb(self):
        result = MacVisualNative(FakeMacApi()).capture(deadline_ns=deadline(), media_type="image/jpeg")
        image = Image.open(io.BytesIO(result.image_bytes))
        self.assertEqual(image.format, "JPEG")
        self.assertEqual(image.mode, "RGB")

    def test_capture_pixel_ceiling_refuses_before_native_capture(self):
        api = FakeMacApi()
        api.geometry_value = MacScreenGeometry(
            MacRect(0, 0, MAX_CAPTURE_PIXELS + 1, 1),
            (MacDisplay(1, MacRect(0, 0, MAX_CAPTURE_PIXELS + 1, 1), 1, True),),
        )
        with self.assertRaisesRegex(MacVisualUnavailable, "unavailable"):
            MacVisualNative(api).capture(deadline_ns=deadline(), media_type="image/png")
        self.assertEqual(api.capture_calls, [])

    def test_root_filter_excludes_nonzero_layers_and_missing_generation(self):
        api = FakeMacApi()
        api.windows_value = (
            MacWindow(1, 10, 100, MacRect(0, 0, 10, 10), 0, 1, True, 1),
            MacWindow(2, 10, 100, MacRect(0, 0, 10, 10), 3, 1, True, 1),
        )
        api.content = Content(window_ids=(1, 2))
        roots = MacVisualNative(api).roots(deadline())
        self.assertEqual([root.window_id for root in roots], [1])

    def test_root_filter_publishes_only_sck_shareable_windows(self):
        api = FakeMacApi()
        api.windows_value = (
            MacWindow(1, 10, 100, MacRect(0, 0, 10, 10), 0, 1, True, 1),
            MacWindow(2, 11, 101, MacRect(10, 0, 10, 10), 0, 1, True, 1),
        )
        api.content = Content(window_ids=(1,))
        native = MacVisualNative(api)
        self.assertEqual([item.window_id for item in native.roots(deadline())], [1])
        self.assertEqual(
            [item.window_id for item in native.roots(deadline(), pid=11)], []
        )
        self.assertEqual(api.released_tokens, ["snapshot", "snapshot"])

    def test_root_snapshot_is_released_when_window_query_fails(self):
        api = FakeMacApi()
        api.content = Content(window_ids=(1,))
        api.windows_error = RuntimeError("synthetic window query failure")
        with self.assertRaises(RuntimeError):
            MacVisualNative(api).roots(deadline())
        self.assertEqual(api.released_tokens, ["snapshot"])

    def test_capture_snapshot_is_released_when_provider_closes_after_acquire(self):
        class CloseAfterShareable(FakeMacApi):
            native = None

            def shareable_content(self, deadline_ns):
                snapshot = super().shareable_content(deadline_ns)
                self.native.close()
                return snapshot

        api = CloseAfterShareable()
        native = MacVisualNative(api)
        api.native = native
        with self.assertRaises(MacVisualUnavailable) as raised:
            native.capture(deadline_ns=deadline(), media_type="image/png")
        self.assertEqual(raised.exception.reason, "provider_closed")
        self.assertEqual(api.released_tokens, ["snapshot"])

    def test_focus_window_reresolution_is_exact_and_does_not_call_sck(self):
        api = FakeMacApi()
        target = MacWindow(
            101, 1001, 7, MacRect(0, 0, 50, 50), 0, 1, True, 1
        )
        root = SimpleNamespace(
            provider_identity=target.provider_identity,
            native_surface_identity=target.native_identity,
            process_generation=target.process_generation,
            provider_generation=1,
            descriptor=SimpleNamespace(pid=target.pid),
        )
        api.windows_value = (target,)
        native = MacVisualNative(api)
        self.assertTrue(native.focus_window_exists(root, deadline()))
        self.assertEqual(api.shareable_calls, 0)
        for changed in (
            replace(target, window_id=102),
            replace(target, pid=1002),
            replace(target, process_generation=8),
        ):
            with self.subTest(changed=changed):
                api.windows_value = (changed,)
                self.assertFalse(native.focus_window_exists(root, deadline()))
        api.windows_value = ()
        self.assertFalse(native.focus_window_exists(root, deadline()))
        self.assertEqual(api.shareable_calls, 0)

    def test_pointer_preflight_retains_live_sck_probe(self):
        api = FakeMacApi()
        target = MacWindow(
            101, 1001, 7, MacRect(0, 0, 50, 50), 0, 1, True, 1
        )
        api.windows_value = (target,)
        api.content = Content(window_ids=(101,))
        root = SimpleNamespace(
            provider_identity=target.provider_identity,
            native_surface_identity=target.native_identity,
            process_generation=target.process_generation,
            provider_generation=1,
            descriptor=SimpleNamespace(pid=target.pid),
        )
        result = MacVisualNative(api).preflight_window(
            root, ((10, 10),), deadline()
        )
        self.assertTrue(result.exists)
        self.assertFalse(result.points[0].occluded)
        self.assertEqual(api.shareable_calls, 1)
        self.assertEqual(api.released_tokens, ["snapshot"])

    def test_closed_provider_rejects_work(self):
        native = MacVisualNative(FakeMacApi())
        native.close()
        with self.assertRaises(MacVisualUnavailable):
            native.geometry(deadline())


class MacAdapterTests(unittest.TestCase):
    def test_capture_rejects_root_from_replaced_aqua_session(self):
        api = FakeMacApi()
        native = MacVisualNative(api)
        adapter = MacVisualAdapter(
            native=native,
            scheduler=None,
            input_executor=FakeInput(),
        )
        native.geometry(deadline())
        self.assertEqual(native.provider_generation, 1)

        fixture = conformance_fixture()
        root_values = fixture.capture.root.model_dump(
            mode="python",
            exclude_unset=True,
        )
        root_values.pop("process_generation")
        root_values["provider_identity"] = "macos:display:1"
        root_values["native_surface_identity"] = "macos:display:1"
        root_values["descriptor"].pop("pid")
        root_values["descriptor"]["kind"] = RootKind.DISPLAY
        stale_root = type(fixture.capture.root).model_validate(root_values)
        request = AdapterCaptureRequest(
            context=fixture.capture.context.model_copy(
                update={"absolute_deadline_monotonic_ns": deadline()}
            ),
            root=stale_root,
            media_type="image/png",
            include_system_cursor=True,
        )

        api.fingerprint = "session-b"
        with self.assertRaises(MacVisualUnavailable) as raised:
            adapter.capture(request)
        self.assertEqual(raised.exception.reason, "provider_generation_changed")
        self.assertEqual(native.provider_generation, 2)
        self.assertEqual(api.capture_calls, [])

    def test_capture_rechecks_generation_at_native_boundary(self):
        api = FakeMacApi()
        native = MacVisualNative(api)
        adapter = MacVisualAdapter(
            native=native,
            scheduler=None,
            input_executor=FakeInput(),
        )
        native.geometry(deadline())

        fixture = conformance_fixture()
        root_values = fixture.capture.root.model_dump(
            mode="python",
            exclude_unset=True,
        )
        root_values.pop("process_generation")
        root_values["provider_identity"] = "macos:display:1"
        root_values["native_surface_identity"] = "macos:display:1"
        root_values["descriptor"].pop("pid")
        root_values["descriptor"]["kind"] = RootKind.DISPLAY
        root = type(fixture.capture.root).model_validate(root_values)
        request = AdapterCaptureRequest(
            context=fixture.capture.context.model_copy(
                update={"absolute_deadline_monotonic_ns": deadline()}
            ),
            root=root,
            media_type="image/png",
            include_system_cursor=True,
        )
        native_capture = native.capture

        def replace_session_before_native_capture(**kwargs):
            api.fingerprint = "session-b"
            return native_capture(**kwargs)

        with patch.object(
            native,
            "capture",
            side_effect=replace_session_before_native_capture,
        ):
            with self.assertRaises(MacVisualUnavailable) as raised:
                adapter.capture(request)

        self.assertEqual(raised.exception.reason, "provider_generation_changed")
        self.assertEqual(native.provider_generation, 2)
        self.assertEqual(api.capture_calls, [])

    def test_advertises_eight_methods_without_input_monitoring(self):
        adapter = MacVisualAdapter(native=MacVisualNative(FakeMacApi()), scheduler=object(), input_executor=FakeInput())
        capabilities = adapter.capabilities()
        self.assertEqual(len(capabilities.methods), 8)
        self.assertEqual(capabilities.capture_backend, MACOS_CAPTURE_BACKEND)
        self.assertEqual(capabilities.pointer_backend, MACOS_INPUT_BACKEND)
        self.assertEqual(capabilities.keyboard_backend, MACOS_INPUT_BACKEND)
        self.assertFalse(capabilities.platform_details["input_monitoring_authorized"])

    def test_permission_loss_keeps_cleanup_advertised(self):
        api = FakeMacApi()
        api.permission = MacPermissionSnapshot(False, False, False, False)
        adapter = MacVisualAdapter(native=MacVisualNative(api), scheduler=object(), input_executor=FakeInput())
        capabilities = adapter.capabilities()
        self.assertIn(AdapterMethod.RELEASE_HELD_INPUT, capabilities.methods)
        self.assertNotIn(AdapterMethod.DISPATCH_VISUAL_POINTER, capabilities.methods)

    def test_constants_are_contract_values(self):
        self.assertEqual(MACOS_PROVIDER, "macos-quartz")
        self.assertEqual(MACOS_INPUT_BACKEND, "quartz_cgevent")

    def test_root_enumeration_filters_and_preserves_native_transients(self):
        api = FakeMacApi()
        api.windows_value = (
            MacWindow(
                1, 10, 100, MacRect(0, 0, 10, 10), 0, 1, True, 1,
            ),
            MacWindow(
                2, 10, 100, MacRect(10, 0, 10, 10), 0, 1, True, 1,
                kind=RootKind.DIALOG, transient=True,
            ),
        )
        api.content = Content(window_ids=(1, 2))
        adapter = MacVisualAdapter(
            native=MacVisualNative(api), scheduler=None, input_executor=FakeInput()
        )
        context = conformance_fixture().capture.context
        without_transient = adapter.enumerate_roots(AdapterEnumerateRootsRequest(
            context=context, include_transient=False, pid=10,
        ))
        self.assertEqual(
            [(root.kind, root.transient) for root in without_transient.roots],
            [(RootKind.WINDOW, False)],
        )
        with_transient = adapter.enumerate_roots(AdapterEnumerateRootsRequest(
            context=context, include_transient=True, pid=10,
        ))
        self.assertEqual(
            [(root.kind, root.transient) for root in with_transient.roots],
            [(RootKind.WINDOW, False), (RootKind.DIALOG, True)],
        )

    @staticmethod
    def _focus_api(permission):
        fixture = conformance_fixture()
        root = fixture.focus_preflight.target.root
        api = FakeMacApi()
        api.permission = permission
        api.windows_value = (
            MacWindow(
                101, 1001, 1, MacRect(-20, 10, 100, 80),
                0, 1, True, 1,
            ),
        )
        api.focus = (1001, 101)
        return fixture, root, api

    def test_focus_preflight_never_calls_sck_when_screen_recording_denied(self):
        fixture, root, api = self._focus_api(
            MacPermissionSnapshot(False, True, True, False)
        )
        adapter = MacVisualAdapter(
            native=MacVisualNative(api), scheduler=ConformanceScheduler(),
            input_executor=FakeInput(),
        )
        capabilities = adapter.capabilities()
        self.assertEqual(
            capabilities.visual_preflight_checks,
            [VisualPreflightCheck.FOCUS_OWNER],
        )
        self.assertIn(AdapterMethod.DISPATCH_VISUAL_KEYBOARD, capabilities.methods)
        self.assertNotIn(AdapterMethod.DISPATCH_VISUAL_POINTER, capabilities.methods)
        result = adapter.preflight_visual(fixture.focus_preflight)
        self.assertTrue(result.facts.root_exists)
        self.assertEqual(result.facts.focus_root_id, root.descriptor.root_id)
        self.assertEqual(result.facts.active_root_id, root.descriptor.root_id)
        self.assertEqual(api.shareable_calls, 0)

    def test_desktop_focus_binding_rejects_missing_changed_and_reused_window(self):
        fixture, window_root, api = self._focus_api(MacPermissionSnapshot(True, True, True, True))
        adapter = MacVisualAdapter(native=MacVisualNative(api), scheduler=ConformanceScheduler(), input_executor=FakeInput())
        root = window_root.model_copy(update={
            "native_surface_identity": "desktop",
            "descriptor": window_root.descriptor.model_copy(update={"kind": RootKind.DESKTOP}),
        })
        captured = api.windows_value[0].provider_identity
        for identity, focus, expected in (
            (None, (1001, 101), False),
            (captured, (1001, 101), True),
            (captured, (1001, 102), False),
            (captured + "-old-generation", (1001, 101), False),
        ):
            with self.subTest(identity=identity, focus=focus):
                api.focus = focus
                updates = {"root": root}
                if identity is not None:
                    updates["focused_window"] = identity
                request = fixture.focus_preflight.model_copy(update={
                    "target": fixture.focus_preflight.target.model_copy(update=updates),
                })
                facts = adapter.preflight_visual(request).facts
                self.assertTrue(facts.root_exists)
                self.assertEqual(not isinstance(facts.focus_root_id, UnsetType), expected)

    def test_capture_focus_binding_requires_stable_focus_and_ax_permission(self):
        _, _, api = self._focus_api(MacPermissionSnapshot(True, True, True, True))
        native = MacVisualNative(api)
        captured = native.capture(deadline_ns=deadline(), media_type="image/png")
        self.assertEqual(captured.focused_window, api.windows_value[0].provider_identity)
        api.windows_value = (replace(api.windows_value[0], sharing_state=0),)
        captured = native.capture(deadline_ns=deadline(), media_type="image/png")
        self.assertIsNone(captured.focused_window)
        api.windows_value = (replace(api.windows_value[0], sharing_state=1),)
        api.focused_window = mock.Mock(side_effect=[(1001, 101), (1001, 102)])
        captured = native.capture(deadline_ns=deadline(), media_type="image/png")
        self.assertIsNone(captured.focused_window)
        api.permission = MacPermissionSnapshot(True, False, True, True)
        captured = native.capture(deadline_ns=deadline(), media_type="image/png")
        self.assertIsNone(captured.focused_window)

    def test_keyboard_expected_focus_root_must_match_precondition(self):
        fixture = conformance_fixture()
        request = fixture.keyboard.model_copy(
            update={"expected_focus_root_id": "root_synthetic_2"}
        )
        adapter = MacVisualAdapter(
            native=ConformanceNative(VisualConformanceScenario.HAPPY_PATH),
            scheduler=ConformanceScheduler(),
            input_executor=ConformanceInput(VisualConformanceScenario.HAPPY_PATH),
        )
        result = adapter.dispatch_keyboard(request)
        self.assertFalse(result.call_started)
        self.assertFalse(result.focus_owner_precheck_passed)
        self.assertEqual(
            result.native_error_category, "visual_focus_precondition_failed"
        )

    def test_public_cursor_metadata_confirms_out_of_capture_absence(self):
        api = FakeMacApi()
        api.cursor_value = MacCursorSnapshot(
            500, 500, True, png((0, 0, 255, 255), (4, 4)), 1, 1, 4, 4
        )
        adapter = MacVisualAdapter(
            native=MacVisualNative(api), scheduler=None,
            input_executor=FakeInput(),
        )
        fixture = conformance_fixture()
        request = fixture.capture.model_copy(
            update={
                "root": UNSET,
                "display_id": "1",
                "context": fixture.capture.context.model_copy(
                    update={"absolute_deadline_monotonic_ns": deadline()}
                ),
            }
        )
        result = adapter.capture(request)
        self.assertTrue(result.cursor.system_cursor_included)
        self.assertTrue(result.cursor.composition_confirmed)
        self.assertEqual(
            result.cursor.cursor_position_desktop_px, IntPoint(x=500, y=500)
        )

    def test_accessibility_and_event_post_gate_keyboard_independently(self):
        _, _, denied_ax = self._focus_api(
            MacPermissionSnapshot(False, False, True, False)
        )
        ax_capabilities = MacVisualAdapter(
            native=MacVisualNative(denied_ax), scheduler=ConformanceScheduler(),
            input_executor=FakeInput(),
        ).capabilities()
        self.assertNotIn(
            VisualPreflightCheck.FOCUS_OWNER,
            ax_capabilities.visual_preflight_checks,
        )
        self.assertNotIn(
            AdapterMethod.DISPATCH_VISUAL_KEYBOARD, ax_capabilities.methods
        )

        _, _, denied_post = self._focus_api(
            MacPermissionSnapshot(False, True, False, False)
        )
        post_capabilities = MacVisualAdapter(
            native=MacVisualNative(denied_post),
            scheduler=ConformanceScheduler(), input_executor=FakeInput(),
        ).capabilities()
        self.assertIn(
            VisualPreflightCheck.FOCUS_OWNER,
            post_capabilities.visual_preflight_checks,
        )
        self.assertNotIn(
            AdapterMethod.DISPATCH_VISUAL_KEYBOARD, post_capabilities.methods
        )

    def test_missing_or_wrong_ax_focus_fails_closed_without_sck(self):
        fixture, _, api = self._focus_api(
            MacPermissionSnapshot(False, True, True, False)
        )
        adapter = MacVisualAdapter(
            native=MacVisualNative(api), scheduler=ConformanceScheduler(),
            input_executor=FakeInput(),
        )
        for focus in (None, (9999, 101), (1001, 9999)):
            with self.subTest(focus=focus):
                api.focus = focus
                result = adapter.preflight_visual(fixture.focus_preflight)
                self.assertTrue(result.facts.root_exists)
                self.assertEqual(result.facts.focus_root_id, UNSET)
                self.assertEqual(result.facts.active_root_id, UNSET)
        self.assertEqual(api.shareable_calls, 0)


class PyObjCMacNativeApiTests(unittest.TestCase):
    class _QuartzWindows:
        kCGWindowListOptionOnScreenOnly = 1
        kCGWindowListOptionAll = 2
        kCGNullWindowID = 0

        def __init__(self, result):
            self.result = result
            self.options = []

        def CGWindowListCopyWindowInfo(self, option, relative):
            self.options.append((option, relative))
            return self.result

    class _Workspace:
        def __init__(self, pid=42):
            self.pid = pid

        def frontmostApplication(self):
            return SimpleNamespace(processIdentifier=lambda: self.pid)

    class _AppKit:
        def __init__(self, workspace):
            self._workspace = workspace
            self.NSWorkspace = self

        def sharedWorkspace(self):
            return self._workspace

    class _AX:
        kAXErrorSuccess = 0
        kAXErrorIllegalArgument = -25201
        kAXValueCGPointType = "point"
        kAXValueCGSizeType = "size"

        def __init__(self, timeouts, copies, *, copy_delay=0):
            self.timeouts = list(timeouts)
            self.copies = list(copies)
            self.copy_calls = []
            self.copy_delay = copy_delay

        def AXUIElementCreateApplication(self, pid):
            return ("application", pid)

        def AXUIElementCreateSystemWide(self):
            return "system"

        def AXUIElementGetPid(self, element, default):
            return 0, element[1]

        def AXUIElementSetMessagingTimeout(self, element, remaining):
            if element == "system":
                return 0
            return self.timeouts.pop(0)

        def AXUIElementCopyAttributeValue(self, element, attribute, default):
            self.copy_calls.append((element, attribute))
            if element == "system":
                return 0, ("application", 42)
            if self.copy_delay:
                time.sleep(self.copy_delay)
            return self.copies.pop(0)

        @staticmethod
        def AXValueGetType(value):
            return value[0]

        @staticmethod
        def AXValueGetValue(value, expected_type, default):
            return value[0] == expected_type, value[1]

    @staticmethod
    def _api(*, quartz=None, ax=None):
        api = object.__new__(PyObjCMacNativeApi)
        if quartz is not None:
            api._quartz = quartz
        if ax is not None:
            api._ax = ax
            api._appkit = PyObjCMacNativeApiTests._AppKit(
                PyObjCMacNativeApiTests._Workspace(pid=999)  # deliberately stale
            )
        return api

    def test_native_rect_uses_half_away_rounding(self):
        raw = SimpleNamespace(
            origin=SimpleNamespace(x=-2.5, y=1.5),
            size=SimpleNamespace(width=2.5, height=3.5),
        )
        self.assertEqual(_int_rect(raw), MacRect(-3, 2, 3, 4))

    def test_window_list_none_is_unavailable_but_empty_is_valid(self):
        for on_screen_only, expected_option in ((True, 1), (False, 2)):
            with self.subTest(on_screen_only=on_screen_only):
                quartz = self._QuartzWindows(None)
                api = self._api(quartz=quartz)
                with self.assertRaises(MacVisualUnavailable) as raised:
                    api.windows(deadline(), on_screen_only)
                self.assertEqual(raised.exception.reason, "window_list_unavailable")
                self.assertEqual(quartz.options, [(expected_option, 0)])

                quartz = self._QuartzWindows([])
                api = self._api(quartz=quartz)
                self.assertEqual(api.windows(deadline(), on_screen_only), ())

    def test_ax_application_timeout_failure_stops_before_attribute_read(self):
        ax = self._AX([self._AX.kAXErrorIllegalArgument], [])
        api = self._api(ax=ax)
        with self.assertRaises(MacVisualUnavailable) as raised:
            api.focused_window(deadline())
        self.assertEqual(raised.exception.reason, "ax_timeout_configuration_failed")
        self.assertEqual(ax.copy_calls, [("system", "AXFocusedApplication")])

    def test_ax_window_timeout_failure_stops_before_window_number_read(self):
        ax = self._AX(
            [self._AX.kAXErrorSuccess, self._AX.kAXErrorIllegalArgument],
            [(self._AX.kAXErrorSuccess, "focused-window")],
        )
        api = self._api(ax=ax)
        with self.assertRaises(MacVisualUnavailable) as raised:
            api.focused_window(deadline())
        self.assertEqual(raised.exception.reason, "ax_timeout_configuration_failed")
        self.assertEqual(
            ax.copy_calls, [("system", "AXFocusedApplication"), (('application', 42), "AXFocusedWindow")]
        )

    def test_ax_success_returns_exact_pid_and_window_number(self):
        ax = self._AX(
            [self._AX.kAXErrorSuccess, self._AX.kAXErrorSuccess],
            [
                (self._AX.kAXErrorSuccess, "focused-window"),
                (self._AX.kAXErrorSuccess, 77),
            ],
        )
        self.assertEqual(self._api(ax=ax).focused_window(deadline()), (42, 77))

    def test_ax_missing_window_number_returns_no_focus(self):
        ax = self._AX(
            [self._AX.kAXErrorSuccess, self._AX.kAXErrorSuccess],
            [
                (self._AX.kAXErrorSuccess, "focused-window"),
                (self._AX.kAXErrorIllegalArgument, None),
                (self._AX.kAXErrorIllegalArgument, None),
            ],
        )
        self.assertIsNone(self._api(ax=ax).focused_window(deadline()))

    def test_ax_missing_window_number_matches_unique_quartz_bounds(self):
        point = SimpleNamespace(x=10.0, y=20.0)
        size = SimpleNamespace(width=300.0, height=200.0)
        ax = self._AX(
            [self._AX.kAXErrorSuccess, self._AX.kAXErrorSuccess],
            [
                (self._AX.kAXErrorSuccess, "focused-window"),
                (self._AX.kAXErrorIllegalArgument, None),
                (self._AX.kAXErrorSuccess, (self._AX.kAXValueCGPointType, point)),
                (self._AX.kAXErrorSuccess, (self._AX.kAXValueCGSizeType, size)),
            ],
        )
        api = self._api(ax=ax)
        api.windows = mock.Mock(
            return_value=(
                MacWindow(
                    77,
                    42,
                    1,
                    MacRect(10, 20, 300, 200),
                    0,
                    1.0,
                    True,
                    1,
                ),
            )
        )

        self.assertEqual(api.focused_window(deadline()), (42, 77))
        api.windows.assert_called_once_with(mock.ANY, False)

    def test_ax_geometry_focus_fallback_rejects_ambiguous_windows(self):
        point = SimpleNamespace(x=10.0, y=20.0)
        size = SimpleNamespace(width=300.0, height=200.0)
        ax = self._AX(
            [self._AX.kAXErrorSuccess, self._AX.kAXErrorSuccess],
            [
                (self._AX.kAXErrorSuccess, "focused-window"),
                (self._AX.kAXErrorIllegalArgument, None),
                (self._AX.kAXErrorSuccess, (self._AX.kAXValueCGPointType, point)),
                (self._AX.kAXErrorSuccess, (self._AX.kAXValueCGSizeType, size)),
            ],
        )
        api = self._api(ax=ax)
        api.windows = mock.Mock(
            return_value=tuple(
                MacWindow(
                    window_id,
                    42,
                    1,
                    MacRect(10, 20, 300, 200),
                    0,
                    1.0,
                    True,
                    1,
                )
                for window_id in (77, 78)
            )
        )

        self.assertIsNone(api.focused_window(deadline()))

    def test_ax_call_consuming_deadline_is_typed_timeout(self):
        ax = self._AX(
            [self._AX.kAXErrorSuccess],
            [(self._AX.kAXErrorSuccess, "focused-window")],
            copy_delay=0.02,
        )
        api = self._api(ax=ax)
        with self.assertRaises(MacVisualUnavailable) as raised:
            api.focused_window(time.monotonic_ns() + 1_000_000)
        self.assertEqual(raised.exception.reason, "ax_focus_timed_out")

    def test_ax_focused_window_timeout_setup_consuming_deadline_stops_read(self):
        ax = self._AX(
            [self._AX.kAXErrorSuccess, self._AX.kAXErrorSuccess],
            [(self._AX.kAXErrorSuccess, "focused-window")],
        )
        api = self._api(ax=ax)
        monotonic_values = [0, 0, 0, 0, 0, 0, 0, 0, 10]
        with patch(
            "computer_controller.platforms.macos.native.time.monotonic_ns",
            side_effect=monotonic_values,
        ), self.assertRaises(MacVisualUnavailable) as raised:
            api.focused_window(10)
        self.assertEqual(raised.exception.reason, "ax_focus_timed_out")
        self.assertEqual(
            ax.copy_calls, [("system", "AXFocusedApplication"), (('application', 42), "AXFocusedWindow")]
        )


class QuartzBackendTests(unittest.TestCase):
    def test_key_aliases_and_non_bmp_strict_encoding(self):
        backend = object.__new__(input_controller._MacQuartzBackend)
        self.assertEqual(backend.normalize_key("CMD"), "command")
        self.assertEqual(backend.key_code("return"), 36)
        self.assertTrue(backend.is_modifier("alt"))
        "😀".encode("utf-16-le", "strict")
        with self.assertRaises(UnicodeEncodeError):
            "\ud800".encode("utf-16-le", "strict")

    def test_pointer_readback_uses_half_away_rounding(self):
        quartz = FakeQuartz()
        quartz.location = (2.5, -2.5)
        backend = input_controller._MacQuartzBackend(quartz=quartz)
        self.assertEqual(backend.pointer_position(), (3, -3))

    def test_executor_rejects_failed_probe_without_caching_backend(self):
        quartz = FakeQuartz()
        executor = input_controller.MacQuartzInputExecutor()
        with (
            patch.object(input_controller.platform, "system", return_value="Darwin"),
            patch.object(
                input_controller.importlib, "import_module", return_value=quartz
            ),
            patch.object(
                quartz, "CGPreflightPostEventAccess", return_value=False
            ) as probe,
        ):
            with self.assertRaisesRegex(RuntimeError, "backend is unavailable"):
                executor._resolve_backend()
        probe.assert_called_once_with()
        self.assertIsNone(executor._backend)


class FakeQuartz:
    kCGHIDEventTap = 1
    kCGMouseButtonLeft = 0
    kCGMouseButtonRight = 1
    kCGMouseButtonCenter = 2
    kCGMouseEventClickState = 99
    kCGScrollEventUnitLine = 1
    kCGEventMouseMoved = 5
    kCGEventLeftMouseDown = 6
    kCGEventLeftMouseUp = 7
    kCGEventLeftMouseDragged = 8
    kCGEventRightMouseDown = 9
    kCGEventRightMouseUp = 10
    kCGEventRightMouseDragged = 11
    kCGEventOtherMouseDown = 12
    kCGEventOtherMouseUp = 13
    kCGEventOtherMouseDragged = 14

    def __init__(self, fail_post=None, on_post=None):
        self.posts = []
        self.fail_post = fail_post
        self.on_post = on_post
        self.location = (10, 20)
        self.fail_location = False

    def CGPreflightPostEventAccess(self):
        return True

    def CGEventCreate(self, source):
        return {"kind": "read"}

    def CGEventGetLocation(self, event):
        if self.fail_location:
            raise RuntimeError("synthetic cursor readback fault")
        return SimpleNamespace(x=self.location[0], y=self.location[1])

    def CGEventCreateMouseEvent(self, source, kind, point, button):
        return {"kind": kind, "point": point, "button": button}

    def CGEventSetIntegerValueField(self, event, field, value):
        event["click_state"] = value

    def CGEventCreateScrollWheelEvent(self, source, unit, axes, dy, dx):
        return {"kind": "scroll", "dx": dx, "dy": dy}

    def CGEventSetLocation(self, event, point):
        event["point"] = point

    def CGEventCreateKeyboardEvent(self, source, code, down):
        return {"kind": "key", "code": code, "down": down}

    def CGEventKeyboardSetUnicodeString(self, event, length, text):
        event["unicode"] = text
        event["utf16_length"] = length

    def CGEventPost(self, tap, event):
        self.posts.append(dict(event))
        if self.on_post is not None:
            self.on_post(len(self.posts), event)
        if self.fail_post == len(self.posts):
            raise RuntimeError("synthetic post fault")


def input_session(*, cancellation=None):
    authority = PhysicalInputAuthority()
    session = authority.acquire(PhysicalInputAcquire(
        contract_version=1, lease_id="lease_test",
        desktop_resource_key="desktop:test", owner_id="owner_test",
        absolute_deadline_monotonic_ns=deadline(),
    ), cancellation=cancellation)
    return authority, session


class QuartzExecutorTests(unittest.TestCase):
    @staticmethod
    def click_request():
        return SimpleNamespace(
            operation=PointerOperation.CLICK,
            end_desktop_px=IntPoint(x=30, y=40),
            button=MouseButton.LEFT, click_count=1, interval_ms=UNSET,
        )

    def test_delayed_cursor_readback_does_not_repost_events(self):
        quartz = FakeQuartz()
        executor = self.executor(quartz)
        authority, session = input_session()
        self.addCleanup(lambda: session.release(deadline()))
        target = self.click_request().end_desktop_px
        expected = (target.x, target.y)
        reads = []

        def read():
            reads.append(None)
            return expected if len(reads) >= 4 else (10, 20)

        trace = input_controller.InputExecutionTrace()
        with patch.object(executor._backend, "pointer_position", side_effect=read):
            executor.dispatch_pointer(session, self.click_request(), trace)
        self.assertEqual(trace.final_cursor_position, expected)
        self.assertIsNone(trace.native_error_category)
        self.assertTrue(trace.provider_accepted)
        self.assertEqual(len(quartz.posts), trace.emitted_event_count)
        self.assertEqual(len(quartz.posts), 3)

    def test_persistent_cursor_mismatch_is_bounded_and_keeps_dispatch_evidence(self):
        quartz = FakeQuartz()
        executor = self.executor(quartz)
        _, session = input_session()
        self.addCleanup(lambda: session.release(deadline()))
        trace = input_controller.InputExecutionTrace()
        started = time.monotonic()
        executor.dispatch_pointer(session, self.click_request(), trace)
        self.assertLess(time.monotonic() - started, 0.5)
        self.assertEqual(trace.native_error_category, "cursor_readback_mismatch")
        self.assertTrue(trace.provider_accepted)
        self.assertTrue(trace.call_returned)
        self.assertEqual(len(quartz.posts), 3)

    def test_cursor_settling_preserves_cancellation_and_deadline(self):
        for error in (PhysicalInputCancelled, PhysicalInputDeadlineExceeded):
            with self.subTest(error=error):
                quartz = FakeQuartz()
                executor = self.executor(quartz)
                _, session = input_session()
                self.addCleanup(lambda session=session: session.release(deadline()))
                trace = input_controller.InputExecutionTrace()
                with patch.object(input_controller, "_sleep_with_checkpoints", side_effect=error("test")):
                    with self.assertRaises(error):
                        executor.dispatch_pointer(session, self.click_request(), trace)
                self.assertTrue(trace.provider_accepted)
                self.assertTrue(trace.call_returned)
                self.assertEqual(len(quartz.posts), 3)
                self.assertIsNone(trace.native_error_category)

    def executor(self, quartz):
        backend = input_controller._MacQuartzBackend(quartz=quartz)
        return input_controller.MacQuartzInputExecutor(backend=backend)

    def assert_truncated_event_evidence(
        self,
        trace,
        *,
        total: int,
        terminal_kind: str,
    ) -> None:
        self.assertEqual(trace.emitted_event_count, total)
        self.assertTrue(trace.emitted_events_truncated)
        self.assertEqual(len(trace.emitted_events), 10_000)
        self.assertEqual(
            [event.ordinal for event in trace.emitted_events[:9_999]],
            list(range(9_999)),
        )
        terminal = trace.emitted_events[-1]
        self.assertEqual(terminal.ordinal, total - 1)
        self.assertEqual(terminal.kind, terminal_kind)
        self.assertTrue(terminal.submitted)

    def test_contract_maximum_drag_steps_are_executable(self):
        quartz = FakeQuartz()
        executor = self.executor(quartz)
        authority, session = input_session()
        self.addCleanup(
            lambda: session.release(deadline())
            if authority.status()["owner_present"]
            else None
        )
        fixture = conformance_fixture()
        request = AdapterPointerRequest(
            context=fixture.pointer.context.model_copy(
                update={"absolute_deadline_monotonic_ns": deadline()}
            ),
            operation=PointerOperation.DRAG,
            start_desktop_px=IntPoint(x=10, y=20),
            end_desktop_px=IntPoint(x=30, y=40),
            button=MouseButton.LEFT,
            duration_ms=0,
            steps=10_000,
            preconditions=list(fixture.pointer.preconditions),
        )
        trace = input_controller.InputExecutionTrace()

        executor.dispatch_pointer(session, request, trace)

        self.assertTrue(trace.call_returned)
        self.assertTrue(trace.provider_accepted)
        self.assertEqual(len(quartz.posts), 10_003)
        self.assertEqual(quartz.posts[-1]["point"], (30, 40))
        self.assert_truncated_event_evidence(
            trace,
            total=10_003,
            terminal_kind="pointer_up",
        )

    def test_contract_valid_text_over_evidence_boundary_is_executable(self):
        quartz = FakeQuartz()
        executor = self.executor(quartz)
        authority, session = input_session()
        self.addCleanup(
            lambda: session.release(deadline())
            if authority.status()["owner_present"]
            else None
        )
        fixture = conformance_fixture()
        request = AdapterKeyboardRequest(
            context=fixture.keyboard.context.model_copy(
                update={"absolute_deadline_monotonic_ns": deadline()}
            ),
            operation=KeyboardOperation.TYPE_TEXT,
            expected_focus_root_id=fixture.keyboard.expected_focus_root_id,
            text="a" * 5_001,
            interval_ms=0,
            preconditions=list(fixture.keyboard.preconditions),
        )
        trace = input_controller.InputExecutionTrace()

        executor.dispatch_keyboard(session, request, trace)

        self.assertTrue(trace.call_returned)
        self.assertTrue(trace.provider_accepted)
        self.assertEqual(len(quartz.posts), 10_002)
        self.assert_truncated_event_evidence(
            trace,
            total=10_002,
            terminal_kind="text_up",
        )

    def test_trace_retention_is_exhaustive_then_keeps_terminal_attempt(self):
        trace = input_controller.InputExecutionTrace()
        self.assertEqual(trace.emitted_event_count, 0)
        self.assertEqual(trace.emitted_events, [])
        self.assertFalse(trace.emitted_events_truncated)

        for ordinal in range(10_000):
            trace.record_attempt("text_up", True)
            self.assertEqual(trace.emitted_events[-1].ordinal, ordinal)
        self.assertEqual(trace.emitted_event_count, 10_000)
        self.assertFalse(trace.emitted_events_truncated)

        trace.record_attempt("text_down", False)
        self.assertEqual(trace.emitted_event_count, 10_001)
        self.assertTrue(trace.emitted_events_truncated)
        self.assertEqual(len(trace.emitted_events), 10_000)
        self.assertEqual(trace.emitted_events[-1].ordinal, 10_000)
        self.assertFalse(trace.emitted_events[-1].submitted)

        trace.record_attempt("text_up", None)
        self.assertEqual(trace.emitted_event_count, 10_002)
        self.assertEqual(trace.emitted_events[-1].ordinal, 10_001)
        self.assertIsNone(trace.emitted_events[-1].submitted)

    def test_failed_terminal_attempt_beyond_evidence_boundary_is_unknown(self):
        quartz = FakeQuartz(fail_post=10_001)
        executor = self.executor(quartz)
        authority, session = input_session()
        self.addCleanup(
            lambda: session.release(deadline())
            if authority.status()["owner_present"]
            else None
        )
        request = SimpleNamespace(
            operation=KeyboardOperation.TYPE_TEXT,
            text="a" * 5_001,
            interval_ms=0,
        )
        trace = input_controller.InputExecutionTrace()

        with self.assertRaisesRegex(RuntimeError, "synthetic post fault"):
            executor.dispatch_keyboard(session, request, trace)

        self.assertEqual(trace.emitted_event_count, 10_001)
        self.assertTrue(trace.emitted_events_truncated)
        self.assertEqual(len(trace.emitted_events), 10_000)
        terminal = trace.emitted_events[-1]
        self.assertEqual(terminal.ordinal, 10_000)
        self.assertEqual(terminal.kind, "text_down")
        self.assertIsNone(terminal.submitted)
        self.assertIsNone(trace.provider_accepted)
        cleanup = session.release(deadline())
        self.assertEqual(cleanup.status, CleanupStatus.COMPLETED)
        self.assertEqual(len(quartz.posts), 10_002)
        self.assertEqual(
            [event["down"] for event in quartz.posts[-2:]],
            [True, False],
        )

    def test_triple_click_sets_each_pair_click_state(self):
        quartz = FakeQuartz()
        executor = self.executor(quartz)
        authority, session = input_session()
        self.addCleanup(
            lambda: session.release(deadline())
            if authority.status()["owner_present"]
            else None
        )
        request = SimpleNamespace(
            operation=PointerOperation.CLICK,
            end_desktop_px=IntPoint(x=30, y=40), button=MouseButton.LEFT,
            click_count=3, interval_ms=UNSET,
        )
        trace = input_controller.InputExecutionTrace()
        executor.dispatch_pointer(session, request, trace)
        self.assertEqual([event.get("click_state") for event in quartz.posts[1:]], [1, 1, 2, 2, 3, 3])
        self.assertEqual(len(trace.emitted_events), 7)
        session.release()

    def test_duplicate_hotkey_refuses_before_first_post(self):
        quartz = FakeQuartz()
        executor = self.executor(quartz)
        _, session = input_session()
        request = SimpleNamespace(operation=KeyboardOperation.HOTKEY, keys=["cmd", "command"])
        with self.assertRaisesRegex(RuntimeError, "duplicate"):
            executor.dispatch_keyboard(session, request, input_controller.InputExecutionTrace())
        self.assertEqual(quartz.posts, [])
        session.release()

    def test_non_bmp_scalar_stays_one_logical_unicode_pair(self):
        quartz = FakeQuartz()
        executor = self.executor(quartz)
        _, session = input_session()
        request = SimpleNamespace(operation=KeyboardOperation.TYPE_TEXT, text="😀", interval_ms=0)
        trace = input_controller.InputExecutionTrace()
        executor.dispatch_keyboard(session, request, trace)
        self.assertEqual([event["unicode"] for event in quartz.posts], ["😀", "😀"])
        self.assertEqual([event["utf16_length"] for event in quartz.posts], [2, 2])
        self.assertNotIn("😀", repr(trace.emitted_events))
        session.release()

    def test_isolated_surrogate_refuses_before_post(self):
        quartz = FakeQuartz()
        executor = self.executor(quartz)
        _, session = input_session()
        request = SimpleNamespace(operation=KeyboardOperation.TYPE_TEXT, text="\ud800", interval_ms=0)
        with self.assertRaises(UnicodeEncodeError):
            executor.dispatch_keyboard(session, request, input_controller.InputExecutionTrace())
        self.assertEqual(quartz.posts, [])
        session.release()

    def test_unknown_down_remains_owned_for_exact_backend_cleanup(self):
        quartz = FakeQuartz(fail_post=2)
        executor = self.executor(quartz)
        _, session = input_session()
        request = SimpleNamespace(
            operation=PointerOperation.MOUSE_DOWN,
            end_desktop_px=IntPoint(x=30, y=40), button=MouseButton.LEFT,
        )
        trace = input_controller.InputExecutionTrace()
        with self.assertRaises(RuntimeError):
            executor.dispatch_pointer(session, request, trace)
        self.assertIsNone(trace.provider_accepted)
        self.assertEqual(session.held_button_backend(MouseButton.LEFT), "quartz_cgevent")
        cleanup = session.release(deadline())
        self.assertEqual(cleanup.status.value, "completed")
        self.assertEqual(len(quartz.posts), 3)

    def test_cleanup_releases_button_at_current_cursor_position(self):
        quartz = FakeQuartz()
        executor = self.executor(quartz)
        _, session = input_session()
        request = SimpleNamespace(
            operation=PointerOperation.MOUSE_DOWN,
            end_desktop_px=IntPoint(x=30, y=40), button=MouseButton.LEFT,
        )
        executor.dispatch_pointer(
            session, request, input_controller.InputExecutionTrace()
        )
        quartz.location = (90, 91)
        cleanup = session.release(deadline())
        self.assertEqual(cleanup.status, CleanupStatus.COMPLETED)
        self.assertEqual(quartz.posts[-1]["point"], (90, 91))

    def test_cleanup_falls_back_to_last_submitted_pointer_position(self):
        quartz = FakeQuartz()
        executor = self.executor(quartz)
        _, session = input_session()
        request = SimpleNamespace(
            operation=PointerOperation.MOUSE_DOWN,
            end_desktop_px=IntPoint(x=30, y=40), button=MouseButton.LEFT,
        )
        executor.dispatch_pointer(
            session, request, input_controller.InputExecutionTrace()
        )
        quartz.fail_location = True
        cleanup = session.release(deadline())
        self.assertEqual(cleanup.status, CleanupStatus.COMPLETED)
        self.assertEqual(quartz.posts[-1]["point"], (30, 40))

    def test_pointer_readback_failure_is_unknown_not_false(self):
        quartz = FakeQuartz()

        def fail_final_readback(post_count, event):
            del post_count, event
            quartz.fail_location = True

        quartz.on_post = fail_final_readback
        executor = self.executor(quartz)
        authority, session = input_session()
        self.addCleanup(
            lambda: session.release(deadline())
            if authority.status()["owner_present"]
            else None
        )
        fixture = conformance_fixture()
        trace = input_controller.InputExecutionTrace()

        executor.dispatch_pointer(session, fixture.pointer, trace)

        self.assertTrue(trace.call_started)
        self.assertTrue(trace.call_returned)
        self.assertTrue(trace.provider_accepted)
        self.assertIsNone(trace.system_pointer_moved)
        self.assertEqual(
            trace.native_error_category,
            "cursor_readback_unavailable",
        )

    def test_missing_initial_cursor_readback_keeps_movement_unknown(self):
        quartz = FakeQuartz()
        quartz.fail_location = True

        def restore_cursor_readback(post_count, event):
            del post_count, event
            quartz.fail_location = False

        quartz.on_post = restore_cursor_readback
        executor = self.executor(quartz)
        authority, session = input_session()
        self.addCleanup(
            lambda: session.release(deadline())
            if authority.status()["owner_present"]
            else None
        )
        trace = input_controller.InputExecutionTrace()

        executor.dispatch_pointer(session, conformance_fixture().pointer, trace)

        self.assertIsNotNone(trace.final_cursor_position)
        self.assertIsNone(trace.system_pointer_moved)

    def test_move_and_drag_interpolation_use_half_away_rounding(self):
        for operation in (PointerOperation.MOVE, PointerOperation.DRAG):
            with self.subTest(operation=operation):
                quartz = FakeQuartz()
                quartz.location = (0, 0)
                executor = self.executor(quartz)
                _, session = input_session()
                if operation == PointerOperation.MOVE:
                    request = SimpleNamespace(
                        operation=operation, duration_ms=20,
                        end_desktop_px=IntPoint(x=5, y=-5),
                    )
                else:
                    request = SimpleNamespace(
                        operation=operation, duration_ms=0, steps=2,
                        start_desktop_px=IntPoint(x=0, y=0),
                        end_desktop_px=IntPoint(x=5, y=-5),
                        button=MouseButton.LEFT,
                    )
                executor.dispatch_pointer(
                    session, request, input_controller.InputExecutionTrace()
                )
                points = [
                    event["point"] for event in quartz.posts
                    if event.get("kind") in {
                        quartz.kCGEventMouseMoved,
                        quartz.kCGEventLeftMouseDragged,
                    }
                ]
                self.assertIn((3, -3), points)
                self.assertEqual(points[-1], (5, -5))
                session.release(deadline())

    def test_cancelled_drag_reports_unknown_cleanup_and_can_release(self):
        cancellation = CancellationState()
        quartz = FakeQuartz(
            on_post=lambda count, _event: cancellation.cancel()
            if count == 2 else None
        )
        executor = self.executor(quartz)
        _, session = input_session(cancellation=cancellation)

        class Scheduler:
            def physical_session(self, token_id, lease_id):
                return session

        fixture = conformance_fixture()
        request = AdapterPointerRequest(
            context=fixture.pointer.context.model_copy(
                update={"absolute_deadline_monotonic_ns": deadline()}
            ),
            operation=PointerOperation.DRAG,
            start_desktop_px=IntPoint(x=10, y=20),
            end_desktop_px=IntPoint(x=30, y=40),
            button=MouseButton.LEFT,
            duration_ms=100,
            steps=2,
            preconditions=list(fixture.pointer.preconditions),
        )
        adapter = MacVisualAdapter(
            native=ConformanceNative(VisualConformanceScenario.HAPPY_PATH),
            scheduler=Scheduler(), input_executor=executor,
        )
        result = adapter.dispatch_pointer(request)
        self.assertEqual(result.cleanup_status, CleanupStatus.UNKNOWN)
        self.assertTrue(result.call_returned)
        self.assertEqual(
            session.held_input_inventory().buttons, (MouseButton.LEFT,)
        )

        release_request = AdapterReleaseInputRequest(
            context=request.context,
            buttons=[MouseButton.LEFT],
            non_modifier_keys=[],
            modifier_keys_reverse_order=[],
        )
        released = adapter.release_held_input(release_request)
        self.assertEqual(released.cleanup.status, CleanupStatus.COMPLETED)

    def test_inventory_mismatch_does_not_mask_native_cleanup_failure(self):
        fixture = conformance_fixture()

        class FailedCleanupInput(FakeInput):
            def release(self, session, deadline_ns):
                return CleanupResult(
                    status=CleanupStatus.FAILED,
                    released_buttons=[], released_keys=[], attempted=True,
                    error_category="native_release_failed",
                )

        adapter = MacVisualAdapter(
            native=ConformanceNative(VisualConformanceScenario.HAPPY_PATH),
            scheduler=ConformanceScheduler(),
            input_executor=FailedCleanupInput(),
        )
        request = AdapterReleaseInputRequest(
            context=fixture.pointer.context,
            buttons=[MouseButton.LEFT],
            non_modifier_keys=[], modifier_keys_reverse_order=[],
        )
        result = adapter.release_held_input(request)
        self.assertEqual(result.cleanup.status, CleanupStatus.FAILED)
        self.assertEqual(result.cleanup.error_category, "native_release_failed")

    def test_inventory_mismatch_is_reported_after_successful_cleanup(self):
        fixture = conformance_fixture()
        adapter = MacVisualAdapter(
            native=ConformanceNative(VisualConformanceScenario.HAPPY_PATH),
            scheduler=ConformanceScheduler(),
            input_executor=ConformanceInput(
                VisualConformanceScenario.HAPPY_PATH
            ),
        )
        request = AdapterReleaseInputRequest(
            context=fixture.pointer.context,
            buttons=[MouseButton.LEFT],
            non_modifier_keys=[], modifier_keys_reverse_order=[],
        )
        result = adapter.release_held_input(request)
        self.assertEqual(result.cleanup.status, CleanupStatus.NOT_NEEDED)
        self.assertEqual(
            result.cleanup.error_category, "held_input_inventory_mismatch"
        )

    def test_failure_before_first_post_with_empty_ledger_needs_no_cleanup(self):
        quartz = FakeQuartz()
        executor = self.executor(quartz)
        _, session = input_session()

        class Scheduler:
            def physical_session(self, token_id, lease_id):
                return session

        fixture = conformance_fixture()
        request = AdapterKeyboardRequest(
            context=fixture.keyboard.context.model_copy(
                update={"absolute_deadline_monotonic_ns": deadline()}
            ),
            operation=KeyboardOperation.HOTKEY,
            expected_focus_root_id=fixture.keyboard.expected_focus_root_id,
            keys=["cmd", "command"],
            preconditions=list(fixture.keyboard.preconditions),
        )
        adapter = MacVisualAdapter(
            native=ConformanceNative(VisualConformanceScenario.HAPPY_PATH),
            scheduler=Scheduler(), input_executor=executor,
        )
        result = adapter.dispatch_keyboard(request)
        self.assertEqual(result.cleanup_status, CleanupStatus.NOT_NEEDED)
        self.assertEqual(quartz.posts, [])
        session.release(deadline())

    def test_inventory_and_cleanup_remain_available_after_deadline(self):
        authority = PhysicalInputAuthority()
        session = authority.acquire(PhysicalInputAcquire(
            contract_version=1, lease_id="lease_expiring",
            desktop_resource_key="desktop:test", owner_id="owner_expiring",
            absolute_deadline_monotonic_ns=time.monotonic_ns() + 20_000_000,
        ))
        session.record_button_down(
            MouseButton.LEFT, backend="quartz_cgevent", release=lambda: True
        )
        time.sleep(0.03)
        self.assertEqual(
            session.held_input_inventory().buttons, (MouseButton.LEFT,)
        )
        cleanup = session.release(deadline())
        self.assertEqual(cleanup.status, CleanupStatus.COMPLETED)


if __name__ == "__main__":
    unittest.main()
