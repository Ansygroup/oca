"""P1-06 Windows visual-adapter implementation."""

from __future__ import annotations

from datetime import datetime, timezone
from typing import Protocol

from computer_controller.contracts.adapters import (
    AdapterCapabilities,
    AdapterCaptureRequest,
    AdapterCaptureResult,
    AdapterCursorRequest,
    AdapterCursorResult,
    AdapterDispatchResult,
    AdapterEnumerateRootsRequest,
    AdapterEnumerateRootsResult,
    AdapterFocusPreflightFacts,
    AdapterFocusPreflightTarget,
    AdapterGeometryRequest,
    AdapterGeometryResult,
    AdapterKeyboardRequest,
    AdapterKeyboardResult,
    AdapterMethod,
    AdapterPointPreflightFacts,
    AdapterPointerPreflightFacts,
    AdapterPointerPreflightTarget,
    AdapterPointerRequest,
    AdapterReadEvidenceRequest,
    AdapterReleaseInputRequest,
    AdapterReleaseInputResult,
    AdapterSemanticDispatchRequest,
    AdapterSemanticObserveRequest,
    AdapterSemanticResolveRequest,
    AdapterVisualPreflightRequest,
    AdapterVisualPreflightResult,
    AdapterWindowRequest,
    KeyboardOperation,
    NativeEventRecord,
    PointerOperation,
    VisualPreflightCheck,
)
from computer_controller.contracts.base import UnsetType
from computer_controller.contracts.execution import PreconditionStatus
from computer_controller.contracts.outcomes import CleanupResult, CleanupStatus
from computer_controller.contracts.roots import NativeRootDescriptor, RootCapability
from computer_controller.contracts.scalars import (
    AffineTransform,
    IntPoint,
    IntRect,
    Rect,
    RootKind,
    RoundingRule,
)
from computer_controller.contracts.states import (
    CursorMetadata,
    DisplayGeometry,
    ScreenGeometryData,
    VisualGeometry,
)
from computer_controller.core.physical_input import (
    HeldInputInventory,
    PhysicalInputSession,
)
from computer_controller.platforms.windows.native import (
    NativeRect,
    NativeRoot,
    NativeScreenGeometry,
    WINDOWS_PROVIDER,
    WindowsVisualNative,
    WindowsVisualUnavailable,
)
from computer_controller.services import input_controller


WINDOWS_INPUT_BACKEND = "sendinput"
WINDOWS_ROUNDING = RoundingRule.NEAREST_HALF_AWAY_FROM_ZERO


class WindowsVisualAdapterError(RuntimeError):
    """Base Windows visual-adapter error."""


class WindowsVisualUnsupported(WindowsVisualAdapterError):
    """A method is not safely available from this adapter."""

    def __init__(self, capability: str) -> None:
        super().__init__("the Windows visual capability is unavailable")
        self.capability = capability[:128]


class PhysicalSessionResolver(Protocol):
    def physical_session(
        self,
        token_id: str,
        lease_id: str,
    ) -> PhysicalInputSession: ...


class WindowsInputExecutor(Protocol):
    def available(self) -> bool: ...

    def dispatch_pointer(
        self,
        session: PhysicalInputSession,
        request: AdapterPointerRequest,
        trace: input_controller.InputExecutionTrace,
    ) -> None: ...

    def dispatch_keyboard(
        self,
        session: PhysicalInputSession,
        request: AdapterKeyboardRequest,
        trace: input_controller.InputExecutionTrace,
    ) -> None: ...

    def release(
        self,
        session: PhysicalInputSession,
        absolute_deadline_monotonic_ns: int,
    ) -> CleanupResult: ...


class WindowsVisualAdapter:
    """Translate frozen P1-06 contracts to Win32 observation and SendInput."""

    def __init__(
        self,
        *,
        native: WindowsVisualNative,
        scheduler: PhysicalSessionResolver | None,
        input_executor: WindowsInputExecutor | None = None,
    ) -> None:
        self._native = native
        self._scheduler = scheduler
        self._input = input_executor or input_controller.WindowsSendInputExecutor()

    def close(self) -> None:
        self._native.close()

    def capabilities(self) -> AdapterCapabilities:
        native = self._native.capabilities()
        input_available = self._input.available()
        methods: list[AdapterMethod] = []
        if native.capture_ready:
            methods.extend(
                [
                    AdapterMethod.CAPTURE_VISUAL,
                    AdapterMethod.GET_SYSTEM_CURSOR_POSITION,
                ]
            )
        if native.geometry_ready:
            methods.append(AdapterMethod.GET_SCREEN_GEOMETRY)
        if native.roots_ready:
            methods.append(AdapterMethod.ENUMERATE_ROOTS)
        if native.preflight_ready:
            methods.append(AdapterMethod.PREFLIGHT_VISUAL)
        cleanup_ready = bool(
            self._scheduler is not None
            and input_available
        )
        input_ready = bool(cleanup_ready and native.preflight_ready)
        if input_ready:
            methods.extend(
                [
                    AdapterMethod.DISPATCH_VISUAL_POINTER,
                    AdapterMethod.DISPATCH_VISUAL_KEYBOARD,
                ]
            )
        if cleanup_ready:
            methods.append(AdapterMethod.RELEASE_HELD_INPUT)
        details = dict(native.platform_details)
        details.update(
            {
                "input_api": "SendInput",
                "sendinput_batching": True,
                "pointer_coordinates": "virtual_desktop_absolute_0_65535",
                "scroll_unit": "wheel_detent",
                "wheel_delta_per_unit": 120,
                "semantic_fallback": False,
            }
        )
        if self._scheduler is None:
            details.setdefault("unavailable_reason", "scheduler_unavailable")
        elif not input_available:
            details.setdefault("unavailable_reason", "sendinput_unavailable")
        values: dict[str, object] = {
            "methods": methods,
            "rounding_rule": WINDOWS_ROUNDING,
            "platform_details": details,
            "visual_preflight_checks": (
                list(VisualPreflightCheck)
                if AdapterMethod.PREFLIGHT_VISUAL in methods
                else []
            ),
        }
        if native.capture_ready:
            values["capture_backend"] = self._native.capture_backend
        if input_ready:
            values["pointer_backend"] = WINDOWS_INPUT_BACKEND
            values["keyboard_backend"] = WINDOWS_INPUT_BACKEND
        return AdapterCapabilities(**values)

    def capture(self, request: AdapterCaptureRequest) -> AdapterCaptureResult:
        self._require_context(request.context)
        self._require_method(AdapterMethod.CAPTURE_VISUAL)
        display_id = (
            None if isinstance(request.display_id, UnsetType) else request.display_id
        )
        surface_handle = None
        expected_provider_generation = None
        expected_provider_identity = None
        expected_pid = None
        expected_process_generation = None
        if not isinstance(request.root, UnsetType):
            root = request.root
            self._require_root_provider_generation(root)
            expected_provider_generation = root.provider_generation
            if root.descriptor.kind == RootKind.DISPLAY:
                display_id = self._native.display_id(root.native_surface_identity)
                if display_id is None:
                    raise WindowsVisualUnsupported("capture_visual:display_identity")
            elif root.descriptor.kind != RootKind.DESKTOP:
                self._require_window_root_identity(root)
                surface_handle = self._native.window_surface_handle(
                    root.native_surface_identity
                )
                if surface_handle is None:
                    raise WindowsVisualUnsupported("capture_visual:root_identity")
                expected_provider_identity = root.provider_identity
                expected_pid = root.descriptor.pid
                expected_process_generation = root.process_generation
        native = self._native.capture(
            absolute_deadline_monotonic_ns=(
                request.context.absolute_deadline_monotonic_ns
            ),
            media_type=request.media_type,
            display_id=display_id,
            surface_handle=surface_handle,
            expected_provider_generation=expected_provider_generation,
            expected_provider_identity=expected_provider_identity,
            expected_pid=expected_pid,
            expected_process_generation=expected_process_generation,
        )
        bounds = native.bounds
        return AdapterCaptureResult(
            **({"root_bounds": _rect(native.root_bounds)} if native.root_bounds is not None else {}),
            **({"focused_window": _focus_identity(native.focused_window)} if native.focused_window is not None else {}),
            backend=self._native.capture_backend,
            image_bytes=native.image_bytes,
            media_type=native.media_type,
            geometry=VisualGeometry(
                image_width_px=bounds.width,
                image_height_px=bounds.height,
                capture_origin_desktop_px=IntPoint(x=bounds.x, y=bounds.y),
                capture_bounds_desktop_px=_int_rect(bounds),
                display_scale=native.scale,
                capture_to_desktop_transform=AffineTransform(
                    a=1,
                    b=0,
                    c=0,
                    d=1,
                    tx=bounds.x,
                    ty=bounds.y,
                ),
                **(
                    {"display_id": native.display_id}
                    if native.display_id is not None
                    else {}
                ),
                rounding_rule=WINDOWS_ROUNDING,
            ),
            cursor=CursorMetadata(
                system_cursor_included=True,
                cursor_position_desktop_px=IntPoint(
                    x=native.cursor_position[0],
                    y=native.cursor_position[1],
                ),
                composition_confirmed=native.cursor_composition_confirmed,
            ),
            captured_at=native.captured_at,
        )

    def get_screen_geometry(
        self,
        request: AdapterGeometryRequest,
    ) -> AdapterGeometryResult:
        self._require_context(request.context)
        self._require_method(AdapterMethod.GET_SCREEN_GEOMETRY)
        geometry = self._native.screen_geometry(
            request.context.absolute_deadline_monotonic_ns
        )
        return AdapterGeometryResult(screen=_screen_geometry(geometry))

    def get_system_cursor_position(
        self,
        request: AdapterCursorRequest,
    ) -> AdapterCursorResult:
        self._require_context(request.context)
        self._require_method(AdapterMethod.GET_SYSTEM_CURSOR_POSITION)
        x, y = self._native.cursor_position(
            request.context.absolute_deadline_monotonic_ns
        )
        return AdapterCursorResult(
            position_desktop_px=IntPoint(x=x, y=y),
            observed_at=_timestamp(),
        )

    def enumerate_roots(
        self,
        request: AdapterEnumerateRootsRequest,
    ) -> AdapterEnumerateRootsResult:
        self._require_context(request.context)
        self._require_method(AdapterMethod.ENUMERATE_ROOTS)
        pid = None if isinstance(request.pid, UnsetType) else request.pid
        generation, roots = self._native.enumerate_roots_with_generation(
            absolute_deadline_monotonic_ns=(
                request.context.absolute_deadline_monotonic_ns
            ),
            include_transient=request.include_transient,
            pid=pid,
        )
        return AdapterEnumerateRootsResult(
            provider_generation=generation,
            roots=[self._root_descriptor(root) for root in roots],
        )

    def preflight_visual(
        self,
        request: AdapterVisualPreflightRequest,
    ) -> AdapterVisualPreflightResult:
        self._require_context(request.context)
        self._require_method(AdapterMethod.PREFLIGHT_VISUAL)
        self._require_root_provider_generation(request.target.root)
        if isinstance(request.target, AdapterPointerPreflightTarget):
            return self._pointer_preflight(request, request.target)
        if isinstance(request.target, AdapterFocusPreflightTarget):
            return self._focus_preflight(request, request.target)
        raise WindowsVisualUnsupported("preflight_visual:target")

    def dispatch_pointer(
        self,
        request: AdapterPointerRequest,
    ) -> AdapterDispatchResult:
        self._require_context(request.context)
        self._require_method(AdapterMethod.DISPATCH_VISUAL_POINTER)
        trace = input_controller.InputExecutionTrace()
        if not _preconditions_pass(request.preconditions):
            return self._pointer_result(
                request,
                trace,
                error_category="precondition_failed",
            )
        session = None
        try:
            session = self._physical_session(request.context)
            self._input.dispatch_pointer(
                session,
                request,
                trace,
            )
            return self._pointer_result(request, trace)
        except Exception as exc:
            return self._pointer_result(
                request,
                trace,
                error_category=trace.native_error_category or _exception_category(exc),
                cleanup_status=_failed_dispatch_cleanup_status(session),
            )

    def dispatch_keyboard(
        self,
        request: AdapterKeyboardRequest,
    ) -> AdapterKeyboardResult:
        self._require_context(request.context)
        self._require_method(AdapterMethod.DISPATCH_VISUAL_KEYBOARD)
        trace = input_controller.InputExecutionTrace()
        focus_present, focus_passed = _focus_precheck(request)
        if (
            not _non_focus_preconditions_pass(request.preconditions)
            or not focus_present
        ):
            return self._keyboard_result(
                request,
                trace,
                focus_passed=focus_passed,
                error_category="precondition_failed",
            )
        if not focus_passed:
            return self._keyboard_result(
                request,
                trace,
                focus_passed=False,
                error_category="visual_focus_precondition_failed",
            )
        session = None
        try:
            session = self._physical_session(request.context)
            self._input.dispatch_keyboard(
                session,
                request,
                trace,
            )
            return self._keyboard_result(
                request,
                trace,
                focus_passed=True,
            )
        except Exception as exc:
            return self._keyboard_result(
                request,
                trace,
                focus_passed=True,
                error_category=trace.native_error_category or _exception_category(exc),
                cleanup_status=_failed_dispatch_cleanup_status(session),
            )

    def release_held_input(
        self,
        request: AdapterReleaseInputRequest,
    ) -> AdapterReleaseInputResult:
        self._require_context(request.context)
        self._require_method(AdapterMethod.RELEASE_HELD_INPUT)
        try:
            session = self._physical_session(request.context)
        except Exception as exc:
            return AdapterReleaseInputResult(
                cleanup=CleanupResult(
                    status=CleanupStatus.UNKNOWN,
                    released_buttons=[],
                    released_keys=[],
                    attempted=False,
                    error_category=_exception_category(exc),
                )
            )
        inventory_error = None
        try:
            if not _held_inventory_matches(request, session.held_input_inventory()):
                inventory_error = "held_input_inventory_mismatch"
        except Exception:
            inventory_error = "held_input_inventory_unavailable"
        try:
            cleanup = self._input.release(
                session,
                request.context.absolute_deadline_monotonic_ns,
            )
        except Exception as exc:
            cleanup = CleanupResult(
                status=CleanupStatus.UNKNOWN,
                released_buttons=[],
                released_keys=[],
                attempted=True,
                error_category=_exception_category(exc),
            )
        if inventory_error is not None:
            cleanup = cleanup.model_copy(update={"error_category": inventory_error})
        return AdapterReleaseInputResult(cleanup=cleanup)

    def observe_semantic(self, request: AdapterSemanticObserveRequest):
        del request
        raise WindowsVisualUnsupported("observe_semantic")

    def resolve_semantic_target(self, request: AdapterSemanticResolveRequest):
        del request
        raise WindowsVisualUnsupported("resolve_semantic_target")

    def dispatch_semantic(self, request: AdapterSemanticDispatchRequest):
        del request
        raise WindowsVisualUnsupported("dispatch_semantic")

    def read_dispatch_evidence(self, request: AdapterReadEvidenceRequest):
        del request
        raise WindowsVisualUnsupported("read_dispatch_evidence")

    def manage_window(self, request: AdapterWindowRequest):
        del request
        raise WindowsVisualUnsupported("manage_window")

    def _pointer_preflight(
        self,
        request: AdapterVisualPreflightRequest,
        target: AdapterPointerPreflightTarget,
    ) -> AdapterVisualPreflightResult:
        root = target.root
        if root.descriptor.kind in {RootKind.DESKTOP, RootKind.DISPLAY}:
            bounds = self._scope_bounds(
                root,
                request.context.absolute_deadline_monotonic_ns,
            )
            exists = bounds is not None
            return AdapterVisualPreflightResult(
                facts=AdapterPointerPreflightFacts(
                    kind="pointer",
                    root_exists=exists,
                    root_visible=exists,
                    root_minimized=False,
                    **({"current_bounds": _rect(bounds)} if bounds else {}),
                    points=[
                        AdapterPointPreflightFacts(
                            desktop_point=point,
                            inside_root=bool(
                                bounds and bounds.contains(point.x, point.y)
                            ),
                            **(
                                {"hit_root_id": root.descriptor.root_id}
                                if bounds and bounds.contains(point.x, point.y)
                                else {}
                            ),
                            occluded=False,
                        )
                        for point in target.desktop_points
                    ],
                    observed_at=_timestamp(),
                )
            )
        self._require_window_root_identity(root)
        handle = self._native.window_surface_handle(root.native_surface_identity)
        if handle is None:
            raise WindowsVisualUnsupported("preflight_visual:root_identity")
        native = self._native.preflight_window(
            absolute_deadline_monotonic_ns=(
                request.context.absolute_deadline_monotonic_ns
            ),
            surface_handle=handle,
            points=tuple((point.x, point.y) for point in target.desktop_points),
            expected_provider_generation=root.provider_generation,
        )
        current = native.root
        if current is not None and not _same_native_root(root, current):
            current = None
        return AdapterVisualPreflightResult(
            facts=AdapterPointerPreflightFacts(
                kind="pointer",
                root_exists=current is not None,
                root_visible=bool(current and current.visible),
                root_minimized=bool(current and current.minimized),
                **(
                    {"current_bounds": _rect(current.bounds)}
                    if current is not None
                    else {}
                ),
                points=[
                    AdapterPointPreflightFacts(
                        desktop_point=point,
                        inside_root=bool(
                            current and current.bounds.contains(point.x, point.y)
                        ),
                        **(
                            {"hit_root_id": root.descriptor.root_id}
                            if current is not None
                            and fact.hit_surface_handle == handle
                            else {}
                        ),
                        occluded=fact.occluded,
                        **(
                            {"occluder_class": fact.occluder_class}
                            if fact.occluded and fact.occluder_class
                            else {}
                        ),
                    )
                    for point, fact in zip(
                        target.desktop_points,
                        native.points,
                        strict=True,
                    )
                ],
                observed_at=_timestamp(),
            )
        )

    def _focus_preflight(
        self,
        request: AdapterVisualPreflightRequest,
        target: AdapterFocusPreflightTarget,
    ) -> AdapterVisualPreflightResult:
        root = target.root
        if root.descriptor.kind in {RootKind.DESKTOP, RootKind.DISPLAY}:
            captured = target.focused_window
            focus_matches = False
            if not isinstance(captured, UnsetType):
                handle = self._native.window_surface_handle(captured.split("|", 1)[0])
                if handle is not None:
                    current = self._native.preflight_window(
                        absolute_deadline_monotonic_ns=request.context.absolute_deadline_monotonic_ns,
                        surface_handle=handle, points=(),
                        expected_provider_generation=root.provider_generation,
                    )
                    focus_matches = (
                        current.root is not None
                        and current.active_surface_handle == handle
                        and current.focus_surface_handle == handle
                        and _focus_identity(current.root) == captured
                    )
            return AdapterVisualPreflightResult(
                facts=AdapterFocusPreflightFacts(
                    kind="focus",
                    **({"active_root_id": root.descriptor.root_id, "focus_root_id": root.descriptor.root_id} if focus_matches else {}),
                    root_exists=(
                        self._scope_bounds(
                            root,
                            request.context.absolute_deadline_monotonic_ns,
                        )
                        is not None
                    ),
                    observed_at=_timestamp(),
                )
            )
        self._require_window_root_identity(root)
        handle = self._native.window_surface_handle(root.native_surface_identity)
        if handle is None:
            raise WindowsVisualUnsupported("preflight_visual:root_identity")
        native = self._native.preflight_window(
            absolute_deadline_monotonic_ns=(
                request.context.absolute_deadline_monotonic_ns
            ),
            surface_handle=handle,
            points=(),
            expected_provider_generation=root.provider_generation,
        )
        root_id = root.descriptor.root_id
        current = native.root
        if current is not None and not _same_native_root(root, current):
            current = None
        return AdapterVisualPreflightResult(
            facts=AdapterFocusPreflightFacts(
                kind="focus",
                root_exists=current is not None,
                **(
                    {"active_root_id": root_id}
                    if current is not None
                    and native.active_surface_handle == handle
                    else {}
                ),
                **(
                    {"focus_root_id": root_id}
                    if current is not None
                    and native.focus_surface_handle == handle
                    else {}
                ),
                observed_at=_timestamp(),
            )
        )

    def _scope_bounds(
        self,
        root,
        absolute_deadline_monotonic_ns: int,
    ) -> NativeRect | None:
        geometry = self._native.screen_geometry(
            absolute_deadline_monotonic_ns,
            expected_provider_generation=root.provider_generation,
        )
        if root.descriptor.kind == RootKind.DESKTOP:
            return geometry.virtual_bounds
        display_id = self._native.display_id(root.native_surface_identity)
        if display_id is None:
            return None
        display = next(
            (item for item in geometry.displays if item.display_id == display_id),
            None,
        )
        return None if display is None else display.bounds

    def _physical_session(self, context) -> PhysicalInputSession:
        if self._scheduler is None or isinstance(
            context.physical_input_token_id,
            UnsetType,
        ):
            raise WindowsVisualUnsupported("physical_input_token")
        return self._scheduler.physical_session(
            context.physical_input_token_id,
            context.lease_id,
        )

    def _pointer_result(
        self,
        request: AdapterPointerRequest,
        trace: input_controller.InputExecutionTrace,
        *,
        error_category: str | None = None,
        cleanup_status: CleanupStatus | None = None,
    ) -> AdapterDispatchResult:
        values = self._dispatch_values(
            request.operation.value,
            trace,
            error_category,
            cleanup_status=cleanup_status,
        )
        if request.operation == PointerOperation.SCROLL:
            values["provider_readback"] = {"scroll_unit": "detent"}
        return AdapterDispatchResult(**values)

    def _keyboard_result(
        self,
        request: AdapterKeyboardRequest,
        trace: input_controller.InputExecutionTrace,
        *,
        focus_passed: bool,
        error_category: str | None = None,
        cleanup_status: CleanupStatus | None = None,
    ) -> AdapterKeyboardResult:
        return AdapterKeyboardResult(
            **self._dispatch_values(
                request.operation.value,
                trace,
                error_category,
                cleanup_status=cleanup_status,
            ),
            normalized_keys=_normalized_keys(request),
            focus_owner_precheck_passed=focus_passed,
            released_keys=[],
        )

    @staticmethod
    def _dispatch_values(
        operation: str,
        trace: input_controller.InputExecutionTrace,
        error_category: str | None,
        *,
        cleanup_status: CleanupStatus | None = None,
    ) -> dict[str, object]:
        category = error_category or trace.native_error_category
        values: dict[str, object] = {
            "path_name": (
                f"{WINDOWS_PROVIDER}:"
                f"{trace.backend_name or WINDOWS_INPUT_BACKEND}:"
                f"{operation}"
            ),
            "call_started": trace.call_started,
            "call_returned": trace.call_returned,
            "provider_accepted": trace.provider_accepted,
            "cleanup_status": cleanup_status
            if cleanup_status is not None
            else (
                CleanupStatus.UNKNOWN
                if trace.call_started and not trace.call_returned
                else CleanupStatus.NOT_NEEDED
            ),
            "emitted_event_count": trace.emitted_event_count,
            "emitted_events": [
                NativeEventRecord(
                    kind=event.kind,
                    ordinal=event.ordinal,
                    submitted=event.submitted,
                    timestamp_monotonic_ns=event.timestamp_monotonic_ns,
                )
                for event in trace.emitted_events
            ],
            "emitted_events_truncated": trace.emitted_events_truncated,
            "system_pointer_moved": (
                trace.system_pointer_moved if trace.call_started else False
            ),
        }
        if trace.final_cursor_position is not None and trace.system_pointer_moved:
            values["final_cursor_position"] = IntPoint(
                x=trace.final_cursor_position[0],
                y=trace.final_cursor_position[1],
            )
        if category:
            values["native_error_category"] = category[:128]
        return values

    @staticmethod
    def _root_descriptor(root: NativeRoot) -> NativeRootDescriptor:
        identity_is_actionable = root.kind in {
            RootKind.DESKTOP,
            RootKind.DISPLAY,
        } or (root.pid is not None and root.process_generation is not None)
        values: dict[str, object] = {
            "provider": WINDOWS_PROVIDER,
            "provider_identity": root.provider_identity,
            "native_surface_identity": root.surface_identity,
            "kind": root.kind,
            "bounds": _rect(root.bounds),
            "active": root.active,
            "focused": root.focused,
            "transient": root.transient,
            "capabilities": (
                [
                    RootCapability.VISUAL_OBSERVE,
                    RootCapability.VISUAL_ACTION,
                ]
                if identity_is_actionable
                else []
            ),
        }
        if root.pid is not None and root.process_generation is not None:
            values["pid"] = root.pid
            values["process_generation"] = root.process_generation
        if root.title is not None:
            values["title"] = root.title
        if root.app_name is not None:
            values["app_name"] = root.app_name
        return NativeRootDescriptor(**values)

    @staticmethod
    def _require_context(context) -> None:
        if (
            context.platform.value != "windows"
            or context.provider != WINDOWS_PROVIDER
        ):
            raise WindowsVisualUnsupported("platform_or_provider")

    def _require_method(self, method: AdapterMethod) -> None:
        if method not in self.capabilities().methods:
            raise WindowsVisualUnsupported(method.value)

    def _require_root_provider_generation(self, root) -> None:
        if self._native.provider_generation() != root.provider_generation:
            raise WindowsVisualUnavailable("provider_generation_changed")

    @staticmethod
    def _require_window_root_identity(root) -> None:
        if isinstance(root.descriptor.pid, UnsetType):
            raise WindowsVisualUnavailable("root_identity_incomplete")


def _preconditions_pass(preconditions) -> bool:
    return all(
        not item.required or item.status == PreconditionStatus.PASSED
        for item in preconditions
    )


def _non_focus_preconditions_pass(preconditions) -> bool:
    return _preconditions_pass(
        item for item in preconditions if item.kind.value != "focus_owner"
    )


def _focus_precheck(request: AdapterKeyboardRequest) -> tuple[bool, bool]:
    checks = tuple(
        item
        for item in request.preconditions
        if item.required and item.kind.value == "focus_owner"
    )
    return bool(checks), bool(checks) and all(
        item.status == PreconditionStatus.PASSED
        and not isinstance(item.safe_details, UnsetType)
        and item.safe_details.get("focus_root_id")
        == request.expected_focus_root_id
        for item in checks
    )


def _held_inventory_matches(
    request: AdapterReleaseInputRequest,
    inventory: HeldInputInventory,
) -> bool:
    return (
        tuple(request.buttons) == inventory.buttons
        and tuple(key.lower() for key in request.non_modifier_keys)
        == inventory.non_modifier_keys
        and tuple(key.lower() for key in request.modifier_keys_reverse_order)
        == inventory.modifier_keys_reverse_order
    )


def _failed_dispatch_cleanup_status(
    session: PhysicalInputSession | None,
) -> CleanupStatus:
    if session is None:
        return CleanupStatus.UNKNOWN
    try:
        inventory = session.held_input_inventory()
    except Exception:
        return CleanupStatus.UNKNOWN
    if (
        inventory.buttons
        or inventory.non_modifier_keys
        or inventory.modifier_keys_reverse_order
    ):
        return CleanupStatus.UNKNOWN
    return CleanupStatus.NOT_NEEDED


def _same_native_root(record, current: NativeRoot) -> bool:
    if (
        current.provider_identity != record.provider_identity
        or current.surface_identity != record.native_surface_identity
    ):
        return False
    if isinstance(record.descriptor.pid, UnsetType):
        return False
    return (
        current.pid == record.descriptor.pid
        and current.process_generation == record.process_generation
    )


def _normalized_keys(request: AdapterKeyboardRequest) -> list[str]:
    if request.operation == KeyboardOperation.TYPE_TEXT:
        return ["text"] if request.text else []
    if request.operation == KeyboardOperation.KEY_PRESS:
        return [request.key.lower()] * request.presses
    if request.operation == KeyboardOperation.HOTKEY:
        return [key.lower() for key in request.keys]
    if request.operation == KeyboardOperation.HOLD_KEY:
        return [request.key.lower()]
    return []


def _exception_category(exc: Exception) -> str:
    if isinstance(exc, WindowsVisualUnavailable):
        return exc.reason
    if isinstance(exc, WindowsVisualUnsupported):
        return exc.capability
    name = type(exc).__name__
    safe = "".join(character if character.isalnum() else "_" for character in name)
    return (safe or "native_error")[:128]


def _timestamp() -> str:
    return (
        datetime.now(timezone.utc)
        .isoformat(timespec="milliseconds")
        .replace("+00:00", "Z")
    )


def _focus_identity(root: NativeRoot) -> str:
    # Process creation ticks exceed JSON's exact integer range. Keep the native
    # identity opaque, without retaining window titles or other private content.
    return f"{root.surface_identity}|{root.pid}|{root.process_generation}|{root.provider_identity}"


def _rect(value: NativeRect) -> Rect:
    return Rect(x=value.x, y=value.y, width=value.width, height=value.height)


def _int_rect(value: NativeRect) -> IntRect:
    return IntRect(x=value.x, y=value.y, width=value.width, height=value.height)


def _screen_geometry(value: NativeScreenGeometry) -> ScreenGeometryData:
    return ScreenGeometryData(
        virtual_screen_bounds_desktop_px=_int_rect(value.virtual_bounds),
        displays=[
            DisplayGeometry(
                display_id=item.display_id,
                bounds_desktop_px=_int_rect(item.bounds),
                scale=item.scale,
                primary=item.primary,
            )
            for item in value.displays
        ],
        coordinate_unit="desktop_px",
    )


__all__ = [
    "PhysicalSessionResolver",
    "WINDOWS_INPUT_BACKEND",
    "WindowsInputExecutor",
    "WindowsVisualAdapter",
    "WindowsVisualAdapterError",
    "WindowsVisualUnsupported",
]
