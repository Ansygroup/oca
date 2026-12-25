import tempfile
import unittest
from pathlib import Path

from service_transport import (
    TLS_CERT_FILE_ENV,
    TLS_KEY_FILE_ENV,
    uvicorn_tls_kwargs,
)


class ServiceTransportTests(unittest.TestCase):
    def test_tls_files_are_required(self):
        with self.assertRaisesRegex(RuntimeError, "are required"):
            uvicorn_tls_kwargs({})
        with self.assertRaisesRegex(RuntimeError, "are required"):
            uvicorn_tls_kwargs({TLS_CERT_FILE_ENV: "/tmp/server.pem"})
        with self.assertRaisesRegex(RuntimeError, "are required"):
            uvicorn_tls_kwargs({TLS_KEY_FILE_ENV: "/tmp/server-key.pem"})

    def test_tls_files_must_exist(self):
        with self.assertRaisesRegex(RuntimeError, TLS_CERT_FILE_ENV):
            uvicorn_tls_kwargs(
                {
                    TLS_CERT_FILE_ENV: "/missing/server.pem",
                    TLS_KEY_FILE_ENV: "/missing/server-key.pem",
                }
            )

    def test_returns_uvicorn_builtin_tls_arguments(self):
        with tempfile.TemporaryDirectory() as tmp:
            cert_file = Path(tmp) / "server.pem"
            key_file = Path(tmp) / "server-key.pem"
            cert_file.write_text("certificate", encoding="utf-8")
            key_file.write_text("private key", encoding="utf-8")

            self.assertEqual(
                uvicorn_tls_kwargs(
                    {
                        TLS_CERT_FILE_ENV: str(cert_file),
                        TLS_KEY_FILE_ENV: str(key_file),
                    }
                ),
                {
                    "ssl_certfile": str(cert_file),
                    "ssl_keyfile": str(key_file),
                },
            )


    def test_terminal_source_entrypoint_passes_tls_to_uvicorn(self):
        import subprocess
        import sys
        import os
        root = Path(__file__).resolve().parents[1]
        script = """
import runpy
from unittest.mock import patch
with patch('uvicorn.run') as run, patch('service_transport.uvicorn_tls_kwargs', return_value={'ssl_certfile':'cert.pem','ssl_keyfile':'key.pem'}):
    runpy.run_path('terminal_controller/run_server.py',run_name='__main__')
    assert run.call_args.kwargs['ssl_certfile']=='cert.pem'
    assert run.call_args.kwargs['ssl_keyfile']=='key.pem'
"""
        result = subprocess.run([sys.executable, '-c', script], cwd=root,
            env={**os.environ, 'PYTHONPATH':str(root)}, capture_output=True, text=True, timeout=30)
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)


if __name__ == "__main__":
    unittest.main()
