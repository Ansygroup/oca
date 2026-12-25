"""Fail-closed macOS visual observation and preflight primitives.

PyObjC imports are deliberately lazy so importing this module is safe on every
supported service platform.  Public records contain Python primitives only.
"""

from __future__ import annotations

import ctypes
import hashlib
import importlib
import io
import math
import platform
import secrets
import threading
import time
from dataclasses import dataclass
from datetime import datetime, timezone
from typing import Protocol

from computer_controller.contracts.scalars import RootKind, RoundingRule
from computer_controller.core.visual_transforms import round_coordinate


MAX_DISPLAYS = 64
MAX_CAPTURE_PIXELS = 100_000_000
MACOS_ROUNDING = RoundingRule.NEAREST_HALF_AWAY_FROM_ZERO


class _ProcBsdInfo(ctypes.Structure):
    _fields_ = [
        ("flags", ctypes.c_uint32), ("status", ctypes.c_uint32),
        ("xstatus", ctypes.c_uint32), ("pid", ctypes.c_uint32),
        ("ppid", ctypes.c_uint32), ("uid", ctypes.c_uint32),
        ("gid", ctypes.c_uint32), ("ruid", ctypes.c_uint32),
        ("rgid", ctypes.c_uint32), ("svuid", ctypes.c_uint32),
        ("svgid", ctypes.c_uint32), ("rfu_1", ctypes.c_uint32),
        ("comm", ctypes.c_char * 16), ("name", ctypes.c_char * 32),
        ("nfiles", ctypes.c_uint32), ("pgid", ctypes.c_uint32),
        ("pjobc", ctypes.c_uint32), ("e_tdev", ctypes.c_uint32),
        ("e_tpgid", ctypes.c_uint32), ("nice", ctypes.c_int32),
        ("start_tvsec", ctypes.c_uint64), ("start_tvusec", ctypes.c_uint64),
    ]


def macos_process_generation(pid: int) -> int | None:
    """Return process-start microseconds used as bounded PID-reuse evidence."""

    if pid < 1 or platform.system() != "Darwin":
        return None
    try:
        libproc = ctypes.CDLL("/usr/lib/libproc.dylib")
        info = _ProcBsdInfo()
        size = libproc.proc_pidinfo(
            pid,
            3,
            0,
            ctypes.byref(info),
            ctypes.sizeof(info),
        )
        if size != ctypes.sizeof(info) or info.start_tvsec == 0:
            return None
        return int(info.start_tvsec * 1_000_000 + info.start_tvusec)
    except (OSError, AttributeError, TypeError, ValueError, OverflowError):
        return None


def _round(value: float) -> int:
    return round_coordinate(value, MACOS_ROUNDING)


class MacVisualUnavailable(RuntimeError):
    def __init__(self, reason: str) -> None:
        super().__init__("macOS visual capability is unavailable")
        self.reason = reason[:128]


@dataclass(frozen=True)
class MacRect:
    x: int
    y: int
    width: int
    height: int

    def contains(self, x: int, y: int) -> bool:
        return self.x <= x < self.x + self.width and self.y <= y < self.y + self.height


@dataclass(frozen=True)
class MacPermissionSnapshot:
    screen_recording_preflight: bool
    accessibility_authorized: bool
    event_post_authorized: bool
    input_monitoring_authorized: bool


@dataclass(frozen=True)
class MacDisplay:
    display_id: int
    bounds: MacRect
    scale: float
    primary: bool


@dataclass(frozen=True)
class MacScreenGeometry:
    virtual_bounds: MacRect
    displays: tuple[MacDisplay, ...]


@dataclass(frozen=True)
class MacShareableSnapshot:
    token: str
    display_ids: tuple[int, ...]
    window_ids: tuple[int, ...]


@dataclass(frozen=True)
class MacWindow:
    window_id: int
    pid: int
    process_generation: int
    bounds: MacRect
    layer: int
    alpha: float
    on_screen: bool
    sharing_state: int
    title: str | None = None
    app_name: str | None = None
    bundle_id: str | None = None
    kind: RootKind = RootKind.WINDOW
    transient: bool = False

    @property
    def native_identity(self) -> str:
        return f"macos:window:{self.window_id}"

    @property
    def provider_identity(self) -> str:
        return (
            f"{self.native_identity}:pid:{self.pid}:start:{self.process_generation}"
        )


@dataclass(frozen=True)
class MacCursorSnapshot:
    x: int
    y: int
    visible: bool
    png_bytes: bytes | None
    hotspot_x: float | None
    hotspot_y: float | None
    logical_width: float | None = None
    logical_height: float | None = None


@dataclass(frozen=True)
class MacCapture:
    image_bytes: bytes
    media_type: str
    width: int
    height: int
    logical_bounds: MacRect
    display_scale: float
    display_id: str | None
    cursor_x: int
    cursor_y: int
    cursor_visible: bool
    cursor_intersects_capture: bool
    cursor_pixels_composited: bool
    cursor_composition_confirmed: bool
    completed_at: str
    focused_window: str | None = None


@dataclass(frozen=True)
class MacCursorComposition:
    intersects_capture: bool
    pixels_composited: bool
    confirmed: bool


@dataclass(frozen=True)
class MacPointFact:
    x: int
    y: int
    inside: bool
    hit_identity: str | None
    occluded: bool
    occluder_class: str | None


@dataclass(frozen=True)
class MacWindowPreflight:
    exists: bool
    visible: bool
    minimized: bool
    bounds: MacRect | None
    points: tuple[MacPointFact, ...]


@dataclass(frozen=True)
class MacNativeCapabilities:
    session_ready: bool
    geometry_ready: bool
    cursor_ready: bool
    screen_recording_preflight: bool
    screen_recording_live: bool
    capture_ready: bool
    roots_ready: bool
    pointer_preflight_ready: bool
    focus_preflight_ready: bool
    accessibility_authorized: bool
    event_post_authorized: bool
    input_monitoring_authorized: bool
    reason: str | None
    provider_generation: int


class MacNativeApi(Protocol):
    def session_fingerprint(self, deadline_ns: int) -> str | None: ...
    def permissions(self, deadline_ns: int) -> MacPermissionSnapshot: ...
    def screen_geometry(self, deadline_ns: int) -> MacScreenGeometry: ...
    def shareable_content(self, deadline_ns: int) -> MacShareableSnapshot: ...
    def release_shareable(self, token: str) -> None: ...
    def capture_display(self, token: str, display_id: int, width: int, height: int, deadline_ns: int) -> bytes: ...
    def capture_window(self, token: str, window_id: int, width: int, height: int, deadline_ns: int) -> bytes: ...
    def windows(self, deadline_ns: int, on_screen_only: bool = True) -> tuple[MacWindow, ...]: ...
    def cursor(self, deadline_ns: int) -> MacCursorSnapshot: ...
    def focused_window(self, deadline_ns: int) -> tuple[int, int] | None: ...


def _now() -> str:
    return datetime.now(timezone.utc).isoformat(timespec="milliseconds").replace(
        "+00:00", "Z"
    )


def _check(deadline_ns: int, reason: str = "deadline_expired") -> None:
    if time.monotonic_ns() >= deadline_ns:
        raise MacVisualUnavailable(reason)


def _int_rect(raw) -> MacRect:
    x = float(raw.origin.x)
    y = float(raw.origin.y)
    width = float(raw.size.width)
    height = float(raw.size.height)
    values = (x, y, width, height)
    if (
        not all(math.isfinite(value) for value in values)
        or width <= 0
        or height <= 0
        or width > 1_000_000
        or height > 1_000_000
        or abs(x) > 1_000_000_000
        or abs(y) > 1_000_000_000
    ):
        raise MacVisualUnavailable("invalid_screen_geometry")
    rounded = tuple(_round(value) for value in values)
    if rounded[2] <= 0 or rounded[3] <= 0:
        raise MacVisualUnavailable("invalid_screen_geometry")
    return MacRect(*rounded)


class PyObjCMacNativeApi:
    """Thin, injectable wrapper around supported public macOS APIs."""

    def __init__(self) -> None:
        if platform.system() != "Darwin":
            raise MacVisualUnavailable("wrong_platform")
        self._quartz = importlib.import_module("Quartz")
        self._appkit = importlib.import_module("AppKit")
        self._foundation = importlib.import_module("Foundation")
        self._ax = importlib.import_module("ApplicationServices")
        self._sck = importlib.import_module("ScreenCaptureKit")
        self._snapshot_lock = threading.RLock()
        self._snapshots: dict[str, object] = {}

    def session_fingerprint(self, deadline_ns: int) -> str | None:
        _check(deadline_ns)
        session = self._quartz.CGSessionCopyCurrentDictionary() or {}
        user = session.get("kCGSSessionUserNameKey") or self._foundation.NSUserName()
        session_id = (
            session.get("CGSSessionUniqueSessionUUID")
            or session.get("kSCSecuritySessionID")
            or session.get("kCGSSessionAuditIDKey")
        )
        on_console = session.get("kCGSSessionOnConsoleKey")
        if not user or session_id is None or not on_console:
            return None
        raw = f"{user}:{session_id}"
        return hashlib.sha256(raw.encode()).hexdigest()

    def permissions(self, deadline_ns: int) -> MacPermissionSnapshot:
        _check(deadline_ns)
        q = self._quartz
        snapshot = MacPermissionSnapshot(
            bool(q.CGPreflightScreenCaptureAccess()),
            bool(self._ax.AXIsProcessTrusted()),
            bool(q.CGPreflightPostEventAccess()),
            bool(q.CGPreflightListenEventAccess()),
        )
        _check(deadline_ns)
        return snapshot

    def screen_geometry(self, deadline_ns: int) -> MacScreenGeometry:
        _check(deadline_ns)
        q = self._quartz
        result = q.CGGetActiveDisplayList(MAX_DISPLAYS, None, None)
        if isinstance(result, tuple) and result and int(result[0]) != 0:
            raise MacVisualUnavailable("display_topology_query_failed")
        display_ids = result[1] if isinstance(result, tuple) and len(result) >= 2 else result
        if not display_ids or len(display_ids) > MAX_DISPLAYS:
            raise MacVisualUnavailable("invalid_display_topology")
        primary = int(q.CGMainDisplayID())
        displays: list[MacDisplay] = []
        for raw_id in display_ids:
            _check(deadline_ns)
            display_id = int(raw_id)
            bounds = _int_rect(q.CGDisplayBounds(display_id))
            mode = q.CGDisplayCopyDisplayMode(display_id)
            if mode is None:
                raise MacVisualUnavailable("display_mode_unavailable")
            sx = float(q.CGDisplayModeGetPixelWidth(mode)) / bounds.width
            sy = float(q.CGDisplayModeGetPixelHeight(mode)) / bounds.height
            if (
                not math.isfinite(sx)
                or not math.isfinite(sy)
                or sx <= 0
                or sx > 1_000
                or abs(sx - sy) > 1e-6
            ):
                raise MacVisualUnavailable("inconsistent_display_scale")
            displays.append(MacDisplay(display_id, bounds, sx, display_id == primary))
        left = min(item.bounds.x for item in displays)
        top = min(item.bounds.y for item in displays)
        right = max(item.bounds.x + item.bounds.width for item in displays)
        bottom = max(item.bounds.y + item.bounds.height for item in displays)
        return MacScreenGeometry(MacRect(left, top, right - left, bottom - top), tuple(displays))

    def _await(self, starter, deadline_ns: int, reason: str):
        _check(deadline_ns)
        event = threading.Event()
        lock = threading.Lock()
        result: list[object] = []
        closed = False

        def callback(value, error) -> None:
            nonlocal closed
            with lock:
                if closed:
                    return
                result.extend((value, error))
                event.set()

        starter(callback)
        remaining = max(0.0, (deadline_ns - time.monotonic_ns()) / 1e9)
        if not event.wait(remaining):
            with lock:
                closed = True
            raise MacVisualUnavailable(reason)
        _check(deadline_ns, reason)
        value, error = result
        if error is not None or value is None:
            raise MacVisualUnavailable(reason)
        return value

    def shareable_content(self, deadline_ns: int) -> MacShareableSnapshot:
        content = self._await(
            lambda cb: self._sck.SCShareableContent.getShareableContentExcludingDesktopWindows_onScreenWindowsOnly_completionHandler_(
                False, True, cb
            ),
            deadline_ns,
            "screen_capture_live_probe_failed",
        )

        display_ids = tuple(int(item.displayID()) for item in content.displays())
        window_ids = tuple(int(item.windowID()) for item in content.windows())
        token = secrets.token_urlsafe(24)
        with self._snapshot_lock:
            self._snapshots[token] = content
        return MacShareableSnapshot(
            token=token,
            display_ids=display_ids,
            window_ids=window_ids,
        )

    def release_shareable(self, token: str) -> None:
        with self._snapshot_lock:
            self._snapshots.pop(token, None)

    def _snapshot(self, token: str):
        with self._snapshot_lock:
            content = self._snapshots.get(token)
        if content is None:
            raise MacVisualUnavailable("shareable_snapshot_expired")
        return content

    def _capture_image(self, content_filter, width: int, height: int, deadline_ns: int):
        if width <= 0 or height <= 0 or width * height > MAX_CAPTURE_PIXELS:
            raise MacVisualUnavailable("capture_pixel_limit_exceeded")
        config = self._sck.SCStreamConfiguration.alloc().init()
        config.setWidth_(width)
        config.setHeight_(height)
        config.setShowsCursor_(False)
        config.setCapturesAudio_(False)
        if hasattr(config, "setIgnoreShadowsSingleWindow_"):
            config.setIgnoreShadowsSingleWindow_(True)
        if hasattr(config, "setShouldBeOpaque_"):
            config.setShouldBeOpaque_(True)
        return self._await(
            lambda cb: self._sck.SCScreenshotManager.captureImageWithFilter_configuration_completionHandler_(
                content_filter, config, cb
            ),
            deadline_ns,
            "screen_capture_timed_out",
        )

    def capture_display(self, token, display_id, width, height, deadline_ns) -> bytes:
        content = self._snapshot(token)
        native = next(
            (item for item in content.displays() if int(item.displayID()) == display_id),
            None,
        )
        if native is None:
            raise MacVisualUnavailable("display_disappeared_during_capture")
        content_filter = self._sck.SCContentFilter.alloc().initWithDisplay_excludingWindows_(native, [])
        return self.image_png(
            self._capture_image(content_filter, width, height, deadline_ns)
        )

    def capture_window(self, token, window_id, width, height, deadline_ns) -> bytes:
        content = self._snapshot(token)
        native = next(
            (item for item in content.windows() if int(item.windowID()) == window_id),
            None,
        )
        if native is None:
            raise MacVisualUnavailable("window_capture_unavailable")
        content_filter = self._sck.SCContentFilter.alloc().initWithDesktopIndependentWindow_(native)
        return self.image_png(
            self._capture_image(content_filter, width, height, deadline_ns)
        )

    def _process_generation(self, pid: int) -> int | None:
        return macos_process_generation(pid)

    def windows(self, deadline_ns: int, on_screen_only: bool = True) -> tuple[MacWindow, ...]:
        _check(deadline_ns)
        q = self._quartz
        raw_windows = q.CGWindowListCopyWindowInfo(
            q.kCGWindowListOptionOnScreenOnly if on_screen_only else q.kCGWindowListOptionAll,
            q.kCGNullWindowID,
        )
        if raw_windows is None:
            raise MacVisualUnavailable("window_list_unavailable")
        output: list[MacWindow] = []
        for raw in raw_windows[:10_000]:
            _check(deadline_ns)
            try:
                window_id = int(raw[q.kCGWindowNumber])
                pid = int(raw[q.kCGWindowOwnerPID])
                generation = self._process_generation(pid)
                if generation is None:
                    continue
                bounds = raw[q.kCGWindowBounds]
                rect = MacRect(
                    _round(float(bounds["X"])), _round(float(bounds["Y"])),
                    _round(float(bounds["Width"])), _round(float(bounds["Height"])),
                )
                if rect.width <= 0 or rect.height <= 0:
                    continue
                app = self._appkit.NSRunningApplication.runningApplicationWithProcessIdentifier_(pid)
                output.append(MacWindow(
                    window_id, pid, generation, rect,
                    int(raw.get(q.kCGWindowLayer, 0)), float(raw.get(q.kCGWindowAlpha, 1)),
                    bool(raw.get(q.kCGWindowIsOnscreen, True)), int(raw.get(q.kCGWindowSharingState, 0)),
                    str(raw[q.kCGWindowName])[:4096] if raw.get(q.kCGWindowName) else None,
                    str(raw[q.kCGWindowOwnerName])[:1024] if raw.get(q.kCGWindowOwnerName) else None,
                    str(app.bundleIdentifier())[:1024] if app and app.bundleIdentifier() else None,
                ))
            except (KeyError, TypeError, ValueError, OverflowError):
                continue
        _check(deadline_ns)
        return tuple(output)

    def image_png(self, image) -> bytes:
        data = self._foundation.NSMutableData.data()
        destination = self._quartz.CGImageDestinationCreateWithData(data, "public.png", 1, None)
        if destination is None:
            raise MacVisualUnavailable("image_conversion_failed")
        self._quartz.CGImageDestinationAddImage(destination, image, None)
        if not self._quartz.CGImageDestinationFinalize(destination):
            raise MacVisualUnavailable("image_conversion_failed")
        return bytes(data)

    def cursor(self, deadline_ns: int) -> MacCursorSnapshot:
        _check(deadline_ns)
        event = self._quartz.CGEventCreate(None)
        if event is None:
            raise MacVisualUnavailable("cursor_position_unavailable")
        point = self._quartz.CGEventGetLocation(event)
        visible_fn = getattr(self._quartz, "CGCursorIsVisible", None)
        if not callable(visible_fn):
            raise MacVisualUnavailable("cursor_visibility_unavailable")
        visible = bool(visible_fn())
        position = (_round(float(point.x)), _round(float(point.y)))
        if not visible:
            return MacCursorSnapshot(*position, False, None, None, None)
        cursor = self._appkit.NSCursor.currentSystemCursor()
        if cursor is None:
            raise MacVisualUnavailable("cursor_image_unavailable")
        image = cursor.image()
        rep = image.bestRepresentationForRect_context_hints_(
            self._appkit.NSMakeRect(0, 0, image.size().width, image.size().height), None, None
        )
        cgimage = rep.CGImage() if rep is not None and hasattr(rep, "CGImage") else None
        if cgimage is None:
            raise MacVisualUnavailable("cursor_image_unavailable")
        hotspot = cursor.hotSpot()
        return MacCursorSnapshot(
            *position, True,
            self.image_png(cgimage), float(hotspot.x), float(hotspot.y),
            float(image.size().width), float(image.size().height),
        )

    def focused_window(self, deadline_ns: int) -> tuple[int, int] | None:
        _check(deadline_ns)
        # NSWorkspace.frontmostApplication is cached until its run loop advances.
        # Query AX directly so preflight uses the actual current input recipient.
        system = self._ax.AXUIElementCreateSystemWide()
        remaining = max(0.001, (deadline_ns - time.monotonic_ns()) / 1e9)
        if self._ax.AXUIElementSetMessagingTimeout(system, remaining) != self._ax.kAXErrorSuccess:
            raise MacVisualUnavailable("ax_timeout_configuration_failed")
        _check(deadline_ns, "ax_focus_timed_out")
        error, app = self._ax.AXUIElementCopyAttributeValue(system, "AXFocusedApplication", None)
        _check(deadline_ns, "ax_focus_timed_out")
        if error != self._ax.kAXErrorSuccess or app is None:
            return None
        error, pid = self._ax.AXUIElementGetPid(app, None)
        if error != self._ax.kAXErrorSuccess or pid <= 0:
            return None
        remaining = max(0.001, (deadline_ns - time.monotonic_ns()) / 1e9)
        timeout_error = self._ax.AXUIElementSetMessagingTimeout(app, remaining)
        if timeout_error != self._ax.kAXErrorSuccess:
            raise MacVisualUnavailable("ax_timeout_configuration_failed")
        _check(deadline_ns, "ax_focus_timed_out")
        error, window = self._ax.AXUIElementCopyAttributeValue(app, "AXFocusedWindow", None)
        _check(deadline_ns, "ax_focus_timed_out")
        if error != 0 or window is None:
            return None
        remaining = max(0.001, (deadline_ns - time.monotonic_ns()) / 1e9)
        timeout_error = self._ax.AXUIElementSetMessagingTimeout(window, remaining)
        if timeout_error != self._ax.kAXErrorSuccess:
            raise MacVisualUnavailable("ax_timeout_configuration_failed")
        _check(deadline_ns, "ax_focus_timed_out")
        error, number = self._ax.AXUIElementCopyAttributeValue(window, "AXWindowNumber", None)
        _check(deadline_ns, "ax_focus_timed_out")
        if error == self._ax.kAXErrorSuccess and number is not None:
            return pid, int(number)

        bounds = self._focused_window_bounds(window, deadline_ns)
        if bounds is None:
            return None
        matches = [
            candidate
            for candidate in self.windows(deadline_ns, False)
            if candidate.pid == pid
            and candidate.layer == 0
            and candidate.on_screen
            and candidate.alpha > 0
            and candidate.sharing_state != 0
            and candidate.bounds == bounds
        ]
        if len(matches) != 1:
            return None
        return pid, matches[0].window_id

    def _focused_window_bounds(
        self,
        window: object,
        deadline_ns: int,
    ) -> MacRect | None:
        values: list[object] = []
        for attribute in ("AXPosition", "AXSize"):
            error, value = self._ax.AXUIElementCopyAttributeValue(
                window,
                attribute,
                None,
            )
            _check(deadline_ns, "ax_focus_timed_out")
            if error != self._ax.kAXErrorSuccess or value is None:
                return None
            values.append(value)
        try:
            if self._ax.AXValueGetType(values[0]) != self._ax.kAXValueCGPointType:
                return None
            if self._ax.AXValueGetType(values[1]) != self._ax.kAXValueCGSizeType:
                return None
            point_ok, point = self._ax.AXValueGetValue(
                values[0],
                self._ax.kAXValueCGPointType,
                None,
            )
            size_ok, size = self._ax.AXValueGetValue(
                values[1],
                self._ax.kAXValueCGSizeType,
                None,
            )
            if not point_ok or not size_ok:
                return None
            raw = (float(point.x), float(point.y), float(size.width), float(size.height))
        except (AttributeError, TypeError, ValueError, OverflowError):
            return None
        if (
            not all(math.isfinite(item) for item in raw)
            or raw[2] <= 0
            or raw[3] <= 0
        ):
            return None
        return MacRect(*(_round(item) for item in raw))


class MacVisualNative:
    """Stateful native provider with stable GUI-session generations."""

    def __init__(self, api: MacNativeApi | None = None) -> None:
        self._api = api or PyObjCMacNativeApi()
        self._lock = threading.RLock()
        self._closed = False
        self._fingerprint: str | None = None
        self._generation = 0

    @property
    def api(self) -> MacNativeApi:
        return self._api

    @property
    def provider_generation(self) -> int:
        with self._lock:
            return max(1, self._generation)

    def close(self) -> None:
        with self._lock:
            self._closed = True

    def _assert_open(self) -> None:
        with self._lock:
            if self._closed:
                raise MacVisualUnavailable("provider_closed")

    def _session(self, deadline_ns: int) -> None:
        self._assert_open()
        fingerprint = self._api.session_fingerprint(deadline_ns)
        if not fingerprint:
            raise MacVisualUnavailable("aqua_session_unavailable")
        with self._lock:
            if self._fingerprint != fingerprint:
                self._fingerprint = fingerprint
                self._generation += 1

    def _require_provider_generation(self, expected: int) -> None:
        with self._lock:
            if expected != max(1, self._generation):
                raise MacVisualUnavailable("provider_generation_changed")

    def capabilities(self, deadline_ns: int | None = None) -> MacNativeCapabilities:
        deadline_ns = deadline_ns or time.monotonic_ns() + 2_000_000_000
        reason = None
        try:
            self._session(deadline_ns)
            geometry = self._api.screen_geometry(deadline_ns)
            geometry_ready = bool(geometry.displays)
            permissions = self._api.permissions(deadline_ns)
            cursor_ready = True
            try:
                self._api.cursor(deadline_ns)
            except MacVisualUnavailable:
                cursor_ready = False
            live = False
            if permissions.screen_recording_preflight:
                try:
                    snapshot = self._api.shareable_content(deadline_ns)
                    self._api.release_shareable(snapshot.token)
                    live = True
                except MacVisualUnavailable:
                    reason = "screen_capture_live_probe_failed"
        except MacVisualUnavailable as exc:
            return MacNativeCapabilities(False, False, False, False, False, False, False, False, False, False, False, False, exc.reason, self.provider_generation)
        except Exception:
            return MacNativeCapabilities(False, False, False, False, False, False, False, False, False, False, False, False, "native_capability_probe_failed", self.provider_generation)
        capture = permissions.screen_recording_preflight and live and cursor_ready
        return MacNativeCapabilities(
            True, geometry_ready, cursor_ready,
            permissions.screen_recording_preflight, live, capture, live, live,
            permissions.accessibility_authorized,
            permissions.accessibility_authorized,
            permissions.event_post_authorized,
            permissions.input_monitoring_authorized,
            reason, self.provider_generation,
        )

    def geometry(self, deadline_ns: int) -> MacScreenGeometry:
        self._session(deadline_ns)
        result = self._api.screen_geometry(deadline_ns)
        self._assert_open()
        return result

    def cursor_position(self, deadline_ns: int) -> MacCursorSnapshot:
        self._session(deadline_ns)
        result = self._api.cursor(deadline_ns)
        self._assert_open()
        return result

    def roots(self, deadline_ns: int, pid: int | None = None) -> tuple[MacWindow, ...]:
        self._session(deadline_ns)
        snapshot = self._api.shareable_content(deadline_ns)
        try:
            shareable_ids = frozenset(snapshot.window_ids)
            result = tuple(
                w
                for w in self._api.windows(deadline_ns)
                if w.window_id in shareable_ids
                and w.layer == 0
                and w.on_screen
                and w.alpha > 0
                and w.sharing_state != 0
                and (pid is None or w.pid == pid)
            )
        finally:
            self._api.release_shareable(snapshot.token)
        self._assert_open()
        return result

    def focus_window_exists(self, root, deadline_ns: int) -> bool:
        """Re-resolve an exact window identity without ScreenCaptureKit."""

        self._session(deadline_ns)
        self._require_provider_generation(root.provider_generation)
        windows = self._api.windows(deadline_ns, False)
        self._assert_open()
        return any(self._window_matches(root, window) for window in windows)

    @staticmethod
    def _window_matches(root, window: MacWindow) -> bool:
        return (
            root.provider_identity == window.provider_identity
            and root.native_surface_identity == window.native_identity
            and root.descriptor.pid == window.pid
            and root.process_generation == window.process_generation
        )

    def preflight_window(self, root, points: tuple[tuple[int, int], ...], deadline_ns: int) -> MacWindowPreflight:
        self._session(deadline_ns)
        self._require_provider_generation(root.provider_generation)
        snapshot = self._api.shareable_content(deadline_ns)
        self._api.release_shareable(snapshot.token)
        all_windows = self._api.windows(deadline_ns, False)
        self._assert_open()
        target = next((w for w in all_windows if self._window_matches(root, w)), None)
        if target is None:
            return MacWindowPreflight(False, False, False, None, tuple(MacPointFact(x, y, False, None, True, "unknown") for x, y in points))
        visible = target.on_screen and target.alpha > 0 and target.sharing_state != 0
        front_to_back = self._api.windows(deadline_ns, True)
        virtual = self._api.screen_geometry(deadline_ns).virtual_bounds
        self._assert_open()
        facts: list[MacPointFact] = []
        for x, y in points:
            _check(deadline_ns)
            inside = target.bounds.contains(x, y)
            front = next(
                (
                    w
                    for w in front_to_back
                    if w.alpha > 0
                    and w.layer >= 0
                    and w.bounds.contains(x, y)
                    and not self._noninteractive_system_backdrop(w, virtual)
                ),
                None,
            )
            occluded = not inside or front is None or front.native_identity != target.native_identity
            occluder = None
            if occluded:
                occluder = "unknown" if front is None else ("window" if front.layer == 0 else "system_overlay")
            facts.append(MacPointFact(x, y, inside, None if front is None else front.provider_identity, occluded, occluder))
        return MacWindowPreflight(True, visible, not target.on_screen, target.bounds, tuple(facts))

    @staticmethod
    def _noninteractive_system_backdrop(window: MacWindow, virtual: MacRect) -> bool:
        """Exclude only the public, display-sized transparent Dock backdrop."""

        return (
            window.bundle_id == "com.apple.dock"
            and window.layer == 20
            and window.bounds == virtual
        )

    def focus_identity(self, root, deadline_ns: int) -> str | None:
        self._session(deadline_ns)
        self._require_provider_generation(root.provider_generation)
        permissions = self._api.permissions(deadline_ns)
        if not permissions.accessibility_authorized:
            raise MacVisualUnavailable("accessibility_not_authorized")
        focused = self._api.focused_window(deadline_ns)
        self._assert_open()
        if focused is None:
            return None
        pid, window_id = focused
        windows = self._api.windows(deadline_ns, False)
        target = next((w for w in windows if w.pid == pid and w.window_id == window_id), None)
        return target.provider_identity if target is not None and self._window_matches(root, target) else None

    def focused_window_identity(self, deadline_ns: int) -> str | None:
        if not self._api.permissions(deadline_ns).accessibility_authorized:
            return None
        focused = self._api.focused_window(deadline_ns)
        if focused is None:
            return None
        pid, window_id = focused
        return next((
            w.provider_identity for w in self._api.windows(deadline_ns, False)
            if w.pid == pid and w.window_id == window_id
            and w.on_screen and w.layer == 0 and w.alpha > 0
            and w.sharing_state != 0
            and w.process_generation is not None
        ), None)

    def _capture_focus_identity(self, deadline_ns: int) -> str | None:
        try:
            return self.focused_window_identity(deadline_ns)
        except MacVisualUnavailable:
            # AX may be unavailable even when screen recording works. Keep the
            # image usable, but do not authorize desktop-grounded keyboard input.
            _check(deadline_ns)
            return None

    def capture(
        self,
        *,
        deadline_ns: int,
        media_type: str,
        display_id: int | None = None,
        window=None,
        expected_provider_generation: int | None = None,
    ) -> MacCapture:
        if media_type not in {"image/png", "image/jpeg"}:
            raise MacVisualUnavailable("unsupported_media_type")
        if display_id is not None and window is not None:
            raise MacVisualUnavailable("ambiguous_capture_target")
        self._session(deadline_ns)
        if expected_provider_generation is not None:
            self._require_provider_generation(expected_provider_generation)
        permissions = self._api.permissions(deadline_ns)
        if not permissions.screen_recording_preflight:
            raise MacVisualUnavailable("screen_recording_not_authorized")
        geometry = self._api.screen_geometry(deadline_ns)
        focused_before = self._capture_focus_identity(deadline_ns)
        snapshot = self._api.shareable_content(deadline_ns)
        try:
            self._assert_open()
            cursor = self._api.cursor(deadline_ns)
            from PIL import Image
            if window is not None:
                windows = self._api.windows(deadline_ns, False)
                current = next((w for w in windows if self._window_matches(window, w)), None)
                if current is None:
                    raise MacVisualUnavailable("window_identity_changed")
                if current.window_id not in snapshot.window_ids:
                    raise MacVisualUnavailable("window_capture_unavailable")
                bounds = current.bounds
                intersecting_scales = [
                    display.scale
                    for display in geometry.displays
                    if self._intersects(display.bounds, bounds)
                ]
                if not intersecting_scales:
                    raise MacVisualUnavailable("window_outside_active_displays")
                scale = max(intersecting_scales)
                image = self._capture_filter(snapshot.token, current.window_id, bounds, scale, deadline_ns, False, True)
                result_display = None
            elif display_id is not None:
                display = next((d for d in geometry.displays if d.display_id == display_id), None)
                if display is None or display_id not in snapshot.display_ids:
                    raise MacVisualUnavailable("display_not_found")
                bounds, scale = display.bounds, display.scale
                image = self._capture_filter(snapshot.token, display_id, bounds, scale, deadline_ns, False, False)
                result_display = str(display_id)
            else:
                bounds = geometry.virtual_bounds
                scale = max(d.scale for d in geometry.displays)
                width, height = _round(bounds.width * scale), _round(bounds.height * scale)
                if width * height > MAX_CAPTURE_PIXELS:
                    raise MacVisualUnavailable("capture_pixel_limit_exceeded")
                image = Image.new("RGBA", (width, height), (0, 0, 0, 255))
                for display in geometry.displays:
                    _check(deadline_ns)
                    if display.display_id not in snapshot.display_ids:
                        raise MacVisualUnavailable("display_disappeared_during_capture")
                    frame = self._capture_filter(snapshot.token, display.display_id, display.bounds, scale, deadline_ns, True, False)
                    image.alpha_composite(frame, (_round((display.bounds.x - bounds.x) * scale), _round((display.bounds.y - bounds.y) * scale)))
                result_display = None
        finally:
            self._api.release_shareable(snapshot.token)
        cursor_composition = self._composite_cursor(image, cursor, bounds)
        self._assert_open()
        _check(deadline_ns)
        output = io.BytesIO()
        if media_type == "image/jpeg":
            image.convert("RGB").save(output, "JPEG")
        else:
            image.save(output, "PNG")
        _check(deadline_ns)
        return MacCapture(
            output.getvalue(), media_type, image.width, image.height, bounds,
            scale, result_display, cursor.x, cursor.y, cursor.visible,
            cursor_composition.intersects_capture,
            cursor_composition.pixels_composited,
            cursor_composition.confirmed,
            _now(),
            focused_before if focused_before == self._capture_focus_identity(deadline_ns) else None,
        )

    @staticmethod
    def _intersects(a: MacRect, b: MacRect) -> bool:
        return a.x < b.x + b.width and b.x < a.x + a.width and a.y < b.y + b.height and b.y < a.y + a.height

    def _capture_filter(self, token: str, native_id: int, bounds: MacRect, scale: float, deadline_ns: int, enforce_size: bool, window: bool):
        from PIL import Image
        width, height = _round(bounds.width * scale), _round(bounds.height * scale)
        png = (
            self._api.capture_window(token, native_id, width, height, deadline_ns)
            if window
            else self._api.capture_display(token, native_id, width, height, deadline_ns)
        )
        image = Image.open(io.BytesIO(png)).convert("RGBA")
        image.load()
        if enforce_size and image.size != (width, height):
            image = image.resize((width, height), Image.Resampling.LANCZOS)
        return image

    @staticmethod
    def _composite_cursor(
        image, cursor: MacCursorSnapshot, bounds: MacRect
    ) -> MacCursorComposition:
        if not cursor.visible:
            return MacCursorComposition(False, False, True)
        if cursor.png_bytes is None or cursor.hotspot_x is None or cursor.hotspot_y is None:
            raise MacVisualUnavailable("cursor_image_unavailable")
        from PIL import Image
        scale_x = image.width / bounds.width
        scale_y = image.height / bounds.height
        cursor_image = Image.open(io.BytesIO(cursor.png_bytes)).convert("RGBA")
        if cursor.logical_width is None or cursor.logical_height is None:
            raise MacVisualUnavailable("cursor_geometry_unavailable")
        desired_size = (
            max(1, _round(cursor.logical_width * scale_x)),
            max(1, _round(cursor.logical_height * scale_y)),
        )
        if cursor_image.size != desired_size:
            cursor_image = cursor_image.resize(desired_size, Image.Resampling.LANCZOS)
        left = _round((cursor.x - bounds.x - cursor.hotspot_x) * scale_x)
        top = _round((cursor.y - bounds.y - cursor.hotspot_y) * scale_y)
        intersects = (
            left < image.width
            and top < image.height
            and left + desired_size[0] > 0
            and top + desired_size[1] > 0
        )
        if not intersects:
            return MacCursorComposition(False, False, True)
        image.alpha_composite(cursor_image, (left, top))
        return MacCursorComposition(True, True, True)
