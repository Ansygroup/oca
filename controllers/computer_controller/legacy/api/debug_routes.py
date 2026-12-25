"""Read-only debug and input diagnostics."""

from fastapi import APIRouter
from core.runtime import get_runtime_context
from services.input_controller import (
    get_input_backend_status,
    get_physical_input_lock_status,
)
from core.config import PYWIN32_AVAILABLE
import pyautogui

router = APIRouter(prefix="/debug", tags=["debug"])


@router.get("/runtime")
def get_runtime():
    """Get runtime diagnostics for desktop-session troubleshooting."""
    return {"status": "success", "runtime": get_runtime_context()}


@router.get("/validKeys")
def get_valid_keys():
    """Get the list of valid key names that can be used with PyAutoGUI."""
    # PyAutoGUI's list of valid key names
    valid_keys = [
        # Alphabet keys
        "a",
        "b",
        "c",
        "d",
        "e",
        "f",
        "g",
        "h",
        "i",
        "j",
        "k",
        "l",
        "m",
        "n",
        "o",
        "p",
        "q",
        "r",
        "s",
        "t",
        "u",
        "v",
        "w",
        "x",
        "y",
        "z",
        # Number keys
        "0",
        "1",
        "2",
        "3",
        "4",
        "5",
        "6",
        "7",
        "8",
        "9",
        # Function keys
        "f1",
        "f2",
        "f3",
        "f4",
        "f5",
        "f6",
        "f7",
        "f8",
        "f9",
        "f10",
        "f11",
        "f12",
        # Arrow keys
        "left",
        "right",
        "up",
        "down",
        # Special keys
        "enter",
        "return",
        "space",
        "tab",
        "backspace",
        "delete",
        "esc",
        "escape",
        "shift",
        "ctrl",
        "alt",
        "cmd",
        "command",
        "win",
        "winleft",
        "winright",
        "home",
        "end",
        "pageup",
        "pagedown",
        "insert",
        # Numpad keys
        "num0",
        "num1",
        "num2",
        "num3",
        "num4",
        "num5",
        "num6",
        "num7",
        "num8",
        "num9",
        "numlock",
        "divide",
        "multiply",
        "subtract",
        "add",
        "decimal",
        "separator",
        # Other keys
        "capslock",
        "scrolllock",
        "pause",
        "printscreen",
        "menu",
        "volumemute",
        "volumedown",
        "volumeup",
        # Punctuation and symbols
        "!",
        "@",
        "#",
        "$",
        "%",
        "^",
        "&",
        "*",
        "(",
        ")",
        "-",
        "_",
        "=",
        "+",
        "[",
        "]",
        "{",
        "}",
        "\\",
        "|",
        ";",
        ":",
        "'",
        '"',
        ",",
        ".",
        "<",
        ">",
        "/",
        "?",
        "`",
        "~",
    ]

    return {
        "status": "success",
        "valid_keys": valid_keys,
        "note": "These are common key names. PyAutoGUI may support additional keys depending on your system.",
    }


@router.get("/inputConfig")
def get_input_config():
    """Get read-only input configuration and lock diagnostics."""
    return {
        "status": "success",
        "current_config": {
            "pyautogui_pause": pyautogui.PAUSE,
            "pyautogui_failsafe": pyautogui.FAILSAFE,
            "pywin32_available": PYWIN32_AVAILABLE,
            "backends": get_input_backend_status(),
            "physical_input_lock": get_physical_input_lock_status(),
        },
        "fullscreen_tips": [
            "Uses low-level SendInput API first for maximum game compatibility",
            "SendInput bypasses most game input blocking mechanisms",
            "Ensure the application has focus before sending input",
            "Some fullscreen games/apps run in exclusive mode and block all automation",
            "Try pressing Alt+Tab or Alt+Enter to exit fullscreen mode temporarily",
            "For games, try running them in windowed or borderless windowed mode",
            "Install pywin32 with: pip install pywin32",
        ],
        "troubleshooting": {
            "if_clicks_not_working": "Inspect the selected input backend and desktop session",
            "if_keys_not_working": "Try sending key combinations like Alt+Tab first",
            "if_nothing_works": "The app might be in exclusive fullscreen mode - try windowed mode",
        },
    }
