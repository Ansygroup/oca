"""
FastAPI lifespan management for startup and shutdown events.
"""

from contextlib import asynccontextmanager
from fastapi import FastAPI


@asynccontextmanager
async def lifespan(app: FastAPI):
    """Lifespan context manager for startup/shutdown events."""
    print("Starting up Computer Control API...")

    try:
        yield
    finally:
        try:
            from services.screenshot_service import shutdown_screenshot_store

            shutdown_screenshot_store()
        finally:
            print("Shutting down Computer Control API...")
