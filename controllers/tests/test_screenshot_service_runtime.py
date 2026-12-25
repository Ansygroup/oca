import asyncio
import base64
import concurrent.futures
import importlib.util
import os
import sys
import tempfile
import types
import unittest
from pathlib import Path
from unittest import mock


REPO_ROOT = Path(__file__).resolve().parents[1]
COMPUTER_USE_ROOT = REPO_ROOT / "computer_controller" / "legacy"
SCREENSHOT_SERVICE = COMPUTER_USE_ROOT / "services" / "screenshot_service.py"
COMPUTER_USE_LIFESPAN = COMPUTER_USE_ROOT / "core" / "lifespan.py"

if str(COMPUTER_USE_ROOT) not in sys.path:
    sys.path.insert(0, str(COMPUTER_USE_ROOT))


def load_screenshot_service():
    fake_pyautogui = types.SimpleNamespace(screenshot=lambda: FakeScreenshot())
    fake_pil = types.ModuleType("PIL")
    fake_image = types.SimpleNamespace(
        open=lambda _: FakeScreenshot(),
        DecompressionBombWarning=Warning,
    )
    fake_pil.Image = fake_image
    fake_pil.UnidentifiedImageError = ValueError
    spec = importlib.util.spec_from_file_location(
        "screenshot_service_runtime",
        SCREENSHOT_SERVICE,
    )
    if spec is None or spec.loader is None:
        raise AssertionError(f"Unable to load module spec from {SCREENSHOT_SERVICE}")

    module = importlib.util.module_from_spec(spec)
    with mock.patch.dict(
        sys.modules,
        {"pyautogui": fake_pyautogui, "PIL": fake_pil, "PIL.Image": fake_image},
    ):
        spec.loader.exec_module(module)
    return module


class FakeScreenshot:
    def save(self, target, format=None):
        if hasattr(target, "write"):
            target.write(b"fake-png")
        else:
            Path(target).write_bytes(b"fake-png")


class ScreenshotServiceRuntimeTests(unittest.TestCase):
    def assert_capture_result(self, screenshot_service, result):
        self.assertEqual(
            set(result), {"status", "screenshot", "screenshot_id"}
        )
        self.assertEqual(result["status"], "success")
        self.assertEqual(
            result["screenshot"], base64.b64encode(b"fake-png").decode("utf-8")
        )
        self.assertRegex(result["screenshot_id"], r"^shot_[0-9a-f]{32}$")
        self.assertEqual(
            screenshot_service._screenshot_store.get(result["screenshot_id"]),
            b"fake-png",
        )

    def test_capture_screenshot_returns_base64_image_and_temporary_id(self):
        screenshot_service = load_screenshot_service()
        self.addCleanup(screenshot_service.shutdown_screenshot_store)
        original_cwd = Path.cwd()

        with tempfile.TemporaryDirectory() as temp_dir:
            try:
                os.chdir(temp_dir)
                with (
                    mock.patch.object(
                        screenshot_service.platform, "system", return_value="Darwin"
                    ),
                    mock.patch.object(
                        screenshot_service.pyautogui,
                        "screenshot",
                        return_value=FakeScreenshot(),
                    ),
                ):
                    result = asyncio.run(screenshot_service.capture_screenshot())
            finally:
                os.chdir(original_cwd)

        self.assert_capture_result(screenshot_service, result)

    def test_screenshot_service_has_no_nvcf_or_omniparser_parse_call(self):
        screenshot_contents = SCREENSHOT_SERVICE.read_text(encoding="utf-8")
        lifespan_contents = COMPUTER_USE_LIFESPAN.read_text(encoding="utf-8")

        for removed_marker in (
            "NVCF_API_KEY",
            "PARSE_SCREENSHOT_URL",
            "get_parse_client",
            "parse_client.post",
            "omni_parser",
            "parsed_content_list",
        ):
            with self.subTest(marker=removed_marker):
                self.assertNotIn(removed_marker, screenshot_contents)

        self.assertNotIn("parse_screenshot", lifespan_contents)
        self.assertNotIn("httpx.AsyncClient", lifespan_contents)

    def test_store_keeps_exactly_the_newest_128_screenshots(self):
        screenshot_service = load_screenshot_service()
        with tempfile.TemporaryDirectory() as temp_dir:
            root = Path(temp_dir) / "screenshots"
            store = screenshot_service.ScreenshotStore(root_dir=root)
            ids = [store.put(f"png-{index}".encode()) for index in range(129)]

            self.assertEqual(store.retained_count, 128)
            self.assertEqual(len(tuple(root.glob("*.png"))), 128)
            with self.assertRaises(screenshot_service.ScreenshotNotFoundError):
                store.get(ids[0])
            self.assertEqual(store.get(ids[1]), b"png-1")
            self.assertEqual(store.get(ids[-1]), b"png-128")

            store.close()
            self.assertEqual(store.retained_count, 0)
            self.assertEqual(tuple(root.glob("*.png")), ())
            store.close()

    def test_store_evicts_oldest_screenshots_at_total_byte_limit(self):
        screenshot_service = load_screenshot_service()
        with tempfile.TemporaryDirectory() as temp_dir:
            root = Path(temp_dir) / "screenshots"
            store = screenshot_service.ScreenshotStore(
                max_items=10,
                max_total_bytes=10,
                root_dir=root,
            )
            first_id = store.put(b"aaaa")
            second_id = store.put(b"bbbb")
            third_id = store.put(b"cccc")

            self.assertEqual(store.retained_count, 2)
            self.assertEqual(len(tuple(root.glob("*.png"))), 2)
            self.assertEqual(
                sum(path.stat().st_size for path in root.glob("*.png")),
                8,
            )
            with self.assertRaises(screenshot_service.ScreenshotNotFoundError):
                store.get(first_id)
            self.assertEqual(store.get(second_id), b"bbbb")
            self.assertEqual(store.get(third_id), b"cccc")

            fourth_id = store.put(b"d" * 9)

            self.assertEqual(store.retained_count, 1)
            self.assertEqual(
                sum(path.stat().st_size for path in root.glob("*.png")),
                9,
            )
            self.assertEqual(store.get(fourth_id), b"d" * 9)
            with self.assertRaises(screenshot_service.ScreenshotNotFoundError):
                store.get(second_id)
            with self.assertRaises(screenshot_service.ScreenshotNotFoundError):
                store.get(third_id)

            store.close()
            self.assertEqual(tuple(root.glob("*.png")), ())

    def test_store_still_rejects_oversized_single_screenshot(self):
        screenshot_service = load_screenshot_service()
        with tempfile.TemporaryDirectory() as temp_dir:
            root = Path(temp_dir) / "screenshots"
            store = screenshot_service.ScreenshotStore(root_dir=root)

            with mock.patch.object(
                screenshot_service,
                "MAX_SINGLE_SCREENSHOT_BYTES",
                3,
            ):
                with self.assertRaisesRegex(ValueError, "too large to retain"):
                    store.put(b"four")

            self.assertEqual(store.retained_count, 0)
            self.assertFalse(root.exists())
            store.close()

    def test_store_is_bounded_under_concurrent_captures(self):
        screenshot_service = load_screenshot_service()
        with tempfile.TemporaryDirectory() as temp_dir:
            root = Path(temp_dir) / "screenshots"
            store = screenshot_service.ScreenshotStore(max_items=16, root_dir=root)
            with concurrent.futures.ThreadPoolExecutor(max_workers=12) as executor:
                ids = list(
                    executor.map(
                        lambda index: store.put(f"png-{index}".encode()),
                        range(100),
                    )
                )

            retained = 0
            for screenshot_id in ids:
                try:
                    store.get(screenshot_id)
                except screenshot_service.ScreenshotNotFoundError:
                    pass
                else:
                    retained += 1

            self.assertEqual(len(set(ids)), 100)
            self.assertEqual(retained, 16)
            self.assertEqual(store.retained_count, 16)
            self.assertEqual(len(tuple(root.glob("*.png"))), 16)
            store.close()

    def test_store_deletes_its_temporary_directory_on_close(self):
        screenshot_service = load_screenshot_service()
        store = screenshot_service.ScreenshotStore(max_items=2)
        screenshot_id = store.put(b"temporary-png")
        root = store._root

        self.assertTrue(root.is_dir())
        self.assertEqual(store.get(screenshot_id), b"temporary-png")

        store.close()
        self.assertFalse(root.exists())
        store.close()

    def test_capture_contract_uses_screenshot_id_not_state_id(self):
        screenshot_contents = SCREENSHOT_SERVICE.read_text(encoding="utf-8")
        lifespan_contents = COMPUTER_USE_LIFESPAN.read_text(encoding="utf-8")

        self.assertNotIn("state_id", screenshot_contents)
        self.assertNotIn("last_screenshot_analysis", screenshot_contents)
        self.assertIn("MAX_RETAINED_SCREENSHOTS = 128", screenshot_contents)
        self.assertIn("shutdown_screenshot_store()", lifespan_contents)


if __name__ == "__main__":
    unittest.main()
