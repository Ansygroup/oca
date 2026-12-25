"""Reusable deterministic fault injection scripts."""

from __future__ import annotations

from dataclasses import dataclass
from enum import Enum


class FaultPoint(str, Enum):
    BEFORE_DISPATCH = "before_dispatch"
    AFTER_NATIVE_START = "after_native_start"
    AFTER_N_EVENTS = "after_n_events"
    BEFORE_RETURN = "before_return"
    DEADLINE_EXPIRY = "deadline_expiry"
    CANCELLATION = "cancellation"
    CLEANUP_FAILURE = "cleanup_failure"
    UNKNOWN_NATIVE_OUTCOME = "unknown_native_outcome"


class InjectedFault(RuntimeError):
    def __init__(self, point: FaultPoint) -> None:
        super().__init__(point.value)
        self.point = point


@dataclass(frozen=True)
class FaultScript:
    point: FaultPoint
    after_events: int | None = None

    def checkpoint(self, point: FaultPoint, emitted_events: int = 0) -> None:
        if point != self.point:
            return
        if point == FaultPoint.AFTER_N_EVENTS:
            if self.after_events is None:
                raise ValueError("after_n_events fault requires after_events")
            if emitted_events < self.after_events:
                return
        raise InjectedFault(point)
