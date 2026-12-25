"""
Main FastAPI application for the Browser Use API.
"""

import asyncio
import logging
import sys

from api import (
    download_routes,
    interaction_routes,
    navigation_routes,
    session_routes,
    state_routes,
)
from core.lifespan import lifespan
from fastapi import FastAPI
from http_auth import install_bearer_auth_openapi, require_service_auth

# Set up logging
logging.basicConfig(level=logging.INFO)
logger = logging.getLogger(__name__)

# Set event loop policy for Windows
if sys.platform == "win32":
    logger.info("Setting asyncio event loop policy for Windows")
    asyncio.set_event_loop_policy(asyncio.WindowsProactorEventLoopPolicy())

# Initialize FastAPI app with lifespan
app = FastAPI(
    title="Browser Use API",
    description="API for controlling browser operations and web automation",
    version="1.0.0",
    lifespan=lifespan,
)
app.middleware("http")(require_service_auth)
install_bearer_auth_openapi(app)

# Include all route modules
logger.info("Including route modules...")
app.include_router(session_routes.router)
app.include_router(navigation_routes.router)
app.include_router(interaction_routes.router)
app.include_router(state_routes.router)
app.include_router(download_routes.router)
logger.info("All route modules included successfully")


# Root endpoint
@app.get("/")
def root():
    """Root endpoint with API information."""
    return {
        "message": "Browser Use API",
        "version": "1.0.0",
        "description": "API for controlling browser operations and web automation",
        "endpoints": {
            "session": "/session",
            "navigation": "/navigation",
            "interaction": "/interaction",
            "state": "/state",
            "download": "/download",
            "docs": "/docs",
            "health": "/health",
        },
    }


# Health check endpoint
@app.get("/health")
def health():
    """Health check endpoint."""
    return {
        "status": "healthy",
        "message": "Browser Use API is running",
        "version": "1.0.0",
    }


# Test endpoint for debugging
@app.get("/test")
def test():
    """Simple test endpoint to verify server is working."""
    return {"status": "ok", "message": "Server is running"}


# Test browser endpoint for debugging
@app.post("/test-browser")
def test_browser():
    """Simple test endpoint for browser operations."""
    return {"status": "ok", "message": "Browser test endpoint reached"}
