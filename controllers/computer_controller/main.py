"""Production FastAPI application for the Phase 1 interaction surface."""

from __future__ import annotations

from fastapi import FastAPI

from computer_controller import __version__
from computer_controller.api.auth import bearer_admission, install_bearer_openapi
from computer_controller.api.action_routes import router as action_router
from computer_controller.api.health_routes import router as health_router
from computer_controller.api.diagnostic_routes import router as diagnostic_router
from computer_controller.api.read_routes import router as read_router
from computer_controller.api.responses import install_error_handlers
from computer_controller.core.lifespan import lifespan


app = FastAPI(
    title="Computer Interaction API",
    description=(
        "Independent state-bound Computer Interaction service."
    ),
    version=__version__,
    openapi_version="3.1.0",
    lifespan=lifespan,
)
app.middleware("http")(bearer_admission)
app.include_router(health_router)
app.include_router(diagnostic_router)
app.include_router(read_router)
app.include_router(action_router)
install_error_handlers(app)
install_bearer_openapi(app)
