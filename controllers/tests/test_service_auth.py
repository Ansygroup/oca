import os
import hashlib
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

try:
    from fastapi import FastAPI
    from fastapi.testclient import TestClient

    from http_auth import install_bearer_auth_openapi, require_service_auth
except ModuleNotFoundError as exc:
    if exc.name == "fastapi":
        FASTAPI_AVAILABLE = False
    else:
        raise
else:
    FASTAPI_AVAILABLE = True


def auth_test_app():
    app = FastAPI()
    app.middleware("http")(require_service_auth)
    install_bearer_auth_openapi(app)

    @app.get("/health")
    def health():
        return {"status": "healthy"}

    return app


@unittest.skipUnless(FASTAPI_AVAILABLE, "fastapi is not installed")
class ServiceAuthTests(unittest.TestCase):
    def test_verifier_authentication_and_strict_rejection_of_legacy_tokens(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "verifiers"
            marker = "synthetic-verifier-token"
            path.write_text("sha256:" + hashlib.sha256(marker.encode()).hexdigest() + "\n")
            with patch.dict(os.environ, {"NOCA_SERVICE_AUTH_TOKEN_FILE": str(path), "NOCA_SERVICE_CREDENTIAL_FORMAT": "sha256-v1"}, clear=True):
                client = TestClient(auth_test_app())
                self.assertEqual(client.get("/health", headers={"Authorization": "Bearer " + marker}).status_code, 200)
                self.assertEqual(client.get("/health", headers={"Authorization": "Bearer wrong"}).status_code, 403)
                self.assertNotIn(marker, path.read_text())
                path.write_text(marker + "\n")
                self.assertEqual(client.get("/health", headers={"Authorization": "Bearer " + marker}).status_code, 403)

    def test_fails_closed_without_token_file(self):
        with patch.dict(os.environ, {}, clear=True):
            response = TestClient(auth_test_app()).get("/health")

        self.assertEqual(response.status_code, 503)

    def test_docs_are_public_by_default(self):
        with patch.dict(os.environ, {}, clear=True):
            client = TestClient(auth_test_app())

            self.assertEqual(client.get("/docs").status_code, 200)
            self.assertEqual(client.get("/openapi.json").status_code, 200)
            self.assertEqual(client.get("/health").status_code, 503)

    def test_docs_can_be_disabled(self):
        with tempfile.TemporaryDirectory() as tmp:
            token_file = Path(tmp) / "service-auth-token"
            token_file.write_text("secret-token\n", encoding="utf-8")
            with patch.dict(
                os.environ,
                {
                    "NOCA_SERVICE_AUTH_TOKEN_FILE": str(token_file),
                    "NOCA_SERVICE_AUTH_PUBLIC_DOCS": "0",
                },
                clear=True,
            ):
                client = TestClient(auth_test_app())

                self.assertEqual(client.get("/docs").status_code, 401)
                self.assertEqual(client.get("/openapi.json").status_code, 401)

    def test_rejects_missing_and_wrong_bearer(self):
        with tempfile.TemporaryDirectory() as tmp:
            token_file = Path(tmp) / "service-auth-token"
            token_file.write_text("secret-token\n", encoding="utf-8")
            with patch.dict(
                os.environ,
                {"NOCA_SERVICE_AUTH_TOKEN_FILE": str(token_file)},
                clear=True,
            ):
                client = TestClient(auth_test_app())
                self.assertEqual(client.get("/health").status_code, 401)
                self.assertEqual(
                    client.get(
                        "/health", headers={"Authorization": "Bearer wrong"}
                    ).status_code,
                    403,
                )

    def test_accepts_configured_bearer(self):
        with tempfile.TemporaryDirectory() as tmp:
            token_file = Path(tmp) / "service-auth-token"
            token_file.write_text("\nsecret-token\n", encoding="utf-8")
            with patch.dict(
                os.environ,
                {"NOCA_SERVICE_AUTH_TOKEN_FILE": str(token_file)},
                clear=True,
            ):
                response = TestClient(auth_test_app()).get(
                    "/health", headers={"Authorization": "Bearer secret-token"}
                )

        self.assertEqual(response.status_code, 200)
        self.assertEqual(response.json(), {"status": "healthy"})

    def test_docs_can_be_public_when_explicitly_enabled(self):
        with tempfile.TemporaryDirectory() as tmp:
            token_file = Path(tmp) / "service-auth-token"
            token_file.write_text("secret-token\n", encoding="utf-8")
            with patch.dict(
                os.environ,
                {
                    "NOCA_SERVICE_AUTH_TOKEN_FILE": str(token_file),
                    "NOCA_SERVICE_AUTH_PUBLIC_DOCS": "1",
                },
                clear=True,
            ):
                client = TestClient(auth_test_app())

                self.assertEqual(client.get("/docs").status_code, 200)
                self.assertEqual(client.get("/openapi.json").status_code, 200)
                self.assertEqual(client.get("/health").status_code, 401)

    def test_openapi_includes_bearer_security_scheme(self):
        with tempfile.TemporaryDirectory() as tmp:
            token_file = Path(tmp) / "service-auth-token"
            token_file.write_text("secret-token\n", encoding="utf-8")
            with patch.dict(
                os.environ,
                {
                    "NOCA_SERVICE_AUTH_TOKEN_FILE": str(token_file),
                    "NOCA_SERVICE_AUTH_PUBLIC_DOCS": "1",
                },
                clear=True,
            ):
                response = TestClient(auth_test_app()).get("/openapi.json")

        security_schemes = response.json()["components"]["securitySchemes"]
        self.assertEqual(
            security_schemes["LuminaServiceBearerAuth"]["scheme"],
            "bearer",
        )


if __name__ == "__main__":
    unittest.main()
