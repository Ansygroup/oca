"""Transport-independent root discovery service methods."""

from __future__ import annotations

from urllib.parse import unquote

from computer_controller.contracts.adapters import AdapterEnumerateRootsResult
from computer_controller.contracts.protocols import Cancellation, RootRegistry
from computer_controller.contracts.roots import (
    RootDiscoveryBatch,
    RootListData,
    RootObservationUpdate,
    RootQuery,
)
from computer_controller.contracts.stores import RootLifecycle, RootRecord
from computer_controller.contracts.scalars import RootKind
from computer_controller.core.resource_keys import resource_class
from computer_controller.contracts.workers import AxEnumerateRootsResult


class RootDiscoveryServiceError(RuntimeError):
    """Base error exposed to later transport/coordinator adapters."""


class RootNotFoundError(RootDiscoveryServiceError):
    pass


class RootGoneError(RootDiscoveryServiceError):
    def __init__(self, record: RootRecord) -> None:
        super().__init__("root is no longer available for live work")
        self.record = record


def normalize_root_discovery(
    result: AdapterEnumerateRootsResult | AxEnumerateRootsResult,
    *,
    principal_hash: str,
    service_instance_id: str,
    provider: str,
    authoritative: bool,
    discovered_at: str,
) -> RootDiscoveryBatch:
    """Bind provider-native output without assigning public root identities."""

    return RootDiscoveryBatch(
        contract_version=1,
        principal_hash=principal_hash,
        service_instance_id=service_instance_id,
        provider=provider,
        provider_generation=result.provider_generation,
        authoritative=authoritative,
        discovered_at=discovered_at,
        descriptors=list(result.roots),
    )


class RootDiscoveryService:
    def __init__(
        self,
        registry: RootRegistry,
        service_instance_id: str,
        *,
        desktop_resource_key: str | None = None,
    ) -> None:
        self._registry = registry
        self._service_instance_id = service_instance_id
        if (
            desktop_resource_key is not None
            and resource_class(desktop_resource_key) != "desktop"
        ):
            raise ValueError("desktop binding requires a desktop resource key")
        self._desktop_identity = (
            unquote(desktop_resource_key.split(":", 1)[1])
            if desktop_resource_key is not None
            else None
        )

    @property
    def service_instance_id(self) -> str:
        return self._service_instance_id

    def reconcile_provider_result(
        self,
        result: AdapterEnumerateRootsResult | AxEnumerateRootsResult,
        *,
        principal_hash: str,
        provider: str,
        authoritative: bool,
        discovered_at: str,
        absolute_deadline_monotonic_ns: int,
        cancellation: Cancellation,
    ) -> tuple[RootRecord, ...]:
        if (
            isinstance(result, AdapterEnumerateRootsResult)
            and self._desktop_identity is not None
        ):
            # A whole-desktop capture and physical input must claim the same
            # scheduler resource. Native adapters also expose a display-local
            # desktop label, which is not the interactive session identity.
            result = result.model_copy(
                update={
                    "roots": [
                        root.model_copy(
                            update={"native_surface_identity": self._desktop_identity}
                        )
                        if root.kind == RootKind.DESKTOP
                        else root
                        for root in result.roots
                    ],
                }
            )
        discovery = normalize_root_discovery(
            result,
            principal_hash=principal_hash,
            service_instance_id=self._service_instance_id,
            provider=provider,
            authoritative=authoritative,
            discovered_at=discovered_at,
        )
        return self._registry.reconcile(
            discovery,
            absolute_deadline_monotonic_ns,
            cancellation,
        )

    def list_roots(
        self,
        query: RootQuery,
        *,
        principal_hash: str,
    ) -> RootListData:
        return self._registry.query(query, principal_hash)

    def cached_metadata(
        self,
        root_id: str,
        *,
        principal_hash: str,
    ) -> RootRecord:
        record = self._registry.lookup(root_id, principal_hash)
        if record is None:
            raise RootNotFoundError("root does not exist for this principal")
        return record

    def note_observed(
        self,
        root_id: str,
        *,
        principal_hash: str,
        observed_at: str,
    ) -> bool:
        return self._registry.note_observed(
            RootObservationUpdate(
                root_id=root_id,
                principal_hash=principal_hash,
                observed_at=observed_at,
            )
        )

    def require_live(
        self,
        root_id: str,
        *,
        principal_hash: str,
    ) -> RootRecord:
        record = self.cached_metadata(root_id, principal_hash=principal_hash)
        if record.lifecycle != RootLifecycle.ACTIVE:
            raise RootGoneError(record)
        return record

    def retire(
        self,
        root_id: str,
        *,
        principal_hash: str,
        absolute_deadline_monotonic_ns: int,
        cancellation: Cancellation,
    ) -> RootRecord:
        record = self._registry.retire(
            root_id,
            principal_hash,
            absolute_deadline_monotonic_ns,
            cancellation,
        )
        if record is None:
            raise RootNotFoundError("root does not exist for this principal")
        return record
