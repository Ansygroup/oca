"""Manually qualify the P1-06 Linux X11 visual adapter on a live desktop.

This is an interactive qualification aid, not a hermetic unit test.  Run it
inside the X11/VNC session with a disposable Mousepad document.  ``preflight``
only observes native state.  ``full`` emits real pointer and keyboard input,
saves captures, exercises held-input cleanup, and verifies that a root bound to
an old X11 provider generation is rejected after reconnect.
"""

from __future__ import annotations

import argparse
from io import BytesIO
import json
import os
from pathlib import Path
import time

from PIL import Image

from computer_controller.contracts.adapters import (
    AdapterCaptureRequest,
    AdapterCursorRequest,
    AdapterEnumerateRootsRequest,
    AdapterFocusPreflightTarget,
    AdapterGeometryRequest,
    AdapterKeyboardRequest,
    AdapterMethod,
    AdapterPointerPreflightTarget,
    AdapterPointerRequest,
    AdapterReleaseInputRequest,
    AdapterVisualPreflightRequest,
    KeyboardOperation,
    PointerOperation,
    VisualPreflightCheck,
)
from computer_controller.contracts.base import UnsetType, wire_value
from computer_controller.contracts.execution import (
    PreconditionCheck,
    PreconditionKind,
    PreconditionPhase,
    PreconditionStatus,
)
from computer_controller.contracts.outcomes import CleanupStatus
from computer_controller.contracts.scalars import (
    IntPoint,
    Lane,
    MouseButton,
    RootKind,
)
from computer_controller.contracts.scheduler import PhysicalInputAcquire
from computer_controller.contracts.stores import RootLifecycle, RootRecord
from computer_controller.contracts.testing import (
    build_adapter_context,
    build_root_record,
)
from computer_controller.core.physical_input import PhysicalInputAuthority
from computer_controller.platforms.linux.visual import (
    LINUX_PROVIDER,
    LinuxVisualAdapter,
    LinuxVisualUnsupported,
)
from computer_controller.platforms.linux.x11 import X11Unavailable, X11VisualNative


DEFAULT_OUTPUT_DIR = Path("/tmp/p1-06-lnx-smoke")
LEASE_ID = "lease_p1_06_lnx_smoke"
DESKTOP_RESOURCE_KEY = "desktop:p1-06-lnx-smoke"
OWNER_ID = "owner_p1_06_lnx_smoke"


def _parse_args() -> argparse.Namespace:
    parser = argparse.ArgumentParser(
        description=(
            "Run live observation or full physical-input smoke coverage for "
            "the P1-06 Linux X11 visual adapter."
        )
    )
    parser.add_argument(
        "--pid",
        type=int,
        required=True,
        help="PID of a visible, focused Mousepad test window",
    )
    parser.add_argument(
        "--mode",
        choices=("preflight", "full"),
        default="preflight",
        help="preflight observes only; full emits real pointer/keyboard input",
    )
    parser.add_argument(
        "--output-dir",
        type=Path,
        default=DEFAULT_OUTPUT_DIR,
        help="directory for PNG/JPEG captures and JSON evidence",
    )
    parser.add_argument(
        "--text",
        default="P1-06 Linux visual adapter live smoke",
        help="ASCII marker typed into the target in full mode",
    )
    parser.add_argument(
        "--skip-generation-check",
        action="store_true",
        help="skip destructive X11 client reconnect and stale-root rejection",
    )
    args = parser.parse_args()
    if args.pid < 1:
        parser.error("--pid must be positive")
    if not args.text or len(args.text) > 65_536:
        parser.error("--text must contain between 1 and 65536 characters")
    return args


class _ContextFactory:
    def __init__(self, token_id: str) -> None:
        self._token_id = token_id
        self._index = 0

    def build(self, *, physical: bool = False):
        self._index += 1
        context = build_adapter_context(self._index, physical=physical)
        updates: dict[str, object] = {
            "request_id": f"req_p106lnx_{self._index:04d}",
            "absolute_deadline_monotonic_ns": _deadline(),
            "provider": LINUX_PROVIDER,
            "lease_id": LEASE_ID,
        }
        if physical:
            updates["physical_input_token_id"] = self._token_id
        return context.model_copy(update=updates)


class _SessionResolver:
    def __init__(self, session) -> None:
        self._session = session

    def physical_session(self, token_id: str, lease_id: str):
        if token_id != self._session.token.token_id or lease_id != LEASE_ID:
            raise RuntimeError("physical input token is stale or foreign")
        return self._session


def _deadline(seconds: int = 30) -> int:
    return time.monotonic_ns() + seconds * 1_000_000_000


def _write_json(path: Path, value: object) -> None:
    path.write_text(
        json.dumps(wire_value(value), indent=2, sort_keys=True) + "\n",
        encoding="utf-8",
    )


def _bind_root(native_root, provider_generation: int) -> RootRecord:
    synthetic = build_root_record(lane=Lane.VISUAL)
    descriptor_values: dict[str, object] = {
        "root_id": synthetic.descriptor.root_id,
        "root_generation": synthetic.descriptor.root_generation,
        "kind": native_root.kind,
        "provider": native_root.provider,
        "active": native_root.active,
        "focused": native_root.focused,
        "transient": native_root.transient,
        "capabilities": list(native_root.capabilities),
        "discovered_at": synthetic.descriptor.discovered_at,
        "last_seen_at": synthetic.descriptor.last_seen_at,
    }
    for field in ("title", "app_name", "bundle_id", "pid", "bounds"):
        value = getattr(native_root, field)
        if not isinstance(value, UnsetType):
            descriptor_values[field] = value
    descriptor = synthetic.descriptor.__class__(**descriptor_values)
    record_values: dict[str, object] = {
        "contract_version": 1,
        "descriptor": descriptor,
        "principal_hash": synthetic.principal_hash,
        "service_instance_id": synthetic.service_instance_id,
        "provider_identity": native_root.provider_identity,
        "native_surface_identity": native_root.native_surface_identity,
        "provider_generation": provider_generation,
        "lifecycle": RootLifecycle.ACTIVE,
    }
    if not isinstance(native_root.process_generation, UnsetType):
        record_values["process_generation"] = native_root.process_generation
    return RootRecord(**record_values)


def _passed(kind: PreconditionKind) -> PreconditionCheck:
    return PreconditionCheck(
        kind=kind,
        phase=PreconditionPhase.UNDER_INPUT_LOCK,
        required=True,
        status=PreconditionStatus.PASSED,
    )


def _assert_dispatch(label: str, result) -> None:
    assert result.call_started, (label, result)
    assert result.call_returned, (label, result)
    assert result.provider_accepted is True, (label, result)
    assert result.emitted_events, (label, result)
    final_cursor_position = (
        None
        if isinstance(result.final_cursor_position, UnsetType)
        else wire_value(result.final_cursor_position)
    )
    print(
        json.dumps(
            {
                "operation": label,
                "emitted_event_count": result.emitted_event_count,
                "emitted_events_retained": len(result.emitted_events),
                "emitted_events_truncated": result.emitted_events_truncated,
                "system_pointer_moved": result.system_pointer_moved,
                "final_cursor_position": final_cursor_position,
            },
            sort_keys=True,
        )
    )


def _save_capture(path: Path, result) -> None:
    path.write_bytes(result.image_bytes)
    with Image.open(BytesIO(result.image_bytes)) as image:
        assert image.size == (
            result.geometry.image_width_px,
            result.geometry.image_height_px,
        )
        image.verify()
    assert result.cursor.system_cursor_included
    assert result.cursor.composition_confirmed


def _verify_semantic_isolation(adapter: LinuxVisualAdapter) -> None:
    for method_name in (
        "observe_semantic",
        "resolve_semantic_target",
        "dispatch_semantic",
        "read_dispatch_evidence",
        "manage_window",
    ):
        try:
            getattr(adapter, method_name)(object())
        except LinuxVisualUnsupported:
            continue
        raise AssertionError(f"{method_name} unexpectedly entered the visual adapter")


def _verify_generation_replacement(
    adapter: LinuxVisualAdapter,
    native: X11VisualNative,
    contexts: _ContextFactory,
    stale_root: RootRecord,
) -> dict[str, object]:
    before = native.provider_generation()
    with native._lock:
        native._invalidate_connection_locked(RuntimeError("live smoke reconnect"))
    snapshot = native.capabilities()
    assert snapshot.reason is None, snapshot
    after = native.provider_generation()
    assert after == before + 1, (before, after)
    try:
        adapter.capture(
            AdapterCaptureRequest(
                context=contexts.build(),
                root=stale_root,
                media_type="image/png",
                include_system_cursor=True,
            )
        )
    except X11Unavailable as exc:
        assert exc.reason == "provider_generation_changed", exc.reason
    else:
        raise AssertionError(
            "capture accepted a root from the replaced X11 provider generation"
        )
    return {
        "generation_before": before,
        "generation_after": after,
        "stale_root_rejected": True,
    }


def _run(args: argparse.Namespace) -> None:
    args.output_dir.mkdir(parents=True, exist_ok=True)
    authority = PhysicalInputAuthority()
    session = authority.acquire(
        PhysicalInputAcquire(
            contract_version=1,
            lease_id=LEASE_ID,
            desktop_resource_key=DESKTOP_RESOURCE_KEY,
            owner_id=OWNER_ID,
            absolute_deadline_monotonic_ns=_deadline(300),
        )
    )
    contexts = _ContextFactory(session.token.token_id)
    native = X11VisualNative(env=os.environ)
    adapter = LinuxVisualAdapter(
        native=native,
        scheduler=_SessionResolver(session),
    )
    cleanup_completed = False
    try:
        capabilities = adapter.capabilities()
        required_methods = {
            AdapterMethod.CAPTURE_VISUAL,
            AdapterMethod.GET_SCREEN_GEOMETRY,
            AdapterMethod.GET_SYSTEM_CURSOR_POSITION,
            AdapterMethod.ENUMERATE_ROOTS,
            AdapterMethod.PREFLIGHT_VISUAL,
            AdapterMethod.DISPATCH_VISUAL_POINTER,
            AdapterMethod.DISPATCH_VISUAL_KEYBOARD,
            AdapterMethod.RELEASE_HELD_INPUT,
        }
        assert required_methods <= set(capabilities.methods), capabilities
        _write_json(args.output_dir / "capabilities.json", capabilities)

        geometry = adapter.get_screen_geometry(
            AdapterGeometryRequest(context=contexts.build())
        )
        _write_json(args.output_dir / "geometry.json", geometry)
        cursor_before = adapter.get_system_cursor_position(
            AdapterCursorRequest(context=contexts.build())
        )

        all_roots = adapter.enumerate_roots(
            AdapterEnumerateRootsRequest(
                context=contexts.build(),
                include_transient=True,
            )
        )
        target_roots = adapter.enumerate_roots(
            AdapterEnumerateRootsRequest(
                context=contexts.build(),
                include_transient=True,
                pid=args.pid,
            )
        )
        _write_json(args.output_dir / "roots.json", all_roots)
        _write_json(args.output_dir / "target-roots.json", target_roots)
        native_target = next(
            (root for root in target_roots.roots if root.kind == RootKind.WINDOW),
            None,
        )
        assert native_target is not None, f"no X11 window found for PID {args.pid}"
        assert not isinstance(native_target.bounds, UnsetType), native_target
        root = _bind_root(native_target, target_roots.provider_generation)
        bounds = native_target.bounds
        center = IntPoint(
            x=int(bounds.x + bounds.width // 2),
            y=int(bounds.y + bounds.height // 2),
        )

        desktop_capture = adapter.capture(
            AdapterCaptureRequest(
                context=contexts.build(),
                media_type="image/png",
                include_system_cursor=True,
            )
        )
        _save_capture(args.output_dir / "desktop.png", desktop_capture)
        window_capture = adapter.capture(
            AdapterCaptureRequest(
                context=contexts.build(),
                root=root,
                media_type="image/png",
                include_system_cursor=True,
            )
        )
        _save_capture(args.output_dir / "mousepad-window.png", window_capture)
        display_number = 0
        for native_root in all_roots.roots:
            if native_root.kind != RootKind.DISPLAY:
                continue
            display_root = _bind_root(native_root, all_roots.provider_generation)
            display_capture = adapter.capture(
                AdapterCaptureRequest(
                    context=contexts.build(),
                    root=display_root,
                    media_type="image/jpeg",
                    include_system_cursor=True,
                )
            )
            _save_capture(
                args.output_dir / f"display-{display_number}.jpg",
                display_capture,
            )
            display_number += 1
        assert display_number > 0, "no RandR display root was captured"

        pointer_facts = adapter.preflight_visual(
            AdapterVisualPreflightRequest(
                context=contexts.build(physical=True),
                target=AdapterPointerPreflightTarget(
                    kind="pointer",
                    root=root,
                    captured_root_bounds=bounds,
                    desktop_points=[center],
                    geometry_tolerance_px=2,
                    checks=[
                        VisualPreflightCheck.ROOT_EXISTS,
                        VisualPreflightCheck.ROOT_VISIBLE,
                        VisualPreflightCheck.ROOT_NOT_MINIMIZED,
                        VisualPreflightCheck.CURRENT_BOUNDS,
                        VisualPreflightCheck.INSIDE_ROOT,
                        VisualPreflightCheck.HIT_TEST,
                        VisualPreflightCheck.NOT_OCCLUDED,
                    ],
                ),
            )
        )
        focus_facts = adapter.preflight_visual(
            AdapterVisualPreflightRequest(
                context=contexts.build(physical=True),
                target=AdapterFocusPreflightTarget(
                    kind="focus",
                    root=root,
                    checks=[
                        VisualPreflightCheck.ROOT_EXISTS,
                        VisualPreflightCheck.FOCUS_OWNER,
                    ],
                ),
            )
        )
        _write_json(args.output_dir / "pointer-preflight.json", pointer_facts)
        _write_json(args.output_dir / "focus-preflight.json", focus_facts)
        cursor_after = adapter.get_system_cursor_position(
            AdapterCursorRequest(context=contexts.build())
        )
        assert cursor_after.position_desktop_px == cursor_before.position_desktop_px, (
            cursor_before,
            cursor_after,
        )
        point_facts = pointer_facts.facts.points[0]
        assert pointer_facts.facts.root_exists, pointer_facts
        assert pointer_facts.facts.root_visible, pointer_facts
        assert not pointer_facts.facts.root_minimized, pointer_facts
        assert point_facts.inside_root, point_facts
        assert not point_facts.occluded, point_facts
        assert point_facts.hit_root_id == root.descriptor.root_id, point_facts
        assert (
            focus_facts.facts.focus_root_id == root.descriptor.root_id
        ), focus_facts
        if args.mode == "preflight":
            print(
                json.dumps(
                    {
                        "mode": "preflight",
                        "input_emitted": False,
                        "output_dir": str(args.output_dir),
                    },
                    sort_keys=True,
                )
            )
            return

        pointer_checks = [
            _passed(PreconditionKind.ROOT_EXISTS),
            _passed(PreconditionKind.ROOT_VISIBLE),
            _passed(PreconditionKind.ROOT_NOT_MINIMIZED),
            _passed(PreconditionKind.GEOMETRY),
            _passed(PreconditionKind.INSIDE_ROOT),
            _passed(PreconditionKind.HIT_TEST),
            _passed(PreconditionKind.NOT_OCCLUDED),
        ]
        focus_checks = [
            _passed(PreconditionKind.FOCUS_OWNER).model_copy(
                update={
                    "safe_details": {
                        "focus_root_id": root.descriptor.root_id,
                    }
                }
            )
        ]

        move = adapter.dispatch_pointer(
            AdapterPointerRequest(
                context=contexts.build(physical=True),
                operation=PointerOperation.MOVE,
                end_desktop_px=center,
                duration_ms=100,
                preconditions=pointer_checks,
            )
        )
        _assert_dispatch("move", move)
        assert move.final_cursor_position == center, move
        click = adapter.dispatch_pointer(
            AdapterPointerRequest(
                context=contexts.build(physical=True),
                operation=PointerOperation.CLICK,
                end_desktop_px=center,
                button=MouseButton.LEFT,
                click_count=1,
                interval_ms=0,
                preconditions=pointer_checks,
            )
        )
        _assert_dispatch("click", click)
        scroll = adapter.dispatch_pointer(
            AdapterPointerRequest(
                context=contexts.build(physical=True),
                operation=PointerOperation.SCROLL,
                end_desktop_px=center,
                scroll_delta_x=1,
                scroll_delta_y=-3,
                preconditions=pointer_checks,
            )
        )
        _assert_dispatch("scroll", scroll)
        drag_start = IntPoint(
            x=int(bounds.x + bounds.width // 3),
            y=int(bounds.y + bounds.height // 2),
        )
        drag_end = IntPoint(
            x=int(bounds.x + (2 * bounds.width) // 3),
            y=int(bounds.y + bounds.height // 2),
        )
        drag = adapter.dispatch_pointer(
            AdapterPointerRequest(
                context=contexts.build(physical=True),
                operation=PointerOperation.DRAG,
                start_desktop_px=drag_start,
                end_desktop_px=drag_end,
                button=MouseButton.LEFT,
                duration_ms=400,
                steps=12,
                preconditions=pointer_checks,
            )
        )
        _assert_dispatch("drag", drag)

        for label, values in (
            (
                "hotkey_ctrl_end",
                {"operation": KeyboardOperation.HOTKEY, "keys": ["ctrl", "end"]},
            ),
            (
                "type_text",
                {
                    "operation": KeyboardOperation.TYPE_TEXT,
                    "text": args.text,
                    "interval_ms": 5,
                },
            ),
            (
                "key_press_enter",
                {
                    "operation": KeyboardOperation.KEY_PRESS,
                    "key": "enter",
                    "presses": 1,
                    "interval_ms": 0,
                },
            ),
            (
                "hold_shift",
                {
                    "operation": KeyboardOperation.HOLD_KEY,
                    "key": "shift",
                    "duration_ms": 100,
                },
            ),
            (
                "hotkey_ctrl_s",
                {"operation": KeyboardOperation.HOTKEY, "keys": ["ctrl", "s"]},
            ),
        ):
            result = adapter.dispatch_keyboard(
                AdapterKeyboardRequest(
                    context=contexts.build(physical=True),
                    expected_focus_root_id=root.descriptor.root_id,
                    preconditions=focus_checks,
                    **values,
                )
            )
            _assert_dispatch(label, result)
            assert result.focus_owner_precheck_passed, result

        mouse_down = adapter.dispatch_pointer(
            AdapterPointerRequest(
                context=contexts.build(physical=True),
                operation=PointerOperation.MOUSE_DOWN,
                end_desktop_px=center,
                button=MouseButton.LEFT,
                preconditions=pointer_checks,
            )
        )
        _assert_dispatch("mouse_down_before_cleanup", mouse_down)
        cleanup = adapter.release_held_input(
            AdapterReleaseInputRequest(
                context=contexts.build(physical=True),
                buttons=[],
                non_modifier_keys=[],
                modifier_keys_reverse_order=[],
            )
        )
        assert cleanup.cleanup.status == CleanupStatus.COMPLETED, cleanup
        assert (
            cleanup.cleanup.error_category == "held_input_inventory_mismatch"
        ), cleanup
        assert not authority.status()["owner_present"], authority.status()
        cleanup_completed = True
        _write_json(args.output_dir / "cleanup.json", cleanup)

        generation = None
        if not args.skip_generation_check:
            generation = _verify_generation_replacement(
                adapter,
                native,
                contexts,
                root,
            )
            _write_json(args.output_dir / "generation.json", generation)
        _verify_semantic_isolation(adapter)
        print(
            json.dumps(
                {
                    "mode": "full",
                    "output_dir": str(args.output_dir),
                    "semantic_isolation": True,
                    "generation_check": generation is not None,
                    "status": "passed",
                },
                sort_keys=True,
            )
        )
    finally:
        if not cleanup_completed and authority.status()["owner_present"]:
            session.release(_deadline())
        adapter.close()


def main() -> int:
    args = _parse_args()
    _run(args)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
