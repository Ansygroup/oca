"""
Error handling decorators for API endpoints.
"""

import functools
from fastapi import HTTPException


def handle_pyautogui_error(func):
    """Error handling decorator for PyAutoGUI operations."""

    @functools.wraps(func)
    def wrapper(*args, **kwargs):
        try:
            return func(*args, **kwargs)
        except HTTPException:
            # Preserve intentional API validation/status responses. Only
            # unexpected input-backend errors should be converted to 500.
            raise
        except Exception as e:
            raise HTTPException(status_code=500, detail=f"Operation failed: {str(e)}")

    return wrapper
