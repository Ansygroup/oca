import base64
import importlib.util
import sys
import types
import unittest
from io import BytesIO
from pathlib import Path


try:
    from PIL import Image
except ModuleNotFoundError:
    PIL_AVAILABLE = False
else:
    PIL_AVAILABLE = True

try:
    from pydantic import ValidationError
except ModuleNotFoundError:
    PYDANTIC_AVAILABLE = False
else:
    PYDANTIC_AVAILABLE = True


REPO_ROOT = Path(__file__).resolve().parents[1]
COMPUTER_USE_ROOT = REPO_ROOT / "computer_controller" / "legacy"
SCREENSHOT_SERVICE = COMPUTER_USE_ROOT / "services" / "screenshot_service.py"
SCHEMAS = COMPUTER_USE_ROOT / "models" / "schemas.py"

if str(COMPUTER_USE_ROOT) not in sys.path:
    sys.path.insert(0, str(COMPUTER_USE_ROOT))


def load_screenshot_service():
    fake_pyautogui = types.SimpleNamespace(screenshot=lambda: None)
    spec = importlib.util.spec_from_file_location(
        "screenshot_service_zoom",
        SCREENSHOT_SERVICE,
    )
    if spec is None or spec.loader is None:
        raise AssertionError(f"Unable to load module spec from {SCREENSHOT_SERVICE}")
    module = importlib.util.module_from_spec(spec)
    previous = sys.modules.get("pyautogui")
    sys.modules["pyautogui"] = fake_pyautogui
    try:
        spec.loader.exec_module(module)
    finally:
        if previous is None:
            sys.modules.pop("pyautogui", None)
        else:
            sys.modules["pyautogui"] = previous
    return module


def load_computer_use_schemas():
    """Load the real Computer Use schemas despite cross-test module stubs."""
    spec = importlib.util.spec_from_file_location(
        "computer_use_zoom_schemas",
        SCHEMAS,
    )
    if spec is None or spec.loader is None:
        raise AssertionError(f"Unable to load module spec from {SCHEMAS}")
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


@unittest.skipUnless(PIL_AVAILABLE, "Pillow is not installed")
class ScreenshotZoomTests(unittest.TestCase):
    def make_png(self, width=8, height=4):
        image = Image.new("RGB", (width, height), color=(10, 20, 30))
        output = BytesIO()
        image.save(output, format="PNG")
        return output.getvalue()

    def load_service(self):
        service = load_screenshot_service()
        self.addCleanup(service.shutdown_screenshot_store)
        return service

    def test_zoom_crops_retained_image_and_preserves_aspect_ratio(self):
        service = self.load_service()
        screenshot_id = service.retain_screenshot(self.make_png())

        result = service.zoom_screenshot(
            screenshot_id=screenshot_id,
            x=2,
            y=1,
            width=4,
            height=2,
            output_width=12,
        )

        self.assertEqual(result["status"], "success")
        self.assertEqual(result["screenshot_id"], screenshot_id)
        self.assertEqual((result["width"], result["height"]), (12, 6))
        with Image.open(BytesIO(base64.b64decode(result["screenshot"]))) as image:
            self.assertEqual(image.size, (12, 6))

    def test_zoom_rejects_missing_id_invalid_png_and_out_of_bounds_crop(self):
        service = self.load_service()

        with self.assertRaisesRegex(service.ScreenshotNotFoundError, "expired"):
            service.zoom_screenshot(
                screenshot_id="shot_00000000000000000000000000000000",
                x=0,
                y=0,
                width=1,
                height=1,
                output_width=1,
            )
        invalid_id = service.retain_screenshot(b"not a PNG")
        with self.assertRaisesRegex(ValueError, "valid PNG"):
            service.zoom_screenshot(
                screenshot_id=invalid_id,
                x=0,
                y=0,
                width=1,
                height=1,
                output_width=1,
            )
        screenshot_id = service.retain_screenshot(self.make_png())
        with self.assertRaisesRegex(ValueError, "outside"):
            service.zoom_screenshot(
                screenshot_id=screenshot_id,
                x=7,
                y=0,
                width=2,
                height=2,
                output_width=4,
            )

    def test_zoom_enforces_service_limits_without_relying_on_route_validation(self):
        service = self.load_service()
        screenshot_id = service.retain_screenshot(self.make_png())

        with self.assertRaisesRegex(ValueError, "coordinates and dimensions"):
            service.zoom_screenshot(
                screenshot_id=screenshot_id,
                x=-1,
                y=0,
                width=1,
                height=1,
                output_width=1,
            )
        with self.assertRaisesRegex(ValueError, "output width"):
            service.zoom_screenshot(
                screenshot_id=screenshot_id,
                x=0,
                y=0,
                width=1,
                height=1,
                output_width=service.MAX_ZOOM_OUTPUT_DIMENSION + 1,
            )


@unittest.skipUnless(PYDANTIC_AVAILABLE, "Pydantic is not installed")
class ScreenshotZoomRequestTests(unittest.TestCase):
    def test_zoom_request_requires_id_and_forbids_png_payload(self):
        schemas = load_computer_use_schemas()
        ScreenshotZoomRequest = schemas.ScreenshotZoomRequest

        request = ScreenshotZoomRequest(
            screenshot_id="shot_0123456789abcdef0123456789abcdef",
            x=1,
            y=2,
            width=3,
            height=4,
            output_width=12,
        )
        self.assertEqual(request.screenshot_id, "shot_0123456789abcdef0123456789abcdef")

        with self.assertRaises(ValidationError):
            ScreenshotZoomRequest(
                screenshot="not accepted",
                x=1,
                y=2,
                width=3,
                height=4,
                output_width=12,
            )
        with self.assertRaises(ValidationError):
            ScreenshotZoomRequest(
                screenshot_id="shot_0123456789abcdef0123456789abcdef",
                screenshot="not accepted",
                x=1,
                y=2,
                width=3,
                height=4,
                output_width=12,
            )

if __name__ == "__main__":
    unittest.main()
