import unittest
from pathlib import Path


REPO_ROOT = Path(__file__).resolve().parents[1]
COMPUTER_USE_ROOT = REPO_ROOT / "computer_controller" / "legacy"


class ComputerUseRouteRemovalTests(unittest.TestCase):
    def test_bounding_box_and_parser_routes_are_removed(self):
        screenshot_routes = (COMPUTER_USE_ROOT / "api" / "screenshot_routes.py").read_text(
            encoding="utf-8"
        )
        mouse_routes = (COMPUTER_USE_ROOT / "api" / "mouse_routes.py").read_text(
            encoding="utf-8"
        )

        self.assertNotIn('"/convertBoundingBox"', screenshot_routes)
        for path in (
            '"/clickBoundingBox"',
            '"/clickElement"',
            '"/doubleClickElement"',
            '"/dragBoundingBox"',
        ):
            with self.subTest(path=path):
                self.assertNotIn(path, mouse_routes)

        for retained_path in (
            '"/moveTo"',
            '"/leftClick"',
            '"/rightClick"',
            '"/doubleClick"',
            '"/drag"',
            '"/scroll"',
        ):
            with self.subTest(path=retained_path):
                self.assertIn(retained_path, mouse_routes)

    def test_removed_models_and_parser_state_are_absent(self):
        schemas = (COMPUTER_USE_ROOT / "models" / "schemas.py").read_text(
            encoding="utf-8"
        )
        screenshot_service = (
            COMPUTER_USE_ROOT / "services" / "screenshot_service.py"
        ).read_text(encoding="utf-8")

        for removed_model in (
            "BoundingBoxRequest",
            "ParsedElementRequest",
            "DragBoundingBoxRequest",
            "ClickTestRequest",
        ):
            with self.subTest(model=removed_model):
                self.assertNotIn(removed_model, schemas)
        self.assertNotIn("last_screenshot_analysis", screenshot_service)
        self.assertFalse((COMPUTER_USE_ROOT / "services" / "coordinate_service.py").exists())

    def test_production_test_input_routes_are_removed(self):
        main = (COMPUTER_USE_ROOT / "main.py").read_text(encoding="utf-8")
        debug_routes = (COMPUTER_USE_ROOT / "api" / "debug_routes.py").read_text(
            encoding="utf-8"
        )

        self.assertNotIn('@app.get("/test")', main)
        self.assertNotIn('@app.post("/test-mouse")', main)
        self.assertNotIn('"/health"', debug_routes)
        self.assertNotIn('"/testClick"', debug_routes)

    def test_no_actions_endpoint_is_added(self):
        route_sources = "\n".join(
            path.read_text(encoding="utf-8")
            for path in (COMPUTER_USE_ROOT / "api").glob("*.py")
        )

        self.assertNotIn('"/actions"', route_sources)

    def test_health_route_uses_the_standard_service_path(self):
        main = (COMPUTER_USE_ROOT / "main.py").read_text(encoding="utf-8")
        health_routes = (
            COMPUTER_USE_ROOT / "api" / "health_routes.py"
        ).read_text(encoding="utf-8")

        self.assertIn('"health": "/health"', main)
        self.assertIn('@router.get("")', health_routes)
        self.assertNotIn('@router.get("/live")', health_routes)
        self.assertNotIn('@router.get("/ready")', health_routes)


if __name__ == "__main__":
    unittest.main()
