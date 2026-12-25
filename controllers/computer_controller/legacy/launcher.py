#!/usr/bin/env python3
"""
Launcher script for Computer Use service executable.
"""

import logging
import sys
from pathlib import Path

from core.runtime import configure_logging, hide_console_window, log_runtime_context

# Set up logging
LOG_FILE = configure_logging()
logger = logging.getLogger(__name__)
logger.info("Computer Use executable logging configured at %s", LOG_FILE)


def main():
    """Main entry point for the Computer Use service."""
    try:
        # Handle PyInstaller bundled vs normal execution
        if getattr(sys, "frozen", False):
            # Running in PyInstaller bundle
            bundle_dir = sys._MEIPASS
            # Add the bundle directory to Python path
            sys.path.insert(0, bundle_dir)
        else:
            # Running in normal Python environment
            current_dir = Path(__file__).parent
            sys.path.insert(0, str(current_dir))

        hide_console_window(logger)
        log_runtime_context(logger)

        # Import and run the FastAPI app
        import uvicorn
        from main import app

        logger.info("Starting Computer Use service on port 8000...")

        # Run the service
        uvicorn.run(
            app,
            host="0.0.0.0",
            port=8000,
            log_level="info",
            ws="websockets",
            ws_max_size=1024 * 1024 * 1024,
        )

    except Exception as e:
        logger.error(f"Failed to start Computer Use service: {e}")
        sys.exit(1)


if __name__ == "__main__":
    main()
