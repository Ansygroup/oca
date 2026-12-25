"""Manual clock and cancellation controls for deterministic tests."""

from __future__ import annotations

from datetime import datetime, timedelta, timezone
from threading import Lock

from .fakes import ControlSnapshot


class ManualClock:
    def __init__(
        self,
        monotonic_ns: int = 1_000_000_000,
        wall: datetime | None = None,
    ) -> None:
        self._monotonic_ns = monotonic_ns
        self._wall = wall or datetime(2026, 1, 1, tzinfo=timezone.utc)
        self._lock = Lock()
        self.calls: list[str] = []

    def monotonic_ns(self) -> int:
        with self._lock:
            self.calls.append("monotonic_ns")
            return self._monotonic_ns

    def wall_timestamp(self) -> str:
        with self._lock:
            self.calls.append("wall_timestamp")
            value = self._wall + timedelta(
                microseconds=(self._monotonic_ns - 1_000_000_000) / 1_000
            )
        return value.isoformat(timespec="milliseconds").replace("+00:00", "Z")

    def advance_ns(self, amount: int) -> None:
        if amount < 0:
            raise ValueError("manual clock cannot move backwards")
        with self._lock:
            self._monotonic_ns += amount

    def advance_ms(self, amount: int) -> None:
        self.advance_ns(amount * 1_000_000)

    def snapshot_for_recording(self) -> ControlSnapshot:
        with self._lock:
            return ControlSnapshot(
                kind="clock",
                type_name=type(self).__name__,
                monotonic_ns=self._monotonic_ns,
                wall_timestamp=self._wall.isoformat(
                    timespec="milliseconds"
                ).replace("+00:00", "Z"),
            )


class ManualCancellation:
    def __init__(
        self,
        cancellation_id: str = "cancel_synthetic",
        *,
        clock: ManualClock | None = None,
    ) -> None:
        self._cancellation_id = cancellation_id
        self._cancelled = False
        self._clock = clock
        self._lock = Lock()
        self.calls: list[tuple[str, int | None]] = []

    @property
    def cancellation_id(self) -> str:
        return self._cancellation_id

    def cancel(self) -> None:
        with self._lock:
            self._cancelled = True

    def is_cancelled(self) -> bool:
        with self._lock:
            self.calls.append(("is_cancelled", None))
            return self._cancelled

    def checkpoint(self, absolute_deadline_monotonic_ns: int) -> None:
        with self._lock:
            self.calls.append(("checkpoint", absolute_deadline_monotonic_ns))
            if self._cancelled:
                raise RuntimeError("operation cancelled")
            if (
                self._clock is not None
                and self._clock.monotonic_ns() >= absolute_deadline_monotonic_ns
            ):
                raise TimeoutError("absolute deadline exceeded")

    def snapshot_for_recording(self) -> ControlSnapshot:
        with self._lock:
            return ControlSnapshot(
                kind="cancellation",
                type_name=type(self).__name__,
                cancellation_id=self._cancellation_id,
                cancelled=self._cancelled,
            )
