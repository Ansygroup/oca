"""OpenAPI helpers for bearer-authenticated Lumina services."""

from __future__ import annotations

from fastapi import FastAPI
from fastapi.openapi.utils import get_openapi


SECURITY_SCHEME_NAME = "LuminaServiceBearerAuth"


def install_bearer_auth_openapi(app: FastAPI) -> None:
    """Add a Swagger/OpenAPI bearer auth scheme for service endpoints."""

    def custom_openapi():
        if app.openapi_schema:
            return app.openapi_schema

        schema = get_openapi(
            title=app.title,
            version=app.version,
            description=app.description,
            routes=app.routes,
        )
        components = schema.setdefault("components", {})
        security_schemes = components.setdefault("securitySchemes", {})
        security_schemes[SECURITY_SCHEME_NAME] = {
            "type": "http",
            "scheme": "bearer",
            "bearerFormat": "opaque",
            "description": "Use the per-VM Lumina service token.",
        }

        for path_item in schema.get("paths", {}).values():
            for operation in path_item.values():
                if isinstance(operation, dict):
                    operation.setdefault("security", [{SECURITY_SCHEME_NAME: []}])

        app.openapi_schema = schema
        return app.openapi_schema

    app.openapi = custom_openapi
