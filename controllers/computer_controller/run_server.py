#!/usr/bin/env python3
"""Source-mode entry point for the independent service."""

from __future__ import annotations

import logging

from computer_controller.core.runtime import (
    configure_logging,
    configure_windows_dpi_awareness,
    hide_console_window,
    server_settings,
)
from service_transport import uvicorn_tls_kwargs


def main() -> None:
    configure_windows_dpi_awareness()
    configure_logging()
    hide_console_window()
    settings = server_settings()
    tls_kwargs = uvicorn_tls_kwargs()
    import uvicorn

    if settings.reload:
        uvicorn.run(
            "computer_controller.main:app",
            host=settings.host,
            port=settings.port,
            reload=True,
            log_level="info",
            http="h11",
            ws="none",
            **tls_kwargs,
        )
        return
    from computer_controller.main import app

    logging.getLogger(__name__).info(
        "Starting Computer Interaction source server on https://%s:%s",
        settings.host,
        settings.port,
    )
    uvicorn.run(
        app,
        host=settings.host,
        port=settings.port,
        log_level="info",
        http="h11",
        ws="none",
        **tls_kwargs,
    )


if __name__ == "__main__":
    main()
