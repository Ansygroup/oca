import os
import shlex
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path


REPO_ROOT = Path(__file__).resolve().parents[1]
SETUP_SH = REPO_ROOT / "setup.sh"
SETUP_BAT = REPO_ROOT / "setup.bat"
START_SH = REPO_ROOT / "start.sh"
BUILD_EXECUTABLES_SH = REPO_ROOT / "scripts" / "build_executables.sh"
BUILD_EXECUTABLES_BAT = REPO_ROOT / "scripts" / "build_executables.bat"
ARTIFACT_VERIFIER = REPO_ROOT / "scripts" / "verify_service_artifacts.py"
LINUX_PYINSTALLER_SPECS = (
    REPO_ROOT / "scripts" / "browser_controller_linux.spec",
    REPO_ROOT / "computer_controller" / "packaging" / "computer_controller.spec",
    REPO_ROOT / "scripts" / "terminal_controller.spec",
)


class SetupShellRuntimeTests(unittest.TestCase):
    @unittest.skipIf(os.name == 'nt', 'requires POSIX shell fixtures')
    def test_browser_skip_avoids_user_lookup_and_cache_ownership_in_root_container(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            for name in ('browser_controller', 'computer_controller', 'terminal_controller', 'bin'):
                (root / name).mkdir()
            setup = root / 'setup.sh'
            # Simulate a root job on any test host; do not change the host UID.
            setup.write_text(SETUP_SH.read_text().replace('$EUID', '${FIXTURE_EUID}'))
            python = root / 'bin/python3.11'
            python.write_text('''#!/bin/bash
if [ "$1" = --version ]; then
    echo 'Python 3.11.18'
elif [ "$1" = -m ] && [ "$2" = venv ]; then
    /bin/mkdir -p venv/bin
    printf 'export VIRTUAL_ENV="$PWD/venv"\\n' > venv/bin/activate
else
    exit 93
fi
''')
            python.chmod(0o755)
            (root / 'bin/python').write_bytes(python.read_bytes())
            (root / 'bin/python').chmod(0o755)
            pip = root / 'bin/pip'
            pip.write_text('#!/bin/bash\nprintf "%s\\n" "$*" > "$PIP_MARKER"\nexit 77\n')
            pip.chmod(0o755)
            for name in ('mkdir', 'chown', 'getent', 'id'):
                command = root / 'bin' / name
                command.write_text('#!/bin/bash\nprintf "%s\\n" "$0 $*" >> "$CACHE_CALLS"\nexit 91\n')
                command.chmod(0o755)
            marker, calls = root / 'pip-marker', root / 'cache-calls'
            env = dict(os.environ, PATH=str(root / 'bin') + os.pathsep + os.environ['PATH'],
                       SKIP_SYSTEM_DEPENDENCIES='1', SKIP_PLAYWRIGHT_BROWSER_INSTALL='1',
                       HOME='/github/home', USER='', LOGNAME='', SUDO_USER='', FIXTURE_EUID='0',
                       PIP_MARKER=str(marker), CACHE_CALLS=str(calls))
            result = subprocess.run(['bash', '-c', 'OSTYPE=linux-gnu; source "$1"', '_', str(setup)],
                                    cwd=root, env=env, capture_output=True, text=True)
            self.assertEqual(result.returncode, 77, result.stdout + result.stderr)
            self.assertIn('install --upgrade pip', marker.read_text())
            self.assertFalse(calls.exists(), calls.read_text() if calls.exists() else '')

    @unittest.skipIf(os.name == 'nt', 'requires POSIX shell fixtures')
    def test_preinstalled_setup_skips_package_managers_before_creating_venv(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            for name in ('browser_controller', 'computer_controller', 'terminal_controller', 'bin'):
                (root / name).mkdir()
            release = root / 'os-release'
            release.write_text('ID=almalinux\n')
            # Use a fixture distro file rather than modifying the host OS.
            setup = root / 'setup.sh'
            contents = SETUP_SH.read_text().replace('/etc/os-release', shlex.quote(str(release)))
            # The fixture ID is lowercase; also support macOS's Bash 3 here.
            setup.write_text(contents.replace('${ID,,}', '${ID}'))
            python = root / 'bin/python3.11'
            python.write_text('''#!/bin/bash
if [ "$1" = --version ]; then
    echo 'Python 3.11.18'
elif [ "$1" = -c ]; then
    echo '3.11'
elif [ "$1" = -m ] && [ "$2" = venv ]; then
    printf '%s\\n' "$LD_LIBRARY_PATH" > "$VENV_MARKER"
    exit 77
else
    exit 93
fi
''')
            python.chmod(0o755)
            for name in ('sudo', 'dnf', 'yum', 'apt-get', 'brew'):
                command = root / 'bin' / name
                command.write_text('#!/bin/bash\nprintf "%s\\n" "$0 $*" >> "$PACKAGE_CALLS"\nexit 91\n')
                command.chmod(0o755)
            marker, calls = root / 'venv-marker', root / 'package-calls'
            for skip in ('1', '0'):
                with self.subTest(skip=skip):
                    marker.unlink(missing_ok=True)
                    calls.unlink(missing_ok=True)
                    env = dict(os.environ, PATH=str(root / 'bin') + os.pathsep + os.environ['PATH'],
                               SKIP_SYSTEM_DEPENDENCIES=skip, LD_LIBRARY_PATH='/private-native/lib',
                               VENV_MARKER=str(marker), PACKAGE_CALLS=str(calls))
                    result = subprocess.run(['bash', '-c', 'OSTYPE=linux-gnu; source "$1"', '_', str(setup)],
                                            cwd=root, env=env, capture_output=True, text=True)
                    if skip == '1':
                        # Stop at the fake venv command, before any real pip work.
                        self.assertEqual(result.returncode, 77, result.stdout + result.stderr)
                        self.assertEqual(marker.read_text().strip(), '/private-native/lib')
                        self.assertFalse(calls.exists())
                    else:
                        self.assertEqual(result.returncode, 91, result.stdout + result.stderr)
                        self.assertIn('dnf install', calls.read_text())
                        self.assertFalse(marker.exists())

    def test_ubuntu_installs_selected_python_venv_before_creating_virtualenv(self):
        setup_contents = SETUP_SH.read_text(encoding="utf-8")

        venv_package_index = setup_contents.find("python${PY_VERSION}-venv")
        create_venv_index = setup_contents.find("$PYTHON_CMD -m venv venv")

        self.assertGreaterEqual(venv_package_index, 0)
        self.assertGreaterEqual(create_venv_index, 0)
        self.assertLess(venv_package_index, create_venv_index)

    def test_supports_background_start_mode_with_logs_and_pid_files(self):
        setup_contents = START_SH.read_text(encoding="utf-8")

        self.assertIn('NOCA_START_MODE:-terminal', setup_contents)
        self.assertIn('logs/${service_dir}.log', setup_contents)
        self.assertIn('logs/${service_dir}.pid', setup_contents)
        self.assertIn('echo $! > "$SCRIPT_DIR/logs/${service_dir}.pid"', setup_contents)

    def test_setup_sh_linux_playwright_install_avoids_with_deps(self):
        setup_contents = SETUP_SH.read_text(encoding="utf-8")

        self.assertIn("SKIP_PLAYWRIGHT_BROWSER_INSTALL", setup_contents)
        self.assertIn("install_linux_browser_dependencies()", setup_contents)
        self.assertIn(
            'PLAYWRIGHT_BROWSERS_PATH="${PLAYWRIGHT_BROWSERS_PATH}" python -m playwright install chromium --no-shell',
            setup_contents,
        )
        self.assertIn(
            'PLAYWRIGHT_BROWSERS_PATH="${PLAYWRIGHT_BROWSERS_PATH}" python -m playwright install chromium --with-deps --no-shell',
            setup_contents,
            "Windows setup path should keep --with-deps",
        )

    def test_setup_bat_skips_playwright_path_configuration_before_side_effects(self):
        setup_contents = SETUP_BAT.read_text(encoding="utf-8")

        skip_index = setup_contents.find(
            "if defined SKIP_PLAYWRIGHT_BROWSER_INSTALL ("
        )
        mkdir_index = setup_contents.find('mkdir "C:\\pw-browsers"')
        setx_index = setup_contents.find("setx PLAYWRIGHT_BROWSERS_PATH")
        install_index = setup_contents.find("playwright install chromium")
        setup_complete_index = setup_contents.find(":setup_complete")

        self.assertGreaterEqual(skip_index, 0)
        self.assertLess(skip_index, mkdir_index)
        self.assertLess(skip_index, setx_index)
        self.assertLess(skip_index, install_index)
        self.assertLess(install_index, setup_complete_index)

    def test_build_executables_do_not_install_or_bundle_browsers(self):
        build_contents = BUILD_EXECUTABLES_SH.read_text(encoding="utf-8")
        build_bat_contents = BUILD_EXECUTABLES_BAT.read_text(encoding="utf-8")

        for contents in (build_contents, build_bat_contents):
            with self.subTest(script=contents[:20]):
                self.assertIn("host-provisioned", contents)
                self.assertNotIn("playwright install chromium", contents)
                self.assertNotIn("PLAYWRIGHT_BROWSERS_PATH", contents)
                self.assertNotIn("bundled Playwright browsers", contents)

    def test_browser_service_specs_do_not_collect_browser_cache_payloads(self):
        for spec_path in (
            REPO_ROOT / "scripts" / "browser_controller.spec",
            REPO_ROOT / "scripts" / "browser_controller_linux.spec",
        ):
            with self.subTest(spec=spec_path.name):
                spec_contents = spec_path.read_text(encoding="utf-8")
                self.assertIn("host-provisioned", spec_contents)
                self.assertIn("excludes=['playwright']", spec_contents)
                self.assertNotIn('node_executables', spec_contents)
                self.assertNotIn('driver_path', spec_contents)
                self.assertNotIn('import playwright', spec_contents)
                self.assertIn("browser_use", spec_contents)
                for forbidden in (
                    "PLAYWRIGHT_BROWSERS_PATH",
                    "pw-browsers",
                    "chrome-win",
                    "chrome-linux",
                    "ms-playwright",
                    "browser_data",
                    "browser_binaries",
                    "os.walk",
                ):
                    self.assertNotIn(forbidden, spec_contents)

    def test_linux_pyinstaller_specs_do_not_bundle_glibc_sensitive_libgcc(self):
        for spec_path in LINUX_PYINSTALLER_SPECS:
            with self.subTest(spec=spec_path.name):
                spec_contents = spec_path.read_text(encoding="utf-8")
                self.assertIn(
                    "remove_incompatible_linux_runtime_binaries(a)",
                    spec_contents,
                )
                self.assertIn("libgcc_s.so.1", spec_contents)
                self.assertIn("analysis.binaries =", spec_contents)

    def test_terminal_spec_stays_free_of_browser_recorder_and_gui_payloads(self):
        spec_contents = (REPO_ROOT / "scripts" / "terminal_controller.spec").read_text(
            encoding="utf-8"
        )

        for forbidden in (
            "browser_use",
            "playwright",
            "noca_recording",
            "pyautogui",
            "pynput",
            "pyscreeze",
            "collect_dynamic_libs",
            "'av'",
        ):
            with self.subTest(forbidden=forbidden):
                self.assertNotIn(forbidden, spec_contents)

    def test_service_artifact_verifier_rejects_setup_and_browser_payloads(self):
        with tempfile.TemporaryDirectory() as temp_dir:
            artifact_dir = Path(temp_dir)
            (artifact_dir / "browser_controller").write_text("binary\n")
            (artifact_dir / "computer_controller").write_text("binary\n")
            (artifact_dir / "terminal_controller").write_text("binary\n")
            (artifact_dir / "noca-host-setup.sh").write_text("host setup\n")
            (artifact_dir / "run_executables.sh").write_text("runner\n")
            (artifact_dir / "service-transport.json").write_bytes((REPO_ROOT / "service-transport.json").read_bytes())

            clean_result = subprocess.run(
                [sys.executable, str(ARTIFACT_VERIFIER), str(artifact_dir)],
                text=True,
                capture_output=True,
            )
            self.assertEqual(clean_result.returncode, 0, clean_result.stderr)

            legacy = artifact_dir / "computer-use-service"
            legacy.write_text("stale legacy binary\n")
            rejected = subprocess.run(
                [sys.executable, str(ARTIFACT_VERIFIER), str(artifact_dir)],
                text=True, capture_output=True,
            )
            self.assertNotEqual(rejected.returncode, 0)
            self.assertIn(legacy.name, rejected.stderr)
            legacy.unlink()

            manifest = artifact_dir / "service-transport.json"
            current_transport = manifest.read_text()
            manifest.write_text(current_transport.replace('"computer_use": "https"', '"computer_use": "http"'))
            rejected = subprocess.run(
                [sys.executable, str(ARTIFACT_VERIFIER), str(artifact_dir)],
                text=True, capture_output=True,
            )
            self.assertNotEqual(rejected.returncode, 0)
            self.assertIn("must advertise HTTPS", rejected.stderr)
            manifest.write_text(current_transport)

            forbidden_dir = artifact_dir / "ms-playwright" / "chromium-123" / "chrome-linux"
            forbidden_dir.mkdir(parents=True)
            (forbidden_dir / "chrome").write_text("browser\n")
            (artifact_dir / "setup.sh").write_text("source setup\n")
            (artifact_dir / "requirements.txt").write_text("source deps\n")

            rejected_result = subprocess.run(
                [sys.executable, str(ARTIFACT_VERIFIER), str(artifact_dir)],
                text=True,
                capture_output=True,
            )
            self.assertNotEqual(rejected_result.returncode, 0)
            self.assertIn("setup.sh", rejected_result.stderr)
            self.assertIn("requirements.txt", rejected_result.stderr)
            self.assertIn("ms-playwright", rejected_result.stderr)

    def test_service_artifact_verifier_requires_platform_helper_files(self):
        required_helpers = {
            "artifacts-windows": (
                "browser_controller.exe",
                "computer_controller.exe",
                "terminal_controller.exe",
                "run_executables.bat",
                "install-noca-chromium.ps1",
                "service-transport.json",
            ),
            "artifacts-linux": (
                "browser_controller",
                "computer_controller",
                "terminal_controller",
                "run_executables.sh",
                "noca-host-setup.sh",
                "service-transport.json",
            ),
        }

        with tempfile.TemporaryDirectory() as temp_dir:
            for artifact_name, file_names in required_helpers.items():
                artifact_dir = Path(temp_dir) / artifact_name
                artifact_dir.mkdir()
                for file_name in file_names:
                    (artifact_dir / file_name).write_text(f"{file_name}\n")
                (artifact_dir / "service-transport.json").write_bytes((REPO_ROOT / "service-transport.json").read_bytes())

                complete_result = subprocess.run(
                    [sys.executable, str(ARTIFACT_VERIFIER), str(artifact_dir)],
                    text=True,
                    capture_output=True,
                )
                self.assertEqual(
                    complete_result.returncode,
                    0,
                    complete_result.stderr,
                )

                for missing_helper in file_names[1:]:
                    with self.subTest(
                        artifact=artifact_name,
                        missing=missing_helper,
                    ):
                        helper_path = artifact_dir / missing_helper
                        original = helper_path.read_bytes()
                        helper_path.unlink()
                        missing_result = subprocess.run(
                            [
                                sys.executable,
                                str(ARTIFACT_VERIFIER),
                                str(artifact_dir),
                            ],
                            text=True,
                            capture_output=True,
                        )
                        self.assertNotEqual(missing_result.returncode, 0)
                        self.assertIn(missing_helper, missing_result.stderr)
                        helper_path.write_bytes(original)

if __name__ == "__main__":
    unittest.main()
