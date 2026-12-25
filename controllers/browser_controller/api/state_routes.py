"""
State API endpoints for browser use.
"""

import logging

from core.lifespan import get_session
from fastapi import APIRouter, HTTPException
from models.schemas import StateRequest

logger = logging.getLogger(__name__)

router = APIRouter(prefix="/state", tags=["state"])


@router.post("/get_page_content")
async def get_page_content(request: StateRequest):
    """Get the content of the current page."""
    try:
        browser_use = get_session(request.session_id)
        if not browser_use:
            raise HTTPException(status_code=404, detail="Session not found")

        result = await browser_use.get_page_content()
        if result.error:
            raise HTTPException(status_code=result.status_code, detail=result.error)

        return {"result": result.output}

    except HTTPException:
        raise
    except Exception as e:
        logger.error(f"Error getting page content: {e}")
        raise HTTPException(
            status_code=500, detail=f"Failed to get page content: {str(e)}"
        )


@router.post("/get_current_state")
async def get_current_state(request: StateRequest):
    """Get the current state of the browser including URL, title, and screenshot."""
    try:
        browser_use = get_session(request.session_id)
        if not browser_use:
            raise HTTPException(status_code=404, detail="Session not found")

        result = await browser_use.get_current_state()
        if result.error:
            raise HTTPException(status_code=result.status_code, detail=result.error)

        return {"result": result.output, "screenshot": result.screenshot}

    except HTTPException:
        raise
    except Exception as e:
        logger.error(f"Error getting current state: {e}")
        raise HTTPException(
            status_code=500, detail=f"Failed to get current state: {str(e)}"
        )
