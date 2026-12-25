"""Bounded in-memory mutation idempotency authority."""

from __future__ import annotations

from dataclasses import dataclass
from datetime import datetime, timedelta
from threading import Condition, RLock

from computer_controller.contracts.base import CONTRACT_VERSION, UnsetType
from computer_controller.contracts.errors import ErrorCode, build_error
from computer_controller.contracts.idempotency import (
    Conflict,
    IdempotencyCompleteUpdate,
    IdempotencyExpireRequest,
    IdempotencyJoinRequest,
    IdempotencyRecord,
    IdempotencyReserveRequest,
    IdempotencyReserveResult,
    IdempotencyRunningUpdate,
    IdempotencyStatus,
    JoinExisting,
    NewReservation,
    ReplayCompleted,
    StoredJsonResponse,
)
from computer_controller.contracts.protocols import Cancellation, Clock


class IdempotencyStoreError(RuntimeError):
    """Base class for typed idempotency-store failures."""


class IdempotencyCapacityError(IdempotencyStoreError):
    """The bounded store cannot admit another reservation."""


class IdempotencyResultTooLarge(IdempotencyStoreError):
    """A completed response exceeds the configured replay bound."""


class IdempotencyReservationError(IdempotencyStoreError):
    """A reservation is missing or in an invalid lifecycle state."""


class IdempotencyJoinTimeout(IdempotencyStoreError):
    """A duplicate could not join before its deadline."""


class IdempotencyJoinCancelled(IdempotencyStoreError):
    """A duplicate stopped waiting because its caller was cancelled."""


class IdempotencyWrongService(IdempotencyStoreError):
    """A request belongs to a different service process generation."""


@dataclass(frozen=True)
class IdempotencyDiagnostics:
    records: int
    reserved: int
    running: int
    completed: int
    completed_response_bytes: int
    records_max: int
    result_bytes_max: int
    closed: bool


def _timestamp(value: str) -> datetime:
    return datetime.fromisoformat(value.replace("Z", "+00:00"))


class BoundedIdempotencyStore:
    """Thread-safe owner/join/replay store for one service instance."""

    def __init__(
        self,
        *,
        service_instance_id: str,
        clock: Clock,
        records_max: int,
        result_bytes_max: int,
        ttl_ms: int,
        unfinished_response: StoredJsonResponse,
    ) -> None:
        if records_max < 1:
            raise ValueError("records_max must be positive")
        if result_bytes_max < 1:
            raise ValueError("result_bytes_max must be positive")
        if ttl_ms < 1:
            raise ValueError("ttl_ms must be positive")
        self._service_instance_id = service_instance_id
        self._clock = clock
        self._records_max = records_max
        self._result_bytes_max = result_bytes_max
        self._ttl_ms = ttl_ms
        self._unfinished_response = unfinished_response
        self._lock = RLock()
        self._condition = Condition(self._lock)
        self._by_key: dict[str, IdempotencyRecord] = {}
        self._key_by_reservation: dict[str, str] = {}
        self._closed = False

    @property
    def service_instance_id(self) -> str:
        return self._service_instance_id

    @property
    def ttl_ms(self) -> int:
        return self._ttl_ms

    @property
    def result_bytes_max(self) -> int:
        return self._result_bytes_max

    @property
    def unfinished_response(self) -> StoredJsonResponse:
        return self._unfinished_response

    def reserve(
        self,
        request: IdempotencyReserveRequest,
    ) -> IdempotencyReserveResult:
        with self._condition:
            self._require_open_locked()
            self._require_service(request.service_instance_id)
            self._cleanup_expired_locked(
                self._clock.wall_timestamp(),
                limit=10_000,
            )
            existing = self._by_key.get(request.idempotency_key)
            if existing is not None:
                return self._existing_outcome_locked(existing, request)
            if len(self._by_key) >= self._records_max:
                raise IdempotencyCapacityError(
                    "idempotency record capacity is exhausted"
                )
            if request.reservation_id in self._key_by_reservation:
                raise IdempotencyReservationError(
                    "reservation_id is already in use"
                )
            created = _timestamp(request.created_at)
            expires = _timestamp(request.expires_at)
            lifetime_ms = (expires - created) // timedelta(milliseconds=1)
            if lifetime_ms < 1 or lifetime_ms > self._ttl_ms:
                raise IdempotencyReservationError(
                    "reservation expiry exceeds the configured TTL"
                )
            record = IdempotencyRecord(
                contract_version=CONTRACT_VERSION,
                principal_hash=request.principal_hash,
                route=request.route,
                idempotency_key=request.idempotency_key,
                canonical_request_hash=request.canonical_request_hash,
                service_instance_id=request.service_instance_id,
                reservation_id=request.reservation_id,
                status=IdempotencyStatus.RESERVED,
                created_at=request.created_at,
                expires_at=request.expires_at,
            )
            self._by_key[record.idempotency_key] = record
            self._key_by_reservation[record.reservation_id] = record.idempotency_key
            return NewReservation(outcome="new", record=record)

    def join(
        self,
        request: IdempotencyJoinRequest,
        cancellation: Cancellation | None = None,
    ) -> IdempotencyRecord:
        with self._condition:
            while True:
                self._cleanup_expired_locked(
                    self._clock.wall_timestamp(),
                    limit=10_000,
                )
                record = self._record_for_reservation_locked(request.reservation_id)
                if record.status == IdempotencyStatus.COMPLETED:
                    return record
                self._require_open_locked()
                if cancellation is not None and cancellation.is_cancelled():
                    raise IdempotencyJoinCancelled(
                        "idempotency duplicate wait was cancelled"
                    )
                remaining_ns = (
                    request.absolute_deadline_monotonic_ns
                    - self._clock.monotonic_ns()
                )
                if remaining_ns <= 0:
                    raise IdempotencyJoinTimeout(
                        "idempotency duplicate wait exceeded its deadline"
                    )
                self._condition.wait(timeout=min(remaining_ns / 1_000_000_000, 0.05))

    def mark_running(
        self,
        update: IdempotencyRunningUpdate,
    ) -> IdempotencyRecord:
        with self._condition:
            self._require_open_locked()
            self._cleanup_expired_locked(
                self._clock.wall_timestamp(),
                limit=10_000,
            )
            record = self._record_for_reservation_locked(update.reservation_id)
            if record.status == IdempotencyStatus.RUNNING:
                if record.transaction_id == update.transaction_id:
                    return record
                raise IdempotencyReservationError(
                    "running reservation cannot change transaction_id"
                )
            if record.status != IdempotencyStatus.RESERVED:
                raise IdempotencyReservationError(
                    "only a reserved record can start running"
                )
            updated = record.model_copy(
                update={
                    "status": IdempotencyStatus.RUNNING,
                    "transaction_id": update.transaction_id,
                }
            )
            self._replace_locked(updated)
            self._condition.notify_all()
            return updated

    def complete(
        self,
        update: IdempotencyCompleteUpdate,
    ) -> IdempotencyRecord:
        with self._condition:
            self._require_open_locked()
            self._cleanup_expired_locked(
                self._clock.wall_timestamp(),
                limit=10_000,
            )
            record = self._record_for_reservation_locked(update.reservation_id)
            if update.response.encoded_bytes > self._result_bytes_max:
                raise IdempotencyResultTooLarge(
                    "idempotency response exceeds the configured byte limit"
                )
            if record.status == IdempotencyStatus.COMPLETED:
                if record.completed_response == update.response:
                    return record
                raise IdempotencyReservationError(
                    "completed reservation cannot change its response"
                )
            updated = record.model_copy(
                update={
                    "status": IdempotencyStatus.COMPLETED,
                    "completed_response": update.response,
                }
            )
            self._replace_locked(updated)
            self._condition.notify_all()
            return updated

    def replay(self, reservation_id: str) -> IdempotencyRecord | None:
        with self._condition:
            self._cleanup_expired_locked(
                self._clock.wall_timestamp(),
                limit=10_000,
            )
            key = self._key_by_reservation.get(reservation_id)
            if key is None:
                return None
            return self._by_key[key]

    def expire(self, request: IdempotencyExpireRequest) -> int:
        with self._condition:
            return self._cleanup_expired_locked(request.now, request.limit)

    def shutdown(self, fallback: StoredJsonResponse) -> int:
        """Finalize unfinished owners, wake joiners, and close admission."""

        with self._condition:
            unfinished = any(
                record.status != IdempotencyStatus.COMPLETED
                for record in self._by_key.values()
            )
            if unfinished and fallback.encoded_bytes > self._result_bytes_max:
                raise IdempotencyResultTooLarge(
                    "shutdown fallback exceeds the configured byte limit"
                )
            tombstone_expiry = _timestamp(
                self._clock.wall_timestamp()
            ) + timedelta(milliseconds=self._ttl_ms)
            finalized = 0
            for key, record in tuple(self._by_key.items()):
                if record.status == IdempotencyStatus.COMPLETED:
                    continue
                self._by_key[key] = record.model_copy(
                    update={
                        "status": IdempotencyStatus.COMPLETED,
                        "completed_response": fallback,
                        "expires_at": tombstone_expiry.isoformat(
                            timespec="milliseconds"
                        ).replace("+00:00", "Z"),
                    }
                )
                finalized += 1
            self._closed = True
            self._condition.notify_all()
            return finalized

    def diagnostics(self) -> IdempotencyDiagnostics:
        with self._lock:
            records = list(self._by_key.values())
            return IdempotencyDiagnostics(
                records=len(records),
                reserved=sum(
                    item.status == IdempotencyStatus.RESERVED for item in records
                ),
                running=sum(
                    item.status == IdempotencyStatus.RUNNING for item in records
                ),
                completed=sum(
                    item.status == IdempotencyStatus.COMPLETED for item in records
                ),
                completed_response_bytes=sum(
                    item.completed_response.encoded_bytes
                    for item in records
                    if not isinstance(item.completed_response, UnsetType)
                ),
                records_max=self._records_max,
                result_bytes_max=self._result_bytes_max,
                closed=self._closed,
            )

    def _existing_outcome_locked(
        self,
        record: IdempotencyRecord,
        request: IdempotencyReserveRequest,
    ) -> IdempotencyReserveResult:
        if (
            record.principal_hash != request.principal_hash
            or record.route != request.route
            or record.canonical_request_hash != request.canonical_request_hash
            or record.service_instance_id != request.service_instance_id
        ):
            return Conflict(
                outcome="conflict",
                error=build_error(
                    code=ErrorCode.IDEMPOTENCY_CONFLICT,
                    message="The idempotency key is bound to another request.",
                    details={
                        "route": request.route,
                        "stored_request_hash": record.canonical_request_hash[:16],
                        "new_request_hash": request.canonical_request_hash[:16],
                    },
                ),
            )
        if record.status == IdempotencyStatus.COMPLETED:
            if isinstance(record.completed_response, UnsetType):
                raise IdempotencyReservationError(
                    "completed record is missing its response"
                )
            return ReplayCompleted(
                outcome="replay",
                response=record.completed_response,
            )
        return JoinExisting(
            outcome="join",
            reservation_id=record.reservation_id,
            transaction_id=record.transaction_id,
        )

    def _record_for_reservation_locked(self, reservation_id: str) -> IdempotencyRecord:
        key = self._key_by_reservation.get(reservation_id)
        if key is None:
            raise IdempotencyReservationError("idempotency reservation was not found")
        return self._by_key[key]

    def _replace_locked(self, record: IdempotencyRecord) -> None:
        self._by_key[record.idempotency_key] = record

    def _cleanup_expired_locked(self, now: str, limit: int) -> int:
        now_timestamp = _timestamp(now)
        expired = sorted(
            (
                record
                for record in self._by_key.values()
                if _timestamp(record.expires_at) <= now_timestamp
            ),
            key=lambda record: (record.expires_at, record.reservation_id),
        )[:limit]
        if any(
            record.status != IdempotencyStatus.COMPLETED for record in expired
        ) and self._unfinished_response.encoded_bytes > self._result_bytes_max:
            raise IdempotencyResultTooLarge(
                "active-owner tombstone exceeds the configured byte limit"
            )
        for record in expired:
            if record.status == IdempotencyStatus.COMPLETED:
                self._by_key.pop(record.idempotency_key, None)
                self._key_by_reservation.pop(record.reservation_id, None)
                continue
            tombstone_expiry = now_timestamp + timedelta(milliseconds=self._ttl_ms)
            self._by_key[record.idempotency_key] = record.model_copy(
                update={
                    "status": IdempotencyStatus.COMPLETED,
                    "completed_response": self._unfinished_response,
                    "expires_at": tombstone_expiry.isoformat(
                        timespec="milliseconds"
                    ).replace("+00:00", "Z"),
                }
            )
        if expired:
            self._condition.notify_all()
        return len(expired)

    def _require_service(self, service_instance_id: str) -> None:
        if service_instance_id != self._service_instance_id:
            raise IdempotencyWrongService(
                "idempotency request belongs to another service instance"
            )

    def _require_open_locked(self) -> None:
        if self._closed:
            raise IdempotencyStoreError("idempotency store is shut down")


__all__ = [
    "BoundedIdempotencyStore",
    "IdempotencyCapacityError",
    "IdempotencyDiagnostics",
    "IdempotencyJoinCancelled",
    "IdempotencyJoinTimeout",
    "IdempotencyReservationError",
    "IdempotencyResultTooLarge",
    "IdempotencyStoreError",
    "IdempotencyWrongService",
]
