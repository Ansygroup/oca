"""
Main FastAPI application for the Terminal Use API.
"""

import asyncio
import logging
import sys

from api import command_routes, file_routes, operation_routes
from core.config import config
from core.lifespan import lifespan
from fastapi import FastAPI
from http_auth import install_bearer_auth_openapi, require_service_auth

# Set up logging
logging.basicConfig(
    level=getattr(logging, config.log_level.upper()),
    format="%(asctime)s - %(name)s - %(levelname)s - %(message)s",
)
logger = logging.getLogger(__name__)

if sys.platform == "win32":
    logger.info("Setting asyncio event loop policy for Windows")
    asyncio.set_event_loop_policy(asyncio.WindowsProactorEventLoopPolicy())

# Initialize FastAPI app with lifespan
app = FastAPI(
    title="Terminal Use API",
    description="API for executing terminal commands and file operations",
    version="1.0.0",
    lifespan=lifespan,
)
app.middleware("http")(require_service_auth)
install_bearer_auth_openapi(app)

# Include all route modules
logger.info("Including route modules...")
app.include_router(command_routes.router)
app.include_router(file_routes.router)
app.include_router(operation_routes.router)
logger.info("All route modules included successfully")


# Root endpoint
@app.get("/")
def root():
    """Root endpoint with API information."""
    return {
        "message": "Terminal Use API",
        "version": "1.0.0",
        "description": "API for executing terminal commands and file operations",
        "endpoints": {
            "command_execution": [
                "/command/execute",
                "/command/execute-async",
                "/command/working-directory",
            ],
            "file_operations": [
                "/file/read",
                "/file/write",
                "/file/is-directory",
                "/file/exists",
            ],
            "operation_management": [
                "/operation/{id}",
                "/operation/",
                "/operation/output",
                "/operation/state",
                "/operation/cleanup",
            ],
            "utility": ["/docs", "/health", "/status"],
        },
    }


# Health check endpoint
@app.get("/health")
def health():
    """Health check endpoint."""
    return {
        "status": "healthy",
        "message": "Terminal Use API is running",
        "version": "1.0.0",
        "python_version": sys.version,
    }


# Test endpoint for debugging
@app.get("/test")
def test():
    """Simple test endpoint to verify server is working."""
    return {"status": "ok", "message": "Server is running"}


@app.get("/status")
async def get_server_status():
    """Get overall server and terminal operator status."""
    from api.operation_routes import get_state

    try:
        state_response = await get_state()

        return {
            "server_status": "running",
            "terminal_operator_status": "active",
            "working_directory": state_response.working_directory,
            "state_info": state_response.output,
            "api_design": "RESTful API with organized endpoints",
            "endpoints": {
                "command_execution": {
                    "sync": "POST /command/execute",
                    "async": "POST /command/execute-async",
                    "working_directory": "GET /command/working-directory",
                },
                "file_operations": {
                    "read": "POST /file/read",
                    "write": "POST /file/write",
                    "is_directory": "POST /file/is-directory",
                    "exists": "POST /file/exists",
                },
                "operation_management": {
                    "status": "GET /operation/{id}",
                    "list_all": "GET /operation/",
                    "cancel": "DELETE /operation/{id}",
                    "output": "POST /operation/output",
                    "state": "POST /operation/state",
                    "cleanup": "POST /operation/cleanup",
                },
            },
            "usage_pattern": {
                "sync_operations": "Use POST /command/execute for immediate results",
                "async_operations": {
                    "step_1": "POST /command/execute-async to get operation_id",
                    "step_2": "GET /operation/{operation_id} to check status and get results",
                    "step_3": "DELETE /operation/{operation_id} to cancel if needed",
                },
            },
        }
    except Exception as e:
        return {
            "server_status": "running",
            "terminal_operator_status": "error",
            "error": str(e),
        }
