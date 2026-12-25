"""Generate the manifest-driven stable JSON union corpus."""

from __future__ import annotations

import hashlib
import json
from pathlib import Path

from computer_controller.tests.test_contract_verification import (
    ACTION_FIXTURES,
    VERIFICATION_FIXTURES,
)
from computer_controller.tests.test_p1_01_p1_02_consistency import (
    DETAIL_EXAMPLES,
)


OUTPUT = (
    Path(__file__).resolve().parents[1]
    / "tests"
    / "fixtures"
    / "contracts"
    / "v1"
    / "golden"
    / "manifest"
)
INVALID_OUTPUT = OUTPUT.parents[1] / "invalid" / "manifest"


TARGET_FIXTURES = {
    "ref": {"ref": "@e1"},
    "point": {"point": {"space": "desktop_px", "x": 1, "y": 2}},
    "region": {
        "region": {
            "space": "desktop_px",
            "x": 1,
            "y": 2,
            "width": 3,
            "height": 4,
        }
    },
    "zoom_point": {
        "zoom_point": {
            "zoom_state_id": "state_synthetic",
            "x": 1,
            "y": 2,
        }
    },
    "focused": {"focused": True},
    "root": {"root": True},
}


ROOT = {
    "provider": "synthetic",
    "provider_generation": 1,
    "provider_identity": "provider-root-synthetic",
    "native_surface_identity": "surface-synthetic",
}
OWNER = {
    "look_id": "look_synthetic",
    "owner_slot_id": 0,
    "owner_worker_generation": 1,
    "provider_generation": 1,
    "root_id": "root_synthetic",
    "root_generation": 1,
    "resource_epoch": 0,
}
ELEMENT = {
    "look_id": "look_synthetic",
    "native_element_token": "element-synthetic",
    "provider_node_identity": "node-synthetic",
}
SEMANTIC_FIELD_ABSENT = {"status": "not_collected"}
NORMALIZED_NODE = {
    "provider_node_identity": "node-synthetic",
    "role": "button",
    "name": {"status": "present", "value": "synthetic"},
    "description": SEMANTIC_FIELD_ABSENT,
    "value": SEMANTIC_FIELD_ABSENT,
    "text": SEMANTIC_FIELD_ABSENT,
    "states": [],
    "actions": ["press"],
    "child_indices": [],
    "protected": False,
}


WORKER_PAYLOADS = {
    "probe": {},
    "enumerate_roots": {
        "provider": "synthetic",
        "include_transient": False,
    },
    "observe_semantic": {
        "root": ROOT,
        "view": "actionable",
        "roles": [],
        "states": [],
        "retain_look": True,
        "max_nodes": 100,
        "max_depth": 10,
        "name_limit": 256,
        "description_limit": 256,
        "value_limit": 256,
        "context_name_limit": 256,
    },
    "expand_live": {
        "owner": OWNER,
        "element": ELEMENT,
        "depth": 1,
        "max_nodes": 10,
    },
    "inspect_live": {
        "owner": OWNER,
        "element": ELEMENT,
        "fields": ["name"],
    },
    "read_text_live": {
        "owner": OWNER,
        "element": ELEMENT,
        "offset": 0,
        "length": 9,
    },
    "resolve_target": {
        "owner": OWNER,
        "element": ELEMENT,
        "required_action": "press",
        "allow_safe_reresolution": True,
    },
    "dispatch_semantic": {
        "transaction_id": "txn_synthetic",
        "action_index": 0,
        "owner": OWNER,
        "element": ELEMENT,
        "action": {"action": "press", "target": {"ref": "@e1"}},
    },
    "release_look": {"owner": OWNER},
    "shutdown": {"reason": "service_shutdown"},
}


TREE_RESULT = {
    "nodes": [],
    "root_indices": [],
    "truncated": False,
    "frontier_indices": [],
}
WORKER_RESULTS = {
    "probe": {"provider": "synthetic", "ready": True, "capabilities": []},
    "enumerate_roots": {"provider_generation": 1, "roots": []},
    "observe_semantic": TREE_RESULT,
    "expand_live": TREE_RESULT,
    "inspect_live": {"node": NORMALIZED_NODE, "field_status": {}},
    "read_text_live": {
        "text": {"status": "present", "value": "synthetic"},
        "offset": 0,
        "next_offset": 9,
        "complete": True,
    },
    "resolve_target": {
        "resolved": True,
        "element": ELEMENT,
        "advertised_actions": ["press"],
        "reresolved": False,
    },
    "dispatch_semantic": {
        "path_name": "synthetic",
        "provider_operation": "press",
        "call_started": True,
        "call_returned": True,
        "provider_accepted": True,
        "cleanup_status": "not_needed",
    },
    "release_look": {"released": True, "already_absent": False},
    "shutdown": {"acknowledged": True},
}


BROWSER_BINDING = {
    "browser_session_id": "browser-session",
    "target_id": "browser-target",
    "target_generation": 1,
    "principal_hash": "0" * 16,
}
BROWSER_PAYLOADS = {
    "describe_target": {"include_url": True},
    "observe_semantic": {"max_nodes": 100, "max_depth": 10, "roles": []},
    "capture_visual": {"media_type": "image/png"},
    "dispatch_dom_action": {
        "transaction_id": "txn_synthetic",
        "action_index": 0,
        "provider_node_identity": "node-synthetic",
        "action": {"action": "press", "target": {"ref": "@e1"}},
    },
    "evaluate_javascript": {
        "transaction_id": "txn_synthetic",
        "action_index": 0,
        "script": "1+1",
        "await_promise": True,
        "result_limit_bytes": 1_024,
        "timeout_ms": 1_000,
    },
    "verify_condition": {
        "condition": {
            "type": "dom_exists",
            "source": "browser",
            "selector": "#synthetic",
            "exists": True,
        }
    },
}
GEOMETRY = {
    "image_width_px": 1,
    "image_height_px": 1,
    "capture_origin_desktop_px": {"x": 0, "y": 0},
    "capture_bounds_desktop_px": {"x": 0, "y": 0, "width": 1, "height": 1},
    "display_scale": 1.0,
    "capture_to_desktop_transform": {
        "a": 1.0,
        "b": 0.0,
        "c": 0.0,
        "d": 1.0,
        "tx": 0.0,
        "ty": 0.0,
    },
    "rounding_rule": "nearest_half_away_from_zero",
}
CAPTURE_RESULT = {
    "backend": "synthetic",
    "image_bytes": "iVBORw0KGgr/",
    "media_type": "image/png",
    "geometry": GEOMETRY,
    "cursor": {
        "system_cursor_included": True,
        "composition_confirmed": True,
    },
    "captured_at": "2026-01-01T00:00:00.000Z",
}
DISPATCH_RESULT = {
    "path_name": "synthetic",
    "call_started": True,
    "call_returned": True,
    "provider_accepted": True,
    "cleanup_status": "not_needed",
    "emitted_event_count": 0,
    "emitted_events": [],
    "emitted_events_truncated": False,
    "system_pointer_moved": False,
}
PLATFORM_RESULTS = {
    "capture_visual": CAPTURE_RESULT,
    "get_screen_geometry": {
        "screen": {
            "coordinate_unit": "desktop_px",
            "virtual_screen_bounds_desktop_px": {
                "x": 0,
                "y": 0,
                "width": 1,
                "height": 1,
            },
            "displays": [
                {
                    "display_id": "display-synthetic",
                    "bounds_desktop_px": {
                        "x": 0,
                        "y": 0,
                        "width": 1,
                        "height": 1,
                    },
                    "scale": 1.0,
                    "primary": True,
                }
            ],
        }
    },
    "get_system_cursor_position": {
        "position_desktop_px": {"x": 0, "y": 0},
        "observed_at": "2026-01-01T00:00:00.000Z",
    },
    "preflight_visual": {
        "facts": {
            "kind": "pointer",
            "root_exists": True,
            "root_visible": True,
            "root_minimized": False,
            "current_bounds": {
                "x": 0.0,
                "y": 0.0,
                "width": 1.0,
                "height": 1.0,
            },
            "points": [
                {
                    "desktop_point": {"x": 0, "y": 0},
                    "inside_root": True,
                    "hit_root_id": "root_synthetic",
                    "occluded": False,
                }
            ],
            "observed_at": "2026-01-01T00:00:00.000Z",
        }
    },
    "enumerate_roots": {"provider_generation": 1, "roots": []},
    "observe_semantic": {"tree": TREE_RESULT},
    "resolve_semantic_target": {
        "target": {
            "resolved": True,
            "element": ELEMENT,
            "advertised_actions": ["press"],
            "reresolved": False,
        }
    },
    "dispatch_semantic": {
        "dispatch": {
            "path_name": "synthetic",
            "provider_operation": "press",
            "call_started": True,
            "call_returned": True,
            "provider_accepted": True,
            "cleanup_status": "not_needed",
        }
    },
    "dispatch_visual_pointer": DISPATCH_RESULT,
    "dispatch_visual_keyboard": DISPATCH_RESULT
    | {
        "normalized_keys": [],
        "focus_owner_precheck_passed": True,
        "released_keys": [],
    },
    "read_dispatch_evidence": {
        "provider_accepted": True,
        "readback": {},
        "evidence": [],
        "observed_at": "2026-01-01T00:00:00.000Z",
    },
    "release_held_input": {
        "cleanup": {
            "status": "not_needed",
            "released_buttons": [],
            "released_keys": [],
            "attempted": False,
        }
    },
    "manage_window": {
        "dispatch": DISPATCH_RESULT,
        "observed": False,
    },
}
STORED_RESPONSE = {
    "http_status": 200,
    "content_type": "application/json",
    "body_utf8": "{}",
    "encoded_bytes": 2,
    "sha256": hashlib.sha256(b"{}").hexdigest(),
}
IDEMPOTENCY_OUTCOMES = {
    "new": {
        "outcome": "new",
        "record": {
            "contract_version": 1,
            "principal_hash": "0" * 16,
            "route": "/actions",
            "idempotency_key": "idem_synthetic",
            "canonical_request_hash": "0" * 64,
            "service_instance_id": "svc_synthetic",
            "reservation_id": "reservation_synthetic",
            "status": "reserved",
            "created_at": "2026-01-01T00:00:00.000Z",
            "expires_at": "2026-01-01T00:01:00.000Z",
        },
    },
    "join": {
        "outcome": "join",
        "reservation_id": "reservation_synthetic",
    },
    "replay": {"outcome": "replay", "response": STORED_RESPONSE},
    "conflict": {
        "outcome": "conflict",
        "error": {
            "code": "invalid_request",
            "message": "synthetic",
            "retryable": False,
            "details": {"reason": "synthetic"},
        },
    },
}
ADAPTER_CONTEXT = {
    "contract_version": 1,
    "request_id": "req_synthetic",
    "absolute_deadline_monotonic_ns": 2_000_000_000,
    "platform": "linux",
    "provider": "synthetic",
    "lease_id": "lease_synthetic",
    "physical_input_token_id": "pit_synthetic",
}
PRECONDITIONS = [
    {
        "kind": "geometry",
        "phase": "under_input_lock",
        "required": True,
        "status": "passed",
    }
]


def invalid_corpus() -> dict[str, tuple[str, dict[str, object]]]:
    base_action = {"action": "press", "target": {"ref": "@e1"}}
    semantic_state = {
        "header": {
            "state_id": "state_synthetic",
            "lane": "semantic",
            "root_id": "root_synthetic",
            "root_generation": 1,
            "resource_key": "window:synthetic:1",
            "resource_epoch": 0,
            "created_at": "2026-01-01T00:00:00.000Z",
            "expires_at": "2026-01-01T00:00:30.000Z",
            "service_instance_id": "svc_synthetic",
        },
        "view": "actionable",
        "outline": [],
        "counts": {
            "retained_nodes": 0,
            "returned_nodes": 0,
            "filtered_nodes": 0,
            "truncated_nodes": 0,
        },
        "truncation": {"truncated": False, "frontier_refs": []},
        "retained": True,
    }
    return {
        "action-unknown-field": (
            "action",
            base_action | {"unknown": True},
        ),
        "action-missing-discriminator": (
            "action",
            {"target": {"ref": "@e1"}},
        ),
        "action-invalid-discriminator": (
            "action",
            {"action": "unknown", "target": {"ref": "@e1"}},
        ),
        "action-multiple-target-keys": (
            "action",
            {
                "action": "click",
                "target": {"ref": "@e1", "focused": True},
            },
        ),
        "action-null-confidence": (
            "action",
            base_action | {"confidence": None},
        ),
        "action-count-out-of-bounds": (
            "action",
            {"action": "click", "target": {"ref": "@e1"}, "count": 4},
        ),
        "action-nan-confidence": (
            "action",
            base_action | {"confidence": float("nan")},
        ),
        "action-infinite-coordinate": (
            "action",
            {
                "action": "move_pointer",
                "target": {
                    "point": {
                        "space": "desktop_px",
                        "x": float("inf"),
                        "y": 0,
                    }
                },
            },
        ),
        "verification-wrong-lane": (
            "verification",
            {"type": "text", "source": "visual", "value": "synthetic"},
        ),
        "verification-missing-discriminator": (
            "verification",
            {"source": "semantic", "value": "synthetic"},
        ),
        "verification-missing-source": (
            "verification",
            {"type": "text", "value": "synthetic"},
        ),
        "verification-malformed-re2": (
            "verification",
            {
                "type": "text",
                "source": "semantic",
                "value": "(?=synthetic)",
                "match": "regex",
            },
        ),
        "transaction-mixed-expectation": (
            "transaction",
            {
                "state_id": "state_synthetic",
                "actions": [
                    base_action
                    | {
                        "expect": {
                            "all": [
                                {
                                    "type": "root",
                                    "source": "semantic",
                                    "exists": True,
                                }
                            ]
                        }
                    }
                ],
                "expect": {
                    "all": [
                        {
                            "type": "root",
                            "source": "semantic",
                            "exists": True,
                        }
                    ]
                },
            },
        ),
        "semantic-invalid-timestamp": (
            "semantic_state",
            semantic_state
            | {
                "header": semantic_state["header"]
                | {"created_at": "2026-01-01T00:00:00Z"}
            },
        ),
        "semantic-malformed-id": (
            "semantic_state",
            semantic_state
            | {
                "header": semantic_state["header"] | {"state_id": ""}
            },
        ),
        "semantic-xml-media-mismatch": (
            "semantic_state",
            semantic_state
            | {
                "osworld_xml": {
                    "disposition": "artifact",
                    "artifact_id": "artifact_synthetic",
                    "kind": "osworld_xml",
                    "media_type": "image/png",
                    "decoded_bytes": 1,
                    "sha256": "0" * 64,
                    "expires_at": "2026-01-01T00:00:30.000Z",
                }
            },
        ),
        "adapter-move-click-count": (
            "adapter_pointer",
            {
                "context": ADAPTER_CONTEXT,
                "operation": "move",
                "end_desktop_px": {"x": 1, "y": 2},
                "duration_ms": 0,
                "click_count": 1,
                "preconditions": PRECONDITIONS,
            },
        ),
        "adapter-type-text-duration": (
            "adapter_keyboard",
            {
                "context": ADAPTER_CONTEXT,
                "operation": "type_text",
                "expected_focus_root_id": "root_synthetic",
                "text": "synthetic",
                "interval_ms": 0,
                "duration_ms": 1,
                "preconditions": PRECONDITIONS,
            },
        ),
        "error-mismatched-details": (
            "error",
            {
                "code": "invalid_request",
                "message": "synthetic",
                "retryable": False,
                "details": {},
            },
        ),
        "success-envelope-missing-ok": (
            "success_envelope",
            {
                "request_id": "req_synthetic",
                "data": {},
                "warnings": [],
            },
        ),
        "error-envelope-missing-ok": (
            "error_envelope",
            {
                "request_id": "req_synthetic",
                "error": {
                    "code": "authentication_required",
                    "message": "synthetic",
                    "retryable": False,
                    "details": {},
                },
            },
        ),
        "worker-request-missing-contract-version": (
            "worker_request",
            {
                "request_id": "req_probe",
                "command": "probe",
                "absolute_deadline_monotonic_ns": 2_000_000_000,
                "worker_generation": 1,
                "payload": WORKER_PAYLOADS["probe"],
            },
        ),
        "worker-request-wrong-contract-version": (
            "worker_request",
            {
                "contract_version": 2,
                "request_id": "req_probe",
                "command": "probe",
                "absolute_deadline_monotonic_ns": 2_000_000_000,
                "worker_generation": 1,
                "payload": WORKER_PAYLOADS["probe"],
            },
        ),
    }
BROWSER_RESULTS = {
    "describe_target": {
        "binding": BROWSER_BINDING,
        "active": True,
        "capabilities": [],
    },
    "observe_semantic": {"tree": TREE_RESULT},
    "capture_visual": {"capture": CAPTURE_RESULT},
    "dispatch_dom_action": {
        "path_name": "synthetic",
        "provider_accepted": True,
        "page_evidence": [],
    },
    "evaluate_javascript": {
        "serialized_type": "number",
        "value_json_utf8": "2",
        "encoded_bytes": 1,
        "truncated": False,
        "redacted_in_telemetry": True,
    },
    "verify_condition": {"satisfied": True, "evidence": []},
}


def _worker_request(command: str) -> dict[str, object]:
    return {
        "contract_version": 1,
        "request_id": f"req_{command}",
        "command": command,
        "absolute_deadline_monotonic_ns": 2_000_000_000,
        "worker_generation": 1,
        "payload": WORKER_PAYLOADS[command],
    }


def _worker_success(command: str) -> dict[str, object]:
    dispatch = command == "dispatch_semantic"
    return {
        "contract_version": 1,
        "request_id": f"req_{command}",
        "command": command,
        "ok": True,
        "worker_generation": 1,
        "data": WORKER_RESULTS[command],
        "native_call_started": dispatch,
        "native_call_completed": dispatch,
    }


def _browser_request(operation: str) -> dict[str, object]:
    return {
        "contract_version": 1,
        "request_id": f"req_browser_{operation}",
        "operation": operation,
        "binding": BROWSER_BINDING,
        "absolute_deadline_monotonic_ns": 2_000_000_000,
        "payload": BROWSER_PAYLOADS[operation],
        "delegated_scopes": ["computer:read"],
    }


def _browser_success(operation: str) -> dict[str, object]:
    return {
        "contract_version": 1,
        "request_id": f"req_browser_{operation}",
        "operation": operation,
        "ok": True,
        "target_generation": 1,
        "protocol_call_started": True,
        "protocol_call_returned": True,
        "protocol_accepted": True,
        "data": BROWSER_RESULTS[operation],
    }


def _semantic_observe_data_variants() -> dict[str, dict[str, object]]:
    from computer_controller.contracts.states import (
        ExportSemanticObserveData,
        RetainedSemanticObserveData,
        SemanticExportSummary,
    )
    from computer_controller.contracts.testing.builders import (
        build_semantic_state,
    )

    state = build_semantic_state()
    variants = {
        "retained": RetainedSemanticObserveData(retained=True, state=state),
        "export": ExportSemanticObserveData(
            retained=False,
            export=SemanticExportSummary(
                observation_id=state.header.state_id,
                lane="semantic",
                root_id=state.header.root_id,
                root_generation=state.header.root_generation,
                created_at=state.header.created_at,
                view=state.view,
                outline=[],
                counts=state.counts,
                truncation=state.truncation,
                retained=False,
            ),
        ),
    }
    return {name: value.to_wire() for name, value in variants.items()}


def _image_payload_variants() -> dict[str, dict[str, object]]:
    from computer_controller.contracts.states import (
        ArtifactKind,
        ArtifactPayload,
    )
    from computer_controller.contracts.testing.builders import (
        build_visual_state,
        synthetic_timestamp,
    )

    payload = b"synthetic-image"
    inline = build_visual_state().image
    artifact = ArtifactPayload(
        disposition="artifact",
        artifact_id="artifact_synthetic",
        kind=ArtifactKind.SCREENSHOT,
        media_type="image/png",
        decoded_bytes=len(payload),
        sha256=hashlib.sha256(payload).hexdigest(),
        expires_at=synthetic_timestamp(30),
    )
    return {
        "inline": inline.to_wire(),
        "artifact": artifact.to_wire(),
    }


def _public_successes() -> dict[str, dict[str, object]]:
    from computer_controller.contracts.envelopes import SuccessEnvelope
    from computer_controller.contracts.health import (
        AccessibilityCapabilitiesData,
        AccessibilityDiagnosticsData,
        ComponentStatus,
        HealthComponent,
        InputConfigData,
        KeyDescriptor,
        LiveData,
        PhysicalInputLockData,
        ProtectedFieldPolicy,
        ReadyData,
        ValidKeysData,
        VisualCapabilitiesData,
        WorkerSlotStatus,
        WorkerState,
    )
    from computer_controller.contracts.outcomes import (
        ActionTransactionData,
        ResourceEpochTransition,
    )
    from computer_controller.contracts.roots import RootListData
    from computer_controller.contracts.scalars import (
        CoordinateSpace,
        IntRect,
        Lane,
        LeaseMode,
        RootKind,
        RoundingRule,
    )
    from computer_controller.contracts.states import (
        DisplayGeometry,
        PageInfo,
        ProtectedFieldState,
        RetainedSemanticObserveData,
        ScreenGeometryData,
        SemanticExpandData,
        SemanticFieldBoundedText4096,
        SemanticFieldBoundedText65536,
        SemanticFieldJsonSafeScalar,
        SemanticInspectData,
        SemanticNode,
        SemanticReadTextData,
        SemanticActionName,
        SemanticSearchData,
        VisualCaptureData,
    )
    from computer_controller.contracts.testing.builders import (
        build_outcome,
        build_root,
        build_semantic_state,
        build_visual_state,
        synthetic_timestamp,
    )

    worker = WorkerSlotStatus(
        slot_id=0,
        worker_generation=1,
        provider="synthetic",
        ready=True,
        state=WorkerState.READY,
        queue_depth=0,
        restart_count=0,
    )
    node = SemanticNode(
        ref="@e1",
        depth=0,
        role="button",
        name=SemanticFieldBoundedText4096(
            status=ProtectedFieldState.PRESENT,
            value="synthetic",
        ),
        description=SemanticFieldBoundedText65536(
            status=ProtectedFieldState.NOT_COLLECTED,
        ),
        value=SemanticFieldJsonSafeScalar(
            status=ProtectedFieldState.NOT_COLLECTED
        ),
        text=SemanticFieldBoundedText65536(
            status=ProtectedFieldState.NOT_COLLECTED,
        ),
        states=["enabled"],
        actions=[SemanticActionName.PRESS],
        child_count=0,
        returned_child_refs=[],
        has_retained_children=False,
        protected=False,
    )
    semantic_state = build_semantic_state()
    visual_state = build_visual_state()
    timestamp = synthetic_timestamp()
    screen = ScreenGeometryData(
        coordinate_unit="desktop_px",
        virtual_screen_bounds_desktop_px=IntRect(
            x=0, y=0, width=100, height=100
        ),
        displays=[
            DisplayGeometry(
                display_id="display-synthetic",
                bounds_desktop_px=IntRect(
                    x=0, y=0, width=100, height=100
                ),
                scale=1,
                primary=True,
            )
        ],
    )
    data: dict[str, object] = {
        "live": LiveData(
            status="live",
            service_instance_id="svc_synthetic",
            started_at=timestamp,
            process_uptime_ms=1,
        ),
        "ready": ReadyData(
            ready=True,
            service_instance_id="svc_synthetic",
            checked_at=timestamp,
            components=[
                HealthComponent(
                    name="synthetic",
                    status=ComponentStatus.READY,
                    checked_at=timestamp,
                )
            ],
            cleanup_unknown=False,
        ),
        "accessibility_capabilities": AccessibilityCapabilitiesData(
            platform="synthetic",
            providers=["synthetic"],
            semantic_observe=True,
            semantic_actions=[SemanticActionName.PRESS],
            max_retained_nodes=1,
            max_depth=1,
            max_progressive_page_nodes=1,
            semantic_state_ttl_ms=1,
            semantic_state_byte_limit=1,
            configured_worker_count=1,
            live_worker_count=1,
            ready_worker_count=1,
            worker_slots=[worker],
            osworld_xml_supported=False,
            protected_field_policy=ProtectedFieldPolicy.REDACT,
        ),
        "visual_capabilities": VisualCapabilitiesData(
            capture_backends=["synthetic"],
            input_pointer_backends=["synthetic"],
            input_keyboard_backends=["synthetic"],
            supported_capture_roots=[RootKind.DESKTOP],
            system_cursor_included_by_default=True,
            visual_state_ttl_ms=1,
            max_visual_states=1,
            max_visual_bytes=1,
            max_inline_image_bytes=1,
            max_derived_width=1,
            max_derived_height=1,
            supported_image_media_types=["image/png"],
            coordinate_spaces=[CoordinateSpace.DESKTOP_PX],
            rounding_rule=RoundingRule.NEAREST_HALF_AWAY_FROM_ZERO,
        ),
        "accessibility_diagnostics": AccessibilityDiagnosticsData(
            configured_worker_count=1,
            selection_mode="resource_affinity_then_least_load",
            slots=[worker],
            global_pending_queue_depth=0,
            oldest_queued_age_ms=0,
            timeout_count=0,
            restart_count=0,
            crash_count=0,
            semantic_state_count=0,
            semantic_state_bytes=0,
            native_look_count_by_slot={},
            cache_hits={},
            cache_misses={},
            root_generation_changes=0,
            invalidation_counts={},
        ),
        "input_config": InputConfigData(
            backend_selection_order=["synthetic"],
            virtual_screen=IntRect(x=0, y=0, width=100, height=100),
            physical_input_lock=PhysicalInputLockData(
                locked=False, queue_depth=0, owner_present=False
            ),
            confidence_verification_threshold=0.7,
            held_input_owner_count=0,
            held_key_count=0,
            held_button_count=0,
        ),
        "valid_keys": ValidKeysData(
            keys=[
                KeyDescriptor(
                    canonical="a",
                    aliases=[],
                    modifier=False,
                    platforms=["synthetic"],
                )
            ]
        ),
        "roots": RootListData(roots=[build_root()], truncated=False),
        "semantic_observe": RetainedSemanticObserveData(
            retained=True, state=semantic_state
        ),
        "visual_capture": VisualCaptureData(state=visual_state),
        "screen_geometry": screen,
        "semantic_search": SemanticSearchData(
            state_id=semantic_state.header.state_id,
            matches=[],
            page=PageInfo(complete=True),
        ),
        "semantic_expand": SemanticExpandData(
            base_state_id=semantic_state.header.state_id,
            result_state_id="state_synthetic_2",
            root_ref="@e1",
            nodes=[node],
            page=PageInfo(complete=True),
            refreshed=False,
        ),
        "semantic_inspect": SemanticInspectData(
            base_state_id=semantic_state.header.state_id,
            result_state_id="state_synthetic_2",
            node=node,
            field_status={},
            refreshed=False,
        ),
        "semantic_read_text": SemanticReadTextData(
            base_state_id=semantic_state.header.state_id,
            result_state_id="state_synthetic_2",
            ref="@e1",
            text=SemanticFieldBoundedText65536(
                status=ProtectedFieldState.PRESENT,
                value="synthetic",
            ),
            offset=0,
            next_offset=9,
            complete=True,
            source="snapshot",
        ),
        "action_transaction": ActionTransactionData(
            transaction_id="txn_synthetic",
            base_state_id=semantic_state.header.state_id,
            lane=Lane.SEMANTIC,
            replayed_result=False,
            admitted_at=timestamp,
            completed_at=timestamp,
            results=[build_outcome()],
            resource_epochs=[
                ResourceEpochTransition(
                    resource_key="window:synthetic:1",
                    mode=LeaseMode.READ,
                    before=0,
                    after=0,
                    mutation_dispatched=False,
                )
            ],
            stopped_after=0,
        ),
    }
    return {
        name: SuccessEnvelope[type(value)](
            ok=True,
            request_id=f"req_public_{name}",
            data=value,
            warnings=[],
        ).to_wire()
        for name, value in data.items()
    }


def _public_errors() -> dict[str, dict[str, object]]:
    from computer_controller.contracts.envelopes import ErrorEnvelope
    from computer_controller.contracts.errors import (
        CONDITIONAL_RETRYABILITY,
        ERROR_DETAIL_MODELS,
        ErrorCode,
        build_error,
    )

    envelopes = {}
    for code in ErrorCode:
        error = build_error(
            code=code,
            message="synthetic",
            details=DETAIL_EXAMPLES[ERROR_DETAIL_MODELS[code]],
            retryable=True if code in CONDITIONAL_RETRYABILITY else None,
        )
        envelopes[code.value] = ErrorEnvelope(
            ok=False,
            request_id="req_synthetic",
            error=error,
        ).to_wire()
    return envelopes


def corpus() -> dict[str, dict[str, dict[str, object]]]:
    return {
        "action": {item["action"]: item for item in ACTION_FIXTURES},
        "target": TARGET_FIXTURES,
        "verification": {
            item["type"]: item for item in VERIFICATION_FIXTURES
        },
        "worker_request": {
            command: _worker_request(command) for command in WORKER_PAYLOADS
        },
        "worker_success": {
            command: _worker_success(command) for command in WORKER_RESULTS
        },
        "worker_error": {
            "invalid_payload": {
                "contract_version": 1,
                "request_id": "req_worker_error",
                "command": "probe",
                "ok": False,
                "worker_generation": 1,
                "error": {
                    "code": "invalid_payload",
                    "category": "synthetic",
                    "message": "synthetic",
                    "retryable": False,
                    "safe_details": {},
                },
                "native_call_started": False,
                "native_call_completed": False,
            }
        },
        "browser_request": {
            operation: _browser_request(operation)
            for operation in BROWSER_PAYLOADS
        },
        "browser_success": {
            operation: _browser_success(operation)
            for operation in BROWSER_RESULTS
        },
        "browser_error": {
            "protocol_error": {
                "contract_version": 1,
                "request_id": "req_browser_error",
                "operation": "describe_target",
                "ok": False,
                "target_generation": 1,
                "protocol_call_started": True,
                "protocol_call_returned": True,
                "protocol_accepted": False,
                "error": {
                    "code": "protocol_error",
                    "message": "synthetic",
                    "retryable": False,
                    "safe_details": {},
                },
            }
        },
        "semantic_observe_data": _semantic_observe_data_variants(),
        "image_payload": _image_payload_variants(),
        "public_success": _public_successes(),
        "error": _public_errors(),
        "platform_adapter_result": PLATFORM_RESULTS,
        "outcome": IDEMPOTENCY_OUTCOMES,
    }


def main() -> None:
    OUTPUT.mkdir(parents=True, exist_ok=True)
    manifest: dict[str, dict[str, str]] = {}
    for category, variants in corpus().items():
        manifest[category] = {}
        for variant, payload in variants.items():
            name = f"{category}-{variant.replace('_', '-')}.json"
            (OUTPUT / name).write_text(
                json.dumps(payload, indent=2, sort_keys=True) + "\n",
                encoding="utf-8",
                newline="\n",
            )
            manifest[category][variant] = name
    (OUTPUT / "manifest.json").write_text(
        json.dumps({"version": 1, "fixtures": manifest}, indent=2, sort_keys=True)
        + "\n",
        encoding="utf-8",
        newline="\n",
    )
    INVALID_OUTPUT.mkdir(parents=True, exist_ok=True)
    invalid_manifest: dict[str, dict[str, str]] = {}
    for name, (model_name, payload) in invalid_corpus().items():
        filename = f"{name}.json"
        (INVALID_OUTPUT / filename).write_text(
            json.dumps(payload, indent=2, sort_keys=True) + "\n",
            encoding="utf-8",
            newline="\n",
        )
        invalid_manifest[name] = {"model": model_name, "file": filename}
    (INVALID_OUTPUT / "manifest.json").write_text(
        json.dumps(
            {"version": 1, "fixtures": invalid_manifest},
            indent=2,
            sort_keys=True,
        )
        + "\n",
        encoding="utf-8",
        newline="\n",
    )


if __name__ == "__main__":
    main()
