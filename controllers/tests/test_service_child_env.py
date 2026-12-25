import sys
import unittest
from unittest import mock

from service_child_env import host_child_environment


BUNDLE = "/tmp/_MEIabc123"


class HostChildEnvironmentTests(unittest.TestCase):
    def test_frozen_restores_the_hosts_library_path(self):
        env = host_child_environment(
            {"LD_LIBRARY_PATH": BUNDLE, "LD_LIBRARY_PATH_ORIG": "/opt/lib", "PATH": "/usr/bin"},
            frozen=True,
        )
        self.assertEqual(env, {"LD_LIBRARY_PATH": "/opt/lib", "PATH": "/usr/bin"})

    def test_frozen_drops_the_bundle_path_when_the_host_had_none(self):
        env = host_child_environment({"LD_LIBRARY_PATH": BUNDLE, "LIBPATH": BUNDLE}, frozen=True)
        self.assertNotIn("LD_LIBRARY_PATH", env)
        self.assertNotIn("LIBPATH", env)

    def test_frozen_drops_bootloader_state(self):
        env = host_child_environment(
            {"_PYI_APPLICATION_HOME_DIR": BUNDLE, "_PYI_PARENT_PROCESS_LEVEL": "1", "HOME": "/home/u"},
            frozen=True,
        )
        self.assertEqual(env, {"HOME": "/home/u"})

    def test_source_runs_keep_the_environment(self):
        source = {"LD_LIBRARY_PATH": "/usr/local/lib", "_PYI_X": "kept"}
        self.assertEqual(host_child_environment(source, frozen=False), source)

    def test_drop_and_no_mutation_of_the_input(self):
        source = {"LD_LIBRARY_PATH": BUNDLE, "BASH_ENV": "/x", "ENV": "/y", "DISPLAY": ":1"}
        env = host_child_environment(source, frozen=True, drop=("BASH_ENV", "ENV"))
        self.assertEqual(env, {"DISPLAY": ":1"})
        self.assertIn("LD_LIBRARY_PATH", source)

    def test_defaults_to_this_process(self):
        with mock.patch.dict("os.environ", {"LD_LIBRARY_PATH": BUNDLE}, clear=True), \
                mock.patch.object(sys, "frozen", True, create=True):
            self.assertEqual(host_child_environment(), {})
        with mock.patch.dict("os.environ", {"LD_LIBRARY_PATH": "/usr/local/lib"}, clear=True):
            if not getattr(sys, "frozen", False):
                self.assertEqual(host_child_environment(), {"LD_LIBRARY_PATH": "/usr/local/lib"})


if __name__ == "__main__":
    unittest.main()
