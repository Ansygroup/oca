import importlib.util
import sys
import types
import unittest
from pathlib import Path
from unittest import mock


try:
    from fastapi.responses import JSONResponse
except ModuleNotFoundError:
    FASTAPI_AVAILABLE = False
else:
    FASTAPI_AVAILABLE = True


REPO_ROOT = Path(__file__).resolve().parents[1]
COMPUTER_USE_ROOT = REPO_ROOT / "computer_controller" / "legacy"
if str(COMPUTER_USE_ROOT) not in sys.path:
    sys.path.insert(0, str(COMPUTER_USE_ROOT))

def load_health_routes():
    path = COMPUTER_USE_ROOT / "api" / "health_routes.py"
    fake_pyautogui = types.ModuleType("pyautogui")
    fake_pyautogui.size = lambda: (1920, 1080)
    fake_services = types.ModuleType("services")
    fake_input_controller = types.ModuleType("services.input_controller")
    fake_input_controller.get_input_backend_status = lambda: {
        "mouse_available": True,
        "keyboard_available": True,
        "native_backend": "test",
        "pyautogui_available": True,
    }
    fake_services.input_controller = fake_input_controller

    spec = importlib.util.spec_from_file_location("computer_use_health_routes_test", path)
    if spec is None or spec.loader is None:
        raise AssertionError(f"Unable to load module spec from {path}")
    module = importlib.util.module_from_spec(spec)
    saved = {
        name: sys.modules.get(name)
        for name in ("pyautogui", "services", "services.input_controller")
    }
    sys.modules["pyautogui"] = fake_pyautogui
    sys.modules["services"] = fake_services
    sys.modules["services.input_controller"] = fake_input_controller
    try:
        spec.loader.exec_module(module)
    finally:
        for name, previous in saved.items():
            if previous is None:
                sys.modules.pop(name, None)
            else:
                sys.modules[name] = previous
    return module


if FASTAPI_AVAILABLE:
    health_routes = load_health_routes()


@unittest.skipUnless(FASTAPI_AVAILABLE, "FastAPI is not installed")
class ComputerUseHealthTests(unittest.TestCase):
    def test_router_exposes_only_the_standard_health_path(self):
        self.assertEqual(
            [route.path for route in health_routes.router.routes],
            ["/health"],
        )

    def test_health_probes_without_emitting_input(self):
        with (
            mock.patch.object(health_routes.pyautogui, "size", return_value=(1920, 1080)),
            mock.patch.object(
                health_routes,
                "get_input_backend_status",
                return_value={
                    "mouse_available": True,
                    "keyboard_available": True,
                    "native_backend": "test",
                    "pyautogui_available": True,
                },
            ),
        ):
            response = health_routes.health()

        self.assertIsInstance(response, JSONResponse)
        self.assertEqual(response.status_code, 200)
        self.assertNotIn("click", response.body.decode("utf-8").lower())

    def test_health_reports_probe_failure_as_not_ready(self):
        with (
            mock.patch.object(health_routes.pyautogui, "size", return_value=(1920, 1080)),
            mock.patch.object(
                health_routes,
                "get_input_backend_status",
                side_effect=RuntimeError("backend failed"),
            ),
        ):
            response = health_routes.health()

        self.assertEqual(response.status_code, 503)
        self.assertIn('"status":"not_ready"', response.body.decode("utf-8"))


class ComputerUseStaticHealthContractTests(unittest.TestCase):
    def test_screen_dimensions_route_has_no_source_field(self):
        source = (COMPUTER_USE_ROOT / "api" / "screenshot_routes.py").read_text(
            encoding="utf-8"
        )

        self.assertNotIn('"source"', source)

    def test_startup_uses_one_uvicorn_process(self):
        for filename in ("launcher.py", "run_server.py"):
            source = (COMPUTER_USE_ROOT / filename).read_text(encoding="utf-8")
            with self.subTest(filename=filename):
                self.assertNotIn("workers=", source)


if __name__ == "__main__":
    unittest.main()
