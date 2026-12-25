import importlib.util
import logging
import sys
import unittest
from pathlib import Path
from unittest import mock


REPO_ROOT = Path(__file__).resolve().parents[1]
COMPUTER_USE_ROOT = REPO_ROOT / "computer_controller" / "legacy"
CLIPBOARD_SERVICE = COMPUTER_USE_ROOT / "services" / "clipboard_service.py"
if str(COMPUTER_USE_ROOT) not in sys.path:
    sys.path.insert(0, str(COMPUTER_USE_ROOT))


def load_clipboard_service():
    spec = importlib.util.spec_from_file_location(
        "computer_use_clipboard_service_test",
        CLIPBOARD_SERVICE,
    )
    if spec is None or spec.loader is None:
        raise AssertionError(f"Unable to load module spec from {CLIPBOARD_SERVICE}")
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


clipboard_service = load_clipboard_service()


class ClipboardServiceTests(unittest.TestCase):
    def test_linux_read_and_write_use_current_clipboard_without_storage(self):
        read_result = mock.Mock(returncode=0, stdout="hello".encode(), stderr=b"")
        write_result = mock.Mock(returncode=0, stdout=b"", stderr=b"")

        with (
            mock.patch.object(clipboard_service.platform, "system", return_value="Linux"),
            mock.patch.object(clipboard_service.shutil, "which", side_effect=lambda name: "/usr/bin/xclip" if name == "xclip" else None),
            mock.patch.object(
                clipboard_service.subprocess,
                "run",
                side_effect=[read_result, write_result],
            ) as run,
        ):
            self.assertEqual(clipboard_service.read_clipboard_text(), "hello")
            clipboard_service.write_clipboard_text("world")

        self.assertEqual(run.call_count, 2)
        self.assertEqual(run.call_args_list[1].kwargs["input"], b"world")

    def test_unavailable_linux_backend_is_explicit(self):
        with (
            mock.patch.object(clipboard_service.platform, "system", return_value="Linux"),
            mock.patch.object(clipboard_service.shutil, "which", return_value=None),
        ):
            with self.assertRaises(clipboard_service.ClipboardUnavailableError):
                clipboard_service.read_clipboard_text()

    def test_clipboard_content_is_not_logged(self):
        secret = "clipboard-secret-value"
        result = mock.Mock(returncode=1, stdout=b"", stderr=secret.encode())

        with (
            mock.patch.object(clipboard_service.platform, "system", return_value="Darwin"),
            mock.patch.object(clipboard_service.subprocess, "run", return_value=result),
            self.assertLogs(clipboard_service.logger, level=logging.WARNING) as logs,
        ):
            with self.assertRaises(clipboard_service.ClipboardOperationError):
                clipboard_service.write_clipboard_text(secret)

        self.assertNotIn(secret, "\n".join(logs.output))


if __name__ == "__main__":
    unittest.main()
