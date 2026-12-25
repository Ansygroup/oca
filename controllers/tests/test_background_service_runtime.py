import importlib.util
import os
import socket
import subprocess
import tempfile
import unittest
from pathlib import Path


REPO_ROOT = Path(__file__).resolve().parents[1]
RUN_EXECUTABLES_BAT = REPO_ROOT / "run_executables.bat"
RUN_EXECUTABLES_SH = REPO_ROOT / "run_executables.sh"
HOST_SETUP_SH = REPO_ROOT / "noca-host-setup.sh"
BROWSER_PERSISTENT_LAUNCHER = REPO_ROOT / "browser_controller" / "launch-persistent-chromium.sh"
BROWSER_LAUNCHER = REPO_ROOT / "browser_controller" / "launcher.py"
BROWSER_SERVICE = REPO_ROOT / "browser_controller" / "services" / "browser_controller.py"
CHROMIUM_INSTALLER_PS1 = REPO_ROOT / "install-noca-chromium.ps1"
TERMINAL_LAUNCHER = REPO_ROOT / "terminal_controller" / "launcher.py"
START_SH = REPO_ROOT / "start.sh"
START_BAT = REPO_ROOT / "start.bat"
STOP_SH = REPO_ROOT / "stop.sh"
README_SSH = REPO_ROOT / "README_SSH.md"


def load_module(module_name: str, module_path: Path):
    spec = importlib.util.spec_from_file_location(module_name, module_path)
    if spec is None or spec.loader is None:
        raise AssertionError(f"Unable to load module spec from {module_path}")

    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


class BrowserRuntimeTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.runtime = load_module(
            "browser_service_runtime",
            REPO_ROOT / "browser_controller" / "core" / "runtime.py",
        )

    def test_background_mode_uses_browser_hide_flag(self):
        env = {"BROWSER_USE_HIDE_CONSOLE": "1"}
        self.assertTrue(
            self.runtime.should_hide_console(platform_name="Windows", env=env)
        )
        self.assertFalse(
            self.runtime.should_hide_console(platform_name="Linux", env=env)
        )

    def test_browser_logs_use_browser_service_name(self):
        base_dir = Path("/tmp/noca-services")
        self.assertEqual(
            self.runtime.resolve_log_file(base_dir=base_dir),
            base_dir / "logs" / "browser_controller.log",
        )


class TerminalRuntimeTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.runtime = load_module(
            "terminal_use_runtime",
            REPO_ROOT / "terminal_controller" / "core" / "runtime.py",
        )

    def test_background_mode_uses_terminal_hide_flag(self):
        env = {"TERMINAL_USE_HIDE_CONSOLE": "1"}
        self.assertTrue(
            self.runtime.should_hide_console(platform_name="Windows", env=env)
        )
        self.assertFalse(
            self.runtime.should_hide_console(platform_name="Linux", env=env)
        )

    def test_terminal_logs_use_terminal_service_name(self):
        base_dir = Path("/tmp/noca-services")
        self.assertEqual(
            self.runtime.resolve_log_file(base_dir=base_dir),
            base_dir / "logs" / "terminal_controller.log",
        )


class SourceStartupDocumentationTests(unittest.TestCase):
    def test_readme_ssh_manual_source_commands_use_actual_entrypoints(self):
        readme_contents = README_SSH.read_text(encoding="utf-8")

        self.assertIn(
            "cd browser_controller && exec ../venv/bin/python launcher.py",
            readme_contents,
        )
        self.assertIn(
            "exec venv/bin/python -m computer_controller.run_server",
            readme_contents,
        )
        self.assertIn(
            "cd terminal_controller && exec ../venv/bin/python run_server.py",
            readme_contents,
        )
        self.assertNotIn(
            "cd computer_controller && exec ../venv/bin/python launcher.py",
            readme_contents,
        )
        self.assertNotIn(
            "cd terminal_controller && exec ../venv/bin/python launcher.py",
            readme_contents,
        )

    def test_start_sh_uses_pgrep_for_service_process_check(self):
        start_contents = START_SH.read_text(encoding="utf-8")

        self.assertIn(
            'pgrep -af "browser_controller|computer_controller|terminal_controller"',
            start_contents,
        )
        self.assertNotIn(
            'ps aux | grep -E "browser_controller|computer_controller|terminal_controller"',
            start_contents,
        )

    def test_stop_sh_matches_run_server_and_launcher_entrypoints(self):
        stop_contents = STOP_SH.read_text(encoding="utf-8")

        pattern = 'python.*$service_dir.*(run_server|launcher\\\\.py)'
        self.assertEqual(stop_contents.count(pattern), 2)
        self.assertNotIn('python.*$service_dir.*run_server"', stop_contents)


class ExecutableRunnerTests(unittest.TestCase):
    def test_packaged_runners_require_tls_certificate_and_key(self):
        linux_runner = RUN_EXECUTABLES_SH.read_text(encoding="utf-8")
        windows_runner = RUN_EXECUTABLES_BAT.read_text(encoding="utf-8")

        self.assertIn('SERVICE_TLS_SCHEME="https"', linux_runner)
        self.assertIn(
            'if [ -z "$NOCA_SERVICE_TLS_CERT_FILE" ] || [ -z "$NOCA_SERVICE_TLS_KEY_FILE" ]; then',
            linux_runner,
        )
        self.assertIn('set "SERVICE_TLS_SCHEME=https"', windows_runner)
        self.assertIn('if "%NOCA_SERVICE_TLS_CERT_FILE%"=="" (', windows_runner)
        self.assertIn('if "%NOCA_SERVICE_TLS_KEY_FILE%"=="" (', windows_runner)

    def test_run_executables_enables_hidden_mode_for_browser_and_terminal(self):
        runner_contents = RUN_EXECUTABLES_BAT.read_text(encoding="utf-8")

        for marker in (
            'set "BROWSER_USE_HIDE_CONSOLE=1"',
            'set "TERMINAL_USE_HIDE_CONSOLE=1"',
        ):
            with self.subTest(marker=marker):
                self.assertIn(marker, runner_contents)

    def test_linux_run_executables_defaults_to_background_mode(self):
        runner_contents = RUN_EXECUTABLES_SH.read_text(encoding="utf-8")

        self.assertIn(
            'START_MODE="${NOCA_EXECUTABLE_START_MODE:-${NOCA_START_MODE:-background}}"',
            runner_contents,
        )
        self.assertIn('if [ "$START_MODE" = "background" ]; then', runner_contents)

    def test_linux_run_executables_writes_background_logs_and_pid_files(self):
        runner_contents = RUN_EXECUTABLES_SH.read_text(encoding="utf-8")

        self.assertIn('NOCA_SERVICE_AUTH_TOKEN_FILE="${NOCA_SERVICE_AUTH_TOKEN_FILE:-$SCRIPT_DIR/service-auth-token}"', runner_contents)
        self.assertIn('nohup env DISPLAY="$DISPLAY" XAUTHORITY="$XAUTHORITY" NOCA_SERVICE_AUTH_TOKEN_FILE="$NOCA_SERVICE_AUTH_TOKEN_FILE"', runner_contents)
        self.assertIn('> "$SCRIPT_DIR/logs/${service_key}.log" 2>&1 &', runner_contents)
        self.assertIn('echo $! > "$SCRIPT_DIR/logs/${service_key}.pid"', runner_contents)
        self.assertIn(
            'start_service "Browser Controller" "$SCRIPT_DIR/$BROWSER_EXEC" "browser_controller" 8001',
            runner_contents,
        )

    def test_linux_run_executables_stops_existing_services_before_starting(self):
        runner_contents = RUN_EXECUTABLES_SH.read_text(encoding="utf-8")

        self.assertIn("stop_existing_service()", runner_contents)
        for service_name, exec_var, service_key, port in (
            ("Browser Controller", "$SCRIPT_DIR/$BROWSER_EXEC", "browser_controller", 8001),
            ("Computer Controller", "$SCRIPT_DIR/$COMPUTER_EXEC", "computer_controller", 8000),
            ("Terminal Controller", "$SCRIPT_DIR/$TERMINAL_EXEC", "terminal_controller", 8002),
        ):
            stop_call = (
                f'stop_existing_service "{service_name}" "{exec_var}" '
                f'"{service_key}" {port}'
            )
            start_call = (
                f'start_service "{service_name}" "{exec_var}" '
                f'"{service_key}" {port}'
            )
            with self.subTest(service_key=service_key):
                self.assertIn(stop_call, runner_contents)
                self.assertIn(start_call, runner_contents)
                self.assertLess(
                    runner_contents.index(stop_call),
                    runner_contents.index(start_call),
                )

    def test_linux_run_executables_terminal_mode_xdotool_search_has_timeout(self):
        runner_contents = RUN_EXECUTABLES_SH.read_text(encoding="utf-8")

        self.assertIn('timeout 5s xdotool search --sync --name "$service_name"', runner_contents)

    def test_linux_run_executables_ensures_screenshot_tool_before_services(self):
        runner_contents = RUN_EXECUTABLES_SH.read_text(encoding="utf-8")

        ensure_index = runner_contents.find("ensure_screenshot_tool")
        start_index = runner_contents.find("Starting services...")

        self.assertGreaterEqual(ensure_index, 0)
        self.assertGreaterEqual(start_index, 0)
        self.assertLess(ensure_index, start_index)
        self.assertIn("xfce4-screenshooter", runner_contents)
        self.assertIn("scrot import xfce4-screenshooter gnome-screenshot maim", runner_contents)

    def test_linux_run_executables_verifies_host_dependencies_before_chromium(self):
        runner_contents = RUN_EXECUTABLES_SH.read_text(encoding="utf-8")

        verify_call_index = runner_contents.find("verify_linux_runtime_prerequisites")
        chromium_start_index = runner_contents.find("Starting persistent Chromium")

        self.assertGreaterEqual(verify_call_index, 0)
        self.assertGreaterEqual(chromium_start_index, 0)
        self.assertLess(verify_call_index, chromium_start_index)

        for marker in (
            "sudo -E ./noca-host-setup.sh",
            "Missing Chrome/Chromium executable",
            "Missing screenshot tool",
            "CDP readiness tool",
            "port inspection tool",
            "/snap/bin/chromium",
        ):
            with self.subTest(marker=marker):
                self.assertIn(marker, runner_contents)

        for forbidden in (
            "apt-get",
            "dnf install",
            "yum install",
            "NOCA_SUDO_PASSWORD",
            "install_linux_packages",
            "run_privileged",
        ):
            with self.subTest(forbidden=forbidden):
                self.assertNotIn(forbidden, runner_contents)

    def test_linux_host_setup_installs_prerequisites_with_root_check(self):
        setup_contents = HOST_SETUP_SH.read_text(encoding="utf-8")

        self.assertIn("must be run as root", setup_contents)
        self.assertIn("sudo -E ./noca-host-setup.sh", setup_contents)

        for marker in (
            "apt-get install -y",
            "dnf install -y",
            "yum install -y",
            "chromium",
            "chromium-browser",
            "libnss3",
            "x11-utils",
            "x11-xserver-utils",
            "xorg-x11-utils",
            "xorg-x11-server-utils",
            "dbus-x11",
            "xfce4-screenshooter",
            "gnome-screenshot",
            "scrot",
            "imagemagick",
            "ImageMagick",
            "wmctrl",
            "xdotool",
            "apt_package_installable",
            "Candidate:",
            "libasound2t64",
            "enable_desktop_accessibility",
            'desktop_user="${SUDO_USER:-}"',
            "dbus-run-session",
            "gsettings set org.gnome.desktop.interface toolkit-accessibility true",
        ):
            with self.subTest(marker=marker):
                self.assertIn(marker, setup_contents)

    def test_linux_run_executables_configures_display_before_persistent_chromium(self):
        runner_contents = RUN_EXECUTABLES_SH.read_text(encoding="utf-8")

        configure_call_index = runner_contents.find("configure_linux_desktop_env")
        chromium_start_index = runner_contents.find("Starting persistent Chromium")
        display_probe_index = runner_contents.find("display_is_available")
        display_fallback_index = runner_contents.find('add_display_candidate ":0"')

        self.assertGreaterEqual(configure_call_index, 0)
        self.assertGreaterEqual(chromium_start_index, 0)
        self.assertGreaterEqual(display_probe_index, 0)
        self.assertGreaterEqual(display_fallback_index, 0)
        self.assertLess(configure_call_index, chromium_start_index)
        self.assertLess(display_probe_index, chromium_start_index)
        self.assertLess(display_fallback_index, chromium_start_index)

    def test_linux_run_executables_fails_fast_when_chromium_exits_before_cdp_ready(self):
        runner_contents = RUN_EXECUTABLES_SH.read_text(encoding="utf-8")

        self.assertIn('kill -0 "$CHROMIUM_PID"', runner_contents)
        self.assertIn("Chromium exited before CDP became ready", runner_contents)
        self.assertIn('tail -n 100 "$SCRIPT_DIR/logs/chromium.log"', runner_contents)

    def test_linux_run_executables_uses_shared_cdp_and_host_browser_env(self):
        runner_contents = RUN_EXECUTABLES_SH.read_text(encoding="utf-8")

        for marker in (
            'export BROWSER_CDP_URL="http://${CDP_HOST}:${CDP_PORT}"',
            'export BROWSER_USER_DATA_DIR="${BROWSER_USER_DATA_DIR:-$NOCA_BROWSER_ROOT/profile/default}"',
            'export BROWSER_CDP_LAUNCHER="$CHROME_LAUNCHER"',
            "Starting persistent Chromium",
            "launch-persistent-chromium.sh",
        ):
            with self.subTest(marker=marker):
                self.assertIn(marker, runner_contents)
        self.assertNotIn("browser-env.sh", runner_contents)
        self.assertNotIn("NOCA_BROWSER_ENV_FILE", runner_contents)

    def test_linux_run_executables_has_no_python_or_playwright_runtime_setup(self):
        runner_contents = RUN_EXECUTABLES_SH.read_text(encoding="utf-8")

        for forbidden in (
            "venv/bin/python",
            "pip install",
            "requirements.txt",
            "PLAYWRIGHT_BROWSERS_PATH",
            "playwright install chromium",
            "python -m venv",
        ):
            with self.subTest(forbidden=forbidden):
                self.assertNotIn(forbidden, runner_contents)

    def test_windows_run_executables_provisions_cached_chromium(self):
        runner_contents = RUN_EXECUTABLES_BAT.read_text(encoding="utf-8")
        installer_contents = CHROMIUM_INSTALLER_PS1.read_text(encoding="utf-8")

        for marker in (
            "install-noca-chromium.ps1",
            "NOCA_CHROMIUM_URL",
            "BROWSER_EXECUTABLE_PATH",
            "BROWSER_USER_DATA_DIR",
            r"chromium\chrome-win\chrome.exe",
            "powershell.exe -NoProfile -ExecutionPolicy Bypass",
        ):
            with self.subTest(marker=marker):
                self.assertIn(marker, runner_contents)

        self.assertIn(
            "https://download-chromium.appspot.com/dl/Win_x64?type=snapshots",
            installer_contents,
        )
        self.assertIn(r"C:\noca-browsers", installer_contents)
        self.assertIn(r"chrome-win\chrome.exe", installer_contents)

        for forbidden in ("venv", "pip install", "PLAYWRIGHT_BROWSERS_PATH", "playwright install"):
            with self.subTest(forbidden=forbidden):
                self.assertNotIn(forbidden, runner_contents)
        self.assertNotIn("browser-env.bat", runner_contents)
        self.assertNotIn("load_browser_env", runner_contents)

    def test_persistent_chromium_launcher_prefers_explicit_then_system_then_macos_homebrew(self):
        launcher_contents = BROWSER_PERSISTENT_LAUNCHER.read_text(encoding="utf-8")

        self.assertIn('${DBUS_SESSION_BUS_ADDRESS:-}', launcher_contents)
        self.assertIn("/snap/bin/chromium", launcher_contents)
        snap_wrapper_check = launcher_contents.find(
            'if [[ "$candidate" == /snap/bin/*'
        )
        resolve_symlink = launcher_contents.find('resolved="$(readlink -f "$candidate"')
        self.assertGreaterEqual(snap_wrapper_check, 0)
        self.assertLess(snap_wrapper_check, resolve_symlink)

        explicit_index = launcher_contents.find('if [ -n "${BROWSER_EXECUTABLE_PATH:-}" ]')
        system_index = launcher_contents.find("select_system_chromium || true")
        macos_index = launcher_contents.find("install_macos_chromium_package || true")

        self.assertGreaterEqual(explicit_index, 0)
        self.assertGreaterEqual(system_index, 0)
        self.assertGreaterEqual(macos_index, 0)
        self.assertLess(explicit_index, system_index)
        self.assertLess(system_index, macos_index)

    def test_persistent_chromium_launcher_does_not_install_linux_packages(self):
        launcher_contents = BROWSER_PERSISTENT_LAUNCHER.read_text(encoding="utf-8")

        self.assertIn("install_macos_chromium_package()", launcher_contents)
        self.assertIn("brew install --cask chromium", launcher_contents)
        self.assertIn("sudo -E ./noca-host-setup.sh", launcher_contents)

        for forbidden in (
            "sudo -n true",
            "run_privileged",
            "apt-get",
            "dnf install",
            "yum install",
            "zypper",
            "pacman",
            "apk add",
            "snap install",
        ):
            with self.subTest(forbidden=forbidden):
                self.assertNotIn(forbidden, launcher_contents)

        self.assertNotIn("python -m playwright install", launcher_contents)
        self.assertNotIn("https://commondatastorage.googleapis.com/chromium-browser-snapshots", launcher_contents)
        self.assertNotIn("chromium-snapshots", launcher_contents)
        self.assertNotIn("Linux_x64%2FLAST_CHANGE", launcher_contents)
        self.assertNotIn("Linux_x64%2F$REVISION%2Fchrome-linux.zip", launcher_contents)
        self.assertIn("is_snap_chromium()", launcher_contents)
        self.assertIn("$HOME/snap/chromium/common/noca-profile/default", launcher_contents)
        self.assertIn("--no-first-run", launcher_contents)
        self.assertIn("--force-renderer-accessibility=complete", launcher_contents)
        self.assertIn("NOCA_FORCE_BROWSER_USER_DATA_DIR", launcher_contents)

    @unittest.skipIf(os.name == "nt", "requires a POSIX shell launcher")
    def test_persistent_chromium_launcher_enables_complete_accessibility_tree(self):
        with tempfile.TemporaryDirectory() as temporary_directory:
            temporary_path = Path(temporary_directory)
            fake_browser = temporary_path / "chromium"
            fake_browser.write_text(
                '#!/bin/sh\nprintf "%s\\n" "$@"\n',
                encoding="utf-8",
            )
            fake_browser.chmod(0o755)

            environment = os.environ.copy()
            environment.update(
                {
                    "BROWSER_EXECUTABLE_PATH": str(fake_browser),
                    "BROWSER_USER_DATA_DIR": str(temporary_path / "profile"),
                    "DBUS_SESSION_BUS_ADDRESS": "test-session-bus",
                }
            )
            completed = subprocess.run(
                [
                    str(BROWSER_PERSISTENT_LAUNCHER),
                    "--remote-debugging-port=35427",
                ],
                check=True,
                capture_output=True,
                env=environment,
                text=True,
            )

        launched_arguments = completed.stdout.splitlines()
        self.assertIn("--force-renderer-accessibility=complete", launched_arguments)
        self.assertIn("--remote-debugging-port=35427", launched_arguments)

    @unittest.skipIf(os.name == "nt", "requires a POSIX shell launcher")
    def test_persistent_chromium_launcher_prefers_linux_systemd_user_bus(self):
        with tempfile.TemporaryDirectory() as temporary_directory:
            temporary_path = Path(temporary_directory)
            runtime_directory = temporary_path / "runtime"
            runtime_directory.mkdir()
            systemd_bus_path = runtime_directory / "bus"

            fake_bin = temporary_path / "bin"
            fake_bin.mkdir()
            fake_uname = fake_bin / "uname"
            fake_uname.write_text('#!/bin/sh\nprintf "Linux\\n"\n', encoding="utf-8")
            fake_uname.chmod(0o755)

            fake_browser = temporary_path / "chromium"
            fake_browser.write_text(
                '#!/bin/sh\nprintf "dbus=%s\\n" "$DBUS_SESSION_BUS_ADDRESS"\n',
                encoding="utf-8",
            )
            fake_browser.chmod(0o755)

            with socket.socket(socket.AF_UNIX) as systemd_bus:
                systemd_bus.bind(str(systemd_bus_path))
                environment = os.environ.copy()
                environment.update(
                    {
                        "BROWSER_EXECUTABLE_PATH": str(fake_browser),
                        "BROWSER_USER_DATA_DIR": str(temporary_path / "profile"),
                        "DBUS_SESSION_BUS_ADDRESS": "unix:path=/tmp/dbus-inherited",
                        "PATH": f"{fake_bin}{os.pathsep}{environment['PATH']}",
                        "XDG_RUNTIME_DIR": str(runtime_directory),
                    }
                )
                completed = subprocess.run(
                    [str(BROWSER_PERSISTENT_LAUNCHER)],
                    check=True,
                    capture_output=True,
                    env=environment,
                    text=True,
                )

        self.assertIn(
            f"dbus=unix:path={systemd_bus_path}",
            completed.stdout.splitlines(),
        )

    def test_persistent_chromium_launcher_does_not_use_package_snapshot_cache(self):
        launcher_contents = BROWSER_PERSISTENT_LAUNCHER.read_text(encoding="utf-8")

        for forbidden in (
            "PLAYWRIGHT_BROWSERS_PATH",
            "pw-browsers",
            "ms-playwright",
            "chromium-latest-linux",
            "NOCA_CHROMIUM_SNAPSHOT_DIR",
            "commondatastorage.googleapis.com",
            "select_playwright_chromium",
            "find_playwright_chromium",
        ):
            with self.subTest(forbidden=forbidden):
                self.assertNotIn(forbidden, launcher_contents)

    def test_browser_service_recovers_dead_linux_shared_cdp(self):
        service_contents = BROWSER_SERVICE.read_text(encoding="utf-8")

        for marker in (
            "_ensure_linux_shared_chromium",
            "BROWSER_CDP_LAUNCHER",
            "subprocess.Popen",
            "/json/version",
            "Discarding stale browser object after shared Chromium relaunch",
            'platform.system() == "Linux"',
        ):
            with self.subTest(marker=marker):
                self.assertIn(marker, service_contents)

    def test_executable_launchers_run_single_uvicorn_process(self):
        for launcher in (BROWSER_LAUNCHER, TERMINAL_LAUNCHER):
            with self.subTest(launcher=launcher):
                launcher_contents = launcher.read_text(encoding="utf-8")
                self.assertIn("from main import app", launcher_contents)
                self.assertIn("uvicorn.run(", launcher_contents)
                self.assertIn("app,", launcher_contents)
                self.assertNotIn("workers=", launcher_contents)
                self.assertNotIn('"main:app"', launcher_contents)

    def test_windows_run_executables_defaults_service_auth_token_file(self):
        runner_contents = RUN_EXECUTABLES_BAT.read_text(encoding="utf-8")

        self.assertIn(
            'if "%NOCA_SERVICE_AUTH_TOKEN_FILE%"=="" set "NOCA_SERVICE_AUTH_TOKEN_FILE=%SCRIPT_DIR%service-auth-token"',
            runner_contents,
        )

    def test_windows_source_start_uses_host_chromium_marker_not_playwright_cache(self):
        start_contents = START_BAT.read_text(encoding="utf-8")

        self.assertIn("install-noca-chromium.ps1", start_contents)
        self.assertIn("BROWSER_EXECUTABLE_PATH", start_contents)
        self.assertIn("BROWSER_USER_DATA_DIR", start_contents)
        self.assertNotIn("PLAYWRIGHT_BROWSERS_PATH", start_contents)
        self.assertNotIn("browser-env.bat", start_contents)


if __name__ == "__main__":
    unittest.main()
