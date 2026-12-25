"""Non-mutating service health route."""

import pyautogui
from fastapi import APIRouter
from fastapi.responses import JSONResponse
from services.input_controller import get_input_backend_status


router = APIRouter(prefix="/health", tags=["health"])


@router.get("")
def health():
    """Probe screen geometry and input backends without emitting input."""
    components: dict[str, dict] = {}
    try:
        width, height = pyautogui.size()
        screen_ready = width > 0 and height > 0
        components["screen"] = {
            "ready": screen_ready,
            "width": width,
            "height": height,
        }
    except Exception as exc:
        screen_ready = False
        components["screen"] = {
            "ready": False,
            "error": type(exc).__name__,
        }

    try:
        input_status = get_input_backend_status()
    except Exception as exc:
        input_status = {
            "mouse_available": False,
            "keyboard_available": False,
            "native_backend": None,
            "pyautogui_available": False,
        }
        components["input_probe"] = {
            "ready": False,
            "error": type(exc).__name__,
        }
    components["mouse"] = {"ready": input_status["mouse_available"]}
    components["keyboard"] = {"ready": input_status["keyboard_available"]}
    components["input_backend"] = {
        "native": input_status["native_backend"],
        "pyautogui": input_status["pyautogui_available"],
    }

    is_ready = (
        screen_ready
        and input_status["mouse_available"]
        and input_status["keyboard_available"]
    )
    return JSONResponse(
        status_code=200 if is_ready else 503,
        content={
            "status": "ready" if is_ready else "not_ready",
            "components": components,
        },
    )
