"""Authoritative root-lifecycle bindings for scheduler resources."""

from __future__ import annotations

from computer_controller.contracts.base import UnsetType
from computer_controller.contracts.protocols import ResourceScheduler
from computer_controller.contracts.scalars import RootKind
from computer_controller.contracts.stores import RootLifecycle, RootRecord
from computer_controller.core.resource_keys import (
    desktop_resource_key,
    display_resource_key,
    process_resource_key,
    window_resource_key,
)


def root_resource_key(record: RootRecord) -> str:
    """Derive the scheduler key from one authoritative native root record."""

    descriptor = record.descriptor
    if descriptor.kind == RootKind.DESKTOP:
        return desktop_resource_key(record.native_surface_identity)
    if descriptor.kind == RootKind.DISPLAY:
        return display_resource_key(record.native_surface_identity)
    if descriptor.kind == RootKind.APPLICATION:
        if isinstance(descriptor.pid, UnsetType) or isinstance(
            record.process_generation,
            UnsetType,
        ):
            raise ValueError("application roots require complete process identity")
        return process_resource_key(
            descriptor.provider,
            descriptor.pid,
            record.process_generation,
        )
    if descriptor.kind == RootKind.BROWSER_PAGE:
        raise ValueError("browser roots require Browser Use lifecycle registration")
    return window_resource_key(
        descriptor.provider,
        record.native_surface_identity,
        descriptor.root_generation,
    )


class RootSchedulerLifecycle:
    """Translate P1-03 root transitions into P1-05 scheduler bindings."""

    def __init__(self, scheduler: ResourceScheduler) -> None:
        self._scheduler = scheduler

    def __call__(self, record: RootRecord) -> None:
        key = root_resource_key(record)
        root_id = record.descriptor.root_id
        if record.lifecycle == RootLifecycle.ACTIVE:
            self._scheduler.register_resource(
                key,
                root_id,
                record.principal_hash,
            )
            return
        if record.lifecycle == RootLifecycle.RETIRING:
            self._scheduler.suspend_resource(key, root_id)
            return
        self._scheduler.retire_resource(key, root_id)


__all__ = ["RootSchedulerLifecycle", "root_resource_key"]
