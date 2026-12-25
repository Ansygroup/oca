"""Stateless system clipboard routes."""

from fastapi import APIRouter, HTTPException
from models.schemas import ClipboardWriteRequest
from services.clipboard_service import (
    ClipboardOperationError,
    ClipboardUnavailableError,
    read_clipboard_text,
    write_clipboard_text,
)


router = APIRouter(prefix="/clipboard", tags=["clipboard"])


@router.post("/read")
def read_clipboard():
    try:
        return {"status": "success", "text": read_clipboard_text()}
    except ClipboardUnavailableError as exc:
        raise HTTPException(status_code=503, detail=str(exc)) from exc
    except ClipboardOperationError as exc:
        raise HTTPException(status_code=500, detail=str(exc)) from exc


@router.post("/write")
def write_clipboard(request: ClipboardWriteRequest):
    try:
        write_clipboard_text(request.text)
        return {"status": "success", "length": len(request.text)}
    except ClipboardUnavailableError as exc:
        raise HTTPException(status_code=503, detail=str(exc)) from exc
    except ClipboardOperationError as exc:
        raise HTTPException(status_code=500, detail=str(exc)) from exc
    except ValueError as exc:
        raise HTTPException(status_code=400, detail=str(exc)) from exc
