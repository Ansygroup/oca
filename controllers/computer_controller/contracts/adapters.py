"""Closed platform-adapter request and result contracts."""

from __future__ import annotations

import base64
import binascii
from enum import Enum
from typing import Annotated, Literal, Union

from pydantic import Field, field_serializer, field_validator, model_validator
from pydantic.json_schema import WithJsonSchema

from .base import CONTRACT_VERSION, UNSET, Omittable, StrictModel, UnsetType
from .execution import GroundedTarget, PreconditionCheck
from .outcomes import CleanupResult, CleanupStatus, EvidenceItem
from .roots import NativeRootDescriptor, WindowStateRequest
from .scalars import (
    IntPoint,
    JsonSafeObject,
    MouseButton,
    Rect,
    RequestId,
    RoundingRule,
    RootId,
    Timestamp,
    TransactionId,
)
from .states import CursorMetadata, ScreenGeometryData, VisualGeometry
from .stores import RootRecord
from .workers import (
    AxDispatchResult,
    AxDispatchSemanticPayload,
    AxObserveSemanticPayload,
    AxResolveTargetPayload,
    AxResolveTargetResult,
    AxSemanticTreeResult,
)


ADAPTER_DISPATCH_EVENTS_MAX = 10_000


class AdapterPlatform(str, Enum):
    LINUX = "linux"
    WINDOWS = "windows"
    MACOS = "macos"
    BROWSER = "browser"


class AdapterContext(StrictModel):
    contract_version: Literal[1]
    request_id: RequestId
    transaction_id: Omittable[TransactionId] = Field(default_factory=lambda: UNSET)
    action_index: Omittable[Annotated[int, Field(ge=0, le=19)]] = Field(default_factory=lambda: UNSET)
    absolute_deadline_monotonic_ns: Annotated[int, Field(ge=1)]
    platform: AdapterPlatform
    provider: Annotated[str, Field(min_length=1, max_length=64)]
    lease_id: Annotated[str, Field(min_length=1, max_length=128)]
    physical_input_token_id: Omittable[Annotated[str, Field(min_length=1, max_length=128)]] = Field(default_factory=lambda: UNSET)


class AdapterMethod(str, Enum):
    CAPTURE_VISUAL = "capture_visual"
    GET_SCREEN_GEOMETRY = "get_screen_geometry"
    GET_SYSTEM_CURSOR_POSITION = "get_system_cursor_position"
    ENUMERATE_ROOTS = "enumerate_roots"
    PREFLIGHT_VISUAL = "preflight_visual"
    OBSERVE_SEMANTIC = "observe_semantic"
    RESOLVE_SEMANTIC_TARGET = "resolve_semantic_target"
    DISPATCH_SEMANTIC = "dispatch_semantic"
    DISPATCH_VISUAL_POINTER = "dispatch_visual_pointer"
    DISPATCH_VISUAL_KEYBOARD = "dispatch_visual_keyboard"
    READ_DISPATCH_EVIDENCE = "read_dispatch_evidence"
    RELEASE_HELD_INPUT = "release_held_input"
    MANAGE_WINDOW = "manage_window"


class VisualPreflightCheck(str, Enum):
    ROOT_EXISTS = "root_exists"
    ROOT_VISIBLE = "root_visible"
    ROOT_NOT_MINIMIZED = "root_not_minimized"
    CURRENT_BOUNDS = "current_bounds"
    INSIDE_ROOT = "inside_root"
    HIT_TEST = "hit_test"
    NOT_OCCLUDED = "not_occluded"
    FOCUS_OWNER = "focus_owner"


class AdapterCapabilities(StrictModel):
    methods: Annotated[
        list[AdapterMethod],
        Field(max_length=13, json_schema_extra={"set_like": True}),
    ]
    pointer_backend: Omittable[Annotated[str, Field(min_length=1, max_length=64)]] = Field(default_factory=lambda: UNSET)
    keyboard_backend: Omittable[Annotated[str, Field(min_length=1, max_length=64)]] = Field(default_factory=lambda: UNSET)
    capture_backend: Omittable[Annotated[str, Field(min_length=1, max_length=64)]] = Field(default_factory=lambda: UNSET)
    visual_preflight_checks: Annotated[
        list[VisualPreflightCheck],
        Field(max_length=8, json_schema_extra={"set_like": True}),
    ] = []
    rounding_rule: RoundingRule
    platform_details: JsonSafeObject

    @model_validator(mode="after")
    def preflight_method_matches_checks(self):
        advertised = AdapterMethod.PREFLIGHT_VISUAL in self.methods
        if advertised != bool(self.visual_preflight_checks):
            raise ValueError(
                "preflight_visual and visual_preflight_checks must be advertised together"
            )
        return self


class AdapterCaptureRequest(StrictModel):
    context: AdapterContext
    root: Omittable[RootRecord] = Field(default_factory=lambda: UNSET)
    display_id: Omittable[Annotated[str, Field(min_length=1, max_length=256)]] = Field(default_factory=lambda: UNSET)
    media_type: Literal["image/png", "image/jpeg"]
    include_system_cursor: Literal[True]

    @model_validator(mode="after")
    def one_capture_target(self):
        if not isinstance(self.root, UnsetType) and not isinstance(self.display_id, UnsetType):
            raise ValueError("root and display_id are mutually exclusive")
        return self


class AdapterCaptureResult(StrictModel):
    root_bounds: Omittable[Rect] = Field(default_factory=lambda: UNSET)
    focused_window: Omittable[Annotated[str, Field(min_length=1, max_length=1024)]] = Field(default_factory=lambda: UNSET)
    backend: Annotated[str, Field(min_length=1, max_length=64)]
    image_bytes: Annotated[
        bytes,
        Field(min_length=1),
        WithJsonSchema(
            {"type": "string", "minLength": 1, "contentEncoding": "base64"}
        ),
    ]
    media_type: Literal["image/png", "image/jpeg"]
    geometry: VisualGeometry
    cursor: CursorMetadata
    captured_at: Timestamp

    @field_validator("image_bytes", mode="before")
    @classmethod
    def decode_image_bytes(cls, value):
        if not isinstance(value, str):
            return value
        try:
            decoded = base64.b64decode(value, validate=True)
        except (binascii.Error, ValueError) as exc:
            raise ValueError(
                "image_bytes must be canonical standard Base64"
            ) from exc
        if base64.b64encode(decoded).decode("ascii") != value:
            raise ValueError("image_bytes must use canonical Base64 padding")
        return decoded

    @field_serializer("image_bytes", when_used="json")
    def encode_image_bytes(self, value: bytes) -> str:
        return base64.b64encode(value).decode("ascii")


class AdapterGeometryRequest(StrictModel):
    context: AdapterContext


class AdapterGeometryResult(StrictModel):
    screen: ScreenGeometryData


class AdapterCursorRequest(StrictModel):
    context: AdapterContext


class AdapterCursorResult(StrictModel):
    position_desktop_px: IntPoint
    observed_at: Timestamp


class AdapterPointerPreflightTarget(StrictModel):
    kind: Literal["pointer"]
    root: RootRecord
    captured_root_bounds: Rect
    desktop_points: Annotated[list[IntPoint], Field(min_length=1, max_length=2)]
    geometry_tolerance_px: Annotated[int, Field(ge=0, le=32)]
    checks: Annotated[
        list[VisualPreflightCheck],
        Field(min_length=1, max_length=7, json_schema_extra={"set_like": True}),
    ]

    @field_validator("checks")
    @classmethod
    def pointer_checks_only(cls, value):
        if VisualPreflightCheck.FOCUS_OWNER in value:
            raise ValueError("pointer preflight cannot request focus ownership")
        return value


class AdapterFocusPreflightTarget(StrictModel):
    focused_window: Omittable[Annotated[str, Field(min_length=1, max_length=1024)]] = Field(default_factory=lambda: UNSET)
    kind: Literal["focus"]
    root: RootRecord
    checks: Annotated[
        list[VisualPreflightCheck],
        Field(min_length=1, max_length=2, json_schema_extra={"set_like": True}),
    ]

    @field_validator("checks")
    @classmethod
    def focus_checks_only(cls, value):
        allowed = {
            VisualPreflightCheck.ROOT_EXISTS,
            VisualPreflightCheck.FOCUS_OWNER,
        }
        if not set(value) <= allowed:
            raise ValueError("focus preflight accepts only root and focus checks")
        return value


VisualPreflightTarget = Annotated[
    Union[AdapterPointerPreflightTarget, AdapterFocusPreflightTarget],
    Field(discriminator="kind"),
]


class AdapterVisualPreflightRequest(StrictModel):
    context: AdapterContext
    target: VisualPreflightTarget

    @model_validator(mode="after")
    def token_required(self):
        if isinstance(self.context.physical_input_token_id, UnsetType):
            raise ValueError("visual preflight requires a physical input token")
        return self


class AdapterPointPreflightFacts(StrictModel):
    desktop_point: IntPoint
    inside_root: bool
    hit_root_id: Omittable[RootId] = Field(default_factory=lambda: UNSET)
    occluded: bool
    occluder_class: Omittable[
        Annotated[str, Field(min_length=1, max_length=64)]
    ] = Field(default_factory=lambda: UNSET)

    @model_validator(mode="after")
    def occluder_matches_status(self):
        if not self.occluded and not isinstance(self.occluder_class, UnsetType):
            raise ValueError("occluder_class is present only for an occluded point")
        return self


class AdapterPointerPreflightFacts(StrictModel):
    kind: Literal["pointer"]
    root_exists: bool
    root_visible: bool
    root_minimized: bool
    current_bounds: Omittable[Rect] = Field(default_factory=lambda: UNSET)
    points: Annotated[list[AdapterPointPreflightFacts], Field(min_length=1, max_length=2)]
    observed_at: Timestamp

    @model_validator(mode="after")
    def bounds_match_root_existence(self):
        if self.root_exists == isinstance(self.current_bounds, UnsetType):
            raise ValueError("current_bounds is present exactly when the root exists")
        return self


class AdapterFocusPreflightFacts(StrictModel):
    kind: Literal["focus"]
    root_exists: bool
    active_root_id: Omittable[RootId] = Field(default_factory=lambda: UNSET)
    focus_root_id: Omittable[RootId] = Field(default_factory=lambda: UNSET)
    observed_at: Timestamp


VisualPreflightFacts = Annotated[
    Union[AdapterPointerPreflightFacts, AdapterFocusPreflightFacts],
    Field(discriminator="kind"),
]


class AdapterVisualPreflightResult(StrictModel):
    facts: VisualPreflightFacts


class AdapterEnumerateRootsRequest(StrictModel):
    context: AdapterContext
    include_transient: bool
    pid: Omittable[Annotated[int, Field(ge=1)]] = Field(default_factory=lambda: UNSET)


class AdapterEnumerateRootsResult(StrictModel):
    provider_generation: Annotated[int, Field(ge=1)]
    roots: Annotated[list[NativeRootDescriptor], Field(max_length=10_000)]


class AdapterSemanticObserveRequest(StrictModel):
    context: AdapterContext
    payload: AxObserveSemanticPayload


class AdapterSemanticObserveResult(StrictModel):
    tree: AxSemanticTreeResult


class AdapterSemanticResolveRequest(StrictModel):
    context: AdapterContext
    payload: AxResolveTargetPayload


class AdapterSemanticResolveResult(StrictModel):
    target: AxResolveTargetResult


class AdapterSemanticDispatchRequest(StrictModel):
    context: AdapterContext
    payload: AxDispatchSemanticPayload


class AdapterSemanticDispatchResult(StrictModel):
    dispatch: AxDispatchResult


class PointerOperation(str, Enum):
    MOVE = "move"
    CLICK = "click"
    MOUSE_DOWN = "mouse_down"
    MOUSE_UP = "mouse_up"
    DRAG = "drag"
    SCROLL = "scroll"


class AdapterPointerRequest(StrictModel):
    context: AdapterContext
    operation: PointerOperation
    start_desktop_px: Omittable[IntPoint] = Field(default_factory=lambda: UNSET)
    end_desktop_px: Omittable[IntPoint] = Field(default_factory=lambda: UNSET)
    button: Omittable[MouseButton] = Field(default_factory=lambda: UNSET)
    click_count: Omittable[Annotated[int, Field(ge=1, le=3)]] = Field(default_factory=lambda: UNSET)
    interval_ms: Omittable[Annotated[int, Field(ge=0, le=10_000)]] = Field(default_factory=lambda: UNSET)
    duration_ms: Omittable[Annotated[int, Field(ge=0, le=120_000)]] = Field(default_factory=lambda: UNSET)
    steps: Omittable[Annotated[int, Field(ge=1, le=10_000)]] = Field(default_factory=lambda: UNSET)
    scroll_delta_x: Omittable[Annotated[int, Field(ge=-1_000_000, le=1_000_000)]] = Field(default_factory=lambda: UNSET)
    scroll_delta_y: Omittable[Annotated[int, Field(ge=-1_000_000, le=1_000_000)]] = Field(default_factory=lambda: UNSET)
    preconditions: Annotated[list[PreconditionCheck], Field(min_length=1, max_length=32)]

    @model_validator(mode="after")
    def fields_match_operation(self):
        if isinstance(self.context.physical_input_token_id, UnsetType):
            raise ValueError("pointer dispatch requires a physical input token")
        present = {
            name
            for name in (
                "start_desktop_px",
                "end_desktop_px",
                "button",
                "click_count",
                "interval_ms",
                "duration_ms",
                "steps",
                "scroll_delta_x",
                "scroll_delta_y",
            )
            if not isinstance(getattr(self, name), UnsetType)
        }
        allowed = {
            PointerOperation.MOVE: {"end_desktop_px", "duration_ms"},
            PointerOperation.CLICK: {"end_desktop_px", "button", "click_count", "interval_ms"},
            PointerOperation.MOUSE_DOWN: {"end_desktop_px", "button"},
            PointerOperation.MOUSE_UP: {"button"},
            PointerOperation.DRAG: {"start_desktop_px", "end_desktop_px", "button", "duration_ms", "steps"},
            PointerOperation.SCROLL: {"end_desktop_px", "scroll_delta_x", "scroll_delta_y"},
        }[self.operation]
        required = {
            PointerOperation.MOVE: {"end_desktop_px", "duration_ms"},
            PointerOperation.CLICK: {"end_desktop_px", "button", "click_count"},
            PointerOperation.MOUSE_DOWN: {"end_desktop_px", "button"},
            PointerOperation.MOUSE_UP: {"button"},
            PointerOperation.DRAG: {"start_desktop_px", "end_desktop_px", "button", "duration_ms", "steps"},
            PointerOperation.SCROLL: {"end_desktop_px"},
        }[self.operation]
        if not required <= present or not present <= allowed:
            raise ValueError("pointer fields are incompatible with operation")
        if self.operation == PointerOperation.SCROLL:
            dx = 0 if isinstance(self.scroll_delta_x, UnsetType) else self.scroll_delta_x
            dy = 0 if isinstance(self.scroll_delta_y, UnsetType) else self.scroll_delta_y
            if dx == 0 and dy == 0:
                raise ValueError("scroll requires at least one non-zero delta")
        return self


class NativeEventRecord(StrictModel):
    kind: Annotated[str, Field(min_length=1, max_length=64)]
    ordinal: Annotated[int, Field(ge=0)]
    submitted: bool | None
    timestamp_monotonic_ns: Annotated[int, Field(ge=1)]


class AdapterDispatchResult(StrictModel):
    path_name: Annotated[str, Field(min_length=1, max_length=128)]
    call_started: bool
    call_returned: bool
    provider_accepted: bool | None
    provider_readback: Omittable[JsonSafeObject] = Field(default_factory=lambda: UNSET)
    native_error_category: Omittable[Annotated[str, Field(min_length=1, max_length=128)]] = Field(default_factory=lambda: UNSET)
    cleanup_status: CleanupStatus
    emitted_event_count: Annotated[int, Field(ge=0)]
    emitted_events: Annotated[
        list[NativeEventRecord],
        Field(max_length=ADAPTER_DISPATCH_EVENTS_MAX),
    ]
    emitted_events_truncated: bool
    system_pointer_moved: bool | None
    final_cursor_position: Omittable[IntPoint] = Field(default_factory=lambda: UNSET)

    @model_validator(mode="after")
    def event_evidence_matches_total(self):
        count = self.emitted_event_count
        events = self.emitted_events
        if count <= ADAPTER_DISPATCH_EVENTS_MAX:
            if self.emitted_events_truncated:
                raise ValueError("exhaustive event evidence cannot be truncated")
            if len(events) != count:
                raise ValueError("event evidence length must equal attempt count")
            if [event.ordinal for event in events] != list(range(count)):
                raise ValueError("exhaustive event ordinals must be contiguous")
            return self
        if not self.emitted_events_truncated:
            raise ValueError("bounded event evidence must report truncation")
        if len(events) != ADAPTER_DISPATCH_EVENTS_MAX:
            raise ValueError("truncated event evidence must retain 10000 records")
        if [event.ordinal for event in events[:-1]] != list(
            range(ADAPTER_DISPATCH_EVENTS_MAX - 1)
        ):
            raise ValueError("truncated event evidence must retain the prefix")
        if events[-1].ordinal != count - 1:
            raise ValueError("truncated event evidence must retain the terminal attempt")
        return self


class KeyboardOperation(str, Enum):
    TYPE_TEXT = "type_text"
    KEY_PRESS = "key_press"
    HOTKEY = "hotkey"
    HOLD_KEY = "hold_key"
    PASTE = "paste"


KeyName = Annotated[str, Field(min_length=1, max_length=64)]


class AdapterKeyboardRequest(StrictModel):
    context: AdapterContext
    operation: KeyboardOperation
    expected_focus_root_id: RootId
    text: Omittable[Annotated[str, Field(max_length=65_536)]] = Field(default_factory=lambda: UNSET)
    key: Omittable[KeyName] = Field(default_factory=lambda: UNSET)
    keys: Omittable[Annotated[list[KeyName], Field(min_length=1, max_length=32)]] = Field(default_factory=lambda: UNSET)
    presses: Omittable[Annotated[int, Field(ge=1, le=1_000)]] = Field(default_factory=lambda: UNSET)
    interval_ms: Omittable[Annotated[int, Field(ge=0, le=10_000)]] = Field(default_factory=lambda: UNSET)
    duration_ms: Omittable[Annotated[int, Field(ge=1, le=120_000)]] = Field(default_factory=lambda: UNSET)
    preconditions: Annotated[list[PreconditionCheck], Field(min_length=1, max_length=32)]

    @model_validator(mode="after")
    def fields_match_operation(self):
        if isinstance(self.context.physical_input_token_id, UnsetType):
            raise ValueError("keyboard dispatch requires a physical input token")
        present = {
            name
            for name in ("text", "key", "keys", "presses", "interval_ms", "duration_ms")
            if not isinstance(getattr(self, name), UnsetType)
        }
        required = {
            KeyboardOperation.TYPE_TEXT: {"text", "interval_ms"},
            KeyboardOperation.KEY_PRESS: {"key", "presses", "interval_ms"},
            KeyboardOperation.HOTKEY: {"keys"},
            KeyboardOperation.HOLD_KEY: {"key", "duration_ms"},
            KeyboardOperation.PASTE: set(),
        }[self.operation]
        if present != required:
            raise ValueError("keyboard fields are incompatible with operation")
        return self


class AdapterKeyboardResult(AdapterDispatchResult):
    normalized_keys: Annotated[list[KeyName], Field(max_length=10_000)]
    focus_owner_precheck_passed: bool
    released_keys: Annotated[list[KeyName], Field(max_length=128)]


class AdapterReadEvidenceRequest(StrictModel):
    context: AdapterContext
    path_name: Annotated[str, Field(min_length=1, max_length=128)]
    provider_dispatch_token: Omittable[Annotated[str, Field(min_length=1, max_length=256)]] = Field(default_factory=lambda: UNSET)
    expected_target: Omittable[GroundedTarget] = Field(default_factory=lambda: UNSET)


class AdapterReadEvidenceResult(StrictModel):
    provider_accepted: bool | None
    readback: JsonSafeObject
    evidence: Annotated[list[EvidenceItem], Field(max_length=100)]
    observed_at: Timestamp


class AdapterWindowRequest(StrictModel):
    context: AdapterContext
    root: RootRecord
    request: WindowStateRequest


class AdapterWindowResult(StrictModel):
    dispatch: AdapterDispatchResult
    observed: bool
    current_bounds: Omittable[Rect] = Field(default_factory=lambda: UNSET)
    active: Omittable[bool] = Field(default_factory=lambda: UNSET)
    minimized: Omittable[bool] = Field(default_factory=lambda: UNSET)
    closed: Omittable[bool] = Field(default_factory=lambda: UNSET)


class AdapterReleaseInputRequest(StrictModel):
    context: AdapterContext
    buttons: Annotated[list[MouseButton], Field(max_length=3)]
    non_modifier_keys: Annotated[list[KeyName], Field(max_length=128)]
    modifier_keys_reverse_order: Annotated[list[KeyName], Field(max_length=32)]

    @model_validator(mode="after")
    def token_required(self):
        if isinstance(self.context.physical_input_token_id, UnsetType):
            raise ValueError("held-input release requires a physical input token")
        return self


class AdapterReleaseInputResult(StrictModel):
    cleanup: CleanupResult
