"""
Configuration and constants for the Computer Control API.
"""

import ctypes
import platform

# Platform detection
IS_WINDOWS = platform.system() == "Windows"
IS_LINUX = platform.system() == "Linux"
IS_MAC = platform.system() == "Darwin"

# PyAutoGUI settings
PYAUTOGUI_FAILSAFE = False
PYAUTOGUI_PAUSE = 0.1

# Windows-specific imports and configurations
if IS_WINDOWS:
    from ctypes import wintypes  # noqa: F401

    # Try to import pywin32 for low-level Windows API access
    try:
        import win32api  # type: ignore
        import win32con  # type: ignore
        import win32gui  # type: ignore

        PYWIN32_AVAILABLE = True
        print("pywin32 available - using low-level Windows API")
    except ImportError:
        PYWIN32_AVAILABLE = False
        print("Warning: pywin32 not available. Install with: pip install pywin32")

    # Low-level Windows API structures and functions for SendInput
    PUL = ctypes.POINTER(ctypes.c_ulong)

    class KeyBdInput(ctypes.Structure):
        _fields_ = [
            ("wVk", ctypes.c_ushort),
            ("wScan", ctypes.c_ushort),
            ("dwFlags", ctypes.c_ulong),
            ("time", ctypes.c_ulong),
            ("dwExtraInfo", PUL),
        ]

    class MouseInput(ctypes.Structure):
        _fields_ = [
            ("dx", ctypes.c_long),
            ("dy", ctypes.c_long),
            ("mouseData", ctypes.c_ulong),
            ("dwFlags", ctypes.c_ulong),
            ("time", ctypes.c_ulong),
            ("dwExtraInfo", PUL),
        ]

    class HardwareInput(ctypes.Structure):
        _fields_ = [
            ("uMsg", ctypes.c_ulong),
            ("wParamL", ctypes.c_short),
            ("wParamH", ctypes.c_ushort),
        ]

    class Input_I(ctypes.Union):
        _fields_ = [("ki", KeyBdInput), ("mi", MouseInput), ("hi", HardwareInput)]

    class Input(ctypes.Structure):
        _fields_ = [("type", ctypes.c_ulong), ("ii", Input_I)]

    # Windows API constants
    INPUT_MOUSE = 0
    INPUT_KEYBOARD = 1
    INPUT_HARDWARE = 2
    KEYEVENTF_EXTENDEDKEY = 0x0001
    KEYEVENTF_KEYUP = 0x0002
    KEYEVENTF_UNICODE = 0x0004
    KEYEVENTF_SCANCODE = 0x0008
    MOUSEEVENTF_MOVE = 0x0001
    MOUSEEVENTF_LEFTDOWN = 0x0002
    MOUSEEVENTF_LEFTUP = 0x0004
    MOUSEEVENTF_RIGHTDOWN = 0x0008
    MOUSEEVENTF_RIGHTUP = 0x0010
    MOUSEEVENTF_ABSOLUTE = 0x8000

    # Get SendInput function
    SendInput = ctypes.windll.user32.SendInput
    user32 = ctypes.windll.user32

    # Windows virtual key codes for special keys
    VK_CODES = {
        "enter": 0x0D,
        "return": 0x0D,
        "space": 0x20,
        "tab": 0x09,
        "backspace": 0x08,
        "delete": 0x2E,
        "esc": 0x1B,
        "escape": 0x1B,
        "shift": 0x10,
        "ctrl": 0xA2,
        "alt": 0xA4,
        "win": 0x5B,
        "left": 0x25,
        "up": 0x26,
        "right": 0x27,
        "down": 0x28,
        "home": 0x24,
        "end": 0x23,
        "pageup": 0x21,
        "pagedown": 0x22,
        "insert": 0x2D,
        "capslock": 0x14,
        "numlock": 0x90,
        "f1": 0x70,
        "f2": 0x71,
        "f3": 0x72,
        "f4": 0x73,
        "f5": 0x74,
        "f6": 0x75,
        "f7": 0x76,
        "f8": 0x77,
        "f9": 0x78,
        "f10": 0x79,
        "f11": 0x7A,
        "f12": 0x7B,
    }
else:
    # Non-Windows platforms
    PYWIN32_AVAILABLE = False
    SendInput = None
    user32 = None
    VK_CODES = {}

    # Define dummy classes to prevent import errors
    class Input:
        pass

    class Input_I:
        pass

    class MouseInput:
        pass

    class KeyBdInput:
        pass

    # Define dummy constants
    INPUT_MOUSE = INPUT_KEYBOARD = MOUSEEVENTF_MOVE = MOUSEEVENTF_ABSOLUTE = 0
    MOUSEEVENTF_LEFTDOWN = MOUSEEVENTF_LEFTUP = MOUSEEVENTF_RIGHTDOWN = (
        MOUSEEVENTF_RIGHTUP
    ) = 0
    KEYEVENTF_SCANCODE = KEYEVENTF_KEYUP = KEYEVENTF_UNICODE = KEYEVENTF_EXTENDEDKEY = 0
