"""
Session management API endpoints for browser use.
"""

import logging
import time

from core.config import config
from core.lifespan import (
    add_session,
    get_session,
    get_sessions,
    remove_session,
)
from core.lifespan import (
    get_session_count as get_active_session_count,  # Import with alias to avoid naming conflict
)
from fastapi import APIRouter, HTTPException
from models.schemas import SessionInitiateRequest, SessionResponse, StateRequest
from services.browser_controller import BrowserUseUtil

logger = logging.getLogger(__name__)

router = APIRouter(prefix="/session", tags=["session"])


@router.post("/initiate", response_model=SessionResponse)
async def initiate_session(request: SessionInitiateRequest = SessionInitiateRequest()):
    """Initiate a new browser session with optional browser arguments."""
    try:
        sessions = get_sessions()

        # Numeric like before, but unique: whole seconds collided for sessions
        # started in the same second and replaced (and leaked) the earlier one.
        session_id = str(time.time_ns() // 1000)
        while session_id in sessions:
            session_id = str(int(session_id) + 1)

        # If max sessions reached, remove the oldest one
        if len(sessions) >= config.max_sessions:
            oldest_session_id = next(iter(sessions))
            oldest_browser_use = sessions[oldest_session_id]
            # Properly cleanup the browser resources
            await oldest_browser_use.cleanup()
            remove_session(oldest_session_id)
            logger.info(f"Removed oldest session: {oldest_session_id}")

        # Create new browser session with unique session_id and optional browser_args
        browser_use = BrowserUseUtil(
            session_id=session_id, browser_args=request.browser_args
        )
        add_session(session_id, browser_use)

        logger.info(
            f"Created new session: {session_id} with browser_args: {request.browser_args}"
        )
        return SessionResponse(session_id=session_id)

    except Exception as e:
        logger.error(f"Error creating session: {e}")
        raise HTTPException(
            status_code=500, detail=f"Failed to create session: {str(e)}"
        )


@router.post("/cleanup")
async def cleanup_session(request: StateRequest):
    """Clean up a specific browser session."""
    try:
        session_id = request.session_id
        browser_use = get_session(session_id)

        if not browser_use:
            raise HTTPException(status_code=404, detail="Session not found")

        # Cleanup browser resources
        await browser_use.cleanup()
        remove_session(session_id)

        logger.info(f"Cleaned up session: {session_id}")
        return {"result": f"Session {session_id} cleaned up successfully"}

    except HTTPException:
        raise
    except Exception as e:
        logger.error(f"Error cleaning up session: {e}")
        raise HTTPException(
            status_code=500, detail=f"Failed to cleanup session: {str(e)}"
        )


@router.get("/list")
async def list_sessions():
    """List all active sessions."""
    try:
        sessions = get_sessions()
        session_list = []

        for session_id, browser_use in sessions.items():
            try:
                session_info = {
                    "session_id": session_id,
                    "active_downloads": len(
                        getattr(browser_use, "active_downloads", {})
                    ),
                    "has_browser": getattr(browser_use, "browser", None) is not None,
                    "has_context": getattr(browser_use, "context", None) is not None,
                }
                session_list.append(session_info)
            except Exception as e:
                logger.warning(f"Error getting info for session {session_id}: {e}")
                # Add basic info even if there's an error
                session_list.append(
                    {
                        "session_id": session_id,
                        "error": "Unable to retrieve session details",
                    }
                )

        return {
            "total_sessions": len(session_list),
            "max_sessions": config.max_sessions,
            "sessions": session_list,
        }

    except Exception as e:
        logger.error(f"Error listing sessions: {e}")
        raise HTTPException(
            status_code=500, detail=f"Failed to list sessions: {str(e)}"
        )


@router.get("/count")
async def get_session_count():
    """Get the number of active sessions."""
    try:
        count = get_active_session_count()  # Use the aliased function
        return {"active_sessions": count, "max_sessions": config.max_sessions}
    except Exception as e:
        logger.error(f"Error getting session count: {e}")
        raise HTTPException(
            status_code=500, detail=f"Failed to get session count: {str(e)}"
        )
