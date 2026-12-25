"""
Utility functions for the Computer Control API.
"""

import logging
import os
import platform
import shutil

logger = logging.getLogger(__name__)

# Global pyautogui instance
_pyautogui = None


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
    """Get pyautogui instance with proper initialization."""
    global _pyautogui

    if _pyautogui is not None:
        return _pyautogui

    try:
        # Set DISPLAY if not set (common in SSH environments)
        # Use :1 to match the VNC server setup in linux_ssh_setup.py
        if platform.system() == "Linux" and not os.environ.get("DISPLAY"):
            os.environ["DISPLAY"] = ":1"
            logger.info("Set DISPLAY=:1 for Linux environment (VNC display)")

        # Handle Xauthority issues on Linux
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

        # Import pyautogui
        import pyautogui

        _pyautogui = pyautogui

        # Configure PyAutoGUI settings
        from core.config import PYAUTOGUI_FAILSAFE, PYAUTOGUI_PAUSE

        _pyautogui.FAILSAFE = PYAUTOGUI_FAILSAFE
        _pyautogui.PAUSE = PYAUTOGUI_PAUSE

        logger.info("PyAutoGUI initialized successfully")
        return _pyautogui

    except Exception as e:
        logger.error(f"Failed to initialize PyAutoGUI: {e}")
        raise RuntimeError(f"PyAutoGUI initialization failed: {e}")


# Convenience function to get screen size with fallback
def get_screen_size():
    """Get screen size with fallback values."""
    try:
        pyautogui = get_pyautogui()
        return pyautogui.size()
    except Exception:
        # Return default size if pyautogui fails
        return 1920, 1080
