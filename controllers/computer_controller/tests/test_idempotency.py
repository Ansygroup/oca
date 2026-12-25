import hashlib
import threading
import unittest

from computer_controller.contracts.actions import ActionTransactionRequest
from computer_controller.contracts.base import wire_value
from computer_controller.contracts.errors import ErrorCode
from computer_controller.contracts.execution import (
    CoordinatorCompleted,
    CoordinatorRejected,
)
from computer_controller.contracts.idempotency import (
    Conflict,
    IdempotencyCompleteUpdate,
    IdempotencyExpireRequest,
    IdempotencyJoinRequest,
    IdempotencyReserveRequest,
    IdempotencyRunningUpdate,
    IdempotencyStatus,
    JoinExisting,
    NewReservation,
    ReplayCompleted,
    StoredJsonResponse,
    MAX_STORED_JSON_RESPONSE_BYTES,
)
from computer_controller.contracts.outcomes import CleanupStatus, DispatchStatus
from computer_controller.contracts.protocols import IdempotencyStore
from computer_controller.contracts.scalars import Lane
from computer_controller.contracts.testing import ManualCancellation, ManualClock
from computer_controller.core.idempotency import (
    BoundedIdempotencyStore,
    IdempotencyCapacityError,
    IdempotencyJoinCancelled,
    IdempotencyJoinTimeout,
    IdempotencyReservationError,
    IdempotencyResultTooLarge,
    IdempotencyWrongService,
)
from computer_controller.services.idempotency import (
    IdempotentMutationService,
    idempotency_owner_lost_response,
)
from computer_controller.tests.test_coordinator import (
    CoordinatorFixture,
    visual_click,
)


SERVICE_ID = "svc_idempotency_test"
PRINCIPAL = "a" * 16


def stored(body='{"ok":true}'):
    encoded = body.encode("utf-8")
    return StoredJsonResponse(
        http_status=200,
        content_type="application/json",
        body_utf8=body,
        encoded_bytes=len(encoded),
        sha256=hashlib.sha256(encoded).hexdigest(),
    )


def reserve_request(clock, *, key="key-one", reservation="reservation-one", **updates):
    values = {
        "principal_hash": PRINCIPAL,
        "route": "/actions",
        "idempotency_key": key,
        "canonical_request_hash": "1" * 64,
        "service_instance_id": SERVICE_ID,
        "reservation_id": reservation,
        "created_at": clock.wall_timestamp(),
        "expires_at": "2026-01-01T00:10:00.000Z",
    }
    values.update(updates)
    return IdempotencyReserveRequest(**values)


def store(clock=None, *, records_max=8, result_bytes_max=1_000_000, ttl_ms=600_000):
    return BoundedIdempotencyStore(
        service_instance_id=SERVICE_ID,
        clock=clock or ManualClock(),
        records_max=records_max,
        result_bytes_max=result_bytes_max,
        ttl_ms=ttl_ms,
        unfinished_response=stored("0"),
    )


class CountingCoordinator:
    def __init__(self, delegate, *, block=False, failure=None, failure_after=None):
        self.delegate = delegate
        self.block = block
        self.failure = failure
        self.failure_after = failure_after
        self.calls = 0
        self.started = threading.Event()
        self.release = threading.Event()
        self.lock = threading.Lock()

    def execute(self, plan, cancellation):
        with self.lock:
            self.calls += 1
        self.started.set()
        if self.block and not self.release.wait(2):
            raise TimeoutError("test did not release coordinator")
        if self.failure is not None:
            raise self.failure
        result = self.delegate.execute(plan, cancellation)
        if self.failure_after is not None:
            raise self.failure_after
        return result


def mutation_fixture(
    *,
    block=False,
    failure=None,
    failure_after=None,
    records_max=32,
    result_bytes_max=MAX_STORED_JSON_RESPONSE_BYTES,
    visual_successor=False,
    ttl_ms=600_000,
):
    fixture = CoordinatorFixture(Lane.VISUAL, visual_successor=visual_successor)
    coordinator = CountingCoordinator(
        fixture.coordinator,
        block=block,
        failure=failure,
        failure_after=failure_after,
    )
    idem_store = BoundedIdempotencyStore(
        service_instance_id=fixture.reconciler_fixture.identities.service_instance_id,
        clock=fixture.clock,
        records_max=records_max,
        result_bytes_max=result_bytes_max,
        ttl_ms=ttl_ms,
        unfinished_response=idempotency_owner_lost_response(),
    )
    service = IdempotentMutationService(
        reconciler=fixture.reconciler_fixture.reconciler,
        coordinator=coordinator,
        store=idem_store,
        clock=fixture.clock,
        reservation_id_factory=lambda: "reservation-mutation-test",
    )
    request = ActionTransactionRequest(
        state_id=fixture.plan.base_state.header.state_id,
        idempotency_key="mutation-key",
        actions=[visual_click()],
    )
    return fixture, coordinator, idem_store, service, request


class BoundedIdempotencyStoreTests(unittest.TestCase):
    def test_store_satisfies_the_frozen_protocol(self):
        self.assertIsInstance(store(), IdempotencyStore)

    def test_owner_lifecycle_replays_the_exact_stored_response(self):
        clock = ManualClock()
        idem_store = store(clock)
        created = idem_store.reserve(reserve_request(clock))
        self.assertIsInstance(created, NewReservation)
        running = idem_store.mark_running(
            IdempotencyRunningUpdate(
                reservation_id=created.record.reservation_id,
                transaction_id="txn_idempotency_test",
            )
        )
        self.assertEqual(running.status.value, "running")
        response = stored()
        completed = idem_store.complete(
            IdempotencyCompleteUpdate(
                reservation_id=created.record.reservation_id,
                response=response,
            )
        )

        replay = idem_store.reserve(
            reserve_request(clock, reservation="unused-reservation")
        )

        self.assertIsInstance(replay, ReplayCompleted)
        self.assertEqual(replay.response, response)
        self.assertEqual(replay.response.body_utf8, response.body_utf8)
        self.assertEqual(completed.completed_response.sha256, response.sha256)
        self.assertEqual(idem_store.diagnostics().completed, 1)

    def test_conflicting_binding_is_rejected_without_replacing_owner(self):
        clock = ManualClock()
        idem_store = store(clock)
        original = idem_store.reserve(reserve_request(clock))
        self.assertIsInstance(original, NewReservation)

        for field, value in (
            ("principal_hash", "b" * 16),
            ("route", "/mouse/click"),
            ("canonical_request_hash", "2" * 64),
        ):
            with self.subTest(field=field):
                conflict = idem_store.reserve(
                    reserve_request(
                        clock,
                        reservation=f"conflict-{field}",
                        **{field: value},
                    )
                )
                self.assertIsInstance(conflict, Conflict)
                self.assertEqual(
                    conflict.error.code,
                    ErrorCode.IDEMPOTENCY_CONFLICT,
                )
        joined = idem_store.reserve(
            reserve_request(clock, reservation="join-reservation")
        )
        self.assertIsInstance(joined, JoinExisting)
        self.assertEqual(joined.reservation_id, original.record.reservation_id)

    def test_expired_completed_records_are_removed_before_capacity_check(self):
        clock = ManualClock()
        idem_store = store(clock, records_max=1, ttl_ms=1_000)
        first = idem_store.reserve(
            reserve_request(
                clock,
                expires_at="2026-01-01T00:00:01.000Z",
            )
        )
        idem_store.complete(
            IdempotencyCompleteUpdate(
                reservation_id=first.record.reservation_id,
                response=stored(),
            )
        )
        clock.advance_ms(1_001)

        second = idem_store.reserve(
            reserve_request(
                clock,
                key="key-two",
                reservation="reservation-two",
                expires_at="2026-01-01T00:00:02.001Z",
            )
        )

        self.assertIsInstance(second, NewReservation)
        self.assertEqual(idem_store.diagnostics().records, 1)

    def test_expired_active_owner_is_fenced_then_tombstone_expires(self):
        clock = ManualClock()
        idem_store = store(clock, ttl_ms=1_000)
        owner = idem_store.reserve(
            reserve_request(clock, expires_at="2026-01-01T00:00:01.000Z")
        )
        idem_store.mark_running(
            IdempotencyRunningUpdate(
                reservation_id=owner.record.reservation_id,
                transaction_id="txn_expired_owner",
            )
        )
        clock.advance_ms(1_001)

        replay = idem_store.reserve(
            reserve_request(
                clock,
                reservation="reservation-expired-duplicate",
                created_at="2026-01-01T00:00:01.001Z",
                expires_at="2026-01-01T00:00:02.001Z",
            )
        )

        self.assertIsInstance(replay, ReplayCompleted)
        self.assertEqual(replay.response, idem_store.unfinished_response)
        self.assertEqual(idem_store.diagnostics().completed, 1)
        with self.assertRaises(IdempotencyReservationError):
            idem_store.complete(
                IdempotencyCompleteUpdate(
                    reservation_id=owner.record.reservation_id,
                    response=stored('{"late":"owner"}'),
                )
            )

        clock.advance_ms(1_001)
        self.assertIsNone(idem_store.replay(owner.record.reservation_id))
        self.assertEqual(idem_store.diagnostics().records, 0)

    def test_join_observes_expired_active_owner_as_terminal(self):
        clock = ManualClock()
        idem_store = store(clock, ttl_ms=1_000)
        owner = idem_store.reserve(
            reserve_request(clock, expires_at="2026-01-01T00:00:01.000Z")
        )
        clock.advance_ms(1_001)

        joined = idem_store.join(
            IdempotencyJoinRequest(
                reservation_id=owner.record.reservation_id,
                absolute_deadline_monotonic_ns=clock.monotonic_ns() + 1_000_000,
                cancellation_id="cancel_expired_owner_join",
            )
        )

        self.assertEqual(joined.status.value, "completed")
        self.assertEqual(joined.completed_response, idem_store.unfinished_response)

    def test_capacity_never_evicts_an_unfinished_owner(self):
        clock = ManualClock()
        idem_store = store(clock, records_max=1)
        idem_store.reserve(reserve_request(clock))

        with self.assertRaises(IdempotencyCapacityError):
            idem_store.reserve(
                reserve_request(
                    clock,
                    key="key-two",
                    reservation="reservation-two",
                )
            )
        self.assertEqual(idem_store.diagnostics().reserved, 1)

    def test_response_byte_limit_is_enforced_before_completion(self):
        clock = ManualClock()
        idem_store = store(clock, result_bytes_max=4)
        reservation = idem_store.reserve(reserve_request(clock))

        with self.assertRaises(IdempotencyResultTooLarge):
            idem_store.complete(
                IdempotencyCompleteUpdate(
                    reservation_id=reservation.record.reservation_id,
                    response=stored('{"too":"large"}'),
                )
            )
        self.assertEqual(idem_store.diagnostics().reserved, 1)

    def test_wrong_service_is_rejected_and_shutdown_finalizes_joiners(self):
        clock = ManualClock()
        idem_store = store(clock)
        with self.assertRaises(IdempotencyWrongService):
            idem_store.reserve(
                reserve_request(clock, service_instance_id="svc_other_test")
            )
        reservation = idem_store.reserve(reserve_request(clock))
        idem_store.mark_running(
            IdempotencyRunningUpdate(
                reservation_id=reservation.record.reservation_id,
                transaction_id="txn_idempotency_test",
            )
        )
        fallback = stored('{"owner":"lost"}')

        self.assertEqual(idem_store.shutdown(fallback), 1)
        joined = idem_store.join(
            IdempotencyJoinRequest(
                reservation_id=reservation.record.reservation_id,
                absolute_deadline_monotonic_ns=clock.monotonic_ns() + 1,
                cancellation_id="cancel_join_test",
            )
        )
        self.assertEqual(joined.completed_response, fallback)
        self.assertTrue(idem_store.diagnostics().closed)

    def test_shutdown_refreshes_expired_owner_tombstone_for_joiner(self):
        clock = ManualClock()
        idem_store = store(clock, ttl_ms=1_000)
        reservation = idem_store.reserve(
            reserve_request(clock, expires_at="2026-01-01T00:00:01.000Z")
        )
        clock.advance_ms(1_001)
        fallback = stored('{"owner":"lost-at-shutdown"}')

        self.assertEqual(idem_store.shutdown(fallback), 1)
        joined = idem_store.join(
            IdempotencyJoinRequest(
                reservation_id=reservation.record.reservation_id,
                absolute_deadline_monotonic_ns=clock.monotonic_ns() + 1,
                cancellation_id="cancel_expired_shutdown_join",
            )
        )

        self.assertEqual(joined.status, IdempotencyStatus.COMPLETED)
        self.assertEqual(joined.completed_response, fallback)

    def test_cancelled_duplicate_stops_waiting_without_changing_owner(self):
        clock = ManualClock()
        idem_store = store(clock)
        reservation = idem_store.reserve(reserve_request(clock))
        cancellation = ManualCancellation("cancel_join_test", clock=clock)
        cancellation.cancel()

        with self.assertRaises(IdempotencyJoinCancelled):
            idem_store.join(
                IdempotencyJoinRequest(
                    reservation_id=reservation.record.reservation_id,
                    absolute_deadline_monotonic_ns=clock.monotonic_ns() + 1_000,
                    cancellation_id=cancellation.cancellation_id,
                ),
                cancellation,
            )
        self.assertEqual(idem_store.diagnostics().reserved, 1)

    def test_duplicate_deadline_does_not_change_or_remove_owner(self):
        clock = ManualClock()
        idem_store = store(clock)
        reservation = idem_store.reserve(reserve_request(clock))

        with self.assertRaises(IdempotencyJoinTimeout):
            idem_store.join(
                IdempotencyJoinRequest(
                    reservation_id=reservation.record.reservation_id,
                    absolute_deadline_monotonic_ns=clock.monotonic_ns(),
                    cancellation_id="cancel_join_timeout",
                )
            )
        self.assertEqual(idem_store.diagnostics().reserved, 1)


class IdempotentMutationServiceTests(unittest.TestCase):
    def test_concurrent_duplicates_have_one_execution_owner(self):
        fixture, coordinator, idem_store, service, request = mutation_fixture(
            block=True
        )
        barrier = threading.Barrier(16)
        results = []
        failures = []
        lock = threading.Lock()

        def run(index):
            try:
                barrier.wait()
                result = service.submit(
                    request,
                    auth=fixture.plan.context.auth,
                    request_id=f"req_idempotency_{index:02d}",
                    trace_id=f"trace_idempotency_{index:02d}",
                    cancellation=ManualCancellation(
                        f"cancel_idempotency_{index:02d}",
                        clock=fixture.clock,
                    ),
                )
                with lock:
                    results.append(result)
            except BaseException as exc:
                with lock:
                    failures.append(exc)

        threads = [threading.Thread(target=run, args=(index,)) for index in range(16)]
        for thread in threads:
            thread.start()
        self.assertTrue(coordinator.started.wait(1))
        self.assertTrue(all(thread.is_alive() for thread in threads))
        coordinator.release.set()
        for thread in threads:
            thread.join(2)

        self.assertEqual(failures, [])
        self.assertTrue(all(not thread.is_alive() for thread in threads))
        self.assertEqual(coordinator.calls, 1)
        self.assertEqual(len(results), 16)
        self.assertEqual(
            sum(result.data.replayed_result is False for result in results),
            1,
        )
        self.assertEqual(
            sum(result.data.replayed_result is True for result in results),
            15,
        )
        transaction_ids = {result.data.transaction_id for result in results}
        self.assertEqual(len(transaction_ids), 1)
        self.assertEqual(
            [call.method for call in fixture.adapter.calls].count("dispatch_pointer"),
            1,
        )
        self.assertEqual(idem_store.diagnostics().completed, 1)

        owner = next(result for result in results if not result.data.replayed_result)
        replay = next(result for result in results if result.data.replayed_result)
        self.assertEqual(
            wire_value(replay.model_copy(
                update={"data": replay.data.model_copy(update={"replayed_result": False})}
            )),
            wire_value(owner),
        )

    def test_reduced_result_ceiling_refuses_before_reconciliation_or_dispatch(self):
        fixture, coordinator, idem_store, service, request = mutation_fixture(
            result_bytes_max=1
        )

        result = service.submit(
            request,
            auth=fixture.plan.context.auth,
            request_id="req_idempotency_small_result_ceiling",
            trace_id="trace_idempotency_small_result_ceiling",
            cancellation=fixture.cancellation,
        )

        self.assertIsInstance(result, CoordinatorRejected)
        self.assertEqual(result.error.code, ErrorCode.INTERNAL_ERROR)
        self.assertEqual(
            result.error.details.category,
            "idempotency_result_limit_too_small",
        )
        self.assertEqual(coordinator.calls, 0)
        self.assertEqual(fixture.adapter.calls, [])
        self.assertEqual(idem_store.diagnostics().records, 0)

    def test_expired_running_owner_cannot_overwrite_uncertainty_tombstone(self):
        fixture, coordinator, idem_store, service, request = mutation_fixture(
            block=True,
            ttl_ms=1_000,
        )
        owner_results = []

        owner_thread = threading.Thread(
            target=lambda: owner_results.append(
                service.submit(
                    request,
                    auth=fixture.plan.context.auth,
                    request_id="req_idempotency_expiring_owner",
                    trace_id="trace_idempotency_expiring_owner",
                    cancellation=fixture.cancellation,
                )
            )
        )
        owner_thread.start()
        self.assertTrue(coordinator.started.wait(1))
        fixture.clock.advance_ms(1_001)

        duplicate = service.submit(
            request,
            auth=fixture.plan.context.auth,
            request_id="req_idempotency_expired_owner_duplicate",
            trace_id="trace_idempotency_expired_owner_duplicate",
            cancellation=fixture.cancellation,
        )
        coordinator.release.set()
        owner_thread.join(2)

        self.assertFalse(owner_thread.is_alive())
        self.assertEqual(duplicate.cleanup.status, CleanupStatus.UNKNOWN)
        self.assertEqual(owner_results[0].cleanup.status, CleanupStatus.UNKNOWN)
        self.assertEqual(coordinator.calls, 1)
        self.assertEqual(idem_store.diagnostics().completed, 1)

    def test_changed_request_route_or_principal_conflicts_before_dispatch(self):
        fixture, coordinator, _, service, request = mutation_fixture()
        first = service.submit(
            request,
            auth=fixture.plan.context.auth,
            request_id="req_idempotency_owner",
            trace_id="trace_idempotency_owner",
            cancellation=fixture.cancellation,
        )
        self.assertIsInstance(first, CoordinatorCompleted)
        changed_request = request.model_copy(update={"deadline_ms": 1_000})
        changed_auth = fixture.plan.context.auth.model_copy(
            update={"principal_hash": "b" * 16}
        )

        attempts = (
            (changed_request, fixture.plan.context.auth, "/actions"),
            (
                request.model_copy(update={"state_id": "state_changed_test"}),
                fixture.plan.context.auth,
                "/actions",
            ),
            (
                request.model_copy(
                    update={
                        "actions": [
                            visual_click().model_copy(update={"count": 2})
                        ]
                    }
                ),
                fixture.plan.context.auth,
                "/actions",
            ),
            (request, fixture.plan.context.auth, "/mouse/click"),
            (request, changed_auth, "/actions"),
        )
        for index, (submitted, auth, route) in enumerate(attempts):
            with self.subTest(index=index):
                conflict = service.submit(
                    submitted,
                    auth=auth,
                    request_id=f"req_idempotency_conflict_{index}",
                    trace_id=f"trace_idempotency_conflict_{index}",
                    cancellation=ManualCancellation(
                        f"cancel_idempotency_conflict_{index}",
                        clock=fixture.clock,
                    ),
                    route=route,
                )
                self.assertIsInstance(conflict, CoordinatorRejected)
                self.assertEqual(conflict.error.code, ErrorCode.IDEMPOTENCY_CONFLICT)
        self.assertEqual(coordinator.calls, 1)

    def test_same_actions_in_different_order_conflict_before_dispatch(self):
        fixture, coordinator, _, service, request = mutation_fixture()
        first_action = visual_click()
        second_action = visual_click().model_copy(update={"count": 2})
        owner_request = request.model_copy(
            update={"actions": [first_action, second_action]}
        )
        reordered_request = request.model_copy(
            update={"actions": [second_action, first_action]}
        )

        owner = service.submit(
            owner_request,
            auth=fixture.plan.context.auth,
            request_id="req_idempotency_order_owner",
            trace_id="trace_idempotency_order_owner",
            cancellation=fixture.cancellation,
        )
        conflict = service.submit(
            reordered_request,
            auth=fixture.plan.context.auth,
            request_id="req_idempotency_order_conflict",
            trace_id="trace_idempotency_order_conflict",
            cancellation=fixture.cancellation,
        )

        self.assertIsInstance(owner, CoordinatorCompleted)
        self.assertIsInstance(conflict, CoordinatorRejected)
        self.assertEqual(conflict.error.code, ErrorCode.IDEMPOTENCY_CONFLICT)
        self.assertEqual(coordinator.calls, 1)

    def test_unknown_result_is_replayed_without_native_retry(self):
        fixture, coordinator, _, service, request = mutation_fixture()
        fixture.adapter.responses["dispatch_pointer"] = RuntimeError(
            "synthetic transport loss"
        )

        with self.assertLogs(
            "computer_controller.services.coordinator",
            level="ERROR",
        ):
            first = service.submit(
                request,
                auth=fixture.plan.context.auth,
                request_id="req_idempotency_unknown_owner",
                trace_id="trace_idempotency_unknown_owner",
                cancellation=fixture.cancellation,
            )
        replay = service.submit(
            request,
            auth=fixture.plan.context.auth,
            request_id="req_idempotency_unknown_replay",
            trace_id="trace_idempotency_unknown_replay",
            cancellation=ManualCancellation(
                "cancel_idempotency_unknown_replay",
                clock=fixture.clock,
            ),
        )

        self.assertEqual(
            first.data.results[0].execution.status,
            DispatchStatus.UNKNOWN,
        )
        self.assertEqual(
            replay.data.results[0].execution.status,
            DispatchStatus.UNKNOWN,
        )
        self.assertTrue(replay.data.replayed_result)
        self.assertEqual(coordinator.calls, 1)
        self.assertEqual(
            [call.method for call in fixture.adapter.calls].count("dispatch_pointer"),
            1,
        )

    def test_owner_exception_is_finalized_and_replayed_without_retry(self):
        fixture, coordinator, idem_store, service, request = mutation_fixture(
            failure=RuntimeError("owner disappeared")
        )

        first = service.submit(
            request,
            auth=fixture.plan.context.auth,
            request_id="req_idempotency_crash_owner",
            trace_id="trace_idempotency_crash_owner",
            cancellation=fixture.cancellation,
        )
        replay = service.submit(
            request,
            auth=fixture.plan.context.auth,
            request_id="req_idempotency_crash_replay",
            trace_id="trace_idempotency_crash_replay",
            cancellation=ManualCancellation(
                "cancel_idempotency_crash_replay",
                clock=fixture.clock,
            ),
        )

        self.assertIsInstance(first, CoordinatorRejected)
        self.assertEqual(first.error.code, ErrorCode.INTERNAL_ERROR)
        self.assertEqual(first.cleanup.status, CleanupStatus.UNKNOWN)
        self.assertFalse(first.cleanup.attempted)
        self.assertEqual(first.cleanup.error_category, "idempotency_owner_lost")
        self.assertIsInstance(replay, CoordinatorRejected)
        self.assertEqual(replay.error.code, ErrorCode.INTERNAL_ERROR)
        self.assertEqual(replay.cleanup.status, CleanupStatus.UNKNOWN)
        self.assertEqual(replay.warnings[0].code, "replayed_result")
        self.assertEqual(coordinator.calls, 1)
        self.assertEqual(idem_store.diagnostics().completed, 1)

    def test_failure_after_native_execution_publishes_uncertain_terminal_result(self):
        fixture, coordinator, _, service, request = mutation_fixture(
            failure_after=RuntimeError("publication boundary failed")
        )

        first = service.submit(
            request,
            auth=fixture.plan.context.auth,
            request_id="req_idempotency_after_native_owner",
            trace_id="trace_idempotency_after_native_owner",
            cancellation=fixture.cancellation,
        )
        replay = service.submit(
            request,
            auth=fixture.plan.context.auth,
            request_id="req_idempotency_after_native_replay",
            trace_id="trace_idempotency_after_native_replay",
            cancellation=fixture.cancellation,
        )

        self.assertEqual(first.cleanup.status, CleanupStatus.UNKNOWN)
        self.assertEqual(replay.cleanup.status, CleanupStatus.UNKNOWN)
        self.assertEqual(coordinator.calls, 1)
        self.assertEqual(
            [call.method for call in fixture.adapter.calls].count("dispatch_pointer"),
            1,
        )

    def test_reconciliation_crash_is_replayed_as_pre_dispatch_failure(self):
        fixture, coordinator, idem_store, _, request = mutation_fixture()

        class FailingReconciler:
            def reconcile(self, context, submitted):
                raise RuntimeError("reconciliation failed")

        service = IdempotentMutationService(
            reconciler=FailingReconciler(),
            coordinator=coordinator,
            store=idem_store,
            clock=fixture.clock,
            reservation_id_factory=lambda: "reservation-reconcile-failure",
        )

        first = service.submit(
            request,
            auth=fixture.plan.context.auth,
            request_id="req_idempotency_reconcile_failure",
            trace_id="trace_idempotency_reconcile_failure",
            cancellation=fixture.cancellation,
        )
        replay = service.submit(
            request,
            auth=fixture.plan.context.auth,
            request_id="req_idempotency_reconcile_failure_replay",
            trace_id="trace_idempotency_reconcile_failure_replay",
            cancellation=fixture.cancellation,
        )

        self.assertEqual(first.cleanup.status, CleanupStatus.NOT_NEEDED)
        self.assertEqual(
            first.error.details.category,
            "idempotency_owner_failed_before_dispatch",
        )
        self.assertEqual(replay.cleanup.status, CleanupStatus.NOT_NEEDED)
        self.assertEqual(replay.warnings[0].code, "replayed_result")
        self.assertEqual(coordinator.calls, 0)
        self.assertEqual(fixture.adapter.calls, [])

    def test_successor_result_is_retained_without_field_drift(self):
        fixture, coordinator, _, service, request = mutation_fixture(
            visual_successor=True
        )

        owner = service.submit(
            request,
            auth=fixture.plan.context.auth,
            request_id="req_idempotency_successor_owner",
            trace_id="trace_idempotency_successor_owner",
            cancellation=fixture.cancellation,
        )
        replay = service.submit(
            request,
            auth=fixture.plan.context.auth,
            request_id="req_idempotency_successor_replay",
            trace_id="trace_idempotency_successor_replay",
            cancellation=fixture.cancellation,
        )

        self.assertIsInstance(owner, CoordinatorCompleted)
        self.assertEqual(replay.data.final_successor, owner.data.final_successor)
        self.assertEqual(
            replay.data.results[0].successor,
            owner.data.results[0].successor,
        )
        self.assertEqual(coordinator.calls, 1)

    def test_owner_base_exception_is_published_before_it_propagates(self):
        fixture, coordinator, idem_store, service, request = mutation_fixture(
            failure=SystemExit("owner thread stopped")
        )

        with self.assertRaises(SystemExit):
            service.submit(
                request,
                auth=fixture.plan.context.auth,
                request_id="req_idempotency_base_exception_owner",
                trace_id="trace_idempotency_base_exception_owner",
                cancellation=fixture.cancellation,
            )
        replay = service.submit(
            request,
            auth=fixture.plan.context.auth,
            request_id="req_idempotency_base_exception_replay",
            trace_id="trace_idempotency_base_exception_replay",
            cancellation=ManualCancellation(
                "cancel_idempotency_base_exception_replay",
                clock=fixture.clock,
            ),
        )

        self.assertIsInstance(replay, CoordinatorRejected)
        self.assertEqual(replay.error.code, ErrorCode.INTERNAL_ERROR)
        self.assertEqual(replay.warnings[0].code, "replayed_result")
        self.assertEqual(coordinator.calls, 1)
        self.assertEqual(idem_store.diagnostics().completed, 1)

    def test_request_without_key_bypasses_idempotency_store(self):
        fixture, coordinator, idem_store, service, request = mutation_fixture()
        request = ActionTransactionRequest.model_validate(
            {
                "state_id": request.state_id,
                "actions": [visual_click().model_dump(by_alias=True)],
            }
        )

        result = service.submit(
            request,
            auth=fixture.plan.context.auth,
            request_id="req_without_idempotency",
            trace_id="trace_without_idempotency",
            cancellation=fixture.cancellation,
        )

        self.assertIsInstance(result, CoordinatorCompleted)
        self.assertEqual(coordinator.calls, 1)
        self.assertEqual(idem_store.diagnostics().records, 0)


if __name__ == "__main__":
    unittest.main()
