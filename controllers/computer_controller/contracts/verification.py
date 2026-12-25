"""Verification condition and expectation contracts."""

from __future__ import annotations

from enum import Enum
from typing import Annotated, Literal, Union

import re2
from pydantic import Field, model_validator

from .base import UNSET, Omittable, StrictModel, UnsetType
from .scalars import ElementRef, JsonSafeScalar, RootId, StateId
from .states import SemanticRole, SemanticStateName
from .targets import CoordinateRegion


class TextMatch(str, Enum):
    EQUALS = "equals"
    CONTAINS = "contains"
    PREFIX = "prefix"
    SUFFIX = "suffix"
    REGEX = "regex"


class BrowserMatch(str, Enum):
    EQUALS = "equals"
    CONTAINS = "contains"
    PREFIX = "prefix"
    REGEX = "regex"


def _validate_re2_pattern(value: str) -> None:
    if len(value) > 1_024:
        raise ValueError("regex is limited to 1024 characters")
    try:
        re2.compile(value)
    except re2.error as exc:
        raise ValueError("regex is not valid RE2 syntax") from exc


class TextVerificationCondition(StrictModel):
    type: Literal["text"]
    source: Literal["semantic"]
    value: Annotated[str, Field(min_length=1, max_length=65_536)]
    match: TextMatch = TextMatch.CONTAINS
    present: bool = True
    ref: Omittable[ElementRef] = Field(default_factory=lambda: UNSET)

    @model_validator(mode="after")
    def validate_pattern(self):
        if self.match == TextMatch.REGEX:
            _validate_re2_pattern(self.value)
        return self


class RoleVerificationCondition(StrictModel):
    type: Literal["role"]
    source: Literal["semantic"]
    role: SemanticRole
    present: bool = True


class NodeVerificationCondition(StrictModel):
    type: Literal["node"]
    source: Literal["semantic"]
    ref: Omittable[ElementRef] = Field(default_factory=lambda: UNSET)
    query: Omittable[Annotated[str, Field(min_length=1, max_length=1_024)]] = Field(default_factory=lambda: UNSET)
    exists: bool

    @model_validator(mode="after")
    def exactly_one_locator(self):
        if isinstance(self.ref, UnsetType) == isinstance(self.query, UnsetType):
            raise ValueError("node verification requires exactly one of ref or query")
        return self


class StateVerificationCondition(StrictModel):
    type: Literal["state"]
    source: Literal["semantic"]
    ref: ElementRef
    name: SemanticStateName
    equals: JsonSafeScalar


class ValueMatch(str, Enum):
    EQUALS = "equals"
    CONTAINS = "contains"


class ValueVerificationCondition(StrictModel):
    type: Literal["value"]
    source: Literal["semantic"]
    ref: ElementRef
    value: JsonSafeScalar
    match: ValueMatch = ValueMatch.EQUALS


class FocusVerificationCondition(StrictModel):
    type: Literal["focus"]
    source: Literal["semantic"]
    ref: Omittable[ElementRef] = Field(default_factory=lambda: UNSET)
    changed: Omittable[bool] = True
    focused: Omittable[bool] = Field(default_factory=lambda: UNSET)

    @model_validator(mode="after")
    def at_least_one_assertion(self):
        if isinstance(self.changed, UnsetType) and isinstance(self.focused, UnsetType):
            raise ValueError("focus verification requires changed or focused")
        return self


class SelectionVerificationCondition(StrictModel):
    type: Literal["selection"]
    source: Literal["semantic"]
    ref: ElementRef
    selected: bool


class RootVerificationCondition(StrictModel):
    type: Literal["root"]
    source: Literal["semantic"]
    root_id: Omittable[RootId] = Field(default_factory=lambda: UNSET)
    exists: bool


class VisualMetric(str, Enum):
    PIXEL_RATIO = "pixel_ratio"
    MEAN_ABSOLUTE_ERROR = "mean_absolute_error"
    STRUCTURAL_SIMILARITY = "structural_similarity"


class RegionChangedCondition(StrictModel):
    type: Literal["region_changed"]
    source: Literal["visual"]
    region: CoordinateRegion
    metric: VisualMetric = VisualMetric.PIXEL_RATIO
    threshold: Annotated[float, Field(ge=0, le=1)]


class TemplateCondition(StrictModel):
    type: Literal["template"]
    source: Literal["visual"]
    template_state_id: StateId
    region: Omittable[CoordinateRegion] = Field(default_factory=lambda: UNSET)
    present: bool
    threshold: Annotated[float, Field(ge=0, le=1)]


class RegionStableCondition(StrictModel):
    type: Literal["region_stable"]
    source: Literal["visual"]
    region: CoordinateRegion
    duration_ms: Annotated[int, Field(ge=25, le=120_000)]
    metric: VisualMetric = VisualMetric.PIXEL_RATIO
    threshold: Annotated[float, Field(ge=0, le=1)]


class BrowserUrlCondition(StrictModel):
    type: Literal["url"]
    source: Literal["browser"]
    value: Annotated[str, Field(min_length=1, max_length=8_192)]
    match: BrowserMatch = BrowserMatch.EQUALS

    @model_validator(mode="after")
    def validate_pattern(self):
        if self.match == BrowserMatch.REGEX:
            _validate_re2_pattern(self.value)
        return self


class BrowserDomExistsCondition(StrictModel):
    type: Literal["dom_exists"]
    source: Literal["browser"]
    selector: Annotated[str, Field(min_length=1, max_length=4_096)]
    exists: bool


class BrowserDomTextCondition(StrictModel):
    type: Literal["dom_text"]
    source: Literal["browser"]
    selector: Omittable[Annotated[str, Field(min_length=1, max_length=4_096)]] = Field(default_factory=lambda: UNSET)
    value: Annotated[str, Field(min_length=1, max_length=65_536)]
    match: BrowserMatch = BrowserMatch.CONTAINS

    @model_validator(mode="after")
    def validate_pattern(self):
        if self.match == BrowserMatch.REGEX:
            _validate_re2_pattern(self.value)
        return self


class BrowserAttributeCondition(StrictModel):
    type: Literal["attribute"]
    source: Literal["browser"]
    selector: Annotated[str, Field(min_length=1, max_length=4_096)]
    name: Annotated[str, Field(min_length=1, max_length=256)]
    value: Omittable[Annotated[str, Field(max_length=65_536)]] = Field(default_factory=lambda: UNSET)
    exists: bool = True


class BrowserLoadState(str, Enum):
    DOM_CONTENT_LOADED = "dom_content_loaded"
    LOAD = "load"
    NETWORK_IDLE = "network_idle"


class BrowserLoadCondition(StrictModel):
    type: Literal["page_load"]
    source: Literal["browser"]
    state: BrowserLoadState


SemanticVerificationCondition = Annotated[
    Union[
        TextVerificationCondition,
        RoleVerificationCondition,
        NodeVerificationCondition,
        StateVerificationCondition,
        ValueVerificationCondition,
        FocusVerificationCondition,
        SelectionVerificationCondition,
        RootVerificationCondition,
    ],
    Field(discriminator="type"),
]
VisualVerificationCondition = Annotated[
    Union[
        RegionChangedCondition,
        TemplateCondition,
        RegionStableCondition,
    ],
    Field(discriminator="type"),
]
BrowserVerificationCondition = Annotated[
    Union[
        BrowserUrlCondition,
        BrowserDomExistsCondition,
        BrowserDomTextCondition,
        BrowserAttributeCondition,
        BrowserLoadCondition,
    ],
    Field(discriminator="type"),
]
VerificationCondition = Annotated[
    Union[
        TextVerificationCondition,
        RoleVerificationCondition,
        NodeVerificationCondition,
        StateVerificationCondition,
        ValueVerificationCondition,
        FocusVerificationCondition,
        SelectionVerificationCondition,
        RootVerificationCondition,
        RegionChangedCondition,
        TemplateCondition,
        RegionStableCondition,
        BrowserUrlCondition,
        BrowserDomExistsCondition,
        BrowserDomTextCondition,
        BrowserAttributeCondition,
        BrowserLoadCondition,
    ],
    Field(discriminator="type"),
]


class Expectation(StrictModel):
    all: Omittable[Annotated[list[VerificationCondition], Field(min_length=1, max_length=20)]] = Field(default_factory=lambda: UNSET)
    any: Omittable[Annotated[list[VerificationCondition], Field(min_length=1, max_length=20)]] = Field(default_factory=lambda: UNSET)
    timeout_ms: Annotated[int, Field(ge=100, le=120_000)] = 10_000
    poll_interval_ms: Annotated[int, Field(ge=25, le=10_000)] = 250
    allow_preexisting: bool = False

    @model_validator(mode="after")
    def exactly_one_mode(self):
        if isinstance(self.all, UnsetType) == isinstance(self.any, UnsetType):
            raise ValueError("expectation requires exactly one of all or any")
        return self

    def conditions(self) -> tuple[VerificationCondition, ...]:
        selected = self.all if not isinstance(self.all, UnsetType) else self.any
        return tuple(selected)
