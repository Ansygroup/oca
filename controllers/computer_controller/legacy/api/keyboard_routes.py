"""Keyboard-related API endpoints."""

import pyautogui
from fastapi import APIRouter, HTTPException
from models.schemas import HotkeyRequest, KeyDownUpRequest, KeyPressRequest, TypeRequest
from services.input_controller import (
    enhanced_hotkey,
    enhanced_key_press,
    enhanced_type,
    physical_input_lock,
)
from utils.decorators import handle_pyautogui_error


router = APIRouter(prefix="/keyboard", tags=["keyboard"])


@router.post("/type")
@handle_pyautogui_error
def type_text(request: TypeRequest):
    """Type the specified text at the current cursor position."""
    with physical_input_lock():
        success = enhanced_type(request.text)
        if not success:
            pyautogui.write(request.text)
        return {
            "status": "success",
            "action": "type",
            "text": request.text,
            "enhanced_mode": success,
        }


@router.post("/keyPress")
@handle_pyautogui_error
def key_press(request: KeyPressRequest):
    """Press a single key."""
    with physical_input_lock():
        success = enhanced_key_press(request.key)
        if not success:
            pyautogui.press(request.key)
        return {
            "status": "success",
            "action": "key_press",
            "key": request.key,
            "enhanced_mode": success,
        }


@router.post("/hotkey")
@handle_pyautogui_error
def hotkey_combination(request: HotkeyRequest):
    """Press a combination of keys, such as Ctrl+C or Alt+Tab."""
    if len(request.keys) < 1:
        raise HTTPException(status_code=400, detail="At least one key must be specified")

    with physical_input_lock():
        success = enhanced_hotkey(request.keys)
        if not success:
            pyautogui.hotkey(*request.keys)
        return {
            "status": "success",
            "action": "hotkey",
            "keys": request.keys,
            "enhanced_mode": success,
        }


@router.post("/keyDown")
@handle_pyautogui_error
def key_down(request: KeyDownUpRequest):
    """Press and hold a key down."""
    if request.action.lower() != "down":
        raise HTTPException(status_code=400, detail="Action must be 'down' for this endpoint")

    with physical_input_lock():
        pyautogui.keyDown(request.key)
        return {"status": "success", "action": "key_down", "key": request.key}


@router.post("/keyUp")
@handle_pyautogui_error
def key_up(request: KeyDownUpRequest):
    """Release a key that was held down."""
    if request.action.lower() != "up":
        raise HTTPException(status_code=400, detail="Action must be 'up' for this endpoint")

    with physical_input_lock():
        pyautogui.keyUp(request.key)
        return {"status": "success", "action": "key_up", "key": request.key}


@router.post("/keyDownUp")
@handle_pyautogui_error
def key_down_up(request: KeyDownUpRequest):
    """Press or release a key based on the requested action."""
    normalized_action = request.action.lower()
    if normalized_action not in {"down", "up"}:
        raise HTTPException(status_code=400, detail="Action must be either 'down' or 'up'")

    with physical_input_lock():
        if normalized_action == "down":
            pyautogui.keyDown(request.key)
            action = "key_down"
        else:
            pyautogui.keyUp(request.key)
            action = "key_up"
        return {"status": "success", "action": action, "key": request.key}
