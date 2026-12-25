import unittest
from pathlib import Path

from computer_controller.contracts.base import UnsetType
from computer_controller.contracts.adapters import (
    AdapterFocusPreflightFacts,
    AdapterVisualPreflightResult,
)
from computer_controller.contracts.errors import ErrorCode, build_error
from computer_controller.contracts.execution import (
    CoordinatorCompleted,
    CoordinatorRejected,
)
from computer_controller.contracts.outcomes import (
    CleanupResult,
    CleanupStatus,
    DispatchStatus,
    ResourceEpochTransition,
)
from computer_controller.contracts.scalars import Lane, LeaseMode
from computer_controller.contracts.scheduler import (
    EpochAdvanceResult,
    PhysicalInputToken,
)
from computer_controller.core.scheduler import SchedulerRejected
from computer_controller.core.states import StateStoreCapacityError
from computer_controller.services.coordinator import CoordinatorStage
from computer_controller.tests.test_coordinator import (
    CoordinatorFixture,
    successful_dispatch,
    successful_keyboard_dispatch,
    visual_click,
    visual_key_press,
)


class CoordinatorFaultTests(unittest.TestCase):
    def test_epoch_response_must_cover_every_requested_resource(self):
        fixture = CoordinatorFixture(Lane.VISUAL)
        requested_keys = {
            claim.resource_key
            for claim in fixture.plan.actions[0].resource_claims
            if claim.mutation and claim.mode == LeaseMode.WRITE
        }
        returned_key = next(iter(sorted(requested_keys)))
        fixture.scheduler.responses["advance_epoch"] = EpochAdvanceResult(
            transitions=[
                ResourceEpochTransition(
                    resource_key=returned_key,
                    mode=LeaseMode.WRITE,
                    before=0,
                    after=1,
                    mutation_dispatched=True,
                )
            ]
        )

        result = fixture.coordinator.execute(
            fixture.plan,
            fixture.cancellation,
        )

        self.assertIsInstance(result, CoordinatorCompleted)
        action = result.data.results[0]
        self.assertEqual(action.execution.status, DispatchStatus.DISPATCHED)
        self.assertEqual(
            {transition.resource_key for transition in action.resource_epochs},
            requested_keys,
        )
        self.assertTrue(
            all(
                transition.mutation_dispatched
                and transition.after == transition.before + 1
                for transition in action.resource_epochs
            )
        )

    def test_raw_semantic_exception_without_no_start_proof_is_unknown(self):
        fixture = CoordinatorFixture(Lane.SEMANTIC)

        def fail_without_native_start_evidence(**kwargs):
            del kwargs
            raise RuntimeError("synthetic unclassified semantic failure")

        fixture.semantic.dispatch_classified = (
            fail_without_native_start_evidence
        )

        result = fixture.coordinator.execute(
            fixture.plan,
            fixture.cancellation,
        )

        self.assertIsInstance(result, CoordinatorCompleted)
        action = result.data.results[0]
        self.assertEqual(action.execution.status, DispatchStatus.UNKNOWN)
        self.assertIsNone(action.execution.native_call_started)
        self.assertTrue(
            all(
                transition.mutation_dispatched
                for transition in action.resource_epochs
            )
        )
        self.assertEqual(
            [call.method for call in fixture.scheduler.calls].count(
                "advance_epoch"
            ),
            1,
        )

    def test_cleanup_stage_faults_do_not_skip_owned_resource_release(self):
        for fault_stage in (
            CoordinatorStage.INPUT_RELEASE,
            CoordinatorStage.LEASE_RELEASE,
            CoordinatorStage.RETENTION_RELEASE,
        ):
            with self.subTest(stage=fault_stage.value):
                def fail_stage(event):
                    if event.stage == fault_stage:
                        raise RuntimeError("synthetic cleanup stage fault")

                fixture = CoordinatorFixture(
                    Lane.VISUAL,
                    fault_control=fail_stage,
                )

                result = fixture.coordinator.execute(
                    fixture.plan,
                    fixture.cancellation,
                )

                self.assertIsInstance(result, CoordinatorCompleted)
                methods = [call.method for call in fixture.scheduler.calls]
                self.assertIn("release_physical_token", methods)
                self.assertIn("release", methods)
                store_methods = [
                    call.method
                    for call in fixture.reconciler_fixture.visual_store.calls
                ]
                self.assertIn("release_retention", store_methods)

    def test_retention_capacity_refusal_has_no_scheduler_or_adapter_side_effect(self):
        fixture = CoordinatorFixture(Lane.VISUAL)
        fixture.reconciler_fixture.visual_store.responses["hold_retention"] = (
            StateStoreCapacityError("synthetic retention pressure")
        )
        scheduler_calls = len(fixture.scheduler.calls)

        result = fixture.coordinator.execute(fixture.plan, fixture.cancellation)

        self.assertIsInstance(result, CoordinatorRejected)
        self.assertEqual(result.error.code, ErrorCode.RESOURCE_BUSY)
        self.assertEqual(len(fixture.scheduler.calls), scheduler_calls)
        self.assertEqual(fixture.adapter.calls, [])

    def test_scheduler_refusal_releases_the_already_acquired_state_hold(self):
        fixture = CoordinatorFixture(Lane.VISUAL)
        fixture.scheduler.responses["acquire"] = SchedulerRejected(
            build_error(
                code=ErrorCode.RESOURCE_BUSY,
                message="Synthetic scheduler refusal.",
                details={"resource_classes": ["desktop"]},
            )
        )

        result = fixture.coordinator.execute(fixture.plan, fixture.cancellation)

        self.assertIsInstance(result, CoordinatorRejected)
        self.assertEqual(result.error.code, ErrorCode.RESOURCE_BUSY)
        store_methods = [
            call.method for call in fixture.reconciler_fixture.visual_store.calls
        ]
        self.assertEqual(store_methods[-2:], ["hold_retention", "release_retention"])
        self.assertNotIn(
            "acquire_physical_token",
            [call.method for call in fixture.scheduler.calls],
        )
        self.assertEqual(fixture.adapter.calls, [])

    def test_physical_token_refusal_releases_lease_and_hold(self):
        fixture = CoordinatorFixture(Lane.VISUAL)
        fixture.scheduler.responses["acquire_physical_token"] = SchedulerRejected(
            build_error(
                code=ErrorCode.DESKTOP_UNAVAILABLE,
                message="Synthetic desktop refusal.",
                details={"backend_category": "synthetic"},
            )
        )

        result = fixture.coordinator.execute(fixture.plan, fixture.cancellation)

        self.assertIsInstance(result, CoordinatorRejected)
        self.assertEqual(result.error.code, ErrorCode.DESKTOP_UNAVAILABLE)
        methods = [call.method for call in fixture.scheduler.calls]
        self.assertEqual(methods.count("acquire"), 1)
        self.assertEqual(methods.count("acquire_physical_token"), 1)
        self.assertEqual(methods.count("release"), 1)
        self.assertNotIn("release_physical_token", methods)
        self.assertEqual(fixture.adapter.calls, [])

    def test_mismatched_physical_token_is_released_before_rejection(self):
        fixture = CoordinatorFixture(Lane.VISUAL)
        fixture.scheduler.responses["acquire_physical_token"] = (
            PhysicalInputToken(
                token_id="pit_mismatched_desktop",
                desktop_resource_key="desktop:other",
                acquired_at_monotonic_ns=fixture.clock.monotonic_ns(),
            )
        )

        result = fixture.coordinator.execute(fixture.plan, fixture.cancellation)

        self.assertIsInstance(result, CoordinatorRejected)
        self.assertEqual(result.error.code, ErrorCode.INTERNAL_ERROR)
        methods = [call.method for call in fixture.scheduler.calls]
        self.assertIn("release_physical_token", methods)
        self.assertIn("release", methods)
        self.assertEqual(fixture.adapter.calls, [])

    def test_raw_adapter_exception_is_unknown_advanced_once_and_never_replayed(self):
        fixture = CoordinatorFixture(Lane.VISUAL)
        fixture.adapter.responses["dispatch_pointer"] = RuntimeError(
            "secret action text native-window-4242 token-value"
        )

        with self.assertLogs(
            "computer_controller.services.coordinator",
            level="ERROR",
        ) as captured:
            result = fixture.coordinator.execute(
                fixture.plan,
                fixture.cancellation,
            )

        self.assertIsInstance(result, CoordinatorCompleted)
        action = result.data.results[0]
        self.assertEqual(action.execution.status, DispatchStatus.UNKNOWN)
        self.assertFalse(action.dispatched)
        self.assertIsNone(action.execution.system_pointer_moved)
        self.assertEqual(action.cleanup.status, CleanupStatus.UNKNOWN)
        self.assertTrue(all(item.mutation_dispatched for item in action.resource_epochs))
        self.assertEqual(
            [call.method for call in fixture.adapter.calls].count(
                "dispatch_pointer"
            ),
            1,
        )
        self.assertEqual(
            [call.method for call in fixture.scheduler.calls].count("advance_epoch"),
            1,
        )
        logs = "\n".join(captured.output)
        self.assertIn("request_id=req_reconciler_test", logs)
        self.assertIn(f"transaction_id={fixture.plan.transaction_id}", logs)
        self.assertIn("stage=native_dispatch", logs)
        self.assertIn("action_index=0", logs)
        self.assertIn("category=RuntimeError", logs)
        self.assertIn("redacted_traceback=", logs)
        self.assertNotIn("secret action text", logs)
        self.assertNotIn("native-window-4242", logs)
        self.assertNotIn("token-value", logs)
        self.assertNotIn(
            str(Path(__file__).resolve().parents[3]),
            logs,
        )

    def test_mismatched_returned_native_path_is_unknown_and_advances_epoch(self):
        for path_name in (
            "different-provider:synthetic-pointer:click",
            "synthetic:different-backend:click",
            "synthetic:synthetic-pointer:drag",
            "synthetic:extra:synthetic-pointer:click",
        ):
            with self.subTest(path_name=path_name):
                fixture = CoordinatorFixture(Lane.VISUAL)
                fixture.adapter.responses["dispatch_pointer"] = (
                    successful_dispatch().model_copy(
                        update={"path_name": path_name}
                    )
                )

                result = fixture.coordinator.execute(
                    fixture.plan,
                    fixture.cancellation,
                )

                self.assertIsInstance(result, CoordinatorCompleted)
                action = result.data.results[0]
                self.assertEqual(action.execution.status, DispatchStatus.UNKNOWN)
                self.assertEqual(
                    action.execution.native_error_category,
                    "native_path_mismatch",
                )
                self.assertEqual(action.error.code, ErrorCode.INTERNAL_ERROR)
                self.assertTrue(
                    all(
                        item.mutation_dispatched
                        for item in action.resource_epochs
                    )
                )
                self.assertIsInstance(result.data.final_successor, UnsetType)

    def test_scheduler_failure_logs_safe_acquisition_stage(self):
        fixture = CoordinatorFixture(Lane.VISUAL)
        fixture.scheduler.responses["acquire"] = RuntimeError(
            "secret lease owner and payload"
        )

        with self.assertLogs(
            "computer_controller.services.coordinator",
            level="ERROR",
        ) as captured:
            result = fixture.coordinator.execute(
                fixture.plan,
                fixture.cancellation,
            )

        self.assertIsInstance(result, CoordinatorRejected)
        self.assertEqual(result.error.code, ErrorCode.INTERNAL_ERROR)
        logs = "\n".join(captured.output)
        self.assertIn("stage=lease_acquire", logs)
        self.assertIn("category=RuntimeError", logs)
        self.assertNotIn("secret lease owner", logs)

    def test_epoch_response_fault_uses_authoritative_marker_recovery(self):
        fixture = CoordinatorFixture(Lane.VISUAL)
        fixture.scheduler.responses["advance_epoch"] = [
            RuntimeError("synthetic epoch response loss"),
            RuntimeError("synthetic epoch retry loss"),
        ]

        result = fixture.coordinator.execute(fixture.plan, fixture.cancellation)

        self.assertIsInstance(result, CoordinatorCompleted)
        action = result.data.results[0]
        self.assertEqual(action.execution.status, DispatchStatus.DISPATCHED)
        self.assertTrue(action.dispatched)
        self.assertTrue(all(item.after == 1 for item in action.resource_epochs))
        self.assertEqual(
            [call.method for call in fixture.scheduler.calls].count("advance_epoch"),
            2,
        )
        self.assertEqual(
            [call.method for call in fixture.scheduler.calls].count(
                "ensure_epoch_advance"
            ),
            1,
        )
        self.assertEqual(
            [call.method for call in fixture.adapter.calls].count(
                "dispatch_pointer"
            ),
            1,
        )

    def test_unrecoverable_epoch_failure_never_fabricates_a_transition(self):
        fixture = CoordinatorFixture(Lane.VISUAL)
        fixture.scheduler.responses["advance_epoch"] = [
            RuntimeError("synthetic epoch response loss"),
            RuntimeError("synthetic epoch retry loss"),
        ]
        fixture.scheduler.responses["ensure_epoch_advance"] = RuntimeError(
            "synthetic authoritative recovery loss"
        )

        result = fixture.coordinator.execute(fixture.plan, fixture.cancellation)

        self.assertIsInstance(result, CoordinatorCompleted)
        action = result.data.results[0]
        self.assertEqual(action.execution.status, DispatchStatus.DISPATCHED)
        self.assertEqual(action.resource_epochs, [])
        self.assertEqual(action.error.code, ErrorCode.INTERNAL_ERROR)
        self.assertTrue(
            all(
                item.before == item.after and not item.mutation_dispatched
                for item in result.data.resource_epochs
            )
        )
        self.assertIsInstance(result.data.final_successor, UnsetType)

    def test_cleanup_failure_is_attached_without_erasing_dispatch(self):
        fixture = CoordinatorFixture(Lane.VISUAL)
        fixture.scheduler.responses["release_physical_token"] = RuntimeError(
            "synthetic cleanup failure"
        )

        result = fixture.coordinator.execute(fixture.plan, fixture.cancellation)

        self.assertIsInstance(result, CoordinatorCompleted)
        action = result.data.results[0]
        self.assertEqual(action.execution.status, DispatchStatus.DISPATCHED)
        self.assertEqual(action.cleanup.status, CleanupStatus.FAILED)
        self.assertIn("cleanup_incomplete", [item.code for item in result.warnings])
        self.assertIn("release", [call.method for call in fixture.scheduler.calls])
        self.assertIn(
            "release_retention",
            [
                call.method
                for call in fixture.reconciler_fixture.visual_store.calls
            ],
        )

    def test_native_cleanup_status_matrix_is_joined_monotonically(self):
        expected = {
            CleanupStatus.NOT_NEEDED: CleanupStatus.COMPLETED,
            CleanupStatus.COMPLETED: CleanupStatus.COMPLETED,
            CleanupStatus.PARTIAL: CleanupStatus.PARTIAL,
            CleanupStatus.FAILED: CleanupStatus.FAILED,
            CleanupStatus.UNKNOWN: CleanupStatus.UNKNOWN,
        }
        for native_status, final_status in expected.items():
            with self.subTest(native_status=native_status.value):
                fixture = CoordinatorFixture(Lane.VISUAL)
                fixture.adapter.responses["dispatch_pointer"] = (
                    successful_dispatch().model_copy(
                        update={"cleanup_status": native_status}
                    )
                )

                result = fixture.coordinator.execute(
                    fixture.plan,
                    fixture.cancellation,
                )

                self.assertIsInstance(result, CoordinatorCompleted)
                action = result.data.results[0]
                self.assertEqual(
                    action.execution.status,
                    DispatchStatus.DISPATCHED,
                )
                self.assertEqual(action.cleanup.status, final_status)
                warning_codes = [warning.code for warning in result.warnings]
                self.assertEqual(
                    "cleanup_incomplete" in warning_codes,
                    final_status
                    not in {
                        CleanupStatus.NOT_NEEDED,
                        CleanupStatus.COMPLETED,
                    },
                )

    def test_cleanup_retries_are_bounded_and_preserve_the_first_failure(self):
        fixture = CoordinatorFixture(Lane.VISUAL)
        fixture.scheduler.responses["release_physical_token"] = [
            RuntimeError("synthetic token response loss"),
            CleanupResult(
                status=CleanupStatus.COMPLETED,
                released_buttons=[],
                released_keys=[],
                attempted=True,
                completed_at=fixture.clock.wall_timestamp(),
            ),
        ]
        fixture.scheduler.responses["release"] = [
            RuntimeError("synthetic lease response loss"),
            None,
        ]
        fixture.reconciler_fixture.visual_store.responses[
            "release_retention"
        ] = [
            RuntimeError("synthetic hold response loss"),
            None,
        ]

        result = fixture.coordinator.execute(fixture.plan, fixture.cancellation)

        self.assertIsInstance(result, CoordinatorCompleted)
        methods = [call.method for call in fixture.scheduler.calls]
        self.assertEqual(methods.count("release_physical_token"), 2)
        self.assertEqual(methods.count("release"), 2)
        store_methods = [
            call.method
            for call in fixture.reconciler_fixture.visual_store.calls
        ]
        self.assertEqual(store_methods.count("release_retention"), 2)
        self.assertEqual(
            result.data.results[0].cleanup.status,
            CleanupStatus.FAILED,
        )
        self.assertIn(
            "state_retention_release_failed",
            [warning.code for warning in result.warnings],
        )

    def test_cancellation_between_actions_preserves_prefix(self):
        fixture = CoordinatorFixture(
            Lane.VISUAL,
            actions=[visual_click(), visual_click(), visual_click()],
        )

        def dispatch_then_cancel(request):
            fixture.cancellation.cancel()
            return successful_dispatch()

        fixture.adapter.responses["dispatch_pointer"] = dispatch_then_cancel

        result = fixture.coordinator.execute(fixture.plan, fixture.cancellation)

        self.assertIsInstance(result, CoordinatorCompleted)
        self.assertEqual(
            [item.execution.status for item in result.data.results],
            [
                DispatchStatus.DISPATCHED,
                DispatchStatus.NOT_RUN,
                DispatchStatus.NOT_RUN,
            ],
        )
        self.assertEqual(result.data.stop_reason, "cancelled")

    def test_readback_failure_preserves_dispatch_and_stops_later_actions(self):
        fixture = CoordinatorFixture(
            Lane.VISUAL,
            actions=[visual_click(), visual_click()],
        )
        failed_readback = successful_dispatch().model_copy(
            update={
                "native_error_category": "cursor_readback_unavailable",
                "system_pointer_moved": None,
            }
        )
        fixture.adapter.responses["dispatch_pointer"] = [
            failed_readback,
            successful_dispatch(),
        ]

        result = fixture.coordinator.execute(fixture.plan, fixture.cancellation)

        self.assertIsInstance(result, CoordinatorCompleted)
        first, second = result.data.results
        self.assertEqual(first.execution.status, DispatchStatus.DISPATCHED)
        self.assertTrue(first.dispatched)
        self.assertIsNone(first.execution.system_pointer_moved)
        self.assertEqual(first.error.code, ErrorCode.INTERNAL_ERROR)
        self.assertTrue(
            all(item.mutation_dispatched for item in first.resource_epochs)
        )
        self.assertEqual(second.execution.status, DispatchStatus.NOT_RUN)
        self.assertEqual(
            [call.method for call in fixture.adapter.calls].count(
                "dispatch_pointer"
            ),
            1,
        )

    def test_cancellation_during_successful_preflight_prevents_native_dispatch(self):
        fixture = CoordinatorFixture(Lane.VISUAL)

        def cancel_then_pass(request):
            fixture.cancellation.cancel()
            return fixture.preflight(request)

        fixture.adapter.responses["preflight_visual"] = cancel_then_pass

        result = fixture.coordinator.execute(fixture.plan, fixture.cancellation)

        self.assertIsInstance(result, CoordinatorCompleted)
        action = result.data.results[0]
        self.assertEqual(action.execution.status, DispatchStatus.FAILED)
        self.assertEqual(action.error.code, ErrorCode.RESOURCE_BUSY)
        self.assertEqual(
            [call.method for call in fixture.adapter.calls].count(
                "dispatch_pointer"
            ),
            0,
        )
        self.assertTrue(
            all(item.before == item.after for item in action.resource_epochs)
        )

    def test_deadline_during_successful_preflight_prevents_native_dispatch(self):
        fixture = CoordinatorFixture(Lane.VISUAL)

        def expire_then_pass(request):
            fixture.clock.advance_ns(
                fixture.plan.context.absolute_deadline_monotonic_ns
                - fixture.clock.monotonic_ns()
            )
            return fixture.preflight(request)

        fixture.adapter.responses["preflight_visual"] = expire_then_pass

        result = fixture.coordinator.execute(fixture.plan, fixture.cancellation)

        self.assertIsInstance(result, CoordinatorCompleted)
        action = result.data.results[0]
        self.assertEqual(action.execution.status, DispatchStatus.FAILED)
        self.assertEqual(action.error.code, ErrorCode.DEADLINE_EXCEEDED)
        self.assertEqual(
            [call.method for call in fixture.adapter.calls].count(
                "dispatch_pointer"
            ),
            0,
        )

    def test_cancellation_and_deadline_at_each_visual_stage_never_start_late(self):
        pre_native = {
            CoordinatorStage.RETENTION_ACQUIRE,
            CoordinatorStage.LEASE_ACQUIRE,
            CoordinatorStage.INPUT_ACQUIRE,
            CoordinatorStage.ACTION_BEGIN,
            CoordinatorStage.PREFLIGHT,
            CoordinatorStage.NATIVE_DISPATCH,
        }
        for stop_kind in ("cancel", "deadline"):
            for stop_stage in tuple(CoordinatorStage):
                with self.subTest(
                    stop_kind=stop_kind,
                    stop_stage=stop_stage.value,
                ):
                    fixture = None

                    def stop_at_stage(event):
                        if event.stage != stop_stage:
                            return
                        if stop_kind == "cancel":
                            fixture.cancellation.cancel()
                        else:
                            remaining = (
                                fixture.plan.context.absolute_deadline_monotonic_ns
                                - fixture.clock.monotonic_ns()
                            )
                            if remaining > 0:
                                fixture.clock.advance_ns(remaining)

                    fixture = CoordinatorFixture(
                        Lane.VISUAL,
                        stage_observer=stop_at_stage,
                    )

                    result = fixture.coordinator.execute(
                        fixture.plan,
                        fixture.cancellation,
                    )

                    dispatch_count = [
                        call.method for call in fixture.adapter.calls
                    ].count("dispatch_pointer")
                    self.assertEqual(
                        dispatch_count,
                        0 if stop_stage in pre_native else 1,
                        result,
                    )
                    scheduler_methods = [
                        call.method for call in fixture.scheduler.calls
                    ]
                    if "acquire_physical_token" in scheduler_methods:
                        self.assertIn(
                            "release_physical_token",
                            scheduler_methods,
                        )
                    if "acquire" in scheduler_methods:
                        self.assertIn("release", scheduler_methods)
                    store_methods = [
                        call.method
                        for call in fixture.reconciler_fixture.visual_store.calls
                    ]
                    if "hold_retention" in store_methods:
                        self.assertIn("release_retention", store_methods)

    def test_semantic_cancellation_at_native_stage_prevents_fake_dispatch(self):
        fixture = None

        def cancel_at_native(event):
            if event.stage == CoordinatorStage.NATIVE_DISPATCH:
                fixture.cancellation.cancel()

        fixture = CoordinatorFixture(
            Lane.SEMANTIC,
            stage_observer=cancel_at_native,
        )

        result = fixture.coordinator.execute(fixture.plan, fixture.cancellation)

        self.assertIsInstance(result, CoordinatorCompleted)
        self.assertEqual(len(fixture.semantic.calls), 0)
        action = result.data.results[0]
        self.assertEqual(action.execution.status, DispatchStatus.FAILED)
        self.assertTrue(
            all(item.before == item.after for item in action.resource_epochs)
        )

    def test_cancellation_during_focus_preflight_prevents_keyboard_dispatch(self):
        fixture = CoordinatorFixture(
            Lane.VISUAL,
            actions=[visual_key_press()],
        )
        fixture.adapter.responses["dispatch_keyboard"] = (
            successful_keyboard_dispatch()
        )

        def cancel_then_pass(request):
            fixture.cancellation.cancel()
            root_id = request.target.root.descriptor.root_id
            return AdapterVisualPreflightResult(
                facts=AdapterFocusPreflightFacts(
                    kind="focus",
                    root_exists=True,
                    active_root_id=root_id,
                    focus_root_id=root_id,
                    observed_at=fixture.clock.wall_timestamp(),
                )
            )

        fixture.adapter.responses["preflight_visual"] = cancel_then_pass

        result = fixture.coordinator.execute(fixture.plan, fixture.cancellation)

        self.assertIsInstance(result, CoordinatorCompleted)
        self.assertEqual(
            result.data.results[0].execution.status,
            DispatchStatus.FAILED,
        )
        self.assertEqual(
            [call.method for call in fixture.adapter.calls].count(
                "dispatch_keyboard"
            ),
            0,
        )
        self.assertEqual(result.data.stopped_after, 0)

    def test_cancellation_before_first_boundary_releases_hold_without_lease(self):
        fixture = CoordinatorFixture(Lane.VISUAL)
        fixture.cancellation.cancel()
        scheduler_calls = len(fixture.scheduler.calls)

        result = fixture.coordinator.execute(fixture.plan, fixture.cancellation)

        self.assertIsInstance(result, CoordinatorRejected)
        self.assertEqual(result.error.code, ErrorCode.RESOURCE_BUSY)
        self.assertEqual(len(fixture.scheduler.calls), scheduler_calls)
        self.assertIn(
            "release_retention",
            [
                call.method
                for call in fixture.reconciler_fixture.visual_store.calls
            ],
        )

    def test_predispatch_rejection_preserves_cleanup_failures(self):
        for failed_cleanup in ("input", "lease", "retention", "all"):
            with self.subTest(failed_cleanup=failed_cleanup):
                fixture = None

                def cancel_at_first_action(event):
                    if event.stage == CoordinatorStage.ACTION_BEGIN:
                        fixture.cancellation.cancel()

                fixture = CoordinatorFixture(
                    Lane.VISUAL,
                    stage_observer=cancel_at_first_action,
                )
                failure = RuntimeError("synthetic cleanup response loss")
                if failed_cleanup in {"input", "all"}:
                    fixture.scheduler.responses["release_physical_token"] = [
                        failure,
                        failure,
                    ]
                if failed_cleanup in {"lease", "all"}:
                    fixture.scheduler.responses["release"] = [failure, failure]
                if failed_cleanup in {"retention", "all"}:
                    fixture.reconciler_fixture.visual_store.responses[
                        "release_retention"
                    ] = [failure, failure]

                result = fixture.coordinator.execute(
                    fixture.plan,
                    fixture.cancellation,
                )

                self.assertIsInstance(result, CoordinatorRejected)
                self.assertEqual(result.error.code, ErrorCode.RESOURCE_BUSY)
                self.assertEqual(result.cleanup.status, CleanupStatus.FAILED)
                self.assertIn(
                    "cleanup_incomplete",
                    [warning.code for warning in result.warnings],
                )
                if failed_cleanup in {"retention", "all"}:
                    self.assertIn(
                        "state_retention_release_failed",
                        [warning.code for warning in result.warnings],
                    )
                scheduler_methods = [
                    call.method for call in fixture.scheduler.calls
                ]
                self.assertLess(
                    scheduler_methods.index("release_physical_token"),
                    scheduler_methods.index("release"),
                )
                self.assertIn(
                    "release_retention",
                    [
                        call.method
                        for call in fixture.reconciler_fixture.visual_store.calls
                    ],
                )

    def test_relation_failure_keeps_valid_successor_and_adds_warning(self):
        fixture = CoordinatorFixture(Lane.VISUAL, visual_successor=True)
        fixture.reconciler_fixture.visual_store.responses["put_relation"] = (
            RuntimeError("synthetic relation failure")
        )

        result = fixture.coordinator.execute(fixture.plan, fixture.cancellation)

        self.assertIsInstance(result, CoordinatorCompleted)
        self.assertFalse(isinstance(result.data.final_successor, UnsetType))
        self.assertEqual(
            result.data.results[0].successor_state_id,
            result.data.final_successor_state_id,
        )
        self.assertIn(
            "successor_relation_unavailable",
            [warning.code for warning in result.warnings],
        )

    def test_successor_capture_failure_is_only_a_warning(self):
        fixture = CoordinatorFixture(Lane.VISUAL, visual_successor=True)

        def fail_capture(query, **kwargs):
            raise RuntimeError("secret successor payload and native identity")

        fixture.successor_capture.capture_successor = fail_capture

        with self.assertLogs(
            "computer_controller.services.successors",
            level="ERROR",
        ) as captured:
            result = fixture.coordinator.execute(
                fixture.plan,
                fixture.cancellation,
            )

        self.assertIsInstance(result, CoordinatorCompleted)
        self.assertTrue(
            all(
                warning.code != "coordinator_boundary_failure"
                for warning in result.warnings
            )
        )
        self.assertIn(
            "successor_unavailable",
            [warning.code for warning in result.warnings],
        )
        self.assertEqual(
            result.data.results[0].execution.status,
            DispatchStatus.DISPATCHED,
        )
        logs = "\n".join(captured.output)
        self.assertIn("request_id=req_reconciler_test", logs)
        self.assertIn("stage=capture", logs)
        self.assertIn("category=RuntimeError", logs)
        self.assertNotIn("secret successor payload", logs)
        self.assertNotIn("native identity", logs)

    def test_cancellation_during_successor_capture_omits_successor_and_cleans_up(self):
        fixture = CoordinatorFixture(Lane.VISUAL, visual_successor=True)

        def cancel_capture(query, **kwargs):
            fixture.cancellation.cancel()
            raise RuntimeError("synthetic cancelled successor capture")

        fixture.successor_capture.capture_successor = cancel_capture

        result = fixture.coordinator.execute(fixture.plan, fixture.cancellation)

        self.assertIsInstance(result, CoordinatorCompleted)
        self.assertTrue(isinstance(result.data.final_successor, UnsetType))
        self.assertIn(
            "successor_unavailable",
            [warning.code for warning in result.warnings],
        )
        methods = [call.method for call in fixture.scheduler.calls]
        self.assertIn("release_physical_token", methods)
        self.assertIn("release", methods)

    def test_successful_capture_returned_after_cancellation_is_rolled_back(self):
        fixture = CoordinatorFixture(Lane.VISUAL, visual_successor=True)
        fixture.successor_capture.store = (
            fixture.reconciler_fixture.visual_store
        )
        capture = fixture.successor_capture.capture_successor

        def capture_then_cancel(query, **kwargs):
            data = capture(query, **kwargs)
            fixture.cancellation.cancel()
            return data

        fixture.successor_capture.capture_successor = capture_then_cancel

        result = fixture.coordinator.execute(fixture.plan, fixture.cancellation)

        self.assertIsInstance(result, CoordinatorCompleted)
        self.assertTrue(isinstance(result.data.final_successor, UnsetType))
        store_methods = [
            call.method
            for call in fixture.reconciler_fixture.visual_store.calls
        ]
        self.assertIn("put", store_methods)
        self.assertIn("evict", store_methods)
        self.assertNotIn("put_relation", store_methods)
        self.assertLess(store_methods.index("put"), store_methods.index("evict"))
        self.assertIn(
            "successor_unavailable",
            [warning.code for warning in result.warnings],
        )


if __name__ == "__main__":
    unittest.main()
