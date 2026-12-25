"""Transport-independent P1-07 semantic observation and native action service."""

from __future__ import annotations

from collections.abc import Collection
from dataclasses import dataclass
from datetime import datetime, timedelta, timezone
from typing import Protocol

from computer_controller.contracts.actions import (
    ClickAction,
    CollapseAction,
    DecrementAction,
    ExpandAction,
    FocusAction,
    IncrementAction,
    InvokeAction,
    PressAction,
    ScrollAction,
    ScrollDirection,
    SelectAction,
    SetTextAction,
    SetValueAction,
)
from computer_controller.contracts.base import CONTRACT_VERSION, UNSET, UnsetType
from computer_controller.contracts.outcomes import (
    CleanupStatus,
    DispatchStatus,
    ExecutionFacts,
    ResourceEpochTransition,
    ScrollUnit,
)
from computer_controller.contracts.protocols import (
    Cancellation,
    Clock,
    ResourceScheduler,
)
from computer_controller.contracts.roots import RootCapability
from computer_controller.contracts.scalars import Lane, LeaseMode, MouseButton
from computer_controller.contracts.scheduler import (
    EpochAdvanceRequest,
    EpochDispatchState,
    EpochPolicy,
    LeaseRelease,
    LeaseRequest,
    ResourceClaim,
)
from computer_controller.contracts.states import (
    ExportSemanticObserveData,
    RetainedSemanticObserveData,
    SemanticActionName,
    SemanticExpandData,
    SemanticExpandRequest,
    SemanticInspectData,
    SemanticInspectRequest,
    SemanticObserveData,
    SemanticObserveRequest,
    SemanticReadTextData,
    SemanticReadTextRequest,
    SemanticSearchData,
    SemanticSearchRequest,
    SemanticView,
)
from computer_controller.contracts.stores import (
    NativeLookOwner,
    RootLifecycle,
    RootRecord,
    SemanticStateRecord,
    StateEvictionEvent,
    StateEvictionReason,
    StateStorePut,
)
from computer_controller.contracts.targets import SemanticRefTarget
from computer_controller.contracts.workers import (
    AxCommand,
    AxDispatchResult,
    AxDispatchSemanticPayload,
    AxObserveSemanticPayload,
    AxReleaseLookPayload,
    AxRequestEnvelope,
    AxResolveTargetPayload,
    AxResolveTargetResult,
    AxResponseEnvelope,
    AxSemanticTreeResult,
    AxWorkerError,
    NativeElementLocator,
    NativeRootLocator,
    SemanticDispatchAction,
)
from computer_controller.core.identities import OpaqueIdAuthority
from computer_controller.core.resource_lifecycle import root_resource_key
from computer_controller.core.scheduler import SchedulerLeaseError
from computer_controller.core.semantic import (
    CachedSemanticReader,
    ExactSemanticTarget,
    SemanticCapabilityError,
    SemanticNormalizationContext,
    SemanticNormalizer,
    SemanticReferenceError,
    SemanticStateUnavailable,
    semantic_state_summary,
)
from computer_controller.core.states import SemanticStateStore, estimate_state_bytes


class OwnedSemanticWorker(Protocol):
    slot_id: int

    @property
    def generation(self) -> int: ...

    def send(self, request: AxRequestEnvelope) -> AxResponseEnvelope: ...


class SemanticServiceError(RuntimeError):
    """Base class for semantic observation and dispatch failures."""


class SemanticActionUnsupported(SemanticServiceError):
    """The public action shape has no safe semantic-provider mapping."""

    def __init__(self, reason: str) -> None:
        super().__init__(reason)
        self.reason = reason


class SemanticObservationRefused(SemanticServiceError):
    """The root, request, or configured semantic limit refuses observation."""


class SemanticWorkerFailure(SemanticServiceError):
    def __init__(self, response: AxResponseEnvelope) -> None:
        if response.ok or isinstance(response.error, UnsetType):
            raise ValueError("worker failure requires a failed response")
        super().__init__(response.error.message)
        self.error: AxWorkerError = response.error
        self.native_call_started = response.native_call_started
        self.native_call_completed = response.native_call_completed


class SemanticDispatchFailure(SemanticServiceError):
    """A classified dispatch failure that preserves all known native facts."""

    def __init__(
        self,
        message: str,
        *,
        facts: ExecutionFacts,
        transitions: tuple[ResourceEpochTransition, ...] = (),
    ) -> None:
        super().__init__(message)
        self.facts = facts
        self.transitions = transitions


@dataclass(frozen=True)
class SemanticDispatchLease:
    """P1-09-owned write lease proof required by native semantic dispatch."""

    lease_id: str
    request_id: str
    resource_key: str
    base_resource_epoch: int
    resource_epoch: int


@dataclass(frozen=True)
class SemanticDispatchOutcome:
    result: AxDispatchResult
    facts: ExecutionFacts
    transitions: tuple[ResourceEpochTransition, ...]


class SemanticObservationService:
    """Join P1-03 roots, P1-04 state, P1-05 leases, and one AX worker."""

    def __init__(
        self,
        *,
        identities: OpaqueIdAuthority,
        clock: Clock,
        scheduler: ResourceScheduler,
        state_store: SemanticStateStore,
        worker: OwnedSemanticWorker,
        reader: CachedSemanticReader,
        state_ttl_ms: int,
        nodes_max: int,
        depth_max: int,
        outline_nodes_max: int,
        normalizer: SemanticNormalizer | None = None,
    ) -> None:
        if min(state_ttl_ms, nodes_max, depth_max, outline_nodes_max) < 1:
            raise ValueError("semantic service limits must be positive")
        self._identities = identities
        self._clock = clock
        self._scheduler = scheduler
        self._store = state_store
        self._worker = worker
        self._reader = reader
        self._state_ttl_ms = state_ttl_ms
        self._nodes_max = nodes_max
        self._depth_max = depth_max
        self._outline_nodes_max = min(outline_nodes_max, 200)
        self._normalizer = normalizer or SemanticNormalizer()

    def observe(
        self,
        request: SemanticObserveRequest,
        *,
        root: RootRecord,
        principal_hash: str,
        absolute_deadline_monotonic_ns: int,
        cancellation: Cancellation,
    ) -> SemanticObserveData:
        self._validate_observation(request, root, principal_hash)
        now_ns = self._clock.monotonic_ns()
        deadline_ns = min(
            absolute_deadline_monotonic_ns,
            now_ns + request.deadline_ms * 1_000_000,
        )
        cancellation.checkpoint(deadline_ns)
        resource_key = root_resource_key(root)
        request_id = self._identities.new_request_id()
        lease = self._scheduler.acquire(
            LeaseRequest(
                contract_version=CONTRACT_VERSION,
                request_id=request_id,
                principal_hash=principal_hash,
                claims=[
                    ResourceClaim(
                        resource_key=resource_key,
                        mode=LeaseMode.READ,
                        epoch_policy=EpochPolicy.IGNORE_FOR_READ,
                        mutation=False,
                    )
                ],
                absolute_deadline_monotonic_ns=deadline_ns,
                cancellation_id=cancellation.cancellation_id,
            ),
            cancellation,
        )
        epoch = next(
            item.epoch for item in lease.epochs if item.resource_key == resource_key
        )
        look_owner: NativeLookOwner | None = None
        transferred = False
        primary_failed = False
        try:
            generation = self._worker.generation
            response = self._send(
                command=AxCommand.OBSERVE_SEMANTIC,
                payload=AxObserveSemanticPayload(
                    root=_native_root_locator(root),
                    view=request.view,
                    query=request.query,
                    roles=list(request.roles),
                    states=list(request.states),
                    retain_look=request.retain,
                    max_nodes=request.max_nodes,
                    max_depth=request.max_depth,
                    name_limit=request.name_limit,
                    description_limit=request.description_limit,
                    value_limit=request.value_limit,
                    context_name_limit=request.context_name_limit,
                ),
                deadline_ns=deadline_ns,
                generation=generation,
                request_id=request_id,
            )
            tree = _successful_data(response, AxSemanticTreeResult)
            created_at = self._clock.wall_timestamp()
            context = SemanticNormalizationContext(
                state_id=self._identities.new_state_id(principal_hash),
                principal_hash=principal_hash,
                root=root,
                resource_key=resource_key,
                resource_epoch=epoch,
                worker_slot_id=self._worker.slot_id,
                worker_generation=generation,
                created_at=created_at,
                expires_at=_timestamp_after(created_at, self._state_ttl_ms),
                request=request,
                outline_nodes_max=self._outline_nodes_max,
            )
            look_owner = _look_owner(tree, context)
            if request.retain:
                record = self._normalizer.normalize(tree, context)
                self._store.put(
                    StateStorePut(
                        record=record,
                        native_release_on_eviction=record.native_look,
                    )
                )
                transferred = True
                return RetainedSemanticObserveData(
                    retained=True,
                    state=semantic_state_summary(record),
                )
            export = self._normalizer.export(tree, context)
            return ExportSemanticObserveData(retained=False, export=export)
        except BaseException:
            primary_failed = True
            raise
        finally:
            cleanup_error: BaseException | None = None
            try:
                if look_owner is not None and not transferred:
                    self.release_native_look(look_owner)
            except BaseException as exc:
                cleanup_error = exc
            try:
                self._scheduler.release(
                    LeaseRelease(
                        contract_version=CONTRACT_VERSION,
                        lease_id=lease.lease_id,
                        cleanup_status=CleanupStatus.NOT_NEEDED,
                        released_at_monotonic_ns=max(
                            1,
                            self._clock.monotonic_ns(),
                        ),
                    )
                )
            except BaseException as exc:
                if cleanup_error is None:
                    cleanup_error = exc
            if not primary_failed and cleanup_error is not None:
                raise cleanup_error

    def search(
        self,
        request: SemanticSearchRequest,
        *,
        principal_hash: str,
    ) -> SemanticSearchData:
        return self._reader.search(request, principal_hash=principal_hash)

    def expand(
        self,
        request: SemanticExpandRequest,
        *,
        principal_hash: str,
    ) -> SemanticExpandData:
        return self._reader.expand(request, principal_hash=principal_hash)

    def inspect(
        self,
        request: SemanticInspectRequest,
        *,
        principal_hash: str,
    ) -> SemanticInspectData:
        return self._reader.inspect(request, principal_hash=principal_hash)

    def read_text(
        self,
        request: SemanticReadTextRequest,
        *,
        principal_hash: str,
    ) -> SemanticReadTextData:
        return self._reader.read_text(request, principal_hash=principal_hash)

    def capture_successor(
        self,
        *,
        base_state: SemanticStateRecord,
        root: RootRecord,
        lease: SemanticDispatchLease,
        predecessor_state_id: str,
        principal_hash: str,
        absolute_deadline_monotonic_ns: int,
        cancellation: Cancellation,
        max_nodes: int | None = None,
    ) -> SemanticStateRecord:
        """Capture one retained semantic successor under P1-09's live lease."""

        if predecessor_state_id != base_state.header.state_id:
            raise SemanticObservationRefused(
                "semantic successor predecessor differs from the base state"
            )
        if lease.resource_key != base_state.header.resource_key:
            raise SemanticObservationRefused(
                "semantic successor lease does not own the base resource"
            )
        if lease.base_resource_epoch != base_state.header.resource_epoch:
            raise SemanticObservationRefused(
                "semantic successor lease does not match the base epoch"
            )
        self._validate_observation(
            base_state.collection_request,
            root,
            principal_hash,
        )
        cancellation.checkpoint(absolute_deadline_monotonic_ns)
        request = base_state.collection_request
        if max_nodes is not None:
            request = request.model_copy(
                update={"max_nodes": min(max_nodes, request.max_nodes)}
            )
        request_id = self._identities.new_request_id()
        generation = self._worker.generation
        look_owner: NativeLookOwner | None = None
        transferred = False
        try:
            response = self._send(
                command=AxCommand.OBSERVE_SEMANTIC,
                payload=AxObserveSemanticPayload(
                    root=_native_root_locator(root),
                    view=request.view,
                    query=request.query,
                    roles=list(request.roles),
                    states=list(request.states),
                    retain_look=True,
                    max_nodes=request.max_nodes,
                    max_depth=request.max_depth,
                    name_limit=request.name_limit,
                    description_limit=request.description_limit,
                    value_limit=request.value_limit,
                    context_name_limit=request.context_name_limit,
                ),
                deadline_ns=absolute_deadline_monotonic_ns,
                generation=generation,
                request_id=request_id,
            )
            tree = _successful_data(response, AxSemanticTreeResult)
            created_at = self._clock.wall_timestamp()
            normalization = SemanticNormalizationContext(
                state_id=self._identities.new_state_id(principal_hash),
                principal_hash=principal_hash,
                root=root,
                resource_key=lease.resource_key,
                resource_epoch=lease.resource_epoch,
                worker_slot_id=self._worker.slot_id,
                worker_generation=generation,
                created_at=created_at,
                expires_at=_timestamp_after(created_at, self._state_ttl_ms),
                request=request,
                outline_nodes_max=self._outline_nodes_max,
            )
            look_owner = _look_owner(tree, normalization)
            cancellation.checkpoint(absolute_deadline_monotonic_ns)
            record = self._normalizer.normalize(tree, normalization).model_copy(
                update={"predecessor_state_id": predecessor_state_id}
            )
            record = record.model_copy(
                update={"estimated_bytes": estimate_state_bytes(record)}
            )
            cancellation.checkpoint(absolute_deadline_monotonic_ns)
            self._store.put(
                StateStorePut(
                    record=record,
                    native_release_on_eviction=record.native_look,
                )
            )
            transferred = True
            try:
                cancellation.checkpoint(absolute_deadline_monotonic_ns)
            except BaseException:
                try:
                    self._store.evict(
                        StateEvictionEvent(
                            state_id=record.header.state_id,
                            lane=Lane.SEMANTIC,
                            reason=StateEvictionReason.EXPLICIT_CLEANUP,
                            media_artifact_ids=[],
                        )
                    )
                except BaseException as cleanup_exc:
                    if isinstance(cleanup_exc, (KeyboardInterrupt, SystemExit)):
                        raise
                    transferred = False
                    raise cleanup_exc
                raise
            return record
        finally:
            if look_owner is not None and not transferred:
                self.release_native_look(look_owner)

    def resolve_target(
        self,
        *,
        state_id: str,
        ref: str,
        required_action: SemanticActionName,
        principal_hash: str,
        absolute_deadline_monotonic_ns: int,
        cancellation: Cancellation,
    ) -> tuple[NativeLookOwner, NativeElementLocator]:
        cancellation.checkpoint(absolute_deadline_monotonic_ns)
        binding = self._reader.exact_target(
            state_id,
            ref,
            required_action,
            principal_hash=principal_hash,
        )
        return self._resolve_binding(
            binding,
            required_action=required_action,
            absolute_deadline_monotonic_ns=absolute_deadline_monotonic_ns,
        )

    def _resolve_binding(
        self,
        binding: ExactSemanticTarget,
        *,
        required_action: SemanticActionName,
        absolute_deadline_monotonic_ns: int,
    ) -> tuple[NativeLookOwner, NativeElementLocator]:
        owner = binding.owner
        locator = binding.element
        if owner.owner_slot_id != self._worker.slot_id:
            raise SemanticStateUnavailable("native_look_owner_slot_stale")
        if owner.owner_worker_generation != self._worker.generation:
            raise SemanticStateUnavailable("native_look_worker_generation_stale")
        response = self._send(
            command=AxCommand.RESOLVE_TARGET,
            payload=AxResolveTargetPayload(
                owner=owner,
                element=locator,
                required_action=required_action,
                allow_safe_reresolution=False,
            ),
            deadline_ns=absolute_deadline_monotonic_ns,
            generation=owner.owner_worker_generation,
        )
        result = _successful_data(response, AxResolveTargetResult)
        if (
            not result.resolved
            or result.reresolved
            or result.element != locator
        ):
            raise SemanticReferenceError(
                "worker did not resolve the exact state-scoped semantic target"
            )
        if required_action not in result.advertised_actions:
            raise SemanticCapabilityError(required_action)
        return owner, result.element

    def dispatch(
        self,
        *,
        state_id: str,
        action: SemanticDispatchAction,
        transaction_id: str,
        action_index: int,
        lease: SemanticDispatchLease,
        principal_hash: str,
        absolute_deadline_monotonic_ns: int,
        cancellation: Cancellation,
        provider: str = "semantic",
        retention_hold_id: str | None = None,
    ) -> AxDispatchResult:
        return self.dispatch_classified(
            state_id=state_id,
            action=action,
            transaction_id=transaction_id,
            action_index=action_index,
            lease=lease,
            principal_hash=principal_hash,
            absolute_deadline_monotonic_ns=absolute_deadline_monotonic_ns,
            cancellation=cancellation,
            provider=provider,
            retention_hold_id=retention_hold_id,
        ).result

    def dispatch_classified(
        self,
        *,
        state_id: str,
        action: SemanticDispatchAction,
        transaction_id: str,
        action_index: int,
        lease: SemanticDispatchLease,
        principal_hash: str,
        absolute_deadline_monotonic_ns: int,
        cancellation: Cancellation,
        provider: str = "semantic",
        retention_hold_id: str | None = None,
    ) -> SemanticDispatchOutcome:
        target = action.target
        if not isinstance(target, SemanticRefTarget):
            raise SemanticReferenceError("semantic dispatch requires a semantic ref")
        cancellation.checkpoint(absolute_deadline_monotonic_ns)
        binding = self._reader.action_target(
            state_id,
            target.ref,
            principal_hash=principal_hash,
            retention_hold_id=retention_hold_id,
        )
        required = semantic_action_name(action, binding.advertised_actions)
        if (
            lease.resource_key != binding.resource_key
            or lease.base_resource_epoch != binding.resource_epoch
            or lease.resource_epoch < lease.base_resource_epoch
        ):
            raise SemanticStateUnavailable("dispatch_lease_state_mismatch")
        owner, locator = self._resolve_binding(
            binding,
            required_action=required,
            absolute_deadline_monotonic_ns=absolute_deadline_monotonic_ns,
        )
        cancellation.checkpoint(absolute_deadline_monotonic_ns)
        try:
            response = self._send(
                command=AxCommand.DISPATCH_SEMANTIC,
                payload=AxDispatchSemanticPayload(
                    transaction_id=transaction_id,
                    action_index=action_index,
                    owner=owner,
                    element=locator,
                    action=action,
                ),
                deadline_ns=absolute_deadline_monotonic_ns,
                generation=owner.owner_worker_generation,
            )
        except BaseException as exc:
            if isinstance(exc, (KeyboardInterrupt, SystemExit)):
                raise
            explicitly_not_started = getattr(
                exc,
                "native_call_started",
                None,
            ) is False
            transitions = ()
            if not explicitly_not_started:
                transitions = self._advance_dispatch_epoch(
                    lease,
                    transaction_id=transaction_id,
                    action_index=action_index,
                    dispatch_state=EpochDispatchState.OUTCOME_UNCERTAIN,
                )
            raise SemanticDispatchFailure(
                "semantic worker transport failed during native dispatch",
                facts=_semantic_failure_facts(
                    provider=provider,
                    path=f"semantic_{required.value}",
                    native_call_started=(False if explicitly_not_started else None),
                    native_call_returned=None,
                    native_error_category=type(exc).__name__,
                ),
                transitions=transitions,
            ) from exc
        result = response.data if isinstance(response.data, AxDispatchResult) else None
        native_started = (
            response.native_call_started
            or response.native_call_completed
            or (
                result is not None
                and (
                    result.call_started
                    or result.call_returned
                    or result.provider_accepted is not None
                    or not isinstance(result.provider_readback, UnsetType)
                )
            )
        )
        transitions: tuple[ResourceEpochTransition, ...] = ()
        if native_started:
            transitions = self._advance_dispatch_epoch(
                lease,
                transaction_id=transaction_id,
                action_index=action_index,
                dispatch_state=(
                    EpochDispatchState.STARTED
                    if response.native_call_completed
                    else EpochDispatchState.OUTCOME_UNCERTAIN
                ),
            )
        if not response.ok:
            category = (
                response.error.code.value
                if not isinstance(response.error, UnsetType)
                else "worker_failure"
            )
            raise SemanticDispatchFailure(
                "semantic worker refused or failed native dispatch",
                facts=_semantic_failure_facts(
                    provider=provider,
                    path=f"semantic_{required.value}",
                    native_call_started=response.native_call_started,
                    native_call_returned=response.native_call_completed,
                    native_error_category=category,
                ),
                transitions=transitions,
            )
        if not isinstance(response.data, AxDispatchResult):
            raise SemanticDispatchFailure(
                "semantic worker returned an incompatible dispatch result",
                facts=_semantic_failure_facts(
                    provider=provider,
                    path=f"semantic_{required.value}",
                    native_call_started=response.native_call_started,
                    native_call_returned=response.native_call_completed,
                    native_error_category="incompatible_result",
                ),
                transitions=transitions,
            )
        result = response.data
        try:
            AxDispatchResult.model_validate(result.to_wire(), strict=False)
        except ValueError as exc:
            raise SemanticDispatchFailure(
                "worker returned contradictory native dispatch facts",
                facts=semantic_execution_facts(result, provider=provider),
                transitions=transitions,
            ) from exc
        if (
            result.call_started != response.native_call_started
            or result.call_returned != response.native_call_completed
        ):
            raise SemanticDispatchFailure(
                "worker dispatch facts disagree across envelope and result",
                facts=semantic_execution_facts(result, provider=provider),
                transitions=transitions,
            )
        expected_path = f"semantic_{required.value}"
        if (
            result.provider_operation != required
            or result.path_name != expected_path
        ):
            raise SemanticDispatchFailure(
                "worker dispatched a different semantic operation or path",
                facts=semantic_execution_facts(result, provider=provider),
                transitions=transitions,
            )
        return SemanticDispatchOutcome(
            result=result,
            facts=semantic_execution_facts(result, provider=provider),
            transitions=transitions,
        )

    def _advance_dispatch_epoch(
        self,
        lease: SemanticDispatchLease,
        *,
        transaction_id: str,
        action_index: int,
        dispatch_state: EpochDispatchState,
    ) -> tuple[ResourceEpochTransition, ...]:
        request = EpochAdvanceRequest(
            contract_version=CONTRACT_VERSION,
            lease_id=lease.lease_id,
            request_id=lease.request_id,
            transaction_id=transaction_id,
            action_index=action_index,
            resource_keys=[lease.resource_key],
            dispatch_state=dispatch_state,
            occurred_at_monotonic_ns=max(1, self._clock.monotonic_ns()),
        )
        advanced = self._scheduler.advance_epoch(request)
        transitions = tuple(advanced.transitions)
        if (
            len(transitions) != 1
            or transitions[0].resource_key != lease.resource_key
            or transitions[0].mode != LeaseMode.WRITE
            or transitions[0].before != lease.resource_epoch
            or transitions[0].after != lease.resource_epoch + 1
            or not transitions[0].mutation_dispatched
        ):
            raise SchedulerLeaseError(
                "scheduler returned an invalid semantic epoch transition"
            )
        return transitions

    def release_native_look(self, owner: NativeLookOwner) -> None:
        response = self._send(
            command=AxCommand.RELEASE_LOOK,
            payload=AxReleaseLookPayload(owner=owner),
            deadline_ns=max(
                1,
                self._clock.monotonic_ns() + 1_000_000_000,
            ),
            generation=owner.owner_worker_generation,
        )
        if not response.ok and not isinstance(response.error, UnsetType):
            if response.error.code.value == "generation_mismatch":
                return
            raise SemanticWorkerFailure(response)

    def _send(
        self,
        *,
        command: AxCommand,
        payload,
        deadline_ns: int,
        generation: int,
        request_id: str | None = None,
    ) -> AxResponseEnvelope:
        return self._worker.send(
            AxRequestEnvelope(
                contract_version=CONTRACT_VERSION,
                request_id=request_id or self._identities.new_request_id(),
                command=command,
                absolute_deadline_monotonic_ns=deadline_ns,
                worker_generation=generation,
                payload=payload,
            )
        )

    def _validate_observation(
        self,
        request: SemanticObserveRequest,
        root: RootRecord,
        principal_hash: str,
    ) -> None:
        if root.principal_hash != principal_hash:
            raise SemanticObservationRefused("root belongs to another principal")
        if root.service_instance_id != self._identities.service_instance_id:
            raise SemanticObservationRefused("root belongs to another service instance")
        if root.lifecycle != RootLifecycle.ACTIVE:
            raise SemanticObservationRefused("root is not active")
        if RootCapability.SEMANTIC_OBSERVE not in root.descriptor.capabilities:
            raise SemanticObservationRefused(
                "root does not advertise semantic observation"
            )
        if request.view == SemanticView.OSWORLD_XML:
            raise SemanticObservationRefused(
                "osworld_xml semantic view is not implemented in Phase 1"
            )
        if request.max_nodes > self._nodes_max:
            raise SemanticObservationRefused(
                "requested semantic node limit exceeds runtime configuration"
            )
        if request.max_depth > self._depth_max:
            raise SemanticObservationRefused(
                "requested semantic depth exceeds runtime configuration"
            )
        scope_root = getattr(request.scope, "root_id", None)
        if scope_root is not None and scope_root != root.descriptor.root_id:
            raise SemanticObservationRefused(
                "resolved root differs from the explicit observation scope"
            )


def semantic_execution_facts(
    result: AxDispatchResult,
    *,
    provider: str,
) -> ExecutionFacts:
    """Translate validated semantic worker facts without implying verification."""

    if not result.call_started:
        status = DispatchStatus.NOT_DISPATCHED
    elif not result.call_returned or result.provider_accepted is None:
        status = DispatchStatus.UNKNOWN
    elif result.provider_accepted:
        status = DispatchStatus.DISPATCHED
    else:
        status = DispatchStatus.NOT_DISPATCHED
    values: dict[str, object] = {
        "lane": Lane.SEMANTIC,
        "path": result.path_name,
        "provider": provider,
        "status": status,
        "native_call_started": result.call_started,
        "native_call_returned": result.call_returned,
        "provider_accepted": result.provider_accepted,
        "system_pointer_moved": False,
    }
    if not isinstance(result.provider_readback, UnsetType):
        values["provider_readback"] = result.provider_readback
    if not isinstance(result.native_error_category, UnsetType):
        values["native_error_category"] = result.native_error_category
    if result.provider_operation in {
        SemanticActionName.SCROLL_UP,
        SemanticActionName.SCROLL_DOWN,
        SemanticActionName.SCROLL_LEFT,
        SemanticActionName.SCROLL_RIGHT,
    }:
        values["scroll_unit"] = ScrollUnit.SEMANTIC_INCREMENT
    return ExecutionFacts(**values)


def _semantic_failure_facts(
    *,
    provider: str,
    path: str,
    native_call_started: bool | None,
    native_call_returned: bool | None,
    native_error_category: str,
) -> ExecutionFacts:
    status = (
        DispatchStatus.FAILED
        if native_call_started is False
        else DispatchStatus.UNKNOWN
    )
    return ExecutionFacts(
        lane=Lane.SEMANTIC,
        path=path,
        provider=provider,
        status=status,
        native_call_started=native_call_started,
        native_call_returned=native_call_returned,
        provider_accepted=None,
        native_error_category=native_error_category[:128],
        system_pointer_moved=False,
    )


def semantic_action_name(
    action: SemanticDispatchAction,
    advertised_actions: Collection[SemanticActionName],
) -> SemanticActionName:
    direct = {
        PressAction: SemanticActionName.PRESS,
        FocusAction: SemanticActionName.FOCUS,
        SetValueAction: SemanticActionName.SET_VALUE,
        SetTextAction: SemanticActionName.SET_TEXT,
        IncrementAction: SemanticActionName.INCREMENT,
        DecrementAction: SemanticActionName.DECREMENT,
        SelectAction: SemanticActionName.SELECT,
        ExpandAction: SemanticActionName.EXPAND,
        CollapseAction: SemanticActionName.COLLAPSE,
        InvokeAction: SemanticActionName.INVOKE,
    }
    required: SemanticActionName | None = None
    for action_type, name in direct.items():
        if isinstance(action, action_type):
            required = name
            break
    if required is None and isinstance(action, ClickAction):
        if action.count != 1:
            raise SemanticActionUnsupported(
                "semantic multi-click is unsupported; use count=1"
            )
        if action.button == MouseButton.MIDDLE:
            raise SemanticActionUnsupported("semantic middle-click is unsupported")
        if action.button == MouseButton.RIGHT:
            required = SemanticActionName.SHOW_MENU
        elif SemanticActionName.PRESS in advertised_actions:
            required = SemanticActionName.PRESS
        elif SemanticActionName.INVOKE in advertised_actions:
            required = SemanticActionName.INVOKE
        else:
            raise SemanticCapabilityError(
                SemanticActionName.PRESS,
                SemanticActionName.INVOKE,
            )
    if required is None and isinstance(action, ScrollAction):
        required = {
            ScrollDirection.UP: SemanticActionName.SCROLL_UP,
            ScrollDirection.DOWN: SemanticActionName.SCROLL_DOWN,
            ScrollDirection.LEFT: SemanticActionName.SCROLL_LEFT,
            ScrollDirection.RIGHT: SemanticActionName.SCROLL_RIGHT,
        }[action.direction]
    if required is None:
        raise SemanticServiceError("action has no Phase 1 semantic provider mapping")
    if required not in advertised_actions:
        raise SemanticCapabilityError(required)
    return required


def _native_root_locator(root: RootRecord) -> NativeRootLocator:
    return NativeRootLocator(
        provider=root.descriptor.provider,
        provider_generation=root.provider_generation,
        provider_identity=root.provider_identity,
        native_surface_identity=root.native_surface_identity,
        pid=root.descriptor.pid,
        process_generation=root.process_generation,
    )


def _look_owner(
    tree: AxSemanticTreeResult,
    context: SemanticNormalizationContext,
) -> NativeLookOwner | None:
    if isinstance(tree.look_id, UnsetType):
        return None
    return NativeLookOwner(
        look_id=tree.look_id,
        owner_slot_id=context.worker_slot_id,
        owner_worker_generation=context.worker_generation,
        provider_generation=context.root.provider_generation,
        root_id=context.root.descriptor.root_id,
        root_generation=context.root.descriptor.root_generation,
        resource_epoch=context.resource_epoch,
    )


def _successful_data(response: AxResponseEnvelope, expected_type):
    if not response.ok:
        raise SemanticWorkerFailure(response)
    if not isinstance(response.data, expected_type):
        raise SemanticServiceError("worker returned an incompatible result")
    return response.data


def _timestamp_after(timestamp: str, milliseconds: int) -> str:
    normalized = timestamp[:-1] + "+00:00" if timestamp.endswith("Z") else timestamp
    value = datetime.fromisoformat(normalized)
    if value.tzinfo is None:
        value = value.replace(tzinfo=timezone.utc)
    return (value + timedelta(milliseconds=milliseconds)).isoformat(
        timespec="milliseconds"
    ).replace("+00:00", "Z")


__all__ = [
    "OwnedSemanticWorker",
    "SemanticActionUnsupported",
    "SemanticObservationRefused",
    "SemanticObservationService",
    "SemanticDispatchLease",
    "SemanticDispatchFailure",
    "SemanticDispatchOutcome",
    "SemanticServiceError",
    "SemanticWorkerFailure",
    "semantic_action_name",
    "semantic_execution_facts",
]
