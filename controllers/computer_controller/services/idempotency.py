"""Idempotent mutation entry point around reconciliation and coordination."""

from __future__ import annotations

import hashlib
import json
import secrets
from collections.abc import Callable, Mapping
from datetime import datetime, timedelta

from pydantic import TypeAdapter

from computer_controller.contracts.actions import ActionTransactionRequest
from computer_controller.contracts.base import UnsetType, wire_value
from computer_controller.contracts.envelopes import WarningObject
from computer_controller.contracts.errors import (
    ErrorCode,
    build_error,
    error_http_status,
)
from computer_controller.contracts.execution import (
    CoordinatorCompleted,
    CoordinatorExecutionResult,
    CoordinatorRejected,
    ReconcileAccepted,
)
from computer_controller.contracts.idempotency import (
    Conflict,
    IdempotencyCompleteUpdate,
    IdempotencyJoinRequest,
    IdempotencyReserveRequest,
    IdempotencyRunningUpdate,
    JoinExisting,
    MAX_STORED_JSON_RESPONSE_BYTES,
    NewReservation,
    ReplayCompleted,
    StoredJsonResponse,
)
from computer_controller.contracts.outcomes import CleanupResult, CleanupStatus
from computer_controller.contracts.protocols import (
    Cancellation,
    Clock,
    Coordinator,
    Reconciler,
)
from computer_controller.contracts.scalars import AuthContext
from computer_controller.contracts.serialization import canonical_request_hash
from computer_controller.core.idempotency import (
    BoundedIdempotencyStore,
    IdempotencyCapacityError,
    IdempotencyJoinCancelled,
    IdempotencyJoinTimeout,
    IdempotencyResultTooLarge,
    IdempotencyStoreError,
    IdempotencyWrongService,
)
from computer_controller.services.coordinator import build_request_context


_RESULT_ADAPTER = TypeAdapter(CoordinatorExecutionResult)


def _reservation_id() -> str:
    return f"idem_{secrets.token_urlsafe(24)}"


def _not_needed_cleanup() -> CleanupResult:
    return CleanupResult(
        status=CleanupStatus.NOT_NEEDED,
        released_buttons=[],
        released_keys=[],
        attempted=False,
    )


def _unknown_cleanup() -> CleanupResult:
    return CleanupResult(
        status=CleanupStatus.UNKNOWN,
        released_buttons=[],
        released_keys=[],
        attempted=False,
        error_category="idempotency_owner_lost",
    )


def _rejected(
    code: ErrorCode,
    message: str,
    details: Mapping[str, object],
    *,
    retryable: bool | None = None,
) -> CoordinatorRejected:
    return CoordinatorRejected(
        completed=False,
        error=build_error(
            code=code,
            message=message,
            details=details,
            retryable=retryable,
        ),
        cleanup=_not_needed_cleanup(),
        warnings=[],
    )


def _stored_response(result: CoordinatorExecutionResult) -> StoredJsonResponse:
    body = json.dumps(
        wire_value(result),
        ensure_ascii=False,
        allow_nan=False,
        separators=(",", ":"),
    )
    encoded = body.encode("utf-8")
    status = 200
    if isinstance(result, CoordinatorRejected):
        status = error_http_status(result.error.code)
    return StoredJsonResponse(
        http_status=status,
        content_type="application/json",
        body_utf8=body,
        encoded_bytes=len(encoded),
        sha256=hashlib.sha256(encoded).hexdigest(),
    )


def idempotency_owner_lost_result() -> CoordinatorRejected:
    """Return the bounded terminal result used when owner progress is unknowable."""

    return CoordinatorRejected(
        completed=False,
        error=build_error(
            code=ErrorCode.INTERNAL_ERROR,
            message=(
                "The mutation owner ended before publishing its complete result; "
                "native execution may have started."
            ),
            details={
                "category": "idempotency_owner_lost",
                "correlation_id": "idempotency-owner",
            },
            retryable=False,
        ),
        cleanup=_unknown_cleanup(),
        warnings=[],
    )


def idempotency_owner_lost_response() -> StoredJsonResponse:
    """Serialize the shared active-owner expiry and shutdown tombstone."""

    return _stored_response(idempotency_owner_lost_result())


def _replayed(response: StoredJsonResponse) -> CoordinatorExecutionResult:
    result = _RESULT_ADAPTER.validate_json(response.body_utf8)
    if isinstance(result, CoordinatorCompleted):
        return result.model_copy(
            update={
                "data": result.data.model_copy(update={"replayed_result": True})
            }
        )
    return result.model_copy(
        update={
            "warnings": [
                *result.warnings,
                WarningObject(
                    code="replayed_result",
                    message="The stored idempotent result was replayed.",
                ),
            ][:100]
        }
    )


class IdempotentMutationService:
    """Reserve once, execute once, and replay one complete coordinator result."""

    def __init__(
        self,
        *,
        reconciler: Reconciler,
        coordinator: Coordinator,
        store: BoundedIdempotencyStore,
        clock: Clock,
        reservation_id_factory: Callable[[], str] = _reservation_id,
    ) -> None:
        self._reconciler = reconciler
        self._coordinator = coordinator
        self._store = store
        self._clock = clock
        self._reservation_id_factory = reservation_id_factory
        self._owner_lost = idempotency_owner_lost_result()
        expected_unfinished = _stored_response(self._owner_lost)
        if store.unfinished_response != expected_unfinished:
            raise ValueError(
                "idempotency store and mutation service must share the owner-loss response"
            )

    def submit(
        self,
        request: ActionTransactionRequest,
        *,
        auth: AuthContext,
        request_id: str,
        trace_id: str,
        cancellation: Cancellation,
        route: str = "/actions",
    ) -> CoordinatorExecutionResult:
        context = build_request_context(
            request,
            auth=auth,
            request_id=request_id,
            route=route,
            trace_id=trace_id,
            cancellation=cancellation,
            clock=self._clock,
        )
        if isinstance(request.idempotency_key, UnsetType):
            return self._execute(context, request, cancellation)

        fallback = _stored_response(self._owner_lost)
        if self._store.result_bytes_max < MAX_STORED_JSON_RESPONSE_BYTES:
            return _rejected(
                ErrorCode.INTERNAL_ERROR,
                "The configured idempotency result ceiling cannot guarantee replay.",
                {
                    "category": "idempotency_result_limit_too_small",
                    "correlation_id": request_id,
                },
                retryable=False,
            )
        created = datetime.fromisoformat(
            context.admitted_at_wall.replace("Z", "+00:00")
        )
        expires = created + timedelta(milliseconds=self._store.ttl_ms)
        reserve_request = IdempotencyReserveRequest(
            principal_hash=auth.principal_hash,
            route=route,
            idempotency_key=request.idempotency_key,
            canonical_request_hash=canonical_request_hash(request),
            service_instance_id=self._store.service_instance_id,
            reservation_id=self._reservation_id_factory(),
            created_at=context.admitted_at_wall,
            expires_at=expires.isoformat(timespec="milliseconds").replace(
                "+00:00", "Z"
            ),
        )
        try:
            reservation = self._store.reserve(reserve_request)
        except IdempotencyCapacityError:
            return _rejected(
                ErrorCode.RESOURCE_BUSY,
                "The idempotency store is at capacity.",
                {"resource_classes": ["idempotency"]},
            )
        except IdempotencyWrongService:
            return _rejected(
                ErrorCode.WRONG_SERVICE_INSTANCE,
                "The idempotency store belongs to another service instance.",
                {
                    "expected_service_id": self._store.service_instance_id,
                    "current_service_id": "unknown_service",
                },
            )
        except IdempotencyStoreError:
            return _rejected(
                ErrorCode.INTERNAL_ERROR,
                "The idempotency reservation could not be created.",
                {
                    "category": "idempotency_reservation_failed",
                    "correlation_id": request_id,
                },
                retryable=False,
            )

        if isinstance(reservation, Conflict):
            return CoordinatorRejected(
                completed=False,
                error=reservation.error,
                cleanup=_not_needed_cleanup(),
                warnings=[],
            )
        if isinstance(reservation, ReplayCompleted):
            return _replayed(reservation.response)
        if isinstance(reservation, JoinExisting):
            return self._join(reservation, context, cancellation)
        if not isinstance(reservation, NewReservation):
            return _rejected(
                ErrorCode.INTERNAL_ERROR,
                "The idempotency store returned an unsupported outcome.",
                {
                    "category": "idempotency_outcome_invalid",
                    "correlation_id": request_id,
                },
                retryable=False,
            )

        return self._run_owner(
            reservation.record.reservation_id,
            context,
            request,
            cancellation,
            fallback,
        )

    def shutdown(self) -> int:
        return self._store.shutdown(_stored_response(self._owner_lost))

    def _execute(self, context, request, cancellation):
        reconciliation = self._reconciler.reconcile(context, request)
        if not isinstance(reconciliation, ReconcileAccepted):
            return CoordinatorRejected(
                completed=False,
                error=reconciliation.error,
                cleanup=_not_needed_cleanup(),
                warnings=[],
            )
        return self._coordinator.execute(reconciliation.plan, cancellation)

    def _run_owner(
        self,
        reservation_id,
        context,
        request,
        cancellation,
        fallback,
    ) -> CoordinatorExecutionResult:
        result: CoordinatorExecutionResult
        terminal_exc: BaseException | None = None
        execution_started = False
        try:
            reconciliation = self._reconciler.reconcile(context, request)
            if isinstance(reconciliation, ReconcileAccepted):
                self._store.mark_running(
                    IdempotencyRunningUpdate(
                        reservation_id=reservation_id,
                        transaction_id=reconciliation.plan.transaction_id,
                    )
                )
                execution_started = True
                result = self._coordinator.execute(
                    reconciliation.plan,
                    cancellation,
                )
            else:
                result = CoordinatorRejected(
                    completed=False,
                    error=reconciliation.error,
                    cleanup=_not_needed_cleanup(),
                    warnings=[],
                )
        except BaseException as exc:
            if not isinstance(exc, Exception):
                terminal_exc = exc
            if execution_started:
                result = self._owner_lost
            else:
                result = _rejected(
                    ErrorCode.INTERNAL_ERROR,
                    "The mutation owner failed before native execution began.",
                    {
                        "category": "idempotency_owner_failed_before_dispatch",
                        "correlation_id": context.request_id,
                    },
                    retryable=False,
                )

        try:
            response = _stored_response(result)
        except Exception:
            result = self._owner_lost
            response = fallback
        try:
            self._store.complete(
                IdempotencyCompleteUpdate(
                    reservation_id=reservation_id,
                    response=response,
                )
            )
        except IdempotencyResultTooLarge:
            self._store.complete(
                IdempotencyCompleteUpdate(
                    reservation_id=reservation_id,
                    response=fallback,
                )
            )
            result = self._owner_lost
        except IdempotencyStoreError:
            result = self._owner_lost
        if terminal_exc is not None:
            raise terminal_exc
        return result

    def _join(
        self,
        reservation: JoinExisting,
        context,
        cancellation: Cancellation,
    ) -> CoordinatorExecutionResult:
        try:
            record = self._store.join(
                IdempotencyJoinRequest(
                    reservation_id=reservation.reservation_id,
                    absolute_deadline_monotonic_ns=(
                        context.absolute_deadline_monotonic_ns
                    ),
                    cancellation_id=cancellation.cancellation_id,
                ),
                cancellation,
            )
        except IdempotencyJoinCancelled:
            return _rejected(
                ErrorCode.DEADLINE_EXCEEDED,
                "The duplicate request stopped waiting after cancellation.",
                {"elapsed_ms": 0, "deadline_ms": 0},
                retryable=True,
            )
        except IdempotencyJoinTimeout:
            return _rejected(
                ErrorCode.DEADLINE_EXCEEDED,
                "The duplicate request did not complete before its deadline.",
                {"elapsed_ms": 0, "deadline_ms": 0},
                retryable=True,
            )
        except IdempotencyStoreError:
            return _rejected(
                ErrorCode.INTERNAL_ERROR,
                "The duplicate request could not join its execution owner.",
                {
                    "category": "idempotency_join_failed",
                    "correlation_id": context.request_id,
                },
                retryable=False,
            )
        if isinstance(record.completed_response, UnsetType):
            return _rejected(
                ErrorCode.INTERNAL_ERROR,
                "The joined idempotency record has no completed response.",
                {
                    "category": "idempotency_response_missing",
                    "correlation_id": context.request_id,
                },
                retryable=False,
            )
        return _replayed(record.completed_response)


__all__ = [
    "IdempotentMutationService",
    "idempotency_owner_lost_response",
    "idempotency_owner_lost_result",
]
