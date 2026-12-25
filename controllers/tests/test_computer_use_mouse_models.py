import sys
import unittest
from pathlib import Path

try:
    from pydantic import ValidationError
    from fastapi import HTTPException
except ModuleNotFoundError:
    RUNTIME_DEPS_AVAILABLE = False
else:
    RUNTIME_DEPS_AVAILABLE = True


COMPUTER_USE_ROOT = Path(__file__).resolve().parents[1] / "computer_controller" / "legacy"
if str(COMPUTER_USE_ROOT) not in sys.path:
    sys.path.insert(0, str(COMPUTER_USE_ROOT))

if RUNTIME_DEPS_AVAILABLE:
    from models.schemas import DragRequest, MouseScrollRequest
    from utils.decorators import handle_pyautogui_error


@unittest.skipUnless(
    RUNTIME_DEPS_AVAILABLE,
    "Pydantic and FastAPI are not installed",
)
class MouseRequestModelTests(unittest.TestCase):
    def test_drag_defaults_to_one_second(self):
        request = DragRequest(start_x=10, start_y=20, end_x=30, end_y=40)

        self.assertEqual(request.duration, 1.0)

    def test_scroll_requires_explicit_coordinates_and_nonzero_delta(self):
        for values in (
            {"dx": 1},
            {"x": 10, "y": 20},
        ):
            with self.subTest(values=values), self.assertRaises(ValidationError):
                MouseScrollRequest(**values)

    def test_pyautogui_decorator_preserves_intentional_http_errors(self):
        @handle_pyautogui_error
        def reject_coordinates():
            raise HTTPException(status_code=400, detail="outside screen bounds")

        with self.assertRaises(HTTPException) as raised:
            reject_coordinates()
        self.assertEqual(raised.exception.status_code, 400)

    def test_pyautogui_decorator_wraps_unexpected_backend_errors(self):
        @handle_pyautogui_error
        def fail_backend():
            raise RuntimeError("input backend failed")

        with self.assertRaises(HTTPException) as raised:
            fail_backend()
        self.assertEqual(raised.exception.status_code, 500)

    def test_scroll_accepts_bounded_vertical_and_horizontal_deltas(self):
        request = MouseScrollRequest(x=10, y=20, dx=-2, dy=3)
        self.assertEqual((request.dx, request.dy), (-2, 3))
        for values in (
            {"x": 10, "y": 20, "dx": -10_001},
            {"x": 10, "y": 20, "dy": 10_001},
        ):
            with self.subTest(values=values), self.assertRaises(ValidationError):
                MouseScrollRequest(**values)


if __name__ == "__main__":
    unittest.main()
