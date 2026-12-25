"""
Download API endpoints for browser use.
"""

from fastapi import APIRouter, HTTPException
from models.schemas import DownloadStatusRequest, StateRequest
from core.lifespan import get_session
import logging

logger = logging.getLogger(__name__)

router = APIRouter(prefix="/download", tags=["download"])


@router.post("/get_status")
async def get_download_status(request: DownloadStatusRequest):
    """Get the status of a specific download."""
    try:
        browser_use = get_session(request.session_id)
        if not browser_use:
            raise HTTPException(status_code=404, detail="Session not found")

        result = await browser_use.get_download_status(request.download_id)
        if result.error:
            raise HTTPException(status_code=result.status_code, detail=result.error)

        return {"result": result.output}

    except HTTPException:
        raise
    except Exception as e:
        logger.error(f"Error getting download status: {e}")
        raise HTTPException(
            status_code=500, detail=f"Failed to get download status: {str(e)}"
        )


@router.post("/get_all")
async def get_all_downloads(request: StateRequest):
    """Get all downloads for a session."""
    try:
        browser_use = get_session(request.session_id)
        if not browser_use:
            raise HTTPException(status_code=404, detail="Session not found")

        result = await browser_use.get_all_downloads()
        if result.error:
            raise HTTPException(status_code=result.status_code, detail=result.error)

        return {"result": result.output}

    except HTTPException:
        raise
    except Exception as e:
        logger.error(f"Error getting all downloads: {e}")
        raise HTTPException(
            status_code=500, detail=f"Failed to get all downloads: {str(e)}"
        )


@router.post("/get_progress")
async def get_download_progress(request: DownloadStatusRequest):
    """Get the progress of a specific download."""
    try:
        browser_use = get_session(request.session_id)
        if not browser_use:
            raise HTTPException(status_code=404, detail="Session not found")

        result = await browser_use.get_download_progress(request.download_id)
        if result.error:
            raise HTTPException(status_code=result.status_code, detail=result.error)

        return {"result": result.output}

    except HTTPException:
        raise
    except Exception as e:
        logger.error(f"Error getting download progress: {e}")
        raise HTTPException(
            status_code=500, detail=f"Failed to get download progress: {str(e)}"
        )
