"""Phase 1 health, capability, and diagnostic contracts."""

from __future__ import annotations

from enum import Enum
from typing import Annotated, Literal

from pydantic import Field

from .base import UNSET, Omittable, StrictModel
from .scalars import (
    CoordinateSpace,
    IntRect,
    RequestId,
    RootKind,
    RoundingRule,
    ServiceId,
    Timestamp,
)
from .states import SemanticActionName


class ComponentStatus(str, Enum):
    READY = "ready"
    DEGRADED = "degraded"
    UNAVAILABLE = "unavailable"
    DISABLED = "disabled"


class HealthComponent(StrictModel):
    name: Annotated[str, Field(min_length=1, max_length=64)]
    status: ComponentStatus
    code: Omittable[Annotated[str, Field(min_length=1, max_length=64)]] = Field(default_factory=lambda: UNSET)
    message: Omittable[Annotated[str, Field(min_length=1, max_length=512)]] = Field(default_factory=lambda: UNSET)
    checked_at: Timestamp


class LiveData(StrictModel):
    status: Literal["live"]
    service_instance_id: ServiceId
    started_at: Timestamp
    process_uptime_ms: Annotated[int, Field(ge=0)]


class ReadyData(StrictModel):
    ready: bool
    service_instance_id: ServiceId
    checked_at: Timestamp
    components: Annotated[list[HealthComponent], Field(min_length=1, max_length=64)]
    cleanup_unknown: bool


class WorkerState(str, Enum):
    STARTING = "starting"
    READY = "ready"
    BUSY = "busy"
    UNHEALTHY = "unhealthy"
    RESTARTING = "restarting"
    STOPPED = "stopped"


class WorkerSlotStatus(StrictModel):
    slot_id: Annotated[int, Field(ge=0, le=31)]
    process_id: Omittable[Annotated[int, Field(ge=1)]] = Field(default_factory=lambda: UNSET)
    worker_generation: Annotated[int, Field(ge=1)]
    provider: Annotated[str, Field(min_length=1, max_length=64)]
    ready: bool
    state: WorkerState
    queue_depth: Annotated[int, Field(ge=0)]
    in_flight_request_id: Omittable[RequestId] = Field(default_factory=lambda: UNSET)
    last_heartbeat_at: Omittable[Timestamp] = Field(default_factory=lambda: UNSET)
    last_completed_at: Omittable[Timestamp] = Field(default_factory=lambda: UNSET)
    restart_count: Annotated[int, Field(ge=0)]


class ProtectedFieldPolicy(str, Enum):
    REDACT = "redact"
    OMIT = "omit"
    DENY = "deny"


class AccessibilityCapabilitiesData(StrictModel):
    platform: Annotated[str, Field(min_length=1, max_length=64)]
    providers: Annotated[list[Annotated[str, Field(min_length=1, max_length=64)]], Field(max_length=32)]
    semantic_observe: bool
    semantic_actions: Annotated[list[SemanticActionName], Field(max_length=64)]
    max_retained_nodes: Annotated[int, Field(ge=1, le=5_000)]
    max_depth: Annotated[int, Field(ge=1, le=100)]
    max_progressive_page_nodes: Annotated[int, Field(ge=1, le=200)]
    semantic_state_ttl_ms: Annotated[int, Field(ge=1)]
    semantic_state_byte_limit: Annotated[int, Field(ge=1)]
    configured_worker_count: Annotated[int, Field(ge=1, le=32)]
    live_worker_count: Annotated[int, Field(ge=0, le=32)]
    ready_worker_count: Annotated[int, Field(ge=0, le=32)]
    worker_slots: Annotated[list[WorkerSlotStatus], Field(min_length=1, max_length=32)]
    osworld_xml_supported: bool
    protected_field_policy: ProtectedFieldPolicy


class VisualCapabilitiesData(StrictModel):
    capture_backends: Annotated[list[Annotated[str, Field(min_length=1, max_length=64)]], Field(max_length=16)]
    input_pointer_backends: Annotated[list[Annotated[str, Field(min_length=1, max_length=64)]], Field(max_length=16)]
    input_keyboard_backends: Annotated[list[Annotated[str, Field(min_length=1, max_length=64)]], Field(max_length=16)]
    supported_capture_roots: Annotated[list[RootKind], Field(max_length=9)]
    system_cursor_included_by_default: Literal[True]
    visual_state_ttl_ms: Annotated[int, Field(ge=1)]
    max_visual_states: Annotated[int, Field(ge=1)]
    max_visual_bytes: Annotated[int, Field(ge=1)]
    max_inline_image_bytes: Annotated[int, Field(ge=1)]
    max_derived_width: Annotated[int, Field(ge=1, le=1_000_000)]
    max_derived_height: Annotated[int, Field(ge=1, le=1_000_000)]
    supported_image_media_types: Annotated[list[Annotated[str, Field(min_length=1, max_length=128)]], Field(min_length=1, max_length=16)]
    coordinate_spaces: Annotated[list[CoordinateSpace], Field(min_length=1, max_length=4)]
    rounding_rule: RoundingRule


class SessionType(str, Enum):
    X11 = "x11"
    WAYLAND = "wayland"
    WINDOWS_INTERACTIVE = "windows_interactive"
    MACOS_AQUA = "macos_aqua"
    UNKNOWN = "unknown"


class PhysicalInputLockData(StrictModel):
    locked: bool
    queue_depth: Annotated[int, Field(ge=0)]
    owner_present: bool


class InputConfigData(StrictModel):
    pointer_backend: Omittable[Annotated[str, Field(min_length=1, max_length=64)]] = Field(default_factory=lambda: UNSET)
    keyboard_backend: Omittable[Annotated[str, Field(min_length=1, max_length=64)]] = Field(default_factory=lambda: UNSET)
    backend_selection_order: Annotated[list[Annotated[str, Field(min_length=1, max_length=64)]], Field(max_length=32)]
    virtual_screen: IntRect
    dpi_awareness: Omittable[Annotated[str, Field(min_length=1, max_length=64)]] = Field(default_factory=lambda: UNSET)
    session_type: Omittable[SessionType] = Field(default_factory=lambda: UNSET)
    physical_input_lock: PhysicalInputLockData
    confidence_verification_threshold: Annotated[float, Field(ge=0, le=1)]
    held_input_owner_count: Annotated[int, Field(ge=0)]
    held_key_count: Annotated[int, Field(ge=0)]
    held_button_count: Annotated[int, Field(ge=0)]


class KeyDescriptor(StrictModel):
    canonical: Annotated[str, Field(min_length=1, max_length=64)]
    aliases: Annotated[list[Annotated[str, Field(min_length=1, max_length=64)]], Field(max_length=32)]
    modifier: bool
    platforms: Annotated[list[Annotated[str, Field(min_length=1, max_length=64)]], Field(min_length=1, max_length=8)]


class ValidKeysData(StrictModel):
    keys: Annotated[list[KeyDescriptor], Field(min_length=1, max_length=2_048)]


class AccessibilityDiagnosticsData(StrictModel):
    configured_worker_count: Annotated[int, Field(ge=1, le=32)]
    selection_mode: Literal["resource_affinity_then_least_load"]
    slots: Annotated[list[WorkerSlotStatus], Field(min_length=1, max_length=32)]
    global_pending_queue_depth: Annotated[int, Field(ge=0)]
    oldest_queued_age_ms: Annotated[int, Field(ge=0)]
    timeout_count: Annotated[int, Field(ge=0)]
    restart_count: Annotated[int, Field(ge=0)]
    crash_count: Annotated[int, Field(ge=0)]
    semantic_state_count: Annotated[int, Field(ge=0, le=128)]
    semantic_state_bytes: Annotated[int, Field(ge=0)]
    native_look_count_by_slot: dict[str, Annotated[int, Field(ge=0)]]
    cache_hits: dict[str, Annotated[int, Field(ge=0)]]
    cache_misses: dict[str, Annotated[int, Field(ge=0)]]
    root_generation_changes: Annotated[int, Field(ge=0)]
    invalidation_counts: dict[str, Annotated[int, Field(ge=0)]]
