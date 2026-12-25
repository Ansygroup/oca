"""Universal Phase 1 HTTP envelope and validation handling."""

from __future__ import annotations

from collections.abc import Mapping

from fastapi import FastAPI, Request
from fastapi.exceptions import RequestValidationError
from fastapi.responses import JSONResponse

from computer_controller.contracts.envelopes import ErrorEnvelope
from computer_controller.contracts.errors import ErrorCode, build_error, error_http_status


class ApiError(RuntimeError):
    def __init__(
        self,
        code: ErrorCode,
        message: str,
        details: Mapping[str, object],
        *,
        retryable: bool | None = None,
    ) -> None:
        super().__init__(message)
        self.code = code
        self.message = message
        self.details = dict(details)
        self.retryable = retryable


ERROR_RESPONSES = {
    400: {"model": ErrorEnvelope},
    401: {"model": ErrorEnvelope},
    403: {"model": ErrorEnvelope},
    404: {"model": ErrorEnvelope},
    409: {"model": ErrorEnvelope},
    410: {"model": ErrorEnvelope},
    # Pin reason phrases: Python 3.13 renamed these HTTPStatus descriptions.
    413: {"model": ErrorEnvelope, "description": "Request Entity Too Large"},
    415: {"model": ErrorEnvelope},
    422: {"model": ErrorEnvelope, "description": "Unprocessable Entity"},
    429: {"model": ErrorEnvelope},
    500: {"model": ErrorEnvelope},
    503: {"model": ErrorEnvelope},
    504: {"model": ErrorEnvelope},
}


def error_response(
    request_id: str,
    code: ErrorCode,
    message: str,
    details: Mapping[str, object],
    *,
    retryable: bool | None = None,
) -> JSONResponse:
    envelope = ErrorEnvelope(
        ok=False,
        request_id=request_id,
        error=build_error(
            code=code,
            message=message,
            details=details,
            retryable=retryable,
        ),
    )
    return JSONResponse(
        status_code=error_http_status(code),
        content=envelope.to_wire(),
        headers={"X-Request-Id": request_id},
    )


def _request_id(request: Request) -> str:
    return request.state.request_id


def _validation_fields(exc: RequestValidationError) -> list[str]:
    fields = {
        ".".join(str(item) for item in error.get("loc", ()) if item != "body")
        or "request"
        for error in exc.errors()
    }
    return sorted(fields)[:128]


def install_error_handlers(app: FastAPI) -> None:
    @app.exception_handler(ApiError)
    async def api_error_handler(request: Request, exc: ApiError):
        return error_response(
            _request_id(request),
            exc.code,
            exc.message,
            exc.details,
            retryable=exc.retryable,
        )

    @app.exception_handler(RequestValidationError)
    async def validation_error_handler(
        request: Request,
        exc: RequestValidationError,
    ):
        return error_response(
            _request_id(request),
            ErrorCode.VALIDATION_ERROR,
            "The request did not match the strict route contract.",
            {"fields": _validation_fields(exc)},
        )

    @app.exception_handler(Exception)
    async def internal_error_handler(request: Request, exc: Exception):
        del exc
        request_id = _request_id(request)
        return error_response(
            request_id,
            ErrorCode.INTERNAL_ERROR,
            "The request could not be completed because of an internal error.",
            {
                "category": "unhandled_http_failure",
                "correlation_id": request_id,
            },
            retryable=False,
        )


__all__ = [
    "ApiError",
    "ERROR_RESPONSES",
    "error_response",
    "install_error_handlers",
]
