import base64
import json
import unittest

from pydantic import ValidationError

from computer_controller.contracts.actions import PressAction
from computer_controller.contracts.adapters import (
    AdapterCaptureResult,
    AdapterCursorResult,
    AdapterDispatchResult,
    AdapterEnumerateRootsResult,
    AdapterGeometryResult,
    AdapterKeyboardResult,
    AdapterReadEvidenceResult,
    AdapterReleaseInputResult,
    AdapterSemanticDispatchResult,
    AdapterSemanticObserveResult,
    AdapterSemanticResolveResult,
    AdapterPointPreflightFacts,
    AdapterPointerPreflightFacts,
    AdapterVisualPreflightResult,
    AdapterWindowResult,
)
from computer_controller.contracts.browser import (
    BrowserAdapterOperation,
    BrowserAdapterResponse,
    BrowserDispatchResult,
    BrowserJavascriptResult,
    BrowserSemanticResult,
    BrowserSerializedType,
    BrowserTargetBinding,
    BrowserTargetDescription,
    BrowserVerifyResult,
    BrowserVisualResult,
)
from computer_controller.contracts.envelopes import SuccessEnvelope
from computer_controller.contracts.outcomes import (
    ActionResult,
    ActionTransactionData,
    CleanupStatus,
    DispatchStatus,
    ResourceEpochTransition,
)
from computer_controller.contracts.roots import RootCapability
from computer_controller.contracts.scalars import (
    CoordinateSpace,
    IntPoint,
    IntRect,
    Lane,
    LeaseMode,
    RootKind,
)
from computer_controller.contracts.states import (
    CursorMetadata,
    CoordinateRect,
    DisplayGeometry,
    InspectField,
    ProtectedFieldState,
    NodeCropRequest,
    ScreenGeometryData,
    SemanticFieldBoundedText4096,
    SemanticFieldBoundedText65536,
    SemanticFieldJsonSafeScalar,
    SemanticView,
    VisualCaptureQuery,
    ZoomRequest,
)
from computer_controller.contracts.stores import NativeLookOwner
from computer_controller.contracts.targets import SemanticRefTarget
from computer_controller.contracts.testing.builders import (
    build_adapter_result,
    build_cleanup,
    build_outcome,
    build_visual_state,
    synthetic_timestamp,
)
from computer_controller.contracts.workers import (
    AxCommand,
    AxDispatchResult,
    AxDispatchSemanticPayload,
    AxEnumerateRootsPayload,
    AxEnumerateRootsResult,
    AxExpandLivePayload,
    AxInspectLivePayload,
    AxInspectResult,
    AxNormalizedNode,
    AxObserveSemanticPayload,
    AxProbePayload,
    AxProbeResult,
    AxReadTextLivePayload,
    AxReadTextResult,
    AxReleaseLookPayload,
    AxReleaseLookResult,
    AxRequestEnvelope,
    AxResolveTargetPayload,
    AxResolveTargetResult,
    AxResponseEnvelope,
    AxSemanticTreeResult,
    AxShutdownPayload,
    AxShutdownReason,
    AxShutdownResult,
    AxWorkerError,
    AxWorkerErrorCode,
    NativeElementLocator,
    NativeRootDescriptor,
    NativeRootLocator,
    SemanticActionName,
)


def owner() -> NativeLookOwner:
    return NativeLookOwner(
        look_id="look_synthetic",
        owner_slot_id=0,
        owner_worker_generation=1,
        provider_generation=1,
        root_id="root_synthetic",
        root_generation=1,
        resource_epoch=0,
    )


def element() -> NativeElementLocator:
    return NativeElementLocator(
        look_id="look_synthetic",
        native_element_token="element_synthetic",
        provider_node_identity="node_synthetic",
    )


def root_locator() -> NativeRootLocator:
    return NativeRootLocator(
        provider="synthetic",
        provider_generation=1,
        provider_identity="provider_root_synthetic",
        native_surface_identity="surface_synthetic",
    )


def normalized_node() -> AxNormalizedNode:
    return AxNormalizedNode(
        provider_node_identity="node_synthetic",
        native_element_token="element_synthetic",
        role="button",
        name=SemanticFieldBoundedText4096(
            status=ProtectedFieldState.PRESENT,
            value="synthetic",
        ),
        description=SemanticFieldBoundedText65536(
            status=ProtectedFieldState.NOT_COLLECTED,
        ),
        value=SemanticFieldJsonSafeScalar(
            status=ProtectedFieldState.NOT_COLLECTED,
        ),
        text=SemanticFieldBoundedText65536(
            status=ProtectedFieldState.NOT_COLLECTED,
        ),
        states=["enabled"],
        actions=[SemanticActionName.PRESS],
        child_indices=[],
        protected=False,
    )


def semantic_tree() -> AxSemanticTreeResult:
    return AxSemanticTreeResult(
        nodes=[],
        root_indices=[],
        truncated=False,
        frontier_indices=[],
        look_id="look_synthetic",
    )


def native_root() -> NativeRootDescriptor:
    return NativeRootDescriptor(
        provider="synthetic",
        provider_identity="provider_root_synthetic",
        native_surface_identity="surface_synthetic",
        pid=1_234,
        process_generation=1,
        kind=RootKind.WINDOW,
        active=True,
        focused=True,
        transient=False,
        capabilities=[
            RootCapability.SEMANTIC_OBSERVE,
            RootCapability.SEMANTIC_ACTION,
        ],
    )


def dispatch_result() -> AxDispatchResult:
    return AxDispatchResult(
        path_name="synthetic",
        provider_operation=SemanticActionName.PRESS,
        call_started=True,
        call_returned=True,
        provider_accepted=True,
        cleanup_status=CleanupStatus.NOT_NEEDED,
    )


def capture_result() -> AdapterCaptureResult:
    state = build_visual_state()
    return AdapterCaptureResult(
        backend="synthetic",
        image_bytes=b"\x89PNG\r\n\x1a\n\xff",
        media_type="image/png",
        geometry=state.geometry,
        cursor=state.cursor,
        captured_at=synthetic_timestamp(),
    )


def assert_round_trip(
    testcase: unittest.TestCase,
    model,
) -> None:
    testcase.assertEqual(
        type(model).model_validate_json(
            model.model_dump_json(exclude_unset=True)
        ),
        model,
    )


class WorkerUnionCorpusTests(unittest.TestCase):
    def request_payloads(self):
        current_owner = owner()
        current_element = element()
        return {
            AxCommand.PROBE: AxProbePayload(provider="synthetic"),
            AxCommand.ENUMERATE_ROOTS: AxEnumerateRootsPayload(
                provider="synthetic",
                include_transient=False,
            ),
            AxCommand.OBSERVE_SEMANTIC: AxObserveSemanticPayload(
                root=root_locator(),
                view=SemanticView.ACTIONABLE,
                roles=[],
                states=[],
                retain_look=True,
                max_nodes=100,
                max_depth=10,
                name_limit=100,
                description_limit=100,
                value_limit=100,
                context_name_limit=100,
            ),
            AxCommand.EXPAND_LIVE: AxExpandLivePayload(
                owner=current_owner,
                element=current_element,
                depth=1,
                max_nodes=100,
            ),
            AxCommand.INSPECT_LIVE: AxInspectLivePayload(
                owner=current_owner,
                element=current_element,
                fields=[InspectField.NAME],
            ),
            AxCommand.READ_TEXT_LIVE: AxReadTextLivePayload(
                owner=current_owner,
                element=current_element,
                offset=0,
                length=100,
            ),
            AxCommand.RESOLVE_TARGET: AxResolveTargetPayload(
                owner=current_owner,
                element=current_element,
                required_action=SemanticActionName.PRESS,
                allow_safe_reresolution=False,
            ),
            AxCommand.DISPATCH_SEMANTIC: AxDispatchSemanticPayload(
                transaction_id="txn_synthetic",
                action_index=0,
                owner=current_owner,
                element=current_element,
                action=PressAction(
                    action="press",
                    target=SemanticRefTarget(ref="@e1")
                ),
            ),
            AxCommand.RELEASE_LOOK: AxReleaseLookPayload(
                owner=current_owner,
            ),
            AxCommand.SHUTDOWN: AxShutdownPayload(
                reason=AxShutdownReason.SERVICE_SHUTDOWN,
            ),
        }

    def command_results(self):
        tree = semantic_tree()
        return {
            AxCommand.PROBE: AxProbeResult(
                provider="synthetic",
                ready=True,
                capabilities=["observe"],
            ),
            AxCommand.ENUMERATE_ROOTS: AxEnumerateRootsResult(
                provider_generation=1,
                roots=[native_root()]
            ),
            AxCommand.OBSERVE_SEMANTIC: tree,
            AxCommand.EXPAND_LIVE: tree,
            AxCommand.INSPECT_LIVE: AxInspectResult(
                node=normalized_node(),
                field_status={"name": ProtectedFieldState.PRESENT},
            ),
            AxCommand.READ_TEXT_LIVE: AxReadTextResult(
                text=SemanticFieldBoundedText65536(
                    status=ProtectedFieldState.PRESENT,
                    value="synthetic",
                ),
                offset=0,
                next_offset=9,
                complete=True,
            ),
            AxCommand.RESOLVE_TARGET: AxResolveTargetResult(
                resolved=True,
                element=element(),
                advertised_actions=[SemanticActionName.PRESS],
                reresolved=False,
            ),
            AxCommand.DISPATCH_SEMANTIC: dispatch_result(),
            AxCommand.RELEASE_LOOK: AxReleaseLookResult(
                released=True,
                already_absent=False,
            ),
            AxCommand.SHUTDOWN: AxShutdownResult(acknowledged=True),
        }

    def test_every_worker_command_request_round_trips(self):
        payloads = self.request_payloads()
        self.assertEqual(set(payloads), set(AxCommand))
        for command, payload in payloads.items():
            with self.subTest(command=command.value):
                request = AxRequestEnvelope(
                    contract_version=1,
                    request_id="req_synthetic",
                    command=command,
                    absolute_deadline_monotonic_ns=2_000_000_000,
                    worker_generation=1,
                    payload=payload,
                )
                assert_round_trip(self, request)

    def test_every_worker_command_success_result_round_trips(self):
        results = self.command_results()
        self.assertEqual(set(results), set(AxCommand))
        for command, result in results.items():
            with self.subTest(command=command.value):
                response = AxResponseEnvelope(
                    contract_version=1,
                    request_id="req_synthetic",
                    command=command,
                    ok=True,
                    worker_generation=1,
                    data=result,
                    native_call_started=(
                        result.call_started
                        if isinstance(result, AxDispatchResult)
                        else False
                    ),
                    native_call_completed=(
                        result.call_returned
                        if isinstance(result, AxDispatchResult)
                        else False
                    ),
                )
                assert_round_trip(self, response)

    def test_worker_error_response_round_trips(self):
        response = AxResponseEnvelope(
            contract_version=1,
            request_id="req_synthetic",
            command=AxCommand.PROBE,
            ok=False,
            worker_generation=1,
            error=AxWorkerError(
                code=AxWorkerErrorCode.PROVIDER_UNAVAILABLE,
                category="synthetic",
                message="synthetic",
                retryable=True,
                safe_details={"provider": "synthetic"},
            ),
            native_call_started=False,
            native_call_completed=False,
        )
        assert_round_trip(self, response)


class AdapterResultCorpusTests(unittest.TestCase):
    def test_binary_capture_uses_canonical_base64_on_the_json_wire(self):
        capture = capture_result()
        expected = base64.b64encode(capture.image_bytes).decode("ascii")

        self.assertEqual(
            json.loads(capture.model_dump_json(exclude_unset=True))["image_bytes"],
            expected,
        )
        self.assertEqual(capture.to_wire()["image_bytes"], expected)
        assert_round_trip(self, capture)
        self.assertEqual(
            AdapterCaptureResult.model_json_schema()["properties"]["image_bytes"][
                "contentEncoding"
            ],
            "base64",
        )

        invalid_wire = capture.to_wire()
        invalid_wire["image_bytes"] = "not canonical Base64!"
        with self.assertRaises(ValueError):
            AdapterCaptureResult.model_validate_json(json.dumps(invalid_wire))

    def test_every_platform_adapter_result_round_trips(self):
        state = build_visual_state()
        adapter_dispatch = build_adapter_result()
        results = (
            capture_result(),
            AdapterGeometryResult(
            screen=ScreenGeometryData(
                coordinate_unit="desktop_px",
                virtual_screen_bounds_desktop_px=IntRect(
                        x=0, y=0, width=100, height=100
                    ),
                    displays=[
                        DisplayGeometry(
                            display_id="display_synthetic",
                            bounds_desktop_px=IntRect(
                                x=0, y=0, width=100, height=100
                            ),
                            scale=1.0,
                            primary=True,
                        )
                    ],
                )
            ),
            AdapterCursorResult(
                position_desktop_px=IntPoint(x=1, y=2),
                observed_at=synthetic_timestamp(),
            ),
            AdapterVisualPreflightResult(
                facts=AdapterPointerPreflightFacts(
                    kind="pointer",
                    root_exists=True,
                    root_visible=True,
                    root_minimized=False,
                    current_bounds={"x": 0.0, "y": 0.0, "width": 100.0, "height": 100.0},
                    points=[
                        AdapterPointPreflightFacts(
                            desktop_point=IntPoint(x=1, y=2),
                            inside_root=True,
                            hit_root_id="root_synthetic",
                            occluded=False,
                        )
                    ],
                    observed_at=synthetic_timestamp(),
                )
            ),
            AdapterEnumerateRootsResult(
                provider_generation=1,
                roots=[native_root()],
            ),
            AdapterSemanticObserveResult(tree=semantic_tree()),
            AdapterSemanticResolveResult(
                target=AxResolveTargetResult(
                    resolved=True,
                    element=element(),
                    advertised_actions=[SemanticActionName.PRESS],
                    reresolved=False,
                )
            ),
            AdapterSemanticDispatchResult(dispatch=dispatch_result()),
            adapter_dispatch,
            AdapterKeyboardResult(
                path_name="synthetic",
                call_started=False,
                call_returned=False,
                provider_accepted=False,
                cleanup_status=CleanupStatus.NOT_NEEDED,
                emitted_event_count=0,
                emitted_events=[],
                emitted_events_truncated=False,
                system_pointer_moved=False,
                normalized_keys=["ctrl", "a"],
                focus_owner_precheck_passed=True,
                released_keys=[],
            ),
            AdapterReadEvidenceResult(
                provider_accepted=True,
                readback={"synthetic": True},
                evidence=[],
                observed_at=synthetic_timestamp(),
            ),
            AdapterWindowResult(
                dispatch=adapter_dispatch,
                observed=True,
                active=True,
            ),
            AdapterReleaseInputResult(cleanup=build_cleanup()),
        )
        expected_types = {
            AdapterCaptureResult,
            AdapterGeometryResult,
            AdapterCursorResult,
            AdapterVisualPreflightResult,
            AdapterEnumerateRootsResult,
            AdapterSemanticObserveResult,
            AdapterSemanticResolveResult,
            AdapterSemanticDispatchResult,
            AdapterDispatchResult,
            AdapterKeyboardResult,
            AdapterReadEvidenceResult,
            AdapterWindowResult,
            AdapterReleaseInputResult,
        }
        self.assertEqual({type(item) for item in results}, expected_types)
        self.assertEqual(state.header.lane, Lane.VISUAL)
        for result in results:
            with self.subTest(result=type(result).__name__):
                assert_round_trip(self, result)

    def test_every_browser_adapter_success_result_round_trips(self):
        binding = BrowserTargetBinding(
            browser_session_id="session_synthetic",
            target_id="target_synthetic",
            target_generation=1,
            principal_hash="0123456789abcdef",
        )
        results = {
            BrowserAdapterOperation.DESCRIBE_TARGET: BrowserTargetDescription(
                binding=binding,
                active=True,
                capabilities=["observe"],
            ),
            BrowserAdapterOperation.OBSERVE_SEMANTIC: BrowserSemanticResult(
                tree=semantic_tree()
            ),
            BrowserAdapterOperation.CAPTURE_VISUAL: BrowserVisualResult(
                capture=capture_result()
            ),
            BrowserAdapterOperation.DISPATCH_DOM_ACTION: BrowserDispatchResult(
                path_name="synthetic",
                provider_accepted=True,
                page_evidence=[],
            ),
            BrowserAdapterOperation.EVALUATE_JAVASCRIPT: BrowserJavascriptResult(
                serialized_type=BrowserSerializedType.NUMBER,
                value_json_utf8="1",
                encoded_bytes=1,
                truncated=False,
                redacted_in_telemetry=True,
            ),
            BrowserAdapterOperation.VERIFY_CONDITION: BrowserVerifyResult(
                satisfied=True,
                evidence=[],
            ),
        }
        self.assertEqual(set(results), set(BrowserAdapterOperation))
        for operation, result in results.items():
            with self.subTest(operation=operation.value):
                response = BrowserAdapterResponse(
                    contract_version=1,
                    request_id="req_synthetic",
                    operation=operation,
                    ok=True,
                    target_generation=1,
                    protocol_call_started=True,
                    protocol_call_returned=True,
                    protocol_accepted=True,
                    data=result,
                )
                assert_round_trip(self, response)

    def test_javascript_serialized_type_matches_json_payload(self):
        def result(serialized_type, payload):
            return BrowserJavascriptResult(
                serialized_type=serialized_type,
                value_json_utf8=payload,
                encoded_bytes=len(payload.encode("utf-8")),
                truncated=False,
                redacted_in_telemetry=True,
            )

        valid = {
            BrowserSerializedType.NULL: "null",
            BrowserSerializedType.BOOLEAN: "true",
            BrowserSerializedType.NUMBER: "1.5",
            BrowserSerializedType.STRING: '"text"',
            BrowserSerializedType.ARRAY: "[]",
            BrowserSerializedType.OBJECT: "{}",
        }
        for serialized_type, payload in valid.items():
            with self.subTest(valid=serialized_type.value):
                self.assertEqual(
                    result(serialized_type, payload).serialized_type,
                    serialized_type,
                )

        mismatches = (
            (BrowserSerializedType.NULL, "false"),
            (BrowserSerializedType.BOOLEAN, "0"),
            (BrowserSerializedType.NUMBER, "true"),
            (BrowserSerializedType.NUMBER, '"1"'),
            (BrowserSerializedType.STRING, "[]"),
            (BrowserSerializedType.ARRAY, "{}"),
            (BrowserSerializedType.OBJECT, "[]"),
        )
        for serialized_type, payload in mismatches:
            with (
                self.subTest(invalid=serialized_type.value, payload=payload),
                self.assertRaises(ValidationError),
            ):
                result(serialized_type, payload)


class VisualRequestDefaultTests(unittest.TestCase):
    def test_image_media_type_defaults_match_the_contract(self):
        requests = (
            VisualCaptureQuery(),
            ZoomRequest(
                state_id="state_synthetic",
                region=CoordinateRect(
                    space=CoordinateSpace.DESKTOP_PX,
                    x=0,
                    y=0,
                    width=10,
                    height=10,
                ),
                output_width=100,
            ),
            NodeCropRequest(
                semantic_state_id="state_semantic",
                ref="@e1",
                visual_state_id="state_visual",
            ),
        )
        for request in requests:
            with self.subTest(request=type(request).__name__):
                self.assertEqual(request.media_type, "image/png")
                self.assertEqual(
                    type(request)
                    .model_json_schema()["properties"]["media_type"]["default"],
                    "image/png",
                )


class OutcomeEnvelopeCorpusTests(unittest.TestCase):
    @staticmethod
    def transaction_result(results, stopped_after, stop_reason=None):
        values = {
            "transaction_id": "txn_synthetic",
            "base_state_id": "state_synthetic",
            "lane": Lane.SEMANTIC,
            "replayed_result": False,
            "admitted_at": synthetic_timestamp(),
            "completed_at": synthetic_timestamp(),
            "results": results,
            "resource_epochs": [
                ResourceEpochTransition(
                    resource_key="window:synthetic:1:1",
                    mode=LeaseMode.READ,
                    before=0,
                    after=0,
                    mutation_dispatched=False,
                )
            ],
            "stopped_after": stopped_after,
        }
        if stop_reason is not None:
            values["stop_reason"] = stop_reason
        return ActionTransactionData(**values)

    @staticmethod
    def action_result(index, status=DispatchStatus.NOT_DISPATCHED):
        values = build_outcome().to_wire()
        values["index"] = index
        values["execution"]["status"] = status.value
        if status == DispatchStatus.NOT_RUN:
            values["grounded"] = False
        return ActionResult.model_validate_json(json.dumps(values))

    def test_transaction_stop_cutoff_matches_result_order(self):
        completed_0 = self.action_result(0)
        completed_1 = self.action_result(1)
        not_run_1 = self.action_result(1, DispatchStatus.NOT_RUN)
        not_run_2 = self.action_result(2, DispatchStatus.NOT_RUN)

        self.transaction_result([completed_0, completed_1], stopped_after=1)
        self.transaction_result(
            [completed_0, not_run_1, not_run_2],
            stopped_after=0,
            stop_reason="earlier action stopped the batch",
        )

        invalid = (
            ([completed_0, completed_1], 0, None),
            ([completed_0, not_run_1], 1, "stopped"),
            ([completed_0, not_run_1, completed_1], 0, "stopped"),
            ([self.action_result(0, DispatchStatus.NOT_RUN)], 0, "stopped"),
        )
        for results, stopped_after, stop_reason in invalid:
            with (
                self.subTest(statuses=[item.execution.status for item in results]),
                self.assertRaises(ValidationError),
            ):
                self.transaction_result(results, stopped_after, stop_reason)

    def test_semantic_and_visual_transaction_successes_round_trip(self):
        for lane in (Lane.SEMANTIC, Lane.VISUAL):
            with self.subTest(lane=lane.value):
                transaction = ActionTransactionData(
                    transaction_id="txn_synthetic",
                    base_state_id="state_synthetic",
                    lane=lane,
                    replayed_result=False,
                    admitted_at=synthetic_timestamp(),
                    completed_at=synthetic_timestamp(),
                    results=[build_outcome(lane=lane)],
                    resource_epochs=[
                        ResourceEpochTransition(
                            resource_key="window:synthetic:1:1",
                            mode=LeaseMode.WRITE,
                            before=0,
                            after=1,
                            mutation_dispatched=True,
                        )
                    ],
                    stopped_after=0,
                )
                envelope = SuccessEnvelope[ActionTransactionData](
                    ok=True,
                    request_id="req_synthetic",
                    data=transaction,
                    warnings=[],
                )
                assert_round_trip(self, envelope)
