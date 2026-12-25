"""Transport-independent liveness and readiness assembly for P1-11."""

from __future__ import annotations

from collections.abc import Callable

from computer_controller.contracts.adapters import AdapterMethod
from computer_controller.contracts.health import (
    ComponentStatus,
    HealthComponent,
    LiveData,
    ReadyData,
)


class Phase1HealthService:
    def __init__(
        self,
        *,
        clock,
        service_instance_id: str,
        root_registry,
        visual_adapter,
        physical_authority,
        desktop_resource_key,
        input_backend_status,
        semantic_required: bool = False,
        semantic_probe: Callable[[], bool] | None = None,
    ) -> None:
        self._clock = clock
        self._service_instance_id = service_instance_id
        self._root_registry = root_registry
        self._visual_adapter = visual_adapter
        self._physical_authority = physical_authority
        self._desktop_resource_key = desktop_resource_key
        self._input_backend_status = input_backend_status
        self._semantic_required = semantic_required
        self._semantic_probe = semantic_probe
        self._started_monotonic_ns = clock.monotonic_ns()
        self._started_at = clock.wall_timestamp()

    def live(self) -> LiveData:
        return LiveData(
            status="live",
            service_instance_id=self._service_instance_id,
            started_at=self._started_at,
            process_uptime_ms=max(
                0,
                (self._clock.monotonic_ns() - self._started_monotonic_ns)
                // 1_000_000,
            ),
        )

    def ready(self) -> ReadyData:
        checked_at = self._clock.wall_timestamp()
        desktop_ready = self._desktop_resource_key() is not None
        visual_ready = False
        visual_input_ready = False
        visual_capabilities = None
        visual_failure = None
        if self._visual_adapter is not None:
            try:
                visual_capabilities = self._visual_adapter.capabilities()
            except RuntimeError:
                visual_ready = False
                visual_failure = "capability_probe_failed"
            else:
                methods = set(visual_capabilities.methods)
                visual_ready = _REQUIRED_VISUAL_METHODS <= methods
                visual_input_ready = _REQUIRED_VISUAL_INPUT_METHODS <= methods

        backend_ready = visual_input_ready

        authority = self._physical_authority.status()
        authority_ready = bool(authority["ready"])
        registry_component = self._root_registry.readiness()
        registry_ready = registry_component.status == ComponentStatus.READY
        semantic_ready = not self._semantic_required
        semantic_failure = None
        if self._semantic_required:
            if self._semantic_probe is None:
                semantic_failure = "semantic_probe_unconfigured"
            else:
                try:
                    semantic_ready = bool(self._semantic_probe())
                except RuntimeError:
                    semantic_failure = "semantic_probe_failed"
                if not semantic_ready and semantic_failure is None:
                    semantic_failure = "semantic_worker_unavailable"
        components = [
            _component("desktop_identity", desktop_ready, checked_at),
            _component("input_backend", backend_ready, checked_at),
            HealthComponent(
                name="physical_input",
                status=(
                    ComponentStatus.READY
                    if authority_ready
                    else ComponentStatus.DEGRADED
                ),
                checked_at=checked_at,
            ),
            registry_component,
        ]
        if self._semantic_required:
            components.append(
                HealthComponent(
                    name="semantic_worker",
                    status=(
                        ComponentStatus.READY
                        if semantic_ready
                        else ComponentStatus.UNAVAILABLE
                    ),
                    checked_at=checked_at,
                    **(
                        {
                            "code": semantic_failure,
                            "message": (
                                "No semantic worker completed the bounded "
                                "provider probe."
                            ),
                        }
                        if semantic_failure is not None
                        else {}
                    ),
                )
            )
        if self._visual_adapter is not None:
            unavailable_reason = visual_failure
            if visual_capabilities is not None:
                unavailable_reason = visual_capabilities.platform_details.get(
                    "unavailable_reason"
                )
            components.append(
                HealthComponent(
                    name="visual_adapter",
                    status=(
                        ComponentStatus.READY
                        if visual_ready
                        else ComponentStatus.UNAVAILABLE
                    ),
                    checked_at=checked_at,
                    **(
                        {
                            "code": str(unavailable_reason)[:64],
                            "message": (
                                "The platform visual adapter is unavailable."
                            ),
                        }
                        if unavailable_reason
                        else {}
                    ),
                )
            )
        ready = (
            desktop_ready
            and backend_ready
            and authority_ready
            and registry_ready
            and visual_ready
            and semantic_ready
        )
        return ReadyData(
            ready=ready,
            service_instance_id=self._service_instance_id,
            checked_at=checked_at,
            components=components,
            cleanup_unknown=bool(authority["cleanup_unknown"]),
        )


def _component(name: str, ready: bool, checked_at: str) -> HealthComponent:
    return HealthComponent(
        name=name,
        status=(
            ComponentStatus.READY if ready else ComponentStatus.UNAVAILABLE
        ),
        checked_at=checked_at,
    )


_REQUIRED_VISUAL_INPUT_METHODS = {
    AdapterMethod.DISPATCH_VISUAL_POINTER,
    AdapterMethod.DISPATCH_VISUAL_KEYBOARD,
    AdapterMethod.RELEASE_HELD_INPUT,
}
_REQUIRED_VISUAL_METHODS = {
    AdapterMethod.CAPTURE_VISUAL,
    AdapterMethod.GET_SCREEN_GEOMETRY,
    AdapterMethod.GET_SYSTEM_CURSOR_POSITION,
    AdapterMethod.ENUMERATE_ROOTS,
    AdapterMethod.PREFLIGHT_VISUAL,
    *_REQUIRED_VISUAL_INPUT_METHODS,
}


__all__ = ["Phase1HealthService"]
