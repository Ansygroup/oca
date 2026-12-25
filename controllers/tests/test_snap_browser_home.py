# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

import os
import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path

HOST_SETUP = Path(__file__).resolve().parents[1] / "noca-host-setup.sh"


# Bash on Windows does not make native tempfile paths POSIX-compatible.
@unittest.skipUnless(os.name == "posix" and shutil.which("bash"), "POSIX Bash is required")
class SnapBrowserHomeTests(unittest.TestCase):
    def run_setup(self, *, native=False, configured="", user="desktop",
                  read_error="", set_error=False, resolved="", home_override="",
                  missing_home=False):
        source = HOST_SETUP.read_text()
        functions = source[source.index("has_browser() {"):source.index("has_screenshot_tool() {")]
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary).resolve()
            home = root / "homes" / "desktop"
            home.mkdir(parents=True)
            browser = root / "browser"
            browser.write_text("#!/bin/sh\nexec " + ("/usr/bin/native-browser" if native else "/snap/bin/chromium") + ' "$@"\n')
            calls = root / "snap-calls"
            env = dict(os.environ, BROWSER_EXECUTABLE_PATH=str(browser),
                       SUDO_USER=user, TEST_HOME=str(home / "missing" if missing_home else home),
                       TEST_HOME_OVERRIDE=home_override, TEST_CONFIGURED=configured,
                       TEST_READ_ERROR=read_error, TEST_SET_ERROR=str(int(set_error)),
                       TEST_RESOLVED=resolved or str(browser), TEST_CALLS=str(calls))
            harness = r'''
getent() { printf 'desktop:x:1000:1000::%s:/bin/bash\n' "$TEST_HOME"; }
readlink() { printf '%s\n' "$TEST_RESOLVED"; }
pwd() {
    if [ -n "$TEST_HOME_OVERRIDE" ]; then
        printf '%s\n' "$TEST_HOME_OVERRIDE"
    else
        builtin pwd -P
    fi
}
snap() {
    printf '%s\n' "$*" >> "$TEST_CALLS"
    if [ "$1" = get ]; then
        if [ -n "$TEST_READ_ERROR" ]; then
            printf '%s\n' "$TEST_READ_ERROR" >&2
            return 1
        fi
        printf '%s\n' "$TEST_CONFIGURED"
    else
        return "$TEST_SET_ERROR"
    fi
}
has_browser
prepare_snap_browser_home
'''
            result = subprocess.run(["bash", "-euo", "pipefail", "-c", functions + harness],
                                    env=env, capture_output=True, text=True, check=False)
            return result, calls.read_text().splitlines() if calls.exists() else [], str(home.parent)

    def test_custom_home_preserves_existing_roots(self):
        result, calls, root = self.run_setup(configured="/srv/home,/users")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(calls, ["get system homedirs", f"set system homedirs=/srv/home,/users,{root}"])

    def test_unset_option_is_initialized(self):
        result, calls, root = self.run_setup(read_error='snap "system" has no "homedirs" configuration option')
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(calls[-1], f"set system homedirs={root}")

    def test_existing_root_is_not_added_twice(self):
        result, calls, _ = self.run_setup(configured="/localhome", home_override="/localhome/desktop")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(calls, ["get system homedirs"])

    def test_native_browser_does_not_touch_snap(self):
        result, calls, _ = self.run_setup(native=True, user="root")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(calls, [])

    def test_standard_home_does_not_touch_snap(self):
        result, calls, _ = self.run_setup(home_override="/home/desktop")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(calls, [])

    def test_snap_symlink_is_detected(self):
        result, calls, root = self.run_setup(native=True, resolved="/var/lib/snapd/snap/bin/chromium")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(calls[-1], f"set system homedirs={root}")

    def test_read_failure_does_not_overwrite_configuration(self):
        result, calls, _ = self.run_setup(read_error="cannot communicate with server")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("cannot read Snap home configuration", result.stderr)
        self.assertEqual(calls, ["get system homedirs"])

    def test_configuration_failure_is_reported(self):
        result, _, _ = self.run_setup(set_error=True)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("could not configure Snap custom homes", result.stderr)

    def test_invalid_user_or_home_does_not_touch_snap(self):
        for options in ({"user": ""}, {"user": "root"}, {"missing_home": True},
                        {"home_override": "/desktop"}, {"home_override": "/homes,other/desktop"}):
            with self.subTest(options=options):
                result, calls, _ = self.run_setup(**options)
                self.assertNotEqual(result.returncode, 0)
                self.assertEqual(calls, [])


class SnapBrowserHomeSourceTests(unittest.TestCase):
    def test_setup_prepares_home_after_browser_selection(self):
        source = HOST_SETUP.read_text()
        self.assertIn("\ninstall_browser\nprepare_snap_browser_home\n", source)


if __name__ == "__main__":
    unittest.main()
