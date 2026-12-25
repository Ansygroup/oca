import unittest

from computer_controller.contracts.execution import PreconditionStatus
from computer_controller.contracts.testing.visual_conformance import (
    VisualConformanceScenario,
)
from computer_controller.platforms.windows.native import WindowsVisualNative
from computer_controller.platforms.windows.visual import WindowsVisualAdapter
from computer_controller.tests.test_windows_visual_adapter import (
    FakeInputExecutor,
    FakeScheduler,
    FakeWindowsApi,
    windows_fixture,
)


class WindowsVisualKeyboardPreconditionTests(unittest.TestCase):
    @staticmethod
    def adapter():
        api = FakeWindowsApi()
        return api, WindowsVisualAdapter(
            native=WindowsVisualNative(api=api),
            scheduler=FakeScheduler(),
            input_executor=FakeInputExecutor(
                api,
                VisualConformanceScenario.HAPPY_PATH,
            ),
        )

    def test_missing_required_focus_precondition_is_generic_failure(self):
        fixture = windows_fixture()
        request = fixture.keyboard.model_copy(
            update={"preconditions": list(fixture.pointer.preconditions)}
        )
        api, adapter = self.adapter()

        result = adapter.dispatch_keyboard(request)

        self.assertFalse(result.call_started)
        self.assertFalse(result.focus_owner_precheck_passed)
        self.assertEqual(result.native_error_category, "precondition_failed")
        self.assertEqual(api.mutations, [])

    def test_unrelated_required_failure_does_not_relabel_passing_focus(self):
        fixture = windows_fixture()
        failed_geometry = fixture.pointer.preconditions[0].model_copy(
            update={
                "status": PreconditionStatus.FAILED,
                "failure_code": "synthetic_geometry_failure",
            }
        )
        request = fixture.keyboard.model_copy(
            update={
                "preconditions": [
                    fixture.keyboard.preconditions[0],
                    failed_geometry,
                ]
            }
        )
        api, adapter = self.adapter()

        result = adapter.dispatch_keyboard(request)

        self.assertFalse(result.call_started)
        self.assertTrue(result.focus_owner_precheck_passed)
        self.assertEqual(result.native_error_category, "precondition_failed")
        self.assertEqual(api.mutations, [])


if __name__ == "__main__":
    unittest.main()
