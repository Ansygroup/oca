import unittest

from computer_controller.contracts.base import UnsetType
from computer_controller.contracts.scalars import (
    AffineTransform,
    CoordinateSpace,
    IntRect,
    Point,
    RegionAnchor,
    RoundingRule,
)
from computer_controller.contracts.states import VisualGeometry
from computer_controller.contracts.targets import (
    CoordinatePoint,
    CoordinateRegion,
    VisualPointTarget,
    VisualRegionTarget,
)
from computer_controller.core.visual_transforms import (
    NonInvertibleTransformError,
    UnsupportedCoordinateSpaceError,
    VisualPointOutOfBoundsError,
    anchor_point,
    apply_transform,
    compose_transforms,
    invert_transform,
    resolve_visual_point,
    round_coordinate,
)


def geometry(**overrides) -> VisualGeometry:
    values = {
        "image_width_px": 200,
        "image_height_px": 100,
        "capture_origin_desktop_px": {"x": -300, "y": 50},
        "capture_bounds_desktop_px": {
            "x": -300,
            "y": 50,
            "width": 400,
            "height": 200,
        },
        "display_scale": 2.0,
        "capture_to_desktop_transform": AffineTransform(
            a=2.0,
            b=0.0,
            c=0.0,
            d=2.0,
            tx=-300.0,
            ty=50.0,
        ),
        "rounding_rule": RoundingRule.NEAREST_HALF_AWAY_FROM_ZERO,
    }
    values.update(overrides)
    return VisualGeometry(**values)


def point(space: CoordinateSpace, x: float, y: float) -> VisualPointTarget:
    return VisualPointTarget(point=CoordinatePoint(space=space, x=x, y=y))


class AffineTransformTests(unittest.TestCase):
    def test_inverse_and_composition_round_trip_negative_origin(self):
        transform = geometry().capture_to_desktop_transform
        inverse = invert_transform(transform)
        source = Point(x=12.25, y=9.75)
        desktop = apply_transform(transform, source)
        restored = apply_transform(inverse, desktop)
        self.assertAlmostEqual(restored.x, source.x)
        self.assertAlmostEqual(restored.y, source.y)

        identity = compose_transforms(inverse, transform)
        mapped = apply_transform(identity, source)
        self.assertAlmostEqual(mapped.x, source.x)
        self.assertAlmostEqual(mapped.y, source.y)

    def test_noninvertible_and_near_noninvertible_transforms_fail(self):
        for transform in (
            AffineTransform(a=1, b=2, c=2, d=4, tx=0, ty=0),
            AffineTransform(a=1, b=1, c=1, d=1 + 1e-14, tx=0, ty=0),
        ):
            with self.subTest(transform=transform), self.assertRaises(
                NonInvertibleTransformError
            ):
                invert_transform(transform)

    def test_rounding_rules_include_negative_half_boundaries(self):
        expected = {
            RoundingRule.NEAREST_HALF_AWAY_FROM_ZERO: (2, -2),
            RoundingRule.FLOOR: (1, -2),
            RoundingRule.CEIL: (2, -1),
        }
        for rule, values in expected.items():
            with self.subTest(rule=rule):
                self.assertEqual(round_coordinate(1.5, rule), values[0])
                self.assertEqual(round_coordinate(-1.5, rule), values[1])


class VisualPointResolutionTests(unittest.TestCase):
    def test_capture_model_desktop_and_display_spaces_converge(self):
        current = geometry(
            display_id="display-left",
            model_image_width_px=100,
            model_image_height_px=50,
            model_to_capture_transform=AffineTransform(
                a=2.0,
                b=0.0,
                c=0.0,
                d=2.0,
                tx=0.0,
                ty=0.0,
            ),
        )
        targets = (
            point(CoordinateSpace.CAPTURE_PX, 20, 10),
            point(CoordinateSpace.MODEL_PX, 10, 5),
            point(CoordinateSpace.DESKTOP_PX, -260, 70),
            point(CoordinateSpace.DISPLAY_PX, 40, 20),
        )
        display = IntRect(x=-300, y=50, width=400, height=200)
        for target in targets:
            with self.subTest(space=target.point.space):
                resolved = resolve_visual_point(
                    target,
                    current,
                    display_bounds_desktop_px=display,
                )
                self.assertEqual(resolved.capture, Point(x=20, y=10))
                self.assertEqual(resolved.desktop.x, -260)
                self.assertEqual(resolved.desktop.y, 70)
        self.assertIsInstance(
            resolve_visual_point(targets[0], current).model,
            type(None),
        )
        self.assertNotIsInstance(
            resolve_visual_point(targets[1], current).model,
            UnsetType,
        )

    def test_region_anchor_is_resolved_before_transform(self):
        target = VisualRegionTarget(
            region=CoordinateRegion(
                space=CoordinateSpace.CAPTURE_PX,
                x=10,
                y=20,
                width=40,
                height=20,
                anchor=RegionAnchor.BOTTOM_RIGHT,
            )
        )
        self.assertEqual(
            anchor_point(target),
            CoordinatePoint(
                space=CoordinateSpace.CAPTURE_PX,
                x=49,
                y=39,
            ),
        )
        resolved = resolve_visual_point(target, geometry())
        self.assertEqual(resolved.capture, Point(x=49, y=39))
        self.assertEqual((resolved.desktop.x, resolved.desktop.y), (-202, 128))

    def test_full_capture_edge_anchors_resolve_to_included_pixels(self):
        current = geometry()
        cases = {
            RegionAnchor.TOP_RIGHT: (199, 0),
            RegionAnchor.RIGHT: (199, 50),
            RegionAnchor.BOTTOM_LEFT: (0, 99),
            RegionAnchor.BOTTOM: (100, 99),
            RegionAnchor.BOTTOM_RIGHT: (199, 99),
        }
        for anchor, expected in cases.items():
            with self.subTest(anchor=anchor):
                target = VisualRegionTarget(
                    region=CoordinateRegion(
                        space=CoordinateSpace.CAPTURE_PX,
                        x=0,
                        y=0,
                        width=200,
                        height=100,
                        anchor=anchor,
                    )
                )
                resolved = resolve_visual_point(target, current)
                self.assertEqual(
                    resolved.capture,
                    Point(x=expected[0], y=expected[1]),
                )

    def test_one_pixel_bottom_right_anchor_stays_on_its_only_pixel(self):
        target = VisualRegionTarget(
            region=CoordinateRegion(
                space=CoordinateSpace.CAPTURE_PX,
                x=199,
                y=99,
                width=1,
                height=1,
                anchor=RegionAnchor.BOTTOM_RIGHT,
            )
        )
        self.assertEqual(
            resolve_visual_point(target, geometry()).capture,
            Point(x=199, y=99),
        )

    def test_one_pixel_region_anchors_stay_inside_after_final_rounding(self):
        current = geometry(
            capture_origin_desktop_px={"x": 0, "y": 0},
            capture_bounds_desktop_px={
                "x": 0,
                "y": 0,
                "width": 200,
                "height": 100,
            },
            display_scale=1,
            capture_to_desktop_transform=AffineTransform(
                a=1,
                b=0,
                c=0,
                d=1,
                tx=0,
                ty=0,
            ),
        )
        for anchor in RegionAnchor:
            with self.subTest(anchor=anchor):
                target = VisualRegionTarget(
                    region=CoordinateRegion(
                        space=CoordinateSpace.CAPTURE_PX,
                        x=10,
                        y=20,
                        width=1,
                        height=1,
                        anchor=anchor,
                    )
                )
                resolved = resolve_visual_point(target, current)
                self.assertEqual(resolved.capture, Point(x=10, y=20))
                self.assertEqual((resolved.desktop.x, resolved.desktop.y), (10, 20))

    def test_half_open_capture_bounds_reject_edges_and_outside_points(self):
        for target in (
            point(CoordinateSpace.CAPTURE_PX, 200, 10),
            point(CoordinateSpace.CAPTURE_PX, 10, 100),
            point(CoordinateSpace.CAPTURE_PX, -0.1, 10),
            point(CoordinateSpace.DESKTOP_PX, 100, 50),
        ):
            with self.subTest(target=target), self.assertRaises(
                VisualPointOutOfBoundsError
            ):
                resolve_visual_point(target, geometry())

    def test_missing_model_or_display_context_fails_closed(self):
        with self.assertRaises(UnsupportedCoordinateSpaceError):
            resolve_visual_point(
                point(CoordinateSpace.MODEL_PX, 1, 1),
                geometry(),
            )
        with self.assertRaises(UnsupportedCoordinateSpaceError):
            resolve_visual_point(
                point(CoordinateSpace.DISPLAY_PX, 1, 1),
                geometry(),
            )

    def test_display_local_bounds_are_checked_before_mapping(self):
        current = geometry(display_id="display-left")
        with self.assertRaises(VisualPointOutOfBoundsError):
            resolve_visual_point(
                point(CoordinateSpace.DISPLAY_PX, 400, 0),
                current,
                display_bounds_desktop_px=IntRect(
                    x=-300,
                    y=50,
                    width=400,
                    height=200,
                ),
            )


if __name__ == "__main__":
    unittest.main()
