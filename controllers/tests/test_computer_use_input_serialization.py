import importlib.util
import sys
import threading
import time
import unittest
from pathlib import Path


REPO_ROOT = Path(__file__).resolve().parents[1]
COMPUTER_USE_ROOT = REPO_ROOT / "computer_controller" / "legacy"
if str(COMPUTER_USE_ROOT) not in sys.path:
    sys.path.insert(0, str(COMPUTER_USE_ROOT))


def load_input_controller():
    path = COMPUTER_USE_ROOT / "services" / "input_controller.py"
    spec = importlib.util.spec_from_file_location(
        "computer_use_input_controller_test",
        path,
    )
    if spec is None or spec.loader is None:
        raise AssertionError(f"Unable to load module spec from {path}")
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


physical_input_lock = load_input_controller().physical_input_lock


class PhysicalInputSerializationTests(unittest.TestCase):
    def test_two_threads_cannot_overlap_input_sections(self):
        active = 0
        maximum_active = 0
        state_lock = threading.Lock()
        start = threading.Barrier(3)

        def worker():
            nonlocal active, maximum_active
            start.wait()
            with physical_input_lock():
                with state_lock:
                    active += 1
                    maximum_active = max(maximum_active, active)
                time.sleep(0.03)
                with state_lock:
                    active -= 1

        threads = [threading.Thread(target=worker) for _ in range(2)]
        for thread in threads:
            thread.start()
        start.wait()
        for thread in threads:
            thread.join(timeout=2)

        self.assertTrue(all(not thread.is_alive() for thread in threads))
        self.assertEqual(maximum_active, 1)

    def test_mouse_and_keyboard_routes_use_the_shared_lock(self):
        for relative_path in ("api/mouse_routes.py", "api/keyboard_routes.py"):
            source = (COMPUTER_USE_ROOT / relative_path).read_text(encoding="utf-8")
            with self.subTest(path=relative_path):
                self.assertIn("physical_input_lock", source)


if __name__ == "__main__":
    unittest.main()
