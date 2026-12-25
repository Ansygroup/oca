#!/usr/bin/env python3
"""Executable entry point for computer_controller."""

from __future__ import annotations

import logging
import multiprocessing

from computer_controller.core.runtime import (
    configure_logging,
    configure_windows_dpi_awareness,
    hide_console_window,
    server_settings,
)
from service_transport import uvicorn_tls_kwargs


def main() -> None:
    configure_windows_dpi_awareness()
    log_file = configure_logging()
    logger = logging.getLogger(__name__)
    hide_console_window()
    settings = server_settings()
    tls_kwargs = uvicorn_tls_kwargs()
    logger.info("Logging to %s", log_file)
    logger.info(
        "Starting Computer Interaction service on https://%s:%s",
        settings.host,
        settings.port,
    )
    import uvicorn

    from computer_controller.main import app

    uvicorn.run(
        app,
        host=settings.host,
        port=settings.port,
        log_level="info",
        http="h11",
        ws="none",
        **tls_kwargs,
    )


def _frozen_main() -> None:
    multiprocessing.freeze_support()
    main()


if __name__ == "__main__":
    _frozen_main()
