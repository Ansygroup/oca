#!/usr/bin/env python3
"""
Launcher script for the Computer Control API server.
"""

import logging
import os

import uvicorn
from core.runtime import (
    configure_logging,
    hide_console_window,
    log_runtime_context,
    parse_env_flag,
    should_hide_console,
)


LOG_FILE = configure_logging()
logger = logging.getLogger(__name__)
logger.info("Computer Use source-run logging configured at %s", LOG_FILE)

if __name__ == "__main__":
    hide_console_window(logger)
    log_runtime_context(logger)

    reload_enabled = parse_env_flag(
        os.getenv("COMPUTER_USE_RELOAD"), default=False
    )
    if should_hide_console() and reload_enabled:
        logger.warning(
            "Disabling reload because hidden console mode was requested"
        )
        reload_enabled = False

    uvicorn.run(
        "main:app",
        host="0.0.0.0",
        port=8000,
        reload=reload_enabled,
        log_level="info",
        ws="websockets",
        ws_max_size=1024 * 1024 * 1024,
    )
