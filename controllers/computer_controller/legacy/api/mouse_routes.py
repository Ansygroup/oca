"""Mouse-related API endpoints."""

import logging
import time

import pyautogui
from fastapi import APIRouter, HTTPException
from models.schemas import DragRequest, MouseScrollRequest, Position
from services.input_controller import (
    enhanced_click,
    enhanced_drag,
    physical_input_lock,
)
from utils.decorators import handle_pyautogui_error
from utils.validators import validate_screen_coordinates


logger = logging.getLogger(__name__)
router = APIRouter(prefix="/mouse", tags=["mouse"])


def _validate_explicit_position(x: int, y: int) -> None:
    if not validate_screen_coordinates(x, y):
        raise HTTPException(
            status_code=400,
            detail=f"Coordinates ({x}, {y}) are outside screen bounds",
        )


def _release_left_button_best_effort() -> None:
    try:
        pyautogui.mouseUp(button="left")
    except Exception:
        logger.exception("Failed to release the left mouse button after drag failure")


@router.post("/scroll")
@handle_pyautogui_error
def scroll(request: MouseScrollRequest):
    """Scroll horizontally and/or vertically at an explicit coordinate."""
    with physical_input_lock():
        _validate_explicit_position(request.x, request.y)
        pyautogui.moveTo(request.x, request.y)
        if request.dy:
            pyautogui.scroll(request.dy, x=request.x, y=request.y)
        if request.dx:
            pyautogui.hscroll(request.dx, x=request.x, y=request.y)
        return {
            "status": "success",
            "action": "scroll",
            "position": {"x": request.x, "y": request.y},
            "dx": request.dx,
            "dy": request.dy,
        }


@router.post("/moveTo")
@handle_pyautogui_error
def move_to(position: Position):
    """Move the mouse cursor to the specified position."""
    with physical_input_lock():
        logger.info("Received moveTo request: %s", position)
        width, height = pyautogui.size()
        if position.x < 0 or position.x >= width or position.y < 0 or position.y >= height:
            raise HTTPException(
                status_code=400,
                detail=(
                    f"Position ({position.x}, {position.y}) is out of screen bounds "
                    f"(0, 0, {width}, {height})"
                ),
            )

        pyautogui.moveTo(position.x, position.y)
        return {"status": "success", "position": {"x": position.x, "y": position.y}}


@router.post("/leftClick")
@handle_pyautogui_error
def left_click():
    """Perform a left click at the current cursor position."""
    with physical_input_lock():
        current_pos = pyautogui.position()
        success = enhanced_click(current_pos.x, current_pos.y, "left")
        if not success:
            pyautogui.click(button="left")
        return {"status": "success", "action": "left_click", "enhanced_mode": success}


@router.post("/rightClick")
@handle_pyautogui_error
def right_click():
    """Perform a right click at the current cursor position."""
    with physical_input_lock():
        current_pos = pyautogui.position()
        success = enhanced_click(current_pos.x, current_pos.y, "right")
        if not success:
            pyautogui.click(button="right")
        return {"status": "success", "action": "right_click", "enhanced_mode": success}


@router.post("/doubleClick")
@handle_pyautogui_error
def double_click():
    """Perform a double left click at the current cursor position."""
    with physical_input_lock():
        current_pos = pyautogui.position()
        success = enhanced_click(current_pos.x, current_pos.y, "left")
        if success:
            time.sleep(0.05)
            success = enhanced_click(current_pos.x, current_pos.y, "left")
        if not success:
            pyautogui.doubleClick()

        return {
            "status": "success",
            "action": "double_click",
            "enhanced_mode": success,
        }


@router.post("/drag")
@handle_pyautogui_error
def drag(request: DragRequest):
    """Drag between two explicit pixel positions."""
    with physical_input_lock():
        width, height = pyautogui.size()
        for label, x, y in (
            ("start", request.start_x, request.start_y),
            ("end", request.end_x, request.end_y),
        ):
            if x < 0 or x >= width or y < 0 or y >= height:
                raise HTTPException(
                    status_code=400,
                    detail=(
                        f"Drag {label} position ({x}, {y}) is out of screen bounds "
                        f"(0, 0, {width}, {height})"
                    ),
                )

        try:
            success = enhanced_drag(
                request.start_x,
                request.start_y,
                request.end_x,
                request.end_y,
                request.duration,
            )
            if not success:
                _release_left_button_best_effort()
                pyautogui.moveTo(request.start_x, request.start_y)
                pyautogui.dragTo(
                    request.end_x,
                    request.end_y,
                    duration=request.duration,
                    button="left",
                )
        except Exception:
            _release_left_button_best_effort()
            raise

        return {
            "status": "success",
            "action": "drag",
            "from": {"x": request.start_x, "y": request.start_y},
            "to": {"x": request.end_x, "y": request.end_y},
            "duration": request.duration,
            "enhanced_mode": success,
        }
