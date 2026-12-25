"""Bounded Win32 observation primitives for the P1-06 visual adapter."""

from __future__ import annotations

import ctypes
import os
import platform
import threading
import time
from ctypes import wintypes
from dataclasses import dataclass
from datetime import datetime, timezone
from io import BytesIO
from pathlib import PureWindowsPath
from typing import Callable, Protocol

from PIL import Image

from computer_controller.contracts.scalars import RootKind


WINDOWS_PROVIDER = "windows-win32"
WINDOWS_CAPTURE_BACKEND = "win32-gdi"
MAX_CAPTURE_PIXELS = 100_000_000
MAX_DISPLAYS = 64
MAX_ROOTS = 10_000

_SM_XVIRTUALSCREEN = 76
_SM_YVIRTUALSCREEN = 77
_SM_CXVIRTUALSCREEN = 78
_SM_CYVIRTUALSCREEN = 79
_MONITORINFOF_PRIMARY = 1
_PROCESS_QUERY_LIMITED_INFORMATION = 0x1000
_UOI_FLAGS = 1
_UOI_NAME = 2
_WSF_VISIBLE = 0x0001
_DESKTOP_READOBJECTS = 0x0001
_DESKTOP_SWITCHDESKTOP = 0x0100
_DWMWA_EXTENDED_FRAME_BOUNDS = 9
_GW_OWNER = 4
_GA_ROOT = 2
_CURSOR_SHOWING = 0x00000001
_DI_NORMAL = 0x0003
_SRCCOPY = 0x00CC0020
_CAPTUREBLT = 0x40000000
_DIB_RGB_COLORS = 0
_BI_RGB = 0
_MDT_EFFECTIVE_DPI = 0
_DPI_AWARENESS_PER_MONITOR = 2


class WindowsVisualNativeError(RuntimeError):
    """Base error for the native Windows visual seam."""


class WindowsVisualUnavailable(WindowsVisualNativeError):
    """A required native capability cannot be used safely."""

    def __init__(self, reason: str) -> None:
        super().__init__("the Windows visual capability is unavailable")
        self.reason = reason[:128]


@dataclass(frozen=True)
class NativeRect:
    x: int
    y: int
    width: int
    height: int

    @property
    def right(self) -> int:
        return self.x + self.width

    @property
    def bottom(self) -> int:
        return self.y + self.height

    def contains(self, x: int, y: int) -> bool:
        return self.x <= x < self.right and self.y <= y < self.bottom

    def contains_rect(self, other: "NativeRect") -> bool:
        return (
            self.x <= other.x
            and self.y <= other.y
            and self.right >= other.right
            and self.bottom >= other.bottom
        )

    def intersection(self, other: "NativeRect") -> "NativeRect | None":
        left = max(self.x, other.x)
        top = max(self.y, other.y)
        right = min(self.right, other.right)
        bottom = min(self.bottom, other.bottom)
        if right <= left or bottom <= top:
            return None
        return NativeRect(
            x=left,
            y=top,
            width=right - left,
            height=bottom - top,
        )


@dataclass(frozen=True)
class NativeDisplay:
    display_id: str
    bounds: NativeRect
    scale: float
    primary: bool


@dataclass(frozen=True)
class NativeScreenGeometry:
    virtual_bounds: NativeRect
    displays: tuple[NativeDisplay, ...]


@dataclass(frozen=True)
class WindowsSessionSnapshot:
    session_id: int | None
    desktop_name: str | None
    interactive: bool
    reason: str | None = None


@dataclass(frozen=True)
class NativeRoot:
    provider_identity: str
    surface_identity: str
    surface_handle: int | None
    kind: RootKind
    title: str | None
    app_name: str | None
    pid: int | None
    process_generation: int | None
    bounds: NativeRect
    scale: float
    active: bool
    focused: bool
    visible: bool
    minimized: bool
    transient: bool


@dataclass(frozen=True)
class NativePointHit:
    x: int
    y: int
    hit_surface_handle: int | None
    occluded: bool
    occluder_class: str | None


@dataclass(frozen=True)
class NativeWindowPreflight:
    root: NativeRoot | None
    active_surface_handle: int | None
    focus_surface_handle: int | None
    points: tuple[NativePointHit, ...]


@dataclass(frozen=True)
class NativeCapture:
    image_bytes: bytes
    media_type: str
    bounds: NativeRect
    scale: float
    display_id: str | None
    cursor_position: tuple[int, int]
    cursor_composition_confirmed: bool
    captured_at: str
    root_bounds: NativeRect | None = None
    focused_window: NativeRoot | None = None


@dataclass(frozen=True)
class WindowsCapabilitySnapshot:
    dpi_awareness: str
    session_id: int | None
    desktop_name: str | None
    capture_ready: bool
    geometry_ready: bool
    roots_ready: bool
    preflight_ready: bool
    reason: str | None
    platform_details: dict[str, object]


class WindowsApi(Protocol):
    def ensure_dpi_awareness(self) -> str: ...

    def session_snapshot(self) -> WindowsSessionSnapshot: ...

    def screen_geometry(self) -> NativeScreenGeometry: ...

    def cursor_position(self) -> tuple[int, int]: ...

    def capture_screen(
        self,
        bounds: NativeRect,
    ) -> tuple[Image.Image, tuple[int, int], bool]: ...

    def enumerate_windows(self) -> tuple[NativeRoot, ...]: ...

    def window_snapshot(self, handle: int) -> NativeRoot | None: ...

    def active_root_handle(self) -> int | None: ...

    def focus_root_handle(self) -> int | None: ...

    def window_at_point(self, x: int, y: int) -> tuple[int | None, str | None]: ...


class _Point(ctypes.Structure):
    _fields_ = [("x", ctypes.c_long), ("y", ctypes.c_long)]


class _Rect(ctypes.Structure):
    _fields_ = [
        ("left", ctypes.c_long),
        ("top", ctypes.c_long),
        ("right", ctypes.c_long),
        ("bottom", ctypes.c_long),
    ]


class _MonitorInfoExW(ctypes.Structure):
    _fields_ = [
        ("cbSize", wintypes.DWORD),
        ("rcMonitor", _Rect),
        ("rcWork", _Rect),
        ("dwFlags", wintypes.DWORD),
        ("szDevice", ctypes.c_wchar * 32),
    ]


class _CursorInfo(ctypes.Structure):
    _fields_ = [
        ("cbSize", wintypes.DWORD),
        ("flags", wintypes.DWORD),
        ("hCursor", ctypes.c_void_p),
        ("ptScreenPos", _Point),
    ]


class _IconInfo(ctypes.Structure):
    _fields_ = [
        ("fIcon", wintypes.BOOL),
        ("xHotspot", wintypes.DWORD),
        ("yHotspot", wintypes.DWORD),
        ("hbmMask", ctypes.c_void_p),
        ("hbmColor", ctypes.c_void_p),
    ]


class _BitmapInfoHeader(ctypes.Structure):
    _fields_ = [
        ("biSize", wintypes.DWORD),
        ("biWidth", ctypes.c_long),
        ("biHeight", ctypes.c_long),
        ("biPlanes", wintypes.WORD),
        ("biBitCount", wintypes.WORD),
        ("biCompression", wintypes.DWORD),
        ("biSizeImage", wintypes.DWORD),
        ("biXPelsPerMeter", ctypes.c_long),
        ("biYPelsPerMeter", ctypes.c_long),
        ("biClrUsed", wintypes.DWORD),
        ("biClrImportant", wintypes.DWORD),
    ]


class _BitmapInfo(ctypes.Structure):
    _fields_ = [
        ("bmiHeader", _BitmapInfoHeader),
        ("bmiColors", wintypes.DWORD * 3),
    ]


class _GuiThreadInfo(ctypes.Structure):
    _fields_ = [
        ("cbSize", wintypes.DWORD),
        ("flags", wintypes.DWORD),
        ("hwndActive", ctypes.c_void_p),
        ("hwndFocus", ctypes.c_void_p),
        ("hwndCapture", ctypes.c_void_p),
        ("hwndMenuOwner", ctypes.c_void_p),
        ("hwndMoveSize", ctypes.c_void_p),
        ("hwndCaret", ctypes.c_void_p),
        ("rcCaret", _Rect),
    ]


class _FileTime(ctypes.Structure):
    _fields_ = [("low", wintypes.DWORD), ("high", wintypes.DWORD)]


class _UserObjectFlags(ctypes.Structure):
    _fields_ = [
        ("inherit", wintypes.BOOL),
        ("reserved", wintypes.BOOL),
        ("flags", wintypes.DWORD),
    ]


_CALLBACK = getattr(ctypes, "WINFUNCTYPE", ctypes.CFUNCTYPE)
_MonitorEnumProc = _CALLBACK(
    wintypes.BOOL,
    ctypes.c_void_p,
    ctypes.c_void_p,
    ctypes.POINTER(_Rect),
    wintypes.LPARAM,
)
_WindowEnumProc = _CALLBACK(
    wintypes.BOOL,
    ctypes.c_void_p,
    wintypes.LPARAM,
)


def _timestamp() -> str:
    return (
        datetime.now(timezone.utc)
        .isoformat(timespec="milliseconds")
        .replace("+00:00", "Z")
    )


def _handle_value(value) -> int | None:
    if value is None:
        return None
    raw = value.value if isinstance(value, ctypes.c_void_p) else value
    try:
        integer = int(raw)
    except (TypeError, ValueError):
        return None
    return integer if integer else None


def _native_rect(value: _Rect) -> NativeRect | None:
    width = int(value.right) - int(value.left)
    height = int(value.bottom) - int(value.top)
    if width <= 0 or height <= 0:
        return None
    return NativeRect(
        x=int(value.left),
        y=int(value.top),
        width=width,
        height=height,
    )


class CtypesWindowsApi:
    """ctypes-only Win32 facade; no UIA or message-based input paths."""

    def __init__(self) -> None:
        if platform.system() != "Windows":
            raise WindowsVisualUnavailable("windows_platform_required")
        self._user32 = ctypes.WinDLL("user32", use_last_error=True)
        self._gdi32 = ctypes.WinDLL("gdi32", use_last_error=True)
        self._kernel32 = ctypes.WinDLL("kernel32", use_last_error=True)
        try:
            self._dwmapi = ctypes.WinDLL("dwmapi", use_last_error=True)
        except OSError:
            self._dwmapi = None
        try:
            self._shcore = ctypes.WinDLL("shcore", use_last_error=True)
        except OSError:
            self._shcore = None
        self._configure_functions()

    def _configure_functions(self) -> None:
        pointer = ctypes.c_void_p
        self._user32.GetSystemMetrics.argtypes = [ctypes.c_int]
        self._user32.GetSystemMetrics.restype = ctypes.c_int
        self._user32.GetCursorPos.argtypes = [ctypes.POINTER(_Point)]
        self._user32.GetCursorPos.restype = wintypes.BOOL
        self._user32.GetCursorInfo.argtypes = [ctypes.POINTER(_CursorInfo)]
        self._user32.GetCursorInfo.restype = wintypes.BOOL
        self._user32.GetIconInfo.argtypes = [pointer, ctypes.POINTER(_IconInfo)]
        self._user32.GetIconInfo.restype = wintypes.BOOL
        self._user32.GetDC.argtypes = [pointer]
        self._user32.GetDC.restype = pointer
        self._user32.ReleaseDC.argtypes = [pointer, pointer]
        self._user32.ReleaseDC.restype = ctypes.c_int
        self._user32.DrawIconEx.argtypes = [
            pointer,
            ctypes.c_int,
            ctypes.c_int,
            pointer,
            ctypes.c_int,
            ctypes.c_int,
            wintypes.UINT,
            pointer,
            wintypes.UINT,
        ]
        self._user32.DrawIconEx.restype = wintypes.BOOL
        self._user32.GetMonitorInfoW.argtypes = [pointer, pointer]
        self._user32.GetMonitorInfoW.restype = wintypes.BOOL
        self._user32.EnumDisplayMonitors.argtypes = [
            pointer,
            ctypes.POINTER(_Rect),
            _MonitorEnumProc,
            wintypes.LPARAM,
        ]
        self._user32.EnumDisplayMonitors.restype = wintypes.BOOL
        self._user32.EnumWindows.argtypes = [_WindowEnumProc, wintypes.LPARAM]
        self._user32.EnumWindows.restype = wintypes.BOOL
        self._user32.GetProcessWindowStation.restype = pointer
        self._user32.GetUserObjectInformationW.argtypes = [
            pointer,
            ctypes.c_int,
            pointer,
            wintypes.DWORD,
            ctypes.POINTER(wintypes.DWORD),
        ]
        self._user32.GetUserObjectInformationW.restype = wintypes.BOOL
        self._user32.OpenInputDesktop.argtypes = [
            wintypes.DWORD,
            wintypes.BOOL,
            wintypes.DWORD,
        ]
        self._user32.OpenInputDesktop.restype = pointer
        self._user32.CloseDesktop.argtypes = [pointer]
        self._user32.CloseDesktop.restype = wintypes.BOOL
        self._user32.IsWindow.argtypes = [pointer]
        self._user32.IsWindow.restype = wintypes.BOOL
        self._user32.IsWindowVisible.argtypes = [pointer]
        self._user32.IsWindowVisible.restype = wintypes.BOOL
        self._user32.IsIconic.argtypes = [pointer]
        self._user32.IsIconic.restype = wintypes.BOOL
        self._user32.GetWindowRect.argtypes = [pointer, ctypes.POINTER(_Rect)]
        self._user32.GetWindowRect.restype = wintypes.BOOL
        self._user32.GetWindowTextLengthW.argtypes = [pointer]
        self._user32.GetWindowTextLengthW.restype = ctypes.c_int
        self._user32.GetWindowTextW.argtypes = [pointer, pointer, ctypes.c_int]
        self._user32.GetWindowTextW.restype = ctypes.c_int
        self._user32.GetClassNameW.argtypes = [pointer, pointer, ctypes.c_int]
        self._user32.GetClassNameW.restype = ctypes.c_int
        self._user32.GetForegroundWindow.restype = pointer
        self._user32.GetWindow.argtypes = [pointer, wintypes.UINT]
        self._user32.GetWindow.restype = pointer
        self._user32.GetAncestor.argtypes = [pointer, wintypes.UINT]
        self._user32.GetAncestor.restype = pointer
        self._user32.WindowFromPoint.argtypes = [_Point]
        self._user32.WindowFromPoint.restype = pointer
        self._user32.GetWindowThreadProcessId.argtypes = [
            pointer,
            ctypes.POINTER(wintypes.DWORD),
        ]
        self._user32.GetWindowThreadProcessId.restype = wintypes.DWORD
        self._user32.GetGUIThreadInfo.argtypes = [
            wintypes.DWORD,
            ctypes.POINTER(_GuiThreadInfo),
        ]
        self._user32.GetGUIThreadInfo.restype = wintypes.BOOL
        dpi_for_window = getattr(self._user32, "GetDpiForWindow", None)
        if callable(dpi_for_window):
            dpi_for_window.argtypes = [pointer]
            dpi_for_window.restype = wintypes.UINT
        self._gdi32.CreateCompatibleDC.argtypes = [pointer]
        self._gdi32.CreateCompatibleDC.restype = pointer
        self._gdi32.CreateCompatibleBitmap.argtypes = [
            pointer,
            ctypes.c_int,
            ctypes.c_int,
        ]
        self._gdi32.CreateCompatibleBitmap.restype = pointer
        self._gdi32.SelectObject.argtypes = [pointer, pointer]
        self._gdi32.SelectObject.restype = pointer
        self._gdi32.BitBlt.argtypes = [
            pointer,
            ctypes.c_int,
            ctypes.c_int,
            ctypes.c_int,
            ctypes.c_int,
            pointer,
            ctypes.c_int,
            ctypes.c_int,
            wintypes.DWORD,
        ]
        self._gdi32.BitBlt.restype = wintypes.BOOL
        self._gdi32.GetDIBits.argtypes = [
            pointer,
            pointer,
            wintypes.UINT,
            wintypes.UINT,
            pointer,
            pointer,
            wintypes.UINT,
        ]
        self._gdi32.GetDIBits.restype = ctypes.c_int
        self._gdi32.DeleteObject.argtypes = [pointer]
        self._gdi32.DeleteObject.restype = wintypes.BOOL
        self._gdi32.DeleteDC.argtypes = [pointer]
        self._gdi32.DeleteDC.restype = wintypes.BOOL
        self._kernel32.OpenProcess.argtypes = [
            wintypes.DWORD,
            wintypes.BOOL,
            wintypes.DWORD,
        ]
        self._kernel32.OpenProcess.restype = pointer
        self._kernel32.CloseHandle.argtypes = [pointer]
        self._kernel32.CloseHandle.restype = wintypes.BOOL
        self._kernel32.ProcessIdToSessionId.argtypes = [
            wintypes.DWORD,
            ctypes.POINTER(wintypes.DWORD),
        ]
        self._kernel32.ProcessIdToSessionId.restype = wintypes.BOOL
        self._kernel32.GetProcessTimes.argtypes = [
            pointer,
            ctypes.POINTER(_FileTime),
            ctypes.POINTER(_FileTime),
            ctypes.POINTER(_FileTime),
            ctypes.POINTER(_FileTime),
        ]
        self._kernel32.GetProcessTimes.restype = wintypes.BOOL
        query_image = getattr(self._kernel32, "QueryFullProcessImageNameW", None)
        if callable(query_image):
            query_image.argtypes = [
                pointer,
                wintypes.DWORD,
                pointer,
                ctypes.POINTER(wintypes.DWORD),
            ]
            query_image.restype = wintypes.BOOL

    def ensure_dpi_awareness(self) -> str:
        setter = getattr(self._user32, "SetProcessDpiAwarenessContext", None)
        if callable(setter):
            setter.argtypes = [ctypes.c_void_p]
            setter.restype = wintypes.BOOL
            setter(ctypes.c_void_p(-4))
        current = getattr(self._user32, "GetThreadDpiAwarenessContext", None)
        equal = getattr(self._user32, "AreDpiAwarenessContextsEqual", None)
        if callable(current) and callable(equal):
            current.restype = ctypes.c_void_p
            equal.argtypes = [ctypes.c_void_p, ctypes.c_void_p]
            equal.restype = wintypes.BOOL
            if equal(current(), ctypes.c_void_p(-4)):
                return "per_monitor_v2"
        awareness = getattr(self._user32, "GetAwarenessFromDpiAwarenessContext", None)
        if callable(current) and callable(awareness):
            awareness.argtypes = [ctypes.c_void_p]
            awareness.restype = ctypes.c_int
            if int(awareness(current())) == _DPI_AWARENESS_PER_MONITOR:
                return "per_monitor"
        return "unaware"

    def session_snapshot(self) -> WindowsSessionSnapshot:
        session_id = wintypes.DWORD()
        if not self._kernel32.ProcessIdToSessionId(
            os.getpid(), ctypes.byref(session_id)
        ):
            return WindowsSessionSnapshot(None, None, False, "session_id_unavailable")
        station = self._user32.GetProcessWindowStation()
        flags = _UserObjectFlags()
        needed = wintypes.DWORD()
        station_visible = bool(
            station
            and self._user32.GetUserObjectInformationW(
                station,
                _UOI_FLAGS,
                ctypes.byref(flags),
                ctypes.sizeof(flags),
                ctypes.byref(needed),
            )
            and flags.flags & _WSF_VISIBLE
        )
        desktop = self._user32.OpenInputDesktop(
            0,
            False,
            _DESKTOP_READOBJECTS | _DESKTOP_SWITCHDESKTOP,
        )
        if not desktop:
            return WindowsSessionSnapshot(
                int(session_id.value),
                None,
                False,
                "input_desktop_unavailable",
            )
        try:
            name_buffer = ctypes.create_unicode_buffer(256)
            if not self._user32.GetUserObjectInformationW(
                desktop,
                _UOI_NAME,
                name_buffer,
                ctypes.sizeof(name_buffer),
                ctypes.byref(needed),
            ):
                return WindowsSessionSnapshot(
                    int(session_id.value),
                    None,
                    False,
                    "input_desktop_name_unavailable",
                )
            name = name_buffer.value[:128]
        finally:
            self._user32.CloseDesktop(desktop)
        interactive = station_visible and name.casefold() == "default"
        return WindowsSessionSnapshot(
            int(session_id.value),
            name,
            interactive,
            None if interactive else "interactive_desktop_unavailable",
        )

    def screen_geometry(self) -> NativeScreenGeometry:
        virtual = NativeRect(
            x=int(self._user32.GetSystemMetrics(_SM_XVIRTUALSCREEN)),
            y=int(self._user32.GetSystemMetrics(_SM_YVIRTUALSCREEN)),
            width=int(self._user32.GetSystemMetrics(_SM_CXVIRTUALSCREEN)),
            height=int(self._user32.GetSystemMetrics(_SM_CYVIRTUALSCREEN)),
        )
        if virtual.width <= 0 or virtual.height <= 0:
            raise WindowsVisualUnavailable("virtual_screen_geometry_unavailable")
        displays: list[NativeDisplay] = []
        failures: list[Exception] = []
        @_MonitorEnumProc
        def collect(monitor, _dc, _rect, _data):
            try:
                info = _MonitorInfoExW()
                info.cbSize = ctypes.sizeof(info)
                if not self._user32.GetMonitorInfoW(monitor, ctypes.byref(info)):
                    raise WindowsVisualUnavailable("monitor_info_unavailable")
                bounds = _native_rect(info.rcMonitor)
                if bounds is None:
                    raise WindowsVisualUnavailable("monitor_geometry_invalid")
                displays.append(
                    NativeDisplay(
                        display_id=str(info.szDevice)[:256],
                        bounds=bounds,
                        scale=self._monitor_scale(monitor),
                        primary=bool(info.dwFlags & _MONITORINFOF_PRIMARY),
                    )
                )
                return True
            except Exception as exc:
                failures.append(exc)
                return False

        completed = bool(self._user32.EnumDisplayMonitors(None, None, collect, 0))
        if failures:
            raise WindowsVisualUnavailable(_exception_reason(failures[0]))
        if not completed:
            raise WindowsVisualUnavailable("display_enumeration_failed")
        if not displays or not any(item.primary for item in displays):
            raise WindowsVisualUnavailable("display_geometry_unavailable")
        if len(displays) > MAX_DISPLAYS:
            raise WindowsVisualUnavailable("display_count_limit_exceeded")
        if any(not virtual.contains_rect(item.bounds) for item in displays):
            raise WindowsVisualUnavailable("display_geometry_outside_virtual_screen")
        return NativeScreenGeometry(virtual_bounds=virtual, displays=tuple(displays))

    def _monitor_scale(self, monitor) -> float:
        getter = (
            None
            if self._shcore is None
            else getattr(self._shcore, "GetDpiForMonitor", None)
        )
        if not callable(getter):
            raise WindowsVisualUnavailable("monitor_dpi_unavailable")
        getter.argtypes = [
            ctypes.c_void_p,
            ctypes.c_int,
            ctypes.POINTER(wintypes.UINT),
            ctypes.POINTER(wintypes.UINT),
        ]
        getter.restype = ctypes.c_long
        x_dpi = wintypes.UINT()
        y_dpi = wintypes.UINT()
        result = int(
            getter(
                monitor,
                _MDT_EFFECTIVE_DPI,
                ctypes.byref(x_dpi),
                ctypes.byref(y_dpi),
            )
        )
        if result != 0 or x_dpi.value <= 0 or y_dpi.value <= 0:
            raise WindowsVisualUnavailable("monitor_dpi_unavailable")
        if x_dpi.value != y_dpi.value:
            raise WindowsVisualUnavailable("asymmetric_monitor_dpi_unavailable")
        return float(x_dpi.value) / 96.0

    def cursor_position(self) -> tuple[int, int]:
        point = _Point()
        if not self._user32.GetCursorPos(ctypes.byref(point)):
            raise WindowsVisualUnavailable("cursor_position_unavailable")
        return int(point.x), int(point.y)

    def capture_screen(
        self,
        bounds: NativeRect,
    ) -> tuple[Image.Image, tuple[int, int], bool]:
        if bounds.width * bounds.height > MAX_CAPTURE_PIXELS:
            raise WindowsVisualUnavailable("capture_pixel_limit_exceeded")
        screen_dc = self._user32.GetDC(None)
        if not screen_dc:
            raise WindowsVisualUnavailable("screen_dc_unavailable")
        memory_dc = None
        bitmap = None
        old_bitmap = None
        bitmap_selected = False
        try:
            memory_dc = self._gdi32.CreateCompatibleDC(screen_dc)
            bitmap = self._gdi32.CreateCompatibleBitmap(
                screen_dc, bounds.width, bounds.height
            )
            if not memory_dc or not bitmap:
                raise WindowsVisualUnavailable("capture_surface_unavailable")
            old_bitmap = self._gdi32.SelectObject(memory_dc, bitmap)
            if not old_bitmap:
                raise WindowsVisualUnavailable("capture_surface_selection_failed")
            bitmap_selected = True
            if not self._gdi32.BitBlt(
                memory_dc,
                0,
                0,
                bounds.width,
                bounds.height,
                screen_dc,
                bounds.x,
                bounds.y,
                _SRCCOPY | _CAPTUREBLT,
            ):
                raise WindowsVisualUnavailable("screen_capture_failed")
            cursor_position, composed = self._compose_cursor(memory_dc, bounds)
            if not self._gdi32.SelectObject(memory_dc, old_bitmap):
                raise WindowsVisualUnavailable("capture_surface_release_failed")
            bitmap_selected = False
            bitmap_info = _BitmapInfo()
            bitmap_info.bmiHeader.biSize = ctypes.sizeof(_BitmapInfoHeader)
            bitmap_info.bmiHeader.biWidth = bounds.width
            bitmap_info.bmiHeader.biHeight = -bounds.height
            bitmap_info.bmiHeader.biPlanes = 1
            bitmap_info.bmiHeader.biBitCount = 32
            bitmap_info.bmiHeader.biCompression = _BI_RGB
            raw = ctypes.create_string_buffer(bounds.width * bounds.height * 4)
            lines = self._gdi32.GetDIBits(
                memory_dc,
                bitmap,
                0,
                bounds.height,
                raw,
                ctypes.byref(bitmap_info),
                _DIB_RGB_COLORS,
            )
            if int(lines) != bounds.height:
                raise WindowsVisualUnavailable("capture_pixel_readback_failed")
            image = Image.frombytes(
                "RGB",
                (bounds.width, bounds.height),
                raw.raw,
                "raw",
                "BGRX",
            )
            return image, cursor_position, composed
        finally:
            if memory_dc and old_bitmap and bitmap_selected:
                self._gdi32.SelectObject(memory_dc, old_bitmap)
            if bitmap:
                self._gdi32.DeleteObject(bitmap)
            if memory_dc:
                self._gdi32.DeleteDC(memory_dc)
            self._user32.ReleaseDC(None, screen_dc)

    def _compose_cursor(
        self,
        memory_dc,
        bounds: NativeRect,
    ) -> tuple[tuple[int, int], bool]:
        cursor = _CursorInfo()
        cursor.cbSize = ctypes.sizeof(cursor)
        if not self._user32.GetCursorInfo(ctypes.byref(cursor)):
            raise WindowsVisualUnavailable("cursor_composition_unavailable")
        position = (int(cursor.ptScreenPos.x), int(cursor.ptScreenPos.y))
        if not (cursor.flags & _CURSOR_SHOWING):
            return position, True
        icon = _IconInfo()
        if not self._user32.GetIconInfo(cursor.hCursor, ctypes.byref(icon)):
            raise WindowsVisualUnavailable("cursor_composition_unavailable")
        try:
            if not self._user32.DrawIconEx(
                memory_dc,
                position[0] - int(icon.xHotspot) - bounds.x,
                position[1] - int(icon.yHotspot) - bounds.y,
                cursor.hCursor,
                0,
                0,
                0,
                None,
                _DI_NORMAL,
            ):
                raise WindowsVisualUnavailable("cursor_composition_unavailable")
        finally:
            if icon.hbmMask:
                self._gdi32.DeleteObject(icon.hbmMask)
            if icon.hbmColor:
                self._gdi32.DeleteObject(icon.hbmColor)
        return position, True

    def enumerate_windows(self) -> tuple[NativeRoot, ...]:
        roots: list[NativeRoot] = []
        failures: list[Exception] = []
        stopped_at_limit = False

        @_WindowEnumProc
        def collect(handle, _data):
            nonlocal stopped_at_limit
            try:
                root = self.window_snapshot(_handle_value(handle) or 0)
                if root is not None:
                    roots.append(root)
                    if len(roots) >= MAX_ROOTS:
                        stopped_at_limit = True
                        return False
                return True
            except Exception as exc:
                failures.append(exc)
                return False

        completed = bool(self._user32.EnumWindows(collect, 0))
        if failures:
            raise WindowsVisualUnavailable(_exception_reason(failures[0]))
        if not completed and not stopped_at_limit:
            raise WindowsVisualUnavailable("window_enumeration_failed")
        return tuple(roots)

    def window_snapshot(self, handle: int) -> NativeRoot | None:
        hwnd = ctypes.c_void_p(handle)
        if not handle or not self._user32.IsWindow(hwnd):
            return None
        bounds = self._window_bounds(hwnd)
        if bounds is None:
            return None
        class_name = self._window_class(hwnd)
        owner = _handle_value(self._user32.GetWindow(hwnd, _GW_OWNER))
        transient = class_name in {"#32768", "#32770"} or owner is not None
        kind = (
            RootKind.MENU
            if class_name == "#32768"
            else RootKind.DIALOG
            if class_name == "#32770"
            else RootKind.POPOVER
            if owner is not None
            else RootKind.WINDOW
        )
        pid_value = wintypes.DWORD()
        self._user32.GetWindowThreadProcessId(hwnd, ctypes.byref(pid_value))
        generation = self._process_generation(int(pid_value.value))
        pid = int(pid_value.value) if generation is not None else None
        surface = f"win32:hwnd:{handle:x}"
        return NativeRoot(
            provider_identity=f"win32-window:{handle:x}",
            surface_identity=surface,
            surface_handle=handle,
            kind=kind,
            title=self._window_title(hwnd),
            app_name=self._process_name(pid),
            pid=pid,
            process_generation=generation,
            bounds=bounds,
            scale=self._window_scale(hwnd),
            active=self.active_root_handle() == handle,
            focused=self.focus_root_handle() == handle,
            visible=bool(self._user32.IsWindowVisible(hwnd)),
            minimized=bool(self._user32.IsIconic(hwnd)),
            transient=transient,
        )

    def _window_bounds(self, hwnd) -> NativeRect | None:
        value = _Rect()
        dwm_get = (
            None
            if self._dwmapi is None
            else getattr(self._dwmapi, "DwmGetWindowAttribute", None)
        )
        if callable(dwm_get):
            dwm_get.argtypes = [
                ctypes.c_void_p,
                wintypes.DWORD,
                ctypes.c_void_p,
                wintypes.DWORD,
            ]
            dwm_get.restype = ctypes.c_long
            result = int(
                dwm_get(
                    hwnd,
                    _DWMWA_EXTENDED_FRAME_BOUNDS,
                    ctypes.byref(value),
                    ctypes.sizeof(value),
                )
            )
            if result == 0:
                resolved = _native_rect(value)
                if resolved is not None:
                    return resolved
        if not self._user32.GetWindowRect(hwnd, ctypes.byref(value)):
            return None
        return _native_rect(value)

    def _window_class(self, hwnd) -> str:
        buffer = ctypes.create_unicode_buffer(256)
        length = int(self._user32.GetClassNameW(hwnd, buffer, len(buffer)))
        return buffer.value[:64] if length > 0 else "unknown"

    def _window_title(self, hwnd) -> str | None:
        length = max(0, min(4095, int(self._user32.GetWindowTextLengthW(hwnd))))
        if length <= 0:
            return None
        buffer = ctypes.create_unicode_buffer(length + 1)
        copied = int(self._user32.GetWindowTextW(hwnd, buffer, len(buffer)))
        return buffer.value[:4096] if copied > 0 else None

    def _window_scale(self, hwnd) -> float:
        getter = getattr(self._user32, "GetDpiForWindow", None)
        if not callable(getter):
            raise WindowsVisualUnavailable("window_dpi_unavailable")
        dpi = int(getter(hwnd))
        if dpi <= 0:
            raise WindowsVisualUnavailable("window_dpi_unavailable")
        return float(dpi) / 96.0

    def _process_generation(self, pid: int) -> int | None:
        if pid <= 0:
            return None
        handle = self._kernel32.OpenProcess(
            _PROCESS_QUERY_LIMITED_INFORMATION,
            False,
            pid,
        )
        if not handle:
            return None
        try:
            creation = _FileTime()
            exit_time = _FileTime()
            kernel = _FileTime()
            user = _FileTime()
            if not self._kernel32.GetProcessTimes(
                handle,
                ctypes.byref(creation),
                ctypes.byref(exit_time),
                ctypes.byref(kernel),
                ctypes.byref(user),
            ):
                return None
            value = (int(creation.high) << 32) | int(creation.low)
            return value if value > 0 else None
        finally:
            self._kernel32.CloseHandle(handle)

    def _process_name(self, pid: int | None) -> str | None:
        if pid is None:
            return None
        handle = self._kernel32.OpenProcess(
            _PROCESS_QUERY_LIMITED_INFORMATION,
            False,
            pid,
        )
        if not handle:
            return None
        try:
            buffer = ctypes.create_unicode_buffer(32768)
            length = wintypes.DWORD(len(buffer))
            query = getattr(self._kernel32, "QueryFullProcessImageNameW", None)
            if not callable(query) or not query(
                handle,
                0,
                buffer,
                ctypes.byref(length),
            ):
                return None
            return PureWindowsPath(buffer.value).name[:1024] or None
        finally:
            self._kernel32.CloseHandle(handle)

    def _root_handle(self, handle) -> int | None:
        raw = _handle_value(handle)
        if raw is None:
            return None
        root = _handle_value(self._user32.GetAncestor(ctypes.c_void_p(raw), _GA_ROOT))
        return root or raw

    def active_root_handle(self) -> int | None:
        return self._root_handle(self._user32.GetForegroundWindow())

    def focus_root_handle(self) -> int | None:
        foreground = self._user32.GetForegroundWindow()
        if not foreground:
            return None
        thread_id = self._user32.GetWindowThreadProcessId(foreground, None)
        if not thread_id:
            return None
        info = _GuiThreadInfo()
        info.cbSize = ctypes.sizeof(info)
        if not self._user32.GetGUIThreadInfo(thread_id, ctypes.byref(info)):
            return None
        return self._root_handle(info.hwndFocus)

    def window_at_point(self, x: int, y: int) -> tuple[int | None, str | None]:
        handle = self._root_handle(self._user32.WindowFromPoint(_Point(x=x, y=y)))
        if handle is None:
            return None, None
        return handle, self._window_class(ctypes.c_void_p(handle))


class WindowsVisualNative:
    """Thread-safe, deadline-aware native observation facade."""

    def __init__(
        self,
        *,
        api: WindowsApi | None = None,
        clock: Callable[[], int] = time.monotonic_ns,
    ) -> None:
        self._clock = clock
        self._lock = threading.RLock()
        self._closed = False
        self._api = api
        self._provider_generation = 0
        self._session_identity: tuple[int | None, str | None] | None = None
        self._snapshot = self._initialize()

    @property
    def capture_backend(self) -> str:
        return WINDOWS_CAPTURE_BACKEND

    def _initialize(self) -> WindowsCapabilitySnapshot:
        if self._api is None:
            if platform.system() != "Windows":
                return self._unavailable("windows_platform_required")
            try:
                self._api = CtypesWindowsApi()
            except Exception as exc:
                return self._unavailable(_exception_reason(exc))
        try:
            dpi_awareness = self._api.ensure_dpi_awareness()
            if dpi_awareness != "per_monitor_v2":
                return self._unavailable(
                    "per_monitor_v2_dpi_unavailable",
                    dpi_awareness=dpi_awareness,
                )
            session = self._api.session_snapshot()
            if not session.interactive:
                return self._unavailable(
                    session.reason or "interactive_desktop_unavailable",
                    dpi_awareness=dpi_awareness,
                    session=session,
                )
            geometry = self._api.screen_geometry()
            identity = (session.session_id, session.desktop_name)
            if identity != self._session_identity:
                self._provider_generation += 1
                self._session_identity = identity
            details: dict[str, object] = {
                "dpi_awareness": dpi_awareness,
                "coordinate_unit": "physical_desktop_px",
                "session_id": session.session_id,
                "desktop_name": session.desktop_name or "unknown",
                "display_count": len(geometry.displays),
                "virtual_origin_x": geometry.virtual_bounds.x,
                "virtual_origin_y": geometry.virtual_bounds.y,
                "capture_api": WINDOWS_CAPTURE_BACKEND,
                "cursor_api": "GetCursorInfo+DrawIconEx",
                "window_bounds_api": "DwmGetWindowAttribute",
                "hit_test_api": "WindowFromPoint",
            }
            return WindowsCapabilitySnapshot(
                dpi_awareness=dpi_awareness,
                session_id=session.session_id,
                desktop_name=session.desktop_name,
                capture_ready=True,
                geometry_ready=True,
                roots_ready=True,
                preflight_ready=True,
                reason=None,
                platform_details=details,
            )
        except Exception as exc:
            return self._unavailable(_exception_reason(exc))

    def _unavailable(
        self,
        reason: str,
        *,
        dpi_awareness: str = "unknown",
        session: WindowsSessionSnapshot | None = None,
    ) -> WindowsCapabilitySnapshot:
        self._session_identity = None
        details: dict[str, object] = {
            "dpi_awareness": dpi_awareness,
            "coordinate_unit": "physical_desktop_px",
            "capture_api": WINDOWS_CAPTURE_BACKEND,
            "unavailable_reason": reason[:128],
        }
        if session is not None:
            if session.session_id is not None:
                details["session_id"] = session.session_id
            if session.desktop_name:
                details["desktop_name"] = session.desktop_name
        return WindowsCapabilitySnapshot(
            dpi_awareness=dpi_awareness,
            session_id=None if session is None else session.session_id,
            desktop_name=None if session is None else session.desktop_name,
            capture_ready=False,
            geometry_ready=False,
            roots_ready=False,
            preflight_ready=False,
            reason=reason[:128],
            platform_details=details,
        )

    def capabilities(self) -> WindowsCapabilitySnapshot:
        with self._lock:
            if self._closed:
                return self._unavailable("windows_visual_connection_closed")
            self._snapshot = self._initialize()
            return self._snapshot

    def provider_generation(self) -> int:
        snapshot = self.capabilities()
        if snapshot.reason is not None or self._provider_generation < 1:
            raise WindowsVisualUnavailable(snapshot.reason or "provider_unavailable")
        return self._provider_generation

    def close(self) -> None:
        with self._lock:
            self._closed = True

    def _checkpoint(self, deadline: int) -> None:
        if self._clock() >= deadline:
            raise WindowsVisualUnavailable("native_deadline_exceeded")

    def _require(self, capability: str, deadline: int) -> None:
        self._checkpoint(deadline)
        snapshot = self.capabilities()
        self._checkpoint(deadline)
        if not bool(getattr(snapshot, capability)):
            raise WindowsVisualUnavailable(snapshot.reason or capability)

    def _require_provider_generation_locked(
        self,
        expected_provider_generation: int | None,
    ) -> None:
        if (
            expected_provider_generation is not None
            and expected_provider_generation != self._provider_generation
        ):
            raise WindowsVisualUnavailable("provider_generation_changed")

    def screen_geometry(
        self,
        deadline: int,
        *,
        expected_provider_generation: int | None = None,
    ) -> NativeScreenGeometry:
        self._require("geometry_ready", deadline)
        with self._lock:
            self._require_provider_generation_locked(expected_provider_generation)
            result = self._api.screen_geometry()
        self._checkpoint(deadline)
        return result

    def cursor_position(self, deadline: int) -> tuple[int, int]:
        self._require("capture_ready", deadline)
        with self._lock:
            result = self._api.cursor_position()
        self._checkpoint(deadline)
        return result

    def capture(
        self,
        *,
        absolute_deadline_monotonic_ns: int,
        media_type: str,
        display_id: str | None = None,
        surface_handle: int | None = None,
        expected_provider_generation: int | None = None,
        expected_provider_identity: str | None = None,
        expected_pid: int | None = None,
        expected_process_generation: int | None = None,
    ) -> NativeCapture:
        self._require("capture_ready", absolute_deadline_monotonic_ns)
        with self._lock:
            self._require_provider_generation_locked(expected_provider_generation)
            geometry = self._api.screen_geometry()
            resolved_display = None
            root = None
            if display_id is not None:
                resolved_display = next(
                    (
                        item
                        for item in geometry.displays
                        if item.display_id == display_id
                    ),
                    None,
                )
                if resolved_display is None:
                    raise WindowsVisualUnavailable("display_not_found")
                bounds = resolved_display.bounds
                scale = resolved_display.scale
            elif surface_handle is not None:
                root = self._api.window_snapshot(surface_handle)
                if root is None:
                    raise WindowsVisualUnavailable("root_not_found")
                if (
                    expected_provider_identity is not None
                    and root.provider_identity != expected_provider_identity
                ) or (
                    expected_pid is not None
                    and (
                        root.pid != expected_pid
                        or root.process_generation
                        != expected_process_generation
                    )
                ):
                    raise WindowsVisualUnavailable("root_replaced")
                if not root.visible or root.minimized:
                    raise WindowsVisualUnavailable("root_not_visible")
                bounds = geometry.virtual_bounds.intersection(root.bounds)
                if bounds is None:
                    raise WindowsVisualUnavailable("root_outside_virtual_screen")
                scale = root.scale
            else:
                bounds = geometry.virtual_bounds
                scale = 1.0
            if not geometry.virtual_bounds.contains_rect(bounds):
                raise WindowsVisualUnavailable("capture_bounds_outside_virtual_screen")
            focus_handle_before = self._api.focus_root_handle()
            focused_window_before = (
                self._api.window_snapshot(focus_handle_before)
                if focus_handle_before
                and focus_handle_before == self._api.active_root_handle()
                else None
            )
            image, cursor_position, composed = self._api.capture_screen(bounds)
            focus_handle_after = self._api.focus_root_handle()
            focused_window_after = (
                self._api.window_snapshot(focus_handle_after)
                if focus_handle_after
                and focus_handle_after == self._api.active_root_handle()
                else None
            )
            focused_window = (
                focused_window_after
                if focused_window_before is not None
                and focused_window_after is not None
                and (
                    focused_window_before.surface_identity,
                    focused_window_before.pid,
                    focused_window_before.process_generation,
                    focused_window_before.provider_identity,
                )
                == (
                    focused_window_after.surface_identity,
                    focused_window_after.pid,
                    focused_window_after.process_generation,
                    focused_window_after.provider_identity,
                )
                else None
            )
            if image.size != (bounds.width, bounds.height):
                raise WindowsVisualUnavailable("capture_geometry_mismatch")
            output = BytesIO()
            if media_type == "image/png":
                image.save(output, format="PNG")
            elif media_type == "image/jpeg":
                image.convert("RGB").save(output, format="JPEG", quality=90)
            else:
                raise WindowsVisualUnavailable("capture_media_type_unsupported")
        self._checkpoint(absolute_deadline_monotonic_ns)
        return NativeCapture(
            root_bounds=root.bounds if root is not None else bounds,
            focused_window=focused_window,
            image_bytes=output.getvalue(),
            media_type=media_type,
            bounds=bounds,
            scale=scale,
            display_id=(
                None if resolved_display is None else resolved_display.display_id
            ),
            cursor_position=cursor_position,
            cursor_composition_confirmed=composed,
            captured_at=_timestamp(),
        )

    def enumerate_roots_with_generation(
        self,
        *,
        absolute_deadline_monotonic_ns: int,
        include_transient: bool,
        pid: int | None,
    ) -> tuple[int, tuple[NativeRoot, ...]]:
        self._require("roots_ready", absolute_deadline_monotonic_ns)
        with self._lock:
            geometry = self._api.screen_geometry()
            generation = self._provider_generation
            roots: list[NativeRoot] = []
            if pid is None:
                roots.append(self._desktop_root(geometry))
                roots.extend(self._display_roots(geometry))
            for root in self._api.enumerate_windows():
                self._checkpoint(absolute_deadline_monotonic_ns)
                if pid is not None and root.pid != pid:
                    continue
                if root.transient and not include_transient:
                    continue
                if len(roots) >= MAX_ROOTS:
                    break
                roots.append(root)
        self._checkpoint(absolute_deadline_monotonic_ns)
        return generation, tuple(roots)

    def preflight_window(
        self,
        *,
        absolute_deadline_monotonic_ns: int,
        surface_handle: int,
        points: tuple[tuple[int, int], ...],
        expected_provider_generation: int | None = None,
    ) -> NativeWindowPreflight:
        self._require("preflight_ready", absolute_deadline_monotonic_ns)
        with self._lock:
            self._require_provider_generation_locked(expected_provider_generation)
            root = self._api.window_snapshot(surface_handle)
            active = self._api.active_root_handle()
            focus = self._api.focus_root_handle()
            hits: list[NativePointHit] = []
            for x, y in points:
                self._checkpoint(absolute_deadline_monotonic_ns)
                hit, class_name = self._api.window_at_point(x, y)
                hits.append(
                    NativePointHit(
                        x=x,
                        y=y,
                        hit_surface_handle=hit,
                        occluded=hit is not None and hit != surface_handle,
                        occluder_class=(
                            class_name[:64]
                            if hit is not None and hit != surface_handle and class_name
                            else None
                        ),
                    )
                )
        self._checkpoint(absolute_deadline_monotonic_ns)
        return NativeWindowPreflight(
            root=root,
            active_surface_handle=active,
            focus_surface_handle=focus,
            points=tuple(hits),
        )

    @staticmethod
    def window_surface_handle(surface_identity: str) -> int | None:
        prefix = "win32:hwnd:"
        if not surface_identity.startswith(prefix):
            return None
        try:
            value = int(surface_identity[len(prefix) :], 16)
        except ValueError:
            return None
        return value if value > 0 else None

    @staticmethod
    def display_id(surface_identity: str) -> str | None:
        prefix = "win32:display:"
        if not surface_identity.startswith(prefix):
            return None
        value = surface_identity[len(prefix) :]
        return value or None

    @staticmethod
    def _desktop_root(geometry: NativeScreenGeometry) -> NativeRoot:
        return NativeRoot(
            provider_identity="win32-desktop:0",
            surface_identity="win32:desktop:0",
            surface_handle=None,
            kind=RootKind.DESKTOP,
            title=None,
            app_name=None,
            pid=None,
            process_generation=None,
            bounds=geometry.virtual_bounds,
            scale=1.0,
            active=True,
            focused=False,
            visible=True,
            minimized=False,
            transient=False,
        )

    @staticmethod
    def _display_roots(geometry: NativeScreenGeometry) -> tuple[NativeRoot, ...]:
        return tuple(
            NativeRoot(
                provider_identity=f"win32-display:{display.display_id}",
                surface_identity=f"win32:display:{display.display_id}",
                surface_handle=None,
                kind=RootKind.DISPLAY,
                title=None,
                app_name=None,
                pid=None,
                process_generation=None,
                bounds=display.bounds,
                scale=display.scale,
                active=display.primary,
                focused=False,
                visible=True,
                minimized=False,
                transient=False,
            )
            for display in geometry.displays
        )


def _exception_reason(exc: Exception) -> str:
    if isinstance(exc, WindowsVisualUnavailable):
        return exc.reason
    name = type(exc).__name__
    safe = "".join(character if character.isalnum() else "_" for character in name)
    return (safe or "native_error")[:128]


__all__ = [
    "CtypesWindowsApi",
    "NativeCapture",
    "NativeDisplay",
    "NativePointHit",
    "NativeRect",
    "NativeRoot",
    "NativeScreenGeometry",
    "NativeWindowPreflight",
    "WINDOWS_CAPTURE_BACKEND",
    "WINDOWS_PROVIDER",
    "WindowsCapabilitySnapshot",
    "WindowsSessionSnapshot",
    "WindowsVisualNative",
    "WindowsVisualNativeError",
    "WindowsVisualUnavailable",
]
