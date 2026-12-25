import unittest

from computer_controller.contracts.adapters import (
    AdapterCapabilities,
    AdapterFocusPreflightFacts,
    AdapterPointPreflightFacts,
    AdapterPointerPreflightFacts,
    AdapterVisualPreflightResult,
    AdapterMethod,
    VisualPreflightCheck,
)
from computer_controller.contracts.config import RuntimeConfig
from computer_controller.contracts.base import UNSET
from computer_controller.contracts.errors import ErrorCode
from computer_controller.contracts.execution import PreconditionStatus
from computer_controller.contracts.scalars import IntPoint, Lane, Rect, RoundingRule
from computer_controller.contracts.testing.builders import (
    build_adapter_context,
    build_root_record,
    synthetic_timestamp,
)
from computer_controller.contracts.testing.fakes import RecordingVisualAdapter
from computer_controller.services.visual_preflight import (
    FOCUS_CHECKS,
    POINTER_CHECKS,
    VisualPreflightProtocolError,
    VisualPreflightRejected,
    VisualPreflightService,
)


def preflight_capabilities(
    checks: tuple[VisualPreflightCheck, ...],
) -> AdapterCapabilities:
    return AdapterCapabilities(
        methods=[AdapterMethod.PREFLIGHT_VISUAL],
        visual_preflight_checks=list(checks),
        rounding_rule=RoundingRule.NEAREST_HALF_AWAY_FROM_ZERO,
        platform_details={},
    )


class VisualPreflightServiceTests(unittest.TestCase):
    def setUp(self):
        root = build_root_record(lane=Lane.VISUAL)
        self.bounds = Rect(x=-20, y=10, width=100, height=80)
        self.root = root.model_copy(
            update={
                "descriptor": root.descriptor.model_copy(
                    update={"bounds": self.bounds}
                )
            }
        )
        self.point = IntPoint(x=10, y=20)
        self.context = build_adapter_context(physical=True)
        self.config = RuntimeConfig(visual_geometry_tolerance_px=2)

    def pointer_facts(self, **updates) -> AdapterPointerPreflightFacts:
        values = {
            "kind": "pointer",
            "root_exists": True,
            "root_visible": True,
            "root_minimized": False,
            "current_bounds": self.bounds,
            "points": [
                AdapterPointPreflightFacts(
                    desktop_point=self.point,
                    inside_root=True,
                    hit_root_id=self.root.descriptor.root_id,
                    occluded=False,
                )
            ],
            "observed_at": synthetic_timestamp(),
        }
        values.update(updates)
        return AdapterPointerPreflightFacts(**values)

    def service(self, result, *, checks=POINTER_CHECKS):
        adapter = RecordingVisualAdapter(
            capabilities=preflight_capabilities(checks),
            preflight_visual=AdapterVisualPreflightResult(facts=result),
            observe_semantic=AssertionError(
                "visual preflight must not read semantic state"
            ),
        )
        return VisualPreflightService(
            adapter=adapter,
            config=self.config,
        ), adapter

    def test_pointer_preflight_runs_every_required_check_under_token(self):
        service, adapter = self.service(self.pointer_facts())
        accepted = service.pointer(
            context=self.context,
            root=self.root,
            captured_root_bounds=self.bounds,
            desktop_points=[self.point],
        )
        self.assertEqual(
            [check.status for check in accepted.checks],
            [PreconditionStatus.PASSED] * len(POINTER_CHECKS),
        )
        request = adapter.calls[-1].args[0]
        self.assertEqual(request.target.desktop_points, [self.point])
        self.assertEqual(request.target.geometry_tolerance_px, 2)
        self.assertEqual(
            [call.method for call in adapter.calls],
            ["capabilities", "preflight_visual"],
        )

    def test_pointer_failures_are_typed_and_stop_before_dispatch(self):
        cases = (
            (
                self.pointer_facts(
                    root_exists=False,
                    current_bounds=UNSET,
                ),
                ErrorCode.VISUAL_TARGET_STALE,
            ),
            (
                self.pointer_facts(
                    current_bounds=Rect(x=-17, y=10, width=100, height=80)
                ),
                ErrorCode.VISUAL_GEOMETRY_CHANGED,
            ),
            (
                self.pointer_facts(
                    points=[
                        AdapterPointPreflightFacts(
                            desktop_point=self.point,
                            inside_root=True,
                            hit_root_id="root_synthetic_2",
                            occluded=False,
                        )
                    ]
                ),
                ErrorCode.VISUAL_TARGET_OCCLUDED,
            ),
            (
                self.pointer_facts(
                    points=[
                        AdapterPointPreflightFacts(
                            desktop_point=self.point,
                            inside_root=True,
                            hit_root_id=self.root.descriptor.root_id,
                            occluded=True,
                            occluder_class="window",
                        )
                    ]
                ),
                ErrorCode.VISUAL_TARGET_OCCLUDED,
            ),
            (
                self.pointer_facts(root_visible=False),
                ErrorCode.VISUAL_TARGET_STALE,
            ),
            (
                self.pointer_facts(root_minimized=True),
                ErrorCode.VISUAL_TARGET_STALE,
            ),
            (
                self.pointer_facts(
                    points=[
                        AdapterPointPreflightFacts(
                            desktop_point=self.point,
                            inside_root=False,
                            hit_root_id=self.root.descriptor.root_id,
                            occluded=False,
                        )
                    ]
                ),
                ErrorCode.VISUAL_TARGET_STALE,
            ),
        )
        for facts, expected_code in cases:
            with self.subTest(expected_code=expected_code):
                service, adapter = self.service(facts)
                with self.assertRaises(VisualPreflightRejected) as raised:
                    service.pointer(
                        context=self.context,
                        root=self.root,
                        captured_root_bounds=self.bounds,
                        desktop_points=[self.point],
                    )
                self.assertEqual(raised.exception.error.code, expected_code)
                self.assertTrue(
                    any(
                        check.status == PreconditionStatus.FAILED
                        for check in raised.exception.checks
                    )
                )
                self.assertNotIn(
                    "dispatch_pointer",
                    [call.method for call in adapter.calls],
                )

    def test_missing_preflight_capability_fails_closed(self):
        adapter = RecordingVisualAdapter(
            capabilities=AdapterCapabilities(
                methods=[],
                rounding_rule=RoundingRule.NEAREST_HALF_AWAY_FROM_ZERO,
                platform_details={},
            )
        )
        service = VisualPreflightService(adapter=adapter, config=self.config)
        with self.assertRaises(VisualPreflightRejected) as raised:
            service.pointer(
                context=self.context,
                root=self.root,
                captured_root_bounds=self.bounds,
                desktop_points=[self.point],
            )
        self.assertEqual(
            raised.exception.error.code,
            ErrorCode.UNSUPPORTED_CAPABILITY,
        )
        self.assertEqual(
            [call.method for call in adapter.calls],
            ["capabilities"],
        )

    def test_response_kind_and_requested_points_must_match(self):
        focus_facts = AdapterFocusPreflightFacts(
            kind="focus",
            root_exists=True,
            active_root_id=self.root.descriptor.root_id,
            focus_root_id=self.root.descriptor.root_id,
            observed_at=synthetic_timestamp(),
        )
        service, _ = self.service(focus_facts)
        with self.assertRaises(VisualPreflightProtocolError):
            service.pointer(
                context=self.context,
                root=self.root,
                captured_root_bounds=self.bounds,
                desktop_points=[self.point],
            )

        facts = self.pointer_facts(
            points=[
                AdapterPointPreflightFacts(
                    desktop_point=IntPoint(x=11, y=20),
                    inside_root=True,
                    hit_root_id=self.root.descriptor.root_id,
                    occluded=False,
                )
            ]
        )
        service, _ = self.service(facts)
        with self.assertRaises(VisualPreflightProtocolError):
            service.pointer(
                context=self.context,
                root=self.root,
                captured_root_bounds=self.bounds,
                desktop_points=[self.point],
            )

    def test_focus_owner_is_checked_without_activation(self):
        root_id = self.root.descriptor.root_id
        accepted_facts = AdapterFocusPreflightFacts(
            kind="focus",
            root_exists=True,
            active_root_id=root_id,
            focus_root_id=root_id,
            observed_at=synthetic_timestamp(),
        )
        service, adapter = self.service(accepted_facts, checks=FOCUS_CHECKS)
        accepted = service.focus(context=self.context, root=self.root)
        self.assertTrue(
            all(check.status == PreconditionStatus.PASSED for check in accepted.checks)
        )
        focus_check = next(
            check
            for check in accepted.checks
            if check.kind.value == "focus_owner"
        )
        self.assertEqual(
            focus_check.safe_details, {"focus_root_id": root_id}
        )
        self.assertEqual(adapter.calls[-1].args[0].target.kind, "focus")

        rejected_facts = accepted_facts.model_copy(
            update={
                "active_root_id": "root_synthetic_2",
                "focus_root_id": "root_synthetic_2",
            }
        )
        service, adapter = self.service(rejected_facts, checks=FOCUS_CHECKS)
        with self.assertRaises(VisualPreflightRejected) as raised:
            service.focus(context=self.context, root=self.root)
        self.assertEqual(
            raised.exception.error.code,
            ErrorCode.VISUAL_FOCUS_PRECONDITION_FAILED,
        )
        self.assertNotIn("manage_window", [call.method for call in adapter.calls])


if __name__ == "__main__":
    unittest.main()
