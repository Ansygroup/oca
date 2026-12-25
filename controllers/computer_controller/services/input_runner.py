"""Cancellation-aware execution wrapper for physical-input routes."""

from __future__ import annotations

from collections.abc import Callable
from dataclasses import dataclass
import threading
from typing import Generic, TypeVar

import anyio
from fastapi import Request

from computer_controller.contracts.outcomes import CleanupResult, CleanupStatus
from computer_controller.contracts.scheduler import PhysicalInputAcquire
from computer_controller.contracts.scheduler import PhysicalInputRelease
from computer_controller.core.physical_input import (
    CancellationState,
    DEFAULT_CLEANUP_TIMEOUT_NS,
    PhysicalInputSession,
    PhysicalInputUnavailable,
    physical_input_authority,
    resolve_desktop_resource_key,
)


T = TypeVar("T")
CleanupObserver = Callable[[CleanupResult], None]


@dataclass(frozen=True)
class InputOperationResult(Generic[T]):
    """Operation value paired with the final bounded cleanup evidence."""

    value: T
    release: PhysicalInputRelease


class InputOperationFailure(RuntimeError):
    """Ordinary operation failure paired with its cleanup evidence."""

    def __init__(
        self,
        original_exception: Exception,
        release: PhysicalInputRelease,
    ) -> None:
        super().__init__("physical-input operation failed")
        self.original_exception = original_exception
        self.release = release


async def run_input_operation(
    request: Request,
    *,
    acquire: PhysicalInputAcquire,
    cancellation: CancellationState,
    operation: Callable[[PhysicalInputSession], T],
    cleanup_observer: CleanupObserver,
) -> InputOperationResult[T]:
    """Run one caller-owned input sequence and wait for bounded cleanup."""

    resolved_desktop_key = resolve_desktop_resource_key()
    if resolved_desktop_key is None:
        raise PhysicalInputUnavailable(
            "the interactive desktop identity is unavailable"
        )
    if resolved_desktop_key != acquire.desktop_resource_key:
        raise PhysicalInputUnavailable(
            "the requested physical-input desktop is not this process desktop"
        )
    disconnect_watch_done = anyio.Event()
    worker_done = threading.Event()
    state_guard = threading.Lock()
    observer_guard = threading.Lock()
    session_cell: list[PhysicalInputSession] = []
    cleanup_delivered = False

    def deliver_cleanup(cleanup: CleanupResult) -> None:
        nonlocal cleanup_delivered
        with observer_guard:
            if cleanup_delivered:
                return
            cleanup_delivered = True
        cleanup_observer(cleanup)

    def run_blocking() -> InputOperationResult[T]:
        try:
            session = physical_input_authority.acquire(
                acquire,
                cancellation=cancellation,
            )
        except Exception:
            try:
                deliver_cleanup(
                    CleanupResult(
                        status=CleanupStatus.NOT_NEEDED,
                        released_buttons=[],
                        released_keys=[],
                        attempted=False,
                    )
                )
            finally:
                worker_done.set()
            raise
        with state_guard:
            session_cell.append(session)
        operation_error: Exception | None = None
        try:
            try:
                value = operation(session)
            except Exception as exc:
                operation_error = exc
            try:
                cleanup = session.release()
            except Exception as exc:
                cleanup = CleanupResult(
                    status=CleanupStatus.UNKNOWN,
                    released_buttons=[],
                    released_keys=[],
                    attempted=True,
                    error_category="release_unknown",
                )
                if operation_error is None:
                    operation_error = exc
            release = PhysicalInputRelease(
                token_id=session.token.token_id,
                cleanup=cleanup,
            )
            deliver_cleanup(cleanup)
        finally:
            worker_done.set()

        if operation_error is not None:
            failure = InputOperationFailure(operation_error, release)
            raise failure from operation_error
        return InputOperationResult(value=value, release=release)

    async def watch_disconnect() -> None:
        while not disconnect_watch_done.is_set():
            if await request.is_disconnected():
                cancellation.cancel()
                return
            await anyio.sleep(0.05)

    operation_result: InputOperationResult[T] | None = None
    operation_failure: Exception | None = None
    async with anyio.create_task_group() as task_group:
        task_group.start_soon(watch_disconnect)
        try:
            try:
                operation_result = await anyio.to_thread.run_sync(
                    run_blocking,
                    abandon_on_cancel=True,
                )
            except anyio.get_cancelled_exc_class():
                cancellation.cancel()
                cleanup_wait_seconds = (
                    DEFAULT_CLEANUP_TIMEOUT_NS / 1_000_000_000
                )
                with anyio.CancelScope(shield=True):
                    with anyio.move_on_after(cleanup_wait_seconds):
                        await anyio.to_thread.run_sync(
                            worker_done.wait,
                            abandon_on_cancel=True,
                        )
                if not worker_done.is_set():
                    with state_guard:
                        session = session_cell[0] if session_cell else None
                    if session is not None:
                        deliver_cleanup(
                            CleanupResult(
                                status=CleanupStatus.UNKNOWN,
                                released_buttons=[],
                                released_keys=[],
                                attempted=True,
                                error_category=(
                                    "native_call_in_flight"
                                    if physical_input_authority.status()[
                                        "native_dispatch_in_flight"
                                    ]
                                    else "owner_did_not_quiesce"
                                ),
                            )
                        )
                    else:
                        deliver_cleanup(
                            CleanupResult(
                                status=CleanupStatus.NOT_NEEDED,
                                released_buttons=[],
                                released_keys=[],
                                attempted=False,
                            )
                        )
                raise
            except Exception as exc:
                operation_failure = exc
        finally:
            disconnect_watch_done.set()
            task_group.cancel_scope.cancel()
    if operation_failure is not None:
        raise operation_failure
    if operation_result is None:
        raise RuntimeError("physical-input worker returned no result")
    return operation_result
