"""Shared mandatory TLS configuration for packaged NOCA services."""

from __future__ import annotations

import os
from collections.abc import Mapping
from pathlib import Path


TLS_CERT_FILE_ENV = "NOCA_SERVICE_TLS_CERT_FILE"
TLS_KEY_FILE_ENV = "NOCA_SERVICE_TLS_KEY_FILE"


def uvicorn_tls_kwargs(environ: Mapping[str, str] | None = None) -> dict[str, str]:
    """Return validated Uvicorn TLS arguments for HTTPS-only services."""
    values = os.environ if environ is None else environ
    cert_file = values.get(TLS_CERT_FILE_ENV, "").strip()
    key_file = values.get(TLS_KEY_FILE_ENV, "").strip()

    if not cert_file or not key_file:
        raise RuntimeError(
            f"{TLS_CERT_FILE_ENV} and {TLS_KEY_FILE_ENV} are required"
        )

    for variable, configured_path in (
        (TLS_CERT_FILE_ENV, cert_file),
        (TLS_KEY_FILE_ENV, key_file),
    ):
        path = Path(configured_path)
        if not path.is_file():
            raise RuntimeError(f"{variable} does not reference a readable file: {path}")

    return {"ssl_certfile": cert_file, "ssl_keyfile": key_file}
