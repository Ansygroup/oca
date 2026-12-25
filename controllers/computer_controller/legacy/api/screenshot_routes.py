"""
Screenshot-related API endpoints.
"""

import pyautogui
from fastapi import APIRouter, HTTPException
from models.schemas import ScreenshotZoomRequest
from services.screenshot_service import (
    ScreenshotNotFoundError,
    capture_screenshot,
    zoom_screenshot,
)

router = APIRouter(prefix="/screenshot", tags=["screenshot"])


@router.get("/")
async def get_screenshot():
    """Capture the screen and return its base64 PNG and temporary ID."""
    try:
        return await capture_screenshot()
    except Exception as e:
        raise HTTPException(status_code=500, detail=f"Screenshot failed: {str(e)}")


@router.get("/screen")
def get_screen_size():
    """Get the screen size of the main display."""
    # Always use direct pyautogui call for screen size
    width, height = pyautogui.size()
    return {"width": width, "height": height}


@router.post("/zoom")
def zoom(request: ScreenshotZoomRequest):
    """Crop and resize a temporarily retained screenshot by ID."""
    try:
        return zoom_screenshot(
            screenshot_id=request.screenshot_id,
            x=request.x,
            y=request.y,
            width=request.width,
            height=request.height,
            output_width=request.output_width,
        )
    except ScreenshotNotFoundError as exc:
        raise HTTPException(status_code=404, detail=str(exc)) from exc
    except ValueError as exc:
        raise HTTPException(status_code=400, detail=str(exc)) from exc
