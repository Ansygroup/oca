"""
Main FastAPI application for the Computer Control API.
"""

import logging

from api import (
    clipboard_routes,
    debug_routes,
    health_routes,
    keyboard_routes,
    mouse_routes,
    screenshot_routes,
)
from core.lifespan import lifespan
from core.runtime import configure_logging, log_runtime_context
from fastapi import FastAPI
from http_auth import install_bearer_auth_openapi, require_service_auth

# Set up logging
LOG_FILE = configure_logging()
logger = logging.getLogger(__name__)
logger.info("Computer Use logging configured at %s", LOG_FILE)
log_runtime_context(logger)

# Initialize FastAPI app with lifespan
app = FastAPI(
    title="Computer Control API",
    description="API for controlling mouse and keyboard operations on the host machine",
    version="1.0.0",
    lifespan=lifespan,
)
app.middleware("http")(require_service_auth)
install_bearer_auth_openapi(app)

# Include all route modules
logger.info("Including route modules...")
app.include_router(mouse_routes.router)
app.include_router(keyboard_routes.router)
app.include_router(screenshot_routes.router)
app.include_router(debug_routes.router)
app.include_router(clipboard_routes.router)
app.include_router(health_routes.router)
logger.info("All route modules included successfully")


# Root endpoint
@app.get("/")
def root():
    """Root endpoint with API information."""
    return {
        "message": "Computer Control API",
        "version": "1.0.0",
        "description": "API for controlling mouse and keyboard operations on the host machine",
        "endpoints": {
            "mouse": "/mouse",
            "keyboard": "/keyboard",
            "screenshot": "/screenshot",
            "debug": "/debug",
            "clipboard": "/clipboard",
            "docs": "/docs",
            "health": "/health",
        },
    }
