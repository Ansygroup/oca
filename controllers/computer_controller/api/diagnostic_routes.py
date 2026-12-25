"""Debug-scoped, read-only Phase 1 diagnostic routes."""

from fastapi import APIRouter, Request
from fastapi.responses import JSONResponse

from computer_controller.api.context import require_scope
from computer_controller.api.responses import ApiError, ERROR_RESPONSES
from computer_controller.contracts.envelopes import SuccessEnvelope
from computer_controller.contracts.errors import ErrorCode
from computer_controller.contracts.health import (
    AccessibilityDiagnosticsData,
    InputConfigData,
    ValidKeysData,
)


router = APIRouter(tags=["diagnostics"])


def _success(request: Request, data):
    envelope = SuccessEnvelope(
        ok=True,
        request_id=request.state.request_id,
        data=data,
        warnings=[],
    )
    return JSONResponse(
        content=envelope.to_wire(),
        headers={"X-Request-Id": request.state.request_id},
    )


def _unavailable(operation):
    try:
        return operation()
    except RuntimeError:
        raise ApiError(
            ErrorCode.UNSUPPORTED_CAPABILITY,
            "The requested diagnostic source is unavailable.",
            {"capability": "diagnostics", "provider": "unavailable"},
        ) from None


@router.get(
    "/accessibility/diagnostics",
    response_model=SuccessEnvelope[AccessibilityDiagnosticsData],
    responses=ERROR_RESPONSES,
)
def accessibility_diagnostics(request: Request):
    require_scope(request, "computer.debug")
    return _success(
        request,
        _unavailable(request.app.state.diagnostics_service.accessibility),
    )


@router.get(
    "/debug/inputConfig",
    response_model=SuccessEnvelope[InputConfigData],
    responses=ERROR_RESPONSES,
)
def input_config(request: Request):
    require_scope(request, "computer.debug")
    deadline = max(1, request.app.state.clock.monotonic_ns()) + 10_000_000_000
    return _success(
        request,
        _unavailable(
            lambda: request.app.state.diagnostics_service.input_config(deadline)
        ),
    )


@router.get(
    "/debug/validKeys",
    response_model=SuccessEnvelope[ValidKeysData],
    responses=ERROR_RESPONSES,
)
def valid_keys(request: Request):
    require_scope(request, "computer.debug")
    return _success(
        request,
        _unavailable(request.app.state.diagnostics_service.valid_keys),
    )


__all__ = ["router"]
