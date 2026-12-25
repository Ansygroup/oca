#!/usr/bin/env python3
"""
Run script for the Terminal Use API server.
"""

import asyncio
import os
import sys

# Add the current directory to Python path
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

import logging

import uvicorn
from service_transport import uvicorn_tls_kwargs
from core.config import config
from core.runtime import (
    configure_logging,
    hide_console_window,
    log_runtime_context,
    parse_env_flag,
    should_hide_console,
)

LOG_FILE = configure_logging()
logger = logging.getLogger(__name__)
logger.info("Terminal Use source-run logging configured at %s", LOG_FILE)

# Fix for Windows asyncio subprocess support
if sys.platform.startswith("win"):
    logger.info("Setting asyncio event loop policy for Windows subprocess support")
    asyncio.set_event_loop_policy(asyncio.WindowsProactorEventLoopPolicy())

if __name__ == "__main__":
    hide_console_window(logger)
    log_runtime_context(logger)

    reload_enabled = parse_env_flag(
        os.getenv("TERMINAL_USE_RELOAD"), default=True
    )
    if should_hide_console() and reload_enabled:
        logger.warning(
            "Disabling reload because hidden console mode was requested"
        )
        reload_enabled = False

    logger.info("Starting Terminal Use API server...")

    uvicorn.run(
        "main:app",
        host=config.host,
        port=config.port,
        reload=reload_enabled,
        log_level=config.log_level.lower(),
        ws="websockets",
        ws_max_size=1024 * 1024 * 1024,
        **uvicorn_tls_kwargs(),
    )
