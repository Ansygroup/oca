# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest


LAUNCHER = Path(__file__).resolve().parents[1] / "run_executables.sh"


@unittest.skipUnless(os.name == 'posix' and shutil.which('bash'), 'POSIX Bash is required')
class DesktopSessionBusTests(unittest.TestCase):
    def run_launcher(self, processes=(), configured='', platform='linux-gnu',
                     missing_tool=False):
        source = LAUNCHER.read_text()
        functions = source[source.index('linux_desktop_bus_id() {'):
                           source.index('configure_linux_desktop_env() {')]
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            proc = root / 'proc'
            proc.mkdir()
            for index, process in enumerate(processes):
                display, address = process[:2]
                name = process[2] if len(process) == 3 else "application"
                directory = proc / str(index + 1)
                directory.mkdir()
                (directory / "comm").write_text(name + "\n")
                (directory / 'environ').write_bytes(
                    f'DISPLAY={display}\0DBUS_SESSION_BUS_ADDRESS={address}\0'
                    'UNRELATED_SECRET=do-not-print\0'.encode())
            functions = functions.replace('/proc/[0-9]*', '"$TEST_PROC"/[0-9]*')
            calls = root / 'calls'
            env = dict(os.environ, TEST_PROC=str(proc), TEST_CALLS=str(calls),
                       DBUS_SESSION_BUS_ADDRESS=configured, DISPLAY=':1',
                       OSTYPE=platform, TEST_MISSING=str(int(missing_tool)))
            harness = r'''
command() {
    if [ "$TEST_MISSING" = 1 ] && [ "$*" = '-v dbus-send' ]; then return 1; fi
    builtin command "$@"
}
dbus-send() {
    local address= argument method=
    for argument in "$@"; do
        case "$argument" in
            --bus=*) address=${argument#*=} ;;
            org.freedesktop.DBus.Get*) method=$argument ;;
        esac
    done
    printf '%s\n' "$address" >> "$TEST_CALLS"
    case "$address" in
        unix:path=/dead) return 1 ;;
        unix:path=/foreign) printf 'uint32 999999\n'; return 0 ;;
    esac
    if [ "$method" = org.freedesktop.DBus.GetConnectionUnixUser ]; then
        printf 'uint32 %s\n' "$UID"
    else
        case "$address" in
            unix:path=/second) printf 'bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb\n' ;;
            *) printf 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\n' ;;
        esac
    fi
}
configure_linux_session_bus || exit 1
printf 'BUS=%s\n' "${DBUS_SESSION_BUS_ADDRESS:-}"
'''
            result = subprocess.run(['bash', '-eu', '-c', functions + harness],
                                    env=env, capture_output=True, text=True)
            self.assertNotIn('do-not-print', result.stdout + result.stderr)
            return result, calls.read_text().splitlines() if calls.exists() else []

    def test_existing_configuration_is_preserved(self):
        result, calls = self.run_launcher([(':1', 'unix:path=/second')],
                                         configured='unix:path=/explicit')
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn('BUS=unix:path=/explicit', result.stdout)
        self.assertEqual(set(calls), {'unix:path=/explicit'})

    def test_invalid_explicit_configuration_is_not_silently_replaced(self):
        result, _ = self.run_launcher([(':1', 'unix:path=/valid')],
                                     configured='unix:path=/dead')
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('configured DBUS_SESSION_BUS_ADDRESS', result.stderr)

    def test_discovers_selected_display_and_screen_zero_alias(self):
        result, calls = self.run_launcher([(':0', 'unix:path=/second'),
                                          (':1.0', 'unix:path=/private-xfce')])
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn('BUS=unix:path=/private-xfce', result.stdout)
        self.assertNotIn('unix:path=/second', calls)

    def test_dead_and_foreign_buses_are_ignored(self):
        result, _ = self.run_launcher([(':1', 'unix:path=/dead'),
                                      (':1', 'unix:path=/foreign'),
                                      (':1', 'unix:path=/valid')])
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn('BUS=unix:path=/valid', result.stdout)

    def test_same_bus_address_aliases_are_not_ambiguous(self):
        result, _ = self.run_launcher([(':1', 'unix:path=/valid'),
                                      (':1', 'unix:path=/valid,guid=abc')])
        self.assertEqual(result.returncode, 0, result.stderr)

    def test_distinct_live_buses_require_explicit_selection(self):
        result, _ = self.run_launcher([(':1', 'unix:path=/valid'),
                                      (':1', 'unix:path=/second')])
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('multiple desktop session buses', result.stderr)

    def test_duplicate_addresses_are_probed_once(self):
        result, calls = self.run_launcher([(':1', 'unix:path=/valid')] * 3)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(calls, ['unix:path=/valid'] * 2)

    def test_desktop_session_takes_priority_over_application_buses(self):
        desktop = (':1', 'unix:path=/desktop', 'xfce4-session')
        applications = [(':1', 'unix:path=/second'), (':1', 'unix:path=/another')]
        for processes in [applications + [desktop], [desktop] + applications]:
            with self.subTest(processes=processes):
                result, _ = self.run_launcher(processes)
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertIn('BUS=unix:path=/desktop', result.stdout)

    def test_unreachable_desktop_bus_does_not_fall_back_to_application(self):
        for processes in [[(':1', 'unix:path=/dead', 'xfce4-session'),
                           (':1', 'unix:path=/valid')],
                          [(':1', 'unix:path=/valid'),
                           (':1', 'unix:path=/dead', 'xfce4-session')]]:
            result, _ = self.run_launcher(processes)
            self.assertNotEqual(result.returncode, 0)
            self.assertIn('no reachable desktop session bus', result.stderr)

    def test_conflicting_desktop_sessions_require_explicit_selection(self):
        result, _ = self.run_launcher([(':1', 'unix:path=/valid', 'xfce4-session'),
                                      (':1', 'unix:path=/second', 'gnome-session-b')])
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('multiple desktop session buses', result.stderr)

    def test_missing_session_fails_clearly(self):
        result, _ = self.run_launcher([(':0', 'unix:path=/valid')])
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('no reachable desktop session bus', result.stderr)

    def test_foreign_explicit_bus_is_rejected(self):
        result, _ = self.run_launcher(configured='unix:path=/foreign')
        self.assertNotEqual(result.returncode, 0)

    def test_nonlocal_and_autolaunch_addresses_are_not_contacted(self):
        for address in ['tcp:host=example.org,port=1234', 'autolaunch:',
                        'unix:path=/valid;autolaunch:']:
            with self.subTest(address=address):
                result, calls = self.run_launcher(configured=address)
                self.assertNotEqual(result.returncode, 0)
                self.assertEqual(calls, [])

    def test_missing_dbus_send_fails_clearly(self):
        result, _ = self.run_launcher(missing_tool=True)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('dbus-send is required', result.stderr)

    def test_other_platforms_do_not_probe_dbus(self):
        result, calls = self.run_launcher(platform='darwin', missing_tool=True)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(calls, [])


if __name__ == '__main__':
    unittest.main()
