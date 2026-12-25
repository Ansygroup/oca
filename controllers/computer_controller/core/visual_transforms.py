"""Platform-neutral visual coordinate transforms and grounding primitives."""

from __future__ import annotations

import math
from dataclasses import dataclass

from computer_controller.contracts.base import UnsetType
from computer_controller.contracts.scalars import (
    AffineTransform,
    CoordinateSpace,
    IntPoint,
    IntRect,
    Point,
    Rect,
    RegionAnchor,
    RoundingRule,
)
from computer_controller.contracts.states import VisualGeometry
from computer_controller.contracts.targets import (
    CoordinatePoint,
    VisualPointTarget,
    VisualRegionTarget,
)


_DETERMINANT_RELATIVE_TOLERANCE = 1e-12


class VisualTransformError(ValueError):
    """Base class for deterministic visual transform refusals."""


class NonInvertibleTransformError(VisualTransformError):
    pass


class UnsupportedCoordinateSpaceError(VisualTransformError):
    pass


class VisualPointOutOfBoundsError(VisualTransformError):
    pass


@dataclass(frozen=True)
class ResolvedVisualPoint:
    """One source point mapped without intermediate rounding."""

    source: CoordinatePoint
    model: Point | None
    capture: Point
    desktop_unrounded: Point
    desktop: IntPoint


def apply_transform(transform: AffineTransform, point: Point) -> Point:
    return Point(
        x=transform.a * point.x + transform.c * point.y + transform.tx,
        y=transform.b * point.x + transform.d * point.y + transform.ty,
    )


def compose_transforms(
    outer: AffineTransform,
    inner: AffineTransform,
) -> AffineTransform:
    """Return a transform equivalent to ``outer(inner(point))``."""

    return AffineTransform(
        a=outer.a * inner.a + outer.c * inner.b,
        b=outer.b * inner.a + outer.d * inner.b,
        c=outer.a * inner.c + outer.c * inner.d,
        d=outer.b * inner.c + outer.d * inner.d,
        tx=outer.a * inner.tx + outer.c * inner.ty + outer.tx,
        ty=outer.b * inner.tx + outer.d * inner.ty + outer.ty,
    )


def invert_transform(transform: AffineTransform) -> AffineTransform:
    determinant = transform.a * transform.d - transform.b * transform.c
    scale = max(
        abs(transform.a * transform.d),
        abs(transform.b * transform.c),
        1.0,
    )
    if abs(determinant) <= _DETERMINANT_RELATIVE_TOLERANCE * scale:
        raise NonInvertibleTransformError("required affine transform is non-invertible")
    return AffineTransform(
        a=transform.d / determinant,
        b=-transform.b / determinant,
        c=-transform.c / determinant,
        d=transform.a / determinant,
        tx=(transform.c * transform.ty - transform.d * transform.tx)
        / determinant,
        ty=(transform.b * transform.tx - transform.a * transform.ty)
        / determinant,
    )


def round_coordinate(value: float, rule: RoundingRule) -> int:
    if rule == RoundingRule.NEAREST_HALF_AWAY_FROM_ZERO:
        return int(math.copysign(math.floor(abs(value) + 0.5), value))
    if rule == RoundingRule.FLOOR:
        return math.floor(value)
    if rule == RoundingRule.CEIL:
        return math.ceil(value)
    raise VisualTransformError(f"unsupported rounding rule: {rule!r}")


def round_point(point: Point, rule: RoundingRule) -> IntPoint:
    return IntPoint(
        x=round_coordinate(point.x, rule),
        y=round_coordinate(point.y, rule),
    )


def anchor_point(target: VisualPointTarget | VisualRegionTarget) -> CoordinatePoint:
    if isinstance(target, VisualPointTarget):
        return target.point
    region = target.region
    horizontal, vertical = {
        RegionAnchor.CENTER: (0.5, 0.5),
        RegionAnchor.TOP_LEFT: (0.0, 0.0),
        RegionAnchor.TOP: (0.5, 0.0),
        RegionAnchor.TOP_RIGHT: (1.0, 0.0),
        RegionAnchor.LEFT: (0.0, 0.5),
        RegionAnchor.RIGHT: (1.0, 0.5),
        RegionAnchor.BOTTOM_LEFT: (0.0, 1.0),
        RegionAnchor.BOTTOM: (0.5, 1.0),
        RegionAnchor.BOTTOM_RIGHT: (1.0, 1.0),
    }[region.anchor]
    return CoordinatePoint(
        space=region.space,
        x=_anchor_coordinate(region.x, region.width, horizontal),
        y=_anchor_coordinate(region.y, region.height, vertical),
    )


def _anchor_coordinate(origin: float, extent: float, factor: float) -> float:
    """Keep anchors on samples inside a half-open pixel region."""

    if extent <= 1.0:
        return origin
    if factor == 1.0:
        return origin + max(0.0, extent - 1.0)
    return origin + extent * factor


def point_inside_rect(point: Point, rect: Rect | IntRect) -> bool:
    return (
        rect.x <= point.x < rect.x + rect.width
        and rect.y <= point.y < rect.y + rect.height
    )


def resolve_visual_point(
    target: VisualPointTarget | VisualRegionTarget,
    geometry: VisualGeometry,
    *,
    display_bounds_desktop_px: IntRect | None = None,
) -> ResolvedVisualPoint:
    source = anchor_point(target)
    raw = Point(x=source.x, y=source.y)
    capture_to_desktop = geometry.capture_to_desktop_transform
    desktop_to_capture = invert_transform(capture_to_desktop)
    model: Point | None = None

    if source.space == CoordinateSpace.CAPTURE_PX:
        capture = raw
        desktop = apply_transform(capture_to_desktop, capture)
    elif source.space == CoordinateSpace.MODEL_PX:
        if isinstance(geometry.model_to_capture_transform, UnsetType):
            raise UnsupportedCoordinateSpaceError(
                "model_px requires recorded model geometry"
            )
        model = raw
        capture = apply_transform(geometry.model_to_capture_transform, model)
        desktop = apply_transform(capture_to_desktop, capture)
    elif source.space == CoordinateSpace.DESKTOP_PX:
        desktop = raw
        capture = apply_transform(desktop_to_capture, desktop)
    elif source.space == CoordinateSpace.DISPLAY_PX:
        if (
            isinstance(geometry.display_id, UnsetType)
            or display_bounds_desktop_px is None
        ):
            raise UnsupportedCoordinateSpaceError(
                "display_px requires an unambiguous display and its bounds"
            )
        if not point_inside_rect(
            raw,
            IntRect(
                x=0,
                y=0,
                width=display_bounds_desktop_px.width,
                height=display_bounds_desktop_px.height,
            ),
        ):
            raise VisualPointOutOfBoundsError("display point is outside the display")
        desktop = Point(
            x=display_bounds_desktop_px.x + raw.x,
            y=display_bounds_desktop_px.y + raw.y,
        )
        capture = apply_transform(desktop_to_capture, desktop)
    else:
        raise UnsupportedCoordinateSpaceError(
            f"unsupported coordinate space: {source.space!r}"
        )

    capture_rect = IntRect(
        x=0,
        y=0,
        width=geometry.image_width_px,
        height=geometry.image_height_px,
    )
    if not point_inside_rect(capture, capture_rect):
        raise VisualPointOutOfBoundsError("point is outside the base capture")

    return ResolvedVisualPoint(
        source=source,
        model=model,
        capture=capture,
        desktop_unrounded=desktop,
        desktop=round_point(desktop, geometry.rounding_rule),
    )


__all__ = [
    "NonInvertibleTransformError",
    "ResolvedVisualPoint",
    "UnsupportedCoordinateSpaceError",
    "VisualPointOutOfBoundsError",
    "VisualTransformError",
    "anchor_point",
    "apply_transform",
    "compose_transforms",
    "invert_transform",
    "point_inside_rect",
    "resolve_visual_point",
    "round_coordinate",
    "round_point",
]
