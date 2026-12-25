# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Exercise the real launcher against local, shared and active profile fixtures."""

import os
from pathlib import Path
import socket
import subprocess
import tempfile
import unittest


LAUNCHER = Path(__file__).resolve().parents[1] / "browser_controller/launch-persistent-chromium.sh"
LOCK_FILES = ("SingletonLock", "SingletonCookie", "SingletonSocket")


@unittest.skipIf(os.name == "nt", "POSIX launcher")
class ChromiumProfileLockTests(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name).resolve()
        self.profile = self.root / "profile with spaces"
        self.profile.mkdir()
        (self.profile / "Preferences").write_text("keep browser data")
        self.tools = self.root / "bin"
        self.tools.mkdir()
        self.write_tool("uname", 'echo "${TEST_OS:-Linux}"')
        self.write_tool("findmnt", 'printf "%s" "$5" > "$TEST_MOUNT_TARGET"; echo "$TEST_FS"; exit "${TEST_MOUNT_EXIT:-0}"')
        self.write_tool("stat", 'echo "${TEST_OWNER_UID:-' + str(os.getuid()) + '}"')
        self.write_tool("ps", 'printf "%s\\n" "${TEST_PROCESS_ARGS:-}"; exit "${TEST_PS_EXIT:-0}"')
        self.browser = self.write_tool("browser", 'echo "browser-started"; printf "%s\\n" "$@"')
        self.environment = dict(
            os.environ, PATH=f"{self.tools}:{os.environ['PATH']}",
            HOME=str(self.root), BROWSER_EXECUTABLE_PATH=str(self.browser),
            BROWSER_USER_DATA_DIR=str(self.profile), DBUS_SESSION_BUS_ADDRESS="test",
            TEST_FS="ext4", TEST_MOUNT_TARGET=str(self.root / "mount-target"),
            XDG_RUNTIME_DIR=str(self.root / "runtime"),
        )

    def write_tool(self, name, body):
        target = self.tools / name
        target.write_text("#!/bin/sh\n" + body + "\n")
        target.chmod(0o755)
        return target

    def set_lock(self, owner="old-vm-with-hyphens-2147483647"):
        for name, target in zip(LOCK_FILES, (owner, "cookie", str(self.root / "absent-socket"))):
            (self.profile / name).symlink_to(target)

    def launch(self, removed, **overrides):
        result = subprocess.run(["bash", str(LAUNCHER)], env=dict(self.environment, **overrides),
                                text=True, capture_output=True, timeout=10)
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertIn("browser-started", result.stdout)
        for name in LOCK_FILES:
            self.assertEqual(os.path.lexists(self.profile / name), not removed, (name, result.stdout))
        self.assertEqual((self.profile / "Preferences").read_text(), "keep browser data")

    def test_copied_foreign_lock_on_local_disk_is_removed(self):
        self.set_lock()
        self.launch(removed=True)

    def test_same_host_dead_process_lock_is_removed(self):
        self.set_lock(f"{os.uname().nodename}-2147483647")
        self.launch(removed=True)

    def test_live_pid_is_preserved_even_with_a_foreign_hostname(self):
        self.set_lock(f"old-host-{os.getpid()}")
        self.launch(removed=False)

    def test_active_profile_with_different_pid_is_preserved(self):
        self.set_lock()
        self.launch(removed=False, TEST_PROCESS_ARGS=f"/usr/bin/chromium --user-data-dir={self.profile}")

    def test_live_singleton_socket_is_preserved(self):
        self.set_lock()
        # Model a live browser whose argv uses a different alias for the profile.
        self.write_tool("lsof", "exit 0")
        with socket.socket(socket.AF_UNIX) as listener:
            listener.bind(str(self.root / "absent-socket"))
            self.launch(removed=False)

    def test_shared_and_unknown_filesystems_are_preserved(self):
        self.set_lock()
        for filesystem in ("nfs", "nfs4", "cifs", "9p", "virtiofs", "fuse.sshfs", "overlay", "unknown"):
            with self.subTest(filesystem=filesystem):
                self.launch(removed=False, TEST_FS=filesystem)

    def test_unreadable_mount_information_is_preserved(self):
        self.set_lock()
        self.launch(removed=False, TEST_MOUNT_EXIT="1")

    def test_malformed_lock_is_preserved(self):
        self.set_lock("unknown-owner")
        self.launch(removed=False)

    def test_another_users_lock_is_preserved(self):
        self.set_lock()
        self.launch(removed=False, TEST_OWNER_UID=str(os.getuid() + 1))

    def test_macos_does_not_clean_profile_locks(self):
        self.set_lock()
        self.launch(removed=False, TEST_OS="Darwin")

    def test_filesystem_probe_resolves_profile_symlinks(self):
        self.set_lock()
        alias = self.root / "profile-alias"
        alias.symlink_to(self.profile)
        self.launch(removed=False, BROWSER_USER_DATA_DIR=str(alias), TEST_FS="nfs")
        self.assertEqual((self.root / "mount-target").read_text(), str(self.profile))

    def test_snap_checks_the_actual_snap_profile(self):
        self.set_lock()
        snap_profile = self.root / "snap/chromium/common/noca-profile/default"
        snap_profile.parent.mkdir(parents=True)
        self.profile.rename(snap_profile)
        self.profile = snap_profile
        self.write_tool("browser", '# /snap/chromium wrapper\necho browser-started')
        self.launch(removed=True, NOCA_FORCE_BROWSER_USER_DATA_DIR="0")
        self.assertEqual((self.root / "mount-target").read_text(), str(snap_profile))

    def test_process_inspection_failure_aborts_without_cleanup(self):
        self.set_lock()
        result = subprocess.run(["bash", str(LAUNCHER)], env=dict(self.environment, TEST_PS_EXIT="1"),
                                text=True, capture_output=True, timeout=10)
        self.assertNotEqual(result.returncode, 0)
        self.assertNotIn("browser-started", result.stdout)
        self.assertTrue((self.profile / "SingletonLock").is_symlink())
