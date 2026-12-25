"""Redacted native qualification for the P1-06 macOS visual adapter."""

from __future__ import annotations

import argparse
import json
import platform
import sys
import time
from collections import Counter
from types import SimpleNamespace

from PIL import Image

from computer_controller.contracts.adapters import KeyboardOperation, PointerOperation
from computer_controller.contracts.base import UNSET
from computer_controller.contracts.scalars import IntPoint, MouseButton
from computer_controller.contracts.scheduler import PhysicalInputAcquire
from computer_controller.core.physical_input import PhysicalInputAuthority, resolve_desktop_resource_key
from computer_controller.core.visual_transforms import RoundingRule, round_coordinate
from computer_controller.platforms.macos.native import MacVisualNative, MacVisualUnavailable
from computer_controller.services.input_controller import InputExecutionTrace, MacQuartzInputExecutor


MACOS_ROUNDING = RoundingRule.NEAREST_HALF_AWAY_FROM_ZERO


def _deadline(seconds=15):
    return time.monotonic_ns() + int(seconds * 1_000_000_000)


def _decoded(image_bytes):
    import io

    image = Image.open(io.BytesIO(image_bytes))
    return {"format": image.format, "width": image.width, "height": image.height}


def default_report():
    native = MacVisualNative()
    try:
        facts = native.capabilities(_deadline())
        report = {
            "platform": "macos",
            "os_major": platform.mac_ver()[0].split(".")[0],
            "aqua_session": facts.session_ready,
            "permissions": {
                "screen_recording": facts.screen_recording_preflight,
                "accessibility": facts.accessibility_authorized,
                "event_post": facts.event_post_authorized,
                "input_monitoring": facts.input_monitoring_authorized,
            },
            "native_capabilities": {
                key: getattr(facts, key)
                for key in (
                    "geometry_ready", "cursor_ready", "screen_recording_live",
                    "capture_ready", "roots_ready", "pointer_preflight_ready",
                    "focus_preflight_ready",
                )
            },
            "provider_generation": facts.provider_generation,
            "status": (
                "unavailable"
                if (
                    not facts.geometry_ready
                    or not facts.capture_ready
                    or not facts.roots_ready
                )
                else "passed"
            ),
        }
        if facts.reason:
            report["reason"] = facts.reason
        if not facts.geometry_ready:
            return report, 2
        geometry = native.geometry(_deadline())
        report["geometry"] = {
            "display_count": len(geometry.displays),
            "logical_bounds": {
                "x": geometry.virtual_bounds.x, "y": geometry.virtual_bounds.y,
                "width": geometry.virtual_bounds.width, "height": geometry.virtual_bounds.height,
            },
            "scales": [item.scale for item in geometry.displays],
            "primary_count": sum(item.primary for item in geometry.displays),
        }
        report["quartz_executor_available"] = MacQuartzInputExecutor().available()
        if not facts.capture_ready:
            return report, 2
        png = native.capture(deadline_ns=_deadline(), media_type="image/png")
        jpeg = native.capture(deadline_ns=_deadline(), media_type="image/jpeg")
        report["capture"] = {
            "png": _decoded(png.image_bytes),
            "jpeg": _decoded(jpeg.image_bytes),
            "cursor_composition_confirmed": (
                png.cursor_composition_confirmed
                and jpeg.cursor_composition_confirmed
            ),
        }
        if not facts.roots_ready:
            return report, 2
        windows = native.roots(_deadline())
        report["roots"] = {
            "counts_by_kind": {"desktop": 1, "display": len(geometry.displays), "window": len(windows)},
            "counts_by_state": {
                "visible": sum(item.on_screen and item.alpha > 0 for item in windows),
                "unreachable": sum(not item.on_screen or item.alpha <= 0 for item in windows),
            },
        }
        passed = all((facts.capture_ready, facts.roots_ready, report["quartz_executor_available"], report["capture"]["cursor_composition_confirmed"]))
        report["status"] = "passed" if passed else "failed"
        return report, 0 if passed else 1
    finally:
        native.close()


def _pump(appkit, seconds=0.15):
    limit = time.time() + seconds
    while time.time() < limit:
        event = appkit.NSApp.nextEventMatchingMask_untilDate_inMode_dequeue_(
            appkit.NSEventMaskAny,
            appkit.NSDate.dateWithTimeIntervalSinceNow_(0.01),
            appkit.NSDefaultRunLoopMode,
            True,
        )
        if event is not None:
            appkit.NSApp.sendEvent_(event)
        appkit.NSApp.updateWindows()


def exercise_input():
    resources = SimpleNamespace(
        cleanup_started=False,
        executor=None,
        backend=None,
        authority=None,
        session=None,
        original=None,
        window=None,
        native=None,
        cleanup_session=None,
    )
    try:
        return _exercise_input(resources)
    finally:
        if not resources.cleanup_started:
            _cleanup_exercise_input(resources)


def _cleanup_exercise_input(resources):
    resources.cleanup_started = True
    errors = []

    def attempt(action):
        try:
            action()
        except Exception as exc:
            errors.append(exc)

    if resources.authority is not None and resources.session is not None:
        attempt(lambda: (
            resources.session.release(_deadline())
            if resources.authority.status()["owner_present"]
            else None
        ))
    if (
        resources.executor is not None
        and resources.original is not None
    ):
        cleanup_authority = PhysicalInputAuthority()

        def acquire_cleanup_session():
            resources.cleanup_session = cleanup_authority.acquire(
                PhysicalInputAcquire(
                    contract_version=1,
                    lease_id="qualification_restore",
                    desktop_resource_key=resolve_desktop_resource_key(),
                    owner_id="qualification_restore",
                    absolute_deadline_monotonic_ns=_deadline(5),
                )
            )

        attempt(acquire_cleanup_session)
        if resources.cleanup_session is not None:
            request = SimpleNamespace(
                operation=PointerOperation.MOVE,
                duration_ms=0,
                end_desktop_px=IntPoint(
                    x=resources.original[0], y=resources.original[1]
                ),
            )
            attempt(lambda: resources.executor.dispatch_pointer(
                resources.cleanup_session, request, InputExecutionTrace()
            ))
            attempt(lambda: resources.cleanup_session.release(_deadline()))
    if resources.window is not None:
        attempt(lambda: resources.window.orderOut_(None))
        attempt(resources.window.close)
    if resources.native is not None:
        attempt(resources.native.close)
    if errors:
        raise errors[0]


def _exercise_input(resources):
    """Exercise only a disposable harness window using an isolated owner."""
    import AppKit
    import objc

    executor = MacQuartzInputExecutor()
    resources.executor = executor
    backend = executor._resolve_backend()
    resources.backend = backend
    Quartz = backend._quartz

    app = AppKit.NSApplication.sharedApplication()
    app.setActivationPolicy_(AppKit.NSApplicationActivationPolicyAccessory)
    style = AppKit.NSWindowStyleMaskTitled | AppKit.NSWindowStyleMaskClosable
    window = AppKit.NSWindow.alloc().initWithContentRect_styleMask_backing_defer_(
        AppKit.NSMakeRect(200, 200, 520, 360), style,
        AppKit.NSBackingStoreBuffered, False,
    )
    resources.window = window
    window.setTitle_("Lumina Visual Adapter Qualification")

    class ButtonTarget(AppKit.NSObject):
        def init(self):
            self = objc.super(ButtonTarget, self).init()
            if self is not None:
                self.count = 0
            return self

        def pressed_(self, sender):
            del sender
            self.count += 1

    button_target = ButtonTarget.alloc().init()
    button = AppKit.NSButton.alloc().initWithFrame_(AppKit.NSMakeRect(30, 280, 180, 40))
    button.setTitle_("Qualification Button")
    button.setTarget_(button_target)
    button.setAction_("pressed:")
    field = AppKit.NSTextField.alloc().initWithFrame_(AppKit.NSMakeRect(30, 220, 360, 34))
    scroll = AppKit.NSScrollView.alloc().initWithFrame_(AppKit.NSMakeRect(30, 30, 360, 150))
    document = AppKit.NSTextView.alloc().initWithFrame_(AppKit.NSMakeRect(0, 0, 700, 700))
    document.setString_("qualification\n" * 100)
    scroll.setDocumentView_(document)
    scroll.setHasVerticalScroller_(True)
    content = window.contentView()
    content.addSubview_(button)
    content.addSubview_(field)
    content.addSubview_(scroll)
    window.makeKeyAndOrderFront_(None)
    window.orderFrontRegardless()
    app.activateIgnoringOtherApps_(True)
    window.makeFirstResponder_(field)
    _pump(AppKit)

    main_bounds = Quartz.CGDisplayBounds(Quartz.CGMainDisplayID())

    def quartz_point(view):
        rect = view.window().convertRectToScreen_(view.convertRect_toView_(view.bounds(), None))
        x = round_coordinate(rect.origin.x + rect.size.width / 2, MACOS_ROUNDING)
        appkit_y = rect.origin.y + rect.size.height / 2
        y = round_coordinate(
            main_bounds.origin.y + main_bounds.size.height - appkit_y,
            MACOS_ROUNDING,
        )
        return IntPoint(x=x, y=y)

    authority = PhysicalInputAuthority()
    resources.authority = authority
    session = authority.acquire(PhysicalInputAcquire(
        contract_version=1, lease_id="qualification_lease",
        desktop_resource_key=resolve_desktop_resource_key(),
        owner_id="qualification_owner", absolute_deadline_monotonic_ns=_deadline(30),
    ))
    resources.session = session
    results = Counter()

    def pointer(operation, **fields):
        values = dict(
            operation=operation, duration_ms=0, interval_ms=UNSET,
            click_count=1, steps=3, button=MouseButton.LEFT,
            scroll_delta_x=UNSET, scroll_delta_y=UNSET,
            start_desktop_px=UNSET, end_desktop_px=UNSET,
        )
        values.update(fields)
        request = SimpleNamespace(**values)
        trace = InputExecutionTrace()
        executor.dispatch_pointer(session, request, trace)
        return trace

    def keyboard(operation, **fields):
        values = dict(
            operation=operation, text=UNSET, key=UNSET, keys=UNSET,
            presses=1, interval_ms=0, duration_ms=50,
        )
        values.update(fields)
        request = SimpleNamespace(**values)
        trace = InputExecutionTrace()
        executor.dispatch_keyboard(session, request, trace)
        return trace

    original = backend.pointer_position()
    resources.original = original
    native = MacVisualNative()
    resources.native = native
    try:
        target = quartz_point(button)
        native_window = next(
            item
            for item in native.roots(_deadline())
            if item.window_id == int(window.windowNumber())
        )
        provider_generation = native.provider_generation
        root = SimpleNamespace(
            provider_identity=native_window.provider_identity,
            native_surface_identity=native_window.native_identity,
            process_generation=native_window.process_generation,
            provider_generation=provider_generation,
            descriptor=SimpleNamespace(pid=native_window.pid),
        )
        captured = native.capture(
            deadline_ns=_deadline(), media_type="image/png", window=root,
            expected_provider_generation=provider_generation,
        )
        results["window_capture"] = captured.width > 0 and captured.height > 0
        preflight = native.preflight_window(
            root, ((target.x, target.y),), _deadline()
        )
        results["pointer_root_exists"] = preflight.exists
        results["pointer_visible"] = preflight.visible
        results["pointer_inside"] = preflight.points[0].inside
        results["pointer_unoccluded"] = not preflight.points[0].occluded
        focused_identity = native.focus_identity(root, _deadline())
        if focused_identity is None:
            results["focus_preflight_fail_closed"] = True
        else:
            results["focus_preflight_exact"] = focused_identity == root.provider_identity
        pointer(PointerOperation.MOVE, end_desktop_px=target)
        _pump(AppKit)
        actual_move = backend.pointer_position()
        results["move"] = abs(actual_move[0] - target.x) <= 4 and abs(actual_move[1] - target.y) <= 4
        before_click = button_target.count
        pointer(PointerOperation.CLICK, end_desktop_px=target)
        _pump(AppKit)
        results["click"] = button_target.count == before_click + 1
        before_double = button_target.count
        pointer(PointerOperation.CLICK, end_desktop_px=target, click_count=2)
        _pump(AppKit)
        results["double_click"] = button_target.count == before_double + 2
        drag_end = IntPoint(x=target.x + 30, y=target.y + 10)
        pointer(PointerOperation.DRAG, start_desktop_px=target, end_desktop_px=drag_end, duration_ms=100)
        _pump(AppKit)
        actual_drag = backend.pointer_position()
        results["drag"] = abs(actual_drag[0] - drag_end.x) <= 1 and abs(actual_drag[1] - drag_end.y) <= 1
        scroll_point = quartz_point(scroll)
        before_scroll = scroll.contentView().bounds().origin
        window.makeKeyAndOrderFront_(None)
        pointer(PointerOperation.SCROLL, end_desktop_px=scroll_point, scroll_delta_x=10, scroll_delta_y=-20)
        _pump(AppKit)
        after_scroll = scroll.contentView().bounds().origin
        results["scroll"] = (before_scroll.x, before_scroll.y) != (after_scroll.x, after_scroll.y)
        window.makeFirstResponder_(field)
        keyboard(KeyboardOperation.TYPE_TEXT, text="Lumina✓")
        _pump(AppKit)
        results["text"] = field.stringValue() == "Lumina✓"
        editor = field.currentEditor()
        before_left = editor.selectedRange().location
        keyboard(KeyboardOperation.KEY_PRESS, key="left")
        _pump(AppKit)
        results["named_key"] = editor.selectedRange().location == max(0, before_left - 1)
        editor.setSelectedRange_(AppKit.NSMakeRange(3, 0))
        keyboard(KeyboardOperation.HOTKEY, keys=["shift", "left"])
        _pump(AppKit)
        selection = field.currentEditor().selectedRange()
        results["hotkey"] = selection.location == 2 and selection.length == 1
        results["hold"] = bool(keyboard(KeyboardOperation.HOLD_KEY, key="shift", duration_ms=50).provider_accepted)
        pointer(PointerOperation.MOUSE_DOWN, end_desktop_px=target)
        cleanup_point = IntPoint(x=target.x + 20, y=target.y + 10)
        pointer(PointerOperation.MOVE, end_desktop_px=cleanup_point)
        _pump(AppKit)
        cleanup = session.release(_deadline())
        results["owned_cleanup"] = cleanup.status.value in {"completed", "not_needed"}
        after_cleanup = backend.pointer_position()
        results["cleanup_current_position"] = (
            abs(after_cleanup[0] - cleanup_point.x) <= 1
            and abs(after_cleanup[1] - cleanup_point.y) <= 1
        )
    finally:
        _cleanup_exercise_input(resources)
    report = {"status": "passed" if all(results.values()) else "failed", "exercise_input": dict(results)}
    return report, 0 if all(results.values()) else 1


def main(argv=None):
    parser = argparse.ArgumentParser()
    parser.add_argument("--exercise-input", action="store_true")
    args = parser.parse_args(argv)
    try:
        report, code = exercise_input() if args.exercise_input else default_report()
    except MacVisualUnavailable as exc:
        report, code = {"status": "unavailable", "reason": exc.reason}, 2
    except Exception as exc:
        report, code = {"status": "failed", "error_category": type(exc).__name__}, 1
    print(json.dumps(report, sort_keys=True))
    return code


if __name__ == "__main__":
    sys.exit(main())
