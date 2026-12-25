"""Authenticated Phase 1 discovery, observation, and artifact routes."""

from __future__ import annotations

from typing import Annotated, Literal

from fastapi import APIRouter, Depends, Path as ApiPath, Query, Request, Response
from fastapi.responses import JSONResponse
from fastapi.exceptions import RequestValidationError
from pydantic import ConfigDict

from computer_controller.api.context import (
    request_auth,
    request_cancellation,
    require_any_scope,
    require_scope,
)
from computer_controller.api.json_body import strict_body_openapi, strict_json_body
from computer_controller.api.responses import ApiError, ERROR_RESPONSES
from computer_controller.contracts.envelopes import SuccessEnvelope
from computer_controller.contracts.errors import ErrorCode
from computer_controller.contracts.health import (
    AccessibilityCapabilitiesData,
    VisualCapabilitiesData,
)
from computer_controller.contracts.roots import (
    RootCapability,
    RootListData,
    RootQuery,
)
from computer_controller.contracts.scalars import (
    ArtifactId,
    RootId,
    RootKind,
)
from computer_controller.contracts.states import (
    ScreenGeometryData,
    SemanticExpandData,
    SemanticExpandRequest,
    SemanticInspectData,
    SemanticInspectRequest,
    SemanticObserveData,
    SemanticObserveRequest,
    SemanticReadTextData,
    SemanticReadTextRequest,
    SemanticSearchData,
    SemanticSearchRequest,
    VisualCaptureData,
    VisualCaptureQuery,
)
from computer_controller.services.http_artifacts import (
    HttpArtifactNotFound,
    HttpArtifactScopeRequired,
)
from computer_controller.services.http_surface import (
    HttpCapabilityUnavailable,
    HttpRootNotFound,
    HttpSurfaceRefusal,
)


router = APIRouter()

_ARTIFACT_SUCCESS_RESPONSE = {
    "description": "Base screenshot artifact bytes.",
    "content": {
        "image/png": {"schema": {"type": "string", "format": "binary"}},
        "image/jpeg": {"schema": {"type": "string", "format": "binary"}},
    },
}


class SuccessEnvelopeSemanticObserveData(SuccessEnvelope[SemanticObserveData]):
    """Stable OpenAPI component for the discriminated semantic result."""

    model_config = ConfigDict(title="SuccessEnvelope[SemanticObserveData]")


def _request_id(request: Request) -> str:
    return request.state.request_id


def _deadline(request: Request, milliseconds: int) -> int:
    return max(1, request.app.state.clock.monotonic_ns()) + milliseconds * 1_000_000


def _success(request: Request, data):
    request_id = _request_id(request)
    envelope = SuccessEnvelope(
        ok=True,
        request_id=request_id,
        data=data,
        warnings=[],
    )
    return JSONResponse(
        content=envelope.to_wire(),
        headers={"X-Request-Id": request_id},
    )


def _surface_call(operation):
    try:
        return operation()
    except HttpSurfaceRefusal as exc:
        raise ApiError(
            exc.code,
            exc.message,
            exc.details,
            retryable=exc.retryable,
        ) from None
    except HttpRootNotFound as exc:
        raise ApiError(
            ErrorCode.ROOT_NOT_FOUND,
            "The requested root was not found.",
            {"root_id": exc.root_id},
            retryable=False,
        ) from None
    except HttpCapabilityUnavailable as exc:
        raise ApiError(
            ErrorCode.UNSUPPORTED_CAPABILITY,
            "The requested Phase 1 capability is unavailable.",
            {"capability": exc.capability, "provider": exc.provider},
        ) from None
    except TimeoutError:
        raise ApiError(
            ErrorCode.DEADLINE_EXCEEDED,
            "The request deadline elapsed before a result was formed.",
            {"elapsed_ms": 0, "deadline_ms": 0},
            retryable=True,
        ) from None


def _capability_call(operation, capability: str):
    try:
        return operation()
    except RuntimeError:
        raise ApiError(
            ErrorCode.UNSUPPORTED_CAPABILITY,
            "The requested Phase 1 capability is unavailable.",
            {"capability": capability, "provider": "unavailable"},
        ) from None


def _root_query(**values) -> RootQuery:
    return RootQuery(
        **{key: value for key, value in values.items() if value is not None}
    )


def _list_roots(request: Request, query: RootQuery):
    auth = require_any_scope(
        request,
        {"computer.observe.semantic", "computer.observe.visual"},
    )
    cancellation = request_cancellation(request)
    data = _surface_call(
        lambda: request.app.state.http_service.roots(
            query.model_copy(update={"limit": 500}),
            principal_hash=auth.principal_hash,
            absolute_deadline_monotonic_ns=_deadline(request, 10_000),
            cancellation=cancellation,
        )
    )
    capabilities = set()
    if "computer.observe.semantic" in auth.scopes:
        capabilities.add(RootCapability.SEMANTIC_OBSERVE)
    if "computer.observe.visual" in auth.scopes:
        capabilities.add(RootCapability.VISUAL_OBSERVE)
    visible = [
        root
        for root in data.roots
        if capabilities.intersection(root.capabilities)
    ]
    return _success(
        request,
        RootListData(
            roots=visible[: query.limit],
            truncated=data.truncated or len(visible) > query.limit,
        ),
    )


@router.get(
    "/accessibility/windows",
    response_model=SuccessEnvelope[RootListData],
    response_model_exclude_unset=True,
    responses=ERROR_RESPONSES,
    tags=["accessibility"],
)
def accessibility_windows(
    request: Request,
    query: Annotated[str | None, Query(min_length=1, max_length=1_024)] = None,
    app_name: Annotated[str | None, Query(alias="app", min_length=1, max_length=1_024)] = None,
    bundle_id: Annotated[str | None, Query(min_length=1, max_length=1_024)] = None,
    pid: Annotated[int | None, Query(ge=1)] = None,
    include_transient: bool = False,
    limit: Annotated[int, Query(ge=1, le=500)] = 100,
):
    return _list_roots(
        request,
        _root_query(
            query=query,
            app=app_name,
            bundle_id=bundle_id,
            pid=pid,
            kind=RootKind.WINDOW,
            include_transient=include_transient,
            limit=limit,
        ),
    )


@router.get(
    "/accessibility/roots",
    response_model=SuccessEnvelope[RootListData],
    response_model_exclude_unset=True,
    responses=ERROR_RESPONSES,
    tags=["accessibility"],
)
def accessibility_roots(
    request: Request,
    query: Annotated[str | None, Query(min_length=1, max_length=1_024)] = None,
    app_name: Annotated[str | None, Query(alias="app", min_length=1, max_length=1_024)] = None,
    bundle_id: Annotated[str | None, Query(min_length=1, max_length=1_024)] = None,
    pid: Annotated[int | None, Query(ge=1)] = None,
    kind: RootKind | None = None,
    include_transient: bool = False,
    limit: Annotated[int, Query(ge=1, le=500)] = 100,
):
    return _list_roots(
        request,
        _root_query(
            query=query,
            app=app_name,
            bundle_id=bundle_id,
            pid=pid,
            kind=kind,
            include_transient=include_transient,
            limit=limit,
        ),
    )


@router.get(
    "/screenshot/",
    response_model=SuccessEnvelope[VisualCaptureData],
    response_model_exclude_unset=True,
    responses=ERROR_RESPONSES,
    tags=["screenshot"],
)
def screenshot(
    request: Request,
    root_id: RootId | None = None,
    display_id: Annotated[str | None, Query(min_length=1, max_length=256)] = None,
    media_type: Literal["image/png", "image/jpeg"] = "image/png",
    model_width: Annotated[int | None, Query(ge=1, le=1_000_000)] = None,
    deadline_ms: Annotated[int, Query(ge=100, le=30_000)] = 10_000,
):
    auth = require_scope(request, "computer.observe.visual")
    if root_id is not None and display_id is not None:
        raise RequestValidationError([{
            "type": "value_error",
            "loc": ("query", "root_id"),
            "msg": "root_id and display_id are mutually exclusive",
            "input": root_id,
        }])
    query = VisualCaptureQuery(
        **{
            key: value
            for key, value in {
                "root_id": root_id,
                "display_id": display_id,
                "media_type": media_type,
                "model_width": model_width,
                "deadline_ms": deadline_ms,
            }.items()
            if value is not None
        }
    )
    data = _surface_call(
        lambda: request.app.state.http_service.visual_capture(
            query,
            principal_hash=auth.principal_hash,
            absolute_deadline_monotonic_ns=_deadline(request, deadline_ms),
            cancellation=request_cancellation(request),
        )
    )
    return _success(request, data)


@router.get(
    "/screenshot/screen",
    response_model=SuccessEnvelope[ScreenGeometryData],
    responses=ERROR_RESPONSES,
    tags=["screenshot"],
)
def screenshot_screen(request: Request):
    require_scope(request, "computer.observe.visual")
    data = _surface_call(
        lambda: request.app.state.http_service.screen_geometry(
            absolute_deadline_monotonic_ns=_deadline(request, 10_000)
        )
    )
    return _success(request, data)


@router.post(
    "/accessibility/snapshot",
    response_model=SuccessEnvelopeSemanticObserveData,
    response_model_exclude_unset=True,
    responses=ERROR_RESPONSES,
    tags=["accessibility"],
    openapi_extra=strict_body_openapi(SemanticObserveRequest),
)
def accessibility_snapshot(
    request: Annotated[
        SemanticObserveRequest,
        Depends(strict_json_body(SemanticObserveRequest)),
    ],
    http_request: Request,
):
    auth = require_scope(http_request, "computer.observe.semantic")
    data = _surface_call(
        lambda: http_request.app.state.http_service.semantic_observe(
            request,
            principal_hash=auth.principal_hash,
            absolute_deadline_monotonic_ns=_deadline(
                http_request, request.deadline_ms
            ),
            cancellation=request_cancellation(http_request),
        )
    )
    return _success(http_request, data)


def _semantic_read(http_request: Request, operation):
    auth = require_scope(http_request, "computer.observe.semantic")
    return _success(http_request, _surface_call(lambda: operation(auth.principal_hash)))


@router.post(
    "/accessibility/search",
    response_model=SuccessEnvelope[SemanticSearchData],
    responses=ERROR_RESPONSES,
    tags=["accessibility"],
    openapi_extra=strict_body_openapi(SemanticSearchRequest),
)
def accessibility_search(
    request: Annotated[
        SemanticSearchRequest,
        Depends(strict_json_body(SemanticSearchRequest)),
    ],
    http_request: Request,
):
    return _semantic_read(
        http_request,
        lambda principal: http_request.app.state.http_service.semantic_search(
            request, principal_hash=principal
        ),
    )


@router.post(
    "/accessibility/expand",
    response_model=SuccessEnvelope[SemanticExpandData],
    responses=ERROR_RESPONSES,
    tags=["accessibility"],
    openapi_extra=strict_body_openapi(SemanticExpandRequest),
)
def accessibility_expand(
    request: Annotated[
        SemanticExpandRequest,
        Depends(strict_json_body(SemanticExpandRequest)),
    ],
    http_request: Request,
):
    return _semantic_read(
        http_request,
        lambda principal: http_request.app.state.http_service.semantic_expand(
            request, principal_hash=principal
        ),
    )


@router.post(
    "/accessibility/inspect",
    response_model=SuccessEnvelope[SemanticInspectData],
    responses=ERROR_RESPONSES,
    tags=["accessibility"],
    openapi_extra=strict_body_openapi(SemanticInspectRequest),
)
def accessibility_inspect(
    request: Annotated[
        SemanticInspectRequest,
        Depends(strict_json_body(SemanticInspectRequest)),
    ],
    http_request: Request,
):
    return _semantic_read(
        http_request,
        lambda principal: http_request.app.state.http_service.semantic_inspect(
            request, principal_hash=principal
        ),
    )


@router.post(
    "/accessibility/read-text",
    response_model=SuccessEnvelope[SemanticReadTextData],
    responses=ERROR_RESPONSES,
    tags=["accessibility"],
    openapi_extra=strict_body_openapi(SemanticReadTextRequest),
)
def accessibility_read_text(
    request: Annotated[
        SemanticReadTextRequest,
        Depends(strict_json_body(SemanticReadTextRequest)),
    ],
    http_request: Request,
):
    return _semantic_read(
        http_request,
        lambda principal: http_request.app.state.http_service.semantic_read_text(
            request, principal_hash=principal
        ),
    )


@router.get(
    "/artifacts/{artifact_id}",
    response_class=Response,
    responses={200: _ARTIFACT_SUCCESS_RESPONSE, **ERROR_RESPONSES},
    tags=["artifacts"],
)
def artifact(
    request: Request,
    artifact_id: Annotated[ArtifactId, ApiPath()],
):
    auth = request_auth(request)
    if "range" in request.headers:
        raise ApiError(
            ErrorCode.INVALID_REQUEST,
            "Artifact range requests are not supported.",
            {"reason": "artifact ranges are unavailable"},
        )
    try:
        download = request.app.state.artifact_service.download(
            artifact_id,
            principal_hash=auth.principal_hash,
            scopes=auth.scopes,
        )
    except HttpArtifactNotFound:
        raise ApiError(
            ErrorCode.ARTIFACT_NOT_FOUND,
            "The requested artifact was not found.",
            {"artifact_id": artifact_id},
        ) from None
    except HttpArtifactScopeRequired as exc:
        raise ApiError(
            ErrorCode.SCOPE_REQUIRED,
            "The bearer credential lacks the artifact's bound scope.",
            {"required_scope": exc.required_scope},
        ) from None
    return Response(
        content=download.body,
        media_type=download.media_type,
        headers={
            "Cache-Control": "private, no-store",
            "Content-Length": str(download.decoded_bytes),
            "ETag": f'"{download.sha256}"',
            "X-Request-Id": _request_id(request),
        },
    )


@router.get(
    "/accessibility/capabilities",
    response_model=SuccessEnvelope[AccessibilityCapabilitiesData],
    responses=ERROR_RESPONSES,
    tags=["accessibility"],
)
def accessibility_capabilities(request: Request):
    require_scope(request, "computer.observe.semantic")
    return _success(
        request,
        _capability_call(
            request.app.state.diagnostics_service.accessibility_capabilities,
            "semantic_observe",
        ),
    )


@router.get(
    "/screenshot/capabilities",
    response_model=SuccessEnvelope[VisualCapabilitiesData],
    responses=ERROR_RESPONSES,
    tags=["screenshot"],
)
def screenshot_capabilities(request: Request):
    require_scope(request, "computer.observe.visual")
    return _success(
        request,
        _capability_call(
            request.app.state.diagnostics_service.visual_capabilities,
            "visual_observe",
        ),
    )


__all__ = ["router"]
