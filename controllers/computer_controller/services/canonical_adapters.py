"""Pure convenience-route translations into one canonical transaction."""

from __future__ import annotations

from computer_controller.contracts.actions import (
    ActionTransactionRequest,
    ClickAction,
    DragAction,
    HoldKeyAction,
    HotkeyAction,
    KeyPressAction,
    MovePointerAction,
    ScrollAction,
    TypeTextAction,
)
from computer_controller.contracts.http import (
    AccessibilityActionRequest,
    CanonicalMutationRequest,
    KeyboardHotkeyRequest,
    KeyboardKeyDownUpRequest,
    KeyboardKeyPressRequest,
    KeyboardTypeRequest,
    MouseClickRequest,
    MouseDragRequest,
    MouseMoveToRequest,
    MouseScrollRequest,
)


def canonical_action_transaction(
    request: CanonicalMutationRequest,
) -> ActionTransactionRequest:
    """Translate one validated adapter request into exactly one action."""

    if isinstance(request, AccessibilityActionRequest):
        action = request.action
    elif isinstance(request, MouseClickRequest):
        action = ClickAction(
            action="click",
            target=request.target,
            button=request.button,
            count=request.count,
            interval_ms=request.interval_ms,
            confidence=request.confidence,
        )
    elif isinstance(request, MouseMoveToRequest):
        action = MovePointerAction(
            action="move_pointer",
            target=request.target,
            duration_ms=request.duration_ms,
            confidence=request.confidence,
        )
    elif isinstance(request, MouseDragRequest):
        action = DragAction(
            action="drag",
            from_=request.from_,
            to=request.to,
            button=request.button,
            duration_ms=request.duration_ms,
            steps=request.steps,
            confidence=request.confidence,
        )
    elif isinstance(request, MouseScrollRequest):
        action = ScrollAction(
            action="scroll",
            target=request.target,
            direction=request.direction,
            amount=request.amount,
            confidence=request.confidence,
        )
    elif isinstance(request, KeyboardTypeRequest):
        action = TypeTextAction(
            action="type_text",
            target=request.target,
            text=request.text,
            interval_ms=request.interval_ms,
            replace=request.replace,
            confidence=request.confidence,
        )
    elif isinstance(request, KeyboardKeyPressRequest):
        action = KeyPressAction(
            action="key_press",
            target=request.target,
            key=request.key,
            presses=request.presses,
            interval_ms=request.interval_ms,
            confidence=request.confidence,
        )
    elif isinstance(request, KeyboardHotkeyRequest):
        action = HotkeyAction(
            action="hotkey",
            target=request.target,
            keys=list(request.keys),
            confidence=request.confidence,
        )
    elif isinstance(request, KeyboardKeyDownUpRequest):
        action = HoldKeyAction(
            action="hold_key",
            target=request.target,
            key=request.key,
            duration_ms=request.duration_ms,
            confidence=request.confidence,
        )
    else:  # pragma: no cover - closed request union guards this boundary
        raise TypeError("unsupported canonical adapter request")

    return ActionTransactionRequest(
        state_id=request.state_id,
        run_id=request.run_id,
        idempotency_key=request.idempotency_key,
        deadline_ms=request.deadline_ms,
        actions=[action],
        expect=request.expect,
    )


__all__ = ["canonical_action_transaction"]
