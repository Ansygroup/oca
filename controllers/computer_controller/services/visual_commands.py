"""Translate grounded visual actions and adapter results without policy drift."""

from __future__ import annotations

from computer_controller.contracts.actions import (
    ClipboardWriteAndPasteAction,
    ClickAction,
    DragAction,
    HoldKeyAction,
    HotkeyAction,
    KeyPressAction,
    MouseDownAction,
    MouseUpAction,
    MovePointerAction,
    ScrollAction,
    ScrollDeltaAction,
    ScrollDirection,
    TypeTextAction,
)
from computer_controller.contracts.adapters import (
    AdapterCapabilities,
    AdapterContext,
    AdapterDispatchResult,
    AdapterKeyboardRequest,
    AdapterKeyboardResult,
    AdapterMethod,
    AdapterPointerRequest,
    KeyboardOperation,
    PointerOperation,
)
from computer_controller.contracts.base import UnsetType
from computer_controller.contracts.execution import PreconditionCheck
from computer_controller.contracts.outcomes import (
    CleanupResult,
    CleanupStatus,
    DispatchStatus,
    ExecutionFacts,
    ScrollUnit,
)
from computer_controller.contracts.scalars import Lane, MouseButton, RootId, Timestamp
from computer_controller.core.visual_transforms import ResolvedVisualPoint


class VisualCommandError(ValueError):
    pass


class VisualCommandUnsupported(VisualCommandError):
    def __init__(self, capability: str) -> None:
        super().__init__(f"visual input capability is unavailable: {capability}")
        self.capability = capability


PointerAction = (
    ClickAction
    | MovePointerAction
    | MouseDownAction
    | MouseUpAction
    | DragAction
    | ScrollAction
    | ScrollDeltaAction
)
KeyboardAction = (
    TypeTextAction
    | KeyPressAction
    | HotkeyAction
    | HoldKeyAction
    | ClipboardWriteAndPasteAction
)


def build_pointer_request(
    action: PointerAction,
    *,
    capabilities: AdapterCapabilities,
    context: AdapterContext,
    preconditions: list[PreconditionCheck],
    target: ResolvedVisualPoint | None = None,
    start: ResolvedVisualPoint | None = None,
    end: ResolvedVisualPoint | None = None,
) -> AdapterPointerRequest:
    _require_input_capability(
        capabilities,
        method=AdapterMethod.DISPATCH_VISUAL_POINTER,
        backend_name="pointer_backend",
    )
    common = {
        "context": context,
        "preconditions": preconditions,
    }
    if isinstance(action, ClickAction):
        resolved = _require_target(target)
        return AdapterPointerRequest(
            **common,
            operation=PointerOperation.CLICK,
            end_desktop_px=resolved.desktop,
            button=action.button,
            click_count=action.count,
            interval_ms=action.interval_ms,
        )
    if isinstance(action, MovePointerAction):
        return AdapterPointerRequest(
            **common,
            operation=PointerOperation.MOVE,
            end_desktop_px=_require_target(target).desktop,
            duration_ms=action.duration_ms,
        )
    if isinstance(action, MouseDownAction):
        return AdapterPointerRequest(
            **common,
            operation=PointerOperation.MOUSE_DOWN,
            end_desktop_px=_require_target(target).desktop,
            button=action.button,
        )
    if isinstance(action, MouseUpAction):
        return AdapterPointerRequest(
            **common,
            operation=PointerOperation.MOUSE_UP,
            button=action.button,
        )
    if isinstance(action, DragAction):
        return AdapterPointerRequest(
            **common,
            operation=PointerOperation.DRAG,
            start_desktop_px=_require_target(start).desktop,
            end_desktop_px=_require_target(end).desktop,
            button=action.button,
            duration_ms=action.duration_ms,
            steps=action.steps,
        )
    if isinstance(action, ScrollAction):
        delta_x, delta_y = {
            ScrollDirection.UP: (0, action.amount),
            ScrollDirection.DOWN: (0, -action.amount),
            ScrollDirection.LEFT: (-action.amount, 0),
            ScrollDirection.RIGHT: (action.amount, 0),
        }[action.direction]
        return AdapterPointerRequest(
            **common,
            operation=PointerOperation.SCROLL,
            end_desktop_px=_require_target(target).desktop,
            scroll_delta_x=delta_x,
            scroll_delta_y=delta_y,
        )
    if isinstance(action, ScrollDeltaAction):
        return AdapterPointerRequest(
            **common,
            operation=PointerOperation.SCROLL,
            end_desktop_px=_require_target(target).desktop,
            scroll_delta_x=action.delta_x,
            scroll_delta_y=action.delta_y,
        )
    raise VisualCommandError(f"unsupported pointer action: {type(action).__name__}")


def build_keyboard_request(
    action: KeyboardAction,
    *,
    capabilities: AdapterCapabilities,
    context: AdapterContext,
    expected_focus_root_id: RootId,
    preconditions: list[PreconditionCheck],
) -> AdapterKeyboardRequest:
    _require_input_capability(
        capabilities,
        method=AdapterMethod.DISPATCH_VISUAL_KEYBOARD,
        backend_name="keyboard_backend",
    )
    common = {
        "context": context,
        "expected_focus_root_id": expected_focus_root_id,
        "preconditions": preconditions,
    }
    if isinstance(action, TypeTextAction):
        if action.replace:
            raise VisualCommandError(
                "replace text requires a multi-command coordinator plan"
            )
        return AdapterKeyboardRequest(
            **common,
            operation=KeyboardOperation.TYPE_TEXT,
            text=action.text,
            interval_ms=action.interval_ms,
        )
    if isinstance(action, KeyPressAction):
        return AdapterKeyboardRequest(
            **common,
            operation=KeyboardOperation.KEY_PRESS,
            key=action.key,
            presses=action.presses,
            interval_ms=action.interval_ms,
        )
    if isinstance(action, HotkeyAction):
        return AdapterKeyboardRequest(
            **common,
            operation=KeyboardOperation.HOTKEY,
            keys=list(action.keys),
        )
    if isinstance(action, HoldKeyAction):
        return AdapterKeyboardRequest(
            **common,
            operation=KeyboardOperation.HOLD_KEY,
            key=action.key,
            duration_ms=action.duration_ms,
        )
    if isinstance(action, ClipboardWriteAndPasteAction):
        raise VisualCommandError(
            "clipboard write-and-paste requires a multi-command coordinator plan"
        )
    raise VisualCommandError(f"unsupported keyboard action: {type(action).__name__}")


def pointer_execution_facts(
    result: AdapterDispatchResult,
    *,
    provider: str,
    target: ResolvedVisualPoint | None = None,
    scroll_unit: ScrollUnit | None = None,
) -> ExecutionFacts:
    values = _base_execution_values(result, provider=provider)
    if target is not None:
        values.update(
            {
                "source_coordinates": target.source,
                "capture_coordinates": target.capture,
                "desktop_coordinates": target.desktop,
            }
        )
    if scroll_unit is not None:
        values["scroll_unit"] = scroll_unit
    return ExecutionFacts(**values)


def keyboard_execution_facts(
    result: AdapterKeyboardResult,
    *,
    provider: str,
) -> ExecutionFacts:
    return ExecutionFacts(**_base_execution_values(result, provider=provider))


def dispatch_cleanup_result(
    result: AdapterDispatchResult,
    *,
    released_buttons: list[MouseButton] | None = None,
    released_keys: list[str] | None = None,
    completed_at: Timestamp | None = None,
    error_category: str | None = None,
) -> CleanupResult:
    """Preserve adapter cleanup status in the public outcome shape."""

    values = {
        "status": result.cleanup_status,
        "released_buttons": released_buttons or [],
        "released_keys": (
            list(result.released_keys)
            if released_keys is None and isinstance(result, AdapterKeyboardResult)
            else released_keys or []
        ),
        "attempted": result.cleanup_status != CleanupStatus.NOT_NEEDED,
    }
    if completed_at is not None:
        values["completed_at"] = completed_at
    if error_category is not None:
        values["error_category"] = error_category
    return CleanupResult(**values)


def _base_execution_values(
    result: AdapterDispatchResult,
    *,
    provider: str,
) -> dict[str, object]:
    values: dict[str, object] = {
        "lane": Lane.VISUAL,
        "path": result.path_name,
        "provider": provider,
        "status": _dispatch_status(result),
        "native_call_started": result.call_started,
        "native_call_returned": result.call_returned,
        "provider_accepted": result.provider_accepted,
        "emitted_event_count": result.emitted_event_count,
        "system_pointer_moved": result.system_pointer_moved,
    }
    if not isinstance(result.provider_readback, UnsetType):
        values["provider_readback"] = result.provider_readback
    if not isinstance(result.native_error_category, UnsetType):
        values["native_error_category"] = result.native_error_category
    return values


def _dispatch_status(result: AdapterDispatchResult) -> DispatchStatus:
    if not result.call_started:
        return DispatchStatus.NOT_DISPATCHED
    if not result.call_returned or result.provider_accepted is None:
        return DispatchStatus.UNKNOWN
    if result.provider_accepted:
        return DispatchStatus.DISPATCHED
    return DispatchStatus.NOT_DISPATCHED


def _require_target(
    target: ResolvedVisualPoint | None,
) -> ResolvedVisualPoint:
    if target is None:
        raise VisualCommandError("grounded visual target is required")
    return target


def _require_input_capability(
    capabilities: AdapterCapabilities,
    *,
    method: AdapterMethod,
    backend_name: str,
) -> None:
    if (
        method not in capabilities.methods
        or isinstance(getattr(capabilities, backend_name), UnsetType)
    ):
        raise VisualCommandUnsupported(method.value)


__all__ = [
    "VisualCommandError",
    "VisualCommandUnsupported",
    "build_keyboard_request",
    "build_pointer_request",
    "dispatch_cleanup_result",
    "keyboard_execution_facts",
    "pointer_execution_facts",
]
