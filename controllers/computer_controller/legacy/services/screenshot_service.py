"""Screenshot capture and bounded temporary image processing."""

import atexit
import base64
import logging
import os
import platform
import shutil
import subprocess
import tempfile
import threading
import warnings
from collections import OrderedDict
from io import BytesIO
from pathlib import Path
from uuid import uuid4

import pyautogui
from core.runtime import build_desktop_subprocess_env
from PIL import Image, UnidentifiedImageError

# Set up logging
logger = logging.getLogger(__name__)

MAX_RETAINED_SCREENSHOTS = 128
MAX_SINGLE_SCREENSHOT_BYTES = 50 * 1024 * 1024
MAX_TOTAL_RETAINED_SCREENSHOT_BYTES = 256 * 1024 * 1024
MAX_ZOOM_SOURCE_PIXELS = 50_000_000
MAX_ZOOM_OUTPUT_DIMENSION = 4096


class ScreenshotNotFoundError(LookupError):
    """Raised when a screenshot ID was never retained or has expired."""


class ScreenshotStore:
    """Thread-safe, insertion-ordered temporary storage for captured PNGs."""

    def __init__(
        self,
        *,
        max_items=MAX_RETAINED_SCREENSHOTS,
        max_total_bytes=MAX_TOTAL_RETAINED_SCREENSHOT_BYTES,
        root_dir=None,
    ):
        if max_items < 1:
            raise ValueError("max_items must be positive")
        if max_total_bytes < 1:
            raise ValueError("max_total_bytes must be positive")

        self._max_items = max_items
        self._max_total_bytes = max_total_bytes
        self._total_retained_bytes = 0
        self._configured_root = Path(root_dir) if root_dir is not None else None
        self._root = None
        self._entries = OrderedDict()
        self._lock = threading.RLock()

    def _ensure_root_locked(self):
        if self._root is None:
            if self._configured_root is None:
                self._root = Path(
                    tempfile.mkdtemp(prefix="noca-retained-screenshots-")
                )
            else:
                self._configured_root.mkdir(parents=True, exist_ok=True)
                self._root = self._configured_root
        return self._root

    def put(self, png_bytes):
        """Retain PNG bytes and return a new opaque screenshot ID."""
        if not isinstance(png_bytes, bytes) or not png_bytes:
            raise ValueError("screenshot PNG must be non-empty bytes")
        png_size = len(png_bytes)
        if png_size > MAX_SINGLE_SCREENSHOT_BYTES:
            raise ValueError("screenshot PNG is too large to retain")

        screenshot_id = f"shot_{uuid4().hex}"
        with self._lock:
            root = self._ensure_root_locked()
            path = root / f"{screenshot_id}.png"
            path.write_bytes(png_bytes)
            self._entries[screenshot_id] = (path, png_size)
            self._total_retained_bytes += png_size

            while (
                len(self._entries) > self._max_items
                or self._total_retained_bytes > self._max_total_bytes
            ):
                _, (evicted_path, evicted_size) = self._entries.popitem(last=False)
                self._total_retained_bytes -= evicted_size
                try:
                    evicted_path.unlink()
                except FileNotFoundError:
                    pass
                except OSError as exc:
                    logger.warning(
                        "Unable to remove evicted screenshot %s: %s",
                        evicted_path.name,
                        exc,
                    )

        return screenshot_id

    def get(self, screenshot_id):
        """Return retained PNG bytes or raise when the ID is absent/expired."""
        with self._lock:
            entry = self._entries.get(screenshot_id)
            if entry is None:
                raise ScreenshotNotFoundError(
                    "screenshot_id was not found or has expired"
                )
            path, size = entry
            try:
                return path.read_bytes()
            except FileNotFoundError as exc:
                self._entries.pop(screenshot_id, None)
                self._total_retained_bytes -= size
                raise ScreenshotNotFoundError(
                    "screenshot_id was not found or has expired"
                ) from exc

    @property
    def retained_count(self):
        with self._lock:
            return len(self._entries)

    def close(self):
        """Delete all retained files; safe to call more than once."""
        with self._lock:
            paths = tuple(path for path, _ in self._entries.values())
            self._entries.clear()
            self._total_retained_bytes = 0
            root = self._root
            self._root = None

        for path in paths:
            try:
                path.unlink()
            except FileNotFoundError:
                pass
            except OSError as exc:
                logger.warning(
                    "Unable to remove retained screenshot %s: %s", path.name, exc
                )

        if root is not None and self._configured_root is None:
            shutil.rmtree(root, ignore_errors=True)


_screenshot_store = ScreenshotStore()


def retain_screenshot(png_bytes):
    """Retain a captured PNG in the process-local bounded store."""
    return _screenshot_store.put(png_bytes)


def shutdown_screenshot_store():
    """Remove all temporarily retained screenshots."""
    _screenshot_store.close()


atexit.register(shutdown_screenshot_store)


def take_screenshot_linux():
    """Take a screenshot on Linux using multiple fallback methods."""
    descriptor, temp_file = tempfile.mkstemp(prefix="noca-screenshot-", suffix=".png")
    os.close(descriptor)
    os.remove(temp_file)

    # Get DISPLAY - default to :1 for VNC (not :0 which is usually physical display)
    display = os.environ.get("DISPLAY", ":1")

    # Get XAUTHORITY - needed for X11 authentication
    xauthority = os.environ.get("XAUTHORITY", os.path.expanduser("~/.Xauthority"))

    # PyInstaller bundles can poison LD_LIBRARY_PATH for external GTK tools.
    env = build_desktop_subprocess_env(display=display, xauthority=xauthority)

    logger.info(f"Taking screenshot with DISPLAY={display}, XAUTHORITY={xauthority}")

    # List of screenshot tools to try in order of preference
    screenshot_commands = [
        # scrot - simple and widely compatible
        (["scrot", "-o", temp_file], "scrot"),
        # import from ImageMagick - very compatible
        (["import", "-window", "root", temp_file], "ImageMagick import"),
        # xfce4-screenshooter - may have glib compatibility issues on some systems
        (["xfce4-screenshooter", "-f", "-s", temp_file], "xfce4-screenshooter"),
        # gnome-screenshot
        (["gnome-screenshot", "-f", temp_file], "gnome-screenshot"),
        # maim - modern screenshot tool
        (["maim", temp_file], "maim"),
    ]

    try:
        for cmd, tool_name in screenshot_commands:
            try:
                result = subprocess.run(
                    cmd,
                    capture_output=True,
                    text=True,
                    env=env,
                    timeout=10,
                )

                if result.returncode == 0 and os.path.exists(temp_file):
                    with Image.open(temp_file) as captured:
                        screenshot = captured.copy()
                    logger.info(f"Screenshot successful using {tool_name}")
                    return screenshot

                logger.warning(
                    f"{tool_name} failed with returncode {result.returncode}: {result.stderr}"
                )

            except FileNotFoundError:
                logger.debug(f"{tool_name} not found, trying next...")
            except subprocess.TimeoutExpired:
                logger.warning(f"{tool_name} timed out")
            except Exception as e:
                logger.warning(f"{tool_name} error: {e}")
            finally:
                if os.path.exists(temp_file):
                    os.remove(temp_file)
    finally:
        if os.path.exists(temp_file):
            os.remove(temp_file)

    raise Exception(
        "Screenshot failed. Please install one of: scrot, imagemagick, xfce4-screenshooter, gnome-screenshot, or maim"
    )


async def capture_screenshot():
    """Capture the main screen, retain it temporarily, and return its ID."""
    try:
        # Take screenshot with platform-specific handling
        if platform.system() == "Linux":
            screenshot = take_screenshot_linux()
        else:
            # For Windows and macOS, use standard pyautogui
            screenshot = pyautogui.screenshot()

        # Convert to bytes and base64
        img_byte_arr = BytesIO()
        screenshot.save(img_byte_arr, format="PNG")
        img_byte_arr = img_byte_arr.getvalue()
        screenshot_id = retain_screenshot(img_byte_arr)
        base64_screenshot = base64.b64encode(img_byte_arr).decode("utf-8")

        return {
            "status": "success",
            "screenshot": base64_screenshot,
            "screenshot_id": screenshot_id,
        }

    except Exception as e:
        raise Exception(f"Screenshot failed: {str(e)}")


def zoom_screenshot(
    *,
    screenshot_id: str,
    x: int,
    y: int,
    width: int,
    height: int,
    output_width: int,
) -> dict:
    """Crop and resize a temporarily retained captured PNG."""
    if x < 0 or y < 0 or width < 1 or height < 1:
        raise ValueError("zoom coordinates and dimensions must be positive")
    if output_width < 1 or output_width > MAX_ZOOM_OUTPUT_DIMENSION:
        raise ValueError("zoom output width is outside the service limit")
    encoded_image = _screenshot_store.get(screenshot_id)
    if len(encoded_image) > MAX_SINGLE_SCREENSHOT_BYTES:
        raise ValueError("retained screenshot is too large")

    try:
        with warnings.catch_warnings():
            warnings.simplefilter("error", Image.DecompressionBombWarning)
            with Image.open(BytesIO(encoded_image)) as source:
                if source.format != "PNG":
                    raise ValueError("screenshot must be a PNG image")
                if source.width * source.height > MAX_ZOOM_SOURCE_PIXELS:
                    raise ValueError("screenshot dimensions are too large")
                source.load()

                if x + width > source.width or y + height > source.height:
                    raise ValueError("zoom coordinates are outside the screenshot")

                output_height = max(1, round(height * output_width / width))
                if output_height > MAX_ZOOM_OUTPUT_DIMENSION:
                    raise ValueError("zoom output height is too large")

                crop = source.crop((x, y, x + width, y + height))
                resized = crop.resize(
                    (output_width, output_height),
                    resample=Image.Resampling.LANCZOS,
                )
                result_buffer = BytesIO()
                resized.save(result_buffer, format="PNG")
    except Image.DecompressionBombWarning as exc:
        raise ValueError("screenshot dimensions are too large") from exc
    except UnidentifiedImageError as exc:
        raise ValueError("screenshot must be a valid PNG image") from exc
    except OSError as exc:
        raise ValueError("screenshot PNG could not be decoded") from exc

    return {
        "status": "success",
        "screenshot_id": screenshot_id,
        "screenshot": base64.b64encode(result_buffer.getvalue()).decode("utf-8"),
        "width": output_width,
        "height": output_height,
    }
