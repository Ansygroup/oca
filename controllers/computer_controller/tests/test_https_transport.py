import os
import sys
import tempfile
import types
import unittest
from contextlib import contextmanager
from pathlib import Path
from unittest import mock

from computer_controller import launcher, run_server
from computer_controller.core.runtime import ServerSettings
from service_transport import TLS_CERT_FILE_ENV, TLS_KEY_FILE_ENV


REPO_ROOT = Path(__file__).resolve().parents[2]


@contextmanager
def _mock_uvicorn_run():
    uvicorn_run = mock.Mock()
    uvicorn_module = types.ModuleType("uvicorn")
    uvicorn_module.run = uvicorn_run
    with mock.patch.dict(sys.modules, {"uvicorn": uvicorn_module}):
        yield uvicorn_run


class ComputerInteractionHTTPSTests(unittest.TestCase):
    def setUp(self):
        self.temp_dir = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp_dir.cleanup)
        self.cert_file = Path(self.temp_dir.name) / "server-cert.pem"
        self.key_file = Path(self.temp_dir.name) / "server-key.pem"
        self.cert_file.write_text("test certificate", encoding="utf-8")
        self.key_file.write_text("test private key", encoding="utf-8")
        self.environment = mock.patch.dict(
            os.environ,
            {
                TLS_CERT_FILE_ENV: str(self.cert_file),
                TLS_KEY_FILE_ENV: str(self.key_file),
            },
        )
        self.environment.start()
        self.addCleanup(self.environment.stop)

    def _runtime_patches(self, module, *, reload_enabled):
        return (
            mock.patch.object(module, "configure_windows_dpi_awareness"),
            mock.patch.object(module, "configure_logging", return_value=Path("log")),
            mock.patch.object(module, "hide_console_window"),
            mock.patch.object(
                module,
                "server_settings",
                return_value=ServerSettings(
                    host="127.0.0.1",
                    port=8003,
                    reload=reload_enabled,
                ),
            ),
            _mock_uvicorn_run(),
        )

    def _assert_tls_arguments(self, uvicorn_run):
        self.assertEqual(
            uvicorn_run.call_args.kwargs["ssl_certfile"],
            str(self.cert_file),
        )
        self.assertEqual(
            uvicorn_run.call_args.kwargs["ssl_keyfile"],
            str(self.key_file),
        )

    def test_executable_launcher_starts_uvicorn_with_tls(self):
        patches = self._runtime_patches(launcher, reload_enabled=False)
        with patches[0], patches[1], patches[2], patches[3], patches[4] as run:
            launcher.main()

        self._assert_tls_arguments(run)

    def test_executable_entrypoint_enables_frozen_multiprocessing_first(self):
        calls = []
        with (
            mock.patch.object(
                launcher.multiprocessing,
                "freeze_support",
                side_effect=lambda: calls.append("freeze_support"),
            ),
            mock.patch.object(
                launcher,
                "main",
                side_effect=lambda: calls.append("main"),
            ),
        ):
            launcher._frozen_main()

        self.assertEqual(calls, ["freeze_support", "main"])

    def test_source_launcher_starts_uvicorn_with_tls(self):
        patches = self._runtime_patches(run_server, reload_enabled=False)
        with patches[0], patches[1], patches[2], patches[3], patches[4] as run:
            run_server.main()

        self._assert_tls_arguments(run)

    def test_source_reload_starts_uvicorn_with_tls(self):
        patches = self._runtime_patches(run_server, reload_enabled=True)
        with patches[0], patches[1], patches[2], patches[3], patches[4] as run:
            run_server.main()

        self.assertEqual(run.call_args.args[0], "computer_controller.main:app")
        self.assertTrue(run.call_args.kwargs["reload"])
        self._assert_tls_arguments(run)

    def test_executable_launcher_rejects_missing_tls_material(self):
        with mock.patch.dict(
            os.environ,
            {TLS_CERT_FILE_ENV: "", TLS_KEY_FILE_ENV: ""},
        ):
            patches = self._runtime_patches(launcher, reload_enabled=False)
            with (
                patches[0],
                patches[1],
                patches[2],
                patches[3],
                patches[4] as run,
                self.assertRaisesRegex(RuntimeError, "are required"),
            ):
                launcher.main()

        run.assert_not_called()

    def test_artifact_bundles_shared_tls_helper(self):
        spec = (
            REPO_ROOT
            / "computer_controller"
            / "packaging"
            / "computer_controller.spec"
        ).read_text(encoding="utf-8")
        self.assertIn('"service_transport"', spec)


if __name__ == "__main__":
    unittest.main()
