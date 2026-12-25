"""
Low-level input operations and enhanced input functions.
"""

import ctypes
import importlib.util
import logging
import os
import platform
import threading
import time
from contextlib import contextmanager

# Import core config
from core.config import (
    INPUT_KEYBOARD,
    INPUT_MOUSE,
    IS_LINUX,
    IS_MAC,
    IS_WINDOWS,
    KEYEVENTF_KEYUP,
    KEYEVENTF_SCANCODE,
    KEYEVENTF_UNICODE,
    KEYEVENTF_EXTENDEDKEY,
    MOUSEEVENTF_ABSOLUTE,
    MOUSEEVENTF_LEFTDOWN,
    MOUSEEVENTF_LEFTUP,
    MOUSEEVENTF_MOVE,
    MOUSEEVENTF_RIGHTDOWN,
    MOUSEEVENTF_RIGHTUP,
    PYWIN32_AVAILABLE,
    Input,
    Input_I,
    KeyBdInput,
    MouseInput,
    SendInput,
    user32,
)
from utils.validators import get_vk_code

# Set up logging
logger = logging.getLogger(__name__)

# Lazy imports to avoid initialization issues
pyautogui = None
XLIB_AVAILABLE = False
DISPLAY = None

_PHYSICAL_INPUT_LOCK = threading.RLock()
_INPUT_LOCK_STATE_GUARD = threading.Lock()
_INPUT_LOCK_OWNER: int | None = None
_INPUT_LOCK_DEPTH = 0
_INPUT_LOCK_WAITERS = 0


@contextmanager
def physical_input_lock():
    """Serialize one complete physical mouse or keyboard operation."""
    global _INPUT_LOCK_DEPTH, _INPUT_LOCK_OWNER, _INPUT_LOCK_WAITERS

    thread_id = threading.get_ident()
    with _INPUT_LOCK_STATE_GUARD:
        _INPUT_LOCK_WAITERS += 1
    _PHYSICAL_INPUT_LOCK.acquire()
    with _INPUT_LOCK_STATE_GUARD:
        _INPUT_LOCK_WAITERS -= 1
        if _INPUT_LOCK_OWNER == thread_id:
            _INPUT_LOCK_DEPTH += 1
        else:
            _INPUT_LOCK_OWNER = thread_id
            _INPUT_LOCK_DEPTH = 1

    try:
        yield
    finally:
        with _INPUT_LOCK_STATE_GUARD:
            _INPUT_LOCK_DEPTH -= 1
            if _INPUT_LOCK_DEPTH == 0:
                _INPUT_LOCK_OWNER = None
        _PHYSICAL_INPUT_LOCK.release()


def get_physical_input_lock_status() -> dict:
    """Return non-sensitive diagnostics for the process-wide input lock."""
    with _INPUT_LOCK_STATE_GUARD:
        return {
            "locked": _INPUT_LOCK_OWNER is not None,
            "waiters": _INPUT_LOCK_WAITERS,
        }


def get_input_backend_status() -> dict:
    """Probe input backend availability without emitting input."""
    pyautogui_available = _ensure_pyautogui()
    if IS_WINDOWS:
        native_backend = "sendinput" if SendInput is not None else None
    elif IS_LINUX:
        native_backend = "xlib_xtest" if _ensure_xlib() else None
    elif IS_MAC:
        native_backend = (
            "quartz" if importlib.util.find_spec("Quartz") is not None else None
        )
    else:
        native_backend = None

    available = native_backend is not None or pyautogui_available
    return {
        "mouse_available": available,
        "keyboard_available": available,
        "native_backend": native_backend,
        "pyautogui_available": pyautogui_available,
    }


def fix_xauthority_corruption():
    """Check .Xauthority file exists and has proper permissions."""
    xauth_path = os.path.expanduser("~/.Xauthority")

    # If .Xauthority is a directory, we have a problem
    if os.path.isdir(xauth_path):
        logger.error(
            f".Xauthority is a directory at {xauth_path}. Please run the setup script to fix this."
        )
        raise RuntimeError(
            ".Xauthority corruption detected. Please restart the service after fixing."
        )

    # Ensure the file exists with proper permissions
    if not os.path.exists(xauth_path):
        logger.warning(".Xauthority file not found, creating new one")
        open(xauth_path, "a").close()
        os.chmod(xauth_path, 0o600)

    return xauth_path


def get_pyautogui():
    """Get or initialize pyautogui."""
    global pyautogui
    if pyautogui is None:
        try:
            # Set DISPLAY if not set (common in SSH environments)
            # Use :1 to match the VNC server setup in linux_ssh_setup.py
            if platform.system() == "Linux" and not os.environ.get("DISPLAY"):
                os.environ["DISPLAY"] = ":1"
                logger.info("Set DISPLAY=:1 for Linux environment (VNC display)")

            # Handle Xauthority issues
            if platform.system() == "Linux":
                # Fix corrupted .Xauthority first
                xauth_path = fix_xauthority_corruption()

                if os.path.exists(xauth_path):
                    os.environ["XAUTHORITY"] = xauth_path
                    logger.info(f"Set XAUTHORITY={xauth_path}")
                else:
                    # Try to find Xauthority in common locations
                    possible_paths = [
                        "/tmp/.Xauthority",
                        f"/tmp/.Xauthority-{os.getuid()}",
                        "/var/run/gdm/auth-for-{}-*/database".format(
                            os.environ.get("USER", "root")
                        ),
                    ]
                    for path in possible_paths:
                        if os.path.exists(path):
                            os.environ["XAUTHORITY"] = path
                            logger.info(f"Set XAUTHORITY={path}")
                            break

            import pyautogui as _pyautogui

            pyautogui = _pyautogui

            # Configure PyAutoGUI settings
            from core.config import PYAUTOGUI_FAILSAFE, PYAUTOGUI_PAUSE

            pyautogui.FAILSAFE = PYAUTOGUI_FAILSAFE
            pyautogui.PAUSE = PYAUTOGUI_PAUSE

            logger.info("PyAutoGUI initialized successfully")
            return True
        except Exception as e:
            logger.error(f"Failed to initialize PyAutoGUI: {e}")
            return False
    return True


def _init_xlib():
    """Initialize Xlib with proper error handling."""
    global XLIB_AVAILABLE, DISPLAY
    if platform.system() != "Linux":
        return False

    try:
        from Xlib import display

        # Try to create display
        DISPLAY = display.Display()
        XLIB_AVAILABLE = True
        logger.info("Xlib initialized successfully")
        return True
    except Exception as e:
        logger.warning(f"Xlib not available: {e}")
        XLIB_AVAILABLE = False
        DISPLAY = None
        return False


# Import pywin32 modules if available on Windows
if IS_WINDOWS and PYWIN32_AVAILABLE:
    import win32api  # type: ignore
    import win32con  # type: ignore
    import win32gui  # type: ignore

# Initialize libraries on first use
_pyautogui_initialized = False
_xlib_initialized = False


def _ensure_pyautogui():
    """Ensure pyautogui is initialized before use."""
    global _pyautogui_initialized
    if not _pyautogui_initialized:
        _pyautogui_initialized = get_pyautogui()
    return _pyautogui_initialized


def _ensure_xlib():
    """Ensure Xlib is initialized before use."""
    global _xlib_initialized
    if not _xlib_initialized and IS_LINUX:
        _xlib_initialized = _init_xlib()
    return _xlib_initialized


def get_linux_display_info():
    """Get Linux display information for better coordinate handling."""
    if IS_LINUX:
        try:
            # Try to get display size using xrandr
            import subprocess

            result = subprocess.run(["xrandr"], capture_output=True, text=True)
            if result.returncode == 0:
                for line in result.stdout.split("\n"):
                    if " connected primary" in line or " connected" in line:
                        parts = line.split()
                        for part in parts:
                            if "x" in part and "+" in part:
                                resolution = part.split("+")[0]
                                width, height = map(int, resolution.split("x"))
                                return width, height
        except Exception:
            pass

    # Fallback to pyautogui
    if _ensure_pyautogui():
        return pyautogui.size()

    # Default fallback
    return 1920, 1080


def ensure_window_focus():
    """Try to ensure the active window has proper focus."""
    if IS_WINDOWS:
        try:
            if PYWIN32_AVAILABLE:
                # Get the foreground window
                hwnd = win32gui.GetForegroundWindow()
                if hwnd:
                    # Try to set focus
                    win32gui.SetFocus(hwnd)
                    win32gui.SetActiveWindow(hwnd)
                    time.sleep(0.1)
                    return True
            else:
                # Fallback to ctypes
                hwnd = user32.GetForegroundWindow()
                if hwnd:
                    user32.SetFocus(hwnd)
                    user32.SetActiveWindow(hwnd)
                    time.sleep(0.1)
                    return True
        except Exception as e:
            logger.error(f"Windows focus setting failed: {e}")

    elif IS_LINUX and _ensure_xlib() and XLIB_AVAILABLE:
        try:
            from Xlib import X

            # Get the focused window on Linux
            focused = DISPLAY.get_input_focus().focus
            if focused and focused != X.PointerRoot:
                # Ensure the window is raised
                focused.raise_window()
                DISPLAY.sync()
                time.sleep(0.05)
                return True
        except Exception as e:
            logger.error(f"Linux focus setting failed: {e}")

    return True  # On other platforms, assume focus is OK


def linux_click_xlib(x, y, button="left"):
    """Linux-specific click using Xlib for better reliability."""
    if not (IS_LINUX and _ensure_xlib() and XLIB_AVAILABLE):
        return False

    try:
        from Xlib import X
        from Xlib.ext import xtest

        # Map button names to X11 button numbers
        button_map = {
            "left": 1,
            "middle": 2,
            "right": 3,
        }
        button_num = button_map.get(button, 1)

        # Move mouse to position
        xtest.fake_input(DISPLAY, X.MotionNotify, x=x, y=y)
        DISPLAY.sync()
        time.sleep(0.01)

        # Click
        xtest.fake_input(DISPLAY, X.ButtonPress, button_num)
        DISPLAY.sync()
        time.sleep(0.01)

        xtest.fake_input(DISPLAY, X.ButtonRelease, button_num)
        DISPLAY.sync()

        return True
    except Exception as e:
        logger.error(f"Xlib click failed: {e}")
        return False


def send_mouse_input(x, y, button="left", action="click"):
    """Send mouse input using low-level SendInput API."""
    if not IS_WINDOWS:
        return False  # Not supported on non-Windows platforms

    try:
        # Convert screen coordinates to absolute coordinates (0-65535 range)
        screen_width = user32.GetSystemMetrics(0)  # SM_CXSCREEN
        screen_height = user32.GetSystemMetrics(1)  # SM_CYSCREEN

        abs_x = int((x * 65535) // screen_width)
        abs_y = int((y * 65535) // screen_height)

        extra = ctypes.c_ulong(0)

        # Move mouse to position
        ii_ = Input_I()
        ii_.mi = MouseInput(
            abs_x,
            abs_y,
            0,
            MOUSEEVENTF_MOVE | MOUSEEVENTF_ABSOLUTE,
            0,
            ctypes.pointer(extra),
        )
        move_input = Input(ctypes.c_ulong(INPUT_MOUSE), ii_)
        SendInput(1, ctypes.pointer(move_input), ctypes.sizeof(move_input))

        time.sleep(0.01)

        if action == "click" or action == "down":
            # Mouse down
            ii_ = Input_I()
            if button == "left":
                ii_.mi = MouseInput(
                    0, 0, 0, MOUSEEVENTF_LEFTDOWN, 0, ctypes.pointer(extra)
                )
            elif button == "right":
                ii_.mi = MouseInput(
                    0, 0, 0, MOUSEEVENTF_RIGHTDOWN, 0, ctypes.pointer(extra)
                )

            down_input = Input(ctypes.c_ulong(INPUT_MOUSE), ii_)
            SendInput(1, ctypes.pointer(down_input), ctypes.sizeof(down_input))

            time.sleep(0.01)

        if action == "click" or action == "up":
            # Mouse up
            ii_ = Input_I()
            if button == "left":
                ii_.mi = MouseInput(
                    0, 0, 0, MOUSEEVENTF_LEFTUP, 0, ctypes.pointer(extra)
                )
            elif button == "right":
                ii_.mi = MouseInput(
                    0, 0, 0, MOUSEEVENTF_RIGHTUP, 0, ctypes.pointer(extra)
                )

            up_input = Input(ctypes.c_ulong(INPUT_MOUSE), ii_)
            SendInput(1, ctypes.pointer(up_input), ctypes.sizeof(up_input))

        return True
    except Exception as e:
        logger.error(f"SendInput mouse failed: {e}")
        return False


def send_key_input(key_code, action="press", is_extended_key=False):
    """Send keyboard input using low-level SendInput API.

    Args:
        key_code: The scan code or virtual key code
        action: "press", "down", or "up"
        is_extended_key: Whether this is an extended key (like WIN, Ctrl, Alt)
    """
    if not IS_WINDOWS:
        return False  # Not supported on non-Windows platforms

    try:
        extra = ctypes.c_ulong(0)

        # Set flags based on key type
        base_flags = KEYEVENTF_SCANCODE
        if is_extended_key:
            base_flags |= KEYEVENTF_EXTENDEDKEY

        if action == "press" or action == "down":
            # Key down
            ii_ = Input_I()
            ii_.ki = KeyBdInput(0, key_code, base_flags, 0, ctypes.pointer(extra))
            down_input = Input(ctypes.c_ulong(INPUT_KEYBOARD), ii_)
            SendInput(1, ctypes.pointer(down_input), ctypes.sizeof(down_input))

            if action == "press":
                time.sleep(0.01)

        if action == "press" or action == "up":
            # Key up
            ii_ = Input_I()
            ii_.ki = KeyBdInput(
                0,
                key_code,
                base_flags | KEYEVENTF_KEYUP,
                0,
                ctypes.pointer(extra),
            )
            up_input = Input(ctypes.c_ulong(INPUT_KEYBOARD), ii_)
            SendInput(1, ctypes.pointer(up_input), ctypes.sizeof(up_input))

        return True
    except Exception as e:
        logger.error(f"SendInput keyboard failed: {e}")
        return False


def send_unicode_input(char):
    """Send Unicode character using SendInput API."""
    if not IS_WINDOWS:
        return False

    try:
        extra = ctypes.c_ulong(0)
        unicode_code = ord(char)

        # Unicode key down
        ii_ = Input_I()
        ii_.ki = KeyBdInput(
            0, unicode_code, KEYEVENTF_UNICODE, 0, ctypes.pointer(extra)
        )
        down_input = Input(ctypes.c_ulong(INPUT_KEYBOARD), ii_)
        SendInput(1, ctypes.pointer(down_input), ctypes.sizeof(down_input))

        # Unicode key up
        ii_ = Input_I()
        ii_.ki = KeyBdInput(
            0,
            unicode_code,
            KEYEVENTF_UNICODE | KEYEVENTF_KEYUP,
            0,
            ctypes.pointer(extra),
        )
        up_input = Input(ctypes.c_ulong(INPUT_KEYBOARD), ii_)
        SendInput(1, ctypes.pointer(up_input), ctypes.sizeof(up_input))

        return True
    except Exception as e:
        logger.error(f"SendInput Unicode failed: {e}")
        return False


def enhanced_click(x, y, button="left"):
    """Enhanced click function using platform-specific methods."""
    success = False
    methods_tried = []

    if IS_WINDOWS:
        # Method 1: Try SendInput API first (lowest level)
        try:
            success = send_mouse_input(x, y, button, "click")
            if success:
                methods_tried.append("sendinput: success")
            else:
                methods_tried.append("sendinput: failed")
        except Exception as e:
            methods_tried.append(f"sendinput: error - {e}")

        # Method 2: Try pywin32 mouse_event as fallback
        if not success and PYWIN32_AVAILABLE:
            try:
                win32api.SetCursorPos((x, y))
                time.sleep(0.01)

                if button == "left":
                    win32api.mouse_event(win32con.MOUSEEVENTF_LEFTDOWN, 0, 0, 0, 0)
                    time.sleep(0.01)
                    win32api.mouse_event(win32con.MOUSEEVENTF_LEFTUP, 0, 0, 0, 0)
                elif button == "right":
                    win32api.mouse_event(win32con.MOUSEEVENTF_RIGHTDOWN, 0, 0, 0, 0)
                    time.sleep(0.01)
                    win32api.mouse_event(win32con.MOUSEEVENTF_RIGHTUP, 0, 0, 0, 0)

                success = True
                methods_tried.append("pywin32: success")
            except Exception as e:
                methods_tried.append(f"pywin32: error - {e}")

    elif IS_LINUX:
        # Linux Method 1: Try Xlib first for better reliability
        if _ensure_xlib() and XLIB_AVAILABLE:
            try:
                success = linux_click_xlib(x, y, button)
                if success:
                    methods_tried.append("xlib: success")
                else:
                    methods_tried.append("xlib: failed")
            except Exception as e:
                methods_tried.append(f"xlib: error - {e}")

    # Final fallback to PyAutoGUI (works on all platforms)
    if not success:
        if _ensure_pyautogui():
            try:
                # Platform-specific optimizations
                if IS_LINUX:
                    # Linux-specific: Ensure we're not in a virtual terminal
                    if os.environ.get("DISPLAY"):
                        # Adjust pause for Linux
                        original_pause = pyautogui.PAUSE
                        pyautogui.PAUSE = 0.05  # Faster on Linux

                        # Move and click separately for better reliability
                        pyautogui.moveTo(x, y, duration=0.1)
                        time.sleep(0.05)
                        pyautogui.click(x, y, button=button)

                        pyautogui.PAUSE = original_pause
                        success = True
                        methods_tried.append("pyautogui-linux: success")
                    else:
                        methods_tried.append("pyautogui-linux: no DISPLAY")
                else:
                    # Windows/Mac path
                    if IS_WINDOWS:
                        ensure_window_focus()
                        time.sleep(0.1)

                    pyautogui.moveTo(x, y)
                    time.sleep(0.05)
                    pyautogui.click(x, y, button=button)
                    success = True
                    methods_tried.append("pyautogui: success")
            except Exception as e:
                methods_tried.append(f"pyautogui: error - {e}")
        else:
            methods_tried.append("pyautogui: initialization failed")

    logger.info(
        f"Click at ({x}, {y}) with button '{button}' - Methods: {methods_tried}"
    )
    return success


def enhanced_drag(start_x, start_y, end_x, end_y, duration=0.5):
    """Drag from (start_x, start_y) to (end_x, end_y) over `duration` seconds."""
    success = False
    methods_tried = []
    steps = max(10, int(duration * 20))
    step_delay = duration / steps

    if IS_WINDOWS:
        try:
            # Press mouse down at start position
            send_mouse_input(start_x, start_y, "left", "down")
            time.sleep(0.05)

            # Interpolate movement to end position
            screen_width = user32.GetSystemMetrics(0)
            screen_height = user32.GetSystemMetrics(1)
            for i in range(1, steps + 1):
                xi = int(start_x + (end_x - start_x) * i / steps)
                yi = int(start_y + (end_y - start_y) * i / steps)
                abs_x = int((xi * 65535) // screen_width)
                abs_y = int((yi * 65535) // screen_height)
                extra = ctypes.c_ulong(0)
                ii_ = Input_I()
                ii_.mi = MouseInput(
                    abs_x, abs_y, 0, MOUSEEVENTF_MOVE | MOUSEEVENTF_ABSOLUTE, 0, ctypes.pointer(extra)
                )
                move_input = Input(ctypes.c_ulong(INPUT_MOUSE), ii_)
                SendInput(1, ctypes.pointer(move_input), ctypes.sizeof(move_input))
                time.sleep(step_delay)

            # Release mouse at end position
            send_mouse_input(end_x, end_y, "left", "up")
            success = True
            methods_tried.append("sendinput: success")
        except Exception as e:
            methods_tried.append(f"sendinput: error - {e}")

    elif IS_MAC:
        try:
            import Quartz

            def _send(ev_type, x, y, btn):
                event = Quartz.CGEventCreateMouseEvent(None, ev_type, (x, y), btn)
                Quartz.CGEventPost(Quartz.kCGHIDEventTap, event)

            # Mouse down at start
            _send(Quartz.kCGEventLeftMouseDown, start_x, start_y, Quartz.kCGMouseButtonLeft)
            time.sleep(0.05)

            # Drag events along the interpolated path
            for i in range(1, steps + 1):
                xi = int(start_x + (end_x - start_x) * i / steps)
                yi = int(start_y + (end_y - start_y) * i / steps)
                _send(Quartz.kCGEventLeftMouseDragged, xi, yi, Quartz.kCGMouseButtonLeft)
                time.sleep(step_delay)

            # Mouse up at end
            _send(Quartz.kCGEventLeftMouseUp, end_x, end_y, Quartz.kCGMouseButtonLeft)
            success = True
            methods_tried.append("quartz: success")
        except Exception as e:
            methods_tried.append(f"quartz: error - {e}")

    elif IS_LINUX:
        if _ensure_xlib() and XLIB_AVAILABLE:
            try:
                from Xlib import X
                from Xlib.ext import xtest

                xtest.fake_input(DISPLAY, X.MotionNotify, x=start_x, y=start_y)
                DISPLAY.sync()
                time.sleep(0.05)
                xtest.fake_input(DISPLAY, X.ButtonPress, 1)
                DISPLAY.sync()

                for i in range(1, steps + 1):
                    xi = int(start_x + (end_x - start_x) * i / steps)
                    yi = int(start_y + (end_y - start_y) * i / steps)
                    xtest.fake_input(DISPLAY, X.MotionNotify, x=xi, y=yi)
                    DISPLAY.sync()
                    time.sleep(step_delay)

                xtest.fake_input(DISPLAY, X.ButtonRelease, 1)
                DISPLAY.sync()
                success = True
                methods_tried.append("xlib: success")
            except Exception as e:
                methods_tried.append(f"xlib: error - {e}")

    # PyAutoGUI universal fallback
    if not success and _ensure_pyautogui():
        try:
            if IS_LINUX and os.environ.get("DISPLAY"):
                original_pause = pyautogui.PAUSE
                pyautogui.PAUSE = 0.05
                pyautogui.moveTo(start_x, start_y, duration=0.1)
                time.sleep(0.05)
                pyautogui.dragTo(end_x, end_y, duration=duration, button="left")
                pyautogui.PAUSE = original_pause
                success = True
                methods_tried.append("pyautogui-linux: success")
            else:
                if IS_WINDOWS:
                    ensure_window_focus()
                    time.sleep(0.1)
                pyautogui.moveTo(start_x, start_y)
                time.sleep(0.05)
                pyautogui.dragTo(end_x, end_y, duration=duration, button="left")
                success = True
                methods_tried.append("pyautogui: success")
        except Exception as e:
            methods_tried.append(f"pyautogui: error - {e}")

    logger.info(
        f"Drag ({start_x},{start_y})→({end_x},{end_y}) duration={duration}s - Methods: {methods_tried}"
    )
    return success


def enhanced_key_press(key):
    """Enhanced key press function using platform-specific methods."""
    success = False
    methods_tried = []

    if IS_WINDOWS:
        # Method 1: Try SendInput API first (lowest level)
        try:
            vk_code = get_vk_code(key)
            # Try using scan code for SendInput
            scan_code = user32.MapVirtualKeyW(vk_code, 0)

            # Check if this is an extended key (WIN, Ctrl, Alt, arrow keys, etc.)
            extended_keys = [
                "win",
                "ctrl",
                "alt",
                "left",
                "right",
                "up",
                "down",
                "home",
                "end",
                "pageup",
                "pagedown",
                "insert",
                "delete",
            ]
            is_extended = key.lower() in extended_keys

            success = send_key_input(scan_code, "press", is_extended_key=is_extended)
            if success:
                methods_tried.append("sendinput: success")
            else:
                methods_tried.append("sendinput: failed")
        except Exception as e:
            methods_tried.append(f"sendinput: error - {e}")

        # Method 2: Try pywin32 keybd_event as fallback
        if not success and PYWIN32_AVAILABLE:
            try:
                vk_code = get_vk_code(key)
                win32api.keybd_event(vk_code, 0, 0, 0)
                time.sleep(0.01)
                win32api.keybd_event(vk_code, 0, win32con.KEYEVENTF_KEYUP, 0)
                success = True
                methods_tried.append("pywin32: success")
            except Exception as e:
                methods_tried.append(f"pywin32: error - {e}")

    # PyAutoGUI fallback (works on all platforms)
    if not success:
        if _ensure_pyautogui():
            try:
                if IS_LINUX:
                    # Linux-specific optimizations
                    if os.environ.get("DISPLAY"):
                        # Ensure window focus for Linux
                        ensure_window_focus()

                        # Adjust timing for Linux
                        original_pause = pyautogui.PAUSE
                        pyautogui.PAUSE = 0.02  # Faster key press on Linux

                        pyautogui.press(key)

                        pyautogui.PAUSE = original_pause
                        success = True
                        methods_tried.append("pyautogui-linux: success")
                    else:
                        methods_tried.append("pyautogui-linux: no DISPLAY")
                else:
                    # Windows/Mac path
                    if IS_WINDOWS:
                        ensure_window_focus()
                        time.sleep(0.1)
                    pyautogui.press(key)
                    success = True
                    methods_tried.append("pyautogui: success")
            except Exception as e:
                methods_tried.append(f"pyautogui: error - {e}")
        else:
            methods_tried.append("pyautogui: initialization failed")

    logger.info(f"Key press '{key}' - Methods: {methods_tried}")
    return success


def enhanced_hotkey(keys):
    """Enhanced hotkey function using platform-specific methods."""
    success = False
    methods_tried = []

    if IS_WINDOWS:
        # Method 1: Try SendInput API first (lowest level)
        try:
            # Get scan codes for all keys
            vk_codes = [get_vk_code(key) for key in keys]
            scan_codes = [user32.MapVirtualKeyW(vk, 0) for vk in vk_codes]

            # Check which keys are extended keys
            extended_keys = [
                "win",
                "ctrl",
                "alt",
                "left",
                "right",
                "up",
                "down",
                "home",
                "end",
                "pageup",
                "pagedown",
                "insert",
                "delete",
            ]
            extended_flags = [key.lower() in extended_keys for key in keys]

            # Press all keys down
            for scan_code, is_extended in zip(scan_codes, extended_flags):
                send_key_input(scan_code, "down", is_extended_key=is_extended)
                time.sleep(0.01)

            # Release all keys up (in reverse order)
            for scan_code, is_extended in zip(
                reversed(scan_codes), reversed(extended_flags)
            ):
                send_key_input(scan_code, "up", is_extended_key=is_extended)
                time.sleep(0.01)

            success = True
            methods_tried.append("sendinput: success")
        except Exception as e:
            methods_tried.append(f"sendinput: error - {e}")

        # Method 2: Try pywin32 keybd_event as fallback
        if not success and PYWIN32_AVAILABLE:
            try:
                # Press all keys down
                vk_codes = [get_vk_code(key) for key in keys]
                for vk_code in vk_codes:
                    win32api.keybd_event(vk_code, 0, 0, 0)
                    time.sleep(0.01)

                # Release all keys up (in reverse order)
                for vk_code in reversed(vk_codes):
                    win32api.keybd_event(vk_code, 0, win32con.KEYEVENTF_KEYUP, 0)
                    time.sleep(0.01)

                success = True
                methods_tried.append("pywin32: success")
            except Exception as e:
                methods_tried.append(f"pywin32: error - {e}")

    # PyAutoGUI fallback (works on all platforms)
    if not success:
        if _ensure_pyautogui():
            try:
                if IS_LINUX:
                    # Linux-specific optimizations
                    if os.environ.get("DISPLAY"):
                        ensure_window_focus()

                        # Adjust timing for Linux
                        original_pause = pyautogui.PAUSE
                        pyautogui.PAUSE = 0.02  # Faster on Linux

                        # Linux sometimes needs explicit key separation
                        if len(keys) > 2:
                            # For complex hotkeys, press keys individually
                            for key in keys[:-1]:
                                pyautogui.keyDown(key)
                                time.sleep(0.01)
                            pyautogui.press(keys[-1])
                            for key in reversed(keys[:-1]):
                                pyautogui.keyUp(key)
                                time.sleep(0.01)
                        else:
                            pyautogui.hotkey(*keys)

                        pyautogui.PAUSE = original_pause
                        success = True
                        methods_tried.append("pyautogui-linux: success")
                    else:
                        methods_tried.append("pyautogui-linux: no DISPLAY")
                else:
                    # Windows/Mac path
                    if IS_WINDOWS:
                        ensure_window_focus()
                        time.sleep(0.1)
                    pyautogui.hotkey(*keys)
                    success = True
                    methods_tried.append("pyautogui: success")
            except Exception as e:
                methods_tried.append(f"pyautogui: error - {e}")
        else:
            methods_tried.append("pyautogui: initialization failed")

    logger.info(f"Hotkey {'+'.join(keys)} - Methods: {methods_tried}")
    return success


def enhanced_type(text):
    """Enhanced type function using platform-specific methods."""
    success = False
    methods_tried = []

    if IS_WINDOWS:
        # Method 1: Try SendInput API first (lowest level)
        try:
            for char in text:
                if (
                    char.isalnum() or char in " .,!?\\\"':;/-_=()[]{}@#$%^&*+<>|`~"
                ):  # Include common special characters
                    if char.isalnum() or char == " ":
                        # Use scan code for alphanumeric and space
                        if char.isalpha() and char.isupper():
                            # Handle uppercase letters with Shift
                            shift_vk = 0x10  # VK_SHIFT
                            shift_scan = user32.MapVirtualKeyW(shift_vk, 0)

                            # Press Shift down
                            send_key_input(shift_scan, "down")
                            time.sleep(0.001)

                            # Press the letter key (use lowercase for VK code)
                            vk_code = get_vk_code(char.lower())
                            scan_code = user32.MapVirtualKeyW(vk_code, 0)
                            send_key_input(scan_code, "press")
                            time.sleep(0.001)

                            # Release Shift
                            send_key_input(shift_scan, "up")
                        else:
                            # Regular alphanumeric/space
                            vk_code = get_vk_code(char)
                            scan_code = user32.MapVirtualKeyW(vk_code, 0)
                            send_key_input(scan_code, "press")
                    else:
                        # Use Unicode input for special characters
                        send_unicode_input(char)
                    time.sleep(0.005)  # Small delay between characters
            success = True
            methods_tried.append("sendinput: success")
        except Exception as e:
            methods_tried.append(f"sendinput: error - {e}")

        # Method 2: Try pywin32 keybd_event as fallback
        if not success and PYWIN32_AVAILABLE:
            try:
                for char in text:
                    vk_code = ord(char.upper()) if char.isalnum() else ord(char)
                    win32api.keybd_event(vk_code, 0, 0, 0)
                    time.sleep(0.01)
                    win32api.keybd_event(vk_code, 0, win32con.KEYEVENTF_KEYUP, 0)
                    time.sleep(0.005)
                success = True
                methods_tried.append("pywin32: success")
            except Exception as e:
                methods_tried.append(f"pywin32: error - {e}")

    # PyAutoGUI fallback (works on all platforms)
    if not success:
        if _ensure_pyautogui():
            try:
                if IS_LINUX:
                    # Linux-specific optimizations
                    if os.environ.get("DISPLAY"):
                        ensure_window_focus()

                        # Adjust timing for Linux
                        original_pause = pyautogui.PAUSE
                        original_typewrite_pause = (
                            pyautogui.TYPEWRITE_PAUSE
                            if hasattr(pyautogui, "TYPEWRITE_PAUSE")
                            else None
                        )

                        pyautogui.PAUSE = 0.01  # Faster on Linux
                        if original_typewrite_pause is not None:
                            pyautogui.TYPEWRITE_PAUSE = 0.01

                        # Use typewrite for better Linux compatibility
                        pyautogui.typewrite(text, interval=0.01)

                        pyautogui.PAUSE = original_pause
                        if original_typewrite_pause is not None:
                            pyautogui.TYPEWRITE_PAUSE = original_typewrite_pause

                        success = True
                        methods_tried.append("pyautogui-linux: success")
                    else:
                        methods_tried.append("pyautogui-linux: no DISPLAY")
                else:
                    # Windows/Mac path
                    if IS_WINDOWS:
                        ensure_window_focus()
                        time.sleep(0.1)
                    pyautogui.write(text)
                    success = True
                    methods_tried.append("pyautogui: success")
            except Exception as e:
                methods_tried.append(f"pyautogui: error - {e}")
        else:
            methods_tried.append("pyautogui: initialization failed")

    logger.info(f"Type text (length: {len(text)}) - Methods: {methods_tried}")
    return success
