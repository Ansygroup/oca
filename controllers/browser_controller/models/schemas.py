"""
Pydantic models for browser use request validation and response schemas.
"""

from typing import List, Optional

from pydantic import BaseModel


class URLRequest(BaseModel):
    url: str
    session_id: str


class SessionInitiateRequest(BaseModel):
    browser_args: Optional[List[str]] = None


class SessionResponse(BaseModel):
    session_id: str


class ElementRequest(BaseModel):
    session_id: str
    index: int


class InputTextRequest(BaseModel):
    session_id: str
    index: int
    text: str


class ScrollRequest(BaseModel):
    session_id: str
    x: Optional[int] = 0
    y: Optional[int] = 500


class StateRequest(BaseModel):
    session_id: str


class ScrollToTextRequest(BaseModel):
    session_id: str
    text: str


class DownloadStatusRequest(BaseModel):
    session_id: str
    download_id: str


class SelectDropdownOptionRequest(BaseModel):
    session_id: str
    index: int
    option_index: str


class NewTabRequest(BaseModel):
    session_id: str
    url: Optional[str] = None


class SwitchTabRequest(BaseModel):
    session_id: str
    target_id: str


class CloseTabRequest(BaseModel):
    session_id: str
    target_id: str


class BrowserOpsResult(BaseModel):
    output: str = ""
    error: Optional[str] = None
    screenshot: Optional[str] = None

    def __str__(self):
        return f"Error: {self.error}" if self.error else self.output
