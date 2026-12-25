"""
Validation utilities for coordinates and input validation.
"""

from core.config import IS_WINDOWS, VK_CODES
from utils import get_screen_size


def validate_screen_coordinates(x: int, y: int) -> bool:
    """Check if coordinates are within screen bounds."""
    width, height = get_screen_size()
    return 0 <= x < width and 0 <= y < height


def get_vk_code(key: str) -> int:
    """Get virtual key code for a key.

    On Windows, returns the virtual key code.
    On other platforms, returns the character code.
    """
    if IS_WINDOWS and key.lower() in VK_CODES:
        return VK_CODES[key.lower()]
    elif len(key) == 1:
        return ord(key.upper())
    else:
        # For non-Windows or unmapped keys, return character code
        return ord(key[0].upper()) if key else 0
