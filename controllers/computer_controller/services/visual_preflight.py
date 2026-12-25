"""Shared fail-closed visual preflight sequencing."""

from __future__ import annotations

import math
from collections.abc import Mapping
from dataclasses import dataclass

from computer_controller.contracts.adapters import (
    AdapterCapabilities,
    AdapterContext,
    AdapterFocusPreflightFacts,
    AdapterFocusPreflightTarget,
    AdapterMethod,
    AdapterPointerPreflightFacts,
    AdapterPointerPreflightTarget,
    AdapterVisualPreflightRequest,
    VisualPreflightCheck,
)
from computer_controller.contracts.base import UnsetType
from computer_controller.contracts.config import RuntimeConfig
from computer_controller.contracts.errors import ErrorCode, ErrorObject, build_error
from computer_controller.contracts.execution import (
    PreconditionCheck,
    PreconditionKind,
    PreconditionPhase,
    PreconditionStatus,
)
from computer_controller.contracts.protocols import VisualAdapter
from computer_controller.contracts.scalars import IntPoint, IntRect, Rect
from computer_controller.contracts.stores import RootRecord


POINTER_CHECKS = (
    VisualPreflightCheck.ROOT_EXISTS,
    VisualPreflightCheck.ROOT_VISIBLE,
    VisualPreflightCheck.ROOT_NOT_MINIMIZED,
    VisualPreflightCheck.CURRENT_BOUNDS,
    VisualPreflightCheck.INSIDE_ROOT,
    VisualPreflightCheck.HIT_TEST,
    VisualPreflightCheck.NOT_OCCLUDED,
)
FOCUS_CHECKS = (
    VisualPreflightCheck.ROOT_EXISTS,
    VisualPreflightCheck.FOCUS_OWNER,
)


@dataclass(frozen=True)
class VisualPreflightAccepted:
    checks: tuple[PreconditionCheck, ...]


class VisualPreflightRejected(RuntimeError):
    def __init__(
        self,
        error: ErrorObject,
        checks: tuple[PreconditionCheck, ...],
    ) -> None:
        super().__init__(error.message)
        self.error = error
        self.checks = checks


class VisualPreflightProtocolError(RuntimeError):
    pass


class VisualPreflightService:
    def __init__(
        self,
        *,
        adapter: VisualAdapter,
        config: RuntimeConfig,
    ) -> None:
        self._adapter = adapter
        self._config = config

    def pointer(
        self,
        *,
        context: AdapterContext,
        root: RootRecord,
        captured_root_bounds: Rect,
        desktop_points: list[IntPoint],
        required_checks: tuple[VisualPreflightCheck, ...] = POINTER_CHECKS,
        failure_codes: Mapping[VisualPreflightCheck, ErrorCode] | None = None,
    ) -> VisualPreflightAccepted:
        capabilities = self._adapter.capabilities()
        self._require_capabilities(
            capabilities,
            root=root,
            required_checks=required_checks,
        )
        result = self._adapter.preflight_visual(
            AdapterVisualPreflightRequest(
                context=context,
                target=AdapterPointerPreflightTarget(
                    kind="pointer",
                    root=root,
                    captured_root_bounds=captured_root_bounds,
                    desktop_points=desktop_points,
                    geometry_tolerance_px=(
                        self._config.visual_geometry_tolerance_px
                    ),
                    checks=list(required_checks),
                ),
            )
        )
        facts = result.facts
        if not isinstance(facts, AdapterPointerPreflightFacts):
            raise VisualPreflightProtocolError(
                "pointer preflight returned focus facts"
            )
        if [point.desktop_point for point in facts.points] != desktop_points:
            raise VisualPreflightProtocolError(
                "pointer preflight facts do not match the requested points"
            )

        evaluations = {
            VisualPreflightCheck.ROOT_EXISTS: facts.root_exists,
            VisualPreflightCheck.ROOT_VISIBLE: facts.root_visible,
            VisualPreflightCheck.ROOT_NOT_MINIMIZED: not facts.root_minimized,
            VisualPreflightCheck.CURRENT_BOUNDS: (
                facts.root_exists
                and not isinstance(facts.current_bounds, UnsetType)
                and _rect_close(
                    captured_root_bounds,
                    facts.current_bounds,
                    self._config.visual_geometry_tolerance_px,
                )
            ),
            VisualPreflightCheck.INSIDE_ROOT: all(
                point.inside_root for point in facts.points
            ),
            VisualPreflightCheck.HIT_TEST: all(
                point.hit_root_id == root.descriptor.root_id
                for point in facts.points
            ),
            VisualPreflightCheck.NOT_OCCLUDED: all(
                not point.occluded for point in facts.points
            ),
        }
        checks = tuple(
            _precondition(
                check,
                evaluations[check],
                failure_code=_selected_failure_code(check, failure_codes),
            )
            for check in required_checks
        )
        for check in required_checks:
            if evaluations[check]:
                continue
            raise VisualPreflightRejected(
                self._pointer_error(
                    check,
                    root=root,
                    captured_bounds=captured_root_bounds,
                    facts=facts,
                    failure_code=_selected_failure_code(
                        check,
                        failure_codes,
                    ),
                ),
                checks,
            )
        return VisualPreflightAccepted(checks=checks)

    def focus(
        self,
        *,
        focused_window=None,
        context: AdapterContext,
        root: RootRecord,
        required_checks: tuple[VisualPreflightCheck, ...] = FOCUS_CHECKS,
        failure_codes: Mapping[VisualPreflightCheck, ErrorCode] | None = None,
    ) -> VisualPreflightAccepted:
        capabilities = self._adapter.capabilities()
        self._require_capabilities(
            capabilities,
            root=root,
            required_checks=required_checks,
        )
        result = self._adapter.preflight_visual(
            AdapterVisualPreflightRequest(
                context=context,
                target=AdapterFocusPreflightTarget(
                    **({"focused_window": focused_window} if focused_window is not None else {}),
                    kind="focus",
                    root=root,
                    checks=list(required_checks),
                ),
            )
        )
        facts = result.facts
        if not isinstance(facts, AdapterFocusPreflightFacts):
            raise VisualPreflightProtocolError("focus preflight returned pointer facts")
        root_id = root.descriptor.root_id
        evaluations = {
            VisualPreflightCheck.ROOT_EXISTS: facts.root_exists,
            VisualPreflightCheck.FOCUS_OWNER: (
                facts.active_root_id == root_id and facts.focus_root_id == root_id
            ),
        }
        checks = tuple(
            _precondition(
                check,
                evaluations[check],
                failure_code=_selected_failure_code(check, failure_codes),
                safe_details=(
                    {"focus_root_id": root_id}
                    if check == VisualPreflightCheck.FOCUS_OWNER
                    and evaluations[check]
                    else None
                ),
            )
            for check in required_checks
        )
        for check in required_checks:
            if evaluations[check]:
                continue
            failure_code = _selected_failure_code(check, failure_codes)
            if failure_code == ErrorCode.VISUAL_TARGET_STALE:
                error = build_error(
                    code=ErrorCode.VISUAL_TARGET_STALE,
                    message="The captured visual root no longer exists.",
                    details={"reason": "root_missing"},
                )
            else:
                error = build_error(
                    code=ErrorCode.VISUAL_FOCUS_PRECONDITION_FAILED,
                    message="The captured root does not own current focus.",
                    details={},
                )
            raise VisualPreflightRejected(error, checks)
        return VisualPreflightAccepted(checks=checks)

    def _require_capabilities(
        self,
        capabilities: AdapterCapabilities,
        *,
        root: RootRecord,
        required_checks: tuple[VisualPreflightCheck, ...],
    ) -> None:
        available = set(capabilities.visual_preflight_checks)
        missing = next(
            (check for check in required_checks if check not in available),
            None,
        )
        if (
            AdapterMethod.PREFLIGHT_VISUAL in capabilities.methods
            and missing is None
        ):
            return
        capability = (
            "preflight_visual"
            if missing is None
            else f"preflight_visual:{missing.value}"
        )
        failed = PreconditionCheck(
            kind=PreconditionKind.CAPABILITY,
            phase=PreconditionPhase.UNDER_INPUT_LOCK,
            required=True,
            status=PreconditionStatus.FAILED,
            failure_code=ErrorCode.UNSUPPORTED_CAPABILITY.value,
            safe_details={"capability": capability},
        )
        raise VisualPreflightRejected(
            build_error(
                code=ErrorCode.UNSUPPORTED_CAPABILITY,
                message="A required visual preflight capability is unavailable.",
                details={
                    "capability": capability,
                    "provider": root.descriptor.provider,
                },
            ),
            (failed,),
        )

    @staticmethod
    def _pointer_error(
        check: VisualPreflightCheck,
        *,
        root: RootRecord,
        captured_bounds: Rect,
        facts: AdapterPointerPreflightFacts,
        failure_code: ErrorCode,
    ) -> ErrorObject:
        if failure_code == ErrorCode.VISUAL_GEOMETRY_CHANGED:
            current = (
                captured_bounds
                if isinstance(facts.current_bounds, UnsetType)
                else facts.current_bounds
            )
            return build_error(
                code=ErrorCode.VISUAL_GEOMETRY_CHANGED,
                message="The visual root geometry changed after capture.",
                details={
                    "captured_bounds": _int_rect(captured_bounds),
                    "current_bounds": _int_rect(current),
                },
            )
        if failure_code == ErrorCode.VISUAL_TARGET_OCCLUDED:
            occluder = next(
                (
                    point.occluder_class
                    for point in facts.points
                    if point.occluded
                    and not isinstance(point.occluder_class, UnsetType)
                ),
                "window" if check == VisualPreflightCheck.HIT_TEST else "unknown",
            )
            return build_error(
                code=ErrorCode.VISUAL_TARGET_OCCLUDED,
                message="The visual target is occluded or belongs to another root.",
                details={
                    "root_id": root.descriptor.root_id,
                    "occluder_class": occluder,
                },
            )
        return build_error(
            code=ErrorCode.VISUAL_TARGET_STALE,
            message="The visual target no longer satisfies capture preconditions.",
            details={"reason": check.value},
        )


_PRECONDITION_KIND = {
    VisualPreflightCheck.ROOT_EXISTS: PreconditionKind.ROOT_EXISTS,
    VisualPreflightCheck.ROOT_VISIBLE: PreconditionKind.ROOT_VISIBLE,
    VisualPreflightCheck.ROOT_NOT_MINIMIZED: PreconditionKind.ROOT_NOT_MINIMIZED,
    VisualPreflightCheck.CURRENT_BOUNDS: PreconditionKind.GEOMETRY,
    VisualPreflightCheck.INSIDE_ROOT: PreconditionKind.INSIDE_ROOT,
    VisualPreflightCheck.HIT_TEST: PreconditionKind.HIT_TEST,
    VisualPreflightCheck.NOT_OCCLUDED: PreconditionKind.NOT_OCCLUDED,
    VisualPreflightCheck.FOCUS_OWNER: PreconditionKind.FOCUS_OWNER,
}


def _precondition(
    check: VisualPreflightCheck,
    passed: bool,
    *,
    failure_code: ErrorCode | None = None,
    safe_details: dict[str, object] | None = None,
) -> PreconditionCheck:
    values = {
        "kind": _PRECONDITION_KIND[check],
        "phase": PreconditionPhase.UNDER_INPUT_LOCK,
        "required": True,
        "status": (
            PreconditionStatus.PASSED
            if passed
            else PreconditionStatus.FAILED
        ),
    }
    if not passed:
        values["failure_code"] = (
            failure_code or _failure_code(check)
        ).value
    if safe_details is not None:
        values["safe_details"] = safe_details
    return PreconditionCheck(
        **values,
    )


def _failure_code(check: VisualPreflightCheck) -> ErrorCode:
    if check == VisualPreflightCheck.CURRENT_BOUNDS:
        return ErrorCode.VISUAL_GEOMETRY_CHANGED
    if check in {
        VisualPreflightCheck.HIT_TEST,
        VisualPreflightCheck.NOT_OCCLUDED,
    }:
        return ErrorCode.VISUAL_TARGET_OCCLUDED
    if check == VisualPreflightCheck.FOCUS_OWNER:
        return ErrorCode.VISUAL_FOCUS_PRECONDITION_FAILED
    return ErrorCode.VISUAL_TARGET_STALE


def _selected_failure_code(
    check: VisualPreflightCheck,
    failure_codes: Mapping[VisualPreflightCheck, ErrorCode] | None,
) -> ErrorCode:
    if failure_codes is None:
        return _failure_code(check)
    return failure_codes.get(check, _failure_code(check))


def _rect_close(first: Rect, second: Rect, tolerance: int) -> bool:
    return all(
        math.isclose(
            float(getattr(first, field)),
            float(getattr(second, field)),
            rel_tol=0.0,
            abs_tol=tolerance,
        )
        for field in ("x", "y", "width", "height")
    )


def _int_rect(rect: Rect) -> IntRect:
    left = math.floor(rect.x)
    top = math.floor(rect.y)
    right = math.ceil(rect.x + rect.width)
    bottom = math.ceil(rect.y + rect.height)
    return IntRect(
        x=left,
        y=top,
        width=max(1, right - left),
        height=max(1, bottom - top),
    )


__all__ = [
    "FOCUS_CHECKS",
    "POINTER_CHECKS",
    "VisualPreflightAccepted",
    "VisualPreflightProtocolError",
    "VisualPreflightRejected",
    "VisualPreflightService",
]
