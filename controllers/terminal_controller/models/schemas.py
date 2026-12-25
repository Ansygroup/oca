"""
Pydantic models for terminal use request validation and response schemas.
"""

from typing import Any, Dict, Optional

from pydantic import BaseModel, Field


class CommandRequest(BaseModel):
    """Request model for running terminal commands."""

    command: str = Field(..., description="Command to execute")
    timeout: Optional[float] = Field(
        default=300, description="Timeout in seconds (default: 5 minutes)"
    )
    working_directory: Optional[str] = Field(
        default=None, description="Working directory for command execution"
    )


class FileReadRequest(BaseModel):
    """Request model for reading files."""

    path: str = Field(..., description="Path to the file to read")
    encoding: Optional[str] = Field(default="utf-8", description="File encoding")


class FileWriteRequest(BaseModel):
    """Request model for writing files."""

    path: str = Field(..., description="Path to the file to write")
    content: str = Field(..., description="Content to write to the file")
    encoding: Optional[str] = Field(default="utf-8", description="File encoding")


class PathCheckRequest(BaseModel):
    """Request model for checking path properties."""

    path: str = Field(..., description="Path to check")


class OperationStatusRequest(BaseModel):
    """Request model for checking operation status."""

    operation_id: str = Field(..., description="Operation ID to check status for")


class TerminalResponse(BaseModel):
    """Base response model for terminal operations."""

    success: bool = Field(
        default=True, description="Whether the operation was successful"
    )
    output: Optional[str] = Field(default=None, description="Operation output")
    error: Optional[str] = Field(
        default=None, description="Error message if operation failed"
    )
    return_code: Optional[int] = Field(
        default=None, description="Return code for command operations"
    )
    working_directory: Optional[str] = Field(
        default=None, description="Current working directory"
    )


class AsyncOperationResponse(BaseModel):
    """Response model for asynchronous operations."""

    operation_id: str = Field(..., description="Unique operation identifier")
    operation_type: str = Field(..., description="Type of operation")
    status: str = Field(..., description="Operation status")
    timeout: Optional[float] = Field(default=None, description="Operation timeout")
    message: str = Field(..., description="Status message")
    next_steps: Optional[str] = Field(
        default=None, description="Instructions for next steps"
    )


class OperationStatusResponse(BaseModel):
    """Response model for operation status queries."""

    operation_id: str = Field(..., description="Unique operation identifier")
    command: str = Field(..., description="Command being executed")
    status: str = Field(..., description="Current status")
    started_at: float = Field(..., description="Timestamp when operation started")
    completed_at: Optional[float] = Field(
        default=None, description="Timestamp when operation completed"
    )
    timeout: Optional[float] = Field(
        default=None, description="Operation timeout in seconds"
    )
    result: Optional[TerminalResponse] = Field(
        default=None, description="Operation result when completed"
    )
    working_directory: str = Field(
        ..., description="Working directory for the operation"
    )
    elapsed_time: float = Field(..., description="Elapsed time in seconds")


class ActiveOperationsResponse(BaseModel):
    """Response model for listing active operations."""

    operations: Dict[str, Any] = Field(
        ..., description="Dictionary of active operations"
    )
    count: int = Field(..., description="Number of active operations")


class WorkingDirectoryResponse(BaseModel):
    """Response model for working directory queries."""

    working_directory: str = Field(..., description="Current working directory")
