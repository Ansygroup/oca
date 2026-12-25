"""Worker-local macOS Accessibility translation for the P1-07 protocol."""

from __future__ import annotations

import hashlib
import importlib
import math
import platform
import secrets
import time
from collections import OrderedDict, deque
from collections.abc import Callable, Mapping, Sequence
from dataclasses import dataclass
from enum import Enum
from types import MappingProxyType
from typing import Any, Protocol

from computer_controller.contracts.actions import (
    ClickAction,
    CollapseAction,
    DecrementAction,
    ExpandAction,
    FocusAction,
    IncrementAction,
    InvokeAction,
    PressAction,
    SelectAction,
    SetTextAction,
    SetValueAction,
)
from computer_controller.contracts.base import CONTRACT_VERSION, UNSET, UnsetType
from computer_controller.contracts.outcomes import CleanupStatus
from computer_controller.contracts.roots import NativeRootDescriptor, RootCapability
from computer_controller.contracts.scalars import (
    MAX_SAFE_JSON_INTEGER,
    MouseButton,
    Rect,
    RootKind,
)
from computer_controller.contracts.states import (
    ProtectedFieldState,
    SemanticActionName,
    SemanticFieldBoundedText4096,
    SemanticFieldBoundedText65536,
    SemanticFieldJsonSafeScalar,
    TruncationReason,
)
from computer_controller.contracts.stores import NativeLookOwner
from computer_controller.contracts.workers import (
    AxCommand,
    AxDispatchResult,
    AxDispatchSemanticPayload,
    AxEnumerateRootsPayload,
    AxEnumerateRootsResult,
    AxObserveSemanticPayload,
    AxProbePayload,
    AxProbeResult,
    AxReleaseLookPayload,
    AxReleaseLookResult,
    AxRequestEnvelope,
    AxResolveTargetPayload,
    AxResolveTargetResult,
    AxResponseEnvelope,
    AxSemanticTreeResult,
    AxShutdownResult,
    AxWorkerError,
    AxWorkerErrorCode,
    AxNormalizedNode,
    NativeElementLocator,
    NativeRootLocator,
)
from computer_controller.platforms.macos.native import macos_process_generation
from computer_controller.platforms.native_window_identity import (
    NativeWindowIdentityMap,
)


MACOS_AX_PROVIDER = "macos_ax"
MACOS_AX_LOOKS_MAX = 8


class MacAxAttribute(str, Enum):
    ROLE = "AXRole"
    SUBROLE = "AXSubrole"
    IDENTIFIER = "AXIdentifier"
    TITLE = "AXTitle"
    DESCRIPTION = "AXDescription"
    HELP = "AXHelp"
    VALUE = "AXValue"
    CHILDREN = "AXChildren"
    POSITION = "AXPosition"
    SIZE = "AXSize"
    ENABLED = "AXEnabled"
    FOCUSED = "AXFocused"
    SELECTED = "AXSelected"
    EXPANDED = "AXExpanded"
    HIDDEN = "AXHidden"
    BUSY = "AXElementBusy"
    MINIMIZED = "AXMinimized"
    MODAL = "AXModal"
    PROTECTED = "AXProtected"
    WINDOWS = "AXWindows"
    FRONTMOST = "AXFrontmost"
    FOCUSED_WINDOW = "AXFocusedWindow"
    WINDOW_NUMBER = "AXWindowNumber"


class MacAxNativeAction(str, Enum):
    PRESS = "AXPress"
    INCREMENT = "AXIncrement"
    DECREMENT = "AXDecrement"
    SHOW_MENU = "AXShowMenu"
    CONFIRM = "AXConfirm"


class MacAxAttributeState(str, Enum):
    VALUE = "value"
    NO_VALUE = "no_value"
    UNSUPPORTED = "unsupported"


@dataclass(frozen=True)
class MacAxAttributeValue:
    state: MacAxAttributeState
    value: object = None

    @classmethod
    def present(cls, value: object) -> "MacAxAttributeValue":
        return cls(MacAxAttributeState.VALUE, value)

    @classmethod
    def no_value(cls) -> "MacAxAttributeValue":
        return cls(MacAxAttributeState.NO_VALUE)

    @classmethod
    def unsupported(cls) -> "MacAxAttributeValue":
        return cls(MacAxAttributeState.UNSUPPORTED)


@dataclass(frozen=True)
class MacAxChildren:
    values: tuple[object, ...]
    total_count: int
    incomplete: bool = False


class MacAxNativeError(RuntimeError):
    """Safe native fault carrying no AX object or protected value."""

    def __init__(
        self,
        *,
        code: AxWorkerErrorCode,
        category: str,
        message: str,
        retryable: bool = False,
    ) -> None:
        super().__init__(message)
        self.code = code
        self.category = category
        self.safe_message = message
        self.retryable = retryable


class MacAxDeadlineExceeded(MacAxNativeError):
    def __init__(self) -> None:
        super().__init__(
            code=AxWorkerErrorCode.DEADLINE_EXCEEDED,
            category="ax_deadline_exceeded",
            message="macOS Accessibility operation exceeded its deadline",
        )


class MacAxBackend(Protocol):
    """Native seam. Implementations and AX objects live only in the worker."""

    def is_trusted(self) -> bool: ...

    def resolve_root(
        self,
        root: NativeRootLocator,
        deadline_ns: int,
    ) -> object: ...

    def enumerate_roots(
        self,
        *,
        pid: int | None,
        include_transient: bool,
        deadline_ns: int,
    ) -> tuple[NativeRootDescriptor, ...]: ...

    def attribute(
        self,
        element: object,
        name: MacAxAttribute,
        deadline_ns: int,
    ) -> MacAxAttributeValue: ...

    def children(
        self,
        element: object,
        limit: int,
        deadline_ns: int,
    ) -> MacAxChildren: ...

    def action_names(
        self,
        element: object,
        deadline_ns: int,
    ) -> tuple[str, ...]: ...

    def is_settable(
        self,
        element: object,
        name: MacAxAttribute,
        deadline_ns: int,
    ) -> bool: ...

    def perform_action(
        self,
        element: object,
        action: str,
        deadline_ns: int,
    ) -> None: ...

    def set_attribute(
        self,
        element: object,
        name: MacAxAttribute,
        value: object,
        deadline_ns: int,
    ) -> None: ...


class PyObjCMacAxBackend:
    """Minimal, lazy PyObjC binding for worker-side Accessibility calls."""

    def __init__(
        self,
        *,
        monotonic_ns: Callable[[], int] = time.monotonic_ns,
    ) -> None:
        self._monotonic_ns = monotonic_ns
        self._window_identities = NativeWindowIdentityMap(prefix="window-token")
        self._ax: Any | None = None
        self._appkit: Any | None = None
        self._import_error = False
        if platform.system() != "Darwin":
            self._import_error = True
            return
        try:
            self._ax = importlib.import_module("ApplicationServices")
            self._appkit = importlib.import_module("AppKit")
        except (ImportError, OSError):
            self._import_error = True

    def is_trusted(self) -> bool:
        return bool(
            self._ax is not None
            and not self._import_error
            and self._ax.AXIsProcessTrusted()
        )

    def resolve_root(
        self,
        root: NativeRootLocator,
        deadline_ns: int,
    ) -> object:
        self._require_available()
        self._check_deadline(deadline_ns)
        if root.provider != MACOS_AX_PROVIDER:
            raise MacAxNativeError(
                code=AxWorkerErrorCode.ROOT_NOT_FOUND,
                category="ax_provider_mismatch",
                message="root does not belong to the macOS AX provider",
            )
        if isinstance(root.pid, UnsetType):
            if root.native_surface_identity not in {"desktop", "system-wide"}:
                raise MacAxNativeError(
                    code=AxWorkerErrorCode.ROOT_NOT_FOUND,
                    category="ax_root_identity_unsupported",
                    message="macOS AX desktop roots require a system-wide identity",
                )
            return self._desktop_root(deadline_ns)

        pid = root.pid
        application = self._ax.AXUIElementCreateApplication(pid)
        if root.native_surface_identity == f"application:{pid}":
            return self._validate_root(application, deadline_ns)

        windows, _ = self._bounded_attribute_values(
            application,
            MacAxAttribute.WINDOWS,
            10_000,
            deadline_ns,
        )
        if not windows:
            raise MacAxNativeError(
                code=AxWorkerErrorCode.ROOT_NOT_FOUND,
                category="ax_window_not_found",
                message="the requested macOS AX window is unavailable",
            )
        if root.native_surface_identity.startswith(
            self._window_identity_map().identity_prefix
        ):
            if isinstance(root.process_generation, UnsetType):
                raise self._root_not_found()
            resolved = self._window_identity_map().resolve(
                root.native_surface_identity,
                (pid, root.process_generation),
                windows,
            )
            if resolved is None:
                raise self._root_not_found()
            return self._validate_root(resolved, deadline_ns)
        for window in windows:
            self._check_deadline(deadline_ns)
            identities: set[str] = set()
            number = self.attribute(
                window,
                MacAxAttribute.WINDOW_NUMBER,
                deadline_ns,
            )
            if number.state == MacAxAttributeState.VALUE and isinstance(
                number.value, int
            ):
                identities.add(f"window:{number.value}")
                identities.add(str(number.value))
            identifier = self.attribute(
                window,
                MacAxAttribute.IDENTIFIER,
                deadline_ns,
            )
            if identifier.state == MacAxAttributeState.VALUE and isinstance(
                identifier.value, str
            ):
                identities.add(f"identifier:{identifier.value}")
            if root.native_surface_identity in identities:
                return self._validate_root(window, deadline_ns)
        raise MacAxNativeError(
            code=AxWorkerErrorCode.ROOT_NOT_FOUND,
            category="ax_window_not_found",
            message="the requested macOS AX window is unavailable",
        )

    def attribute(
        self,
        element: object,
        name: MacAxAttribute,
        deadline_ns: int,
    ) -> MacAxAttributeValue:
        if isinstance(element, _MacAxDesktopRoot):
            values = {
                MacAxAttribute.ROLE: "AXSystemWide",
                MacAxAttribute.IDENTIFIER: "desktop",
                MacAxAttribute.TITLE: "Desktop",
                MacAxAttribute.ENABLED: True,
                MacAxAttribute.HIDDEN: False,
            }
            if name in values:
                return MacAxAttributeValue.present(values[name])
            return MacAxAttributeValue.unsupported()
        self._prepare_call(element, deadline_ns)
        error, value = self._ax.AXUIElementCopyAttributeValue(
            element,
            name.value,
            None,
        )
        if error == self._ax.kAXErrorSuccess:
            if value is None:
                return MacAxAttributeValue.no_value()
            return MacAxAttributeValue.present(
                self._decode_attribute_value(name, value)
            )
        if error in {
            self._ax.kAXErrorAttributeUnsupported,
            self._ax.kAXErrorNotImplemented,
        }:
            return MacAxAttributeValue.unsupported()
        if error == self._ax.kAXErrorNoValue:
            return MacAxAttributeValue.no_value()
        self._raise_ax_error(error, f"copy_{name.value}", deadline_ns)
        raise AssertionError("unreachable")

    def children(
        self,
        element: object,
        limit: int,
        deadline_ns: int,
    ) -> MacAxChildren:
        if isinstance(element, _MacAxDesktopRoot):
            return MacAxChildren(
                element.applications[: max(limit, 0)],
                len(element.applications) + int(element.incomplete),
                incomplete=element.incomplete,
            )
        try:
            values, total = self._bounded_attribute_values(
                element,
                MacAxAttribute.CHILDREN,
                min(max(limit, 0), 5_000),
                deadline_ns,
            )
        except MacAxNativeError as exc:
            if exc.code in {
                AxWorkerErrorCode.DEADLINE_EXCEEDED,
                AxWorkerErrorCode.PROVIDER_UNAVAILABLE,
                AxWorkerErrorCode.ELEMENT_NOT_FOUND,
            }:
                raise
            return MacAxChildren((), 1, incomplete=True)
        return MacAxChildren(values, total)

    def action_names(
        self,
        element: object,
        deadline_ns: int,
    ) -> tuple[str, ...]:
        if isinstance(element, _MacAxDesktopRoot):
            return ()
        self._prepare_call(element, deadline_ns)
        error, values = self._ax.AXUIElementCopyActionNames(element, None)
        if error != self._ax.kAXErrorSuccess:
            self._check_deadline(deadline_ns)
            if error in {
                self._ax.kAXErrorAPIDisabled,
                self._ax.kAXErrorInvalidUIElement,
            }:
                self._raise_ax_error(error, "copy_actions", deadline_ns)
            return ()
        return tuple(
            value for value in (values or ())[:64] if isinstance(value, str)
        )

    def is_settable(
        self,
        element: object,
        name: MacAxAttribute,
        deadline_ns: int,
    ) -> bool:
        if isinstance(element, _MacAxDesktopRoot):
            return False
        self._prepare_call(element, deadline_ns)
        error, settable = self._ax.AXUIElementIsAttributeSettable(
            element,
            name.value,
            None,
        )
        if error != self._ax.kAXErrorSuccess:
            self._check_deadline(deadline_ns)
            if error in {
                self._ax.kAXErrorAPIDisabled,
                self._ax.kAXErrorInvalidUIElement,
            }:
                self._raise_ax_error(error, "attribute_settable", deadline_ns)
            return False
        return bool(settable)

    def perform_action(
        self,
        element: object,
        action: str,
        deadline_ns: int,
    ) -> None:
        if isinstance(element, _MacAxDesktopRoot):
            raise MacAxNativeError(
                code=AxWorkerErrorCode.OPERATION_UNSUPPORTED,
                category="ax_desktop_action_unsupported",
                message="the synthetic macOS desktop root has no AX actions",
            )
        self._prepare_call(element, deadline_ns)
        error = self._ax.AXUIElementPerformAction(element, action)
        if error != self._ax.kAXErrorSuccess:
            self._raise_ax_error(error, "perform_action", deadline_ns)

    def set_attribute(
        self,
        element: object,
        name: MacAxAttribute,
        value: object,
        deadline_ns: int,
    ) -> None:
        if isinstance(element, _MacAxDesktopRoot):
            raise MacAxNativeError(
                code=AxWorkerErrorCode.OPERATION_UNSUPPORTED,
                category="ax_desktop_attribute_unsupported",
                message="the synthetic macOS desktop root has no settable attributes",
            )
        self._prepare_call(element, deadline_ns)
        error = self._ax.AXUIElementSetAttributeValue(
            element,
            name.value,
            value,
        )
        if error != self._ax.kAXErrorSuccess:
            self._raise_ax_error(error, "set_attribute", deadline_ns)

    def _validate_root(self, element: object, deadline_ns: int) -> object:
        try:
            role = self.attribute(element, MacAxAttribute.ROLE, deadline_ns)
        except MacAxNativeError as exc:
            if exc.code == AxWorkerErrorCode.ELEMENT_NOT_FOUND:
                raise MacAxNativeError(
                    code=AxWorkerErrorCode.ROOT_NOT_FOUND,
                    category="ax_root_not_found",
                    message="the requested macOS AX root is unavailable",
                ) from exc
            raise
        if role.state != MacAxAttributeState.VALUE:
            raise MacAxNativeError(
                code=AxWorkerErrorCode.ROOT_NOT_FOUND,
                category="ax_root_not_found",
                message="the requested macOS AX root is unavailable",
            )
        return element

    def enumerate_roots(
        self,
        *,
        pid: int | None,
        include_transient: bool,
        deadline_ns: int,
    ) -> tuple[NativeRootDescriptor, ...]:
        self._require_available()
        self._check_deadline(deadline_ns)
        roots: list[NativeRootDescriptor] = []
        if pid is None:
            roots.append(
                NativeRootDescriptor(
                    provider=MACOS_AX_PROVIDER,
                    provider_identity="ax:desktop",
                    native_surface_identity="desktop",
                    kind=RootKind.DESKTOP,
                    active=True,
                    focused=False,
                    transient=False,
                    capabilities=list(_ROOT_CAPABILITIES),
                )
            )

        running = self._running_applications(deadline_ns)
        for application in running:
            self._check_deadline(deadline_ns)
            application_pid = int(application.processIdentifier())
            if (
                application_pid <= 0
                or application.isTerminated()
                or (pid is not None and application_pid != pid)
            ):
                continue
            process_generation = _macos_process_generation(application)
            if process_generation is None:
                continue
            native_application = self._ax.AXUIElementCreateApplication(
                application_pid
            )
            try:
                native_application = self._validate_root(
                    native_application, deadline_ns
                )
                # AppKit's isActive can remain cached in this non-AppKit
                # worker loop. AXFrontmost is a fresh native attribute read.
                frontmost = self.attribute(
                    native_application, MacAxAttribute.FRONTMOST, deadline_ns
                )
                windows, _ = self._bounded_attribute_values(
                    native_application,
                    MacAxAttribute.WINDOWS,
                    max(0, 10_000 - len(roots)),
                    deadline_ns,
                )
            except MacAxNativeError as exc:
                if exc.code == AxWorkerErrorCode.DEADLINE_EXCEEDED:
                    raise
                continue

            app_identity = (
                f"ax:application:{application_pid}:{process_generation}"
            )
            app_name = _bounded_native_text(application.localizedName(), 1_024)
            bundle_id = _bounded_native_text(application.bundleIdentifier(), 1_024)
            application_active = (
                frontmost.state == MacAxAttributeState.VALUE
                and bool(frontmost.value)
            )
            app_values: dict[str, object] = {
                "provider": MACOS_AX_PROVIDER,
                "provider_identity": app_identity,
                "native_surface_identity": f"application:{application_pid}",
                "pid": application_pid,
                "process_generation": process_generation,
                "kind": RootKind.APPLICATION,
                "active": application_active,
                "focused": application_active,
                "transient": False,
                "capabilities": list(_ROOT_CAPABILITIES),
            }
            if app_name:
                app_values["app_name"] = app_name
            if bundle_id:
                app_values["bundle_id"] = bundle_id
            roots.append(NativeRootDescriptor(**app_values))
            if len(roots) >= 10_000:
                break

            focused_window = self.attribute(
                native_application,
                MacAxAttribute.FOCUSED_WINDOW,
                deadline_ns,
            )
            for index, window in enumerate(windows):
                self._check_deadline(deadline_ns)
                descriptor = self._window_descriptor(
                    window,
                    index=index,
                    application_pid=application_pid,
                    process_generation=process_generation,
                    app_identity=app_identity,
                    app_name=app_name,
                    bundle_id=bundle_id,
                    focused_window=(
                        focused_window.value
                        if application_active and focused_window.state == MacAxAttributeState.VALUE
                        else None
                    ),
                    deadline_ns=deadline_ns,
                )
                if descriptor.transient and not include_transient:
                    continue
                roots.append(descriptor)
                if len(roots) >= 10_000:
                    break
            if len(roots) >= 10_000:
                break
        return tuple(roots)

    def _window_descriptor(
        self,
        window: object,
        *,
        index: int,
        application_pid: int,
        process_generation: int,
        app_identity: str,
        app_name: str | None,
        bundle_id: str | None,
        focused_window: object | None,
        deadline_ns: int,
    ) -> NativeRootDescriptor:
        role = self.attribute(window, MacAxAttribute.ROLE, deadline_ns)
        subrole = self.attribute(window, MacAxAttribute.SUBROLE, deadline_ns)
        native_role = role.value if role.state == MacAxAttributeState.VALUE else ""
        native_subrole = (
            subrole.value if subrole.state == MacAxAttributeState.VALUE else ""
        )
        kind = _macos_root_kind(str(native_role), str(native_subrole))
        transient = kind in {RootKind.DIALOG, RootKind.SHEET, RootKind.POPOVER}
        number = self.attribute(window, MacAxAttribute.WINDOW_NUMBER, deadline_ns)
        identifier = self.attribute(window, MacAxAttribute.IDENTIFIER, deadline_ns)
        if number.state == MacAxAttributeState.VALUE and isinstance(number.value, int):
            surface_identity = f"window:{number.value}"
        elif identifier.state == MacAxAttributeState.VALUE and isinstance(
            identifier.value, str
        ) and identifier.value:
            surface_identity = f"identifier:{identifier.value[:384]}"
        else:
            surface_identity = self._window_identity_map().identity(
                (application_pid, process_generation),
                window,
            )
        title = self.attribute(window, MacAxAttribute.TITLE, deadline_ns)
        minimized = self.attribute(window, MacAxAttribute.MINIMIZED, deadline_ns)
        focused = focused_window is not None and window == focused_window
        values: dict[str, object] = {
            "provider": MACOS_AX_PROVIDER,
            "provider_identity": (
                f"ax:{application_pid}:{process_generation}:{surface_identity}"
            ),
            "native_surface_identity": surface_identity,
            "pid": application_pid,
            "process_generation": process_generation,
            "kind": kind,
            "active": focused,
            "focused": focused,
            "transient": transient,
            "parent_provider_identity": app_identity,
            "capabilities": list(_ROOT_CAPABILITIES),
        }
        if title.state == MacAxAttributeState.VALUE and isinstance(title.value, str):
            values["title"] = title.value[:4_096]
        if app_name:
            values["app_name"] = app_name
        if bundle_id:
            values["bundle_id"] = bundle_id
        if minimized.state == MacAxAttributeState.VALUE and bool(minimized.value):
            values["active"] = False
            values["focused"] = False
        position = self.attribute(window, MacAxAttribute.POSITION, deadline_ns)
        size = self.attribute(window, MacAxAttribute.SIZE, deadline_ns)
        point = (
            _point_tuple(position.value)
            if position.state == MacAxAttributeState.VALUE
            else None
        )
        dimensions = (
            _size_tuple(size.value)
            if size.state == MacAxAttributeState.VALUE
            else None
        )
        if point is not None and dimensions is not None:
            try:
                values["bounds"] = Rect(
                    x=point[0],
                    y=point[1],
                    width=dimensions[0],
                    height=dimensions[1],
                )
            except ValueError:
                pass
        return NativeRootDescriptor(**values)

    def _window_identity_map(self) -> NativeWindowIdentityMap:
        identities = getattr(self, "_window_identities", None)
        if identities is None:
            identities = NativeWindowIdentityMap(prefix="window-token")
            self._window_identities = identities
        return identities

    @staticmethod
    def _root_not_found() -> MacAxNativeError:
        return MacAxNativeError(
            code=AxWorkerErrorCode.ROOT_NOT_FOUND,
            category="ax_window_not_found",
            message="the requested macOS AX window is unavailable",
        )

    def _running_applications(self, deadline_ns: int):
        # NSWorkspace updates its application list through run-loop notifications.
        # The AX worker handles requests synchronously, without an AppKit main loop.
        self._check_deadline(deadline_ns)
        self._appkit.NSRunLoop.currentRunLoop().runUntilDate_(
            self._appkit.NSDate.dateWithTimeIntervalSinceNow_(0.001)
        )
        self._check_deadline(deadline_ns)
        return self._appkit.NSWorkspace.sharedWorkspace().runningApplications()

    def _desktop_root(self, deadline_ns: int) -> "_MacAxDesktopRoot":
        self._require_available()
        self._check_deadline(deadline_ns)
        applications: list[object] = []
        running = self._running_applications(deadline_ns)
        scan_deadline_ns = min(
            deadline_ns,
            self._monotonic_ns() + 1_000_000_000,
        )
        incomplete = False
        for application in running:
            if self._monotonic_ns() >= scan_deadline_ns:
                incomplete = True
                break
            pid = int(application.processIdentifier())
            if pid <= 0 or application.isTerminated():
                continue
            candidate = self._ax.AXUIElementCreateApplication(pid)
            try:
                role = self.attribute(
                    candidate,
                    MacAxAttribute.ROLE,
                    min(
                        scan_deadline_ns,
                        self._monotonic_ns() + 50_000_000,
                    ),
                )
            except MacAxDeadlineExceeded:
                continue
            except MacAxNativeError:
                # Desktop scope is a bounded best-effort aggregate. A process
                # that cannot answer AX is not a valid child of this snapshot;
                # explicit application/window roots still fail visibly in
                # _validate_root().
                continue
            if role.state != MacAxAttributeState.VALUE:
                continue
            applications.append(candidate)
            if len(applications) >= 10_000:
                incomplete = True
                break
        return _MacAxDesktopRoot(tuple(applications), incomplete)

    def _decode_attribute_value(
        self,
        name: MacAxAttribute,
        value: object,
    ) -> object:
        expected_type = {
            MacAxAttribute.POSITION: self._ax.kAXValueCGPointType,
            MacAxAttribute.SIZE: self._ax.kAXValueCGSizeType,
        }.get(name)
        if expected_type is None:
            return value
        try:
            if self._ax.AXValueGetType(value) != expected_type:
                return value
            success, decoded = self._ax.AXValueGetValue(
                value,
                expected_type,
                None,
            )
        except (TypeError, ValueError):
            return value
        return decoded if success else value

    def _bounded_attribute_values(
        self,
        element: object,
        name: MacAxAttribute,
        limit: int,
        deadline_ns: int,
    ) -> tuple[tuple[object, ...], int]:
        self._prepare_call(element, deadline_ns)
        error, count = self._ax.AXUIElementGetAttributeValueCount(
            element,
            name.value,
            None,
        )
        if error in {
            self._ax.kAXErrorAttributeUnsupported,
            self._ax.kAXErrorNoValue,
            self._ax.kAXErrorNotImplemented,
        }:
            return (), 0
        if error != self._ax.kAXErrorSuccess:
            self._raise_ax_error(error, f"count_{name.value}", deadline_ns)
        requested = min(max(limit, 0), max(0, int(count)))
        if requested == 0:
            return (), int(count)
        self._prepare_call(element, deadline_ns)
        error, values = self._ax.AXUIElementCopyAttributeValues(
            element,
            name.value,
            0,
            requested,
            None,
        )
        if error != self._ax.kAXErrorSuccess:
            self._raise_ax_error(error, f"copy_{name.value}", deadline_ns)
        return tuple(values or ()), int(count)

    def _prepare_call(self, element: object, deadline_ns: int) -> None:
        self._require_available()
        self._check_deadline(deadline_ns)
        remaining = max(
            (deadline_ns - self._monotonic_ns()) / 1_000_000_000,
            0.001,
        )
        error = self._ax.AXUIElementSetMessagingTimeout(element, remaining)
        if error not in {
            self._ax.kAXErrorSuccess,
            self._ax.kAXErrorIllegalArgument,
            self._ax.kAXErrorAttributeUnsupported,
        }:
            self._raise_ax_error(error, "set_messaging_timeout", deadline_ns)

    def _check_deadline(self, deadline_ns: int) -> None:
        if self._monotonic_ns() >= deadline_ns:
            raise MacAxDeadlineExceeded()

    def _require_available(self) -> None:
        if self._ax is None or self._appkit is None or self._import_error:
            raise MacAxNativeError(
                code=AxWorkerErrorCode.PROVIDER_UNAVAILABLE,
                category="ax_framework_unavailable",
                message="macOS ApplicationServices is unavailable",
            )

    def _raise_ax_error(
        self,
        error: int,
        operation: str,
        deadline_ns: int,
    ) -> None:
        if self._monotonic_ns() >= deadline_ns:
            raise MacAxDeadlineExceeded()
        mapping = {
            self._ax.kAXErrorAPIDisabled: (
                AxWorkerErrorCode.PROVIDER_UNAVAILABLE,
                "ax_authorization_disabled",
                "macOS Accessibility authorization is unavailable",
            ),
            self._ax.kAXErrorInvalidUIElement: (
                AxWorkerErrorCode.ELEMENT_NOT_FOUND,
                "ax_element_invalid",
                "the macOS Accessibility element is no longer valid",
            ),
            self._ax.kAXErrorActionUnsupported: (
                AxWorkerErrorCode.OPERATION_UNSUPPORTED,
                "ax_action_unsupported",
                "the macOS Accessibility action is unsupported",
            ),
            self._ax.kAXErrorCannotComplete: (
                AxWorkerErrorCode.NATIVE_ERROR,
                "ax_cannot_complete",
                "macOS Accessibility could not complete the native call",
            ),
        }
        code, category, message = mapping.get(
            error,
            (
                AxWorkerErrorCode.NATIVE_ERROR,
                "ax_native_error",
                "macOS Accessibility returned a native error",
            ),
        )
        raise MacAxNativeError(
            code=code,
            category=f"{category}:{operation}"[:128],
            message=message,
        )


@dataclass(frozen=True)
class _MacAxDesktopRoot:
    applications: tuple[object, ...]
    incomplete: bool


@dataclass(frozen=True)
class _LookElement:
    native: object
    locator: NativeElementLocator
    actions: tuple[SemanticActionName, ...]
    protected: bool


@dataclass(frozen=True)
class _LookRecord:
    look_id: str
    provider_generation: int
    elements: Mapping[str, _LookElement]


class _NativeLookTable:
    def __init__(self, maximum: int = MACOS_AX_LOOKS_MAX) -> None:
        self._maximum = maximum
        self._records: OrderedDict[str, _LookRecord] = OrderedDict()

    def insert(self, record: _LookRecord) -> None:
        while len(self._records) >= self._maximum:
            self._records.popitem(last=False)
        self._records[record.look_id] = record

    def get(
        self,
        owner: NativeLookOwner,
        *,
        generation: int,
        slot_id: int,
    ) -> _LookRecord | None:
        record = self._records.get(owner.look_id)
        if record is None:
            return None
        if (
            owner.owner_slot_id != slot_id
            or owner.owner_worker_generation != generation
            or owner.provider_generation != record.provider_generation
        ):
            return None
        return record

    def release(
        self,
        owner: NativeLookOwner,
        *,
        generation: int,
        slot_id: int,
    ) -> bool:
        if self.get(owner, generation=generation, slot_id=slot_id) is None:
            return False
        self._records.pop(owner.look_id, None)
        return True

    def clear(self) -> None:
        self._records.clear()


@dataclass
class _NodeDraft:
    native: object
    parent_index: int | None
    depth: int
    path: tuple[int, ...]
    role: str
    name: SemanticFieldBoundedText4096
    description: SemanticFieldBoundedText65536
    value: SemanticFieldJsonSafeScalar
    text: SemanticFieldBoundedText65536
    states: list[str]
    actions: list[SemanticActionName]
    bounds: Rect | UnsetType
    children: list[int]
    protected: bool
    provider_identity: str
    token: str


class MacAxSemanticWorker:
    """Single-loop worker handler with bounded immutable native looks."""

    slot_id = 0

    def __init__(
        self,
        *,
        generation: int,
        backend: MacAxBackend,
        monotonic_ns: Callable[[], int] = time.monotonic_ns,
        looks_max: int = MACOS_AX_LOOKS_MAX,
    ) -> None:
        self.generation = generation
        self._backend = backend
        self._monotonic_ns = monotonic_ns
        self._looks = _NativeLookTable(looks_max)
        self._closed = False

    def send(self, request: AxRequestEnvelope) -> AxResponseEnvelope:
        if request.worker_generation != self.generation:
            return self._error(
                request,
                MacAxNativeError(
                    code=AxWorkerErrorCode.GENERATION_MISMATCH,
                    category="generation_mismatch",
                    message="request belongs to another worker generation",
                ),
            )
        if self._closed and request.command != AxCommand.SHUTDOWN:
            return self._error(
                request,
                MacAxNativeError(
                    code=AxWorkerErrorCode.PROVIDER_UNAVAILABLE,
                    category="ax_worker_closed",
                    message="macOS Accessibility worker is closed",
                ),
            )
        if self._monotonic_ns() >= request.absolute_deadline_monotonic_ns:
            return self._error(request, MacAxDeadlineExceeded())
        try:
            if request.command == AxCommand.PROBE:
                return self._probe(request)
            if request.command == AxCommand.SHUTDOWN:
                return self._shutdown(request)
            if request.command == AxCommand.RELEASE_LOOK:
                return self._release(request)
            if not self._backend.is_trusted():
                raise MacAxNativeError(
                    code=AxWorkerErrorCode.PROVIDER_UNAVAILABLE,
                    category="accessibility_not_authorized",
                    message="macOS Accessibility authorization is required",
                )
            if request.command == AxCommand.ENUMERATE_ROOTS:
                return self._enumerate_roots(request)
            if request.command == AxCommand.OBSERVE_SEMANTIC:
                return self._observe(request)
            if request.command == AxCommand.RESOLVE_TARGET:
                return self._resolve(request)
            if request.command == AxCommand.DISPATCH_SEMANTIC:
                return self._dispatch(request)
            raise MacAxNativeError(
                code=AxWorkerErrorCode.OPERATION_UNSUPPORTED,
                category="phase1_command_unsupported",
                message="the command is not supported by the Phase 1 macOS provider",
            )
        except MacAxNativeError as exc:
            return self._error(request, exc)
        except (TypeError, ValueError, OverflowError):
            return self._error(
                request,
                MacAxNativeError(
                    code=AxWorkerErrorCode.NATIVE_ERROR,
                    category="ax_translation_error",
                    message="macOS Accessibility returned an invalid bounded value",
                ),
            )
        except Exception:
            return self._error(
                request,
                MacAxNativeError(
                    code=AxWorkerErrorCode.NATIVE_ERROR,
                    category="ax_native_exception",
                    message="macOS Accessibility raised an unexpected native error",
                ),
            )

    def __call__(self, request: AxRequestEnvelope) -> AxResponseEnvelope:
        return self.send(request)

    def close(self) -> None:
        self._looks.clear()
        self._closed = True

    def _probe(self, request: AxRequestEnvelope) -> AxResponseEnvelope:
        payload = request.payload
        assert isinstance(payload, AxProbePayload)
        requested = payload.provider
        matches = isinstance(requested, UnsetType) or requested == MACOS_AX_PROVIDER
        return self._success(
            request,
            AxProbeResult(
                provider=MACOS_AX_PROVIDER,
                ready=matches and self._backend.is_trusted(),
                capabilities=(list(_PROVIDER_CAPABILITIES) if matches else []),
            ),
        )

    def _observe(self, request: AxRequestEnvelope) -> AxResponseEnvelope:
        payload = request.payload
        assert isinstance(payload, AxObserveSemanticPayload)
        root = self._backend.resolve_root(
            payload.root,
            request.absolute_deadline_monotonic_ns,
        )
        tree = self._collect_tree(
            root,
            payload,
            request.absolute_deadline_monotonic_ns,
        )
        return self._success(request, tree)

    def _enumerate_roots(
        self, request: AxRequestEnvelope
    ) -> AxResponseEnvelope:
        payload = request.payload
        assert isinstance(payload, AxEnumerateRootsPayload)
        if payload.provider != MACOS_AX_PROVIDER:
            raise MacAxNativeError(
                code=AxWorkerErrorCode.ROOT_NOT_FOUND,
                category="ax_provider_mismatch",
                message="the requested root provider is not macOS Accessibility",
            )
        roots = self._backend.enumerate_roots(
            pid=None if isinstance(payload.pid, UnsetType) else payload.pid,
            include_transient=payload.include_transient,
            deadline_ns=request.absolute_deadline_monotonic_ns,
        )
        return self._success(
            request,
            AxEnumerateRootsResult(
                provider_generation=self.generation,
                roots=list(roots),
            ),
        )

    def _collect_tree(
        self,
        root: object,
        payload: AxObserveSemanticPayload,
        deadline_ns: int,
    ) -> AxSemanticTreeResult:
        pending = deque([(root, None, 0, (0,))])
        drafts: list[_NodeDraft] = []
        frontier: set[int] = set()
        truncation: TruncationReason | None = None
        field_truncated = False

        while pending and len(drafts) < payload.max_nodes:
            if self._monotonic_ns() >= deadline_ns:
                truncation = TruncationReason.DEADLINE
                frontier.update(
                    parent for _, parent, _, _ in pending if parent is not None
                )
                break
            native, parent, depth, path = pending.popleft()
            try:
                draft, was_field_truncated = self._read_node(
                    native,
                    parent,
                    depth,
                    path,
                    payload,
                    deadline_ns,
                )
            except MacAxNativeError as exc:
                if (
                    exc.code != AxWorkerErrorCode.DEADLINE_EXCEEDED
                    or not drafts
                ):
                    raise
                if parent is not None:
                    frontier.add(parent)
                truncation = TruncationReason.DEADLINE
                break
            index = len(drafts)
            self._inherit_visibility(draft, drafts)
            drafts.append(draft)
            field_truncated = field_truncated or was_field_truncated
            if parent is not None:
                drafts[parent].children.append(index)

            remaining = payload.max_nodes - len(drafts) - len(pending)
            child_limit = max(0, remaining) if depth < payload.max_depth else 0
            try:
                children = self._children_or_incomplete(
                    native,
                    child_limit,
                    deadline_ns,
                )
            except MacAxNativeError as exc:
                if exc.code != AxWorkerErrorCode.DEADLINE_EXCEEDED:
                    raise
                frontier.add(index)
                truncation = TruncationReason.DEADLINE
                break
            if children.total_count > 0 and depth >= payload.max_depth:
                frontier.add(index)
                truncation = truncation or TruncationReason.DEPTH_LIMIT
                continue
            for child_offset, child in enumerate(children.values):
                pending.append((child, index, depth + 1, path + (child_offset,)))
            if (
                children.total_count > len(children.values)
                and len(children.values) >= child_limit
            ):
                frontier.add(index)
                truncation = TruncationReason.NODE_LIMIT
            elif children.incomplete:
                frontier.add(index)
                truncation = truncation or TruncationReason.FIELD_LIMIT
            elif children.total_count > len(children.values):
                frontier.add(index)
                truncation = TruncationReason.NODE_LIMIT

        if pending:
            frontier.update(
                parent for _, parent, _, _ in pending if parent is not None
            )
            truncation = truncation or TruncationReason.NODE_LIMIT
        if truncation is None and field_truncated:
            truncation = TruncationReason.FIELD_LIMIT

        look_id = f"look_mac_{secrets.token_urlsafe(18)}" if payload.retain_look else None
        nodes: list[AxNormalizedNode] = []
        look_elements: dict[str, _LookElement] = {}
        for draft in drafts:
            locator = NativeElementLocator(
                look_id=look_id or "look_not_retained",
                native_element_token=draft.token,
                provider_node_identity=draft.provider_identity,
            )
            nodes.append(
                AxNormalizedNode(
                    provider_node_identity=draft.provider_identity,
                    native_element_token=draft.token,
                    parent_index=(
                        draft.parent_index
                        if draft.parent_index is not None
                        else UNSET
                    ),
                    role=draft.role,
                    name=draft.name,
                    description=draft.description,
                    value=draft.value,
                    text=draft.text,
                    states=draft.states,
                    actions=draft.actions,
                    bounds=draft.bounds,
                    child_indices=draft.children,
                    protected=draft.protected,
                )
            )
            if look_id is not None:
                look_elements[draft.token] = _LookElement(
                    native=draft.native,
                    locator=locator,
                    actions=tuple(draft.actions),
                    protected=draft.protected,
                )

        if look_id is not None:
            self._looks.insert(
                _LookRecord(
                    look_id=look_id,
                    provider_generation=payload.root.provider_generation,
                    elements=MappingProxyType(dict(look_elements)),
                )
            )
        return AxSemanticTreeResult(
            nodes=nodes,
            root_indices=([0] if nodes else []),
            truncated=truncation is not None,
            truncation_reason=truncation or UNSET,
            frontier_indices=sorted(frontier)[:200],
            look_id=look_id or UNSET,
        )

    @staticmethod
    def _inherit_visibility(draft: _NodeDraft, ancestors: list[_NodeDraft]) -> None:
        """Infer missing AXHidden only within a known visible window.

        AX containers need not expose AXHidden or have useful geometry. Walk
        the already bounded tree, respecting hidden/minimized ancestors, and
        require positive intersection with the containing window for inference.
        This describes AX visibility, not absence of visual occlusion.
        """
        parent = draft.parent_index
        window = None
        blocked = "hidden" in draft.states or "minimized" in draft.states
        while parent is not None:
            ancestor = ancestors[parent]
            blocked |= "hidden" in ancestor.states or "minimized" in ancestor.states
            if window is None and ancestor.role == "window":
                window = ancestor
            parent = ancestor.parent_index
        if blocked:
            draft.states = sorted((set(draft.states) - {"visible"}) | {"hidden"})
            return
        if "visible" in draft.states or window is None or "visible" not in window.states:
            return
        bounds, frame = draft.bounds, window.bounds
        if isinstance(bounds, UnsetType) or isinstance(frame, UnsetType):
            return
        if (
            bounds.width > 0 and bounds.height > 0
            and max(bounds.x, frame.x) < min(bounds.x + bounds.width, frame.x + frame.width)
            and max(bounds.y, frame.y) < min(bounds.y + bounds.height, frame.y + frame.height)
        ):
            draft.states = sorted(set(draft.states) | {"visible"})

    def _read_node(
        self,
        native: object,
        parent: int | None,
        depth: int,
        path: tuple[int, ...],
        payload: AxObserveSemanticPayload,
        deadline_ns: int,
    ) -> tuple[_NodeDraft, bool]:
        role_value = self._backend.attribute(
            native,
            MacAxAttribute.ROLE,
            deadline_ns,
        )
        native_role = (
            role_value.value
            if (
                role_value.state == MacAxAttributeState.VALUE
                and isinstance(role_value.value, str)
            )
            else "AXUnknown"
        )
        subrole = self._optional_attribute(
            native,
            MacAxAttribute.SUBROLE,
            deadline_ns,
        )
        protected_attr = self._optional_attribute(
            native,
            MacAxAttribute.PROTECTED,
            deadline_ns,
        )
        protected = (
            native_role == "AXSecureTextField"
            or (
                subrole.state == MacAxAttributeState.VALUE
                and subrole.value == "AXSecureTextField"
            )
            or (
                protected_attr.state == MacAxAttributeState.VALUE
                and bool(protected_attr.value)
            )
        )

        name_native = self._optional_attribute(
            native,
            MacAxAttribute.TITLE,
            deadline_ns,
        )
        description_native = self._optional_attribute(
            native,
            MacAxAttribute.DESCRIPTION,
            deadline_ns,
        )
        if description_native.state != MacAxAttributeState.VALUE:
            description_native = self._optional_attribute(
                native,
                MacAxAttribute.HELP,
                deadline_ns,
            )
        value_native = self._optional_attribute(
            native,
            MacAxAttribute.VALUE,
            deadline_ns,
        )

        name, name_cut = _text_field_4096(name_native, payload.name_limit)
        description, description_cut = _text_field_65536(
            description_native,
            payload.description_limit,
        )
        value, value_cut = _scalar_field(
            value_native,
            payload.value_limit,
            protected=protected,
        )
        text, text_cut = _text_field_65536(
            value_native,
            payload.value_limit,
            protected=protected,
            strings_only=True,
        )
        actions = self._actions(native, native_role, deadline_ns)
        states = self._states(
            native,
            native_role,
            value_native,
            actions,
            deadline_ns,
        )
        bounds = self._bounds(native, deadline_ns)
        identifier = self._optional_attribute(
            native,
            MacAxAttribute.IDENTIFIER,
            deadline_ns,
        )
        identity_hint = (
            str(identifier.value)[:256]
            if identifier.state == MacAxAttributeState.VALUE
            else ""
        )
        digest = hashlib.sha256(
            (
                f"{payload.root.provider_generation}:"
                f"{payload.root.native_surface_identity}:{path}:"
                f"{native_role}:{identity_hint}"
            ).encode("utf-8", errors="replace")
        ).hexdigest()
        return (
            _NodeDraft(
                native=native,
                parent_index=parent,
                depth=depth,
                path=path,
                role=_semantic_role(native_role),
                name=name,
                description=description,
                value=value,
                text=text,
                states=states,
                actions=actions,
                bounds=bounds,
                children=[],
                protected=protected,
                provider_identity=f"ax:{digest}",
                token=f"axn_{secrets.token_urlsafe(18)}",
            ),
            name_cut or description_cut or value_cut or text_cut,
        )

    def _children_or_incomplete(
        self,
        native: object,
        limit: int,
        deadline_ns: int,
    ) -> MacAxChildren:
        try:
            return self._backend.children(native, limit, deadline_ns)
        except MacAxNativeError as exc:
            if exc.code in {
                AxWorkerErrorCode.DEADLINE_EXCEEDED,
                AxWorkerErrorCode.PROVIDER_UNAVAILABLE,
                AxWorkerErrorCode.ELEMENT_NOT_FOUND,
            }:
                raise
            return MacAxChildren((), 1, incomplete=True)

    def _states(
        self,
        native: object,
        native_role: str,
        native_value: MacAxAttributeValue,
        actions: Sequence[SemanticActionName],
        deadline_ns: int,
    ) -> list[str]:
        states: list[str] = []
        observed: dict[MacAxAttribute, MacAxAttributeValue] = {}
        for attribute, positive, negative in (
            (MacAxAttribute.ENABLED, "enabled", "disabled"),
            (MacAxAttribute.FOCUSED, "focused", None),
            (MacAxAttribute.SELECTED, "selected", None),
            (MacAxAttribute.EXPANDED, "expanded", "collapsed"),
            (MacAxAttribute.BUSY, "busy", None),
            (MacAxAttribute.MINIMIZED, "minimized", None),
            (MacAxAttribute.MODAL, "modal", None),
        ):
            value = self._optional_attribute(native, attribute, deadline_ns)
            observed[attribute] = value
            if value.state == MacAxAttributeState.VALUE:
                states.append(positive if bool(value.value) else negative or "")
        hidden = self._optional_attribute(
            native,
            MacAxAttribute.HIDDEN,
            deadline_ns,
        )
        if hidden.state == MacAxAttributeState.VALUE:
            states.append("hidden" if bool(hidden.value) else "visible")
        elif (
            native_role == "AXWindow"
            and observed[MacAxAttribute.MINIMIZED].state == MacAxAttributeState.VALUE
            and not bool(observed[MacAxAttribute.MINIMIZED].value)
        ):
            states.append("visible")
        focused = observed[MacAxAttribute.FOCUSED]
        if (
            focused.state == MacAxAttributeState.VALUE
            and bool(focused.value)
        ):
            if observed[MacAxAttribute.ENABLED].state != MacAxAttributeState.VALUE:
                states.append("enabled")
            if hidden.state != MacAxAttributeState.VALUE:
                states.append("visible")
        if SemanticActionName.SET_TEXT in actions:
            states.append("editable")
        if (
            native_role in {"AXCheckBox", "AXRadioButton"}
            and native_value.state == MacAxAttributeState.VALUE
            and isinstance(native_value.value, (bool, int, float))
            and bool(native_value.value)
        ):
            states.append("checked")
        return sorted({state for state in states if state})

    def _actions(
        self,
        native: object,
        native_role: str,
        deadline_ns: int,
    ) -> list[SemanticActionName]:
        native_actions = set(self._backend.action_names(native, deadline_ns))
        actions: set[SemanticActionName] = set()
        native_mapping = {
            MacAxNativeAction.PRESS.value: SemanticActionName.PRESS,
            MacAxNativeAction.INCREMENT.value: SemanticActionName.INCREMENT,
            MacAxNativeAction.DECREMENT.value: SemanticActionName.DECREMENT,
            MacAxNativeAction.SHOW_MENU.value: SemanticActionName.SHOW_MENU,
            MacAxNativeAction.CONFIRM.value: SemanticActionName.INVOKE,
        }
        for native_name, semantic_name in native_mapping.items():
            if native_name in native_actions:
                actions.add(semantic_name)
        if self._backend.is_settable(
            native,
            MacAxAttribute.FOCUSED,
            deadline_ns,
        ):
            actions.add(SemanticActionName.FOCUS)
        if self._backend.is_settable(
            native,
            MacAxAttribute.VALUE,
            deadline_ns,
        ):
            actions.add(
                SemanticActionName.SET_TEXT
                if native_role in _TEXT_ROLES
                else SemanticActionName.SET_VALUE
            )
        if self._backend.is_settable(
            native,
            MacAxAttribute.SELECTED,
            deadline_ns,
        ):
            actions.add(SemanticActionName.SELECT)
        if self._backend.is_settable(
            native,
            MacAxAttribute.EXPANDED,
            deadline_ns,
        ):
            actions.update(
                {SemanticActionName.EXPAND, SemanticActionName.COLLAPSE}
            )
        return sorted(actions, key=lambda item: item.value)

    def _bounds(self, native: object, deadline_ns: int) -> Rect | UnsetType:
        position = self._optional_attribute(
            native,
            MacAxAttribute.POSITION,
            deadline_ns,
        )
        size = self._optional_attribute(
            native,
            MacAxAttribute.SIZE,
            deadline_ns,
        )
        if (
            position.state != MacAxAttributeState.VALUE
            or size.state != MacAxAttributeState.VALUE
        ):
            return UNSET
        point = _point_tuple(position.value)
        dimensions = _size_tuple(size.value)
        if point is None or dimensions is None:
            return UNSET
        x, y = point
        width, height = dimensions
        try:
            return Rect(x=x, y=y, width=width, height=height)
        except ValueError:
            return UNSET

    def _optional_attribute(
        self,
        native: object,
        attribute: MacAxAttribute,
        deadline_ns: int,
    ) -> MacAxAttributeValue:
        try:
            return self._backend.attribute(native, attribute, deadline_ns)
        except MacAxNativeError as exc:
            if exc.code in {
                AxWorkerErrorCode.DEADLINE_EXCEEDED,
                AxWorkerErrorCode.PROVIDER_UNAVAILABLE,
                AxWorkerErrorCode.ELEMENT_NOT_FOUND,
            }:
                raise
            # Optional metadata must under-report rather than make the whole
            # tree unusable. Required role/children reads and all mutations
            # remain strict.
            return MacAxAttributeValue.unsupported()

    def _resolve(self, request: AxRequestEnvelope) -> AxResponseEnvelope:
        payload = request.payload
        assert isinstance(payload, AxResolveTargetPayload)
        element = self._look_element(payload.owner, payload.element)
        if payload.required_action not in element.actions:
            raise MacAxNativeError(
                code=AxWorkerErrorCode.OPERATION_UNSUPPORTED,
                category="ax_action_not_advertised",
                message="the target did not advertise the requested AX operation",
            )
        return self._success(
            request,
            AxResolveTargetResult(
                resolved=True,
                element=element.locator,
                advertised_actions=list(element.actions),
                reresolved=False,
            ),
        )

    def _dispatch(self, request: AxRequestEnvelope) -> AxResponseEnvelope:
        payload = request.payload
        assert isinstance(payload, AxDispatchSemanticPayload)
        element = self._look_element(payload.owner, payload.element)
        operation = _dispatch_operation(payload, element.actions)
        if operation not in element.actions:
            raise MacAxNativeError(
                code=AxWorkerErrorCode.OPERATION_UNSUPPORTED,
                category="ax_action_not_advertised",
                message="the target did not advertise the requested AX operation",
            )
        if element.protected and operation in {
            SemanticActionName.SET_TEXT,
            SemanticActionName.SET_VALUE,
        }:
            raise MacAxNativeError(
                code=AxWorkerErrorCode.PROTECTED_VALUE,
                category="protected_value",
                message="protected macOS Accessibility values cannot be changed",
            )

        started = True
        try:
            self._execute_native(
                element,
                payload,
                operation,
                request.absolute_deadline_monotonic_ns,
            )
        except MacAxNativeError as exc:
            return self._error(
                request,
                exc,
                native_call_started=started,
                native_call_completed=not isinstance(exc, MacAxDeadlineExceeded),
            )
        except Exception:
            return self._error(
                request,
                MacAxNativeError(
                    code=AxWorkerErrorCode.NATIVE_ERROR,
                    category="ax_native_exception",
                    message="macOS Accessibility raised an unexpected native error",
                ),
                native_call_started=started,
                native_call_completed=False,
            )
        try:
            readback = self._readback(
                element,
                operation,
                request.absolute_deadline_monotonic_ns,
            )
        except MacAxNativeError:
            # The mutation already returned successfully. Readback is optional
            # evidence and cannot turn known provider acceptance into an
            # ambiguous failure.
            readback = {"accepted": True}
        return self._success(
            request,
            AxDispatchResult(
                path_name=f"semantic_{operation.value}",
                provider_operation=operation,
                call_started=True,
                call_returned=True,
                provider_accepted=True,
                provider_readback=readback,
                cleanup_status=CleanupStatus.NOT_NEEDED,
            ),
            native_call_started=True,
            native_call_completed=True,
        )

    def _execute_native(
        self,
        element: _LookElement,
        payload: AxDispatchSemanticPayload,
        operation: SemanticActionName,
        deadline_ns: int,
    ) -> None:
        action = payload.action
        action_mapping = {
            SemanticActionName.PRESS: MacAxNativeAction.PRESS.value,
            SemanticActionName.INVOKE: MacAxNativeAction.CONFIRM.value,
            SemanticActionName.SHOW_MENU: MacAxNativeAction.SHOW_MENU.value,
        }
        if operation in action_mapping:
            self._backend.perform_action(
                element.native,
                action_mapping[operation],
                deadline_ns,
            )
            return
        if operation in {SemanticActionName.INCREMENT, SemanticActionName.DECREMENT}:
            assert isinstance(action, (IncrementAction, DecrementAction))
            native_action = (
                MacAxNativeAction.INCREMENT.value
                if operation == SemanticActionName.INCREMENT
                else MacAxNativeAction.DECREMENT.value
            )
            for _ in range(action.amount):
                self._backend.perform_action(
                    element.native,
                    native_action,
                    deadline_ns,
                )
            return
        attribute_values = {
            SemanticActionName.FOCUS: (MacAxAttribute.FOCUSED, True),
            SemanticActionName.SELECT: (MacAxAttribute.SELECTED, True),
            SemanticActionName.EXPAND: (MacAxAttribute.EXPANDED, True),
            SemanticActionName.COLLAPSE: (MacAxAttribute.EXPANDED, False),
        }
        if operation in attribute_values:
            attribute, value = attribute_values[operation]
        elif operation == SemanticActionName.SET_TEXT:
            assert isinstance(action, SetTextAction)
            attribute, value = MacAxAttribute.VALUE, action.text
        elif operation == SemanticActionName.SET_VALUE:
            assert isinstance(action, SetValueAction)
            attribute, value = MacAxAttribute.VALUE, action.value
        else:
            raise MacAxNativeError(
                code=AxWorkerErrorCode.OPERATION_UNSUPPORTED,
                category="ax_operation_unmapped",
                message="the semantic operation has no safe macOS AX mapping",
            )
        self._backend.set_attribute(element.native, attribute, value, deadline_ns)

    def _readback(
        self,
        element: _LookElement,
        operation: SemanticActionName,
        deadline_ns: int,
    ) -> dict[str, object]:
        if element.protected:
            return {"redacted": True}
        attribute = {
            SemanticActionName.FOCUS: MacAxAttribute.FOCUSED,
            SemanticActionName.SELECT: MacAxAttribute.SELECTED,
            SemanticActionName.EXPAND: MacAxAttribute.EXPANDED,
            SemanticActionName.COLLAPSE: MacAxAttribute.EXPANDED,
            SemanticActionName.SET_TEXT: MacAxAttribute.VALUE,
            SemanticActionName.SET_VALUE: MacAxAttribute.VALUE,
            SemanticActionName.INCREMENT: MacAxAttribute.VALUE,
            SemanticActionName.DECREMENT: MacAxAttribute.VALUE,
        }.get(operation)
        if attribute is None:
            return {"accepted": True}
        value = self._backend.attribute(element.native, attribute, deadline_ns)
        safe = _safe_scalar(value.value) if value.state == MacAxAttributeState.VALUE else None
        return {"accepted": True} if safe is _NO_SCALAR else {"value": safe}

    def _release(self, request: AxRequestEnvelope) -> AxResponseEnvelope:
        payload = request.payload
        assert isinstance(payload, AxReleaseLookPayload)
        released = self._looks.release(
            payload.owner,
            generation=self.generation,
            slot_id=self.slot_id,
        )
        return self._success(
            request,
            AxReleaseLookResult(
                released=released,
                already_absent=not released,
            ),
        )

    def _shutdown(self, request: AxRequestEnvelope) -> AxResponseEnvelope:
        self.close()
        return self._success(request, AxShutdownResult(acknowledged=True))

    def _look_element(
        self,
        owner: NativeLookOwner,
        locator: NativeElementLocator,
    ) -> _LookElement:
        record = self._looks.get(
            owner,
            generation=self.generation,
            slot_id=self.slot_id,
        )
        if record is None:
            raise MacAxNativeError(
                code=AxWorkerErrorCode.LOOK_NOT_FOUND,
                category="look_not_found",
                message="the macOS AX look is absent or stale",
            )
        if locator.look_id != owner.look_id:
            raise MacAxNativeError(
                code=AxWorkerErrorCode.ELEMENT_NOT_FOUND,
                category="element_look_mismatch",
                message="the element does not belong to the supplied look",
            )
        element = record.elements.get(locator.native_element_token)
        if element is None or element.locator != locator:
            raise MacAxNativeError(
                code=AxWorkerErrorCode.ELEMENT_NOT_FOUND,
                category="element_not_found",
                message="the exact macOS AX element is unavailable",
            )
        return element

    def _success(
        self,
        request: AxRequestEnvelope,
        data: object,
        *,
        native_call_started: bool = False,
        native_call_completed: bool = False,
    ) -> AxResponseEnvelope:
        return AxResponseEnvelope(
            contract_version=CONTRACT_VERSION,
            request_id=request.request_id,
            command=request.command,
            ok=True,
            worker_generation=self.generation,
            data=data,
            native_call_started=native_call_started,
            native_call_completed=native_call_completed,
        )

    def _error(
        self,
        request: AxRequestEnvelope,
        error: MacAxNativeError,
        *,
        native_call_started: bool = False,
        native_call_completed: bool = False,
    ) -> AxResponseEnvelope:
        return AxResponseEnvelope(
            contract_version=CONTRACT_VERSION,
            request_id=request.request_id,
            command=request.command,
            ok=False,
            worker_generation=self.generation,
            error=AxWorkerError(
                code=error.code,
                category=error.category,
                message=error.safe_message,
                retryable=error.retryable,
                safe_details={},
            ),
            native_call_started=native_call_started,
            native_call_completed=native_call_completed,
        )


def mac_ax_semantic_handler_factory(generation: int) -> MacAxSemanticWorker:
    """Picklable production factory used inside the private AX child process."""

    return MacAxSemanticWorker(
        generation=generation,
        backend=PyObjCMacAxBackend(),
    )


def _dispatch_operation(
    payload: AxDispatchSemanticPayload,
    advertised: Sequence[SemanticActionName],
) -> SemanticActionName:
    action = payload.action
    direct = {
        PressAction: SemanticActionName.PRESS,
        FocusAction: SemanticActionName.FOCUS,
        SetValueAction: SemanticActionName.SET_VALUE,
        SetTextAction: SemanticActionName.SET_TEXT,
        IncrementAction: SemanticActionName.INCREMENT,
        DecrementAction: SemanticActionName.DECREMENT,
        SelectAction: SemanticActionName.SELECT,
        ExpandAction: SemanticActionName.EXPAND,
        CollapseAction: SemanticActionName.COLLAPSE,
        InvokeAction: SemanticActionName.INVOKE,
    }
    for action_type, operation in direct.items():
        if isinstance(action, action_type):
            return operation
    if isinstance(action, ClickAction):
        if action.count != 1 or action.button == MouseButton.MIDDLE:
            raise MacAxNativeError(
                code=AxWorkerErrorCode.OPERATION_UNSUPPORTED,
                category="semantic_click_unsupported",
                message="macOS AX supports only single left or right semantic clicks",
            )
        if action.button == MouseButton.RIGHT:
            return SemanticActionName.SHOW_MENU
        if SemanticActionName.PRESS in advertised:
            return SemanticActionName.PRESS
        return SemanticActionName.INVOKE
    raise MacAxNativeError(
        code=AxWorkerErrorCode.OPERATION_UNSUPPORTED,
        category="semantic_action_unmapped",
        message="the semantic action has no safe macOS AX mapping",
    )


def _text_field_4096(
    value: MacAxAttributeValue,
    limit: int,
) -> tuple[SemanticFieldBoundedText4096, bool]:
    field, truncated = _text_field(value, min(limit, 4_096))
    return SemanticFieldBoundedText4096(**field), truncated


def _text_field_65536(
    value: MacAxAttributeValue,
    limit: int,
    *,
    protected: bool = False,
    strings_only: bool = False,
) -> tuple[SemanticFieldBoundedText65536, bool]:
    if protected:
        return (
            SemanticFieldBoundedText65536(status=ProtectedFieldState.REDACTED),
            False,
        )
    if strings_only and not isinstance(value.value, str):
        state = (
            ProtectedFieldState.NOT_SUPPORTED
            if value.state == MacAxAttributeState.UNSUPPORTED
            else ProtectedFieldState.NOT_COLLECTED
        )
        return SemanticFieldBoundedText65536(status=state), False
    field, truncated = _text_field(value, min(limit, 65_536))
    return SemanticFieldBoundedText65536(**field), truncated


def _text_field(
    value: MacAxAttributeValue,
    limit: int,
) -> tuple[dict[str, object], bool]:
    if value.state == MacAxAttributeState.UNSUPPORTED:
        return {"status": ProtectedFieldState.NOT_SUPPORTED}, False
    if value.state != MacAxAttributeState.VALUE or value.value is None:
        return {"status": ProtectedFieldState.NOT_COLLECTED}, False
    if not isinstance(value.value, str):
        return {"status": ProtectedFieldState.NOT_SUPPORTED}, False
    text = value.value
    truncated = len(text) > limit
    bounded = text[:limit]
    return (
        {
            "status": ProtectedFieldState.PRESENT,
            "value": bounded,
            "truncated": truncated,
            "original_length": len(text),
        },
        truncated,
    )


def _scalar_field(
    value: MacAxAttributeValue,
    limit: int,
    *,
    protected: bool,
) -> tuple[SemanticFieldJsonSafeScalar, bool]:
    if protected:
        return SemanticFieldJsonSafeScalar(status=ProtectedFieldState.REDACTED), False
    if value.state == MacAxAttributeState.UNSUPPORTED:
        return SemanticFieldJsonSafeScalar(status=ProtectedFieldState.NOT_SUPPORTED), False
    if value.state != MacAxAttributeState.VALUE:
        return SemanticFieldJsonSafeScalar(status=ProtectedFieldState.NOT_COLLECTED), False
    if isinstance(value.value, str):
        maximum = min(limit, 65_536)
        truncated = len(value.value) > maximum
        return (
            SemanticFieldJsonSafeScalar(
                status=ProtectedFieldState.PRESENT,
                value=value.value[:maximum],
                truncated=truncated,
                original_length=len(value.value),
            ),
            truncated,
        )
    safe = _safe_scalar(value.value)
    if safe is _NO_SCALAR:
        return SemanticFieldJsonSafeScalar(status=ProtectedFieldState.NOT_SUPPORTED), False
    return (
        SemanticFieldJsonSafeScalar(
            status=ProtectedFieldState.PRESENT,
            value=safe,
        ),
        False,
    )


_NO_SCALAR = object()


def _safe_scalar(value: object) -> object:
    if value is None or isinstance(value, bool):
        return value
    if isinstance(value, int):
        return value if abs(value) <= MAX_SAFE_JSON_INTEGER else _NO_SCALAR
    if isinstance(value, float):
        return value if math.isfinite(value) else _NO_SCALAR
    if isinstance(value, str):
        return value[:65_536]
    return _NO_SCALAR


def _point_tuple(value: object) -> tuple[float, float] | None:
    if hasattr(value, "x") and hasattr(value, "y"):
        return float(value.x), float(value.y)
    if isinstance(value, Sequence) and len(value) == 2:
        return float(value[0]), float(value[1])
    return None


def _size_tuple(value: object) -> tuple[float, float] | None:
    if hasattr(value, "width") and hasattr(value, "height"):
        return float(value.width), float(value.height)
    if isinstance(value, Sequence) and len(value) == 2:
        return float(value[0]), float(value[1])
    return None


def _macos_process_generation(
    application: object,
    *,
    process_generation: Callable[[int], int | None] = macos_process_generation,
) -> int | None:
    try:
        launched_at = application.launchDate()
        value = (
            int(float(launched_at.timeIntervalSince1970()) * 1_000_000)
            if launched_at is not None
            else 0
        )
    except (AttributeError, TypeError, ValueError, OverflowError):
        value = 0
    if value > 0:
        return value
    try:
        pid = int(application.processIdentifier())
    except (AttributeError, TypeError, ValueError, OverflowError):
        return None
    return process_generation(pid)


def _bounded_native_text(value: object, maximum: int) -> str | None:
    return str(value)[:maximum] if value is not None and str(value) else None


def _macos_root_kind(role: str, subrole: str) -> RootKind:
    if subrole == "AXSheet":
        return RootKind.SHEET
    if subrole == "AXPopover":
        return RootKind.POPOVER
    if role in {"AXDialog", "AXSystemDialog"} or subrole in {
        "AXDialog",
        "AXSystemDialog",
    }:
        return RootKind.DIALOG
    return RootKind.WINDOW


def _semantic_role(native_role: str) -> str:
    mapped = _ROLE_MAP.get(native_role)
    if mapped is not None:
        return mapped
    value = native_role.removeprefix("AX") or "unknown"
    normalized = []
    for index, character in enumerate(value):
        if character.isupper() and index and normalized[-1] != "_":
            normalized.append("_")
        normalized.append(character.lower() if character.isalnum() else "_")
    return "".join(normalized).strip("_")[:128] or "unknown"


_TEXT_ROLES = {"AXTextField", "AXTextArea", "AXSecureTextField"}
_ROLE_MAP = {
    "AXApplication": "application",
    "AXWindow": "window",
    "AXSheet": "sheet",
    "AXDialog": "dialog",
    "AXButton": "button",
    "AXCheckBox": "checkbox",
    "AXRadioButton": "radio_button",
    "AXTextField": "textbox",
    "AXTextArea": "textbox",
    "AXSecureTextField": "textbox",
    "AXStaticText": "text",
    "AXLink": "link",
    "AXImage": "image",
    "AXMenu": "menu",
    "AXMenuItem": "menu_item",
    "AXMenuBar": "menu_bar",
    "AXMenuBarItem": "menu_item",
    "AXPopUpButton": "combobox",
    "AXComboBox": "combobox",
    "AXList": "list",
    "AXRow": "row",
    "AXTable": "table",
    "AXCell": "cell",
    "AXColumn": "column",
    "AXOutline": "tree",
    "AXDisclosureTriangle": "tree_item",
    "AXGroup": "group",
    "AXToolbar": "toolbar",
    "AXTabGroup": "tab_list",
    "AXScrollArea": "scroll_area",
    "AXScrollBar": "scrollbar",
    "AXSlider": "slider",
    "AXIncrementor": "spinbutton",
    "AXProgressIndicator": "progressbar",
    "AXHeading": "heading",
}

_PROVIDER_CAPABILITIES = (
    "enumerate_roots",
    "observe_semantic",
    "resolve_target",
    "dispatch_semantic",
    "release_look",
    "ax_press",
    "ax_invoke",
    "ax_focus",
    "ax_set_value",
    "ax_set_text",
    "ax_increment",
    "ax_decrement",
    "ax_select",
    "ax_expand",
    "ax_collapse",
    "ax_show_menu",
)

_ROOT_CAPABILITIES = (
    RootCapability.SEMANTIC_OBSERVE,
    RootCapability.SEMANTIC_ACTION,
)


__all__ = [
    "MACOS_AX_PROVIDER",
    "MacAxAttribute",
    "MacAxAttributeState",
    "MacAxAttributeValue",
    "MacAxBackend",
    "MacAxChildren",
    "MacAxNativeAction",
    "MacAxNativeError",
    "MacAxSemanticWorker",
    "PyObjCMacAxBackend",
    "mac_ax_semantic_handler_factory",
]
