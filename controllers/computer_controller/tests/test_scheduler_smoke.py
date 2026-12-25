import unittest

from computer_controller.scripts.smoke_scheduler import run_smoke


class SchedulerSmokeTests(unittest.TestCase):
    def test_gui_free_scheduler_smoke(self):
        output = []
        checks = run_smoke(output.append)
        self.assertEqual(len(checks), 7)
        self.assertEqual(output[-1], "Scheduler smoke passed: 7 checks")


if __name__ == "__main__":
    unittest.main()
