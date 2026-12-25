import unittest

from computer_controller.platforms.windows.native import (
    NativeDisplay,
    NativeRect,
    NativeScreenGeometry,
    WindowsSessionSnapshot,
    WindowsVisualNative,
    WindowsVisualUnavailable,
)


class RecordingWindowsApi:
    def __init__(self) -> None:
        self.readiness_calls: list[str] = []
        bounds = NativeRect(x=0, y=0, width=100, height=100)
        self.geometry = NativeScreenGeometry(
            virtual_bounds=bounds,
            displays=(
                NativeDisplay(
                    display_id="display-1",
                    bounds=bounds,
                    scale=1.0,
                    primary=True,
                ),
            ),
        )

    def ensure_dpi_awareness(self) -> str:
        self.readiness_calls.append("ensure_dpi_awareness")
        return "per_monitor_v2"

    def session_snapshot(self) -> WindowsSessionSnapshot:
        self.readiness_calls.append("session_snapshot")
        return WindowsSessionSnapshot(7, "Default", True)

    def screen_geometry(self) -> NativeScreenGeometry:
        self.readiness_calls.append("screen_geometry")
        return self.geometry


class WindowsNativeDeadlineTests(unittest.TestCase):
    def test_expired_requests_do_no_readiness_or_operation_native_work(self):
        expired = 100
        api = RecordingWindowsApi()
        native = WindowsVisualNative(api=api, clock=lambda: expired)
        operations = (
            ("screen_geometry", lambda: native.screen_geometry(expired)),
            ("cursor_position", lambda: native.cursor_position(expired)),
            (
                "capture",
                lambda: native.capture(
                    absolute_deadline_monotonic_ns=expired,
                    media_type="image/png",
                ),
            ),
            (
                "enumerate_roots",
                lambda: native.enumerate_roots_with_generation(
                    absolute_deadline_monotonic_ns=expired,
                    include_transient=False,
                    pid=None,
                ),
            ),
            (
                "preflight_window",
                lambda: native.preflight_window(
                    absolute_deadline_monotonic_ns=expired,
                    surface_handle=1,
                    points=((0, 0),),
                ),
            ),
        )

        for name, operation in operations:
            with self.subTest(operation=name):
                api.readiness_calls.clear()
                with self.assertRaises(WindowsVisualUnavailable) as raised:
                    operation()
                self.assertEqual(raised.exception.reason, "native_deadline_exceeded")
                self.assertEqual(api.readiness_calls, [])


if __name__ == "__main__":
    unittest.main()
