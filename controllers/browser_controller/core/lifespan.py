"""
Lifespan management for the Browser Use API.
"""

from contextlib import asynccontextmanager
from collections import OrderedDict

import logging
from services.browser_controller import BrowserUseUtil

logger = logging.getLogger(__name__)

# Global session storage
sessions: OrderedDict = OrderedDict()


@asynccontextmanager
async def lifespan(app):
    """Manage application lifespan."""
    logger.info("Starting Browser Use API server...")

    # Startup
    try:
        logger.info("Initializing browser sessions storage...")
        # Any startup initialization can go here
        yield
    except Exception as e:
        logger.error(f"Error during startup: {e}")
        raise
    finally:
        # Shutdown
        logger.info("Shutting down Browser Use API server...")
        try:
            # Cleanup all active sessions
            for session_id, browser_util in list(sessions.items()):
                logger.info(f"Cleaning up session: {session_id}")
                try:
                    await browser_util.cleanup()
                except Exception as e:
                    logger.error(f"Error cleaning up session {session_id}: {e}")

            sessions.clear()
            logger.info("All sessions cleaned up successfully")
        except Exception as e:
            logger.error(f"Error during shutdown: {e}")


def get_sessions():
    """Get the global sessions dictionary."""
    return sessions


def add_session(session_id: str, browser_util: BrowserUseUtil):
    """Add a new session."""
    sessions[session_id] = browser_util


def remove_session(session_id: str):
    """Remove a session."""
    if session_id in sessions:
        del sessions[session_id]


def get_session(session_id: str) -> BrowserUseUtil:
    """Get a session by ID."""
    return sessions.get(session_id)


def get_session_count() -> int:
    """Get the number of active sessions."""
    return len(sessions)
