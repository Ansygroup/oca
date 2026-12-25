"""
Command execution API endpoints for terminal use.
"""

import logging

from core.lifespan import get_terminal_service
from fastapi import APIRouter, HTTPException
from models.schemas import (
    AsyncOperationResponse,
    CommandRequest,
    TerminalResponse,
    WorkingDirectoryResponse,
)

logger = logging.getLogger(__name__)

router = APIRouter(prefix="/command", tags=["command"])


@router.post("/execute", response_model=TerminalResponse)
async def execute_command(request: CommandRequest):
    """Execute a terminal command synchronously."""
    try:
        terminal_service = get_terminal_service()
        if not terminal_service:
            raise HTTPException(
                status_code=503, detail="Terminal service not initialized"
            )

        result = await terminal_service.run_command(
            request.command,
            timeout=request.timeout,
            working_directory=request.working_directory,
        )

        return result

    except HTTPException:
        raise
    except Exception as e:
        logger.error(f"Error executing command: {e}")
        raise HTTPException(status_code=500, detail=str(e))


@router.post("/execute-async", response_model=AsyncOperationResponse)
async def execute_command_async(request: CommandRequest):
    """Start executing a terminal command asynchronously."""
    try:
        terminal_service = get_terminal_service()
        if not terminal_service:
            raise HTTPException(
                status_code=503, detail="Terminal service not initialized"
            )

        # Set working directory if specified
        if request.working_directory:
            if not terminal_service.set_working_directory(request.working_directory):
                raise HTTPException(
                    status_code=400,
                    detail=f"Invalid working directory: {request.working_directory}",
                )

        operation_id = await terminal_service.start_async_command(
            request.command, timeout=request.timeout
        )

        return AsyncOperationResponse(
            operation_id=operation_id,
            operation_type="command",
            status="started",
            timeout=request.timeout,
            message=f"Command '{request.command}' started asynchronously",
            next_steps=f"Use GET /operation/{operation_id} to check status",
        )

    except Exception as e:
        logger.error(f"Error starting async command: {e}")
        raise HTTPException(status_code=500, detail=str(e))


@router.get("/working-directory", response_model=WorkingDirectoryResponse)
async def get_working_directory():
    """Get current working directory."""
    try:
        terminal_service = get_terminal_service()
        if not terminal_service:
            raise HTTPException(
                status_code=503, detail="Terminal service not initialized"
            )

        return WorkingDirectoryResponse(
            working_directory=terminal_service.get_working_directory()
        )

    except Exception as e:
        logger.error(f"Error getting working directory: {e}")
        raise HTTPException(status_code=500, detail=str(e))


@router.post("/working-directory", response_model=WorkingDirectoryResponse)
async def set_working_directory(path: str):
    """Set working directory."""
    try:
        terminal_service = get_terminal_service()
        if not terminal_service:
            raise HTTPException(
                status_code=503, detail="Terminal service not initialized"
            )

        if not terminal_service.set_working_directory(path):
            raise HTTPException(
                status_code=400, detail=f"Invalid directory path: {path}"
            )

        return WorkingDirectoryResponse(
            working_directory=terminal_service.get_working_directory()
        )

    except HTTPException:
        raise
    except Exception as e:
        logger.error(f"Error setting working directory: {e}")
        raise HTTPException(status_code=500, detail=str(e))
