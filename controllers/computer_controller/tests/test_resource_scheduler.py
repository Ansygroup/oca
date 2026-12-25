import concurrent.futures
import threading
import time
import unittest

from computer_controller.contracts.errors import ErrorCode
from computer_controller.contracts.outcomes import CleanupResult, CleanupStatus
from computer_controller.contracts.protocols import ResourceScheduler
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
from computer_controller.contracts.testing import ManualCancellation, ManualClock
from computer_controller.core.physical_input import (
    CancellationState,
    PhysicalInputAuthority,
)
from computer_controller.core.resource_keys import (
    desktop_resource_key,
    window_resource_key,
)
from computer_controller.core.scheduler import (
    BoundedResourceScheduler,
    SchedulerCancelled,
    SchedulerClosed,
    SchedulerLeaseError,
    SchedulerRejected,
    SchedulerResourceCapacityError,
)

PRINCIPAL_A = "a" * 64
PRINCIPAL_B = "b" * 64


class LeaseIds:
    def __init__(self):
        self._next = 1
        self._lock = threading.Lock()

    def __call__(self):
        with self._lock:
            value = self._next
            self._next += 1
        return f"lease_test_{value}"


class SchedulerFixture:
    def __init__(
        self,
        *,
        global_max=32,
        owner_max=16,
        resource_max=16,
        resource_entries_max=256,
    ):
        self.clock = ManualClock()
        self.input = PhysicalInputAuthority(clock=self.clock.monotonic_ns)
        self.scheduler = BoundedResourceScheduler(
            clock=self.clock,
            physical_input=self.input,
            pending_global_max=global_max,
            pending_owner_max=owner_max,
            pending_resource_max=resource_max,
            resource_entries_max=resource_entries_max,
            lease_id_factory=LeaseIds(),
            wait_poll_seconds=0.002,
        )
        self._request = 0
        self._cancellation = 0

    def cancellation(self):
        self._cancellation += 1
        return ManualCancellation(
            f"cancel_test_{self._cancellation}",
            clock=self.clock,
        )

    def claim(
        self,
        key,
        *,
        mode=LeaseMode.WRITE,
        expected=0,
        mutation=False,
        policy=EpochPolicy.EQUAL,
    ):
        self.scheduler.register_resource(key, "fixture_service")
        values = {
            "resource_key": key,
            "mode": mode,
            "epoch_policy": policy,
            "mutation": mutation,
        }
        if policy != EpochPolicy.IGNORE_FOR_READ:
            values["expected_epoch"] = expected
        return ResourceClaim(**values)

    def request(self, claims, cancellation, *, principal=PRINCIPAL_A, run=None):
        self._request += 1
        values = {
            "contract_version": 1,
            "request_id": f"req_test_{self._request:04d}",
            "principal_hash": principal,
            "claims": list(claims),
            "absolute_deadline_monotonic_ns": (
                self.clock.monotonic_ns() + 10_000_000_000
            ),
            "cancellation_id": cancellation.cancellation_id,
        }
        if run is not None:
            values["run_id"] = run
        return LeaseRequest(**values)
    def acquire(self, claims, *, principal=PRINCIPAL_A, run=None):
        cancellation = self.cancellation()
        request = self.request(
            claims,
            cancellation,
            principal=principal,
            run=run,
        )
        return self.scheduler.acquire(request, cancellation), request

    def release(self, lease):
        self.scheduler.release(
            LeaseRelease(
                contract_version=1,
                lease_id=lease.lease_id,
                cleanup_status=CleanupStatus.NOT_NEEDED,
                released_at_monotonic_ns=self.clock.monotonic_ns(),
            )
        )


class ResourceBindingInspectionTests(unittest.TestCase):
    def test_inspection_requires_an_active_authorized_binding(self):
        fixture = SchedulerFixture()
        key = window_resource_key("synthetic", "inspection", 1)
        fixture.scheduler.register_resource(key, "root-1", PRINCIPAL_A)
        snapshot = fixture.scheduler.inspect_resource_binding(key, PRINCIPAL_A)
        self.assertIsNotNone(snapshot)
        self.assertEqual(snapshot.resource_key, key)
        self.assertEqual(snapshot.current_epoch, 0)
        self.assertIsNone(
            fixture.scheduler.inspect_resource_binding(key, PRINCIPAL_B)
        )
        fixture.scheduler.suspend_resource(key, "root-1")
        self.assertIsNone(
            fixture.scheduler.inspect_resource_binding(key, PRINCIPAL_A)
        )

    def test_unknown_inspection_does_not_create_resource_state(self):
        fixture = SchedulerFixture()
        key = window_resource_key("synthetic", "unknown", 1)
        before = fixture.scheduler.snapshot().resource_count
        self.assertIsNone(
            fixture.scheduler.inspect_resource_binding(key, PRINCIPAL_A)
        )
        self.assertEqual(fixture.scheduler.snapshot().resource_count, before)


def wait_for(predicate, *, timeout=2):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        if predicate():
            return
        time.sleep(0.002)
    raise AssertionError("condition was not reached before timeout")


def physical_request(fixture, lease_id, desktop, owner):
    return PhysicalInputAcquire(
        contract_version=1,
        lease_id=lease_id,
        desktop_resource_key=desktop,
        owner_id=owner,
        absolute_deadline_monotonic_ns=(fixture.clock.monotonic_ns() + 1_000_000_000),
    )


def release_physical_token(fixture, token):
    fixture.scheduler.release_physical_token(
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


class LeaseSchedulingTests(unittest.TestCase):
    def test_implementation_satisfies_the_frozen_scheduler_protocol(self):
        fixture = SchedulerFixture()
        self.assertIsInstance(fixture.scheduler, ResourceScheduler)

    def test_independent_resources_overlap_without_a_global_lock(self):
        fixture = SchedulerFixture()
        first_key = window_resource_key("synthetic", "window-1", 1)
        second_key = window_resource_key("synthetic", "window-2", 1)
        first, _ = fixture.acquire([fixture.claim(first_key)])
        second, _ = fixture.acquire(
            [fixture.claim(second_key)],
            principal=PRINCIPAL_B,
        )
        self.assertEqual(fixture.scheduler.snapshot().active_lease_count, 2)
        fixture.release(first)
        fixture.release(second)

    def test_identical_duplicate_claims_collapse_to_one_lease_epoch(self):
        fixture = SchedulerFixture()
        key = window_resource_key("synthetic", "window-1", 1)
        claim = fixture.claim(key, mode=LeaseMode.READ)
        lease, _ = fixture.acquire([claim, claim])
        self.assertEqual(len(lease.epochs), 1)
        fixture.release(lease)

    def test_inconsistent_duplicate_claims_are_typed_invalid_requests(self):
        fixture = SchedulerFixture()
        key = window_resource_key("synthetic", "window-1", 1)
        cancellation = fixture.cancellation()
        request = fixture.request(
            [
                fixture.claim(key, mode=LeaseMode.READ, expected=0),
                fixture.claim(key, mode=LeaseMode.READ, expected=1),
            ],
            cancellation,
        )
        with self.assertRaises(SchedulerRejected) as raised:
            fixture.scheduler.acquire(request, cancellation)
        self.assertEqual(raised.exception.error.code, ErrorCode.INVALID_REQUEST)

    def test_request_and_cancellation_identity_must_match(self):
        fixture = SchedulerFixture()
        key = window_resource_key("synthetic", "window-1", 1)
        request_cancellation = fixture.cancellation()
        request = fixture.request([fixture.claim(key)], request_cancellation)
        different_cancellation = fixture.cancellation()
        with self.assertRaises(SchedulerRejected) as raised:
            fixture.scheduler.acquire(request, different_cancellation)
        self.assertEqual(raised.exception.error.code, ErrorCode.INVALID_REQUEST)

    def test_ignore_for_read_rejects_an_expected_epoch(self):
        fixture = SchedulerFixture()
        key = window_resource_key("synthetic", "window-1", 1)
        cancellation = fixture.cancellation()
        request = fixture.request(
            [
                ResourceClaim(
                    resource_key=key,
                    mode=LeaseMode.READ,
                    expected_epoch=0,
                    epoch_policy=EpochPolicy.IGNORE_FOR_READ,
                    mutation=False,
                )
            ],
            cancellation,
        )
        with self.assertRaises(SchedulerRejected) as raised:
            fixture.scheduler.acquire(request, cancellation)
        self.assertEqual(raised.exception.error.code, ErrorCode.INVALID_REQUEST)

    def test_bounded_gap_is_schema_valid_but_refused_in_phase_one(self):
        fixture = SchedulerFixture()
        key = window_resource_key("synthetic", "window-1", 1)
        cancellation = fixture.cancellation()
        request = fixture.request(
            [
                ResourceClaim(
                    resource_key=key,
                    mode=LeaseMode.WRITE,
                    expected_epoch=0,
                    epoch_policy=EpochPolicy.AUTHORIZED_BOUNDED_GAP,
                    max_epoch_gap=1,
                    mutation=True,
                )
            ],
            cancellation,
        )
        with self.assertRaises(SchedulerRejected) as raised:
            fixture.scheduler.acquire(request, cancellation)
        self.assertEqual(
            raised.exception.error.code,
            ErrorCode.UNSUPPORTED_CAPABILITY,
        )

    def test_reads_overlap_writer_barrier_orders_late_read_after_writer(self):
        fixture = SchedulerFixture()
        key = window_resource_key("synthetic", "window-1", 1)
        read = fixture.claim(key, mode=LeaseMode.READ)
        first, _ = fixture.acquire([read], principal=PRINCIPAL_A)
        second, _ = fixture.acquire([read], principal=PRINCIPAL_B)

        writer_cancel = fixture.cancellation()
        writer_request = fixture.request(
            [fixture.claim(key)],
            writer_cancel,
            principal=PRINCIPAL_A,
            run="run_writer",
        )
        late_cancel = fixture.cancellation()
        late_request = fixture.request(
            [read],
            late_cancel,
            principal=PRINCIPAL_B,
            run="run_late_read",
        )
        with concurrent.futures.ThreadPoolExecutor(max_workers=2) as executor:
            writer_future = executor.submit(
                fixture.scheduler.acquire,
                writer_request,
                writer_cancel,
            )
            wait_for(lambda: fixture.scheduler.snapshot().pending_count == 1)
            late_future = executor.submit(
                fixture.scheduler.acquire,
                late_request,
                late_cancel,
            )
            wait_for(lambda: fixture.scheduler.snapshot().pending_count == 2)
            fixture.release(first)
            fixture.release(second)
            writer = writer_future.result(timeout=2)
            self.assertFalse(late_future.done())
            fixture.release(writer)
            late = late_future.result(timeout=2)
            fixture.release(late)
        self.assertEqual(fixture.scheduler.snapshot().active_lease_count, 0)

    def test_queued_multi_resource_writer_blocks_later_subset_writer(self):
        fixture = SchedulerFixture()
        first_key = window_resource_key("synthetic", "window-1", 1)
        second_key = window_resource_key("synthetic", "window-2", 1)
        held, _ = fixture.acquire([fixture.claim(second_key)])
        multi_cancel = fixture.cancellation()
        multi_request = fixture.request(
            [fixture.claim(first_key), fixture.claim(second_key)],
            multi_cancel,
            principal=PRINCIPAL_B,
        )
        subset_cancel = fixture.cancellation()
        subset_request = fixture.request(
            [fixture.claim(first_key)],
            subset_cancel,
        )
        with concurrent.futures.ThreadPoolExecutor(max_workers=2) as executor:
            try:
                multi_future = executor.submit(
                    fixture.scheduler.acquire,
                    multi_request,
                    multi_cancel,
                )
                wait_for(lambda: fixture.scheduler.snapshot().pending_count == 1)
                subset_future = executor.submit(
                    fixture.scheduler.acquire,
                    subset_request,
                    subset_cancel,
                )
                wait_for(lambda: fixture.scheduler.snapshot().pending_count == 2)
                self.assertFalse(subset_future.done())
                fixture.release(held)
                held = None
                multi = multi_future.result(timeout=2)
                self.assertFalse(subset_future.done())
                self.assertEqual(len(multi.epochs), 2)
                fixture.release(multi)
                subset = subset_future.result(timeout=2)
                fixture.release(subset)
            finally:
                fixture.scheduler.shutdown(fixture.clock.monotonic_ns() + 1_000_000_000)
        self.assertEqual(fixture.scheduler.snapshot().active_lease_count, 0)

    def test_ignore_for_read_succeeds_after_a_mutation_advances_the_epoch(self):
        fixture = SchedulerFixture()
        key = window_resource_key("synthetic", "window-1", 1)
        writer, writer_request = fixture.acquire([fixture.claim(key, mutation=True)])
        fixture.scheduler.advance_epoch(
            EpochAdvanceRequest(
                contract_version=1,
                lease_id=writer.lease_id,
                request_id=writer_request.request_id,
                resource_keys=[key],
                dispatch_state=EpochDispatchState.STARTED,
                occurred_at_monotonic_ns=fixture.clock.monotonic_ns(),
            )
        )
        fixture.release(writer)
        stale_cancel = fixture.cancellation()
        stale_request = fixture.request(
            [fixture.claim(key, expected=0)],
            stale_cancel,
        )
        with self.assertRaises(SchedulerRejected) as raised:
            fixture.scheduler.acquire(stale_request, stale_cancel)
        self.assertEqual(raised.exception.error.code, ErrorCode.STATE_STALE)
        cached, _ = fixture.acquire(
            [
                fixture.claim(
                    key,
                    mode=LeaseMode.READ,
                    policy=EpochPolicy.IGNORE_FOR_READ,
                )
            ]
        )
        self.assertEqual(cached.epochs[0].epoch, 1)
        fixture.release(cached)

    def test_writers_rotate_owners_while_preserving_each_owner_fifo(self):
        fixture = SchedulerFixture()
        key = window_resource_key("synthetic", "window-1", 1)
        held, _ = fixture.acquire([fixture.claim(key)], run="holder")

        def queued_request(principal, run):
            cancellation = fixture.cancellation()
            return (
                fixture.request(
                    [fixture.claim(key)],
                    cancellation,
                    principal=principal,
                    run=run,
                ),
                cancellation,
            )

        first_a = queued_request(PRINCIPAL_A, "run_a")
        second_a = queued_request(PRINCIPAL_A, "run_a")
        first_b = queued_request(PRINCIPAL_B, "run_b")
        first_c = queued_request("c" * 64, "run_c")
        with concurrent.futures.ThreadPoolExecutor(max_workers=4) as executor:
            futures = []
            for expected_depth, (request, cancellation) in enumerate(
                (first_a, second_a, first_b, first_c),
                start=1,
            ):
                futures.append(
                    executor.submit(
                        fixture.scheduler.acquire,
                        request,
                        cancellation,
                    )
                )
                wait_for(
                    lambda expected=expected_depth: (
                        fixture.scheduler.snapshot().pending_count == expected
                    )
                )

            fixture.release(held)
            expected_order = (0, 2, 3, 1)
            for position, future_index in enumerate(expected_order):
                lease = futures[future_index].result(timeout=2)
                for later_index in expected_order[position + 1 :]:
                    self.assertFalse(futures[later_index].done())
                fixture.release(lease)
        self.assertEqual(fixture.scheduler.snapshot().active_lease_count, 0)

    def test_multi_resource_waiter_never_holds_a_partial_lease(self):
        fixture = SchedulerFixture()
        first_key = window_resource_key("synthetic", "window-1", 1)
        second_key = window_resource_key("synthetic", "window-2", 1)
        held, _ = fixture.acquire([fixture.claim(first_key)])
        cancellation = fixture.cancellation()
        request = fixture.request(
            [fixture.claim(first_key), fixture.claim(second_key)],
            cancellation,
            principal=PRINCIPAL_B,
        )
        with concurrent.futures.ThreadPoolExecutor(max_workers=1) as executor:
            future = executor.submit(
                fixture.scheduler.acquire,
                request,
                cancellation,
            )
            wait_for(lambda: fixture.scheduler.snapshot().pending_count == 1)
            snapshot = fixture.scheduler.snapshot()
            self.assertEqual(snapshot.active_by_resource_class, (("window", 1),))
            fixture.release(held)
            lease = future.result(timeout=2)
            self.assertEqual(len(lease.epochs), 2)
            fixture.release(lease)

    def test_queue_bounds_refuse_before_dispatch(self):
        fixture = SchedulerFixture(global_max=1, owner_max=1, resource_max=1)
        key = window_resource_key("synthetic", "window-1", 1)
        held, _ = fixture.acquire([fixture.claim(key)])
        first_cancel = fixture.cancellation()
        first_request = fixture.request([fixture.claim(key)], first_cancel)
        with concurrent.futures.ThreadPoolExecutor(max_workers=1) as executor:
            future = executor.submit(
                fixture.scheduler.acquire,
                first_request,
                first_cancel,
            )
            wait_for(lambda: fixture.scheduler.snapshot().pending_count == 1)
            second_cancel = fixture.cancellation()
            second_request = fixture.request([fixture.claim(key)], second_cancel)
            with self.assertRaises(SchedulerRejected) as raised:
                fixture.scheduler.acquire(second_request, second_cancel)
            self.assertEqual(
                raised.exception.error.code,
                ErrorCode.RESOURCE_QUEUE_FULL,
            )
            fixture.scheduler.cancel(
                SchedulerCancellation(
                    contract_version=1,
                    cancellation_id=first_cancel.cancellation_id,
                    reason=CancellationReason.CLIENT,
                )
            )
            with self.assertRaises(SchedulerCancelled):
                future.result(timeout=2)
        fixture.release(held)

    def test_queued_cancellation_has_no_epoch_or_lease_side_effect(self):
        fixture = SchedulerFixture()
        key = window_resource_key("synthetic", "window-1", 1)
        held, _ = fixture.acquire([fixture.claim(key)])
        cancellation = fixture.cancellation()
        request = fixture.request([fixture.claim(key)], cancellation)
        with concurrent.futures.ThreadPoolExecutor(max_workers=1) as executor:
            future = executor.submit(
                fixture.scheduler.acquire,
                request,
                cancellation,
            )
            wait_for(lambda: fixture.scheduler.snapshot().pending_count == 1)
            fixture.clock.advance_ms(1)
            queued_snapshot = fixture.scheduler.snapshot()
            self.assertEqual(queued_snapshot.pending_owner_count, 1)
            self.assertEqual(queued_snapshot.oldest_pending_age_ms, 1)
            self.assertEqual(
                queued_snapshot.pending_by_resource_class,
                (("window", 1),),
            )
            fixture.scheduler.cancel(
                SchedulerCancellation(
                    contract_version=1,
                    cancellation_id=cancellation.cancellation_id,
                    reason=CancellationReason.CLIENT,
                )
            )
            with self.assertRaises(SchedulerCancelled):
                future.result(timeout=2)
        self.assertEqual(fixture.scheduler.current_epoch(key), 0)
        self.assertEqual(fixture.scheduler.snapshot().active_lease_count, 1)
        fixture.release(held)

    def test_deadline_while_queued_is_typed_and_has_no_side_effect(self):
        fixture = SchedulerFixture()
        key = window_resource_key("synthetic", "window-1", 1)
        held, _ = fixture.acquire([fixture.claim(key)])
        cancellation = fixture.cancellation()
        request = fixture.request([fixture.claim(key)], cancellation)
        with concurrent.futures.ThreadPoolExecutor(max_workers=1) as executor:
            future = executor.submit(
                fixture.scheduler.acquire,
                request,
                cancellation,
            )
            wait_for(lambda: fixture.scheduler.snapshot().pending_count == 1)
            fixture.clock.advance_ns(10_000_000_001)
            with self.assertRaises(SchedulerRejected) as raised:
                future.result(timeout=2)
        self.assertEqual(raised.exception.error.code, ErrorCode.DEADLINE_EXCEEDED)
        self.assertEqual(fixture.scheduler.current_epoch(key), 0)
        fixture.release(held)

    def test_epoch_equality_is_rechecked_after_queue_wait(self):
        fixture = SchedulerFixture()
        key = window_resource_key("synthetic", "window-1", 1)
        held, held_request = fixture.acquire([fixture.claim(key, mutation=True)])
        cancellation = fixture.cancellation()
        request = fixture.request(
            [fixture.claim(key, expected=0)],
            cancellation,
            principal=PRINCIPAL_B,
        )
        with concurrent.futures.ThreadPoolExecutor(max_workers=1) as executor:
            future = executor.submit(
                fixture.scheduler.acquire,
                request,
                cancellation,
            )
            wait_for(lambda: fixture.scheduler.snapshot().pending_count == 1)
            fixture.scheduler.advance_epoch(
                EpochAdvanceRequest(
                    contract_version=1,
                    lease_id=held.lease_id,
                    request_id=held_request.request_id,
                    resource_keys=[key],
                    dispatch_state=EpochDispatchState.STARTED,
                    occurred_at_monotonic_ns=fixture.clock.monotonic_ns(),
                )
            )
            fixture.release(held)
            with self.assertRaises(SchedulerRejected) as raised:
                future.result(timeout=2)
        self.assertEqual(raised.exception.error.code, ErrorCode.STATE_STALE)
        self.assertEqual(fixture.scheduler.snapshot().active_lease_count, 0)


class ResourceLifecycleTests(unittest.TestCase):
    @staticmethod
    def claim(key):
        return ResourceClaim(
            resource_key=key,
            mode=LeaseMode.WRITE,
            expected_epoch=0,
            epoch_policy=EpochPolicy.EQUAL,
            mutation=True,
        )

    def test_unregistered_resource_is_rejected_without_creating_epoch_state(self):
        fixture = SchedulerFixture()
        key = window_resource_key("synthetic", "unregistered", 1)
        cancellation = fixture.cancellation()
        request = fixture.request([self.claim(key)], cancellation)

        with self.assertRaises(SchedulerRejected) as raised:
            fixture.scheduler.acquire(request, cancellation)

        self.assertEqual(raised.exception.error.code, ErrorCode.RESOURCE_CONFLICT)
        snapshot = fixture.scheduler.snapshot()
        self.assertEqual(snapshot.resource_count, 0)
        self.assertEqual(snapshot.resource_binding_count, 0)

    def test_unknown_current_epoch_is_zero_without_allocating_resource_state(self):
        fixture = SchedulerFixture()
        key = window_resource_key("synthetic", "never-registered", 1)
        before = fixture.scheduler.snapshot()

        self.assertEqual(fixture.scheduler.current_epoch(key), 0)

        after = fixture.scheduler.snapshot()
        self.assertEqual(after.resource_count, before.resource_count)
        self.assertEqual(
            after.resource_binding_count,
            before.resource_binding_count,
        )
        self.assertEqual(
            after.epochs_by_resource_class,
            before.epochs_by_resource_class,
        )

    def test_resource_capacity_is_bounded_and_retirement_recovers_it(self):
        fixture = SchedulerFixture(resource_entries_max=2)
        first = window_resource_key("synthetic", "window-1", 1)
        second = window_resource_key("synthetic", "window-2", 1)
        third = window_resource_key("synthetic", "window-3", 1)
        fixture.scheduler.register_resource(first, "root_first", PRINCIPAL_A)
        fixture.scheduler.register_resource(second, "root_second", PRINCIPAL_A)

        with self.assertRaises(SchedulerResourceCapacityError):
            fixture.scheduler.register_resource(
                third,
                "root_third",
                PRINCIPAL_A,
            )

        self.assertTrue(fixture.scheduler.retire_resource(first, "root_first"))
        fixture.scheduler.register_resource(third, "root_third", PRINCIPAL_A)
        snapshot = fixture.scheduler.snapshot()
        self.assertEqual(snapshot.resource_count, 2)
        self.assertEqual(snapshot.resource_binding_count, 2)

    def test_released_retired_resources_do_not_accumulate_under_churn(self):
        fixture = SchedulerFixture(resource_entries_max=1)
        for index in range(2_000):
            key = window_resource_key("synthetic", f"window-{index}", 1)
            fixture.scheduler.register_resource(key, "root_churn", PRINCIPAL_A)
            cancellation = fixture.cancellation()
            request = fixture.request([self.claim(key)], cancellation)
            lease = fixture.scheduler.acquire(request, cancellation)
            fixture.release(lease)
            self.assertTrue(fixture.scheduler.retire_resource(key, "root_churn"))

        snapshot = fixture.scheduler.snapshot()
        self.assertEqual(snapshot.active_lease_count, 0)
        self.assertEqual(snapshot.resource_count, 0)
        self.assertEqual(snapshot.resource_binding_count, 0)

    def test_suspended_resource_blocks_work_and_recovery_preserves_epoch(self):
        fixture = SchedulerFixture()
        key = window_resource_key("synthetic", "window-1", 1)
        fixture.scheduler.register_resource(key, "root_recovering", PRINCIPAL_A)
        claim = self.claim(key)
        cancellation = fixture.cancellation()
        request = fixture.request([claim], cancellation)
        lease = fixture.scheduler.acquire(request, cancellation)
        fixture.scheduler.advance_epoch(
            EpochAdvanceRequest(
                contract_version=1,
                lease_id=lease.lease_id,
                request_id=request.request_id,
                resource_keys=[key],
                dispatch_state=EpochDispatchState.STARTED,
                occurred_at_monotonic_ns=fixture.clock.monotonic_ns(),
            )
        )
        fixture.release(lease)

        self.assertTrue(fixture.scheduler.suspend_resource(key, "root_recovering"))
        blocked_cancellation = fixture.cancellation()
        blocked_request = fixture.request([claim], blocked_cancellation)
        with self.assertRaises(SchedulerRejected):
            fixture.scheduler.acquire(blocked_request, blocked_cancellation)
        self.assertEqual(fixture.scheduler.current_epoch(key), 1)
        self.assertEqual(
            fixture.scheduler.snapshot().non_admitting_resource_count,
            1,
        )

        fixture.scheduler.register_resource(key, "root_recovering", PRINCIPAL_A)
        self.assertEqual(fixture.scheduler.current_epoch(key), 1)
        current_cancellation = fixture.cancellation()
        current_request = fixture.request(
            [claim.model_copy(update={"expected_epoch": 1})],
            current_cancellation,
        )
        recovered = fixture.scheduler.acquire(current_request, current_cancellation)
        fixture.release(recovered)

    def test_retirement_rejects_queued_and_new_work_but_drains_active_lease(self):
        fixture = SchedulerFixture()
        key = window_resource_key("synthetic", "window-1", 1)
        fixture.scheduler.register_resource(key, "root_active", PRINCIPAL_A)
        claim = self.claim(key)
        held_cancellation = fixture.cancellation()
        held_request = fixture.request([claim], held_cancellation)
        held = fixture.scheduler.acquire(held_request, held_cancellation)
        queued_cancellation = fixture.cancellation()
        queued_request = fixture.request([claim], queued_cancellation)

        with concurrent.futures.ThreadPoolExecutor(max_workers=1) as executor:
            queued = executor.submit(
                fixture.scheduler.acquire,
                queued_request,
                queued_cancellation,
            )
            wait_for(lambda: fixture.scheduler.snapshot().pending_count == 1)
            self.assertTrue(fixture.scheduler.retire_resource(key, "root_active"))
            with self.assertRaises(SchedulerRejected) as raised:
                queued.result(timeout=2)
        self.assertEqual(raised.exception.error.code, ErrorCode.RESOURCE_CONFLICT)
        self.assertEqual(
            fixture.scheduler.snapshot().non_admitting_resource_count,
            1,
        )

        transition = fixture.scheduler.advance_epoch(
            EpochAdvanceRequest(
                contract_version=1,
                lease_id=held.lease_id,
                request_id=held_request.request_id,
                resource_keys=[key],
                dispatch_state=EpochDispatchState.STARTED,
                occurred_at_monotonic_ns=fixture.clock.monotonic_ns(),
            )
        )
        self.assertEqual(transition.transitions[0].after, 1)
        fixture.release(held)
        self.assertEqual(fixture.scheduler.snapshot().resource_count, 0)

        cancellation = fixture.cancellation()
        request = fixture.request([claim], cancellation)
        with self.assertRaises(SchedulerRejected):
            fixture.scheduler.acquire(request, cancellation)

    def test_principal_scoped_retirement_preserves_other_authorized_binding(self):
        fixture = SchedulerFixture()
        key = window_resource_key("synthetic", "shared-window", 1)
        fixture.scheduler.register_resource(key, "root_a", PRINCIPAL_A)
        fixture.scheduler.register_resource(key, "root_b", PRINCIPAL_B)
        self.assertTrue(fixture.scheduler.retire_resource(key, "root_a"))

        cancellation_a = fixture.cancellation()
        request_a = fixture.request(
            [self.claim(key)],
            cancellation_a,
            principal=PRINCIPAL_A,
        )
        with self.assertRaises(SchedulerRejected):
            fixture.scheduler.acquire(request_a, cancellation_a)

        cancellation_b = fixture.cancellation()
        request_b = fixture.request(
            [self.claim(key)],
            cancellation_b,
            principal=PRINCIPAL_B,
        )
        lease = fixture.scheduler.acquire(request_b, cancellation_b)
        fixture.release(lease)


class EpochTests(unittest.TestCase):
    def test_mutation_advances_each_resource_once_per_action_marker(self):
        fixture = SchedulerFixture()
        key = window_resource_key("synthetic", "window-1", 1)
        lease, lease_request = fixture.acquire([fixture.claim(key, mutation=True)])
        advance = EpochAdvanceRequest(
            contract_version=1,
            lease_id=lease.lease_id,
            request_id=lease_request.request_id,
            action_index=0,
            resource_keys=[key],
            dispatch_state=EpochDispatchState.STARTED,
            occurred_at_monotonic_ns=fixture.clock.monotonic_ns(),
        )
        first = fixture.scheduler.advance_epoch(advance)
        duplicate = fixture.scheduler.advance_epoch(advance)
        self.assertEqual(first, duplicate)
        self.assertEqual(
            (first.transitions[0].before, first.transitions[0].after), (0, 1)
        )
        uncertain = fixture.scheduler.advance_epoch(
            advance.model_copy(
                update={
                    "action_index": 1,
                    "dispatch_state": EpochDispatchState.OUTCOME_UNCERTAIN,
                }
            )
        )
        self.assertEqual(
            (uncertain.transitions[0].before, uncertain.transitions[0].after),
            (1, 2),
        )
        fixture.release(lease)
        stale_cancel = fixture.cancellation()
        stale_request = fixture.request(
            [fixture.claim(key, mutation=True, expected=0)],
            stale_cancel,
        )
        with self.assertRaises(SchedulerRejected) as raised:
            fixture.scheduler.acquire(stale_request, stale_cancel)
        self.assertEqual(raised.exception.error.code, ErrorCode.STATE_STALE)
        current, _ = fixture.acquire([fixture.claim(key, mutation=True, expected=2)])
        fixture.release(current)

    def test_epoch_idempotency_is_bound_to_the_lease_not_caller_request_id(self):
        fixture = SchedulerFixture()
        key = window_resource_key("synthetic", "window-1", 1)
        lease, lease_request = fixture.acquire([fixture.claim(key, mutation=True)])
        omitted = EpochAdvanceRequest(
            contract_version=1,
            lease_id=lease.lease_id,
            request_id=lease_request.request_id,
            resource_keys=[key],
            dispatch_state=EpochDispatchState.STARTED,
            occurred_at_monotonic_ns=fixture.clock.monotonic_ns(),
        )
        first = fixture.scheduler.advance_epoch(omitted)
        same_action = fixture.scheduler.advance_epoch(
            omitted.model_copy(update={"action_index": 0})
        )
        self.assertEqual(first, same_action)
        self.assertEqual(fixture.scheduler.current_epoch(key), 1)
        with self.assertRaises(SchedulerLeaseError):
            fixture.scheduler.advance_epoch(
                omitted.model_copy(update={"request_id": "req_mismatch_lease"})
            )
        self.assertEqual(fixture.scheduler.current_epoch(key), 1)
        fixture.release(lease)

    def test_rejected_multi_resource_advance_is_atomic(self):
        fixture = SchedulerFixture()
        first_key = window_resource_key("synthetic", "window-1", 1)
        second_key = window_resource_key("synthetic", "window-2", 1)
        lease, request = fixture.acquire(
            [
                fixture.claim(first_key, mutation=True),
                fixture.claim(second_key, mutation=True),
            ]
        )
        advance = EpochAdvanceRequest(
            contract_version=1,
            lease_id=lease.lease_id,
            request_id=request.request_id,
            action_index=0,
            resource_keys=[second_key],
            dispatch_state=EpochDispatchState.STARTED,
            occurred_at_monotonic_ns=fixture.clock.monotonic_ns(),
        )
        fixture.scheduler.advance_epoch(advance)

        with self.assertRaises(SchedulerLeaseError):
            fixture.scheduler.advance_epoch(
                advance.model_copy(
                    update={
                        "resource_keys": [first_key, second_key],
                        "dispatch_state": EpochDispatchState.OUTCOME_UNCERTAIN,
                    }
                )
            )

        self.assertEqual(fixture.scheduler.current_epoch(first_key), 0)
        self.assertEqual(fixture.scheduler.current_epoch(second_key), 1)
        first = fixture.scheduler.advance_epoch(
            advance.model_copy(update={"resource_keys": [first_key]})
        )
        self.assertEqual(
            (first.transitions[0].before, first.transitions[0].after), (0, 1)
        )
        fixture.release(lease)

    def test_multi_resource_retry_combines_new_and_existing_markers(self):
        fixture = SchedulerFixture()
        first_key = window_resource_key("synthetic", "window-1", 1)
        second_key = window_resource_key("synthetic", "window-2", 1)
        lease, request = fixture.acquire(
            [
                fixture.claim(first_key, mutation=True),
                fixture.claim(second_key, mutation=True),
            ]
        )
        advance = EpochAdvanceRequest(
            contract_version=1,
            lease_id=lease.lease_id,
            request_id=request.request_id,
            action_index=0,
            resource_keys=[second_key],
            dispatch_state=EpochDispatchState.STARTED,
            occurred_at_monotonic_ns=fixture.clock.monotonic_ns(),
        )
        fixture.scheduler.advance_epoch(advance)

        combined = fixture.scheduler.advance_epoch(
            advance.model_copy(update={"resource_keys": [first_key, second_key]})
        )

        self.assertEqual(
            [
                (transition.resource_key, transition.before, transition.after)
                for transition in combined.transitions
            ],
            [(first_key, 0, 1), (second_key, 0, 1)],
        )
        self.assertEqual(fixture.scheduler.current_epoch(first_key), 1)
        self.assertEqual(fixture.scheduler.current_epoch(second_key), 1)
        fixture.release(lease)

    def test_nonmutation_and_unowned_keys_cannot_advance(self):
        fixture = SchedulerFixture()
        key = window_resource_key("synthetic", "window-1", 1)
        other = window_resource_key("synthetic", "window-2", 1)
        lease, request = fixture.acquire([fixture.claim(key, mutation=False)])
        for resource_key in (key, other):
            with (
                self.subTest(resource_key=resource_key),
                self.assertRaises(SchedulerLeaseError),
            ):
                fixture.scheduler.advance_epoch(
                    EpochAdvanceRequest(
                        contract_version=1,
                        lease_id=lease.lease_id,
                        request_id=request.request_id,
                        resource_keys=[resource_key],
                        dispatch_state=EpochDispatchState.STARTED,
                        occurred_at_monotonic_ns=fixture.clock.monotonic_ns(),
                    )
                )
        fixture.release(lease)


class PhysicalTokenAndLifecycleTests(unittest.TestCase):
    def test_physical_pending_respects_global_limit(self):
        fixture = SchedulerFixture(global_max=1, owner_max=8, resource_max=8)
        first_desktop = desktop_resource_key("physical-global-1")
        second_desktop = desktop_resource_key("physical-global-2")
        first_lease, _ = fixture.acquire(
            [fixture.claim(first_desktop, mutation=True)],
            principal=PRINCIPAL_A,
        )
        second_lease, _ = fixture.acquire(
            [fixture.claim(second_desktop, mutation=True)],
            principal=PRINCIPAL_B,
        )
        blocked_key = window_resource_key("synthetic", "physical-global", 1)
        blocked_lease, _ = fixture.acquire(
            [fixture.claim(blocked_key)],
            principal=PRINCIPAL_A,
        )
        external = fixture.input.acquire(
            physical_request(
                fixture,
                "lease_external_global",
                first_desktop,
                "external_global",
            ),
            cancellation=CancellationState(),
        )
        with concurrent.futures.ThreadPoolExecutor(max_workers=1) as executor:
            future = executor.submit(
                fixture.scheduler.acquire_physical_token,
                physical_request(
                    fixture,
                    first_lease.lease_id,
                    first_desktop,
                    "owner_global_first",
                ),
                fixture.cancellation(),
            )
            wait_for(lambda: fixture.scheduler.snapshot().physical_pending_count == 1)
            lease_cancellation = fixture.cancellation()
            lease_request = fixture.request(
                [fixture.claim(blocked_key)],
                lease_cancellation,
                principal=PRINCIPAL_B,
            )
            with self.assertRaises(SchedulerRejected) as lease_raised:
                fixture.scheduler.acquire(lease_request, lease_cancellation)
            self.assertEqual(
                lease_raised.exception.error.code,
                ErrorCode.RESOURCE_QUEUE_FULL,
            )
            with self.assertRaises(SchedulerRejected) as raised:
                fixture.scheduler.acquire_physical_token(
                    physical_request(
                        fixture,
                        second_lease.lease_id,
                        second_desktop,
                        "owner_global_second",
                    ),
                    fixture.cancellation(),
                )
            self.assertEqual(
                raised.exception.error.code,
                ErrorCode.RESOURCE_QUEUE_FULL,
            )
            self.assertEqual(
                fixture.scheduler.snapshot().physical_pending_count,
                1,
            )
            external.release()
            token = future.result(timeout=2)
        release_physical_token(fixture, token)
        fixture.release(first_lease)
        fixture.release(second_lease)
        fixture.release(blocked_lease)

    def test_physical_pending_respects_owner_limit(self):
        fixture = SchedulerFixture(global_max=8, owner_max=1, resource_max=8)
        first_desktop = desktop_resource_key("physical-owner-1")
        second_desktop = desktop_resource_key("physical-owner-2")
        first_lease, _ = fixture.acquire(
            [fixture.claim(first_desktop, mutation=True)],
            principal=PRINCIPAL_A,
        )
        second_lease, _ = fixture.acquire(
            [fixture.claim(second_desktop, mutation=True)],
            principal=PRINCIPAL_A,
        )
        external = fixture.input.acquire(
            physical_request(
                fixture,
                "lease_external_owner",
                first_desktop,
                "external_owner",
            ),
            cancellation=CancellationState(),
        )
        with concurrent.futures.ThreadPoolExecutor(max_workers=1) as executor:
            future = executor.submit(
                fixture.scheduler.acquire_physical_token,
                physical_request(
                    fixture,
                    first_lease.lease_id,
                    first_desktop,
                    "owner_limit_first",
                ),
                fixture.cancellation(),
            )
            wait_for(lambda: fixture.scheduler.snapshot().physical_pending_count == 1)
            with self.assertRaises(SchedulerRejected) as raised:
                fixture.scheduler.acquire_physical_token(
                    physical_request(
                        fixture,
                        second_lease.lease_id,
                        second_desktop,
                        "owner_limit_second",
                    ),
                    fixture.cancellation(),
                )
            self.assertEqual(
                raised.exception.error.code,
                ErrorCode.RESOURCE_QUEUE_FULL,
            )
            external.release()
            token = future.result(timeout=2)
        release_physical_token(fixture, token)
        fixture.release(first_lease)
        fixture.release(second_lease)

    def test_physical_pending_respects_resource_limit_across_queue_types(self):
        fixture = SchedulerFixture(global_max=8, owner_max=8, resource_max=1)
        desktop = desktop_resource_key("physical-resource")
        lease, _ = fixture.acquire(
            [fixture.claim(desktop, mutation=True)],
            principal=PRINCIPAL_A,
        )
        waiter_cancellation = fixture.cancellation()
        waiter_request = fixture.request(
            [fixture.claim(desktop, mutation=True)],
            waiter_cancellation,
            principal=PRINCIPAL_B,
        )
        with concurrent.futures.ThreadPoolExecutor(max_workers=1) as executor:
            future = executor.submit(
                fixture.scheduler.acquire,
                waiter_request,
                waiter_cancellation,
            )
            wait_for(lambda: fixture.scheduler.snapshot().pending_count == 1)
            with self.assertRaises(SchedulerRejected) as raised:
                fixture.scheduler.acquire_physical_token(
                    physical_request(
                        fixture,
                        lease.lease_id,
                        desktop,
                        "owner_resource_limit",
                    ),
                    fixture.cancellation(),
                )
            self.assertEqual(
                raised.exception.error.code,
                ErrorCode.RESOURCE_QUEUE_FULL,
            )
            self.assertEqual(
                fixture.scheduler.snapshot().physical_pending_count,
                0,
            )
            fixture.scheduler.cancel(
                SchedulerCancellation(
                    contract_version=1,
                    cancellation_id=waiter_cancellation.cancellation_id,
                    reason=CancellationReason.CLIENT,
                )
            )
            with self.assertRaises(SchedulerCancelled):
                future.result(timeout=2)
        fixture.release(lease)

    def test_lease_has_at_most_one_pending_or_active_physical_token(self):
        fixture = SchedulerFixture()
        desktop = desktop_resource_key("physical-per-lease")
        lease, _ = fixture.acquire([fixture.claim(desktop, mutation=True)])
        external = fixture.input.acquire(
            physical_request(
                fixture,
                "lease_external_per_lease",
                desktop,
                "external_per_lease",
            ),
            cancellation=CancellationState(),
        )
        with concurrent.futures.ThreadPoolExecutor(max_workers=1) as executor:
            future = executor.submit(
                fixture.scheduler.acquire_physical_token,
                physical_request(
                    fixture,
                    lease.lease_id,
                    desktop,
                    "owner_pending",
                ),
                fixture.cancellation(),
            )
            wait_for(lambda: fixture.scheduler.snapshot().physical_pending_count == 1)
            with self.assertRaises(SchedulerRejected) as pending_raised:
                fixture.scheduler.acquire_physical_token(
                    physical_request(
                        fixture,
                        lease.lease_id,
                        desktop,
                        "owner_duplicate_pending",
                    ),
                    fixture.cancellation(),
                )
            self.assertEqual(
                pending_raised.exception.error.code,
                ErrorCode.RESOURCE_BUSY,
            )
            external.release()
            token = future.result(timeout=2)

        with self.assertRaises(SchedulerRejected) as active_raised:
            fixture.scheduler.acquire_physical_token(
                physical_request(
                    fixture,
                    lease.lease_id,
                    desktop,
                    "owner_duplicate_active",
                ),
                fixture.cancellation(),
            )
        self.assertEqual(
            active_raised.exception.error.code,
            ErrorCode.RESOURCE_BUSY,
        )
        snapshot = fixture.scheduler.snapshot()
        self.assertEqual(snapshot.physical_pending_count, 0)
        self.assertEqual(snapshot.physical_token_count, 1)
        release_physical_token(fixture, token)
        fixture.release(lease)

    def test_nonmutating_desktop_write_claim_cannot_acquire_physical_input(self):
        fixture = SchedulerFixture()
        desktop = desktop_resource_key("synthetic-desktop")
        lease, _ = fixture.acquire([fixture.claim(desktop, mutation=False)])

        with self.assertRaisesRegex(
            SchedulerLeaseError,
            "mutating desktop write claim",
        ):
            fixture.scheduler.acquire_physical_token(
                PhysicalInputAcquire(
                    contract_version=1,
                    lease_id=lease.lease_id,
                    desktop_resource_key=desktop,
                    owner_id="owner_nonmutating",
                    absolute_deadline_monotonic_ns=(
                        fixture.clock.monotonic_ns() + 1_000_000_000
                    ),
                ),
                fixture.cancellation(),
            )

        snapshot = fixture.scheduler.snapshot()
        self.assertEqual(snapshot.physical_pending_count, 0)
        self.assertEqual(snapshot.physical_token_count, 0)
        self.assertFalse(fixture.input.status()["locked"])
        self.assertEqual(fixture.scheduler.current_epoch(desktop), 0)
        fixture.release(lease)

    def test_token_is_lease_bound_released_and_reacquirable(self):
        fixture = SchedulerFixture()
        desktop = desktop_resource_key("synthetic-desktop")
        lease, _ = fixture.acquire([fixture.claim(desktop, mutation=True)])
        cancellation = fixture.cancellation()
        token = fixture.scheduler.acquire_physical_token(
            PhysicalInputAcquire(
                contract_version=1,
                lease_id=lease.lease_id,
                desktop_resource_key=desktop,
                owner_id="owner_test",
                absolute_deadline_monotonic_ns=(
                    fixture.clock.monotonic_ns() + 1_000_000_000
                ),
            ),
            cancellation,
        )
        self.assertIsNotNone(
            fixture.scheduler.physical_session(token.token_id, lease.lease_id)
        )
        with self.assertRaises(SchedulerLeaseError):
            fixture.scheduler.physical_session(token.token_id, "lease_foreign")
        session = fixture.scheduler.physical_session(token.token_id, lease.lease_id)
        session.record_key_down(
            "a",
            backend="synthetic",
            release=lambda: True,
        )
        cleanup = fixture.scheduler.release_physical_token(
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
        self.assertEqual(cleanup.status, CleanupStatus.COMPLETED)
        self.assertEqual(cleanup.released_keys, ["a"])
        with self.assertRaises(SchedulerLeaseError):
            fixture.scheduler.physical_session(token.token_id, lease.lease_id)
        fixture.release(lease)

        replacement, _ = fixture.acquire([fixture.claim(desktop, mutation=True)])
        replacement_token = fixture.scheduler.acquire_physical_token(
            PhysicalInputAcquire(
                contract_version=1,
                lease_id=replacement.lease_id,
                desktop_resource_key=desktop,
                owner_id="owner_test_2",
                absolute_deadline_monotonic_ns=(
                    fixture.clock.monotonic_ns() + 1_000_000_000
                ),
            ),
            fixture.cancellation(),
        )
        self.assertNotEqual(token.token_id, replacement_token.token_id)
        fixture.release(replacement)
        self.assertEqual(fixture.scheduler.snapshot().physical_token_count, 0)

    def test_lease_release_joins_in_flight_token_cleanup_without_double_release(self):
        fixture = SchedulerFixture()
        desktop = desktop_resource_key("synthetic-desktop")
        lease, _ = fixture.acquire([fixture.claim(desktop, mutation=True)])
        token = fixture.scheduler.acquire_physical_token(
            physical_request(
                fixture,
                lease.lease_id,
                desktop,
                "owner_release_race",
            ),
            fixture.cancellation(),
        )
        release_started = threading.Event()
        allow_release = threading.Event()
        calls = []
        cleanup = CleanupResult(
            status=CleanupStatus.NOT_NEEDED,
            released_buttons=[],
            released_keys=[],
            attempted=False,
        )

        def blocking_release(binding, *, cleanup_deadline_ns):
            del cleanup_deadline_ns
            calls.append(binding.session.token.token_id)
            release_started.set()
            allow_release.wait(timeout=2)
            return cleanup

        fixture.scheduler._release_physical_binding = blocking_release
        release = PhysicalInputRelease(token_id=token.token_id, cleanup=cleanup)

        with concurrent.futures.ThreadPoolExecutor(max_workers=2) as executor:
            token_future = executor.submit(
                fixture.scheduler.release_physical_token,
                release,
            )
            self.assertTrue(release_started.wait(timeout=1))
            lease_future = executor.submit(fixture.release, lease)
            try:
                with self.assertRaises(concurrent.futures.TimeoutError):
                    lease_future.result(timeout=0.1)
            finally:
                allow_release.set()
            self.assertEqual(token_future.result(timeout=1), cleanup)
            lease_future.result(timeout=1)

        self.assertEqual(calls, [token.token_id])
        snapshot = fixture.scheduler.snapshot()
        self.assertEqual(snapshot.active_lease_count, 0)
        self.assertEqual(snapshot.physical_token_count, 0)

    def test_lease_release_frees_scheduler_state_after_input_cleanup_fault(self):
        fixture = SchedulerFixture()
        desktop = desktop_resource_key("synthetic-desktop")
        lease, _ = fixture.acquire([fixture.claim(desktop, mutation=True)])
        token = fixture.scheduler.acquire_physical_token(
            PhysicalInputAcquire(
                contract_version=1,
                lease_id=lease.lease_id,
                desktop_resource_key=desktop,
                owner_id="owner_fault",
                absolute_deadline_monotonic_ns=(
                    fixture.clock.monotonic_ns() + 1_000_000_000
                ),
            ),
            fixture.cancellation(),
        )
        session = fixture.scheduler.physical_session(
            token.token_id,
            lease.lease_id,
        )
        session.record_key_down(
            "shift",
            backend="synthetic",
            release=lambda: False,
        )
        fixture.release(lease)
        snapshot = fixture.scheduler.snapshot()
        self.assertEqual(snapshot.active_lease_count, 0)
        self.assertEqual(snapshot.physical_token_count, 0)
        self.assertTrue(fixture.input.status()["cleanup_unknown"])

    def test_physical_acquire_deadline_is_a_typed_scheduler_rejection(self):
        fixture = SchedulerFixture()
        desktop = desktop_resource_key("synthetic-desktop")
        lease, _ = fixture.acquire([fixture.claim(desktop, mutation=True)])
        token = fixture.scheduler.acquire_physical_token(
            PhysicalInputAcquire(
                contract_version=1,
                lease_id=lease.lease_id,
                desktop_resource_key=desktop,
                owner_id="owner_held",
                absolute_deadline_monotonic_ns=(
                    fixture.clock.monotonic_ns() + 1_000_000_000
                ),
            ),
            fixture.cancellation(),
        )
        with self.assertRaises(SchedulerRejected) as raised:
            fixture.scheduler.acquire_physical_token(
                PhysicalInputAcquire(
                    contract_version=1,
                    lease_id=lease.lease_id,
                    desktop_resource_key=desktop,
                    owner_id="owner_waiter",
                    absolute_deadline_monotonic_ns=fixture.clock.monotonic_ns(),
                ),
                fixture.cancellation(),
            )
        self.assertEqual(raised.exception.error.code, ErrorCode.DEADLINE_EXCEEDED)
        fixture.scheduler.release_physical_token(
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
        fixture.release(lease)

    def test_shutdown_drains_a_pending_physical_acquisition(self):
        fixture = SchedulerFixture()
        desktop = desktop_resource_key("synthetic-desktop")
        lease, _ = fixture.acquire([fixture.claim(desktop, mutation=True)])
        external = fixture.input.acquire(
            physical_request(
                fixture,
                "lease_external_shutdown",
                desktop,
                "external_shutdown",
            ),
            cancellation=CancellationState(),
        )
        cancellation = fixture.cancellation()
        request = PhysicalInputAcquire(
            contract_version=1,
            lease_id=lease.lease_id,
            desktop_resource_key=desktop,
            owner_id="owner_waiter",
            absolute_deadline_monotonic_ns=(
                fixture.clock.monotonic_ns() + 1_000_000_000
            ),
        )
        with concurrent.futures.ThreadPoolExecutor(max_workers=1) as executor:
            future = executor.submit(
                fixture.scheduler.acquire_physical_token,
                request,
                cancellation,
            )
            wait_for(lambda: fixture.scheduler.snapshot().physical_pending_count == 1)
            snapshot = fixture.scheduler.shutdown(
                fixture.clock.monotonic_ns() + 1_000_000_000
            )
            with self.assertRaises(SchedulerCancelled) as raised:
                future.result(timeout=2)
        external.release()
        self.assertEqual(raised.exception.reason, "shutdown")
        self.assertEqual(snapshot.physical_pending_count, 0)
        self.assertEqual(snapshot.physical_token_count, 0)
        self.assertEqual(snapshot.active_lease_count, 0)

    def test_shutdown_cancels_waiters_releases_leases_and_closes_admission(self):
        fixture = SchedulerFixture()
        key = window_resource_key("synthetic", "window-1", 1)
        held, _ = fixture.acquire([fixture.claim(key)])
        cancellation = fixture.cancellation()
        request = fixture.request([fixture.claim(key)], cancellation)
        with concurrent.futures.ThreadPoolExecutor(max_workers=1) as executor:
            future = executor.submit(
                fixture.scheduler.acquire,
                request,
                cancellation,
            )
            wait_for(lambda: fixture.scheduler.snapshot().pending_count == 1)
            snapshot = fixture.scheduler.shutdown(
                fixture.clock.monotonic_ns() + 1_000_000_000
            )
            with self.assertRaises(SchedulerCancelled):
                future.result(timeout=2)
        self.assertTrue(snapshot.closed)
        self.assertEqual(snapshot.pending_count, 0)
        self.assertEqual(snapshot.active_lease_count, 0)
        self.assertEqual(snapshot.physical_pending_count, 0)
        with self.assertRaises(SchedulerClosed):
            fixture.acquire([fixture.claim(key)])
        with self.assertRaises(SchedulerLeaseError):
            fixture.release(held)


if __name__ == "__main__":
    unittest.main()
