"""Worker-local Linux AT-SPI translation for the P1-07 protocol."""

from __future__ import annotations

import hashlib
import importlib
import math
import os
import platform
import re
import secrets
import time
from collections import OrderedDict, deque
from collections.abc import Callable, Mapping, Sequence
from dataclasses import dataclass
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
    ScrollAction,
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
    AxNormalizedNode,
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
    NativeElementLocator,
    NativeRootLocator,
)
from computer_controller.platforms.native_window_identity import (
    NativeWindowIdentityMap,
)


LINUX_ATSPI_PROVIDER = "linux_atspi"
LINUX_ATSPI_LOOKS_MAX = 8
_MAX_NATIVE_CHILDREN = 10_000
_READINESS_TIMEOUT_NS = 1_000_000_000
_PROVIDER_CAPABILITIES = (
    "enumerate_roots",
    "observe_semantic",
    "resolve_target",
    "dispatch_semantic",
    "release_look",
)


def _linux_process_generation(pid: int) -> int | None:
    try:
        with open(f"/proc/{pid}/stat", encoding="utf-8") as stat_file:
            stat = stat_file.read()
        command_end = stat.rfind(")")
        if command_end < 0:
            return None
        # The suffix starts at field 3. Process start time is field 22, so its
        # zero-based offset is 19. Splitting after the final parenthesis keeps
        # process names containing spaces from shifting the fields.
        fields = stat[command_end + 1 :].split()
        value = int(fields[19])
        return value if value > 0 else None
    except (OSError, ValueError, IndexError):
        return None


@dataclass(frozen=True)
class AtspiChildren:
    values: tuple[object, ...]
    total_count: int
    incomplete: bool = False


@dataclass(frozen=True)
class AtspiActionDescriptor:
    index: int
    name: str


@dataclass(frozen=True)
class AtspiTextValue:
    supported: bool
    value: str | None = None
    total_characters: int = 0


class LinuxAtspiNativeError(RuntimeError):
    """Safe native fault carrying no accessible object or protected value."""

    def __init__(
        self,
        *,
        code: AxWorkerErrorCode,
        category: str,
        message: str,
        retryable: bool = False,
        native_call_completed: bool = True,
    ) -> None:
        super().__init__(message)
        self.code = code
        self.category = category
        self.safe_message = message
        self.retryable = retryable
        self.native_call_completed = native_call_completed


class LinuxAtspiDeadlineExceeded(LinuxAtspiNativeError):
    def __init__(self, *, native_call_completed: bool = False) -> None:
        super().__init__(
            code=AxWorkerErrorCode.DEADLINE_EXCEEDED,
            category="atspi_deadline_exceeded",
            message="Linux AT-SPI operation exceeded its deadline",
            native_call_completed=native_call_completed,
        )


class LinuxAtspiBackend(Protocol):
    """Native seam. Implementations and native objects stay in the worker."""

    def is_ready(self, deadline_ns: int | None = None) -> bool: ...

    def resolve_root(self, root: NativeRootLocator, deadline_ns: int) -> object: ...

    def enumerate_roots(
        self,
        *,
        pid: int | None,
        include_transient: bool,
        deadline_ns: int,
    ) -> tuple[NativeRootDescriptor, ...]: ...

    def role_name(self, element: object, deadline_ns: int) -> str: ...

    def name(self, element: object, deadline_ns: int) -> str | None: ...

    def description(self, element: object, deadline_ns: int) -> str | None: ...

    def attributes(self, element: object, deadline_ns: int) -> Mapping[str, str]: ...

    def states(self, element: object, deadline_ns: int) -> frozenset[str]: ...

    def interfaces(self, element: object, deadline_ns: int) -> frozenset[str]: ...

    def actions(
        self, element: object, deadline_ns: int
    ) -> tuple[AtspiActionDescriptor, ...]: ...

    def children(self, element: object, limit: int, deadline_ns: int) -> AtspiChildren: ...

    def text(self, element: object, limit: int, deadline_ns: int) -> AtspiTextValue: ...

    def value(self, element: object, deadline_ns: int) -> float | None: ...

    def bounds(
        self, element: object, deadline_ns: int
    ) -> tuple[float, float, float, float] | None: ...

    def identity_hint(self, element: object, deadline_ns: int) -> str | None: ...

    def perform_action(self, element: object, index: int, deadline_ns: int) -> None: ...

    def grab_focus(self, element: object, deadline_ns: int) -> None: ...

    def set_text(self, element: object, value: str, deadline_ns: int) -> None: ...

    def set_value(self, element: object, value: float, deadline_ns: int) -> None: ...


class PyGObjectAtspiBackend:
    """Lazy GObject-introspection binding for the worker-side AT-SPI bus."""

    def __init__(
        self,
        *,
        monotonic_ns: Callable[[], int] = time.monotonic_ns,
        environ: Mapping[str, str] | None = None,
        process_generation: Callable[[int], int | None] = _linux_process_generation,
    ) -> None:
        self._monotonic_ns = monotonic_ns
        self._environ = os.environ if environ is None else environ
        self._process_generation = process_generation
        self._window_identities = NativeWindowIdentityMap(prefix="window-token")
        self._atspi: Any | None = None
        self._import_error = False
        self._initialized = False
        if platform.system() != "Linux":
            self._import_error = True
            return
        try:
            gi = importlib.import_module("gi")
            gi.require_version("Atspi", "2.0")
            self._atspi = importlib.import_module("gi.repository.Atspi")
        except (AttributeError, ImportError, OSError, ValueError):
            self._import_error = True

    def is_ready(self, deadline_ns: int | None = None) -> bool:
        if not self._session_environment_present() or not self._available():
            return False
        effective_deadline = (
            self._monotonic_ns() + _READINESS_TIMEOUT_NS
            if deadline_ns is None
            else deadline_ns
        )
        try:
            desktop = self._call(
                "get_desktop",
                effective_deadline,
                lambda: self._atspi.get_desktop(0),
            )
            if desktop is None:
                return False
            self._call(
                "get_child_count",
                effective_deadline,
                desktop.get_child_count,
            )
            return True
        except LinuxAtspiDeadlineExceeded:
            raise
        except Exception:
            return False

    def resolve_root(self, root: NativeRootLocator, deadline_ns: int) -> object:
        self._require_ready(deadline_ns)
        if root.provider != LINUX_ATSPI_PROVIDER:
            raise LinuxAtspiNativeError(
                code=AxWorkerErrorCode.ROOT_NOT_FOUND,
                category="atspi_provider_mismatch",
                message="root does not belong to the Linux AT-SPI provider",
            )
        desktop = self._call("get_desktop", deadline_ns, lambda: self._atspi.get_desktop(0))
        if desktop is None:
            raise self._root_not_found()
        if isinstance(root.pid, UnsetType):
            if root.native_surface_identity not in {"desktop", "system-wide"}:
                raise self._root_not_found()
            return desktop

        self._require_process_identity(root)
        application = self._find_application(desktop, root.pid, deadline_ns)
        if root.native_surface_identity == f"application:{root.pid}":
            resolved = application
        else:
            windows = self._window_children(application, deadline_ns)
            if root.native_surface_identity.startswith(
                self._window_identity_map().identity_prefix
            ):
                resolved = self._window_identity_map().resolve(
                    root.native_surface_identity,
                    (root.pid, root.process_generation),
                    windows,
                )
                if resolved is None:
                    raise self._root_not_found()
            elif root.native_surface_identity.startswith("accessible-id:"):
                expected = root.native_surface_identity.partition(":")[2]
                matches = [
                    window
                    for window in windows
                    if self.identity_hint(window, deadline_ns) == expected
                ]
                if len(matches) != 1:
                    raise self._root_not_found()
                resolved = matches[0]
            else:
                raise self._root_not_found()

        self._require_process_identity(root)
        return resolved

    def enumerate_roots(
        self,
        *,
        pid: int | None,
        include_transient: bool,
        deadline_ns: int,
    ) -> tuple[NativeRootDescriptor, ...]:
        self._require_ready(deadline_ns)
        desktop = self._call(
            "get_desktop", deadline_ns, lambda: self._atspi.get_desktop(0)
        )
        if desktop is None:
            raise self._root_not_found()
        roots: list[NativeRootDescriptor] = []
        if pid is None:
            roots.append(
                NativeRootDescriptor(
                    provider=LINUX_ATSPI_PROVIDER,
                    provider_identity="atspi:desktop",
                    native_surface_identity="desktop",
                    kind=RootKind.DESKTOP,
                    active=True,
                    focused=False,
                    transient=False,
                    capabilities=list(_ROOT_CAPABILITIES),
                )
            )

        applications = self.children(desktop, _MAX_NATIVE_CHILDREN, deadline_ns)
        by_pid: dict[int, list[object]] = {}
        for application in applications.values:
            application_pid = self._call(
                "get_process_id", deadline_ns, application.get_process_id
            )
            if not isinstance(application_pid, int) or application_pid <= 0:
                continue
            if pid is not None and application_pid != pid:
                continue
            by_pid.setdefault(application_pid, []).append(application)

        for application_pid in sorted(by_pid):
            matches = by_pid[application_pid]
            if len(matches) != 1:
                continue
            application = matches[0]
            process_generation = self._process_generation(application_pid)
            if process_generation is None:
                continue
            app_states = self.states(application, deadline_ns)
            app_identity = (
                f"atspi:application:{application_pid}:{process_generation}"
            )
            app_name = self.name(application, deadline_ns)
            app_values: dict[str, object] = {
                "provider": LINUX_ATSPI_PROVIDER,
                "provider_identity": app_identity,
                "native_surface_identity": f"application:{application_pid}",
                "pid": application_pid,
                "process_generation": process_generation,
                "kind": RootKind.APPLICATION,
                "active": "active" in app_states,
                "focused": "focused" in app_states,
                "transient": False,
                "capabilities": list(_ROOT_CAPABILITIES),
            }
            if app_name:
                app_values["app_name"] = app_name[:1_024]
            roots.append(NativeRootDescriptor(**app_values))
            if len(roots) >= _MAX_NATIVE_CHILDREN:
                break

            windows = self._window_children(application, deadline_ns)
            for index, window in enumerate(windows):
                states = self.states(window, deadline_ns)
                native_role = _normalize_native_name(
                    self.role_name(window, deadline_ns)
                )
                kind = (
                    RootKind.DIALOG
                    if native_role in {"dialog", "alert", "file_chooser"}
                    else RootKind.WINDOW
                )
                transient = kind == RootKind.DIALOG
                if transient and not include_transient:
                    continue
                identity_hint = self.identity_hint(window, deadline_ns)
                surface_identity = (
                    f"accessible-id:{identity_hint[:384]}"
                    if identity_hint
                    else self._window_identity_map().identity(
                        (application_pid, process_generation),
                        window,
                    )
                )
                values: dict[str, object] = {
                    "provider": LINUX_ATSPI_PROVIDER,
                    "provider_identity": (
                        f"atspi:{application_pid}:{process_generation}:"
                        f"{surface_identity}"
                    ),
                    "native_surface_identity": surface_identity,
                    "pid": application_pid,
                    "process_generation": process_generation,
                    "kind": kind,
                    "active": "active" in states or "focused" in states,
                    "focused": "focused" in states,
                    "transient": transient,
                    "parent_provider_identity": app_identity,
                    "capabilities": list(_ROOT_CAPABILITIES),
                }
                title = self.name(window, deadline_ns)
                if title:
                    values["title"] = title[:4_096]
                if app_name:
                    values["app_name"] = app_name[:1_024]
                bounds = self.bounds(window, deadline_ns)
                if bounds is not None:
                    try:
                        values["bounds"] = Rect(
                            x=bounds[0],
                            y=bounds[1],
                            width=bounds[2],
                            height=bounds[3],
                        )
                    except ValueError:
                        pass
                if self._process_generation(application_pid) != process_generation:
                    break
                roots.append(NativeRootDescriptor(**values))
                if len(roots) >= _MAX_NATIVE_CHILDREN:
                    break
            if len(roots) >= _MAX_NATIVE_CHILDREN:
                break
        return tuple(roots)

    def _window_identity_map(self) -> NativeWindowIdentityMap:
        identities = getattr(self, "_window_identities", None)
        if identities is None:
            identities = NativeWindowIdentityMap(prefix="window-token")
            self._window_identities = identities
        return identities

    def role_name(self, element: object, deadline_ns: int) -> str:
        value = self._call("get_role", deadline_ns, element.get_role_name)
        if not isinstance(value, str) or not value.strip():
            raise LinuxAtspiNativeError(
                code=AxWorkerErrorCode.ELEMENT_NOT_FOUND,
                category="atspi_role_missing",
                message="the Linux accessibility element has no valid role",
            )
        return value

    def name(self, element: object, deadline_ns: int) -> str | None:
        value = self._call("get_name", deadline_ns, element.get_name)
        return value if isinstance(value, str) else None

    def description(self, element: object, deadline_ns: int) -> str | None:
        value = self._call("get_description", deadline_ns, element.get_description)
        return value if isinstance(value, str) else None

    def attributes(self, element: object, deadline_ns: int) -> Mapping[str, str]:
        value = self._call("get_attributes", deadline_ns, element.get_attributes)
        if not isinstance(value, Mapping):
            return MappingProxyType({})
        items = list(value.items())
        bounded = {
            str(key)[:128].lower(): str(item)[:1_024]
            for key, item in items[:256]
        }
        # Protection is a security property rather than optional metadata. Keep
        # its marker even when a provider returns an unusually large attribute
        # map and the ordinary diagnostic attributes are bounded.
        protected_keys = {"password", "protected", "is-password", "text-model"}
        for key, item in items:
            normalized = str(key)[:128].lower()
            if normalized in protected_keys:
                bounded[normalized] = str(item)[:1_024]
        return MappingProxyType(bounded)

    def states(self, element: object, deadline_ns: int) -> frozenset[str]:
        state_set = self._call("get_states", deadline_ns, element.get_state_set)
        values = self._call("list_states", deadline_ns, state_set.get_states)
        return frozenset(_enum_name(value, "state") for value in values)

    def interfaces(self, element: object, deadline_ns: int) -> frozenset[str]:
        values = self._call("get_interfaces", deadline_ns, element.get_interfaces)
        return frozenset(str(value).strip().lower() for value in values)

    def actions(
        self, element: object, deadline_ns: int
    ) -> tuple[AtspiActionDescriptor, ...]:
        interfaces = self.interfaces(element, deadline_ns)
        if "action" not in interfaces:
            return ()
        action = self._call("get_action_iface", deadline_ns, element.get_action_iface)
        if action is None:
            return ()
        count = int(self._call("get_action_count", deadline_ns, action.get_n_actions))
        descriptors: list[AtspiActionDescriptor] = []
        for index in range(min(max(count, 0), 64)):
            name = self._call(
                "get_action_name",
                deadline_ns,
                lambda index=index: action.get_action_name(index),
            )
            if isinstance(name, str) and name.strip():
                descriptors.append(AtspiActionDescriptor(index=index, name=name))
        return tuple(descriptors)

    def children(self, element: object, limit: int, deadline_ns: int) -> AtspiChildren:
        count = int(self._call("get_child_count", deadline_ns, element.get_child_count))
        count = max(count, 0)
        requested = min(max(limit, 0), count, _MAX_NATIVE_CHILDREN)
        values: list[object] = []
        for index in range(requested):
            child = self._call(
                "get_child_at_index",
                deadline_ns,
                lambda index=index: element.get_child_at_index(index),
            )
            if child is None:
                return AtspiChildren(tuple(values), count, incomplete=True)
            values.append(child)
        return AtspiChildren(tuple(values), count)

    def text(self, element: object, limit: int, deadline_ns: int) -> AtspiTextValue:
        if "text" not in self.interfaces(element, deadline_ns):
            return AtspiTextValue(supported=False)
        text = self._call("get_text_iface", deadline_ns, element.get_text_iface)
        if text is None:
            return AtspiTextValue(supported=False)
        count = int(self._call("get_character_count", deadline_ns, text.get_character_count))
        count = max(count, 0)
        end = min(count, max(limit, 0), 65_536)
        # The GI Accessible proxy also exposes a deprecated zero-argument
        # get_text() interface accessor. On Ubuntu 24.04 that name wins normal
        # instance-method resolution even after get_text_iface(), so call the
        # Atspi.Text interface method explicitly.
        value = self._call(
            "get_text",
            deadline_ns,
            lambda: self._atspi.Text.get_text(text, 0, end),
        )
        return AtspiTextValue(
            supported=True,
            value=value if isinstance(value, str) else "",
            total_characters=count,
        )

    def value(self, element: object, deadline_ns: int) -> float | None:
        if "value" not in self.interfaces(element, deadline_ns):
            return None
        value_iface = self._call("get_value_iface", deadline_ns, element.get_value_iface)
        if value_iface is None:
            return None
        value = self._call("get_current_value", deadline_ns, value_iface.get_current_value)
        return (
            float(value)
            if isinstance(value, (int, float)) and not isinstance(value, bool)
            else None
        )

    def bounds(
        self, element: object, deadline_ns: int
    ) -> tuple[float, float, float, float] | None:
        if "component" not in self.interfaces(element, deadline_ns):
            return None
        component = self._call("get_component_iface", deadline_ns, element.get_component_iface)
        if component is None:
            return None
        extents = self._call(
            "get_extents",
            deadline_ns,
            lambda: component.get_extents(self._atspi.CoordType.SCREEN),
        )
        try:
            return (
                float(extents.x),
                float(extents.y),
                float(extents.width),
                float(extents.height),
            )
        except (AttributeError, TypeError, ValueError):
            return None

    def identity_hint(self, element: object, deadline_ns: int) -> str | None:
        try:
            value = self._call(
                "get_accessible_id", deadline_ns, element.get_accessible_id
            )
        except LinuxAtspiNativeError as exc:
            if exc.code in {
                AxWorkerErrorCode.DEADLINE_EXCEEDED,
                AxWorkerErrorCode.PROVIDER_UNAVAILABLE,
                AxWorkerErrorCode.ELEMENT_NOT_FOUND,
            }:
                raise
            return None
        return value if isinstance(value, str) and value else None

    def perform_action(self, element: object, index: int, deadline_ns: int) -> None:
        action = self._call("get_action_iface", deadline_ns, element.get_action_iface)
        if action is None:
            raise self._unsupported("atspi_action_absent")
        accepted = self._call(
            "do_action", deadline_ns, lambda: action.do_action(index)
        )
        if not accepted:
            raise self._native_rejected("atspi_action_rejected")

    def grab_focus(self, element: object, deadline_ns: int) -> None:
        component = self._call(
            "get_component_iface", deadline_ns, element.get_component_iface
        )
        if component is None:
            raise self._unsupported("atspi_component_absent")
        if not self._call("grab_focus", deadline_ns, component.grab_focus):
            raise self._native_rejected("atspi_focus_rejected")

    def set_text(self, element: object, value: str, deadline_ns: int) -> None:
        editable = self._call(
            "get_editable_text_iface", deadline_ns, element.get_editable_text_iface
        )
        if editable is None:
            raise self._unsupported("atspi_editable_text_absent")
        if not self._call(
            "set_text_contents",
            deadline_ns,
            lambda: editable.set_text_contents(value),
        ):
            raise self._native_rejected("atspi_set_text_rejected")

    def set_value(self, element: object, value: float, deadline_ns: int) -> None:
        value_iface = self._call(
            "get_value_iface", deadline_ns, element.get_value_iface
        )
        if value_iface is None:
            raise self._unsupported("atspi_value_absent")
        if not self._call(
            "set_current_value",
            deadline_ns,
            lambda: value_iface.set_current_value(value),
        ):
            raise self._native_rejected("atspi_set_value_rejected")

    def _find_application(self, desktop: object, pid: int, deadline_ns: int) -> object:
        children = self.children(desktop, _MAX_NATIVE_CHILDREN, deadline_ns)
        matches = []
        for application in children.values:
            app_pid = self._call(
                "get_process_id", deadline_ns, application.get_process_id
            )
            if app_pid == pid:
                matches.append(application)
        if len(matches) != 1:
            raise self._root_not_found()
        return matches[0]

    def _require_process_identity(self, root: NativeRootLocator) -> None:
        if (
            isinstance(root.pid, UnsetType)
            or isinstance(root.process_generation, UnsetType)
            or self._process_generation(root.pid) != root.process_generation
        ):
            raise self._root_not_found()

    def _window_children(self, application: object, deadline_ns: int) -> list[object]:
        children = self.children(application, _MAX_NATIVE_CHILDREN, deadline_ns)
        windows = []
        for child in children.values:
            role = _normalize_native_name(self.role_name(child, deadline_ns))
            if role in {"window", "frame", "dialog", "alert", "file_chooser"}:
                windows.append(child)
        return windows

    def _call(
        self,
        operation: str,
        deadline_ns: int,
        callback: Callable[[], Any],
    ) -> Any:
        self._prepare_call(deadline_ns)
        try:
            value = callback()
        except Exception as exc:
            raise self._translate_error(exc, operation, deadline_ns) from None
        self._check_deadline(deadline_ns, native_call_completed=True)
        return value

    def _prepare_call(self, deadline_ns: int) -> None:
        self._require_ready(deadline_ns)
        self._check_deadline(deadline_ns)
        self._configure_timeout(deadline_ns)

    def _check_deadline(
        self, deadline_ns: int, *, native_call_completed: bool = False
    ) -> None:
        if self._monotonic_ns() >= deadline_ns:
            raise LinuxAtspiDeadlineExceeded(
                native_call_completed=native_call_completed
            )

    def _available(self) -> bool:
        return self._atspi is not None and not self._import_error

    def _session_environment_present(self) -> bool:
        return bool(
            self._environ.get("DBUS_SESSION_BUS_ADDRESS")
            and (
                self._environ.get("DISPLAY")
                or self._environ.get("WAYLAND_DISPLAY")
            )
        )

    def _initialize(self, deadline_ns: int) -> None:
        if not self._initialized:
            self._configure_timeout(deadline_ns)
            result = self._atspi.init()
            if isinstance(result, int) and result != 0:
                raise RuntimeError("AT-SPI initialization failed")
            self._initialized = True

    def _require_ready(self, deadline_ns: int) -> None:
        if not self._available():
            raise LinuxAtspiNativeError(
                code=AxWorkerErrorCode.PROVIDER_UNAVAILABLE,
                category="atspi_binding_unavailable",
                message="Linux AT-SPI GObject bindings are unavailable",
            )
        if not self._session_environment_present():
            raise LinuxAtspiNativeError(
                code=AxWorkerErrorCode.PROVIDER_UNAVAILABLE,
                category="atspi_session_unavailable",
                message="an interactive Linux accessibility session is unavailable",
            )
        self._check_deadline(deadline_ns)
        try:
            self._initialize(deadline_ns)
        except LinuxAtspiDeadlineExceeded:
            raise
        except Exception:
            raise LinuxAtspiNativeError(
                code=AxWorkerErrorCode.PROVIDER_UNAVAILABLE,
                category="atspi_registry_unavailable",
                message="the Linux AT-SPI registry is unavailable",
            ) from None

    def _configure_timeout(self, deadline_ns: int) -> None:
        self._check_deadline(deadline_ns)
        remaining_ms = max(
            1,
            math.ceil((deadline_ns - self._monotonic_ns()) / 1_000_000),
        )
        self._atspi.set_timeout(min(remaining_ms, 2_147_483_647), 0)

    def _translate_error(
        self, exc: Exception, operation: str, deadline_ns: int
    ) -> LinuxAtspiNativeError:
        if self._monotonic_ns() >= deadline_ns:
            return LinuxAtspiDeadlineExceeded()
        details = f"{type(exc).__name__}:{exc}".lower()
        if any(token in details for token in ("timeout", "timed out", "no reply")):
            return LinuxAtspiNativeError(
                code=AxWorkerErrorCode.NATIVE_ERROR,
                category=f"atspi_timeout:{operation}"[:128],
                message="Linux AT-SPI did not complete the native call",
                native_call_completed=False,
            )
        if any(
            token in details
            for token in ("defunct", "unknown object", "disconnected", "no such object")
        ):
            return LinuxAtspiNativeError(
                code=AxWorkerErrorCode.ELEMENT_NOT_FOUND,
                category=f"atspi_element_invalid:{operation}"[:128],
                message="the Linux accessibility element is no longer valid",
            )
        if any(
            token in details
            for token in ("serviceunknown", "cannot autolaunch", "registry", "session bus")
        ):
            return LinuxAtspiNativeError(
                code=AxWorkerErrorCode.PROVIDER_UNAVAILABLE,
                category=f"atspi_registry_unavailable:{operation}"[:128],
                message="the Linux AT-SPI registry is unavailable",
            )
        return LinuxAtspiNativeError(
            code=AxWorkerErrorCode.NATIVE_ERROR,
            category=f"atspi_native_error:{operation}"[:128],
            message="Linux AT-SPI returned a native error",
        )

    @staticmethod
    def _root_not_found() -> LinuxAtspiNativeError:
        return LinuxAtspiNativeError(
            code=AxWorkerErrorCode.ROOT_NOT_FOUND,
            category="atspi_root_not_found",
            message="the requested Linux accessibility root is unavailable",
        )

    @staticmethod
    def _unsupported(category: str) -> LinuxAtspiNativeError:
        return LinuxAtspiNativeError(
            code=AxWorkerErrorCode.OPERATION_UNSUPPORTED,
            category=category,
            message="the Linux accessibility operation is unsupported",
        )

    @staticmethod
    def _native_rejected(category: str) -> LinuxAtspiNativeError:
        return LinuxAtspiNativeError(
            code=AxWorkerErrorCode.NATIVE_ERROR,
            category=category,
            message="Linux AT-SPI rejected the native operation",
        )


@dataclass(frozen=True)
class _LookElement:
    native: object
    locator: NativeElementLocator
    actions: tuple[SemanticActionName, ...]
    action_indices: Mapping[SemanticActionName, int]
    protected: bool


@dataclass(frozen=True)
class _LookRecord:
    look_id: str
    provider_generation: int
    elements: Mapping[str, _LookElement]


class _NativeLookTable:
    def __init__(self, maximum: int = LINUX_ATSPI_LOOKS_MAX) -> None:
        if maximum < 1:
            raise ValueError("looks_max must be positive")
        self._maximum = maximum
        self._records: OrderedDict[str, _LookRecord] = OrderedDict()

    def insert(self, record: _LookRecord) -> None:
        while len(self._records) >= self._maximum:
            self._records.popitem(last=False)
        self._records[record.look_id] = record

    def get(
        self, owner: NativeLookOwner, *, generation: int, slot_id: int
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
        self, owner: NativeLookOwner, *, generation: int, slot_id: int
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
    role: str
    name: SemanticFieldBoundedText4096
    description: SemanticFieldBoundedText65536
    value: SemanticFieldJsonSafeScalar
    text: SemanticFieldBoundedText65536
    states: list[str]
    actions: list[SemanticActionName]
    action_indices: Mapping[SemanticActionName, int]
    bounds: Rect | UnsetType
    children: list[int]
    protected: bool
    provider_identity: str
    token: str


class LinuxAtspiSemanticWorker:
    """Single-loop worker handler with bounded immutable native looks."""

    slot_id = 0

    def __init__(
        self,
        *,
        generation: int,
        backend: LinuxAtspiBackend,
        monotonic_ns: Callable[[], int] = time.monotonic_ns,
        looks_max: int = LINUX_ATSPI_LOOKS_MAX,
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
                LinuxAtspiNativeError(
                    code=AxWorkerErrorCode.GENERATION_MISMATCH,
                    category="generation_mismatch",
                    message="request belongs to another worker generation",
                ),
            )
        if self._closed and request.command != AxCommand.SHUTDOWN:
            return self._error(
                request,
                LinuxAtspiNativeError(
                    code=AxWorkerErrorCode.PROVIDER_UNAVAILABLE,
                    category="atspi_worker_closed",
                    message="Linux AT-SPI worker is closed",
                ),
            )
        if self._monotonic_ns() >= request.absolute_deadline_monotonic_ns:
            return self._error(request, LinuxAtspiDeadlineExceeded())
        try:
            if request.command == AxCommand.PROBE:
                return self._probe(request)
            if request.command == AxCommand.SHUTDOWN:
                return self._shutdown(request)
            if request.command == AxCommand.RESOLVE_TARGET:
                return self._resolve(request)
            if request.command == AxCommand.RELEASE_LOOK:
                return self._release(request)
            if not self._backend.is_ready(
                request.absolute_deadline_monotonic_ns
            ):
                raise LinuxAtspiNativeError(
                    code=AxWorkerErrorCode.PROVIDER_UNAVAILABLE,
                    category="atspi_session_unavailable",
                    message="an interactive Linux accessibility session is unavailable",
                )
            if request.command == AxCommand.ENUMERATE_ROOTS:
                return self._enumerate_roots(request)
            if request.command == AxCommand.OBSERVE_SEMANTIC:
                return self._observe(request)
            if request.command == AxCommand.DISPATCH_SEMANTIC:
                return self._dispatch(request)
            raise LinuxAtspiNativeError(
                code=AxWorkerErrorCode.OPERATION_UNSUPPORTED,
                category="phase1_command_unsupported",
                message="the command is unsupported by the Phase 1 Linux provider",
            )
        except LinuxAtspiNativeError as exc:
            return self._error(request, exc)
        except (TypeError, ValueError, OverflowError):
            return self._error(
                request,
                LinuxAtspiNativeError(
                    code=AxWorkerErrorCode.NATIVE_ERROR,
                    category="atspi_translation_error",
                    message="Linux AT-SPI returned an invalid bounded value",
                ),
            )
        except Exception:
            return self._error(
                request,
                LinuxAtspiNativeError(
                    code=AxWorkerErrorCode.NATIVE_ERROR,
                    category="atspi_native_exception",
                    message="Linux AT-SPI raised an unexpected native error",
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
        matches = isinstance(requested, UnsetType) or requested == LINUX_ATSPI_PROVIDER
        return self._success(
            request,
            AxProbeResult(
                provider=LINUX_ATSPI_PROVIDER,
                ready=(
                    matches
                    and self._backend.is_ready(
                        request.absolute_deadline_monotonic_ns
                    )
                ),
                capabilities=list(_PROVIDER_CAPABILITIES) if matches else [],
            ),
        )

    def _observe(self, request: AxRequestEnvelope) -> AxResponseEnvelope:
        payload = request.payload
        assert isinstance(payload, AxObserveSemanticPayload)
        root = self._backend.resolve_root(
            payload.root, request.absolute_deadline_monotonic_ns
        )
        tree = self._collect_tree(
            root, payload, request.absolute_deadline_monotonic_ns
        )
        return self._success(request, tree)

    def _enumerate_roots(
        self, request: AxRequestEnvelope
    ) -> AxResponseEnvelope:
        payload = request.payload
        assert isinstance(payload, AxEnumerateRootsPayload)
        if payload.provider != LINUX_ATSPI_PROVIDER:
            raise LinuxAtspiNativeError(
                code=AxWorkerErrorCode.ROOT_NOT_FOUND,
                category="atspi_provider_mismatch",
                message="the requested root provider is not Linux AT-SPI",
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
            draft, was_field_truncated = self._read_node(
                native, parent, path, payload, deadline_ns
            )
            index = len(drafts)
            drafts.append(draft)
            field_truncated = field_truncated or was_field_truncated
            if parent is not None:
                drafts[parent].children.append(index)

            remaining = payload.max_nodes - len(drafts) - len(pending)
            child_limit = max(0, remaining) if depth < payload.max_depth else 0
            children = self._children_or_incomplete(native, child_limit, deadline_ns)
            if children.total_count > 0 and depth >= payload.max_depth:
                frontier.add(index)
                truncation = truncation or TruncationReason.DEPTH_LIMIT
                continue
            for child_offset, child in enumerate(children.values):
                pending.append((child, index, depth + 1, path + (child_offset,)))
            if children.incomplete:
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

        look_id = (
            f"look_lnx_{secrets.token_urlsafe(18)}" if payload.retain_look else None
        )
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
                    action_indices=MappingProxyType(dict(draft.action_indices)),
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
            root_indices=[0] if nodes else [],
            truncated=truncation is not None,
            truncation_reason=truncation or UNSET,
            frontier_indices=sorted(frontier)[:200],
            look_id=look_id or UNSET,
        )

    def _read_node(
        self,
        native: object,
        parent: int | None,
        path: tuple[int, ...],
        payload: AxObserveSemanticPayload,
        deadline_ns: int,
    ) -> tuple[_NodeDraft, bool]:
        native_role = self._backend.role_name(native, deadline_ns)
        role = _semantic_role(native_role)
        attributes = self._optional(
            lambda: self._backend.attributes(native, deadline_ns),
            None,
        )
        states = self._optional(
            lambda: self._backend.states(native, deadline_ns), frozenset()
        )
        if "defunct" in states:
            raise LinuxAtspiNativeError(
                code=AxWorkerErrorCode.ELEMENT_NOT_FOUND,
                category="atspi_element_defunct",
                message="the Linux accessibility element is no longer valid",
            )
        interfaces = self._optional(
            lambda: self._backend.interfaces(native, deadline_ns), frozenset()
        )
        protection_unknown = attributes is None
        protected = protection_unknown or _is_protected(native_role, attributes or {})
        name_value = self._optional(
            lambda: self._backend.name(native, deadline_ns), None
        )
        description_value = self._optional(
            lambda: self._backend.description(native, deadline_ns), None
        )
        native_actions = self._optional(
            lambda: self._backend.actions(native, deadline_ns), ()
        )
        actions, action_indices = _semantic_actions(
            native_actions, interfaces, states, protected
        )
        text_value = (
            AtspiTextValue(supported=True, value=None)
            if protected
            else self._optional(
                lambda: self._backend.text(native, payload.value_limit, deadline_ns),
                AtspiTextValue(supported=False),
            )
        )
        numeric_value = (
            None
            if protected
            else self._optional(lambda: self._backend.value(native, deadline_ns), None)
        )
        native_bounds = (
            self._optional(lambda: self._backend.bounds(native, deadline_ns), None)
            if {"visible", "showing"}.issubset(states)
            else None
        )
        identity_hint = self._optional(
            lambda: self._backend.identity_hint(native, deadline_ns), None
        )

        name, name_cut = _text_4096(name_value, payload.name_limit)
        description, description_cut = _text_65536(
            description_value, payload.description_limit
        )
        value = _scalar_field(numeric_value, protected=protected, supported="value" in interfaces)
        text, text_cut = _atspi_text_field(text_value, payload.value_limit, protected)
        bounds = _rect(native_bounds)
        digest = hashlib.sha256(
            (
                f"{payload.root.provider_generation}:"
                f"{payload.root.native_surface_identity}:{path}:"
                f"{native_role}:{identity_hint or ''}"
            ).encode("utf-8", errors="replace")
        ).hexdigest()
        return (
            _NodeDraft(
                native=native,
                parent_index=parent,
                role=role,
                name=name,
                description=description,
                value=value,
                text=text,
                states=sorted(states),
                actions=actions,
                action_indices=action_indices,
                bounds=bounds,
                children=[],
                protected=protected,
                provider_identity=f"atspi:{digest}",
                token=f"atn_{secrets.token_urlsafe(18)}",
            ),
            name_cut or description_cut or text_cut,
        )

    def _children_or_incomplete(
        self, native: object, limit: int, deadline_ns: int
    ) -> AtspiChildren:
        try:
            return self._backend.children(native, limit, deadline_ns)
        except LinuxAtspiNativeError as exc:
            if exc.code in {
                AxWorkerErrorCode.DEADLINE_EXCEEDED,
                AxWorkerErrorCode.PROVIDER_UNAVAILABLE,
                AxWorkerErrorCode.ELEMENT_NOT_FOUND,
            }:
                raise
            return AtspiChildren((), 1, incomplete=True)

    def _optional(self, callback: Callable[[], Any], fallback: Any) -> Any:
        try:
            return callback()
        except LinuxAtspiNativeError as exc:
            if exc.code in {
                AxWorkerErrorCode.DEADLINE_EXCEEDED,
                AxWorkerErrorCode.PROVIDER_UNAVAILABLE,
                AxWorkerErrorCode.ELEMENT_NOT_FOUND,
            }:
                raise
            return fallback

    def _resolve(self, request: AxRequestEnvelope) -> AxResponseEnvelope:
        payload = request.payload
        assert isinstance(payload, AxResolveTargetPayload)
        element = self._look_element(payload.owner, payload.element)
        if payload.required_action not in element.actions:
            raise LinuxAtspiNativeError(
                code=AxWorkerErrorCode.OPERATION_UNSUPPORTED,
                category="atspi_action_not_advertised",
                message="the target did not advertise the requested AT-SPI operation",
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
            raise LinuxAtspiNativeError(
                code=AxWorkerErrorCode.OPERATION_UNSUPPORTED,
                category="atspi_action_not_advertised",
                message="the target did not advertise the requested AT-SPI operation",
            )
        if element.protected and operation in {
            SemanticActionName.SET_TEXT,
            SemanticActionName.SET_VALUE,
        }:
            raise LinuxAtspiNativeError(
                code=AxWorkerErrorCode.PROTECTED_VALUE,
                category="protected_value",
                message="protected Linux accessibility values cannot be changed",
            )
        if operation == SemanticActionName.SET_VALUE:
            assert isinstance(payload.action, SetValueAction)
            _numeric_set_value(payload.action.value)

        try:
            self._execute_native(
                element, payload, operation, request.absolute_deadline_monotonic_ns
            )
        except LinuxAtspiNativeError as exc:
            return self._error(
                request,
                exc,
                native_call_started=True,
                native_call_completed=exc.native_call_completed,
            )
        except Exception:
            return self._error(
                request,
                LinuxAtspiNativeError(
                    code=AxWorkerErrorCode.NATIVE_ERROR,
                    category="atspi_native_exception",
                    message="Linux AT-SPI raised an unexpected native error",
                ),
                native_call_started=True,
                native_call_completed=False,
            )
        try:
            readback = self._readback(
                element, operation, request.absolute_deadline_monotonic_ns
            )
        except Exception:
            # Mutation acceptance is already known. Optional readback cannot
            # replace that fact with a transport or translation failure.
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
        if operation == SemanticActionName.FOCUS:
            self._backend.grab_focus(element.native, deadline_ns)
            return
        if operation == SemanticActionName.SET_TEXT:
            assert isinstance(payload.action, SetTextAction)
            self._backend.set_text(element.native, payload.action.text, deadline_ns)
            return
        if operation == SemanticActionName.SET_VALUE:
            assert isinstance(payload.action, SetValueAction)
            self._backend.set_value(
                element.native, _numeric_set_value(payload.action.value), deadline_ns
            )
            return
        index = element.action_indices.get(operation)
        if index is None:
            raise LinuxAtspiNativeError(
                code=AxWorkerErrorCode.OPERATION_UNSUPPORTED,
                category="atspi_action_unmapped",
                message="the semantic operation has no exact AT-SPI action",
            )
        repetitions = (
            payload.action.amount
            if isinstance(
                payload.action,
                (IncrementAction, DecrementAction, ScrollAction),
            )
            else 1
        )
        for _ in range(repetitions):
            self._backend.perform_action(element.native, index, deadline_ns)

    def _readback(
        self,
        element: _LookElement,
        operation: SemanticActionName,
        deadline_ns: int,
    ) -> dict[str, object]:
        if element.protected:
            return {"redacted": True}
        if operation == SemanticActionName.SET_TEXT:
            value = self._backend.text(element.native, 65_536, deadline_ns)
            return (
                {"value": value.value}
                if value.supported and value.value is not None
                else {"accepted": True}
            )
        if operation in {
            SemanticActionName.SET_VALUE,
            SemanticActionName.INCREMENT,
            SemanticActionName.DECREMENT,
        }:
            value = self._backend.value(element.native, deadline_ns)
            return {"value": value} if _safe_number(value) else {"accepted": True}
        if operation in {
            SemanticActionName.FOCUS,
            SemanticActionName.SELECT,
            SemanticActionName.EXPAND,
            SemanticActionName.COLLAPSE,
        }:
            states = self._backend.states(element.native, deadline_ns)
            expected = {
                SemanticActionName.FOCUS: "focused",
                SemanticActionName.SELECT: "selected",
                SemanticActionName.EXPAND: "expanded",
                SemanticActionName.COLLAPSE: "collapsed",
            }[operation]
            return {expected: expected in states}
        return {"accepted": True}

    def _release(self, request: AxRequestEnvelope) -> AxResponseEnvelope:
        payload = request.payload
        assert isinstance(payload, AxReleaseLookPayload)
        released = self._looks.release(
            payload.owner, generation=self.generation, slot_id=self.slot_id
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
        self, owner: NativeLookOwner, locator: NativeElementLocator
    ) -> _LookElement:
        record = self._looks.get(
            owner, generation=self.generation, slot_id=self.slot_id
        )
        if record is None:
            raise LinuxAtspiNativeError(
                code=AxWorkerErrorCode.LOOK_NOT_FOUND,
                category="look_not_found",
                message="the Linux AT-SPI look is absent or stale",
            )
        if locator.look_id != owner.look_id:
            raise LinuxAtspiNativeError(
                code=AxWorkerErrorCode.ELEMENT_NOT_FOUND,
                category="element_look_mismatch",
                message="the element does not belong to the supplied look",
            )
        element = record.elements.get(locator.native_element_token)
        if element is None or element.locator != locator:
            raise LinuxAtspiNativeError(
                code=AxWorkerErrorCode.ELEMENT_NOT_FOUND,
                category="element_not_found",
                message="the exact Linux accessibility element is unavailable",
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
        error: LinuxAtspiNativeError,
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


def linux_atspi_semantic_handler_factory(
    generation: int,
) -> LinuxAtspiSemanticWorker:
    """Picklable production factory used inside the private worker process."""

    return LinuxAtspiSemanticWorker(
        generation=generation,
        backend=PyGObjectAtspiBackend(),
    )


_DIRECT_ACTIONS = {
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


def _dispatch_operation(
    payload: AxDispatchSemanticPayload,
    advertised: Sequence[SemanticActionName],
) -> SemanticActionName:
    for action_type, operation in _DIRECT_ACTIONS.items():
        if isinstance(payload.action, action_type):
            return operation
    if isinstance(payload.action, ScrollAction):
        return {
            "up": SemanticActionName.SCROLL_UP,
            "down": SemanticActionName.SCROLL_DOWN,
            "left": SemanticActionName.SCROLL_LEFT,
            "right": SemanticActionName.SCROLL_RIGHT,
        }[payload.action.direction.value]
    if isinstance(payload.action, ClickAction):
        if payload.action.count != 1 or payload.action.button == MouseButton.MIDDLE:
            raise LinuxAtspiNativeError(
                code=AxWorkerErrorCode.OPERATION_UNSUPPORTED,
                category="semantic_click_unsupported",
                message="Linux AT-SPI supports only single left or right semantic clicks",
            )
        if payload.action.button == MouseButton.RIGHT:
            return SemanticActionName.SHOW_MENU
        if SemanticActionName.PRESS in advertised:
            return SemanticActionName.PRESS
        return SemanticActionName.INVOKE
    raise LinuxAtspiNativeError(
        code=AxWorkerErrorCode.OPERATION_UNSUPPORTED,
        category="semantic_action_unmapped",
        message="the semantic action has no safe Linux AT-SPI mapping",
    )


_NATIVE_ACTION_MAPPING = {
    "click": SemanticActionName.PRESS,
    "press": SemanticActionName.PRESS,
    "toggle": SemanticActionName.PRESS,
    "check": SemanticActionName.PRESS,
    "activate": SemanticActionName.INVOKE,
    "invoke": SemanticActionName.INVOKE,
    "select": SemanticActionName.SELECT,
    "expand": SemanticActionName.EXPAND,
    "collapse": SemanticActionName.COLLAPSE,
    "increment": SemanticActionName.INCREMENT,
    "increase": SemanticActionName.INCREMENT,
    "decrement": SemanticActionName.DECREMENT,
    "decrease": SemanticActionName.DECREMENT,
    "show_menu": SemanticActionName.SHOW_MENU,
    "show_context_menu": SemanticActionName.SHOW_MENU,
    "popup_menu": SemanticActionName.SHOW_MENU,
    "scroll_up": SemanticActionName.SCROLL_UP,
    "scroll_down": SemanticActionName.SCROLL_DOWN,
    "scroll_left": SemanticActionName.SCROLL_LEFT,
    "scroll_right": SemanticActionName.SCROLL_RIGHT,
}


def _semantic_actions(
    descriptors: Sequence[AtspiActionDescriptor],
    interfaces: frozenset[str],
    states: frozenset[str],
    protected: bool,
) -> tuple[list[SemanticActionName], Mapping[SemanticActionName, int]]:
    actions: set[SemanticActionName] = set()
    indices: dict[SemanticActionName, int] = {}
    for descriptor in descriptors:
        semantic = _NATIVE_ACTION_MAPPING.get(_normalize_native_name(descriptor.name))
        if semantic is not None:
            actions.add(semantic)
            indices.setdefault(semantic, descriptor.index)
    if "component" in interfaces and "focusable" in states:
        actions.add(SemanticActionName.FOCUS)
    if "editabletext" in interfaces and "editable" in states and not protected:
        actions.add(SemanticActionName.SET_TEXT)
    if "value" in interfaces and "read_only" not in states and not protected:
        actions.add(SemanticActionName.SET_VALUE)
    ordered = sorted(actions, key=lambda item: item.value)
    return ordered, MappingProxyType(indices)


_ROLE_MAPPING = {
    "application": "application",
    "frame": "window",
    "window": "window",
    "dialog": "dialog",
    "alert": "alert",
    "file_chooser": "dialog",
    "push_button": "button",
    "toggle_button": "button",
    "check_box": "checkbox",
    "radio_button": "radio_button",
    "combo_box": "combobox",
    "entry": "text_field",
    "password_text": "password_field",
    "text": "text",
    "paragraph": "paragraph",
    "label": "label",
    "link": "link",
    "menu": "menu",
    "menu_bar": "menu_bar",
    "menu_item": "menu_item",
    "check_menu_item": "menu_item",
    "radio_menu_item": "menu_item",
    "list": "list",
    "list_item": "list_item",
    "table": "table",
    "table_cell": "cell",
    "column_header": "column_header",
    "row_header": "row_header",
    "page_tab": "tab",
    "page_tab_list": "tab_list",
    "tree": "tree",
    "tree_item": "tree_item",
    "slider": "slider",
    "spin_button": "spin_button",
    "scroll_bar": "scrollbar",
    "tool_bar": "toolbar",
    "status_bar": "status_bar",
    "separator": "separator",
    "image": "image",
}

_ROOT_CAPABILITIES = (
    RootCapability.SEMANTIC_OBSERVE,
    RootCapability.SEMANTIC_ACTION,
)


def _semantic_role(native_role: str) -> str:
    normalized = _normalize_native_name(native_role)
    return _ROLE_MAPPING.get(normalized, normalized or "unknown")[:128]


def _is_protected(native_role: str, attributes: Mapping[str, str]) -> bool:
    if _normalize_native_name(native_role) == "password_text":
        return True
    for key in ("password", "protected", "is-password", "text-model"):
        value = attributes.get(key)
        if value is not None and value.strip().lower() in {
            "1",
            "true",
            "yes",
            "password",
            "protected",
        }:
            return True
    return False


def _normalize_native_name(value: str) -> str:
    normalized = re.sub(r"[^a-z0-9]+", "_", value.strip().lower())
    return re.sub(r"_+", "_", normalized).strip("_")


def _enum_name(value: object, prefix: str) -> str:
    candidate = getattr(value, "value_nick", None) or getattr(value, "value_name", None)
    text = str(candidate if candidate is not None else value)
    normalized = _normalize_native_name(text)
    for marker in (f"atspi_{prefix}_", f"{prefix}_"):
        if normalized.startswith(marker):
            normalized = normalized[len(marker) :]
    return normalized


def _text_4096(
    value: str | None, limit: int
) -> tuple[SemanticFieldBoundedText4096, bool]:
    data, truncated = _bounded_text_data(value, min(limit, 4_096))
    return SemanticFieldBoundedText4096(**data), truncated


def _text_65536(
    value: str | None, limit: int
) -> tuple[SemanticFieldBoundedText65536, bool]:
    data, truncated = _bounded_text_data(value, min(limit, 65_536))
    return SemanticFieldBoundedText65536(**data), truncated


def _bounded_text_data(
    value: str | None, limit: int
) -> tuple[dict[str, object], bool]:
    if value is None:
        return {"status": ProtectedFieldState.NOT_COLLECTED}, False
    truncated = len(value) > limit
    data: dict[str, object] = {
        "status": ProtectedFieldState.PRESENT,
        "value": value[:limit],
    }
    if truncated:
        data.update(truncated=True, original_length=len(value))
    return data, truncated


def _atspi_text_field(
    value: AtspiTextValue,
    limit: int,
    protected: bool,
) -> tuple[SemanticFieldBoundedText65536, bool]:
    if protected:
        return SemanticFieldBoundedText65536(
            status=ProtectedFieldState.REDACTED
        ), False
    if not value.supported:
        return SemanticFieldBoundedText65536(
            status=ProtectedFieldState.NOT_SUPPORTED
        ), False
    if value.value is None:
        return SemanticFieldBoundedText65536(
            status=ProtectedFieldState.NOT_COLLECTED
        ), False
    bounded = min(limit, 65_536)
    truncated = value.total_characters > bounded or len(value.value) > bounded
    data: dict[str, object] = {
        "status": ProtectedFieldState.PRESENT,
        "value": value.value[:bounded],
    }
    if truncated:
        data.update(truncated=True, original_length=value.total_characters)
    return SemanticFieldBoundedText65536(**data), truncated


def _scalar_field(
    value: float | None,
    *,
    protected: bool,
    supported: bool,
) -> SemanticFieldJsonSafeScalar:
    if protected:
        return SemanticFieldJsonSafeScalar(status=ProtectedFieldState.REDACTED)
    if not supported:
        return SemanticFieldJsonSafeScalar(
            status=ProtectedFieldState.NOT_SUPPORTED
        )
    if not _safe_number(value):
        return SemanticFieldJsonSafeScalar(
            status=ProtectedFieldState.NOT_COLLECTED
        )
    return SemanticFieldJsonSafeScalar(
        status=ProtectedFieldState.PRESENT,
        value=value,
    )


def _safe_number(value: object) -> bool:
    if isinstance(value, bool) or not isinstance(value, (int, float)):
        return False
    if not math.isfinite(float(value)):
        return False
    return not isinstance(value, int) or abs(value) <= MAX_SAFE_JSON_INTEGER


def _numeric_set_value(value: object) -> float:
    if not _safe_number(value):
        raise LinuxAtspiNativeError(
            code=AxWorkerErrorCode.OPERATION_UNSUPPORTED,
            category="atspi_numeric_value_required",
            message="Linux AT-SPI Value requires a finite numeric value",
        )
    return float(value)


def _rect(
    value: tuple[float, float, float, float] | None,
) -> Rect | UnsetType:
    if value is None:
        return UNSET
    x, y, width, height = value
    try:
        return Rect(x=x, y=y, width=width, height=height)
    except ValueError:
        return UNSET


__all__ = [
    "LINUX_ATSPI_PROVIDER",
    "AtspiActionDescriptor",
    "AtspiChildren",
    "AtspiTextValue",
    "LinuxAtspiBackend",
    "LinuxAtspiDeadlineExceeded",
    "LinuxAtspiNativeError",
    "LinuxAtspiSemanticWorker",
    "PyGObjectAtspiBackend",
    "linux_atspi_semantic_handler_factory",
]
