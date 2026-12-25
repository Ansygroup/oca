"""
Navigation API endpoints for browser use.
"""

import logging

from core.lifespan import get_session
from fastapi import APIRouter, HTTPException
from models.schemas import (
    CloseTabRequest,
    NewTabRequest,
    ScrollToTextRequest,
    StateRequest,
    SwitchTabRequest,
    URLRequest,
)

logger = logging.getLogger(__name__)

router = APIRouter(prefix="/navigation", tags=["navigation"])


@router.post("/go_to_url")
async def go_to_url(request: URLRequest):
    """Navigate to a specific URL."""
    try:
        browser_use = get_session(request.session_id)
        if not browser_use:
            raise HTTPException(status_code=404, detail="Session not found")

        result = await browser_use.go_to_url(request.url)
        if result.error:
            raise HTTPException(status_code=result.status_code, detail=result.error)

        return {"result": result.output}

    except HTTPException:
        raise
    except Exception as e:
        logger.error(f"Error navigating to URL: {e}")
        raise HTTPException(
            status_code=500, detail=f"Failed to navigate to URL: {str(e)}"
        )


@router.post("/go_back")
async def go_back(request: StateRequest):
    """Navigate back in browser history."""
    try:
        browser_use = get_session(request.session_id)
        if not browser_use:
            raise HTTPException(status_code=404, detail="Session not found")

        result = await browser_use.go_back()
        if result.error:
            raise HTTPException(status_code=result.status_code, detail=result.error)

        return {"result": result.output}

    except HTTPException:
        raise
    except Exception as e:
        logger.error(f"Error going back: {e}")
        raise HTTPException(status_code=500, detail=f"Failed to go back: {str(e)}")


@router.post("/refresh")
async def refresh(request: StateRequest):
    """Refresh the current page."""
    try:
        browser_use = get_session(request.session_id)
        if not browser_use:
            raise HTTPException(status_code=404, detail="Session not found")

        result = await browser_use.refresh()
        if result.error:
            raise HTTPException(status_code=result.status_code, detail=result.error)

        return {"result": result.output}

    except HTTPException:
        raise
    except Exception as e:
        logger.error(f"Error refreshing page: {e}")
        raise HTTPException(status_code=500, detail=f"Failed to refresh page: {str(e)}")


@router.post("/scroll_to_text")
async def scroll_to_text(request: ScrollToTextRequest):
    """Scroll to specific text on the page."""
    try:
        browser_use = get_session(request.session_id)
        if not browser_use:
            raise HTTPException(status_code=404, detail="Session not found")

        result = await browser_use.scroll_to_text(request.text)
        if result.error:
            raise HTTPException(status_code=result.status_code, detail=result.error)

        return {"result": result.output}

    except HTTPException:
        raise
    except Exception as e:
        logger.error(f"Error scrolling to text: {e}")
        raise HTTPException(
            status_code=500, detail=f"Failed to scroll to text: {str(e)}"
        )


@router.post("/create_new_tab")
async def create_new_tab(request: NewTabRequest):
    """Create a new tab within the current browser session."""
    try:
        browser_use = get_session(request.session_id)
        if not browser_use:
            raise HTTPException(status_code=404, detail="Session not found")

        result = await browser_use.create_new_tab(request.url)
        if result.error:
            raise HTTPException(status_code=result.status_code, detail=result.error)

        return {"result": result.output}

    except HTTPException:
        raise
    except Exception as e:
        logger.error(f"Error creating new tab: {e}")
        raise HTTPException(
            status_code=500, detail=f"Failed to create new tab: {str(e)}"
        )


@router.post("/switch_tab")
async def switch_tab(request: SwitchTabRequest):
    """Switch to a specific tab by target ID."""
    try:
        browser_use = get_session(request.session_id)
        if not browser_use:
            raise HTTPException(status_code=404, detail="Session not found")

        result = await browser_use.switch_tab(request.target_id)
        if result.error:
            raise HTTPException(status_code=result.status_code, detail=result.error)

        return {"result": result.output}

    except HTTPException:
        raise
    except Exception as e:
        logger.error(f"Error switching tab: {e}")
        raise HTTPException(status_code=500, detail=f"Failed to switch tab: {str(e)}")


@router.post("/close_tab")
async def close_tab(request: CloseTabRequest):
    """Close a specific tab by target ID."""
    try:
        browser_use = get_session(request.session_id)
        if not browser_use:
            raise HTTPException(status_code=404, detail="Session not found")

        result = await browser_use.close_tab(request.target_id)
        if result.error:
            raise HTTPException(status_code=result.status_code, detail=result.error)

        return {"result": result.output}

    except HTTPException:
        raise
    except Exception as e:
        logger.error(f"Error closing tab: {e}")
        raise HTTPException(status_code=500, detail=f"Failed to close tab: {str(e)}")
