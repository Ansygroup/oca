"""Run redacted, non-mutating qualification checks against the Win32 adapter."""

from __future__ import annotations

import json
import platform
import time
from collections import Counter
from io import BytesIO
from typing import Callable

from PIL import Image

from computer_controller.core.runtime import configure_windows_dpi_awareness


REPORT_SCHEMA_VERSION = 1
EXIT_PASSED = 0
EXIT_FAILED = 1
EXIT_UNAVAILABLE = 2
_NATIVE_DEADLINE_SECONDS = 30


class _QualificationFailure(RuntimeError):
    def __init__(self, reason: str) -> None:
        super().__init__("Windows visual qualification failed")
        self.reason = reason


def _deadline() -> int:
    return time.monotonic_ns() + _NATIVE_DEADLINE_SECONDS * 1_000_000_000


def _rect(value: object) -> dict[str, int]:
    return {
        "x": int(getattr(value, "x")),
        "y": int(getattr(value, "y")),
        "width": int(getattr(value, "width")),
        "height": int(getattr(value, "height")),
    }


def _error_category(exc: Exception) -> str:
    reason = getattr(exc, "reason", None)
    if (
        isinstance(reason, str)
        and reason
        and reason[0].islower()
        and all(
            character.islower()
            or character.isdigit()
            or character == "_"
            for character in reason
        )
    ):
        return reason[:128]
    name = type(exc).__name__
    normalized = "".join(
        character if character.isalnum() else "_" for character in name
    )
    return (normalized or "qualification_error")[:128]


def _capture_summary(native: object, media_type: str) -> dict[str, object]:
    capture = native.capture(
        absolute_deadline_monotonic_ns=_deadline(),
        media_type=media_type,
    )
    with Image.open(BytesIO(capture.image_bytes)) as image:
        image.load()
        decoded_size = [int(image.width), int(image.height)]
        decoded_format = str(image.format or "").upper()
    expected_format = "PNG" if media_type == "image/png" else "JPEG"
    expected_size = [int(capture.bounds.width), int(capture.bounds.height)]
    if decoded_format != expected_format:
        raise _QualificationFailure("capture_format_mismatch")
    if decoded_size != expected_size:
        raise _QualificationFailure("capture_geometry_mismatch")
    return {
        "media_type": media_type,
        "byte_count": len(capture.image_bytes),
        "bounds": _rect(capture.bounds),
        "display_scale": float(capture.scale),
        "decoded_size": decoded_size,
        "cursor_position": [
            int(capture.cursor_position[0]),
            int(capture.cursor_position[1]),
        ],
        "cursor_composition_confirmed": bool(
            capture.cursor_composition_confirmed
        ),
    }


def run_qualification(
    *,
    platform_name: str | None = None,
    dpi_configurer: Callable[[], bool] = configure_windows_dpi_awareness,
    native_factory: Callable[[], object] | None = None,
    input_executor_factory: Callable[[], object] | None = None,
) -> tuple[int, dict[str, object]]:
    """Return an exit code and a redacted qualification report.

    The probe reads geometry, cursor, capture, and aggregate root facts. It
    verifies that the SendInput implementation is present, but never submits an
    input record.
    """

    effective_platform = (
        platform.system() if platform_name is None else platform_name
    )
    report: dict[str, object] = {
        "schema_version": REPORT_SCHEMA_VERSION,
        "platform": effective_platform,
        "status": "running",
        "mutating_input_exercised": False,
    }
    if effective_platform != "Windows":
        report.update(
            status="unavailable",
            failure_category="windows_platform_required",
        )
        return EXIT_UNAVAILABLE, report

    native = None
    try:
        dpi_awareness = (
            "per_monitor_v2" if dpi_configurer() else "not_applicable"
        )
        if native_factory is None:
            from computer_controller.platforms.windows.native import (
                WindowsVisualNative,
            )

            native_factory = WindowsVisualNative
        if input_executor_factory is None:
            from computer_controller.services.input_controller import (
                WindowsSendInputExecutor,
            )

            input_executor_factory = WindowsSendInputExecutor

        native = native_factory()
        capabilities = native.capabilities()
        capability_flags = {
            "capture_ready": bool(capabilities.capture_ready),
            "geometry_ready": bool(capabilities.geometry_ready),
            "roots_ready": bool(capabilities.roots_ready),
            "preflight_ready": bool(capabilities.preflight_ready),
            "sendinput_ready": bool(input_executor_factory().available()),
        }
        report["dpi_awareness"] = dpi_awareness
        report["capabilities"] = capability_flags
        if capabilities.reason is not None or not all(capability_flags.values()):
            report.update(
                status="unavailable",
                failure_category=_error_category(
                    _QualificationFailure(
                        capabilities.reason
                        or "windows_visual_capability_incomplete"
                    )
                ),
            )
            return EXIT_UNAVAILABLE, report

        geometry = native.screen_geometry(_deadline())
        displays = [
            {
                "bounds": _rect(display.bounds),
                "scale": float(display.scale),
                "primary": bool(display.primary),
            }
            for display in geometry.displays
        ]
        cursor = native.cursor_position(_deadline())
        generation, roots = native.enumerate_roots_with_generation(
            absolute_deadline_monotonic_ns=_deadline(),
            include_transient=True,
            pid=None,
        )
        root_kinds = Counter(
            getattr(root.kind, "value", str(root.kind)) for root in roots
        )

        report.update(
            status="passed",
            provider_generation=int(generation),
            geometry={
                "virtual_bounds": _rect(geometry.virtual_bounds),
                "display_count": len(displays),
                "displays": displays,
            },
            cursor_position=[int(cursor[0]), int(cursor[1])],
            captures=[
                _capture_summary(native, "image/png"),
                _capture_summary(native, "image/jpeg"),
            ],
            roots={
                "total": len(roots),
                "by_kind": dict(sorted(root_kinds.items())),
                "active": sum(bool(root.active) for root in roots),
                "focused": sum(bool(root.focused) for root in roots),
                "visible": sum(bool(root.visible) for root in roots),
                "minimized": sum(bool(root.minimized) for root in roots),
                "transient": sum(bool(root.transient) for root in roots),
            },
        )
        return EXIT_PASSED, report
    except Exception as exc:
        report.update(
            status="failed",
            failure_category=_error_category(exc),
        )
        return EXIT_FAILED, report
    finally:
        if native is not None:
            try:
                native.close()
            except Exception:
                pass


def main() -> int:
    exit_code, report = run_qualification()
    print(json.dumps(report, indent=2, sort_keys=True))
    return exit_code


if __name__ == "__main__":
    raise SystemExit(main())
