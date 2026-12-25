from __future__ import annotations

import os
import platform
import threading
import time
import unittest
from contextlib import contextmanager
from dataclasses import replace
from io import BytesIO
from unittest import mock

from PIL import Image

from computer_controller.contracts.adapters import (
    AdapterMethod,
    AdapterCursorRequest,
    AdapterEnumerateRootsRequest,
    AdapterGeometryRequest,
    AdapterKeyboardRequest,
    AdapterPlatform,
    AdapterPointerRequest,
    AdapterReleaseInputRequest,
    KeyboardOperation,
    PointerOperation,
)
from computer_controller.contracts.base import UnsetType
from computer_controller.contracts.config import RuntimeConfig
from computer_controller.contracts.errors import ErrorCode
from computer_controller.contracts.execution import (
    PreconditionKind,
    PreconditionStatus,
)
from computer_controller.contracts.health import ComponentStatus, HealthComponent
from computer_controller.contracts.outcomes import CleanupResult, CleanupStatus
from computer_controller.contracts.roots import RootCapability
from computer_controller.contracts.scalars import (
    IntPoint,
    MouseButton,
    Rect,
    RootKind,
)
from computer_controller.contracts.scheduler import PhysicalInputAcquire
from computer_controller.contracts.testing.builders import build_adapter_context
from computer_controller.contracts.testing.controls import ManualClock
from computer_controller.contracts.testing.visual_conformance import (
    VisualAdapterConformanceFixture,
    VisualAdapterConformanceMixin,
    VisualConformanceScenario,
    build_visual_adapter_conformance_fixture,
)
from computer_controller.platforms.linux.visual import (
    LINUX_PROVIDER,
    LinuxVisualAdapter,
    LinuxVisualUnsupported,
    XTestInputExecutor,
)
from computer_controller.platforms.linux.x11 import (
    NativeCapture,
    NativeDisplay,
    NativePointHit,
    NativeRect,
    NativeRoot,
    NativeScreenGeometry,
    NativeWindowPreflight,
    X11CoordinateTransform,
    X11CapabilitySnapshot,
    X11Unavailable,
    X11VisualNative,
)
from computer_controller.core.physical_input import (
    HeldInputInventory,
    PhysicalInputAuthority,
)
from computer_controller.services import input_controller
from computer_controller.services.http_health import Phase1HealthService
from computer_controller.services.visual_preflight import (
    VisualPreflightRejected,
    VisualPreflightService,
)


def _png(width: int, height: int) -> bytes:
    output = BytesIO()
    Image.new("RGB", (width, height), color=(20, 40, 60)).save(
        output,
        format="PNG",
    )
    return output.getvalue()


class FakeSession:
    def __init__(self) -> None:
        self.release_calls: list[int] = []

    @staticmethod
    def held_input_inventory() -> HeldInputInventory:
        return HeldInputInventory(
            buttons=(MouseButton.LEFT,),
            non_modifier_keys=("text_key",),
            modifier_keys_reverse_order=("ctrl",),
        )

    def release(self, deadline: int) -> CleanupResult:
        self.release_calls.append(deadline)
        return CleanupResult(
            status=CleanupStatus.COMPLETED,
            released_buttons=[MouseButton.LEFT],
            released_keys=["text_key", "ctrl"],
            attempted=True,
        )


class FakeScheduler:
    def __init__(self) -> None:
        self.session = FakeSession()
        self.calls: list[tuple[str, str]] = []

    def physical_session(self, token_id: str, lease_id: str):
        self.calls.append((token_id, lease_id))
        return self.session


class CheckpointSession:
    def __init__(self, *, fail_at: int | None = None) -> None:
        self.checkpoint_calls = 0
        self.fail_at = fail_at

    def checkpoint(self) -> None:
        self.checkpoint_calls += 1
        if self.checkpoint_calls == self.fail_at:
            raise RuntimeError("checkpoint stopped the sequence")

    @contextmanager
    def native_dispatch(self):
        yield


class RecordingX:
    MotionNotify = 1
    ButtonPress = 2
    ButtonRelease = 3
    KeyPress = 4
    KeyRelease = 5


class RecordingRoot:
    def __init__(self) -> None:
        self.x = 4
        self.y = 5

    def query_pointer(self):
        return mock.Mock(root_x=self.x, root_y=self.y)


class RecordingDisplay:
    def __init__(self) -> None:
        self.root = RecordingRoot()
        self.dead = False
        self.closed = False
        self.sync_count = 0

    def has_extension(self, name: str) -> bool:
        return name == "XTEST"

    def screen(self):
        return mock.Mock(root=self.root)

    def sync(self) -> None:
        self.sync_count += 1
        if self.dead:
            raise OSError("display connection was lost")

    def close(self) -> None:
        self.closed = True


class RecordingXTest:
    def __init__(self, display: RecordingDisplay) -> None:
        self.display = display
        self.events: list[tuple[int, tuple, dict]] = []

    def fake_input(self, _display, event_type, *args, **kwargs) -> None:
        self.events.append((event_type, args, kwargs))
        if event_type == RecordingX.MotionNotify:
            self.display.root.x = kwargs["x"]
            self.display.root.y = kwargs["y"]


def recording_xtest_backend():
    display = RecordingDisplay()
    xtest = RecordingXTest(display)
    backend = input_controller._LinuxXTestBackend(
        display=display,
        x_module=RecordingX,
        xtest_module=xtest,
    )
    return backend, display, xtest


class FakeInputExecutor:
    def __init__(self, scenario: VisualConformanceScenario) -> None:
        self.scenario = scenario
        self.requests: list[object] = []

    def dispatch_pointer(self, _session, request, trace) -> None:
        self.requests.append(request)
        if self.scenario == VisualConformanceScenario.FAULT_BEFORE_NATIVE_START:
            raise RuntimeError("synthetic fault")
        trace.begin("xlib_xtest")
        if self.scenario == VisualConformanceScenario.FAULT_AFTER_NATIVE_START:
            raise RuntimeError("synthetic fault")
        point = request.end_desktop_px
        if isinstance(point, UnsetType):
            trace.record(
                kind="button_up",
                state=input_controller._SubmissionState.SUBMITTED,
            )
            trace.complete()
            return
        trace.record(
            kind="pointer_move",
            state=input_controller._SubmissionState.SUBMITTED,
            pointer_position=(point.x, point.y),
        )
        if self.scenario == VisualConformanceScenario.FAULT_AFTER_FIRST_EVENT:
            raise RuntimeError("synthetic fault")
        trace.complete()

    def dispatch_keyboard(self, _session, request, trace) -> None:
        self.requests.append(request)
        trace.begin("xlib_xtest")
        trace.record(
            kind="key_down",
            state=input_controller._SubmissionState.SUBMITTED,
        )
        trace.record(
            kind="key_up",
            state=input_controller._SubmissionState.SUBMITTED,
        )
        trace.complete()

    def release(self, session, deadline: int) -> CleanupResult:
        return session.release(deadline)


class FakeLinuxNative:
    capture_backend = "synthetic-x11-xfixes"

    def __init__(self, scenario: VisualConformanceScenario) -> None:
        self.scenario = scenario
        self.closed = False
        self.mutations: list[str] = []
        self.geometry = NativeScreenGeometry(
            virtual_bounds=NativeRect(x=-100, y=0, width=300, height=160),
            displays=(
                NativeDisplay(
                    display_id="left",
                    bounds=NativeRect(x=-100, y=0, width=100, height=160),
                    scale=1.0,
                    primary=False,
                ),
                NativeDisplay(
                    display_id="primary",
                    bounds=NativeRect(x=0, y=0, width=200, height=160),
                    scale=1.0,
                    primary=True,
                ),
            ),
            transform=X11CoordinateTransform(
                root_origin_desktop_x=-100,
                root_origin_desktop_y=0,
                root_width=300,
                root_height=160,
            ),
        )

    def capabilities(self) -> X11CapabilitySnapshot:
        missing = self.scenario == VisualConformanceScenario.MISSING_PREFLIGHT_CHECK
        return X11CapabilitySnapshot(
            session_type="x11",
            capture_ready=True,
            geometry_ready=True,
            roots_ready=True,
            preflight_ready=not missing,
            xtest_ready=True,
            reason=None,
            platform_details={
                "session_type": "x11",
                "display_configured": True,
                "xauthority_configured": True,
                "coordinate_unit": "physical_pixels",
            },
        )

    @staticmethod
    def provider_generation() -> int:
        return 1

    def close(self) -> None:
        self.closed = True

    def capture(
        self,
        *,
        absolute_deadline_monotonic_ns: int,
        media_type: str,
        display_id: str | None,
        surface_id: int | None,
        expected_provider_generation: int | None = None,
        expected_pid: int | None = None,
        expected_process_generation: int | None = None,
    ) -> NativeCapture:
        del absolute_deadline_monotonic_ns, display_id
        if (
            expected_provider_generation is not None
            and expected_provider_generation != self.provider_generation()
        ):
            raise X11Unavailable("provider_generation_changed")
        self.assert_surface(surface_id)
        if surface_id is not None:
            root = self.root()
            if (
                expected_pid is not None
                or expected_process_generation is not None
            ) and (
                root.pid != expected_pid
                or root.process_generation != expected_process_generation
            ):
                raise X11Unavailable("process_generation_changed")
        return NativeCapture(
            image_bytes=_png(100, 80),
            media_type=media_type,
            bounds=NativeRect(x=-20, y=10, width=100, height=80),
            scale=1.0,
            display_id=None,
            cursor_position=(10, 20),
            captured_at="2026-01-01T00:00:00.000Z",
        )

    def screen_geometry(
        self,
        _deadline: int,
        *,
        expected_provider_generation: int | None = None,
    ) -> NativeScreenGeometry:
        if (
            expected_provider_generation is not None
            and expected_provider_generation != self.provider_generation()
        ):
            raise X11Unavailable("provider_generation_changed")
        return self.geometry

    def cursor_position(self, _deadline: int) -> tuple[int, int]:
        return 10, 20

    def coordinate_transform(self, _deadline: int) -> X11CoordinateTransform:
        return self.geometry.transform

    def enumerate_roots(self, **_kwargs) -> tuple[NativeRoot, ...]:
        return (self.root(),)

    def enumerate_roots_with_generation(
        self,
        **kwargs,
    ) -> tuple[int, tuple[NativeRoot, ...]]:
        return self.provider_generation(), self.enumerate_roots(**kwargs)

    def preflight_window(
        self,
        *,
        absolute_deadline_monotonic_ns: int,
        surface_id: int,
        points: tuple[tuple[int, int], ...],
        expected_provider_generation: int | None = None,
        expected_pid: int | None = None,
        expected_process_generation: int | None = None,
    ) -> NativeWindowPreflight:
        del absolute_deadline_monotonic_ns
        if (
            expected_provider_generation is not None
            and expected_provider_generation != self.provider_generation()
        ):
            raise X11Unavailable("provider_generation_changed")
        self.assert_surface(surface_id)
        root = self.root()
        if (
            expected_pid is not None
            or expected_process_generation is not None
        ) and (
            root.pid != expected_pid
            or root.process_generation != expected_process_generation
        ):
            raise X11Unavailable("process_generation_changed")
        if self.scenario == VisualConformanceScenario.GEOMETRY_CHANGED:
            root = replace(root, bounds=NativeRect(x=-10, y=10, width=100, height=80))
        occluded = self.scenario == VisualConformanceScenario.OCCLUDED
        focus = self.scenario != VisualConformanceScenario.FOCUS_MISMATCH
        return NativeWindowPreflight(
            root=root,
            active_surface_id=101 if focus else 202,
            focus_surface_id=101 if focus else 202,
            points=tuple(
                NativePointHit(
                    x=x,
                    y=y,
                    hit_surface_id=202 if occluded else 101,
                    occluded=occluded,
                    occluder_class="dialog" if occluded else None,
                )
                for x, y in points
            ),
        )

    @staticmethod
    def root() -> NativeRoot:
        return NativeRoot(
            provider_identity="x11-window:101",
            surface_identity="x11:window:101",
            surface_id=101,
            kind=RootKind.WINDOW,
            title="Synthetic window",
            app_name="Synthetic app",
            pid=1010,
            process_generation=1,
            bounds=NativeRect(x=-20, y=10, width=100, height=80),
            active=True,
            focused=True,
            visible=True,
            minimized=False,
            transient=False,
        )

    @staticmethod
    def assert_surface(surface_id: int | None) -> None:
        if surface_id != 101:
            raise AssertionError(f"unexpected surface: {surface_id!r}")


def linux_fixture() -> VisualAdapterConformanceFixture:
    fixture = build_visual_adapter_conformance_fixture()
    context = fixture.capture.context.model_copy(
        update={"provider": LINUX_PROVIDER}
    )
    input_context = fixture.pointer.context.model_copy(
        update={"provider": LINUX_PROVIDER}
    )
    root = fixture.capture.root.model_copy(
        update={
            "provider_identity": "x11-window:101",
            "native_surface_identity": "x11:window:101",
            "descriptor": fixture.capture.root.descriptor.model_copy(
                update={"provider": "linux-x11"}
            ),
        }
    )
    return VisualAdapterConformanceFixture(
        capture=fixture.capture.model_copy(
            update={"context": context, "root": root}
        ),
        pointer_preflight=fixture.pointer_preflight.model_copy(
            update={
                "context": input_context,
                "target": fixture.pointer_preflight.target.model_copy(
                    update={"root": root}
                )
            }
        ),
        focus_preflight=fixture.focus_preflight.model_copy(
            update={
                "context": input_context,
                "target": fixture.focus_preflight.target.model_copy(
                    update={"root": root}
                )
            }
        ),
        pointer=fixture.pointer.model_copy(update={"context": input_context}),
        keyboard=fixture.keyboard.model_copy(update={"context": input_context}),
    )


class LinuxVisualAdapterConformanceTests(
    VisualAdapterConformanceMixin,
    unittest.TestCase,
):
    def make_visual_adapter(
        self,
        scenario: VisualConformanceScenario = VisualConformanceScenario.HAPPY_PATH,
    ) -> LinuxVisualAdapter:
        native = FakeLinuxNative(scenario)
        adapter = LinuxVisualAdapter(
            native=native,
            scheduler=FakeScheduler(),
            input_executor=FakeInputExecutor(scenario),
        )
        self.last_native = native
        return adapter

    def visual_native_mutations(self, _adapter) -> tuple[str, ...]:
        return tuple(self.last_native.mutations)

    def visual_fixture(self) -> VisualAdapterConformanceFixture:
        return linux_fixture()

    def test_fully_offscreen_capture_maps_to_application_capture_error(self):
        from computer_controller.services.visual_capture import VisualCaptureError

        adapter = self.make_visual_adapter()
        self.last_native.capture = mock.Mock(
            side_effect=X11Unavailable("capture_bounds_outside_root")
        )
        with self.assertRaises(VisualCaptureError):
            adapter.capture(self.visual_fixture().capture)

    def test_minimised_root_capture_maps_to_application_capture_error(self):
        from computer_controller.services.visual_capture import VisualCaptureError

        adapter = self.make_visual_adapter()
        self.last_native.capture = mock.Mock(side_effect=X11Unavailable("root_not_visible"))
        with self.assertRaises(VisualCaptureError):
            adapter.capture(self.visual_fixture().capture)
        # Backend failures still surface as backend failures.
        self.last_native.capture = mock.Mock(side_effect=X11Unavailable("capture_backend_unavailable"))
        with self.assertRaises(X11Unavailable):
            adapter.capture(self.visual_fixture().capture)

    def test_desktop_focus_binding_rejects_missing_changed_and_reused_window(self):
        from computer_controller.platforms.linux.visual import _focus_identity
        adapter = self.make_visual_adapter()
        fixture = self.visual_fixture()
        original = fixture.focus_preflight.target.root
        root = original.model_copy(update={
            "native_surface_identity": "desktop",
            "descriptor": original.descriptor.model_copy(update={"kind": RootKind.DESKTOP}),
        })
        native = self.last_native
        captured = _focus_identity(native.root())
        for identity, scenario, expected in (
            (None, VisualConformanceScenario.HAPPY_PATH, False),
            (captured, VisualConformanceScenario.HAPPY_PATH, True),
            (captured, VisualConformanceScenario.FOCUS_MISMATCH, False),
            (captured + "-old-generation", VisualConformanceScenario.HAPPY_PATH, False),
        ):
            with self.subTest(identity=identity, scenario=scenario):
                native.scenario = scenario
                updates = {"root": root}
                if identity is not None:
                    updates["focused_window"] = identity
                request = fixture.focus_preflight.model_copy(update={
                    "target": fixture.focus_preflight.target.model_copy(update=updates),
                })
                facts = adapter.preflight_visual(request).facts
                self.assertTrue(facts.root_exists)
                self.assertEqual(not isinstance(facts.focus_root_id, UnsetType), expected)

    def test_capture_carries_opaque_focus_binding(self):
        from computer_controller.platforms.linux.visual import _focus_identity
        adapter = self.make_visual_adapter()
        request = self.visual_fixture().capture
        capture = self.last_native.capture(
            absolute_deadline_monotonic_ns=1, media_type="image/png", surface_id=101, display_id=None,
        )
        self.last_native.capture = mock.Mock(return_value=replace(capture, focused_window=self.last_native.root()))
        self.assertEqual(adapter.capture(request).focused_window, _focus_identity(self.last_native.root()))

    def test_visual_adapter_rejects_a_different_context_provider(self):
        adapter = self.make_visual_adapter()
        fixture = self.visual_fixture()
        request = fixture.pointer.model_copy(
            update={
                "context": fixture.pointer.context.model_copy(
                    update={"provider": "not-linux-x11"}
                )
            }
        )

        with self.assertRaises(LinuxVisualUnsupported) as raised:
            adapter.dispatch_pointer(request)

        self.assertEqual(raised.exception.capability, "platform_or_provider")


class LinuxVisualAdapterTests(unittest.TestCase):
    def setUp(self) -> None:
        self.native = FakeLinuxNative(VisualConformanceScenario.HAPPY_PATH)
        self.scheduler = FakeScheduler()
        self.input = FakeInputExecutor(VisualConformanceScenario.HAPPY_PATH)
        self.adapter = LinuxVisualAdapter(
            native=self.native,
            scheduler=self.scheduler,
            input_executor=self.input,
        )
        self.fixture = linux_fixture()

    def test_geometry_cursor_and_enumeration_preserve_linux_facts(self):
        context = build_adapter_context().model_copy(
            update={"provider": LINUX_PROVIDER}
        )
        self.assertNotIn(
            "scroll_units_combined_max",
            self.adapter.capabilities().platform_details,
        )
        geometry = self.adapter.get_screen_geometry(
            AdapterGeometryRequest(context=context)
        )
        self.assertEqual(geometry.screen.virtual_screen_bounds_desktop_px.x, -100)
        self.assertEqual(len(geometry.screen.displays), 2)

        cursor = self.adapter.get_system_cursor_position(
            AdapterCursorRequest(context=context)
        )
        self.assertEqual(cursor.position_desktop_px, IntPoint(x=10, y=20))
        roots = self.adapter.enumerate_roots(
            AdapterEnumerateRootsRequest(
                context=context,
                include_transient=True,
            )
        )
        self.assertEqual(roots.provider_generation, 1)
        refreshed = self.adapter.enumerate_roots(
            AdapterEnumerateRootsRequest(
                context=context,
                include_transient=True,
            )
        )
        self.assertEqual(refreshed.provider_generation, 1)
        self.assertEqual(roots.roots[0].native_surface_identity, "x11:window:101")
        self.assertEqual(
            roots.roots[0].capabilities,
            [RootCapability.VISUAL_OBSERVE, RootCapability.VISUAL_ACTION],
        )

    def test_capture_rejects_root_from_replaced_x11_connection(self):
        self.assertEqual(self.fixture.capture.root.provider_generation, 1)
        self.native.provider_generation = mock.Mock(return_value=2)

        with self.assertRaises(X11Unavailable) as raised:
            self.adapter.capture(self.fixture.capture)

        self.assertEqual(raised.exception.reason, "provider_generation_changed")

    def test_capture_rechecks_generation_at_native_boundary(self):
        class ReconnectingNative(FakeLinuxNative):
            def __init__(self) -> None:
                super().__init__(VisualConformanceScenario.HAPPY_PATH)
                self.generation = 1

            def provider_generation(self) -> int:
                return self.generation

            def capture(
                self,
                *,
                expected_provider_generation: int | None = None,
                **kwargs,
            ) -> NativeCapture:
                self.generation = 2
                if (
                    expected_provider_generation is not None
                    and expected_provider_generation != self.generation
                ):
                    raise X11Unavailable("provider_generation_changed")
                return super().capture(**kwargs)

        native = ReconnectingNative()
        adapter = LinuxVisualAdapter(
            native=native,
            scheduler=self.scheduler,
            input_executor=self.input,
        )

        with self.assertRaises(X11Unavailable) as raised:
            adapter.capture(self.fixture.capture)

        self.assertEqual(raised.exception.reason, "provider_generation_changed")
        self.assertEqual(native.provider_generation(), 2)

    def test_capture_rejects_reused_xid_with_changed_process_generation(self):
        class ReusedSurfaceNative(FakeLinuxNative):
            @staticmethod
            def root() -> NativeRoot:
                return replace(
                    FakeLinuxNative.root(),
                    pid=2020,
                    process_generation=2,
                )

        expected_root = self.fixture.capture.root.model_copy(
            update={
                "descriptor": self.fixture.capture.root.descriptor.model_copy(
                    update={"pid": 1010}
                ),
                "process_generation": 1,
            }
        )
        request = self.fixture.capture.model_copy(
            update={"root": expected_root}
        )
        adapter = LinuxVisualAdapter(
            native=ReusedSurfaceNative(VisualConformanceScenario.HAPPY_PATH),
            scheduler=self.scheduler,
            input_executor=self.input,
        )

        with self.assertRaises(X11Unavailable) as raised:
            adapter.capture(request)

        self.assertEqual(raised.exception.reason, "process_generation_changed")

    def test_preflight_rejects_root_from_replaced_x11_connection(self):
        self.native.provider_generation = mock.Mock(return_value=2)

        for request in (
            self.fixture.pointer_preflight,
            self.fixture.focus_preflight,
        ):
            with self.subTest(kind=request.target.kind):
                with self.assertRaises(X11Unavailable) as raised:
                    self.adapter.preflight_visual(request)
                self.assertEqual(
                    raised.exception.reason,
                    "provider_generation_changed",
                )

    def test_preflight_rechecks_generation_at_native_boundary(self):
        class ReconnectingNative(FakeLinuxNative):
            def __init__(self) -> None:
                super().__init__(VisualConformanceScenario.HAPPY_PATH)
                self.generation = 1

            def provider_generation(self) -> int:
                return self.generation

            def preflight_window(
                self,
                *,
                expected_provider_generation: int | None = None,
                **kwargs,
            ) -> NativeWindowPreflight:
                self.generation = 2
                if expected_provider_generation != self.generation:
                    raise X11Unavailable("provider_generation_changed")
                return super().preflight_window(**kwargs)

        for request in (
            self.fixture.pointer_preflight,
            self.fixture.focus_preflight,
        ):
            with self.subTest(kind=request.target.kind):
                native = ReconnectingNative()
                adapter = LinuxVisualAdapter(
                    native=native,
                    scheduler=self.scheduler,
                    input_executor=self.input,
                )

                with self.assertRaises(X11Unavailable) as raised:
                    adapter.preflight_visual(request)

                self.assertEqual(
                    raised.exception.reason,
                    "provider_generation_changed",
                )
                self.assertEqual(native.provider_generation(), 2)

    def test_scope_preflight_rechecks_generation_at_native_boundary(self):
        class ReconnectingNative(FakeLinuxNative):
            def __init__(self) -> None:
                super().__init__(VisualConformanceScenario.HAPPY_PATH)
                self.generation = 1

            def provider_generation(self) -> int:
                return self.generation

            def screen_geometry(
                self,
                deadline: int,
                *,
                expected_provider_generation: int | None = None,
            ) -> NativeScreenGeometry:
                if expected_provider_generation is not None:
                    self.generation = 2
                return super().screen_geometry(
                    deadline,
                    expected_provider_generation=(
                        expected_provider_generation
                    ),
                )

        target = self.fixture.pointer_preflight.target
        scope_root = target.root.model_copy(
            update={
                "native_surface_identity": "x11:desktop:0",
                "descriptor": target.root.descriptor.model_copy(
                    update={
                        "kind": RootKind.DESKTOP,
                        "bounds": Rect(x=-100, y=0, width=300, height=160),
                    }
                ),
            }
        )
        request = self.fixture.pointer_preflight.model_copy(
            update={
                "target": target.model_copy(update={"root": scope_root})
            }
        )
        adapter = LinuxVisualAdapter(
            native=ReconnectingNative(),
            scheduler=self.scheduler,
            input_executor=self.input,
        )

        with self.assertRaises(X11Unavailable) as raised:
            adapter.preflight_visual(request)

        self.assertEqual(raised.exception.reason, "provider_generation_changed")

    def test_preflight_rejects_reused_xid_with_changed_process_generation(self):
        class ReusedSurfaceNative(FakeLinuxNative):
            @staticmethod
            def root() -> NativeRoot:
                return replace(
                    FakeLinuxNative.root(),
                    pid=2020,
                    process_generation=2,
                )

        expected_root = self.fixture.pointer_preflight.target.root.model_copy(
            update={
                "descriptor": (
                    self.fixture.pointer_preflight.target.root.descriptor.model_copy(
                        update={"pid": 1010}
                    )
                ),
                "process_generation": 1,
            }
        )
        request = self.fixture.pointer_preflight.model_copy(
            update={
                "target": self.fixture.pointer_preflight.target.model_copy(
                    update={"root": expected_root}
                )
            }
        )
        adapter = LinuxVisualAdapter(
            native=ReusedSurfaceNative(VisualConformanceScenario.HAPPY_PATH),
            scheduler=self.scheduler,
            input_executor=self.input,
        )

        with self.assertRaises(X11Unavailable) as raised:
            adapter.preflight_visual(request)

        self.assertEqual(raised.exception.reason, "process_generation_changed")

    def test_scope_focus_preflight_distinguishes_focus_from_existence(self):
        service = VisualPreflightService(
            adapter=self.adapter,
            config=RuntimeConfig(visual_geometry_tolerance_px=2),
        )
        context = self.fixture.focus_preflight.context
        base_root = self.fixture.focus_preflight.target.root
        cases = (
            (
                RootKind.DESKTOP,
                "x11:desktop:0",
                Rect(x=-100, y=0, width=300, height=160),
            ),
            (
                RootKind.DISPLAY,
                "x11:display:left",
                Rect(x=-100, y=0, width=100, height=160),
            ),
        )
        for kind, identity, bounds in cases:
            root = base_root.model_copy(
                update={
                    "native_surface_identity": identity,
                    "descriptor": base_root.descriptor.model_copy(
                        update={
                            "kind": kind,
                            "bounds": bounds,
                            "focused": False,
                        }
                    ),
                }
            )
            with self.subTest(kind=kind), self.assertRaises(
                VisualPreflightRejected
            ) as rejected:
                service.focus(context=context, root=root)
            self.assertEqual(
                rejected.exception.error.code,
                ErrorCode.VISUAL_FOCUS_PRECONDITION_FAILED,
            )
            self.assertEqual(
                [check.status for check in rejected.exception.checks],
                [PreconditionStatus.PASSED, PreconditionStatus.FAILED],
            )

        missing_display = base_root.model_copy(
            update={
                "native_surface_identity": "x11:display:missing",
                "descriptor": base_root.descriptor.model_copy(
                    update={"kind": RootKind.DISPLAY, "focused": False}
                ),
            }
        )
        with self.assertRaises(VisualPreflightRejected) as rejected:
            service.focus(context=context, root=missing_display)
        self.assertEqual(
            rejected.exception.error.code,
            ErrorCode.VISUAL_TARGET_STALE,
        )
        self.assertEqual(
            rejected.exception.checks[0].status,
            PreconditionStatus.FAILED,
        )

    def test_pointer_preflight_rejects_incomplete_native_point_facts(self):
        incomplete = NativeWindowPreflight(
            root=self.native.root(),
            active_surface_id=101,
            focus_surface_id=101,
            points=(),
        )
        with mock.patch.object(
            self.native,
            "preflight_window",
            return_value=incomplete,
        ):
            with self.assertRaises(ValueError):
                self.adapter.preflight_visual(self.fixture.pointer_preflight)

    def test_all_normalized_pointer_and_keyboard_operations_reach_executor(self):
        pointer_context = self.fixture.pointer.context
        keyboard_context = self.fixture.keyboard.context
        checks = list(self.fixture.pointer.preconditions)
        focus_checks = list(self.fixture.keyboard.preconditions)
        pointer_requests = (
            AdapterPointerRequest(
                context=pointer_context,
                operation=PointerOperation.MOVE,
                end_desktop_px=IntPoint(x=1, y=2),
                duration_ms=0,
                preconditions=checks,
            ),
            AdapterPointerRequest(
                context=pointer_context,
                operation=PointerOperation.CLICK,
                end_desktop_px=IntPoint(x=1, y=2),
                button=MouseButton.LEFT,
                click_count=2,
                interval_ms=0,
                preconditions=checks,
            ),
            AdapterPointerRequest(
                context=pointer_context,
                operation=PointerOperation.MOUSE_DOWN,
                end_desktop_px=IntPoint(x=1, y=2),
                button=MouseButton.LEFT,
                preconditions=checks,
            ),
            AdapterPointerRequest(
                context=pointer_context,
                operation=PointerOperation.MOUSE_UP,
                button=MouseButton.LEFT,
                preconditions=checks,
            ),
            AdapterPointerRequest(
                context=pointer_context,
                operation=PointerOperation.DRAG,
                start_desktop_px=IntPoint(x=1, y=2),
                end_desktop_px=IntPoint(x=3, y=4),
                button=MouseButton.LEFT,
                duration_ms=0,
                steps=2,
                preconditions=checks,
            ),
            AdapterPointerRequest(
                context=pointer_context,
                operation=PointerOperation.SCROLL,
                end_desktop_px=IntPoint(x=1, y=2),
                scroll_delta_x=1,
                scroll_delta_y=-1,
                preconditions=checks,
            ),
        )
        keyboard_requests = (
            self.fixture.keyboard,
            AdapterKeyboardRequest(
                context=keyboard_context,
                operation=KeyboardOperation.KEY_PRESS,
                expected_focus_root_id=self.fixture.keyboard.expected_focus_root_id,
                key="a",
                presses=2,
                interval_ms=0,
                preconditions=focus_checks,
            ),
            AdapterKeyboardRequest(
                context=keyboard_context,
                operation=KeyboardOperation.HOTKEY,
                expected_focus_root_id=self.fixture.keyboard.expected_focus_root_id,
                keys=["ctrl", "a"],
                preconditions=focus_checks,
            ),
            AdapterKeyboardRequest(
                context=keyboard_context,
                operation=KeyboardOperation.HOLD_KEY,
                expected_focus_root_id=self.fixture.keyboard.expected_focus_root_id,
                key="shift",
                duration_ms=1,
                preconditions=focus_checks,
            ),
        )
        for request in pointer_requests:
            with self.subTest(pointer=request.operation):
                self.assertTrue(self.adapter.dispatch_pointer(request).provider_accepted)
        for request in keyboard_requests:
            with self.subTest(keyboard=request.operation):
                result = self.adapter.dispatch_keyboard(request)
                self.assertTrue(result.provider_accepted)
                self.assertNotIn("synthetic-conformance-text", repr(result))
        self.assertEqual(len(self.input.requests), 10)

    def test_failed_preconditions_emit_no_input(self):
        failed = self.fixture.pointer.preconditions[0].model_copy(
            update={"status": PreconditionStatus.FAILED, "failure_code": "stale"}
        )
        request = self.fixture.pointer.model_copy(
            update={"preconditions": [failed]}
        )
        result = self.adapter.dispatch_pointer(request)
        self.assertFalse(result.call_started)
        self.assertEqual(result.native_error_category, "precondition_failed")
        self.assertEqual(self.input.requests, [])

    def test_keyboard_dispatch_rejects_focus_evidence_for_different_root(self):
        request = self.fixture.keyboard
        preconditions = [
            check.model_copy(
                update={
                    "safe_details": {
                        "focus_root_id": "root_foreign_focus",
                    }
                }
            )
            if check.kind == PreconditionKind.FOCUS_OWNER
            else check
            for check in request.preconditions
        ]

        result = self.adapter.dispatch_keyboard(
            request.model_copy(update={"preconditions": preconditions})
        )

        self.assertFalse(result.call_started)
        self.assertIsNone(result.provider_accepted)
        self.assertFalse(result.focus_owner_precheck_passed)
        self.assertEqual(result.native_error_category, "precondition_failed")
        self.assertEqual(self.input.requests, [])

    def test_release_uses_scheduler_owned_session_and_preserves_cleanup(self):
        request = AdapterReleaseInputRequest(
            context=self.fixture.pointer.context,
            buttons=[MouseButton.LEFT],
            non_modifier_keys=["text_key"],
            modifier_keys_reverse_order=["ctrl"],
        )
        result = self.adapter.release_held_input(request)
        self.assertEqual(result.cleanup.status, CleanupStatus.COMPLETED)
        self.assertEqual(result.cleanup.released_buttons, [MouseButton.LEFT])
        self.assertEqual(self.scheduler.session.release_calls, [
            self.fixture.pointer.context.absolute_deadline_monotonic_ns
        ])

    def test_release_reports_inventory_mismatch_but_still_cleans_ledger(self):
        request = AdapterReleaseInputRequest(
            context=self.fixture.pointer.context,
            buttons=[],
            non_modifier_keys=[],
            modifier_keys_reverse_order=[],
        )
        result = self.adapter.release_held_input(request)
        self.assertEqual(result.cleanup.status, CleanupStatus.COMPLETED)
        self.assertEqual(
            result.cleanup.error_category,
            "held_input_inventory_mismatch",
        )
        self.assertEqual(result.cleanup.released_buttons, [MouseButton.LEFT])
        self.assertEqual(
            self.scheduler.session.release_calls,
            [self.fixture.pointer.context.absolute_deadline_monotonic_ns],
        )

    def test_semantic_and_window_methods_never_enter_visual_adapter(self):
        for method_name in (
            "observe_semantic",
            "resolve_semantic_target",
            "dispatch_semantic",
            "read_dispatch_evidence",
            "manage_window",
        ):
            with self.subTest(method=method_name), self.assertRaises(RuntimeError):
                getattr(self.adapter, method_name)(object())


class LinuxX11CapabilityTests(unittest.TestCase):
    @staticmethod
    def _live_display():
        atoms = {
            "_NET_CLIENT_LIST_STACKING": 1,
            "_NET_ACTIVE_WINDOW": 2,
            "_NET_SUPPORTING_WM_CHECK": 3,
        }

        class Root:
            @staticmethod
            def get_full_property(atom, _property_type):
                if atom == atoms["_NET_SUPPORTING_WM_CHECK"]:
                    return mock.Mock(value=[77])
                return None

        class Display:
            def __init__(self) -> None:
                self.dead = False
                self.closed = False
                self.xfixes_queries = 0

            @staticmethod
            def has_extension(_name):
                return True

            @staticmethod
            def intern_atom(name, only_if_exists=True):
                del only_if_exists
                return atoms.get(name, 0)

            @staticmethod
            def screen():
                return mock.Mock(root=Root())

            def sync(self):
                if self.dead:
                    raise OSError("display connection was lost")

            def xfixes_query_version(self):
                self.xfixes_queries += 1
                return mock.Mock(major_version=4, minor_version=0)

            def close(self):
                self.closed = True

        return Display()

    def test_wayland_and_missing_display_fail_closed_without_environment_mutation(self):
        cases = (
            (
                {"XDG_SESSION_TYPE": "wayland", "WAYLAND_DISPLAY": "wayland-0"},
                "wayland_backend_unavailable",
            ),
            ({"XDG_SESSION_TYPE": "x11"}, "display_unavailable"),
        )
        for env, reason in cases:
            with self.subTest(reason=reason), mock.patch.object(
                platform,
                "system",
                return_value="Linux",
            ):
                original = dict(os.environ)
                native = X11VisualNative(env=env)
                self.assertEqual(native.capabilities().reason, reason)
                self.assertEqual(dict(os.environ), original)

    def test_pillow_without_xcb_does_not_advertise_visual_capture(self):
        atoms = {
            "_NET_CLIENT_LIST_STACKING": 1,
            "_NET_ACTIVE_WINDOW": 2,
            "_NET_SUPPORTING_WM_CHECK": 3,
        }

        class Root:
            @staticmethod
            def get_full_property(atom, _property_type):
                if atom == atoms["_NET_SUPPORTING_WM_CHECK"]:
                    return mock.Mock(value=[77])
                return None

        class Display:
            @staticmethod
            def has_extension(_name):
                return True

            @staticmethod
            def intern_atom(name, only_if_exists=True):
                del only_if_exists
                return atoms.get(name, 0)

            @staticmethod
            def screen():
                return mock.Mock(root=Root())

            @staticmethod
            def close():
                return None

            @staticmethod
            def xfixes_query_version():
                return mock.Mock(major_version=4, minor_version=0)

        with (
            mock.patch.object(platform, "system", return_value="Linux"),
            mock.patch.object(Image.core, "HAVE_XCB", False),
            mock.patch(
                "computer_controller.platforms.linux.x11.importlib.import_module",
                return_value=mock.Mock(AnyPropertyType=0),
            ),
        ):
            native = X11VisualNative(
                env={"DISPLAY": ":test", "XDG_SESSION_TYPE": "x11"},
                display=Display(),
            )

        snapshot = native.capabilities()
        self.assertFalse(snapshot.capture_ready)
        self.assertEqual(snapshot.reason, "pillow_xcb_unavailable")
        self.assertEqual(
            snapshot.platform_details["unavailable_reason"],
            "pillow_xcb_unavailable",
        )
        self.assertFalse(snapshot.platform_details["pillow_xcb_available"])

        adapter = LinuxVisualAdapter(
            native=native,
            scheduler=FakeScheduler(),
        )
        methods = set(adapter.capabilities().methods)
        self.assertNotIn(AdapterMethod.CAPTURE_VISUAL, methods)
        self.assertNotIn(AdapterMethod.GET_SYSTEM_CURSOR_POSITION, methods)
        self.assertIn(AdapterMethod.GET_SCREEN_GEOMETRY, methods)
        self.assertIn(AdapterMethod.ENUMERATE_ROOTS, methods)
        self.assertIn(AdapterMethod.PREFLIGHT_VISUAL, methods)
        self.assertIn(AdapterMethod.DISPATCH_VISUAL_POINTER, methods)
        self.assertIn(AdapterMethod.DISPATCH_VISUAL_KEYBOARD, methods)
        self.assertIn(AdapterMethod.RELEASE_HELD_INPUT, methods)

        registry = mock.Mock()
        registry.readiness.return_value = HealthComponent(
            name="root_registry",
            status=ComponentStatus.READY,
            checked_at="2026-08-18T00:00:00.000Z",
        )
        authority = mock.Mock()
        authority.status.return_value = {
            "ready": True,
            "cleanup_unknown": False,
        }
        readiness = Phase1HealthService(
            clock=ManualClock(),
            service_instance_id="svc_linux_health_test",
            root_registry=registry,
            visual_adapter=adapter,
            physical_authority=authority,
            desktop_resource_key=lambda: "desktop:test",
            input_backend_status=lambda: {
                "mouse_available": True,
                "keyboard_available": True,
            },
        ).ready()

        self.assertFalse(readiness.ready)
        visual_component = next(
            item
            for item in readiness.components
            if item.name == "visual_adapter"
        )
        self.assertEqual(visual_component.status, ComponentStatus.UNAVAILABLE)
        self.assertEqual(visual_component.code, "pillow_xcb_unavailable")

    def test_capabilities_invalidate_after_x11_round_trip_failure(self):
        display = self._live_display()
        with (
            mock.patch.object(platform, "system", return_value="Linux"),
            mock.patch(
                "computer_controller.platforms.linux.x11.importlib.import_module",
                return_value=mock.Mock(AnyPropertyType=0),
            ),
        ):
            native = X11VisualNative(
                env={"DISPLAY": ":test", "XDG_SESSION_TYPE": "x11"},
                display=display,
                image_grabber=mock.Mock(),
            )

        self.assertTrue(native.capabilities().capture_ready)
        self.assertEqual(display.xfixes_queries, 1)
        self.assertEqual(native.provider_generation(), 1)
        display.dead = True
        unavailable = native.capabilities()
        self.assertFalse(unavailable.capture_ready)
        self.assertEqual(unavailable.reason, "x11_connection_unavailable")
        self.assertTrue(display.closed)
        self.assertEqual(native.provider_generation(), 1)
        adapter = LinuxVisualAdapter(native=native, scheduler=FakeScheduler())
        self.assertEqual(adapter.capabilities().methods, [])

    def test_owned_x11_reconnect_advances_provider_generation_once(self):
        first = self._live_display()
        second = self._live_display()
        display_module = mock.Mock()
        display_module.Display.side_effect = [first, second]
        x_module = mock.Mock(AnyPropertyType=0)

        def import_module(name: str):
            if name == "Xlib.X":
                return x_module
            if name == "Xlib.display":
                return display_module
            return mock.Mock()

        with (
            mock.patch.object(platform, "system", return_value="Linux"),
            mock.patch(
                "computer_controller.platforms.linux.x11.importlib.import_module",
                side_effect=import_module,
            ),
        ):
            native = X11VisualNative(
                env={"DISPLAY": ":test", "XDG_SESSION_TYPE": "x11"},
                image_grabber=mock.Mock(),
            )
            self.assertEqual(native.provider_generation(), 1)
            self.assertEqual(first.xfixes_queries, 1)
            self.assertEqual(native.provider_generation(), 1)
            first.dead = True
            self.assertFalse(native.capabilities().capture_ready)
            self.assertTrue(native.capabilities().capture_ready)
            self.assertEqual(second.xfixes_queries, 1)
            self.assertEqual(native.provider_generation(), 2)
            self.assertEqual(native.provider_generation(), 2)

    def test_process_generation_handles_spaces_in_process_name(self):
        suffix = ["S", *(str(value) for value in range(4, 22)), "98765"]
        stat = f"123 (desktop worker) {' '.join(suffix)}\n"
        with mock.patch("builtins.open", mock.mock_open(read_data=stat)):
            self.assertEqual(X11VisualNative._process_generation(123), 98765)

    def test_ewmh_probe_requires_a_supporting_window_property(self):
        atoms = {
            "_NET_CLIENT_LIST_STACKING": 1,
            "_NET_ACTIVE_WINDOW": 2,
            "_NET_SUPPORTING_WM_CHECK": 3,
        }

        class Root:
            supporting_window = 77

            def get_full_property(self, atom, _property_type):
                if atom != atoms["_NET_SUPPORTING_WM_CHECK"]:
                    return None
                value = [] if self.supporting_window is None else [self.supporting_window]
                return mock.Mock(value=value)

        root = Root()

        class Display:
            @staticmethod
            def intern_atom(name, only_if_exists=True):
                del only_if_exists
                return atoms.get(name, 0)

            @staticmethod
            def screen():
                return mock.Mock(root=root)

        native = object.__new__(X11VisualNative)
        native._display = Display()
        native._x = mock.Mock(AnyPropertyType=0)
        self.assertTrue(native._ewmh_available())
        root.supporting_window = None
        self.assertFalse(native._ewmh_available())

    def test_native_geometry_and_cursor_capture_preserve_negative_origin(self):
        class Root:
            @staticmethod
            def xrandr_get_screen_resources_current():
                return mock.Mock(outputs=[11, 12], config_timestamp=99)

            @staticmethod
            def xrandr_get_output_primary():
                return mock.Mock(output=12)

            @staticmethod
            def get_geometry():
                return mock.Mock(width=300, height=160)

            @staticmethod
            def query_pointer():
                return mock.Mock(root_x=1, root_y=2)

        root = Root()

        class Display:
            @staticmethod
            def screen():
                return mock.Mock(root=root)

            @staticmethod
            def xrandr_get_output_info(output, _timestamp):
                left = mock.Mock(crtc=21)
                left.name = "left"
                primary = mock.Mock(crtc=22)
                primary.name = b"primary"
                values = {11: left, 12: primary}
                return values[output]

            @staticmethod
            def xrandr_get_crtc_info(crtc, _timestamp):
                values = {
                    21: mock.Mock(x=0, y=0, width=100, height=160),
                    22: mock.Mock(x=100, y=0, width=200, height=160),
                }
                return values[crtc]

            @staticmethod
            def xfixes_get_cursor_image(_root):
                return mock.Mock(
                    x=1,
                    y=1,
                    xhot=0,
                    yhot=0,
                    width=1,
                    height=1,
                    cursor_image=[0xFFFF0000],
                )

        captured_boxes: list[tuple[int, int, int, int] | None] = []

        def grabber(*, bbox, xdisplay):
            self.assertEqual(xdisplay, ":test")
            captured_boxes.append(bbox)
            image = Image.new("RGBA", (300, 160), (40, 50, 60, 255))
            image.paste((20, 40, 60, 255), (0, 0, 100, 160))
            return image

        native = object.__new__(X11VisualNative)
        native._display_name = ":test"
        native._clock = time.monotonic_ns
        native._lock = threading.RLock()
        native._image_grabber = grabber
        native._owns_display = False
        native._display = Display()
        native._x = mock.Mock()
        native._closed = False
        native._provider_generation = 1
        native._snapshot = X11CapabilitySnapshot(
            session_type="x11",
            capture_ready=True,
            geometry_ready=True,
            roots_ready=True,
            preflight_ready=True,
            xtest_ready=True,
            reason=None,
            platform_details={},
        )
        deadline = time.monotonic_ns() + 1_000_000_000
        geometry = native.screen_geometry(deadline)
        self.assertEqual(
            geometry.virtual_bounds,
            NativeRect(x=-100, y=0, width=300, height=160),
        )
        self.assertTrue(geometry.displays[1].primary)
        self.assertEqual(geometry.displays[1].bounds.x, 0)
        self.assertEqual(geometry.transform.root_origin_desktop_x, -100)
        self.assertEqual(native.cursor_position(deadline), (-99, 2))

        capture = native.capture(
            absolute_deadline_monotonic_ns=deadline,
            media_type="image/png",
            display_id="left",
        )
        self.assertEqual(captured_boxes, [None])
        self.assertEqual(capture.bounds, geometry.displays[0].bounds)
        self.assertEqual(capture.cursor_position, (-99, 1))
        with Image.open(BytesIO(capture.image_bytes)) as image:
            self.assertEqual(image.size, (100, 160))
            self.assertEqual(image.getpixel((1, 1)), (255, 0, 0, 255))
            self.assertEqual(image.getpixel((2, 1)), (20, 40, 60, 255))

        def unavailable_grabber(*, bbox, xdisplay):
            del bbox, xdisplay
            raise OSError("Pillow X11 capture is unavailable")

        native._image_grabber = unavailable_grabber
        with self.assertRaises(X11Unavailable) as unavailable:
            native.capture(
                absolute_deadline_monotonic_ns=deadline,
                media_type="image/png",
                display_id="left",
            )
        self.assertEqual(
            unavailable.exception.reason,
            "capture_backend_unavailable",
        )
        native._image_grabber = grabber

        native._window_root = lambda _surface_id, _transform: NativeRoot(
            provider_identity="x11-window:101",
            surface_identity="x11:window:101",
            surface_id=101,
            kind=RootKind.WINDOW,
            title=None,
            app_name=None,
            pid=None,
            process_generation=None,
            bounds=NativeRect(x=1, y=1, width=20, height=20),
            active=False,
            focused=False,
            visible=False,
            minimized=True,
            transient=False,
        )
        with self.assertRaises(X11Unavailable) as unavailable:
            native.capture(
                absolute_deadline_monotonic_ns=deadline,
                media_type="image/png",
                surface_id=101,
            )
        self.assertEqual(unavailable.exception.reason, "root_not_visible")

        window = native._window_root(101, geometry.transform)
        for bounds, expected in (
            (NativeRect(-110, -10, 30, 30), NativeRect(-100, 0, 20, 20)),
            (NativeRect(190, 150, 30, 30), NativeRect(190, 150, 10, 10)),
            (NativeRect(-110, -10, 330, 180), NativeRect(-100, 0, 300, 160)),
            (NativeRect(-50, 10, 20, 20), NativeRect(-50, 10, 20, 20)),
        ):
            with self.subTest(bounds=bounds):
                native._window_root = lambda *_: replace(
                    window, bounds=bounds, visible=True, minimized=False
                )
                result = native.capture(
                    absolute_deadline_monotonic_ns=time.monotonic_ns() + 1_000_000_000,
                    media_type="image/png", surface_id=101,
                )
                self.assertEqual(result.bounds, expected)
                with Image.open(BytesIO(result.image_bytes)) as image:
                    self.assertEqual(image.size, (expected.width, expected.height))
        for bounds in (NativeRect(-130, 0, 20, 20), NativeRect(200, 0, 20, 20)):
            native._window_root = lambda *_: replace(
                window, bounds=bounds, visible=True, minimized=False
            )
            with self.assertRaises(X11Unavailable) as unavailable:
                native.capture(
                    absolute_deadline_monotonic_ns=time.monotonic_ns() + 1_000_000_000,
                    media_type="image/png", surface_id=101,
                )
            self.assertEqual(unavailable.exception.reason, "capture_bounds_outside_root")

    def test_only_randr_output_is_primary_when_server_marks_none(self):
        class Root:
            @staticmethod
            def xrandr_get_screen_resources_current():
                return mock.Mock(outputs=[11], config_timestamp=99)

            @staticmethod
            def xrandr_get_output_primary():
                return mock.Mock(output=0)

            @staticmethod
            def get_geometry():
                return mock.Mock(width=1920, height=1080)

        root = Root()

        class Display:
            @staticmethod
            def screen():
                return mock.Mock(root=root)

            @staticmethod
            def xrandr_get_output_info(_output, _timestamp):
                info = mock.Mock(crtc=21)
                info.name = "VNC-0"
                return info

            @staticmethod
            def xrandr_get_crtc_info(_crtc, _timestamp):
                return mock.Mock(x=0, y=0, width=1920, height=1080)

        native = object.__new__(X11VisualNative)
        native._clock = time.monotonic_ns
        native._lock = threading.RLock()
        native._owns_display = False
        native._display = Display()
        native._x = mock.Mock()
        native._closed = False
        native._provider_generation = 1
        native._snapshot = X11CapabilitySnapshot(
            session_type="x11",
            capture_ready=True,
            geometry_ready=True,
            roots_ready=True,
            preflight_ready=True,
            xtest_ready=True,
            reason=None,
            platform_details={},
        )

        geometry = native.screen_geometry(
            time.monotonic_ns() + 1_000_000_000
        )

        self.assertEqual(len(geometry.displays), 1)
        self.assertEqual(geometry.displays[0].display_id, "VNC-0")
        self.assertTrue(geometry.displays[0].primary)
        self.assertEqual(
            geometry.virtual_bounds,
            NativeRect(x=0, y=0, width=1920, height=1080),
        )

    def test_window_root_uses_python_xlib_translated_coordinates(self):
        surface_id = 0x02E00003

        class Window:
            @staticmethod
            def get_attributes():
                return mock.Mock(map_state=2)

            @staticmethod
            def get_geometry():
                return mock.Mock(width=640, height=480)

            @staticmethod
            def get_wm_transient_for():
                return None

            @staticmethod
            def get_wm_class():
                return ("mousepad", "Mousepad")

        window = Window()

        class Root:
            @staticmethod
            def translate_coords(source, x, y):
                self.assertIs(source, window)
                self.assertEqual((x, y), (0, 0))
                return mock.Mock(x=64, y=125)

        class Display:
            @staticmethod
            def create_resource_object(kind, requested_surface_id):
                self.assertEqual(kind, "window")
                self.assertEqual(requested_surface_id, surface_id)
                return window

            @staticmethod
            def screen():
                return mock.Mock(root=Root())

        native = object.__new__(X11VisualNative)
        native._display = Display()
        native._x = mock.Mock(IsViewable=2)
        native._property_values = lambda _window, name: {
            "_NET_WM_PID": (77741,),
            "_NET_WM_STATE": (),
        }.get(name, ())
        native._process_generation = lambda _pid: 12345
        native._atom = lambda _name: 0
        native._window_kind = lambda _window: RootKind.WINDOW
        native._property_text = lambda _window, *_names: "Mousepad"
        native._active_surface_id = lambda: surface_id
        native._focus_surface_id = lambda: surface_id

        root = native._window_root(
            surface_id,
            X11CoordinateTransform(
                root_origin_desktop_x=0,
                root_origin_desktop_y=0,
                root_width=1920,
                root_height=1080,
            ),
        )

        self.assertIsNotNone(root)
        self.assertEqual(
            root.bounds,
            NativeRect(x=64, y=125, width=640, height=480),
        )
        self.assertEqual(root.pid, 77741)
        self.assertEqual(root.process_generation, 12345)
        self.assertTrue(root.active)
        self.assertTrue(root.focused)


class LinuxXTestBackendTests(unittest.TestCase):
    def test_timed_move_interpolates_bounded_native_motion_events(self):
        backend, display, xtest = recording_xtest_backend()
        trace = input_controller.InputExecutionTrace()
        session = CheckpointSession()
        with (
            mock.patch.object(
                input_controller,
                "_BACKEND_CACHE",
                {"xlib_xtest": backend},
            ),
            mock.patch.object(
                input_controller,
                "_sleep_until_with_checkpoints",
            ) as sleep,
        ):
            input_controller.execute_move(
                session,
                x=10,
                y=20,
                duration_seconds=0.05,
                trace=trace,
                required_backend="xlib_xtest",
            )

        motion_events = [
            event
            for event in xtest.events
            if event[0] == RecordingX.MotionNotify
        ]
        self.assertEqual(len(motion_events), 3)
        self.assertEqual((display.root.x, display.root.y), (10, 20))
        self.assertEqual([event.kind for event in trace.emitted_events], [
            "pointer_move",
            "pointer_move",
            "pointer_move",
        ])
        self.assertEqual(sleep.call_count, 3)

    def test_scroll_records_each_xtest_button_boundary(self):
        backend, _display, xtest = recording_xtest_backend()
        trace = input_controller.InputExecutionTrace()
        with mock.patch.object(
            input_controller,
            "_BACKEND_CACHE",
            {"xlib_xtest": backend},
        ):
            input_controller.execute_scroll(
                CheckpointSession(),
                x=5,
                y=6,
                delta_x=1,
                delta_y=-1,
                trace=trace,
                required_backend="xlib_xtest",
            )

        self.assertEqual([event.kind for event in trace.emitted_events], [
            "pointer_move",
            "vertical_scroll_button_press",
            "vertical_scroll_button_release",
            "horizontal_scroll_button_press",
            "horizontal_scroll_button_release",
        ])
        self.assertEqual(
            [event[0] for event in xtest.events],
            [
                RecordingX.MotionNotify,
                RecordingX.ButtonPress,
                RecordingX.ButtonRelease,
                RecordingX.ButtonPress,
                RecordingX.ButtonRelease,
            ],
        )

    def test_scroll_checkpoint_stops_between_xtest_button_events(self):
        backend, _display, xtest = recording_xtest_backend()
        trace = input_controller.InputExecutionTrace()
        with (
            mock.patch.object(
                input_controller,
                "_BACKEND_CACHE",
                {"xlib_xtest": backend},
            ),
            self.assertRaisesRegex(RuntimeError, "checkpoint stopped"),
        ):
            input_controller.execute_scroll(
                CheckpointSession(fail_at=5),
                x=5,
                y=6,
                delta_x=0,
                delta_y=2,
                trace=trace,
                required_backend="xlib_xtest",
            )

        self.assertEqual(
            [event[0] for event in xtest.events],
            [RecordingX.MotionNotify, RecordingX.ButtonPress],
        )
        self.assertEqual([event.kind for event in trace.emitted_events], [
            "pointer_move",
            "vertical_scroll_button_press",
        ])

    def test_scroll_executes_beyond_bounded_evidence_capacity(self):
        backend, _display, xtest = recording_xtest_backend()
        trace = input_controller.InputExecutionTrace()
        with mock.patch.object(
            input_controller,
            "_BACKEND_CACHE",
            {"xlib_xtest": backend},
        ):
            input_controller.execute_scroll(
                CheckpointSession(),
                x=5,
                y=6,
                delta_x=0,
                delta_y=5_000,
                trace=trace,
                required_backend="xlib_xtest",
            )

        self.assertEqual(len(xtest.events), 10_001)
        self.assertTrue(trace.call_started)
        self.assertTrue(trace.call_returned)
        self.assertIs(trace.provider_accepted, True)
        self.assertEqual(trace.emitted_event_count, 10_001)
        self.assertTrue(trace.emitted_events_truncated)
        self.assertEqual(len(trace.emitted_events), 10_000)
        self.assertEqual(
            [event.ordinal for event in trace.emitted_events[:-1]],
            list(range(9_999)),
        )
        self.assertEqual(trace.emitted_events[-1].ordinal, 10_000)
        self.assertEqual(
            trace.emitted_events[-1].kind,
            "vertical_scroll_button_release",
        )

    def test_dead_cached_xtest_backend_is_replaced(self):
        first, first_display, _first_xtest = recording_xtest_backend()
        second, _second_display, _second_xtest = recording_xtest_backend()
        first_display.dead = True
        factories = dict(input_controller._BACKEND_FACTORIES)
        factories["xlib_xtest"] = lambda: second
        with (
            mock.patch.object(
                input_controller,
                "_BACKEND_CACHE",
                {"xlib_xtest": first},
            ),
            mock.patch.object(
                input_controller,
                "_BACKEND_FACTORIES",
                factories,
            ),
        ):
            selected = input_controller._load_backend("xlib_xtest")

        self.assertIs(selected, second)
        self.assertTrue(first_display.closed)

    def test_session_inventory_preserves_cleanup_order(self):
        authority = PhysicalInputAuthority()
        session = authority.acquire(
            PhysicalInputAcquire(
                contract_version=1,
                lease_id="lease_linux_inventory",
                desktop_resource_key="desktop:linux-inventory",
                owner_id="owner_linux_inventory",
                absolute_deadline_monotonic_ns=(
                    time.monotonic_ns() + 5_000_000_000
                ),
            )
        )
        session.record_button_down(
            MouseButton.LEFT,
            backend="test",
            release=lambda: True,
        )
        session.record_key_down(
            "a",
            backend="test",
            diagnostic_key="letter_a",
            modifier=False,
            release=lambda: True,
        )
        session.record_key_down(
            "ctrl",
            backend="test",
            modifier=True,
            release=lambda: True,
        )
        session.record_key_down(
            "shift",
            backend="test",
            modifier=True,
            release=lambda: True,
        )

        inventory = session.held_input_inventory()
        self.assertEqual(inventory.buttons, (MouseButton.LEFT,))
        self.assertEqual(inventory.non_modifier_keys, ("letter_a",))
        self.assertEqual(
            inventory.modifier_keys_reverse_order,
            ("shift", "ctrl"),
        )
        self.assertEqual(session.release().status, CleanupStatus.COMPLETED)

    def test_executor_translates_desktop_points_and_root_readback(self):
        native = FakeLinuxNative(VisualConformanceScenario.HAPPY_PATH)
        executor = XTestInputExecutor(native)
        trace = input_controller.InputExecutionTrace()
        request = linux_fixture().pointer.model_copy(
            update={
                "operation": PointerOperation.MOVE,
                "end_desktop_px": IntPoint(x=-10, y=20),
                "duration_ms": 500,
            }
        )

        def execute_move(
            _session,
            *,
            x,
            y,
            duration_seconds,
            trace,
            required_backend,
        ):
            self.assertEqual((x, y), (90, 20))
            self.assertEqual(duration_seconds, 0.5)
            self.assertEqual(required_backend, "xlib_xtest")
            trace.begin(required_backend)
            trace.record(
                kind="pointer_move",
                state=input_controller._SubmissionState.SUBMITTED,
                pointer_position=(x, y),
            )
            trace.complete()

        with mock.patch.object(
            input_controller,
            "execute_move",
            side_effect=execute_move,
        ) as mocked_move:
            executor.dispatch_pointer(FakeSession(), request, trace)

        mocked_move.assert_called_once()
        self.assertEqual(trace.final_cursor_position, (-10, 20))
        self.assertTrue(trace.system_pointer_moved)

    def test_executor_refuses_desktop_points_outside_x11_root(self):
        native = FakeLinuxNative(VisualConformanceScenario.HAPPY_PATH)
        executor = XTestInputExecutor(native)
        request = linux_fixture().pointer.model_copy(
            update={
                "operation": PointerOperation.MOVE,
                "end_desktop_px": IntPoint(x=-101, y=20),
                "duration_ms": 0,
            }
        )
        with mock.patch.object(input_controller, "execute_move") as mocked_move:
            with self.assertRaises(X11Unavailable) as unavailable:
                executor.dispatch_pointer(
                    FakeSession(),
                    request,
                    input_controller.InputExecutionTrace(),
                )
        mocked_move.assert_not_called()
        self.assertEqual(
            unavailable.exception.reason,
            "desktop_point_outside_x11_root",
        )

    def test_required_xtest_backend_covers_pointer_wheel_keyboard_and_hold_state(self):
        class X:
            MotionNotify = 1
            ButtonPress = 2
            ButtonRelease = 3
            KeyPress = 4
            KeyRelease = 5

        class XK:
            @staticmethod
            def string_to_keysym(value: str) -> int:
                aliases = {
                    "Shift_L": 101,
                    "Control_L": 102,
                    "Alt_L": 103,
                    "Super_L": 104,
                    "Return": 105,
                    "space": 32,
                }
                return aliases.get(value, ord(value) if len(value) == 1 else 106)

        class Root:
            def __init__(self) -> None:
                self.x = 4
                self.y = 5

            @staticmethod
            def get_geometry():
                return mock.Mock(width=300, height=200)

            def query_pointer(self):
                return mock.Mock(root_x=self.x, root_y=self.y)

        class Display:
            def __init__(self) -> None:
                self.sync_count = 0
                self.root = Root()

            @staticmethod
            def has_extension(name: str) -> bool:
                return name == "XTEST"

            @staticmethod
            def keysym_to_keycode(keysym: int) -> int:
                return max(1, keysym % 255)

            def screen(self):
                return mock.Mock(root=self.root)

            def sync(self) -> None:
                self.sync_count += 1

        class XTest:
            def __init__(self, target_display: Display) -> None:
                self.events: list[tuple[int, tuple, dict]] = []
                self.display = target_display

            def fake_input(self, _display, event_type, *args, **kwargs) -> None:
                self.events.append((event_type, args, kwargs))
                if event_type == X.MotionNotify:
                    self.display.root.x = kwargs["x"]
                    self.display.root.y = kwargs["y"]

        display = Display()
        xtest = XTest(display)
        backend = input_controller._LinuxXTestBackend(
            display=display,
            x_module=X,
            xtest_module=xtest,
            xk_module=XK,
        )
        authority = PhysicalInputAuthority()
        session = authority.acquire(
            PhysicalInputAcquire(
                contract_version=1,
                lease_id="lease_linux_xtest",
                desktop_resource_key="desktop:linux-test",
                owner_id="owner_linux_xtest",
                absolute_deadline_monotonic_ns=(
                    time.monotonic_ns() + 5_000_000_000
                ),
            )
        )
        original_cache = input_controller._BACKEND_CACHE
        original_factories = input_controller._BACKEND_FACTORIES
        input_controller._BACKEND_CACHE = {"xlib_xtest": backend}
        input_controller._BACKEND_FACTORIES = dict(original_factories)
        input_controller._BACKEND_FACTORIES["xlib_xtest"] = lambda: backend
        try:
            trace = input_controller.InputExecutionTrace()
            input_controller.execute_move(
                session,
                x=-10,
                y=20,
                trace=trace,
                required_backend="xlib_xtest",
            )
            self.assertTrue(trace.call_returned)
            self.assertTrue(trace.system_pointer_moved)
            self.assertEqual(trace.final_cursor_position, (-10, 20))

            input_controller.execute_click(
                session,
                x=1,
                y=2,
                required_backend="xlib_xtest",
            )
            drag_trace = input_controller.InputExecutionTrace()
            input_controller.execute_drag(
                session,
                start_x=10,
                start_y=10,
                end_x=10,
                end_y=10,
                duration_seconds=0,
                steps=1,
                trace=drag_trace,
                required_backend="xlib_xtest",
            )
            self.assertTrue(drag_trace.system_pointer_moved)
            self.assertEqual(drag_trace.final_cursor_position, (10, 10))
            input_controller.execute_mouse_down(
                session,
                x=3,
                y=4,
                button=MouseButton.LEFT,
                required_backend="xlib_xtest",
            )
            self.assertEqual(session.held_button_backend(MouseButton.LEFT), "xlib_xtest")
            input_controller.execute_mouse_up(session, button=MouseButton.LEFT)
            input_controller.execute_scroll(
                session,
                x=5,
                y=6,
                delta_x=1,
                delta_y=-1,
                required_backend="xlib_xtest",
            )
            input_controller.execute_hotkey(
                session,
                keys=["ctrl", "a"],
                required_backend="xlib_xtest",
            )
            input_controller.execute_type_text(
                session,
                text="A !",
                required_backend="xlib_xtest",
            )
            input_controller.execute_hold_key(
                session,
                key="shift",
                duration_seconds=0,
                required_backend="xlib_xtest",
            )
            cleanup = session.release()
        finally:
            input_controller._BACKEND_CACHE = original_cache
            input_controller._BACKEND_FACTORIES = original_factories

        self.assertEqual(cleanup.status, CleanupStatus.NOT_NEEDED)
        event_types = [event[0] for event in xtest.events]
        self.assertIn(X.MotionNotify, event_types)
        self.assertIn(X.ButtonPress, event_types)
        self.assertIn(X.ButtonRelease, event_types)
        self.assertIn(X.KeyPress, event_types)
        self.assertIn(X.KeyRelease, event_types)
        self.assertGreaterEqual(display.sync_count, len(xtest.events))

    def test_every_advertised_linux_key_has_an_x11_keysym(self):
        from computer_controller.core import lifespan

        # The backend loads the real keysym table itself (native imports stay in input_controller).
        backend = input_controller._LinuxXTestBackend(
            display=mock.Mock(), x_module=mock.Mock(), xtest_module=mock.Mock()
        )
        try:
            backend._keysym("a")
        except ImportError:
            self.skipTest("python-xlib is Linux-only")
        XK = backend._xk
        # Aliases are normalized to these canonical names before they reach the backend.
        missing = sorted(key for key in lifespan._LINUX_VISUAL_KEYS if backend._keysym(key) == 0)
        self.assertEqual(missing, [], "advertised on Linux but not pressable through XTest")
        # Parity with Windows for the keys agents commonly need.
        for key in ("f1", "f5", "f12", "insert", "capslock", "numlock"):
            self.assertIn(key, lifespan._LINUX_VISUAL_KEYS)
        self.assertEqual(backend._keysym("insert"), XK.string_to_keysym("Insert"))
        self.assertEqual(backend._keysym("capslock"), XK.string_to_keysym("Caps_Lock"))

    def test_xtest_types_characters_missing_from_the_keymap_through_spare_keycodes(self):
        class X:
            MotionNotify, ButtonPress, ButtonRelease, KeyPress, KeyRelease = 1, 2, 3, 4, 5

        class XK:
            @staticmethod
            def string_to_keysym(value: str) -> int:
                return ord(value) if len(value) == 1 else 0

        class Display:
            """US-like keymap: keycodes 8-15 hold ASCII letters, 16-19 are empty."""

            def __init__(self, spare: int = 4) -> None:
                self.display = mock.Mock(info=mock.Mock(min_keycode=8, max_keycode=15 + spare))
                self.rows = {code: ((ord("a") + code - 8, 0) if code <= 15 else (0, 0))
                             for code in range(8, 16 + spare)}
                self.changes: list[tuple[int, int]] = []

            def keysym_to_keycode(self, keysym: int) -> int:
                # Like python-xlib, answers from the keymap as it was when the client loaded it.
                return next((code for code in range(8, 16) if keysym in self.rows[code]), 0)

            def keycode_to_keysym(self, keycode: int, index: int) -> int:
                return self.rows[keycode][index]

            def get_keyboard_mapping(self, first: int, count: int):
                return [self.rows[code] for code in range(first, first + count)]

            def change_keyboard_mapping(self, keycode: int, keysyms) -> None:
                self.changes.append((keycode, keysyms[0][0]))

            def sync(self) -> None:
                pass

        display = Display()
        xtest = mock.Mock()
        backend = input_controller._LinuxXTestBackend(
            display=display, x_module=X, xtest_module=xtest, xk_module=XK
        )
        self.assertTrue(backend.supports("type", text="aü日😀"))
        self.assertEqual(display.changes, [], "checking support must not touch the keymap")

        authority = PhysicalInputAuthority()
        session = authority.acquire(
            PhysicalInputAcquire(
                contract_version=1,
                lease_id="lease_linux_unicode",
                desktop_resource_key="desktop:linux-test",
                owner_id="owner_linux_unicode",
                absolute_deadline_monotonic_ns=time.monotonic_ns() + 5_000_000_000,
            )
        )
        original_cache = input_controller._BACKEND_CACHE
        original_factories = input_controller._BACKEND_FACTORIES
        input_controller._BACKEND_CACHE = {"xlib_xtest": backend}
        input_controller._BACKEND_FACTORIES = dict(original_factories)
        input_controller._BACKEND_FACTORIES["xlib_xtest"] = lambda: backend
        try:
            input_controller.execute_type_text(
                session, text="aü日😀ü", required_backend="xlib_xtest"
            )
            cleanup = session.release()
        finally:
            input_controller._BACKEND_CACHE = original_cache
            input_controller._BACKEND_FACTORIES = original_factories

        self.assertEqual(cleanup.status, CleanupStatus.NOT_NEEDED)
        # Latin-1 keysyms are the code point; others use the 0x01000000 Unicode range.
        # The repeated ü reuses its keycode instead of rebinding.
        self.assertEqual(display.changes, [(16, 0xFC), (17, 0x010065E5), (18, 0x0101F600)])
        keys = [(call.args[1], call.args[2]) for call in xtest.fake_input.call_args_list]
        self.assertEqual(keys, [
            (X.KeyPress, 8), (X.KeyRelease, 8),
            (X.KeyPress, 16), (X.KeyRelease, 16),
            (X.KeyPress, 17), (X.KeyRelease, 17),
            (X.KeyPress, 18), (X.KeyRelease, 18),
            (X.KeyPress, 16), (X.KeyRelease, 16),
        ])

        backend.close()
        self.assertEqual(sorted(display.changes[3:]), [(16, 0), (17, 0), (18, 0)])

        # A keycode that was just used is not rebound until the client has had time to translate it.
        one_spare = Display(spare=1)
        single = input_controller._LinuxXTestBackend(
            display=one_spare, x_module=X, xtest_module=mock.Mock(), xk_module=XK
        )
        with mock.patch.object(input_controller.time, "sleep") as sleep:
            single.key_down("ü")
            single.key_up("ü")
            sleep.assert_not_called()
            single.key_down("é")
        self.assertEqual(one_spare.changes, [(16, 0xFC), (16, 0xE9)])
        self.assertEqual(sleep.call_count, 1)
        self.assertGreater(sleep.call_args.args[0], 0.2)

        # A character only in a key's Shift/AltGr column would type the plain symbol, so it
        # also goes through a spare keycode.
        shifted = Display(spare=1)
        shifted.rows[15] = (ord("p"), 0xA6)  # "¦" sits behind Shift on the "p" key
        on_shift = input_controller._LinuxXTestBackend(
            display=shifted, x_module=X, xtest_module=mock.Mock(), xk_module=XK
        )
        on_shift.key_down("¦")
        self.assertEqual(shifted.changes, [(16, 0xA6)])

        # Without a spare keycode the character stays unsupported, as before.
        no_spare = input_controller._LinuxXTestBackend(
            display=Display(spare=0), x_module=X, xtest_module=mock.Mock(), xk_module=XK
        )
        self.assertFalse(no_spare.supports("type", text="ü"))
        self.assertTrue(no_spare.supports("type", text="abc"))


if __name__ == "__main__":
    unittest.main()
