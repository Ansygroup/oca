"""Pydantic models for Computer Use request validation."""

from typing import List

from pydantic import BaseModel, ConfigDict, Field, model_validator


class Position(BaseModel):
    x: int
    y: int


class TypeRequest(BaseModel):
    text: str


class KeyPressRequest(BaseModel):
    key: str  # Single key like 'enter', 'tab', 'esc', 'a', etc.


class HotkeyRequest(BaseModel):
    keys: List[
        str
    ]  # List of keys for combinations like ['ctrl', 'c'] or ['alt', 'tab']


class KeyDownUpRequest(BaseModel):
    key: str
    action: str  # 'down' or 'up'


class DragRequest(BaseModel):
    start_x: int
    start_y: int
    end_x: int
    end_y: int
    duration: float = 1.0  # seconds for the drag motion


class ScreenshotZoomRequest(BaseModel):
    """Crop and resize a temporarily retained captured PNG."""

    model_config = ConfigDict(extra="forbid")

    screenshot_id: str = Field(
        min_length=37,
        max_length=37,
        pattern=r"^shot_[0-9a-f]{32}$",
    )
    x: int = Field(ge=0)
    y: int = Field(ge=0)
    width: int = Field(ge=1)
    height: int = Field(ge=1)
    output_width: int = Field(ge=1, le=4096)


class ClipboardWriteRequest(BaseModel):
    text: str = Field(max_length=1_048_576)


class MouseScrollRequest(BaseModel):
    """A bounded vertical and/or horizontal scroll at an explicit coordinate."""

    x: int
    y: int
    dx: int = Field(default=0, ge=-10_000, le=10_000)
    dy: int = Field(default=0, ge=-10_000, le=10_000)

    @model_validator(mode="after")
    def require_nonzero_delta(self):
        if self.dx == 0 and self.dy == 0:
            raise ValueError("at least one of dx or dy must be non-zero")
        return self
