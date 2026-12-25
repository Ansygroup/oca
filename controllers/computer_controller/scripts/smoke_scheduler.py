"""Fast, GUI-free smoke test for the P1-05 scheduler."""

from __future__ import annotations

import concurrent.futures
import threading
import time
from collections.abc import Callable
from datetime import datetime, timezone

from computer_controller.contracts.outcomes import CleanupResult, CleanupStatus
from computer_controller.contracts.scalars import LeaseMode
from computer_controller.contracts.scheduler import (
    CancellationReason,
    EpochAdvanceRequest,
    EpochDispatchState,
    EpochPolicy,
    LeaseRelease,
    LeaseRequest,
    PhysicalInputAcquire,
    PhysicalInputRelease,
    ResourceClaim,
    SchedulerCancellation,
)
from computer_controller.core.physical_input import PhysicalInputAuthority
from computer_controller.core.resource_keys import (
    desktop_resource_key,
    resource_class,
    window_resource_key,
)
from computer_controller.core.scheduler import (
    BoundedResourceScheduler,
    SchedulerCancelled,
    SchedulerRejected,
)

PRINCIPAL_A = "a" * 64
PRINCIPAL_B = "b" * 64


class _Clock:
    def monotonic_ns(self) -> int:
        return time.monotonic_ns()

    def wall_timestamp(self) -> str:
        return (
            datetime.now(timezone.utc)
            .isoformat(timespec="milliseconds")
            .replace("+00:00", "Z")
        )


class _Cancellation:
    def __init__(self, cancellation_id: str) -> None:
        self._cancellation_id = cancellation_id
        self._event = threading.Event()

    @property
    def cancellation_id(self) -> str:
        return self._cancellation_id

    def cancel(self) -> None:
        self._event.set()

    def is_cancelled(self) -> bool:
        return self._event.is_set()

    def checkpoint(self, absolute_deadline_monotonic_ns: int) -> None:
        if self.is_cancelled():
            raise RuntimeError("operation cancelled")
        if time.monotonic_ns() >= absolute_deadline_monotonic_ns:
            raise TimeoutError("absolute deadline exceeded")


class _Harness:
    def __init__(self) -> None:
        self.clock = _Clock()
        self.input = PhysicalInputAuthority()
        self._lease = 0
        self._request = 0
        self._cancellation = 0
        self.scheduler = BoundedResourceScheduler(
            clock=self.clock,
            physical_input=self.input,
            pending_global_max=16,
            pending_owner_max=8,
            pending_resource_max=8,
            resource_entries_max=64,
            lease_id_factory=self._lease_id,
            wait_poll_seconds=0.005,
        )

    def _lease_id(self) -> str:
        self._lease += 1
        return f"lease_smoke_{self._lease}"

    def cancellation(self) -> _Cancellation:
        self._cancellation += 1
        return _Cancellation(f"cancel_smoke_{self._cancellation}")

    def claim(
        self,
        key: str,
        *,
        mode: LeaseMode = LeaseMode.WRITE,
        mutation: bool = False,
        expected: int = 0,
    ) -> ResourceClaim:
        self.scheduler.register_resource(key, "smoke_service")
        return ResourceClaim(
            resource_key=key,
            mode=mode,
            expected_epoch=expected,
            epoch_policy=EpochPolicy.EQUAL,
            mutation=mutation,
        )

    def request(
        self,
        claims: list[ResourceClaim],
        cancellation: _Cancellation,
        *,
        principal: str = PRINCIPAL_A,
        run_id: str | None = None,
    ) -> LeaseRequest:
        self._request += 1
        values = {
            "contract_version": 1,
            "request_id": f"req_smoke_{self._request:04d}",
            "principal_hash": principal,
            "claims": claims,
            "absolute_deadline_monotonic_ns": time.monotonic_ns() + 5_000_000_000,
            "cancellation_id": cancellation.cancellation_id,
        }
        if run_id is not None:
            values["run_id"] = run_id
        return LeaseRequest(**values)

    def acquire(self, claims, *, principal=PRINCIPAL_A, run_id=None):
        cancellation = self.cancellation()
        request = self.request(
            list(claims),
            cancellation,
            principal=principal,
            run_id=run_id,
        )
        return self.scheduler.acquire(request, cancellation), request

    def release(self, lease) -> None:
        self.scheduler.release(
            LeaseRelease(
                contract_version=1,
                lease_id=lease.lease_id,
                cleanup_status=CleanupStatus.NOT_NEEDED,
                released_at_monotonic_ns=time.monotonic_ns(),
            )
        )


def _wait_for(predicate: Callable[[], bool], timeout: float = 2.0) -> None:
    wake = threading.Event()
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        if predicate():
            return
        wake.wait(0.005)
    raise AssertionError("smoke-test condition timed out")


def _require(condition: object, message: str) -> None:
    if not condition:
        raise AssertionError(message)


def run_smoke(emit: Callable[[str], None] = print) -> tuple[str, ...]:
    harness = _Harness()
    passed: list[str] = []

    def passed_check(name: str) -> None:
        passed.append(name)
        emit(f"PASS {name}")

    first_key = window_resource_key("synthetic", "window-1", 1)
    second_key = window_resource_key("synthetic", "window-2", 1)
    desktop = desktop_resource_key("synthetic-desktop")
    _require(resource_class(first_key) == "window", "window key is invalid")
    _require(resource_class(desktop) == "desktop", "desktop key is invalid")
    passed_check("resource keys")

    read = harness.claim(first_key, mode=LeaseMode.READ)
    first_read, _ = harness.acquire([read], principal=PRINCIPAL_A)
    second_read, _ = harness.acquire([read], principal=PRINCIPAL_B)
    writer_cancel = harness.cancellation()
    writer_request = harness.request(
        [harness.claim(first_key)],
        writer_cancel,
        run_id="writer",
    )
    late_cancel = harness.cancellation()
    late_request = harness.request(
        [read],
        late_cancel,
        principal=PRINCIPAL_B,
        run_id="late-reader",
    )
    with concurrent.futures.ThreadPoolExecutor(max_workers=2) as executor:
        writer_future = executor.submit(
            harness.scheduler.acquire,
            writer_request,
            writer_cancel,
        )
        _wait_for(lambda: harness.scheduler.snapshot().pending_count == 1)
        late_future = executor.submit(
            harness.scheduler.acquire,
            late_request,
            late_cancel,
        )
        _wait_for(lambda: harness.scheduler.snapshot().pending_count == 2)
        harness.release(first_read)
        harness.release(second_read)
        writer = writer_future.result(timeout=2)
        _require(not late_future.done(), "late reader bypassed the writer barrier")
        harness.release(writer)
        late_read = late_future.result(timeout=2)
        harness.release(late_read)
    passed_check("writer barrier and admitted order")

    held, _ = harness.acquire([harness.claim(first_key)])
    multi_cancel = harness.cancellation()
    multi_request = harness.request(
        [harness.claim(first_key), harness.claim(second_key)],
        multi_cancel,
        principal=PRINCIPAL_B,
    )
    with concurrent.futures.ThreadPoolExecutor(max_workers=1) as executor:
        multi_future = executor.submit(
            harness.scheduler.acquire,
            multi_request,
            multi_cancel,
        )
        _wait_for(lambda: harness.scheduler.snapshot().pending_count == 1)
        _require(
            harness.scheduler.snapshot().active_by_resource_class == (("window", 1),),
            "multi-resource waiter held a partial lease",
        )
        harness.release(held)
        multi = multi_future.result(timeout=2)
        _require(len(multi.epochs) == 2, "multi-resource grant was incomplete")
        harness.release(multi)
    passed_check("multi-resource all-or-nothing grant")

    mutation, mutation_request = harness.acquire(
        [harness.claim(first_key, mutation=True)]
    )
    advance = EpochAdvanceRequest(
        contract_version=1,
        lease_id=mutation.lease_id,
        request_id=mutation_request.request_id,
        action_index=0,
        resource_keys=[first_key],
        dispatch_state=EpochDispatchState.STARTED,
        occurred_at_monotonic_ns=time.monotonic_ns(),
    )
    first_advance = harness.scheduler.advance_epoch(advance)
    duplicate = harness.scheduler.advance_epoch(advance)
    _require(first_advance == duplicate, "duplicate advancement changed its result")
    _require(
        harness.scheduler.current_epoch(first_key) == 1,
        "duplicate advancement changed the epoch",
    )
    harness.release(mutation)
    stale_cancel = harness.cancellation()
    stale_request = harness.request(
        [harness.claim(first_key, mutation=True, expected=0)],
        stale_cancel,
    )
    try:
        harness.scheduler.acquire(stale_request, stale_cancel)
    except SchedulerRejected:
        pass
    else:
        raise AssertionError("stale epoch unexpectedly acquired a lease")
    passed_check("exact-once epoch advancement")

    held, _ = harness.acquire([harness.claim(second_key, expected=0)])
    queued_cancel = harness.cancellation()
    queued_request = harness.request(
        [harness.claim(second_key, expected=0)],
        queued_cancel,
        principal=PRINCIPAL_B,
    )
    with concurrent.futures.ThreadPoolExecutor(max_workers=1) as executor:
        queued_future = executor.submit(
            harness.scheduler.acquire,
            queued_request,
            queued_cancel,
        )
        _wait_for(lambda: harness.scheduler.snapshot().pending_count == 1)
        harness.scheduler.cancel(
            SchedulerCancellation(
                contract_version=1,
                cancellation_id=queued_cancel.cancellation_id,
                reason=CancellationReason.CLIENT,
            )
        )
        try:
            queued_future.result(timeout=2)
        except SchedulerCancelled:
            pass
        else:
            raise AssertionError("cancelled waiter unexpectedly acquired a lease")
    harness.release(held)
    passed_check("queued cancellation")

    desktop_lease, _ = harness.acquire([harness.claim(desktop, mutation=True)])
    token = harness.scheduler.acquire_physical_token(
        PhysicalInputAcquire(
            contract_version=1,
            lease_id=desktop_lease.lease_id,
            desktop_resource_key=desktop,
            owner_id="owner_smoke",
            absolute_deadline_monotonic_ns=time.monotonic_ns() + 2_000_000_000,
        ),
        harness.cancellation(),
    )
    _require(
        harness.scheduler.physical_session(
            token.token_id,
            desktop_lease.lease_id,
        ),
        "physical-input token did not resolve",
    )
    harness.scheduler.release_physical_token(
        PhysicalInputRelease(
            token_id=token.token_id,
            cleanup=CleanupResult(
                status=CleanupStatus.NOT_NEEDED,
                released_buttons=[],
                released_keys=[],
                attempted=False,
            ),
        )
    )
    harness.release(desktop_lease)
    replacement, _ = harness.acquire([harness.claim(desktop, mutation=True)])
    harness.release(replacement)
    passed_check("physical-input token lifecycle")

    snapshot = harness.scheduler.shutdown(time.monotonic_ns() + 1_000_000_000)
    _require(snapshot.closed, "scheduler remained open after shutdown")
    _require(snapshot.pending_count == 0, "shutdown retained pending work")
    _require(snapshot.active_lease_count == 0, "shutdown retained a lease")
    _require(
        snapshot.physical_pending_count == 0,
        "shutdown retained a pending input request",
    )
    _require(snapshot.physical_token_count == 0, "shutdown retained an input token")
    passed_check("clean scheduler shutdown")
    emit(f"Scheduler smoke passed: {len(passed)} checks")
    return tuple(passed)


def main() -> int:
    run_smoke()
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
