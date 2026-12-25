"""Call-recording fakes that safely snapshot live protocol controls."""

from __future__ import annotations

import copy
from dataclasses import dataclass
from typing import Any, Mapping

from ..protocols import Cancellation, Clock
from .faults import FaultPoint, FaultScript


@dataclass(frozen=True)
class ControlSnapshot:
    kind: str
    type_name: str
    cancellation_id: str | None = None
    cancelled: bool | None = None
    monotonic_ns: int | None = None
    wall_timestamp: str | None = None


@dataclass(frozen=True)
class OpaqueArgumentSnapshot:
    type_name: str


def _snapshot_argument(value: Any) -> Any:
    snapshotter = getattr(value, "snapshot_for_recording", None)
    if callable(snapshotter):
        return snapshotter()
    if isinstance(value, Cancellation):
        return ControlSnapshot(
            kind="cancellation",
            type_name=type(value).__name__,
            cancellation_id=value.cancellation_id,
        )
    if isinstance(value, Clock):
        return ControlSnapshot(
            kind="clock",
            type_name=type(value).__name__,
        )
    if isinstance(value, tuple):
        return tuple(_snapshot_argument(item) for item in value)
    if isinstance(value, list):
        return [_snapshot_argument(item) for item in value]
    if isinstance(value, dict):
        return {
            copy.deepcopy(key): _snapshot_argument(item)
            for key, item in value.items()
        }
    try:
        return copy.deepcopy(value)
    except (TypeError, ValueError):
        return OpaqueArgumentSnapshot(type_name=type(value).__name__)


@dataclass(frozen=True)
class CallRecord:
    method: str
    args: tuple[Any, ...]
    kwargs: dict[str, Any]


@dataclass(frozen=True)
class ScriptedInvocation:
    """Response plus native-dispatch facts for one scripted fake call."""

    value: Any = None
    error: BaseException | None = None
    native_started: bool = False
    emitted_event_count: int = 0
    cleanup_required: bool = False


@dataclass(frozen=True)
class InvocationFacts:
    method: str
    native_started: bool
    emitted_event_count: int
    cleanup_required: bool
    returned_value: Any = None
    returned_error: BaseException | None = None


class RecordingFake:
    def __init__(
        self,
        *,
        faults: Mapping[str, FaultScript] | None = None,
        **responses: Any,
    ) -> None:
        self.calls: list[CallRecord] = []
        self.invocations: list[InvocationFacts] = []
        self.responses = dict(responses)
        self.faults = dict(faults or {})

    def fault_checkpoint(
        self,
        method: str,
        point: FaultPoint,
        *,
        emitted_events: int = 0,
    ) -> None:
        script = self.faults.get(method)
        if script is not None:
            script.checkpoint(point, emitted_events)

    def _invoke(self, method: str, *args: Any, **kwargs: Any) -> Any:
        self.fault_checkpoint(method, FaultPoint.BEFORE_DISPATCH)
        self._checkpoint_controls(args, kwargs)
        self.calls.append(
            CallRecord(
                method,
                _snapshot_argument(args),
                _snapshot_argument(kwargs),
            )
        )
        native_started = False
        emitted_event_count = 0
        cleanup_required = False
        response: Any = None
        try:
            response = self.responses.get(method)
            if isinstance(response, list):
                if not response:
                    raise AssertionError(
                        f"no scripted response remains for {method}"
                    )
                response = response.pop(0)
            if callable(response):
                response = response(*args, **kwargs)
            if isinstance(response, ScriptedInvocation):
                native_started = response.native_started
                emitted_event_count = response.emitted_event_count
                cleanup_required = response.cleanup_required
                scripted_error = response.error
                response = response.value
            else:
                scripted_error = (
                    response if isinstance(response, BaseException) else None
                )

            script = self.faults.get(method)
            if script is not None:
                native_started = native_started or script.point in {
                    FaultPoint.AFTER_NATIVE_START,
                    FaultPoint.AFTER_N_EVENTS,
                    FaultPoint.UNKNOWN_NATIVE_OUTCOME,
                    FaultPoint.CLEANUP_FAILURE,
                }
                if script.point == FaultPoint.AFTER_N_EVENTS:
                    emitted_event_count = max(
                        emitted_event_count,
                        script.after_events or 0,
                    )
                cleanup_required = (
                    cleanup_required
                    or script.point
                    in {
                        FaultPoint.AFTER_N_EVENTS,
                        FaultPoint.UNKNOWN_NATIVE_OUTCOME,
                        FaultPoint.CLEANUP_FAILURE,
                    }
                )

            self.fault_checkpoint(method, FaultPoint.DEADLINE_EXPIRY)
            self.fault_checkpoint(method, FaultPoint.CANCELLATION)
            if native_started:
                self.fault_checkpoint(method, FaultPoint.AFTER_NATIVE_START)
                self.fault_checkpoint(
                    method,
                    FaultPoint.AFTER_N_EVENTS,
                    emitted_events=emitted_event_count,
                )
                self.fault_checkpoint(
                    method,
                    FaultPoint.UNKNOWN_NATIVE_OUTCOME,
                )
            if cleanup_required:
                self.fault_checkpoint(method, FaultPoint.CLEANUP_FAILURE)
            if scripted_error is not None:
                raise scripted_error
            self.fault_checkpoint(method, FaultPoint.BEFORE_RETURN)
        except BaseException as exc:
            self.invocations.append(
                InvocationFacts(
                    method=method,
                    native_started=native_started,
                    emitted_event_count=emitted_event_count,
                    cleanup_required=cleanup_required,
                    returned_error=exc,
                )
            )
            raise

        copied_response = copy.deepcopy(response)
        self.invocations.append(
            InvocationFacts(
                method=method,
                native_started=native_started,
                emitted_event_count=emitted_event_count,
                cleanup_required=cleanup_required,
                returned_value=copied_response,
            )
        )
        return copied_response

    @staticmethod
    def _checkpoint_controls(
        args: tuple[Any, ...],
        kwargs: Mapping[str, Any],
    ) -> None:
        values = (*args, *kwargs.values())
        deadline = kwargs.get("absolute_deadline_monotonic_ns")
        if deadline is None:
            for value in values:
                candidate = getattr(
                    value,
                    "absolute_deadline_monotonic_ns",
                    None,
                )
                if candidate is not None:
                    deadline = candidate
                    break
        if deadline is None and any(
            hasattr(value, "cancellation_id") for value in values
        ):
            deadline = next(
                (
                    value
                    for value in values
                    if isinstance(value, int)
                    and not isinstance(value, bool)
                    and value >= 1
                ),
                None,
            )
        if deadline is None:
            return
        for value in values:
            checkpoint = getattr(value, "checkpoint", None)
            if callable(checkpoint) and hasattr(value, "cancellation_id"):
                checkpoint(deadline)


class RecordingRootRegistry(RecordingFake):
    def reconcile(self, discovery, absolute_deadline_monotonic_ns, cancellation):
        return self._invoke(
            "reconcile",
            discovery,
            absolute_deadline_monotonic_ns,
            cancellation,
        )

    def lookup(self, root_id, principal_hash):
        return self._invoke("lookup", root_id, principal_hash)

    def query(self, query, principal_hash):
        return self._invoke("query", query, principal_hash)

    def note_observed(self, update):
        return self._invoke("note_observed", update)

    def retire(
        self,
        root_id,
        principal_hash,
        absolute_deadline_monotonic_ns,
        cancellation,
    ):
        return self._invoke(
            "retire",
            root_id,
            principal_hash,
            absolute_deadline_monotonic_ns,
            cancellation,
        )

    def readiness(self):
        return self._invoke("readiness")


class _RecordingStateStore(RecordingFake):
    def get(self, request):
        return self._invoke("get", request)

    def put(self, request):
        return self._invoke("put", request)

    def put_relation(self, request):
        return self._invoke("put_relation", request)

    def hold_retention(self, request):
        return self._invoke("hold_retention", request)

    def release_retention(self, request):
        return self._invoke("release_retention", request)

    def evict(self, event):
        return self._invoke("evict", event)


class RecordingSemanticStateStore(_RecordingStateStore):
    pass


class RecordingVisualStateStore(_RecordingStateStore):
    pass


class RecordingResourceScheduler(RecordingFake):
    def register_resource(
        self,
        resource_key,
        lifecycle_id,
        principal_hash=None,
    ):
        return self._invoke(
            "register_resource",
            resource_key,
            lifecycle_id,
            principal_hash,
        )

    def retire_resource(self, resource_key, lifecycle_id):
        return self._invoke("retire_resource", resource_key, lifecycle_id)

    def suspend_resource(self, resource_key, lifecycle_id):
        return self._invoke("suspend_resource", resource_key, lifecycle_id)

    def inspect_resource_binding(self, resource_key, principal_hash):
        return self._invoke(
            "inspect_resource_binding",
            resource_key,
            principal_hash,
        )

    def acquire(self, request, cancellation):
        return self._invoke("acquire", request, cancellation)

    def advance_epoch(self, request):
        return self._invoke("advance_epoch", request)

    def ensure_epoch_advance(self, request):
        return self._invoke("ensure_epoch_advance", request)

    def release(self, release):
        return self._invoke("release", release)

    def cancel(self, cancellation):
        return self._invoke("cancel", cancellation)

    def acquire_physical_token(self, request, cancellation):
        return self._invoke("acquire_physical_token", request, cancellation)

    def release_physical_token(self, release):
        return self._invoke("release_physical_token", release)


class RecordingReconciler(RecordingFake):
    def reconcile(self, context, request):
        return self._invoke("reconcile", context, request)


class RecordingCoordinator(RecordingFake):
    def execute(self, plan, cancellation):
        return self._invoke("execute", plan, cancellation)


class RecordingIdempotencyStore(RecordingFake):
    def reserve(self, request):
        return self._invoke("reserve", request)

    def join(self, request):
        return self._invoke("join", request)

    def mark_running(self, update):
        return self._invoke("mark_running", update)

    def complete(self, update):
        return self._invoke("complete", update)

    def replay(self, reservation_id):
        return self._invoke("replay", reservation_id)

    def expire(self, request):
        return self._invoke("expire", request)


class RecordingVisualAdapter(RecordingFake):
    def capabilities(self):
        return self._invoke("capabilities")

    def capture(self, request):
        return self._invoke("capture", request)

    def get_screen_geometry(self, request):
        return self._invoke("get_screen_geometry", request)

    def get_system_cursor_position(self, request):
        return self._invoke("get_system_cursor_position", request)

    def preflight_visual(self, request):
        return self._invoke("preflight_visual", request)

    def enumerate_roots(self, request):
        return self._invoke("enumerate_roots", request)

    def observe_semantic(self, request):
        return self._invoke("observe_semantic", request)

    def resolve_semantic_target(self, request):
        return self._invoke("resolve_semantic_target", request)

    def dispatch_semantic(self, request):
        return self._invoke("dispatch_semantic", request)

    def dispatch_pointer(self, request):
        return self._invoke("dispatch_pointer", request)

    def dispatch_keyboard(self, request):
        return self._invoke("dispatch_keyboard", request)

    def read_dispatch_evidence(self, request):
        return self._invoke("read_dispatch_evidence", request)

    def manage_window(self, request):
        return self._invoke("manage_window", request)

    def release_held_input(self, request):
        return self._invoke("release_held_input", request)


class RecordingSemanticWorkerClient(RecordingFake):
    def send(self, request):
        return self._invoke("send", request)


class RecordingAuditSink(RecordingFake):
    def append(self, event):
        return self._invoke("append", event)


class RecordingCapabilityAggregator(RecordingFake):
    def readiness(self):
        return self._invoke("readiness")

    def semantic_capabilities(self):
        return self._invoke("semantic_capabilities")

    def visual_capabilities(self):
        return self._invoke("visual_capabilities")
