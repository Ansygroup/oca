import sys
import unittest
from pathlib import Path


REPO_ROOT = Path(__file__).resolve().parents[1]
COMPUTER_USE_ROOT = REPO_ROOT / "computer_controller" / "legacy"

if str(COMPUTER_USE_ROOT) not in sys.path:
    sys.path.insert(0, str(COMPUTER_USE_ROOT))


from core import runtime as computer_runtime
from core.runtime import (
    build_desktop_subprocess_env,
    parse_env_flag,
    resolve_log_file,
    should_hide_console,
)


class ParseEnvFlagTests(unittest.TestCase):
    def test_truthy_values(self):
        for value in ("1", "true", "TRUE", "yes", "on"):
            with self.subTest(value=value):
                self.assertTrue(parse_env_flag(value, default=False))

    def test_falsey_values(self):
        for value in ("0", "false", "FALSE", "no", "off", ""):
            with self.subTest(value=value):
                self.assertFalse(parse_env_flag(value, default=True))

    def test_none_uses_default(self):
        self.assertTrue(parse_env_flag(None, default=True))
        self.assertFalse(parse_env_flag(None, default=False))


class ShouldHideConsoleTests(unittest.TestCase):
    def test_enabled_only_for_windows(self):
        env = {"COMPUTER_USE_HIDE_CONSOLE": "true"}
        self.assertTrue(should_hide_console(platform_name="Windows", env=env))
        self.assertFalse(should_hide_console(platform_name="Linux", env=env))

    def test_defaults_to_disabled(self):
        self.assertFalse(should_hide_console(platform_name="Windows", env={}))


class ResolveLogFileTests(unittest.TestCase):
    def test_uses_logs_directory_in_cwd(self):
        base_dir = Path("/tmp/noca-services")
        self.assertEqual(
            resolve_log_file(base_dir=base_dir),
            base_dir / "logs" / "computer_use.log",
        )


class DesktopSubprocessEnvTests(unittest.TestCase):
    def test_restores_original_ld_library_path_for_system_gui_tools(self):
        env = {
            "DISPLAY": ":1",
            "XAUTHORITY": "/run/user/2524/gdm/Xauthority",
            "LD_LIBRARY_PATH": "/tmp/_MEI123:/usr/lib",
            "LD_LIBRARY_PATH_ORIG": "/usr/local/lib",
        }

        subprocess_env = build_desktop_subprocess_env(
            env=env,
            display=":1",
            xauthority="/run/user/2524/gdm/Xauthority",
        )

        self.assertEqual(subprocess_env["LD_LIBRARY_PATH"], "/usr/local/lib")
        self.assertEqual(subprocess_env["DISPLAY"], ":1")
        self.assertEqual(
            subprocess_env["XAUTHORITY"], "/run/user/2524/gdm/Xauthority"
        )

    def test_removes_pyinstaller_ld_library_path_when_original_was_empty(self):
        env = {
            "DISPLAY": ":1",
            "XAUTHORITY": "/run/user/2524/gdm/Xauthority",
            "LD_LIBRARY_PATH": "/tmp/_MEI123",
            "LD_LIBRARY_PATH_ORIG": "",
        }

        subprocess_env = build_desktop_subprocess_env(
            env=env,
            display=":1",
            xauthority="/run/user/2524/gdm/Xauthority",
        )

        self.assertNotIn("LD_LIBRARY_PATH", subprocess_env)

    def test_removes_nested_pyinstaller_library_paths_when_original_is_absent(self):
        previous_meipass = getattr(computer_runtime.sys, "_MEIPASS", None)
        computer_runtime.sys._MEIPASS = "/tmp/_MEI123"
        try:
            env = {
                "DISPLAY": ":1",
                "XAUTHORITY": "/run/user/2524/gdm/Xauthority",
                "LD_LIBRARY_PATH": "/tmp/_MEI123:/tmp/_MEI123/lib:/usr/lib",
            }

            subprocess_env = build_desktop_subprocess_env(
                env=env,
                display=":1",
                xauthority="/run/user/2524/gdm/Xauthority",
            )

            self.assertEqual(subprocess_env["LD_LIBRARY_PATH"], "/usr/lib")
        finally:
            if previous_meipass is None:
                delattr(computer_runtime.sys, "_MEIPASS")
            else:
                computer_runtime.sys._MEIPASS = previous_meipass

    def test_ld_library_path_cleanup_uses_posix_separator_on_windows_hosts(self):
        previous_meipass = getattr(computer_runtime.sys, "_MEIPASS", None)
        previous_pathsep = computer_runtime.os.pathsep
        computer_runtime.sys._MEIPASS = "/tmp/_MEI123"
        computer_runtime.os.pathsep = ";"
        try:
            subprocess_env = build_desktop_subprocess_env(
                env={
                    "LD_LIBRARY_PATH": "/tmp/_MEI123:/tmp/_MEI123/lib:/usr/lib",
                }
            )

            self.assertEqual(subprocess_env["LD_LIBRARY_PATH"], "/usr/lib")
        finally:
            computer_runtime.os.pathsep = previous_pathsep
            if previous_meipass is None:
                delattr(computer_runtime.sys, "_MEIPASS")
            else:
                computer_runtime.sys._MEIPASS = previous_meipass


class ScreenshotServiceRuntimeTests(unittest.TestCase):
    def test_linux_screenshot_commands_use_desktop_subprocess_env(self):
        screenshot_service = (
            COMPUTER_USE_ROOT / "services" / "screenshot_service.py"
        ).read_text(encoding="utf-8")

        self.assertIn("build_desktop_subprocess_env", screenshot_service)
        self.assertIn(
            "env = build_desktop_subprocess_env(",
            screenshot_service,
        )


if __name__ == "__main__":
    unittest.main()
