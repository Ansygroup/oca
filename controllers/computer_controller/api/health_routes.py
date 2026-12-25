"""Authenticated Phase 1 liveness and readiness routes."""

from fastapi import APIRouter, Request
from fastapi.responses import JSONResponse

from computer_controller.api.responses import ERROR_RESPONSES
from computer_controller.contracts.envelopes import SuccessEnvelope
from computer_controller.contracts.health import LiveData, ReadyData


router = APIRouter(prefix="/health", tags=["health"])


def _success(request: Request, data, *, status_code: int = 200):
    request_id = request.state.request_id
    envelope = SuccessEnvelope(
        ok=True,
        request_id=request_id,
        data=data,
        warnings=[],
    )
    return JSONResponse(
        status_code=status_code,
        content=envelope.to_wire(),
        headers={"X-Request-Id": request_id},
    )


@router.get(
    "/live",
    response_model=SuccessEnvelope[LiveData],
    response_model_exclude_unset=True,
    responses=ERROR_RESPONSES,
)
def live(request: Request):
    return _success(request, request.app.state.health_service.live())


@router.get(
    "/ready",
    response_model=SuccessEnvelope[ReadyData],
    response_model_exclude_unset=True,
    responses={**ERROR_RESPONSES, 503: {"model": SuccessEnvelope[ReadyData]}},
)
def ready(request: Request):
    data = request.app.state.health_service.ready()
    return _success(request, data, status_code=200 if data.ready else 503)


__all__ = ["router"]
