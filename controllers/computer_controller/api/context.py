"""Request-local authorization and cancellation helpers."""

from __future__ import annotations

import threading

from fastapi import Request

from computer_controller.contracts.scalars import AuthContext
from computer_controller.api.responses import ApiError
from computer_controller.contracts.errors import ErrorCode


class RequestCancellation:
    def __init__(self, cancellation_id: str, clock) -> None:
        self._cancellation_id = cancellation_id
        self._clock = clock
        self._cancelled = threading.Event()

    @property
    def cancellation_id(self) -> str:
        return self._cancellation_id

    def cancel(self) -> None:
        self._cancelled.set()

    def is_cancelled(self) -> bool:
        return self._cancelled.is_set()

    def checkpoint(self, absolute_deadline_monotonic_ns: int) -> None:
        if self.is_cancelled():
            raise RuntimeError("request was cancelled")
        if self._clock.monotonic_ns() >= absolute_deadline_monotonic_ns:
            raise TimeoutError("absolute request deadline exceeded")


def request_auth(request: Request) -> AuthContext:
    return AuthContext.model_validate(request.state.auth)


def require_scope(request: Request, scope: str) -> AuthContext:
    auth = request_auth(request)
    if scope not in auth.scopes:
        raise ApiError(
            ErrorCode.SCOPE_REQUIRED,
            "The bearer credential lacks the required scope.",
            {"required_scope": scope},
        )
    return auth


def require_any_scope(request: Request, scopes: set[str]) -> AuthContext:
    auth = request_auth(request)
    if not scopes.intersection(auth.scopes):
        raise ApiError(
            ErrorCode.SCOPE_REQUIRED,
            "The bearer credential lacks an observation scope for this route.",
            {"required_scope": "|".join(sorted(scopes))},
        )
    return auth


def request_cancellation(request: Request) -> RequestCancellation:
    return RequestCancellation(
        cancellation_id=f"cancel_{request.state.request_id}",
        clock=request.app.state.clock,
    )


__all__ = [
    "RequestCancellation",
    "request_auth",
    "request_cancellation",
    "require_any_scope",
    "require_scope",
]
