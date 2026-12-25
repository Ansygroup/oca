"""Shared HTTP authentication helpers for Lumina services."""

from .openapi import install_bearer_auth_openapi
from .middleware import require_service_auth

__all__ = ["install_bearer_auth_openapi", "require_service_auth"]
