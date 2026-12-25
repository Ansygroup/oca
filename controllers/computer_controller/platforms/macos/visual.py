"""P1-06 macOS visual adapter over ScreenCaptureKit and Quartz CGEvent."""

from __future__ import annotations

from datetime import datetime, timezone
from typing import Protocol

from computer_controller.contracts.adapters import (
    AdapterCapabilities, AdapterCaptureRequest, AdapterCaptureResult,
    AdapterCursorRequest, AdapterCursorResult, AdapterDispatchResult,
    AdapterEnumerateRootsRequest, AdapterEnumerateRootsResult,
    AdapterFocusPreflightFacts, AdapterFocusPreflightTarget,
    AdapterGeometryRequest, AdapterGeometryResult, AdapterKeyboardRequest,
    AdapterKeyboardResult, AdapterMethod, AdapterPointPreflightFacts,
    AdapterPointerPreflightFacts, AdapterPointerPreflightTarget,
    AdapterPointerRequest, AdapterReadEvidenceRequest,
    AdapterReleaseInputRequest, AdapterReleaseInputResult,
    AdapterSemanticDispatchRequest, AdapterSemanticObserveRequest,
    AdapterSemanticResolveRequest, AdapterVisualPreflightRequest,
    AdapterVisualPreflightResult, AdapterWindowRequest, KeyboardOperation,
    NativeEventRecord, VisualPreflightCheck,
)
from computer_controller.contracts.base import UnsetType
from computer_controller.contracts.execution import PreconditionStatus
from computer_controller.contracts.outcomes import CleanupResult, CleanupStatus
from computer_controller.contracts.roots import NativeRootDescriptor, RootCapability
from computer_controller.contracts.scalars import (
    AffineTransform, IntPoint, IntRect, Rect, RootKind, RoundingRule,
)
from computer_controller.contracts.states import (
    CursorMetadata, DisplayGeometry, ScreenGeometryData, VisualGeometry,
)
from computer_controller.core.physical_input import HeldInputInventory, PhysicalInputSession
from computer_controller.platforms.macos.native import (
    MacRect, MacScreenGeometry, MacVisualNative, MacVisualUnavailable, MacWindow,
)
from computer_controller.services import input_controller


MACOS_PROVIDER = "macos-quartz"
MACOS_INPUT_BACKEND = "quartz_cgevent"
MACOS_CAPTURE_BACKEND = "screencapturekit_cursor_composite"
MACOS_ROUNDING = RoundingRule.NEAREST_HALF_AWAY_FROM_ZERO


class MacVisualAdapterError(RuntimeError):
    pass


class MacVisualUnsupported(MacVisualAdapterError):
    def __init__(self, capability: str) -> None:
        super().__init__("the macOS visual capability is unavailable")
        self.capability = capability


class PhysicalSessionResolver(Protocol):
    def physical_session(self, token_id: str, lease_id: str) -> PhysicalInputSession: ...


def _timestamp() -> str:
    return datetime.now(timezone.utc).isoformat(timespec="milliseconds").replace("+00:00", "Z")


class MacVisualAdapter:
    def __init__(self, *, native: MacVisualNative, scheduler: PhysicalSessionResolver | None, input_executor=None) -> None:
        self._native = native
        self._scheduler = scheduler
        self._input = input_executor or input_controller.MacQuartzInputExecutor()

    def close(self) -> None:
        self._native.close()

    def capabilities(self) -> AdapterCapabilities:
        return self._capabilities()

    def _capabilities(self, deadline_ns: int | None = None) -> AdapterCapabilities:
        native = self._native.capabilities(deadline_ns)
        methods: list[AdapterMethod] = []
        values: dict[str, object] = {
            "rounding_rule": MACOS_ROUNDING,
            "platform_details": {
                "session_type": "macos_aqua",
                "capture_api": "ScreenCaptureKit",
                "input_api": "Quartz_CGEvent",
                "coordinate_basis": "quartz_global_logical",
                "aggregate_scale_policy": "maximum_active_display_scale",
                "screen_recording_preflight": native.screen_recording_preflight,
                "screen_recording_live": native.screen_recording_live,
                "accessibility_authorized": native.accessibility_authorized,
                "event_post_authorized": native.event_post_authorized,
                "input_monitoring_authorized": native.input_monitoring_authorized,
                "semantic_fallback": False,
                **({"unavailable_reason": native.reason} if native.reason else {}),
            },
        }
        if native.geometry_ready:
            methods.append(AdapterMethod.GET_SCREEN_GEOMETRY)
        if native.cursor_ready:
            methods.append(AdapterMethod.GET_SYSTEM_CURSOR_POSITION)
        if native.capture_ready:
            methods.append(AdapterMethod.CAPTURE_VISUAL)
            values["capture_backend"] = MACOS_CAPTURE_BACKEND
        if native.roots_ready:
            methods.append(AdapterMethod.ENUMERATE_ROOTS)
        if native.pointer_preflight_ready or native.focus_preflight_ready:
            methods.append(AdapterMethod.PREFLIGHT_VISUAL)
            checks = []
            if native.pointer_preflight_ready:
                checks.extend([
                    VisualPreflightCheck.ROOT_EXISTS,
                    VisualPreflightCheck.ROOT_VISIBLE,
                    VisualPreflightCheck.ROOT_NOT_MINIMIZED,
                    VisualPreflightCheck.CURRENT_BOUNDS,
                    VisualPreflightCheck.INSIDE_ROOT,
                    VisualPreflightCheck.HIT_TEST,
                    VisualPreflightCheck.NOT_OCCLUDED,
                ])
            if native.focus_preflight_ready:
                checks.append(VisualPreflightCheck.FOCUS_OWNER)
            values["visual_preflight_checks"] = checks
        input_ready = self._scheduler is not None and self._input.available()
        if input_ready and native.event_post_authorized and native.pointer_preflight_ready:
            methods.append(AdapterMethod.DISPATCH_VISUAL_POINTER)
            values["pointer_backend"] = MACOS_INPUT_BACKEND
        if input_ready and native.event_post_authorized and native.focus_preflight_ready:
            methods.append(AdapterMethod.DISPATCH_VISUAL_KEYBOARD)
            values["keyboard_backend"] = MACOS_INPUT_BACKEND
        if input_ready:
            methods.append(AdapterMethod.RELEASE_HELD_INPUT)
        values["methods"] = methods
        return AdapterCapabilities(**values)

    def capture(self, request: AdapterCaptureRequest) -> AdapterCaptureResult:
        self._require_context(request.context)
        self._require_method(AdapterMethod.CAPTURE_VISUAL, request.context.absolute_deadline_monotonic_ns)
        display_id = None
        window = None
        expected_provider_generation = None
        if not isinstance(request.root, UnsetType):
            self._require_root_generation(request.root)
            expected_provider_generation = request.root.provider_generation
            if request.root.descriptor.kind == RootKind.WINDOW:
                window = request.root
            elif request.root.descriptor.kind == RootKind.DISPLAY:
                display_id = self._display_id(request.root.native_surface_identity)
                if display_id is None:
                    raise MacVisualUnsupported("capture_visual:display_identity")
            elif request.root.descriptor.kind != RootKind.DESKTOP:
                raise MacVisualUnsupported("capture_visual:root_kind")
        elif not isinstance(request.display_id, UnsetType):
            try:
                display_id = int(request.display_id)
            except ValueError as exc:
                raise MacVisualUnsupported("capture_visual:display_identity") from exc
        capture = self._native.capture(
            deadline_ns=request.context.absolute_deadline_monotonic_ns,
            media_type=request.media_type, display_id=display_id, window=window,
            expected_provider_generation=expected_provider_generation,
        )
        bounds = capture.logical_bounds
        return AdapterCaptureResult(
            backend=MACOS_CAPTURE_BACKEND, image_bytes=capture.image_bytes,
            media_type=request.media_type,
            geometry=VisualGeometry(
                image_width_px=capture.width, image_height_px=capture.height,
                capture_origin_desktop_px=IntPoint(x=bounds.x, y=bounds.y),
                capture_bounds_desktop_px=_int_rect(bounds),
                display_scale=capture.display_scale,
                capture_to_desktop_transform=AffineTransform(
                    a=bounds.width / capture.width, b=0, c=0,
                    d=bounds.height / capture.height, tx=bounds.x, ty=bounds.y,
                ),
                **({"display_id": capture.display_id} if capture.display_id else {}),
                rounding_rule=MACOS_ROUNDING,
            ),
            cursor=CursorMetadata(
                system_cursor_included=True,
                cursor_position_desktop_px=IntPoint(x=capture.cursor_x, y=capture.cursor_y),
                composition_confirmed=capture.cursor_composition_confirmed,
            ),
            captured_at=capture.completed_at,
            **({"focused_window": capture.focused_window} if capture.focused_window is not None else {}),
        )

    def get_screen_geometry(self, request: AdapterGeometryRequest) -> AdapterGeometryResult:
        self._require_context(request.context)
        self._require_method(AdapterMethod.GET_SCREEN_GEOMETRY, request.context.absolute_deadline_monotonic_ns)
        return AdapterGeometryResult(screen=_screen_geometry(self._native.geometry(request.context.absolute_deadline_monotonic_ns)))

    def get_system_cursor_position(self, request: AdapterCursorRequest) -> AdapterCursorResult:
        self._require_context(request.context)
        self._require_method(AdapterMethod.GET_SYSTEM_CURSOR_POSITION, request.context.absolute_deadline_monotonic_ns)
        cursor = self._native.cursor_position(request.context.absolute_deadline_monotonic_ns)
        return AdapterCursorResult(position_desktop_px=IntPoint(x=cursor.x, y=cursor.y), observed_at=_timestamp())

    def enumerate_roots(self, request: AdapterEnumerateRootsRequest) -> AdapterEnumerateRootsResult:
        self._require_context(request.context)
        self._require_method(AdapterMethod.ENUMERATE_ROOTS, request.context.absolute_deadline_monotonic_ns)
        deadline = request.context.absolute_deadline_monotonic_ns
        pid = None if isinstance(request.pid, UnsetType) else request.pid
        geometry = self._native.geometry(deadline)
        roots: list[NativeRootDescriptor] = []
        if pid is None:
            roots.append(self._desktop_descriptor(geometry.virtual_bounds))
            roots.extend(self._display_descriptor(display) for display in geometry.displays)
        native_roots = self._native.roots(deadline, pid)
        if not request.include_transient:
            native_roots = tuple(root for root in native_roots if not root.transient)
        roots.extend(self._window_descriptor(window) for window in native_roots)
        return AdapterEnumerateRootsResult(provider_generation=self._native.provider_generation, roots=roots)

    def preflight_visual(self, request: AdapterVisualPreflightRequest) -> AdapterVisualPreflightResult:
        self._require_context(request.context)
        self._require_method(AdapterMethod.PREFLIGHT_VISUAL, request.context.absolute_deadline_monotonic_ns)
        self._require_root_generation(request.target.root)
        if isinstance(request.target, AdapterPointerPreflightTarget):
            return self._pointer_preflight(request)
        if isinstance(request.target, AdapterFocusPreflightTarget):
            return self._focus_preflight(request)
        raise MacVisualUnsupported("preflight_visual:target")

    def _pointer_preflight(self, request) -> AdapterVisualPreflightResult:
        target = request.target
        root = target.root
        deadline = request.context.absolute_deadline_monotonic_ns
        if root.descriptor.kind in {RootKind.DESKTOP, RootKind.DISPLAY}:
            geometry = self._native.geometry(deadline)
            self._require_root_generation(root)
            scope = geometry.virtual_bounds if root.descriptor.kind == RootKind.DESKTOP else next((d.bounds for d in geometry.displays if self._display_id(root.native_surface_identity) == d.display_id), None)
            exists = scope is not None
            points = []
            for point in target.desktop_points:
                on_display = any(d.bounds.contains(point.x, point.y) for d in geometry.displays)
                inside = bool(scope and scope.contains(point.x, point.y) and on_display)
                points.append(AdapterPointPreflightFacts(
                    desktop_point=point, inside_root=inside,
                    **({"hit_root_id": root.descriptor.root_id} if inside else {}),
                    occluded=False,
                ))
            return AdapterVisualPreflightResult(facts=AdapterPointerPreflightFacts(
                kind="pointer", root_exists=exists, root_visible=exists,
                root_minimized=False, **({"current_bounds": _rect(scope)} if scope else {}),
                points=points, observed_at=_timestamp(),
            ))
        native = self._native.preflight_window(
            root, tuple((p.x, p.y) for p in target.desktop_points), deadline
        )
        return AdapterVisualPreflightResult(facts=AdapterPointerPreflightFacts(
            kind="pointer", root_exists=native.exists, root_visible=native.visible,
            root_minimized=native.minimized,
            **({"current_bounds": _rect(native.bounds)} if native.bounds else {}),
            points=[AdapterPointPreflightFacts(
                desktop_point=point, inside_root=fact.inside,
                **({"hit_root_id": root.descriptor.root_id} if fact.hit_identity == root.provider_identity else {}),
                occluded=fact.occluded,
                **({"occluder_class": fact.occluder_class} if fact.occluded and fact.occluder_class else {}),
            ) for point, fact in zip(target.desktop_points, native.points, strict=True)],
            observed_at=_timestamp(),
        ))

    def _focus_preflight(self, request) -> AdapterVisualPreflightResult:
        root = request.target.root
        deadline = request.context.absolute_deadline_monotonic_ns
        if root.descriptor.kind in {RootKind.DESKTOP, RootKind.DISPLAY}:
            geometry = self._native.geometry(deadline)
            exists = root.descriptor.kind == RootKind.DESKTOP or any(
                d.display_id == self._display_id(root.native_surface_identity)
                for d in geometry.displays
            )
            captured = request.target.focused_window
            matches = (
                exists and not isinstance(captured, UnsetType)
                and captured == self._native.focused_window_identity(deadline)
            )
            return AdapterVisualPreflightResult(facts=AdapterFocusPreflightFacts(
                kind="focus", root_exists=exists,
                **({"active_root_id": root.descriptor.root_id, "focus_root_id": root.descriptor.root_id} if matches else {}),
                observed_at=_timestamp(),
            ))
        if root.descriptor.kind != RootKind.WINDOW:
            return AdapterVisualPreflightResult(facts=AdapterFocusPreflightFacts(kind="focus", root_exists=False, observed_at=_timestamp()))
        exists = self._native.focus_window_exists(root, deadline)
        identity = self._native.focus_identity(root, deadline) if exists else None
        matches = identity == root.provider_identity
        return AdapterVisualPreflightResult(facts=AdapterFocusPreflightFacts(
            kind="focus", root_exists=exists,
            **({"active_root_id": root.descriptor.root_id, "focus_root_id": root.descriptor.root_id} if matches else {}),
            observed_at=_timestamp(),
        ))

    def dispatch_pointer(self, request: AdapterPointerRequest) -> AdapterDispatchResult:
        self._require_context(request.context)
        self._require_method(AdapterMethod.DISPATCH_VISUAL_POINTER, request.context.absolute_deadline_monotonic_ns)
        trace = input_controller.InputExecutionTrace()
        if not _preconditions_pass(request.preconditions):
            return self._dispatch_result(request.operation.value, trace, "precondition_failed")
        session = None
        try:
            session = self._physical_session(request.context)
            self._input.dispatch_pointer(session, request, trace)
            return self._dispatch_result(request.operation.value, trace)
        except Exception as exc:
            return self._dispatch_result(
                request.operation.value,
                trace,
                trace.native_error_category or _exception_category(exc),
                cleanup_status=_failed_dispatch_cleanup_status(session),
            )

    def dispatch_keyboard(self, request: AdapterKeyboardRequest) -> AdapterKeyboardResult:
        self._require_context(request.context)
        self._require_method(AdapterMethod.DISPATCH_VISUAL_KEYBOARD, request.context.absolute_deadline_monotonic_ns)
        trace = input_controller.InputExecutionTrace()
        focused = _focus_precheck_passed(request)
        if not _preconditions_pass(request.preconditions) or not focused:
            return self._keyboard_result(request, trace, False, "visual_focus_precondition_failed")
        session = None
        try:
            session = self._physical_session(request.context)
            self._input.dispatch_keyboard(session, request, trace)
            return self._keyboard_result(request, trace, True)
        except Exception as exc:
            return self._keyboard_result(
                request,
                trace,
                True,
                trace.native_error_category or _exception_category(exc),
                cleanup_status=_failed_dispatch_cleanup_status(session),
            )

    def release_held_input(self, request: AdapterReleaseInputRequest) -> AdapterReleaseInputResult:
        self._require_context(request.context)
        if self._scheduler is None or not self._input.available():
            raise MacVisualUnsupported(AdapterMethod.RELEASE_HELD_INPUT.value)
        mismatch = False
        try:
            session = self._physical_session(request.context)
        except Exception as exc:
            cleanup = CleanupResult(status=CleanupStatus.UNKNOWN, released_buttons=[], released_keys=[], attempted=False, error_category=_exception_category(exc))
            return AdapterReleaseInputResult(cleanup=cleanup)
        try:
            inventory = session.held_input_inventory()
            mismatch = not _held_inventory_matches(request, inventory)
        except Exception:
            mismatch = True
        try:
            cleanup = self._input.release(
                session, request.context.absolute_deadline_monotonic_ns
            )
            if mismatch and cleanup.status in {
                CleanupStatus.NOT_NEEDED,
                CleanupStatus.COMPLETED,
            }:
                cleanup = cleanup.model_copy(update={"error_category": "held_input_inventory_mismatch"})
        except Exception as exc:
            cleanup = CleanupResult(status=CleanupStatus.UNKNOWN, released_buttons=[], released_keys=[], attempted=False, error_category=_exception_category(exc))
        return AdapterReleaseInputResult(cleanup=cleanup)

    def observe_semantic(self, request: AdapterSemanticObserveRequest):
        del request
        raise MacVisualUnsupported("observe_semantic")

    def resolve_semantic_target(self, request: AdapterSemanticResolveRequest):
        del request
        raise MacVisualUnsupported("resolve_semantic_target")

    def dispatch_semantic(self, request: AdapterSemanticDispatchRequest):
        del request
        raise MacVisualUnsupported("dispatch_semantic")

    def read_dispatch_evidence(self, request: AdapterReadEvidenceRequest):
        del request
        raise MacVisualUnsupported("read_dispatch_evidence")

    def manage_window(self, request: AdapterWindowRequest):
        del request
        raise MacVisualUnsupported("manage_window")

    def _dispatch_result(
        self, operation, trace, error=None, *, cleanup_status=None
    ) -> AdapterDispatchResult:
        return AdapterDispatchResult(
            **self._dispatch_values(
                operation, trace, error, cleanup_status=cleanup_status
            )
        )

    def _keyboard_result(
        self, request, trace, focus, error=None, *, cleanup_status=None
    ) -> AdapterKeyboardResult:
        return AdapterKeyboardResult(
            **self._dispatch_values(
                request.operation.value,
                trace,
                error,
                cleanup_status=cleanup_status,
            ),
            normalized_keys=_normalized_keys(request), focus_owner_precheck_passed=focus,
            released_keys=[],
        )

    @staticmethod
    def _dispatch_values(operation, trace, error, *, cleanup_status=None):
        values = {
            "path_name": f"{MACOS_PROVIDER}:{trace.backend_name or MACOS_INPUT_BACKEND}:{operation}",
            "call_started": trace.call_started, "call_returned": trace.call_returned,
            "provider_accepted": trace.provider_accepted,
            "cleanup_status": cleanup_status or CleanupStatus.NOT_NEEDED,
            "emitted_event_count": trace.emitted_event_count,
            "emitted_events": [NativeEventRecord(kind=e.kind, ordinal=e.ordinal, submitted=e.submitted, timestamp_monotonic_ns=e.timestamp_monotonic_ns) for e in trace.emitted_events],
            "emitted_events_truncated": trace.emitted_events_truncated,
            "system_pointer_moved": (
                trace.system_pointer_moved if trace.call_started else False
            ),
        }
        if trace.final_cursor_position is not None:
            values["final_cursor_position"] = IntPoint(x=trace.final_cursor_position[0], y=trace.final_cursor_position[1])
        if operation == "scroll":
            values["provider_readback"] = {"scroll_unit": "detent"}
        category = error or trace.native_error_category
        if category:
            values["native_error_category"] = category[:128]
        return values

    def _physical_session(self, context) -> PhysicalInputSession:
        if self._scheduler is None or isinstance(context.physical_input_token_id, UnsetType):
            raise MacVisualUnsupported("physical_input_token")
        return self._scheduler.physical_session(context.physical_input_token_id, context.lease_id)

    @staticmethod
    def _desktop_descriptor(bounds):
        return NativeRootDescriptor(
            provider=MACOS_PROVIDER, provider_identity="macos:desktop",
            native_surface_identity="macos:desktop", kind=RootKind.DESKTOP,
            bounds=_rect(bounds), active=True, focused=False, transient=False,
            capabilities=[RootCapability.VISUAL_OBSERVE, RootCapability.VISUAL_ACTION],
        )

    @staticmethod
    def _display_descriptor(display):
        identity = f"macos:display:{display.display_id}"
        return NativeRootDescriptor(
            provider=MACOS_PROVIDER, provider_identity=identity,
            native_surface_identity=identity, kind=RootKind.DISPLAY,
            bounds=_rect(display.bounds), active=display.primary, focused=False,
            transient=False,
            capabilities=[RootCapability.VISUAL_OBSERVE, RootCapability.VISUAL_ACTION],
        )

    @staticmethod
    def _window_descriptor(window: MacWindow):
        values = dict(
            provider=MACOS_PROVIDER, provider_identity=window.provider_identity,
            native_surface_identity=window.native_identity, pid=window.pid,
            process_generation=window.process_generation, kind=window.kind,
            bounds=_rect(window.bounds), active=False, focused=False,
            transient=window.transient,
            capabilities=[RootCapability.VISUAL_OBSERVE, RootCapability.VISUAL_ACTION],
        )
        if window.title is not None:
            values["title"] = window.title
        if window.app_name is not None:
            values["app_name"] = window.app_name
        if window.bundle_id is not None:
            values["bundle_id"] = window.bundle_id
        return NativeRootDescriptor(**values)

    @staticmethod
    def _display_id(identity: str) -> int | None:
        prefix = "macos:display:"
        if not identity.startswith(prefix):
            return None
        try:
            return int(identity[len(prefix):])
        except ValueError:
            return None

    @staticmethod
    def _require_context(context) -> None:
        if context.platform.value != "macos" or context.provider != MACOS_PROVIDER:
            raise MacVisualUnsupported("platform_or_provider")

    def _require_method(self, method, deadline_ns: int) -> None:
        if method not in self._capabilities(deadline_ns).methods:
            raise MacVisualUnsupported(method.value)

    def _require_root_generation(self, root) -> None:
        if root.provider_generation != self._native.provider_generation:
            raise MacVisualUnavailable("provider_generation_changed")


def _preconditions_pass(preconditions) -> bool:
    return all(not item.required or item.status == PreconditionStatus.PASSED for item in preconditions)


def _focus_precheck_passed(request) -> bool:
    return any(
        item.required
        and item.kind.value == "focus_owner"
        and item.status == PreconditionStatus.PASSED
        and not isinstance(item.safe_details, UnsetType)
        and item.safe_details.get("focus_root_id")
        == request.expected_focus_root_id
        for item in request.preconditions
    )


def _held_inventory_matches(request, inventory: HeldInputInventory) -> bool:
    return (
        tuple(request.buttons) == inventory.buttons
        and tuple(key.lower() for key in request.non_modifier_keys) == inventory.non_modifier_keys
        and tuple(key.lower() for key in request.modifier_keys_reverse_order) == inventory.modifier_keys_reverse_order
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


def _normalized_keys(request) -> list[str]:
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
    if isinstance(exc, MacVisualUnavailable):
        return exc.reason
    safe = "".join(ch if ch.isalnum() else "_" for ch in type(exc).__name__)
    return (safe or "native_error")[:128]


def _rect(value: MacRect) -> Rect:
    return Rect(x=value.x, y=value.y, width=value.width, height=value.height)


def _int_rect(value: MacRect) -> IntRect:
    return IntRect(x=value.x, y=value.y, width=value.width, height=value.height)


def _screen_geometry(value: MacScreenGeometry) -> ScreenGeometryData:
    return ScreenGeometryData(
        virtual_screen_bounds_desktop_px=_int_rect(value.virtual_bounds),
        displays=[DisplayGeometry(display_id=str(item.display_id), bounds_desktop_px=_int_rect(item.bounds), scale=item.scale, primary=item.primary) for item in value.displays],
        coordinate_unit="desktop_px",
    )


__all__ = ["MACOS_INPUT_BACKEND", "MACOS_PROVIDER", "MacVisualAdapter", "MacVisualUnsupported"]
