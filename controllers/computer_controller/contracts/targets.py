"""Closed action target union."""

from __future__ import annotations

from collections.abc import Mapping
from typing import Annotated, Any, Literal, Union

from pydantic import Discriminator, Field, Tag

from .base import StrictModel
from .scalars import CoordinateSpace, ElementRef, RegionAnchor, StateId


class SemanticRefTarget(StrictModel):
    ref: ElementRef


class CoordinatePoint(StrictModel):
    space: CoordinateSpace
    x: float
    y: float


class VisualPointTarget(StrictModel):
    point: CoordinatePoint


class CoordinateRegion(StrictModel):
    space: CoordinateSpace
    x: float
    y: float
    width: Annotated[float, Field(gt=0, le=1_000_000_000)]
    height: Annotated[float, Field(gt=0, le=1_000_000_000)]
    anchor: RegionAnchor = RegionAnchor.CENTER


class VisualRegionTarget(StrictModel):
    region: CoordinateRegion


class ZoomPoint(StrictModel):
    zoom_state_id: StateId
    x: float
    y: float


class ZoomPointTarget(StrictModel):
    zoom_point: ZoomPoint


class FocusedTarget(StrictModel):
    focused: Literal[True]


class RootTarget(StrictModel):
    root: Literal[True]


_TARGET_KEYS = ("ref", "point", "region", "zoom_point", "focused", "root")


def _target_discriminator(value: Any) -> str | None:
    if isinstance(value, SemanticRefTarget):
        return "ref"
    if isinstance(value, VisualPointTarget):
        return "point"
    if isinstance(value, VisualRegionTarget):
        return "region"
    if isinstance(value, ZoomPointTarget):
        return "zoom_point"
    if isinstance(value, FocusedTarget):
        return "focused"
    if isinstance(value, RootTarget):
        return "root"
    if isinstance(value, Mapping):
        present = [key for key in _TARGET_KEYS if key in value]
        if len(present) == 1:
            return present[0]
    return None


_RefChoice = Annotated[SemanticRefTarget, Tag("ref")]
_PointChoice = Annotated[VisualPointTarget, Tag("point")]
_RegionChoice = Annotated[VisualRegionTarget, Tag("region")]
_ZoomPointChoice = Annotated[ZoomPointTarget, Tag("zoom_point")]
_FocusedChoice = Annotated[FocusedTarget, Tag("focused")]
_RootChoice = Annotated[RootTarget, Tag("root")]


Target = Annotated[
    Union[
        _RefChoice,
        _PointChoice,
        _RegionChoice,
        _ZoomPointChoice,
        _FocusedChoice,
        _RootChoice,
    ],
    Discriminator(_target_discriminator),
]
VisualPointerTarget = Annotated[
    Union[_PointChoice, _RegionChoice, _ZoomPointChoice],
    Discriminator(_target_discriminator),
]
SemanticTarget = Annotated[
    Union[_RefChoice, _RootChoice],
    Discriminator(_target_discriminator),
]
