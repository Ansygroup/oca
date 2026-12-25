"""Bounded Phase 1 slot-0 accessibility worker supervision."""

from __future__ import annotations

import multiprocessing
import signal
import threading
from collections.abc import Callable
from dataclasses import dataclass
from multiprocessing.connection import Connection
from typing import Protocol

from computer_controller.contracts.base import CONTRACT_VERSION
from computer_controller.contracts.protocols import Clock, SemanticWorkerClient
from computer_controller.contracts.workers import (
    AxCommand,
    AxRequestEnvelope,
    AxResponseEnvelope,
    AxWorkerError,
    AxWorkerErrorCode,
)


_PROCESS_JOIN_TIMEOUT_SECONDS = 1


class SemanticWorkerSupervisorError(RuntimeError):
    """Base error for parent-side worker supervision failures."""


class SemanticWorkerQueueFull(SemanticWorkerSupervisorError):
    """The bounded slot-0 pending queue has no capacity."""


class SemanticWorkerClosed(SemanticWorkerSupervisorError):
    """The supervisor no longer accepts requests."""


class SemanticWorkerTransportError(SemanticWorkerSupervisorError):
    """The private worker transport failed or violated its protocol."""


class SemanticWorkerTerminationError(SemanticWorkerTransportError):
    """A worker process could not be confirmed dead."""


class RestartableSemanticWorkerClient(SemanticWorkerClient, Protocol):
    def close(self) -> None: ...


@dataclass(frozen=True)
class SemanticWorkerDiagnostics:
    slot_id: int
    generation: int
    pending: int
    in_flight: bool
    restart_count: int
    protocol_failure_count: int
    closed: bool


class Slot0SemanticWorkerSupervisor:
    """Serialize native work through one bounded, generation-owned slot."""

    slot_id = 0

    def __init__(
        self,
        *,
        clock: Clock,
        client_factory: Callable[[int], RestartableSemanticWorkerClient],
        pending_max: int,
    ) -> None:
        if pending_max < 1:
            raise ValueError("semantic worker pending maximum must be positive")
        self._clock = clock
        self._client_factory = client_factory
        self._pending_max = pending_max
        self._generation = 1
        self._client = client_factory(self._generation)
        self._pending = 0
        self._in_flight = False
        self._restart_pending = False
        self._closed = False
        self._restart_count = 0
        self._protocol_failure_count = 0
        self._condition = threading.Condition()

    @property
    def generation(self) -> int:
        with self._condition:
            return self._generation

    def send(self, request: AxRequestEnvelope) -> AxResponseEnvelope:
        with self._condition:
            if self._closed:
                raise SemanticWorkerClosed("semantic worker supervisor is closed")
            if request.worker_generation != self._generation:
                return _worker_error_response(
                    request,
                    generation=self._generation,
                    code=AxWorkerErrorCode.GENERATION_MISMATCH,
                    category="stale_worker_generation",
                    message="request belongs to a stale worker generation",
                    retryable=False,
                )
            now = self._clock.monotonic_ns()
            if now >= request.absolute_deadline_monotonic_ns:
                return _deadline_response(request, self._generation)
            if self._in_flight or self._restart_pending:
                if self._pending >= self._pending_max:
                    raise SemanticWorkerQueueFull(
                        "semantic worker pending queue is full"
                    )
                self._pending += 1
                try:
                    while (
                        self._in_flight or self._restart_pending
                    ) and not self._closed:
                        now = self._clock.monotonic_ns()
                        remaining = request.absolute_deadline_monotonic_ns - now
                        if remaining <= 0:
                            return _deadline_response(request, self._generation)
                        self._condition.wait(
                            timeout=min(remaining / 1_000_000_000, 0.05)
                        )
                finally:
                    self._pending -= 1
            if self._closed:
                raise SemanticWorkerClosed("semantic worker supervisor is closed")
            if request.worker_generation != self._generation:
                return _worker_error_response(
                    request,
                    generation=self._generation,
                    code=AxWorkerErrorCode.GENERATION_MISMATCH,
                    category="worker_restarted_while_queued",
                    message="worker restarted while request was queued",
                    retryable=False,
                )
            if self._clock.monotonic_ns() >= request.absolute_deadline_monotonic_ns:
                return _deadline_response(request, self._generation)
            self._in_flight = True
            client = self._client
            generation = self._generation

        try:
            response = client.send(request)
            self._validate_response(request, response, generation)
            return response
        except BaseException as exc:
            if isinstance(exc, (KeyboardInterrupt, SystemExit)):
                raise
            with self._condition:
                if generation == self._generation and not self._closed:
                    try:
                        self._restart_locked(protocol_failure=True)
                    except Exception:
                        # The original transport failure remains the public
                        # result even when replacement or close also fails.
                        self._protocol_failure_count += 1
            code = (
                AxWorkerErrorCode.DEADLINE_EXCEEDED
                if self._clock.monotonic_ns()
                >= request.absolute_deadline_monotonic_ns
                else AxWorkerErrorCode.NATIVE_ERROR
            )
            return _worker_error_response(
                request,
                generation=generation,
                code=code,
                category="worker_transport_failure",
                message="accessibility worker transport failed",
                retryable=False,
                native_call_started=(
                    request.command == AxCommand.DISPATCH_SEMANTIC
                ),
            )
        finally:
            with self._condition:
                self._in_flight = False
                self._condition.notify_all()

    def restart(self) -> int:
        with self._condition:
            while self._restart_pending and not self._closed:
                self._condition.wait()
            if self._closed:
                raise SemanticWorkerClosed("semantic worker supervisor is closed")
            self._restart_pending = True
            try:
                while self._in_flight and not self._closed:
                    self._condition.wait()
                if self._closed:
                    raise SemanticWorkerClosed(
                        "semantic worker supervisor is closed"
                    )
                self._restart_locked(protocol_failure=False)
                return self._generation
            finally:
                self._restart_pending = False
                self._condition.notify_all()

    def close(self) -> None:
        with self._condition:
            if self._closed:
                return
            self._closed = True
            client = self._client
            self._condition.notify_all()
        client.close()

    def diagnostics(self) -> SemanticWorkerDiagnostics:
        with self._condition:
            return SemanticWorkerDiagnostics(
                slot_id=self.slot_id,
                generation=self._generation,
                pending=self._pending,
                in_flight=self._in_flight,
                restart_count=self._restart_count,
                protocol_failure_count=self._protocol_failure_count,
                closed=self._closed,
            )

    def _restart_locked(self, *, protocol_failure: bool) -> None:
        old = self._client
        next_generation = self._generation + 1
        replacement = self._client_factory(next_generation)
        try:
            old.close()
        except BaseException:
            try:
                replacement.close()
            except BaseException:
                pass
            raise
        self._generation = next_generation
        self._client = replacement
        self._restart_count += 1
        if protocol_failure:
            self._protocol_failure_count += 1

    @staticmethod
    def _validate_response(
        request: AxRequestEnvelope,
        response: AxResponseEnvelope,
        generation: int,
    ) -> None:
        if (
            response.request_id != request.request_id
            or response.command != request.command
            or response.worker_generation != generation
        ):
            raise SemanticWorkerTransportError(
                "worker response identity does not match its request"
            )


class PipeSemanticWorkerClient:
    """Serialized private-Pipe client that keeps handler objects child-local."""

    def __init__(
        self,
        *,
        generation: int,
        clock: Clock,
        handler_factory: Callable[
            [int], Callable[[AxRequestEnvelope], AxResponseEnvelope]
        ],
        transport_grace_ms: int,
        mp_context: multiprocessing.context.BaseContext | None = None,
    ) -> None:
        context = mp_context or multiprocessing.get_context()
        parent, child = context.Pipe(duplex=True)
        self._connection = parent
        self._clock = clock
        self._transport_grace_ns = transport_grace_ms * 1_000_000
        self._process = context.Process(
            target=_pipe_worker_main,
            args=(child, handler_factory, generation),
            name=f"computer-interaction-ax-slot-0-g{generation}",
            daemon=True,
        )
        self._process.start()
        child.close()
        self._closed = False

    def send(self, request: AxRequestEnvelope) -> AxResponseEnvelope:
        if self._closed:
            raise SemanticWorkerTransportError("worker pipe is closed")
        self._connection.send(request.to_wire())
        remaining_ns = (
            request.absolute_deadline_monotonic_ns
            - self._clock.monotonic_ns()
            + self._transport_grace_ns
        )
        if remaining_ns <= 0 or not self._connection.poll(
            remaining_ns / 1_000_000_000
        ):
            raise TimeoutError("accessibility worker exceeded its hard deadline")
        try:
            payload = self._connection.recv()
        except EOFError as exc:
            raise SemanticWorkerTransportError(
                "accessibility worker pipe closed unexpectedly"
            ) from exc
        return AxResponseEnvelope.model_validate(payload, strict=False)

    def close(self) -> None:
        try:
            if not self._closed:
                self._closed = True
                self._connection.close()
        finally:
            _terminate_worker_process(self._process)


def _pipe_worker_main(
    connection: Connection,
    handler_factory: Callable[
        [int], Callable[[AxRequestEnvelope], AxResponseEnvelope]
    ],
    generation: int,
) -> None:
    try:
        _reset_child_termination_signal()
        handler = handler_factory(generation)
        while True:
            request: AxRequestEnvelope | None = None
            try:
                payload = connection.recv()
            except EOFError:
                return
            try:
                request = AxRequestEnvelope.model_validate(payload, strict=False)
                if request.worker_generation != generation:
                    response = _worker_error_response(
                        request,
                        generation=generation,
                        code=AxWorkerErrorCode.GENERATION_MISMATCH,
                        category="stale_worker_generation",
                        message="request belongs to a stale worker generation",
                        retryable=False,
                    )
                else:
                    response = handler(request)
                    if not isinstance(response, AxResponseEnvelope):
                        raise TypeError("worker handler returned a non-contract value")
                connection.send(response.to_wire())
            except BaseException as exc:
                if isinstance(exc, (KeyboardInterrupt, SystemExit)):
                    raise
                if request is None:
                    return
                response = _worker_error_response(
                    request,
                    generation=generation,
                    code=AxWorkerErrorCode.NATIVE_ERROR,
                    category="worker_handler_failure",
                    message="accessibility worker handler failed",
                    retryable=False,
                    native_call_started=(
                        request.command == AxCommand.DISPATCH_SEMANTIC
                    ),
                )
                connection.send(response.to_wire())
    finally:
        connection.close()


def _terminate_worker_process(process) -> None:
    if not process.is_alive():
        process.join(timeout=0)
        return
    process.terminate()
    process.join(timeout=_PROCESS_JOIN_TIMEOUT_SECONDS)
    if process.is_alive():
        process.kill()
        process.join(timeout=_PROCESS_JOIN_TIMEOUT_SECONDS)
    if process.is_alive():
        raise SemanticWorkerTerminationError(
            "accessibility worker remained alive after terminate and kill"
        )


def _reset_child_termination_signal() -> None:
    if hasattr(signal, "SIGTERM"):
        signal.signal(signal.SIGTERM, signal.SIG_DFL)


def _deadline_response(
    request: AxRequestEnvelope,
    generation: int,
) -> AxResponseEnvelope:
    return _worker_error_response(
        request,
        generation=generation,
        code=AxWorkerErrorCode.DEADLINE_EXCEEDED,
        category="worker_deadline",
        message="accessibility worker deadline was exceeded",
        retryable=False,
    )


def _worker_error_response(
    request: AxRequestEnvelope,
    *,
    generation: int,
    code: AxWorkerErrorCode,
    category: str,
    message: str,
    retryable: bool,
    native_call_started: bool = False,
) -> AxResponseEnvelope:
    return AxResponseEnvelope(
        contract_version=CONTRACT_VERSION,
        request_id=request.request_id,
        command=request.command,
        ok=False,
        worker_generation=generation,
        error=AxWorkerError(
            code=code,
            category=category,
            message=message,
            retryable=retryable,
            safe_details={},
        ),
        native_call_started=native_call_started,
        native_call_completed=False,
    )


__all__ = [
    "PipeSemanticWorkerClient",
    "RestartableSemanticWorkerClient",
    "SemanticWorkerClosed",
    "SemanticWorkerDiagnostics",
    "SemanticWorkerQueueFull",
    "SemanticWorkerSupervisorError",
    "SemanticWorkerTerminationError",
    "SemanticWorkerTransportError",
    "Slot0SemanticWorkerSupervisor",
]
