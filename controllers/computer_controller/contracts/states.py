"""Semantic, visual, artifact, and cached-read contracts."""

from __future__ import annotations

import base64
import binascii
import hashlib
from enum import Enum
from typing import Annotated, Generic, Literal, TypeVar, Union

from pydantic import ConfigDict, Field, field_validator, model_validator

from .base import UNSET, Omittable, StrictModel, UnsetType
from .scalars import (
    AffineTransform,
    ArtifactId,
    CoordinateSpace,
    ElementRef,
    IntPoint,
    IntRect,
    JsonSafeScalar,
    Lane,
    Rect,
    RoundingRule,
    RootId,
    ServiceId,
    Sha256Hex,
    StateId,
    Timestamp,
)


BoundedText4096 = Annotated[str, Field(max_length=4_096)]
BoundedText65536 = Annotated[str, Field(max_length=65_536)]
SemanticRole = Annotated[str, Field(min_length=1, max_length=128)]
SemanticStateName = Annotated[str, Field(min_length=1, max_length=128)]
MAX_INLINE_DECODED_BYTES = 96 * 1_024 * 1_024
MAX_INLINE_BASE64_CHARS = 128 * 1_024 * 1_024


class StateHeader(StrictModel):
    state_id: StateId
    lane: Lane
    root_id: RootId
    root_generation: Annotated[int, Field(ge=1)]
    resource_key: Annotated[str, Field(min_length=1, max_length=512)]
    resource_epoch: Annotated[int, Field(ge=0)]
    created_at: Timestamp
    expires_at: Timestamp
    service_instance_id: ServiceId


class SemanticActionName(str, Enum):
    PRESS = "press"
    FOCUS = "focus"
    SET_VALUE = "set_value"
    SET_TEXT = "set_text"
    INCREMENT = "increment"
    DECREMENT = "decrement"
    SELECT = "select"
    EXPAND = "expand"
    COLLAPSE = "collapse"
    INVOKE = "invoke"
    SCROLL_UP = "scroll_up"
    SCROLL_DOWN = "scroll_down"
    SCROLL_LEFT = "scroll_left"
    SCROLL_RIGHT = "scroll_right"
    SHOW_MENU = "show_menu"


class ProtectedFieldState(str, Enum):
    PRESENT = "present"
    REDACTED = "redacted"
    NOT_COLLECTED = "not_collected"
    NOT_SUPPORTED = "not_supported"


V = TypeVar("V")


class SemanticField(StrictModel, Generic[V]):
    status: ProtectedFieldState
    value: Omittable[V] = Field(default_factory=lambda: UNSET)
    truncated: Omittable[bool] = Field(default_factory=lambda: UNSET)
    original_length: Omittable[Annotated[int, Field(ge=0)]] = Field(default_factory=lambda: UNSET)

    @classmethod
    def model_parametrized_name(cls, params: tuple[type, ...]) -> str:
        parameter = params[0]
        if parameter is BoundedText4096:
            name = "BoundedText4096"
        elif parameter is BoundedText65536:
            name = "BoundedText65536"
        else:
            name = getattr(parameter, "__name__", None)
        if name is None:
            return super().model_parametrized_name(params)
        return f"{cls.__name__}[{name}]"

    @model_validator(mode="after")
    def value_matches_status(self):
        present = not isinstance(self.value, UnsetType)
        if present != (self.status == ProtectedFieldState.PRESENT):
            raise ValueError("value is present exactly when status is present")
        return self


class SemanticFieldBoundedText4096(SemanticField[BoundedText4096]):
    model_config = ConfigDict(title="SemanticField[BoundedText4096]")


class SemanticFieldBoundedText65536(SemanticField[BoundedText65536]):
    model_config = ConfigDict(title="SemanticField[BoundedText65536]")


class SemanticFieldJsonSafeScalar(SemanticField[JsonSafeScalar]):
    model_config = ConfigDict(title="SemanticField[JsonSafeScalar]")


class SemanticNode(StrictModel):
    ref: ElementRef
    parent_ref: Omittable[ElementRef] = Field(default_factory=lambda: UNSET)
    depth: Annotated[int, Field(ge=0, le=100)]
    role: SemanticRole
    name: SemanticFieldBoundedText4096
    description: SemanticFieldBoundedText65536
    value: SemanticFieldJsonSafeScalar
    text: SemanticFieldBoundedText65536
    states: Annotated[list[SemanticStateName], Field(max_length=256)]
    actions: Annotated[list[SemanticActionName], Field(max_length=64)]
    bounds: Omittable[Rect] = Field(default_factory=lambda: UNSET)
    child_count: Annotated[int, Field(ge=0)]
    returned_child_refs: Annotated[list[ElementRef], Field(max_length=200)]
    has_retained_children: bool
    selected: Omittable[bool] = Field(default_factory=lambda: UNSET)
    focused: Omittable[bool] = Field(default_factory=lambda: UNSET)
    enabled: Omittable[bool] = Field(default_factory=lambda: UNSET)
    visible: Omittable[bool] = Field(default_factory=lambda: UNSET)
    protected: bool


class SemanticView(str, Enum):
    ACTIONABLE = "actionable"
    TREE = "tree"
    OSWORLD_XML = "osworld_xml"


class SemanticCounts(StrictModel):
    retained_nodes: Annotated[int, Field(ge=0, le=5_000)]
    returned_nodes: Annotated[int, Field(ge=0, le=5_000)]
    filtered_nodes: Annotated[int, Field(ge=0, le=5_000)]
    truncated_nodes: Annotated[int, Field(ge=0)]


class TruncationReason(str, Enum):
    NODE_LIMIT = "node_limit"
    DEPTH_LIMIT = "depth_limit"
    DEADLINE = "deadline"
    FIELD_LIMIT = "field_limit"


class SemanticTruncation(StrictModel):
    truncated: bool
    reason: Omittable[TruncationReason] = Field(default_factory=lambda: UNSET)
    frontier_refs: Annotated[list[ElementRef], Field(max_length=200)]

    @model_validator(mode="after")
    def reason_matches_status(self):
        if self.truncated == isinstance(self.reason, UnsetType):
            raise ValueError("truncated states require a reason")
        return self


class ImageMediaType(str, Enum):
    PNG = "image/png"
    JPEG = "image/jpeg"
    XML = "application/xml"


class ArtifactKind(str, Enum):
    SCREENSHOT = "screenshot"
    ZOOM = "zoom"
    NODE_CROP = "node_crop"
    OSWORLD_XML = "osworld_xml"
    RECORDING = "recording"
    OTHER = "other"


class InlinePayload(StrictModel):
    disposition: Literal["inline"]
    media_type: ImageMediaType
    base64: Annotated[
        str, Field(min_length=1, max_length=MAX_INLINE_BASE64_CHARS)
    ]
    decoded_bytes: Annotated[int, Field(ge=1, le=MAX_INLINE_DECODED_BYTES)]
    sha256: Sha256Hex

    @model_validator(mode="after")
    def payload_metadata_matches_bytes(self):
        try:
            decoded = base64.b64decode(self.base64, validate=True)
        except (binascii.Error, ValueError) as exc:
            raise ValueError("base64 must be canonical standard Base64") from exc
        if base64.b64encode(decoded).decode("ascii") != self.base64:
            raise ValueError("base64 must use canonical padding")
        if len(decoded) != self.decoded_bytes:
            raise ValueError("decoded_bytes does not match the decoded payload")
        if hashlib.sha256(decoded).hexdigest() != self.sha256:
            raise ValueError("sha256 does not match the decoded payload")
        return self


class ArtifactPayload(StrictModel):
    disposition: Literal["artifact"]
    artifact_id: ArtifactId
    kind: ArtifactKind
    media_type: Annotated[str, Field(min_length=1, max_length=128)]
    decoded_bytes: Annotated[int, Field(ge=1)]
    sha256: Sha256Hex
    expires_at: Timestamp


ImageOrArtifactPayload = Annotated[
    Union[InlinePayload, ArtifactPayload], Field(discriminator="disposition")
]


class SemanticStateSummary(StrictModel):
    header: StateHeader
    view: SemanticView
    outline: Annotated[list[SemanticNode], Field(max_length=5_000)]
    counts: SemanticCounts
    truncation: SemanticTruncation
    retained: Literal[True]
    osworld_xml: Omittable[ImageOrArtifactPayload] = Field(default_factory=lambda: UNSET)
    predecessor_state_id: Omittable[StateId] = Field(default_factory=lambda: UNSET)

    @field_validator("header")
    @classmethod
    def semantic_header(cls, value: StateHeader) -> StateHeader:
        if value.lane != Lane.SEMANTIC:
            raise ValueError("semantic state header must use semantic lane")
        return value

    @field_validator("osworld_xml")
    @classmethod
    def xml_payload(cls, value):
        if isinstance(value, UnsetType):
            return value
        if value.media_type != ImageMediaType.XML:
            raise ValueError("osworld_xml payload must be application/xml")
        return value


class SemanticExportNode(StrictModel):
    node_index: Annotated[int, Field(ge=0, le=4_999)]
    parent_index: Omittable[Annotated[int, Field(ge=0, le=4_999)]] = Field(default_factory=lambda: UNSET)
    depth: Annotated[int, Field(ge=0, le=100)]
    role: SemanticRole
    name: SemanticFieldBoundedText4096
    description: SemanticFieldBoundedText65536
    value: SemanticFieldJsonSafeScalar
    text: SemanticFieldBoundedText65536
    states: Annotated[list[SemanticStateName], Field(max_length=256)]
    actions: Annotated[list[SemanticActionName], Field(max_length=64)]
    bounds: Omittable[Rect] = Field(default_factory=lambda: UNSET)
    child_count: Annotated[int, Field(ge=0)]
    returned_child_indices: Annotated[list[Annotated[int, Field(ge=0, le=4_999)]], Field(max_length=200)]
    protected: bool


class SemanticExportSummary(StrictModel):
    observation_id: StateId
    lane: Literal["semantic"]
    root_id: RootId
    root_generation: Annotated[int, Field(ge=1)]
    created_at: Timestamp
    view: SemanticView
    outline: Annotated[list[SemanticExportNode], Field(max_length=5_000)]
    counts: SemanticCounts
    truncation: SemanticTruncation
    retained: Literal[False]
    osworld_xml: Omittable[ImageOrArtifactPayload] = Field(default_factory=lambda: UNSET)

    @field_validator("osworld_xml")
    @classmethod
    def xml_payload(cls, value):
        if isinstance(value, UnsetType):
            return value
        if value.media_type != ImageMediaType.XML:
            raise ValueError("osworld_xml payload must be application/xml")
        return value


class ActiveWindowScope(StrictModel):
    type: Literal["active_window"]


class RootScope(StrictModel):
    type: Literal["root"]
    root_id: RootId


class DesktopScope(StrictModel):
    type: Literal["desktop"]


SemanticScope = Annotated[
    Union[ActiveWindowScope, RootScope, DesktopScope], Field(discriminator="type")
]


class SemanticObserveRequest(StrictModel):
    scope: SemanticScope
    view: SemanticView = SemanticView.ACTIONABLE
    query: Omittable[Annotated[str, Field(min_length=1, max_length=1_024)]] = Field(default_factory=lambda: UNSET)
    roles: Annotated[
        list[SemanticRole],
        Field(max_length=128, json_schema_extra={"set_like": True}),
    ] = []
    states: Annotated[
        list[SemanticStateName],
        Field(max_length=128, json_schema_extra={"set_like": True}),
    ] = []
    retain: bool = True
    max_nodes: Annotated[int, Field(ge=1, le=5_000)] = 1_000
    max_depth: Annotated[int, Field(ge=1, le=100)] = 25
    name_limit: Annotated[int, Field(ge=0, le=4_096)] = 512
    description_limit: Annotated[int, Field(ge=0, le=65_536)] = 2_048
    value_limit: Annotated[int, Field(ge=0, le=65_536)] = 2_048
    context_name_limit: Annotated[int, Field(ge=0, le=4_096)] = 256
    deadline_ms: Annotated[int, Field(ge=100, le=30_000)] = 10_000


class RetainedSemanticObserveData(StrictModel):
    retained: Literal[True]
    state: SemanticStateSummary


class ExportSemanticObserveData(StrictModel):
    retained: Literal[False]
    export: SemanticExportSummary


SemanticObserveData = Annotated[
    Union[RetainedSemanticObserveData, ExportSemanticObserveData],
    Field(discriminator="retained"),
]


class VisualGeometry(StrictModel):
    image_width_px: Annotated[int, Field(ge=1, le=1_000_000)]
    image_height_px: Annotated[int, Field(ge=1, le=1_000_000)]
    capture_origin_desktop_px: IntPoint
    capture_bounds_desktop_px: IntRect
    display_scale: Annotated[float, Field(gt=0, le=1_000)]
    model_image_width_px: Omittable[Annotated[int, Field(ge=1, le=1_000_000)]] = Field(default_factory=lambda: UNSET)
    model_image_height_px: Omittable[Annotated[int, Field(ge=1, le=1_000_000)]] = Field(default_factory=lambda: UNSET)
    model_to_capture_transform: Omittable[AffineTransform] = Field(default_factory=lambda: UNSET)
    capture_to_desktop_transform: AffineTransform
    display_id: Omittable[Annotated[str, Field(min_length=1, max_length=256)]] = Field(default_factory=lambda: UNSET)
    rounding_rule: RoundingRule

    @model_validator(mode="after")
    def model_geometry_complete(self):
        supplied = (
            not isinstance(self.model_image_width_px, UnsetType),
            not isinstance(self.model_image_height_px, UnsetType),
            not isinstance(self.model_to_capture_transform, UnsetType),
        )
        if len(set(supplied)) != 1:
            raise ValueError("model geometry fields must be supplied together")
        return self


class CursorMetadata(StrictModel):
    system_cursor_included: bool
    cursor_position_desktop_px: Omittable[IntPoint] = Field(default_factory=lambda: UNSET)
    composition_confirmed: bool


class VisualStateSummary(StrictModel):
    header: StateHeader
    image: ImageOrArtifactPayload
    geometry: VisualGeometry
    capture_backend: Annotated[str, Field(min_length=1, max_length=64)]
    cursor: CursorMetadata
    base_state_id: Omittable[StateId] = Field(default_factory=lambda: UNSET)
    base_region_capture_px: Omittable[IntRect] = Field(default_factory=lambda: UNSET)
    derived_to_base_transform: Omittable[AffineTransform] = Field(default_factory=lambda: UNSET)
    predecessor_state_id: Omittable[StateId] = Field(default_factory=lambda: UNSET)

    @field_validator("header")
    @classmethod
    def visual_header(cls, value: StateHeader) -> StateHeader:
        if value.lane != Lane.VISUAL:
            raise ValueError("visual state header must use visual lane")
        return value


class VisualCaptureQuery(StrictModel):
    root_id: Omittable[RootId] = Field(default_factory=lambda: UNSET)
    display_id: Omittable[Annotated[str, Field(min_length=1, max_length=256)]] = Field(default_factory=lambda: UNSET)
    media_type: Literal["image/png", "image/jpeg"] = "image/png"
    model_width: Omittable[Annotated[int, Field(ge=1, le=1_000_000)]] = Field(default_factory=lambda: UNSET)
    deadline_ms: Annotated[int, Field(ge=100, le=30_000)] = 10_000

    @model_validator(mode="after")
    def one_capture_root(self):
        if not isinstance(self.root_id, UnsetType) and not isinstance(self.display_id, UnsetType):
            raise ValueError("root_id and display_id are mutually exclusive")
        return self


class VisualCaptureData(StrictModel):
    state: VisualStateSummary


class DisplayGeometry(StrictModel):
    display_id: Annotated[str, Field(min_length=1, max_length=256)]
    bounds_desktop_px: IntRect
    scale: Annotated[float, Field(gt=0, le=1_000)]
    primary: bool


class ScreenGeometryData(StrictModel):
    virtual_screen_bounds_desktop_px: IntRect
    displays: Annotated[list[DisplayGeometry], Field(min_length=1, max_length=64)]
    coordinate_unit: Literal["desktop_px"]


class CoordinateRect(StrictModel):
    space: CoordinateSpace
    x: float
    y: float
    width: Annotated[float, Field(gt=0, le=1_000_000_000)]
    height: Annotated[float, Field(gt=0, le=1_000_000_000)]


class ZoomRequest(StrictModel):
    state_id: StateId
    region: CoordinateRect
    output_width: Annotated[int, Field(ge=1, le=1_000_000)]
    allow_clip: bool = False
    media_type: Literal["image/png", "image/jpeg"] = "image/png"


class ZoomData(StrictModel):
    state: VisualStateSummary


class NodeCropRequest(StrictModel):
    semantic_state_id: StateId
    ref: ElementRef
    visual_state_id: StateId
    padding_px: Annotated[int, Field(ge=0, le=4_096)] = 0
    output_width: Omittable[Annotated[int, Field(ge=1, le=1_000_000)]] = Field(default_factory=lambda: UNSET)
    allow_clip: bool = False
    media_type: Literal["image/png", "image/jpeg"] = "image/png"


class NodeCropData(StrictModel):
    state: VisualStateSummary
    semantic_state_id: StateId
    ref: ElementRef
    source_bounds_desktop_px: Rect


PageCursor = Annotated[str, Field(min_length=1, max_length=4_096, pattern=r"^[\x20-\x7E]+$")]


class PageInfo(StrictModel):
    next_cursor: Omittable[PageCursor] = Field(default_factory=lambda: UNSET)
    complete: bool


class SemanticSearchRequest(StrictModel):
    state_id: StateId
    query: Annotated[str, Field(min_length=1, max_length=1_024)]
    roles: Annotated[
        list[SemanticRole],
        Field(max_length=128, json_schema_extra={"set_like": True}),
    ] = []
    states: Annotated[
        list[SemanticStateName],
        Field(max_length=128, json_schema_extra={"set_like": True}),
    ] = []
    limit: Annotated[int, Field(ge=1, le=200)] = 20
    cursor: Omittable[PageCursor] = Field(default_factory=lambda: UNSET)


class MatchedField(str, Enum):
    NAME = "name"
    DESCRIPTION = "description"
    VALUE = "value"
    TEXT = "text"
    ROLE = "role"


class SemanticSearchMatch(StrictModel):
    node: SemanticNode
    matched_fields: Annotated[list[MatchedField], Field(min_length=1, max_length=5)]
    ancestor_refs: Annotated[list[ElementRef], Field(max_length=100)]
    rank: Annotated[int, Field(ge=1)]
    rank_reason: Annotated[str, Field(min_length=1, max_length=256)]


class SemanticSearchData(StrictModel):
    state_id: StateId
    matches: Annotated[list[SemanticSearchMatch], Field(max_length=200)]
    page: PageInfo


class SemanticExpandRequest(StrictModel):
    state_id: StateId
    ref: ElementRef
    depth: Annotated[int, Field(ge=1, le=100)] = 1
    max_nodes: Annotated[int, Field(ge=1, le=200)] = 100
    cursor: Omittable[PageCursor] = Field(default_factory=lambda: UNSET)
    refresh: bool = False


class SemanticExpandData(StrictModel):
    base_state_id: StateId
    result_state_id: StateId
    root_ref: ElementRef
    nodes: Annotated[list[SemanticNode], Field(max_length=200)]
    page: PageInfo
    refreshed: bool


class InspectField(str, Enum):
    NAME = "name"
    DESCRIPTION = "description"
    ROLE = "role"
    VALUE = "value"
    TEXT = "text"
    STATES = "states"
    ACTIONS = "actions"
    BOUNDS = "bounds"
    CHILDREN = "children"
    SELECTION = "selection"
    FOCUS = "focus"


class SemanticInspectRequest(StrictModel):
    state_id: StateId
    ref: ElementRef
    fields: Annotated[
        list[InspectField],
        Field(
            min_length=1,
            max_length=32,
            json_schema_extra={"set_like": True},
        ),
    ]
    refresh: bool = False


class SemanticInspectData(StrictModel):
    base_state_id: StateId
    result_state_id: StateId
    node: SemanticNode
    field_status: dict[str, ProtectedFieldState]
    refreshed: bool


class SemanticReadTextRequest(StrictModel):
    state_id: StateId
    ref: ElementRef
    offset: Annotated[int, Field(ge=0)] = 0
    length: Annotated[int, Field(ge=1, le=65_536)] = 4_096
    source: Literal["snapshot", "live"] = "snapshot"


class SemanticReadTextData(StrictModel):
    base_state_id: StateId
    result_state_id: StateId
    ref: ElementRef
    text: SemanticFieldBoundedText65536
    offset: Annotated[int, Field(ge=0)]
    next_offset: Annotated[int, Field(ge=0)]
    complete: bool
    source: Literal["snapshot", "live"]
