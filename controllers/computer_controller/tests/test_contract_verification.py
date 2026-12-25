import hashlib
import importlib
import inspect
import json
import os
import pkgutil
import subprocess
import sys
import unittest
from unittest import mock
import warnings
from pathlib import Path

from jsonschema import Draft202012Validator
from pydantic import Field, TypeAdapter, ValidationError


REPO_ROOT = Path(__file__).resolve().parents[2]
COMPUTER_INTERACTION_ROOT = REPO_ROOT / "computer_controller"

from computer_controller.contracts.actions import (
    Action,
    ActionTransactionRequest,
    ClickAction,
    DragAction,
    PressAction,
    UnsupportedRequirement,
    find_unsupported_requirements,
)
from computer_controller.contracts.adapters import (
    AdapterCapabilities,
    AdapterDispatchResult,
    AdapterKeyboardRequest,
    AdapterMethod,
    AdapterPlatform,
    AdapterPointerRequest,
    KeyboardOperation,
    PointerOperation,
)
from computer_controller.contracts.base import UNSET, Omittable, StrictModel
from computer_controller.contracts.browser import (
    BrowserAdapterOperation,
    BrowserAdapterRequest,
    BrowserAdapterResponse,
)
from computer_controller.contracts.errors import ErrorCode, ErrorObject
from computer_controller.contracts.envelopes import ErrorEnvelope, SuccessEnvelope
from computer_controller.contracts.execution import (
    PreconditionCheck,
    PreconditionKind,
    PreconditionPhase,
    PreconditionStatus,
)
from computer_controller.contracts.health import (
    AccessibilityCapabilitiesData,
    AccessibilityDiagnosticsData,
    InputConfigData,
    LiveData,
    ReadyData,
    RoundingRule,
    ValidKeysData,
    VisualCapabilitiesData,
)
from computer_controller.contracts.idempotency import (
    IdempotencyReserveResult,
    StoredJsonResponse,
)
from computer_controller.contracts.outcomes import ActionTransactionData
from computer_controller.contracts.protocols import (
    AuditSink,
    Cancellation,
    CapabilityAggregator,
    Coordinator,
    Clock,
    IdempotencyStore,
    Reconciler,
    ResourceScheduler,
    RootRegistry,
    SemanticStateStore,
    SemanticWorkerClient,
    VisualAdapter,
    VisualStateStore,
)
from computer_controller.contracts.scalars import (
    CoordinateSpace,
    JsonSafeValue,
    LeaseMode,
    RootKind,
    Timestamp,
)
from computer_controller.contracts.scalars import AuthContext
from computer_controller.contracts.serialization import canonical_request_bytes, canonical_request_hash
from computer_controller.contracts.targets import (
    CoordinatePoint,
    SemanticRefTarget,
    Target,
    VisualPointTarget,
)
from computer_controller.contracts.targets import _TARGET_KEYS
from computer_controller.contracts.roots import (
    NativeRootDescriptor,
    RootCapability,
    RootDiscoveryBatch,
    RootListData,
    RootObservationUpdate,
    WindowOperation,
    WindowStateRequest,
)
from computer_controller.contracts.stores import RootLifecycle, RootRecord
from computer_controller.contracts.scheduler import EpochPolicy, ResourceClaim
from computer_controller.contracts.states import (
    ImageOrArtifactPayload,
    InlinePayload,
    RetainedSemanticObserveData,
    ScreenGeometryData,
    SemanticExpandData,
    SemanticInspectData,
    SemanticObserveData,
    SemanticReadTextData,
    SemanticSearchData,
    SemanticStateSummary,
    VisualCaptureData,
)
from computer_controller.contracts.testing.builders import (
    build_action,
    build_adapter_context,
    build_root,
    build_semantic_state,
    build_visual_state,
)
from computer_controller.contracts.testing.fakes import (
    RecordingAuditSink,
    RecordingCapabilityAggregator,
    RecordingCoordinator,
    RecordingFake,
    RecordingIdempotencyStore,
    RecordingReconciler,
    RecordingResourceScheduler,
    RecordingRootRegistry,
    RecordingSemanticStateStore,
    RecordingSemanticWorkerClient,
    RecordingVisualAdapter,
    RecordingVisualStateStore,
)
from computer_controller.contracts.testing.controls import ManualCancellation, ManualClock
from computer_controller.contracts.verification import (
    BrowserDomTextCondition,
    BrowserMatch,
    Expectation,
    TextMatch,
    TextVerificationCondition,
    VerificationCondition,
)
from computer_controller.contracts.workers import (
    AxCommand,
    AxRequestEnvelope,
    AxResponseEnvelope,
    AxShutdownPayload,
    AxShutdownReason,
    NativeRootLocator,
)
import computer_controller.contracts as contract_package
import computer_controller.contracts.adapters as adapter_contracts


class OmissionFixture(StrictModel):
    required_null: str | None
    omitted: Omittable[str] = Field(default_factory=lambda: UNSET)


class TimestampFixture(StrictModel):
    value: Timestamp


class SafeJsonFixture(StrictModel):
    value: JsonSafeValue


class RootDiscoveryContractTests(unittest.TestCase):
    @staticmethod
    def descriptor(**overrides):
        values = {
            "provider": "synthetic",
            "provider_identity": "provider-root-synthetic",
            "native_surface_identity": "surface-synthetic",
            "kind": RootKind.WINDOW,
            "active": True,
            "focused": True,
            "transient": False,
            "capabilities": [RootCapability.SEMANTIC_OBSERVE],
        }
        values.update(overrides)
        return NativeRootDescriptor(**values)

    def test_pid_and_process_generation_are_paired(self):
        for incomplete in ({"pid": 1234}, {"process_generation": 1}):
            with self.subTest(incomplete=incomplete):
                with self.assertRaises(ValidationError):
                    self.descriptor(**incomplete)

        descriptor = self.descriptor(pid=1234, process_generation=1)
        self.assertEqual(descriptor.pid, 1234)
        self.assertEqual(descriptor.process_generation, 1)

        locator_values = {
            "provider": "synthetic",
            "provider_generation": 1,
            "provider_identity": "provider-root-synthetic",
            "native_surface_identity": "surface-synthetic",
        }
        for incomplete in ({"pid": 1234}, {"process_generation": 1}):
            with self.subTest(locator_incomplete=incomplete):
                with self.assertRaises(ValidationError):
                    NativeRootLocator(**locator_values, **incomplete)

    def test_root_principal_hashes_are_ascii(self):
        non_ascii_hash = "é" * 16
        with self.assertRaises(ValidationError):
            RootDiscoveryBatch(
                contract_version=1,
                principal_hash=non_ascii_hash,
                service_instance_id="svc_synthetic",
                provider="synthetic",
                provider_generation=1,
                authoritative=True,
                discovered_at="2026-08-12T12:00:00.000Z",
                descriptors=[self.descriptor()],
            )
        with self.assertRaises(ValidationError):
            RootObservationUpdate(
                root_id="root_synthetic",
                principal_hash=non_ascii_hash,
                observed_at="2026-08-12T12:00:00.000Z",
            )

        root = build_root()
        with self.assertRaises(ValidationError):
            RootRecord(
                contract_version=1,
                descriptor=root,
                principal_hash=non_ascii_hash,
                service_instance_id="svc_synthetic",
                provider_identity="provider-root-synthetic",
                native_surface_identity="surface-synthetic",
                provider_generation=1,
                lifecycle=RootLifecycle.ACTIVE,
            )

    def test_root_record_requires_process_generation_for_pid(self):
        descriptor = build_root().model_copy(update={"pid": 1234})
        values = {
            "contract_version": 1,
            "descriptor": descriptor,
            "principal_hash": "0" * 16,
            "service_instance_id": "svc_synthetic",
            "provider_identity": "provider-root-synthetic",
            "native_surface_identity": "surface-synthetic",
            "provider_generation": 1,
            "lifecycle": RootLifecycle.ACTIVE,
        }
        with self.assertRaises(ValidationError):
            RootRecord(**values)

        record = RootRecord(**values, process_generation=1)
        self.assertEqual(record.process_generation, 1)

    def test_discovery_batch_binds_context_without_public_root_identity(self):
        descriptor = self.descriptor(pid=1234, process_generation=1)
        batch = RootDiscoveryBatch(
            contract_version=1,
            principal_hash="0" * 16,
            service_instance_id="svc_synthetic",
            provider="synthetic",
            provider_generation=2,
            authoritative=True,
            discovered_at="2026-01-01T00:00:00.000Z",
            descriptors=[descriptor],
        )

        self.assertNotIn("root_id", NativeRootDescriptor.model_fields)
        self.assertNotIn("root_generation", NativeRootDescriptor.model_fields)
        self.assertEqual(batch.provider_generation, 2)

    def test_discovery_batch_rejects_mixed_providers(self):
        with self.assertRaises(ValidationError):
            RootDiscoveryBatch(
                contract_version=1,
                principal_hash="0" * 16,
                service_instance_id="svc_synthetic",
                provider="synthetic",
                provider_generation=1,
                authoritative=True,
                discovered_at="2026-01-01T00:00:00.000Z",
                descriptors=[self.descriptor(provider="other")],
            )


ACTION_FIXTURES = [
    {"action": "click", "target": {"ref": "@e1"}},
    {
        "action": "move_pointer",
        "target": {"point": {"space": "desktop_px", "x": 1, "y": 2}},
    },
    {
        "action": "mouse_down",
        "target": {"point": {"space": "desktop_px", "x": 1, "y": 2}},
    },
    {"action": "mouse_up"},
    {
        "action": "drag",
        "from": {"point": {"space": "desktop_px", "x": 1, "y": 2}},
        "to": {"point": {"space": "desktop_px", "x": 3, "y": 4}},
    },
    {"action": "scroll", "target": {"ref": "@e1"}, "direction": "down", "amount": 1},
    {
        "action": "scroll_delta",
        "target": {"point": {"space": "desktop_px", "x": 1, "y": 2}},
        "delta_x": 0,
        "delta_y": 1,
    },
    {"action": "type_text", "target": {"ref": "@e1"}, "text": ""},
    {"action": "key_press", "target": {"focused": True}, "key": "enter"},
    {"action": "hotkey", "target": {"focused": True}, "keys": ["ctrl", "a"]},
    {
        "action": "hold_key",
        "target": {"focused": True},
        "key": "shift",
        "duration_ms": 100,
    },
    {
        "action": "clipboard_write_and_paste",
        "target": {"focused": True},
        "content": {
            "media_type": "text/plain",
            "encoding": "utf8",
            "data": "synthetic",
            "decoded_bytes": 9,
        },
    },
    {"action": "press", "target": {"ref": "@e1"}},
    {"action": "focus", "target": {"ref": "@e1"}},
    {"action": "set_value", "target": {"ref": "@e1"}, "value": 1},
    {"action": "set_text", "target": {"ref": "@e1"}, "text": "synthetic"},
    {"action": "increment", "target": {"ref": "@e1"}},
    {"action": "decrement", "target": {"ref": "@e1"}},
    {"action": "select", "target": {"ref": "@e1"}},
    {"action": "expand", "target": {"ref": "@e1"}},
    {"action": "collapse", "target": {"ref": "@e1"}},
    {"action": "invoke", "target": {"ref": "@e1"}},
    {
        "action": "browser_javascript",
        "target": {"root": True},
        "browser_session_id": "browser-session",
        "target_id": "browser-target",
        "script": "1+1",
    },
]


VERIFICATION_FIXTURES = [
    {"type": "text", "source": "semantic", "value": "synthetic"},
    {"type": "role", "source": "semantic", "role": "button"},
    {"type": "node", "source": "semantic", "ref": "@e1", "exists": True},
    {"type": "state", "source": "semantic", "ref": "@e1", "name": "enabled", "equals": True},
    {"type": "value", "source": "semantic", "ref": "@e1", "value": 1},
    {"type": "focus", "source": "semantic"},
    {"type": "selection", "source": "semantic", "ref": "@e1", "selected": True},
    {"type": "root", "source": "semantic", "exists": True},
    {
        "type": "region_changed",
        "source": "visual",
        "region": {"space": "desktop_px", "x": 0, "y": 0, "width": 10, "height": 10},
        "threshold": 0.5,
    },
    {"type": "template", "source": "visual", "template_state_id": "state_synthetic", "present": True, "threshold": 0.5},
    {
        "type": "region_stable",
        "source": "visual",
        "region": {"space": "desktop_px", "x": 0, "y": 0, "width": 10, "height": 10},
        "duration_ms": 100,
        "threshold": 0.5,
    },
    {"type": "url", "source": "browser", "value": "https://invalid.example"},
    {"type": "dom_exists", "source": "browser", "selector": "#synthetic", "exists": True},
    {"type": "dom_text", "source": "browser", "value": "synthetic"},
    {"type": "attribute", "source": "browser", "selector": "#synthetic", "name": "role"},
    {"type": "page_load", "source": "browser", "state": "load"},
]


class StrictBaseAndScalarTests(unittest.TestCase):
    def test_models_are_closed_frozen_strict_and_finite(self):
        action = build_action()
        with self.assertRaises(ValidationError):
            ClickAction.model_validate({"action": "click", "target": {"ref": "@e1"}, "extra": True})
        with self.assertRaises(ValidationError):
            ClickAction.model_validate({"action": "click", "target": {"ref": "@e1"}, "count": 1.0})
        with self.assertRaises(ValidationError):
            ClickAction.model_validate({"action": "click", "target": {"point": {"space": "desktop_px", "x": float("nan"), "y": 0}}})
        with self.assertRaises(ValidationError):
            action.count = 2
        transaction = ActionTransactionRequest(
            state_id="state_synthetic",
            actions=[action],
        )
        with self.assertRaises(TypeError):
            transaction.actions.append(action)
        with self.assertRaises(TypeError):
            list.append(transaction.actions, action)
        self.assertEqual(transaction.actions, [action])

        safe_json = SafeJsonFixture(value={"items": [1]})
        with self.assertRaises(TypeError):
            dict.__setitem__(safe_json.value, "extra", True)
        with self.assertRaises(TypeError):
            list.append(safe_json.value["items"], 2)
        self.assertEqual(safe_json.to_wire(), {"value": {"items": [1]}})

    def test_omission_is_not_null_and_is_absent_from_schema(self):
        fixture = OmissionFixture(required_null=None)
        self.assertEqual(fixture.to_wire(), {"required_null": None})
        schema_text = json.dumps(OmissionFixture.model_json_schema())
        self.assertNotIn("UnsetType", schema_text)
        with self.assertRaises(ValidationError):
            OmissionFixture(required_null=None, omitted=None)

    def test_identifier_timestamp_and_safe_json_boundaries(self):
        self.assertEqual(
            TimestampFixture(value="2026-01-01T00:00:00.000Z").value,
            "2026-01-01T00:00:00.000Z",
        )
        for invalid in (
            "2026-01-01T00:00:00Z",
            "2026-01-01T00:00:00.000+00:00",
            "not-a-time",
        ):
            with self.subTest(invalid=invalid), self.assertRaises(ValidationError):
                TimestampFixture(value=invalid)
        with self.assertRaises(ValidationError):
            SafeJsonFixture(value=float("inf"))
        with self.assertRaises(ValidationError):
            SafeJsonFixture(value=2**53)
        with self.assertRaises(ValidationError):
            SafeJsonFixture(value={"x": [[[[[[[[[[[[[[[[[[[[[0]]]]]]]]]]]]]]]]]]]]]})


class StoredResponseTests(unittest.TestCase):
    def test_application_json_body_must_be_valid_json(self):
        def response(body):
            encoded = body.encode("utf-8")
            return StoredJsonResponse(
                http_status=200,
                content_type="application/json",
                body_utf8=body,
                encoded_bytes=len(encoded),
                sha256=hashlib.sha256(encoded).hexdigest(),
            )

        for body in ('{"ok":true}', "null", "[]", '"text"', "1"):
            with self.subTest(valid=body):
                self.assertEqual(response(body).body_utf8, body)

        for body in ("{broken", " ", "NaN", "Infinity", "-Infinity"):
            with self.subTest(invalid=body), self.assertRaises(ValidationError):
                response(body)


class WindowStateRequestTests(unittest.TestCase):
    def test_current_operations_exclude_behind_root(self):
        self.assertNotIn(
            "behind_root_id",
            WindowStateRequest.model_json_schema()["properties"],
        )
        with self.assertRaises(ValidationError):
            WindowStateRequest.model_validate_json(
                '{"operation":"move","x":1.0,"y":2.0,'
                '"behind_root_id":"root_synthetic"}'
            )

    def test_operation_geometry_and_focus_rules_remain_enforced(self):
        WindowStateRequest(operation=WindowOperation.MOVE, x=1.0, y=2.0)
        WindowStateRequest(
            operation=WindowOperation.RESIZE,
            width=100.0,
            height=50.0,
        )
        WindowStateRequest(
            operation=WindowOperation.ACTIVATE,
            may_change_focus=True,
        )

        invalid = (
            '{"operation":"move","x":1.0}',
            '{"operation":"resize","width":100.0,"height":50.0,"x":1.0}',
            '{"operation":"activate"}',
            '{"operation":"close","x":1.0}',
        )
        for payload in invalid:
            with self.subTest(payload=payload), self.assertRaises(ValidationError):
                WindowStateRequest.model_validate_json(payload)


class UnionAndCrossModelTests(unittest.TestCase):
    def test_compare_epoch_policies_require_expected_epoch(self):
        for policy, extra in (
            (EpochPolicy.EQUAL, {}),
            (EpochPolicy.AUTHORIZED_BOUNDED_GAP, {"max_epoch_gap": 1}),
        ):
            with self.subTest(policy=policy), self.assertRaises(ValidationError):
                ResourceClaim(
                    resource_key="window:synthetic:1:1",
                    mode=LeaseMode.READ,
                    epoch_policy=policy,
                    mutation=False,
                    **extra,
                )

        claim = ResourceClaim(
            resource_key="window:synthetic:1:1",
            mode=LeaseMode.READ,
            epoch_policy=EpochPolicy.IGNORE_FOR_READ,
            mutation=False,
        )
        self.assertEqual(claim.epoch_policy, EpochPolicy.IGNORE_FOR_READ)

    def test_drag_accepts_python_field_name_and_serializes_alias(self):
        point = VisualPointTarget(
            point=CoordinatePoint(
                space=CoordinateSpace.DESKTOP_PX,
                x=1,
                y=2,
            )
        )
        action = DragAction(action="drag", from_=point, to=point)
        self.assertEqual(action.from_, point)
        self.assertIn("from", action.to_wire())
        self.assertNotIn("from_", action.to_wire())

    def test_every_action_round_trips_through_json(self):
        adapter = TypeAdapter(Action)
        for fixture in ACTION_FIXTURES:
            with self.subTest(action=fixture["action"]):
                model = adapter.validate_json(json.dumps(fixture))
                self.assertEqual(
                    adapter.validate_json(json.dumps(model.to_wire())),
                    model,
                )

    def test_every_verification_condition_round_trips(self):
        adapter = TypeAdapter(VerificationCondition)
        for fixture in VERIFICATION_FIXTURES:
            with self.subTest(condition=(fixture["source"], fixture["type"])):
                model = adapter.validate_json(json.dumps(fixture))
                self.assertEqual(
                    adapter.validate_json(json.dumps(model.to_wire())),
                    model,
                )

    def test_target_expectation_and_lane_invariants(self):
        with self.assertRaises(ValidationError):
            ClickAction.model_validate_json(
                '{"action":"click","target":{"ref":"@e1","focused":true}}'
            )
        with self.assertRaises(ValidationError):
            Expectation()
        with self.assertRaises(ValidationError):
            Expectation.model_validate_json(
                '{"all":[{"type":"root","source":"semantic","exists":true}],'
                '"any":[{"type":"root","source":"semantic","exists":true}]}'
            )
        with self.assertRaises(ValidationError):
            ActionTransactionRequest.model_validate_json(
                '{"state_id":"state_synthetic","actions":['
                '{"action":"press","target":{"ref":"@e1"}},'
                '{"action":"key_press","target":{"focused":true},"key":"enter"}]}'
            )

    def test_mixed_expectation_placement_is_rejected(self):
        with self.assertRaises(ValidationError):
            ActionTransactionRequest.model_validate_json(
                '{"state_id":"state_synthetic","actions":['
                '{"action":"press","target":{"ref":"@e1"},'
                '"expect":{"all":[{"type":"root","source":"semantic","exists":true}]}}],'
                '"expect":{"all":[{"type":"root","source":"semantic","exists":true}]}}'
            )

    def test_later_phase_requirements_parse_then_refuse_before_dispatch(self):
        request = ActionTransactionRequest.model_validate_json(
            '{"state_id":"state_synthetic","actions":['
            '{"action":"hold_key","target":{"focused":true},"key":"shift","duration_ms":100}]}'
        )
        unsupported = find_unsupported_requirements(request, set())
        self.assertTrue(all(isinstance(item, UnsupportedRequirement) for item in unsupported))
        self.assertEqual(unsupported[0].source_path, "actions[0]")

    def test_low_confidence_refusal_uses_strict_threshold(self):
        def request(confidence=UNSET):
            values = {
                "state_id": "state_synthetic",
                "actions": [{"action": "press", "target": {"ref": "@e1"}}],
            }
            if confidence is not UNSET:
                values["actions"][0]["confidence"] = confidence
            return ActionTransactionRequest.model_validate(values)

        supported = {"computer.act.semantic"}
        for confidence, refused in (
            (UNSET, False),
            (0, True),
            (0.699999, True),
            (0.7, False),
            (0.8, False),
        ):
            with self.subTest(confidence=confidence):
                result = find_unsupported_requirements(
                    request(confidence), supported
                )
                low_confidence = [
                    item
                    for item in result
                    if item.capability == "verification.low_confidence"
                ]
                self.assertEqual(bool(low_confidence), refused)
                if refused:
                    self.assertEqual(
                        low_confidence[0].source_path,
                        "actions[0].confidence",
                    )
        self.assertFalse(
            find_unsupported_requirements(
                request(0),
                supported | {"verification.low_confidence"},
            )
        )
        for threshold in (-0.1, 1.1, float("nan"), float("inf")):
            with self.subTest(threshold=threshold), self.assertRaises(ValueError):
                find_unsupported_requirements(
                    request(),
                    supported,
                    confidence_threshold=threshold,
                )

    def test_re2_validation_and_structural_target_discriminator(self):
        for model, values in (
            (
                TextVerificationCondition,
                {
                    "type": "text",
                    "source": "semantic",
                    "value": "(?P<word>naïve|\U0001f642)+",
                    "match": TextMatch.REGEX,
                },
            ),
            (
                BrowserDomTextCondition,
                {
                    "type": "dom_text",
                    "source": "browser",
                    "selector": "#synthetic",
                    "value": "(?P<word>synthetic)+",
                    "match": BrowserMatch.REGEX,
                },
            ),
        ):
            model(**values)
        for pattern in ("(", "(?=a)", "(?<=a)b", r"(a)\1"):
            with self.subTest(pattern=pattern), self.assertRaises(ValidationError):
                TextVerificationCondition(
                    type="text",
                    source="semantic",
                    value=pattern,
                    match=TextMatch.REGEX,
                )
        with self.assertRaises(ValidationError):
            TextVerificationCondition(
                type="text",
                source="semantic",
                value="a" * 1_025,
                match=TextMatch.REGEX,
            )

        adapter = TypeAdapter(Target)
        for target in (
            {"ref": "@e1"},
            {"point": {"space": "desktop_px", "x": 1, "y": 2}},
            {
                "region": {
                    "space": "desktop_px",
                    "x": 1,
                    "y": 2,
                    "width": 3,
                    "height": 4,
                }
            },
            {"zoom_point": {"zoom_state_id": "state_synthetic", "x": 1, "y": 2}},
            {"focused": True},
            {"root": True},
        ):
            adapter.validate_json(json.dumps(target))
        for target in ({}, {"ref": "@e1", "focused": True}):
            with self.assertRaises(ValidationError):
                adapter.validate_json(json.dumps(target))

    def test_worker_and_adapter_payloads_are_closed_by_operation(self):
        with self.assertRaises(ValidationError):
            AxRequestEnvelope(
                contract_version=1,
                request_id="req_synthetic",
                command=AxCommand.PROBE,
                absolute_deadline_monotonic_ns=1,
                worker_generation=1,
                payload=AxShutdownPayload(reason=AxShutdownReason.RESTART),
            )
        context = build_adapter_context(physical=True)
        precondition = PreconditionCheck(
            kind=PreconditionKind.GEOMETRY,
            phase=PreconditionPhase.UNDER_INPUT_LOCK,
            required=True,
            status=PreconditionStatus.PASSED,
        )
        with self.assertRaises(ValidationError):
            AdapterPointerRequest(
                context=context,
                operation=PointerOperation.MOUSE_UP,
                button="left",
                end_desktop_px={"x": 1, "y": 2},
                preconditions=[precondition],
            )
        AdapterPointerRequest(
            context=context,
            operation=PointerOperation.MOVE,
            end_desktop_px={"x": 1, "y": 2},
            duration_ms=1,
            preconditions=[precondition],
        )
        with self.assertRaises(ValidationError):
            AdapterPointerRequest(
                context=context,
                operation=PointerOperation.MOVE,
                end_desktop_px={"x": 1, "y": 2},
                duration_ms=0,
                click_count=1,
                preconditions=[precondition],
            )
        AdapterKeyboardRequest(
            context=context,
            operation=KeyboardOperation.TYPE_TEXT,
            expected_focus_root_id="root_synthetic",
            text="synthetic",
            interval_ms=0,
            preconditions=[precondition],
        )
        with self.assertRaises(ValidationError):
            AdapterKeyboardRequest(
                context=context,
                operation=KeyboardOperation.TYPE_TEXT,
                expected_focus_root_id="root_synthetic",
                text="synthetic",
                interval_ms=0,
                duration_ms=1,
                preconditions=[precondition],
            )


class CanonicalSerializationTests(unittest.TestCase):
    def test_all_internal_contract_versions_are_required_in_runtime_and_schema(self):
        versioned_models = []
        for module_info in pkgutil.walk_packages(
            contract_package.__path__, contract_package.__name__ + "."
        ):
            module = importlib.import_module(module_info.name)
            for _, model_type in inspect.getmembers(module, inspect.isclass):
                if (
                    issubclass(model_type, StrictModel)
                    and model_type.__module__ == module.__name__
                    and "contract_version" in model_type.model_fields
                ):
                    versioned_models.append(model_type)
        self.assertTrue(versioned_models)
        for model_type in set(versioned_models):
            with self.subTest(model=model_type.__name__):
                self.assertTrue(model_type.model_fields["contract_version"].is_required())
                self.assertIn(
                    "contract_version",
                    model_type.model_json_schema().get("required", []),
                )

    def test_discriminator_runtime_and_schema_validation_are_in_parity(self):
        cases = (
            (TypeAdapter(Action), ACTION_FIXTURES, "action"),
            (TypeAdapter(VerificationCondition), VERIFICATION_FIXTURES, "type"),
        )
        for adapter, fixtures, discriminator in cases:
            schema = adapter.json_schema()
            validator = Draft202012Validator(schema)
            for payload in fixtures:
                with self.subTest(discriminator=discriminator, value=payload[discriminator]):
                    adapter.validate_json(json.dumps(payload))
                    self.assertEqual(list(validator.iter_errors(payload)), [])
                    missing = dict(payload)
                    missing.pop(discriminator)
                    with self.assertRaises(ValidationError):
                        adapter.validate_json(json.dumps(missing))
                    self.assertTrue(list(validator.iter_errors(missing)))
                    if discriminator == "type":
                        missing_source = dict(payload)
                        missing_source.pop("source")
                        with self.assertRaises(ValidationError):
                            adapter.validate_json(json.dumps(missing_source))
                        self.assertTrue(list(validator.iter_errors(missing_source)))

    def test_envelope_ok_is_required_in_runtime_and_schema(self):
        for model_type in (SuccessEnvelope[JsonSafeValue], ErrorEnvelope):
            with self.subTest(model=model_type.__name__):
                self.assertTrue(model_type.model_fields["ok"].is_required())
                self.assertIn("ok", model_type.model_json_schema()["required"])

    def test_bad_internal_versions_never_reach_dispatch_callback(self):
        dispatch = mock.Mock()
        valid = {
            "contract_version": 1,
            "request_id": "req_probe",
            "command": "probe",
            "absolute_deadline_monotonic_ns": 2_000_000_000,
            "worker_generation": 1,
            "payload": {},
        }

        def validate_then_dispatch(payload):
            request = AxRequestEnvelope.model_validate(payload)
            dispatch(request)

        for invalid in ({key: value for key, value in valid.items() if key != "contract_version"}, valid | {"contract_version": 2}):
            with self.assertRaises(ValidationError):
                validate_then_dispatch(invalid)
        dispatch.assert_not_called()

    def test_manifest_golden_corpus_covers_actual_union_variants(self):
        from computer_controller.scripts.generate_contract_corpus import corpus

        fixture_root = (
            COMPUTER_INTERACTION_ROOT
            / "tests"
            / "fixtures"
            / "contracts"
            / "v1"
            / "golden"
            / "manifest"
        )
        manifest = json.loads(
            (fixture_root / "manifest.json").read_text(encoding="utf-8")
        )["fixtures"]
        action_tags = set(
            TypeAdapter(Action).json_schema()["discriminator"]["mapping"]
        )
        verification_tags = set(
            TypeAdapter(VerificationCondition).json_schema()["discriminator"][
                "mapping"
            ]
        )
        self.assertEqual(set(manifest["action"]), action_tags)
        self.assertEqual(set(manifest["target"]), set(_TARGET_KEYS))
        self.assertEqual(set(manifest["verification"]), verification_tags)
        self.assertEqual(set(manifest["worker_request"]), {item.value for item in AxCommand})
        self.assertEqual(set(manifest["worker_success"]), {item.value for item in AxCommand})
        self.assertEqual(
            set(manifest["browser_request"]),
            {item.value for item in BrowserAdapterOperation},
        )
        self.assertEqual(
            set(manifest["browser_success"]),
            {item.value for item in BrowserAdapterOperation},
        )
        self.assertEqual(
            set(manifest["platform_adapter_result"]),
            {item.value for item in adapter_contracts.AdapterMethod},
        )
        self.assertEqual(
            set(manifest["outcome"]),
            set(
                TypeAdapter(IdempotencyReserveResult)
                .json_schema()["discriminator"]["mapping"]
            ),
        )
        self.assertEqual(
            set(manifest["semantic_observe_data"]),
            {"retained", "export"},
        )
        self.assertEqual(
            set(manifest["image_payload"]),
            set(
                TypeAdapter(ImageOrArtifactPayload)
                .json_schema()["discriminator"]["mapping"]
            ),
        )
        public_success_types = {
            "accessibility_capabilities": AccessibilityCapabilitiesData,
            "accessibility_diagnostics": AccessibilityDiagnosticsData,
            "action_transaction": ActionTransactionData,
            "input_config": InputConfigData,
            "live": LiveData,
            "ready": ReadyData,
            "roots": RootListData,
            "screen_geometry": ScreenGeometryData,
            "semantic_expand": SemanticExpandData,
            "semantic_inspect": SemanticInspectData,
            "semantic_observe": RetainedSemanticObserveData,
            "semantic_read_text": SemanticReadTextData,
            "semantic_search": SemanticSearchData,
            "valid_keys": ValidKeysData,
            "visual_capabilities": VisualCapabilitiesData,
            "visual_capture": VisualCaptureData,
        }
        self.assertEqual(set(manifest["public_success"]), set(public_success_types))
        self.assertEqual(set(manifest["error"]), {item.value for item in ErrorCode})

        adapters = {
            "action": TypeAdapter(Action),
            "target": TypeAdapter(Target),
            "verification": TypeAdapter(VerificationCondition),
            "worker_request": TypeAdapter(AxRequestEnvelope),
            "worker_success": TypeAdapter(AxResponseEnvelope),
            "worker_error": TypeAdapter(AxResponseEnvelope),
            "browser_request": TypeAdapter(BrowserAdapterRequest),
            "browser_success": TypeAdapter(BrowserAdapterResponse),
            "browser_error": TypeAdapter(BrowserAdapterResponse),
            "error": TypeAdapter(ErrorEnvelope),
            "outcome": TypeAdapter(IdempotencyReserveResult),
            "semantic_observe_data": TypeAdapter(SemanticObserveData),
            "image_payload": TypeAdapter(ImageOrArtifactPayload),
        }
        expected = corpus()
        platform_result_types = {
            "capture_visual": adapter_contracts.AdapterCaptureResult,
            "get_screen_geometry": adapter_contracts.AdapterGeometryResult,
            "get_system_cursor_position": adapter_contracts.AdapterCursorResult,
            "preflight_visual": adapter_contracts.AdapterVisualPreflightResult,
            "enumerate_roots": adapter_contracts.AdapterEnumerateRootsResult,
            "observe_semantic": adapter_contracts.AdapterSemanticObserveResult,
            "resolve_semantic_target": adapter_contracts.AdapterSemanticResolveResult,
            "dispatch_semantic": adapter_contracts.AdapterSemanticDispatchResult,
            "dispatch_visual_pointer": adapter_contracts.AdapterDispatchResult,
            "dispatch_visual_keyboard": adapter_contracts.AdapterKeyboardResult,
            "read_dispatch_evidence": adapter_contracts.AdapterReadEvidenceResult,
            "release_held_input": adapter_contracts.AdapterReleaseInputResult,
            "manage_window": adapter_contracts.AdapterWindowResult,
        }
        public_success_adapters = {
            name: TypeAdapter(SuccessEnvelope[model_type])
            for name, model_type in public_success_types.items()
        }
        for category, variants in manifest.items():
            for variant, filename in variants.items():
                with self.subTest(category=category, variant=variant):
                    source = (fixture_root / filename).read_text(
                        encoding="utf-8"
                    )
                    if category == "platform_adapter_result":
                        platform_result_types[variant].model_validate_json(source)
                    elif category == "public_success":
                        public_success_adapters[variant].validate_json(source)
                    else:
                        adapters[category].validate_json(source)
                    self.assertEqual(json.loads(source), expected[category][variant])

    def test_manifest_invalid_corpus_is_stable_and_rejected(self):
        from computer_controller.scripts.generate_contract_corpus import (
            invalid_corpus,
        )

        fixture_root = (
            COMPUTER_INTERACTION_ROOT
            / "tests"
            / "fixtures"
            / "contracts"
            / "v1"
            / "invalid"
            / "manifest"
        )
        manifest = json.loads(
            (fixture_root / "manifest.json").read_text(encoding="utf-8")
        )["fixtures"]
        expected = invalid_corpus()
        self.assertEqual(set(manifest), set(expected))
        adapters = {
            "action": TypeAdapter(Action),
            "verification": TypeAdapter(VerificationCondition),
            "transaction": TypeAdapter(ActionTransactionRequest),
            "adapter_pointer": TypeAdapter(AdapterPointerRequest),
            "adapter_keyboard": TypeAdapter(AdapterKeyboardRequest),
            "semantic_state": TypeAdapter(SemanticStateSummary),
            "error": TypeAdapter(ErrorObject),
            "success_envelope": TypeAdapter(SuccessEnvelope[JsonSafeValue]),
            "error_envelope": TypeAdapter(ErrorEnvelope),
            "worker_request": TypeAdapter(AxRequestEnvelope),
        }
        for name, metadata in manifest.items():
            with self.subTest(invalid=name):
                source = (fixture_root / metadata["file"]).read_text(
                    encoding="utf-8"
                )
                expected_model, expected_payload = expected[name]
                self.assertEqual(metadata["model"], expected_model)
                self.assertEqual(
                    source,
                    json.dumps(expected_payload, indent=2, sort_keys=True)
                    + "\n",
                )
                with self.assertRaises(ValidationError):
                    adapters[metadata["model"]].validate_json(source)

    def test_golden_and_invalid_corpus(self):
        fixtures = (
            COMPUTER_INTERACTION_ROOT
            / "tests"
            / "fixtures"
            / "contracts"
            / "v1"
        )
        golden = json.loads(
            (fixtures / "golden" / "click-action.json").read_text(encoding="utf-8")
        )
        model = TypeAdapter(Action).validate_json(json.dumps(golden))
        self.assertEqual(model.to_wire(), golden)
        invalid = (
            fixtures / "invalid" / "multiple-target-keys.json"
        ).read_text(encoding="utf-8")
        with self.assertRaises(ValidationError):
            TypeAdapter(Action).validate_json(invalid)

        golden_models = {
            "adapter-dispatch-result.json": AdapterDispatchResult,
            "inline-payload.json": InlinePayload,
            "invalid-request-error.json": ErrorObject,
            "worker-probe-request.json": AxRequestEnvelope,
        }
        for name, model_type in golden_models.items():
            source = (fixtures / "golden" / name).read_text(
                encoding="utf-8"
            )
            with self.subTest(golden=name):
                model = model_type.model_validate_json(source)
                self.assertEqual(
                    model_type.model_validate_json(
                        json.dumps(model.to_wire())
                    ),
                    model,
                )

        invalid_models = {
            "duplicate-scopes.json": AuthContext,
            "inline-digest-mismatch.json": InlinePayload,
        }
        for name, model_type in invalid_models.items():
            source = (fixtures / "invalid" / name).read_text(
                encoding="utf-8"
            )
            with self.subTest(invalid=name), self.assertRaises(
                ValidationError
            ):
                model_type.model_validate_json(source)

    def test_defaults_and_object_key_order_are_normalized(self):
        implicit = ClickAction(action="click", target=SemanticRefTarget(ref="@e1"))
        explicit = ClickAction(
            action="click",
            target=SemanticRefTarget(ref="@e1"),
            count=1,
            interval_ms=100,
        )
        self.assertEqual(
            canonical_request_bytes(implicit),
            canonical_request_bytes(explicit),
        )
        first = ErrorObject(
            code=ErrorCode.INVALID_TARGET,
            message="synthetic",
            retryable=False,
            details={"target_kind": "semantic", "reason": "synthetic"},
        )
        second = ErrorObject(
            code=ErrorCode.INVALID_TARGET,
            message="synthetic",
            retryable=False,
            details={"reason": "synthetic", "target_kind": "semantic"},
        )
        self.assertEqual(canonical_request_hash(first), canonical_request_hash(second))

    def test_array_order_is_preserved_but_declared_sets_are_sorted(self):
        first = ActionTransactionRequest(
            state_id="state_synthetic",
            actions=[
                ClickAction(action="click", target=SemanticRefTarget(ref="@e1")),
                PressAction(action="press", target=SemanticRefTarget(ref="@e2")),
            ],
        )
        second = ActionTransactionRequest(
            state_id="state_synthetic",
            actions=list(reversed(first.actions)),
        )
        self.assertNotEqual(canonical_request_hash(first), canonical_request_hash(second))
        caps_a = AdapterCapabilities(
            methods=[AdapterMethod.CAPTURE_VISUAL, AdapterMethod.ENUMERATE_ROOTS],
            rounding_rule=RoundingRule.FLOOR,
            platform_details={"synthetic": True},
        )
        caps_b = AdapterCapabilities(
            methods=[AdapterMethod.ENUMERATE_ROOTS, AdapterMethod.CAPTURE_VISUAL],
            rounding_rule=RoundingRule.FLOOR,
            platform_details={"synthetic": True},
        )
        self.assertEqual(canonical_request_hash(caps_a), canonical_request_hash(caps_b))

    def test_arbitrary_objects_are_rejected(self):
        with self.assertRaises(TypeError):
            canonical_request_bytes(object())


class ProtocolAndFixtureTests(unittest.TestCase):
    def test_recording_fakes_implement_every_runtime_protocol(self):
        pairs = [
            (RecordingRootRegistry(), RootRegistry),
            (RecordingSemanticStateStore(), SemanticStateStore),
            (RecordingVisualStateStore(), VisualStateStore),
            (RecordingResourceScheduler(), ResourceScheduler),
            (RecordingReconciler(), Reconciler),
            (RecordingCoordinator(), Coordinator),
            (RecordingIdempotencyStore(), IdempotencyStore),
            (RecordingVisualAdapter(), VisualAdapter),
            (RecordingSemanticWorkerClient(), SemanticWorkerClient),
            (RecordingAuditSink(), AuditSink),
            (RecordingCapabilityAggregator(), CapabilityAggregator),
            (ManualClock(), Clock),
            (ManualCancellation(), Cancellation),
        ]
        for fake, protocol in pairs:
            with self.subTest(protocol=protocol.__name__):
                self.assertIsInstance(fake, protocol)

    def test_recording_fake_deep_copies_calls_and_results(self):
        fake = RecordingFake(run={"items": [1]})
        argument = {"items": [1]}
        result = fake._invoke("run", argument)
        argument["items"].append(2)
        result["items"].append(2)
        self.assertEqual(fake.calls[0].args[0], {"items": [1]})
        self.assertEqual(fake.responses["run"], {"items": [1]})

    def test_synthetic_state_builders_contain_no_native_handles_or_real_text(self):
        wire = json.dumps(
            [build_semantic_state().to_wire(), build_visual_state().to_wire()],
            sort_keys=True,
        ).lower()
        for forbidden in ("bearer ", "/users/", "password", "native_handle"):
            self.assertNotIn(forbidden, wire)

    def test_every_contract_model_builds_json_schema_without_warnings(self):
        classes = {}
        for info in pkgutil.walk_packages(
            contract_package.__path__,
            f"{contract_package.__name__}.",
        ):
            if ".testing" in info.name:
                continue
            module = importlib.import_module(info.name)
            for _, value in inspect.getmembers(module, inspect.isclass):
                if value is StrictModel:
                    continue
                if (
                    issubclass(value, StrictModel)
                    and value.__module__.startswith(contract_package.__name__)
                ):
                    classes[
                        f"{value.__module__}.{value.__qualname__}"
                    ] = value
        self.assertGreaterEqual(len(classes), 260)
        for name, model in classes.items():
            with self.subTest(model=name), warnings.catch_warnings():
                warnings.simplefilter("error")
                model.model_json_schema()


class ImportCycleTests(unittest.TestCase):
    def test_contract_package_imports_in_clean_subprocess(self):
        environment = os.environ.copy()
        environment["PYTHONPATH"] = str(REPO_ROOT)
        result = subprocess.run(
            [
                sys.executable,
                "-c",
                "import computer_controller.contracts; "
                "import computer_controller.contracts.protocols; "
                "import computer_controller.contracts.testing",
            ],
            cwd=REPO_ROOT,
            env=environment,
            capture_output=True,
            text=True,
            timeout=30,
        )
        self.assertEqual(result.returncode, 0, result.stderr)


if __name__ == "__main__":
    unittest.main()
