"""Shared synthetic fixtures for P1-07 semantic provider conformance."""

from __future__ import annotations

from collections.abc import Sequence

from ..base import CONTRACT_VERSION, UNSET, UnsetType
from ..outcomes import CleanupStatus
from ..states import (
    ProtectedFieldState,
    SemanticActionName,
    SemanticFieldBoundedText4096,
    SemanticFieldBoundedText65536,
    SemanticFieldJsonSafeScalar,
)
from ..stores import NativeLookOwner
from ..workers import (
    AxCommand,
    AxDispatchResult,
    AxDispatchSemanticPayload,
    AxNormalizedNode,
    AxObserveSemanticPayload,
    AxProbeResult,
    AxReleaseLookPayload,
    AxReleaseLookResult,
    AxRequestEnvelope,
    AxResolveTargetPayload,
    AxResolveTargetResult,
    AxResponseEnvelope,
    AxSemanticTreeResult,
    AxShutdownResult,
    AxWorkerError,
    AxWorkerErrorCode,
    NativeElementLocator,
)


def semantic_text(value: str):
    return SemanticFieldBoundedText65536(
        status=ProtectedFieldState.PRESENT,
        value=value,
    )


def semantic_name(value: str):
    return SemanticFieldBoundedText4096(
        status=ProtectedFieldState.PRESENT,
        value=value,
    )


def build_ax_node(
    index: int,
    *,
    parent_index: int | None = None,
    child_indices: Sequence[int] = (),
    role: str = "button",
    name: str | None = None,
    text: str | None = None,
    value: object = UNSET,
    states: Sequence[str] = (),
    actions: Sequence[SemanticActionName] = (SemanticActionName.PRESS,),
    protected: bool = False,
) -> AxNormalizedNode:
    value_field = (
        SemanticFieldJsonSafeScalar(status=ProtectedFieldState.NOT_COLLECTED)
        if isinstance(value, UnsetType)
        else SemanticFieldJsonSafeScalar(
            status=ProtectedFieldState.PRESENT,
            value=value,
        )
    )
    return AxNormalizedNode(
        provider_node_identity=f"provider-node-{index}",
        native_element_token=f"native-token-{index}",
        parent_index=(parent_index if parent_index is not None else UNSET),
        role=role,
        name=(
            semantic_name(name if name is not None else f"Node {index}")
        ),
        description=SemanticFieldBoundedText65536(
            status=ProtectedFieldState.NOT_COLLECTED
        ),
        value=value_field,
        text=(
            semantic_text(text)
            if text is not None
            else SemanticFieldBoundedText65536(
                status=ProtectedFieldState.NOT_COLLECTED
            )
        ),
        states=list(states),
        actions=list(actions),
        child_indices=list(child_indices),
        protected=protected,
    )


def build_ax_tree(
    nodes: Sequence[AxNormalizedNode] | None = None,
    *,
    look_id: str = "look_synthetic_1",
) -> AxSemanticTreeResult:
    resolved = list(nodes) if nodes is not None else [build_ax_node(1)]
    roots = [
        index
        for index, node in enumerate(resolved)
        if isinstance(node.parent_index, UnsetType)
    ]
    return AxSemanticTreeResult(
        nodes=resolved,
        root_indices=roots,
        truncated=False,
        frontier_indices=[],
        look_id=look_id,
    )


class SyntheticSemanticWorkerClient:
    """Contract-only fake used by common and platform conformance suites."""

    slot_id = 0

    def __init__(
        self,
        generation: int = 1,
        tree: AxSemanticTreeResult | None = None,
    ) -> None:
        self.generation = generation
        self.tree = tree or build_ax_tree()
        self.requests: list[AxRequestEnvelope] = []
        self.released_looks: list[str] = []
        self._looks: dict[str, tuple[AxSemanticTreeResult, int]] = {}
        self.closed = False

    def send(self, request: AxRequestEnvelope) -> AxResponseEnvelope:
        if self.closed:
            raise RuntimeError("synthetic semantic worker is closed")
        self.requests.append(request)
        if request.worker_generation != self.generation:
            return self._error(
                request,
                AxWorkerErrorCode.GENERATION_MISMATCH,
                "generation_mismatch",
            )
        if request.command == AxCommand.PROBE:
            return self._success(
                request,
                AxProbeResult(
                    provider="synthetic",
                    ready=True,
                    capabilities=["observe_semantic", "dispatch_semantic"],
                ),
            )
        if request.command == AxCommand.OBSERVE_SEMANTIC:
            payload = request.payload
            assert isinstance(payload, AxObserveSemanticPayload)
            tree = self.tree
            if not payload.retain_look:
                tree = tree.model_copy(update={"look_id": UNSET})
            elif not isinstance(tree.look_id, UnsetType):
                self._looks[tree.look_id] = (
                    tree,
                    payload.root.provider_generation,
                )
            return self._success(request, tree)
        if request.command == AxCommand.RESOLVE_TARGET:
            payload = request.payload
            assert isinstance(payload, AxResolveTargetPayload)
            if self._owned_look(payload.owner) is None:
                return self._error(
                    request,
                    AxWorkerErrorCode.LOOK_NOT_FOUND,
                    "look_not_found",
                )
            node = self._resolved_node(payload.owner, payload.element)
            if node is None:
                return self._error(
                    request,
                    AxWorkerErrorCode.ELEMENT_NOT_FOUND,
                    "element_not_found",
                )
            if payload.required_action not in node.actions:
                return self._error(
                    request,
                    AxWorkerErrorCode.OPERATION_UNSUPPORTED,
                    "operation_unsupported",
                )
            return self._success(
                request,
                AxResolveTargetResult(
                    resolved=True,
                    element=payload.element,
                    advertised_actions=list(node.actions),
                    reresolved=False,
                ),
            )
        if request.command == AxCommand.DISPATCH_SEMANTIC:
            payload = request.payload
            assert isinstance(payload, AxDispatchSemanticPayload)
            if self._owned_look(payload.owner) is None:
                return self._error(
                    request,
                    AxWorkerErrorCode.LOOK_NOT_FOUND,
                    "look_not_found",
                )
            node = self._resolved_node(payload.owner, payload.element)
            if node is None:
                return self._error(
                    request,
                    AxWorkerErrorCode.ELEMENT_NOT_FOUND,
                    "element_not_found",
                )
            operation = _synthetic_action_name(payload, node.actions)
            if operation not in node.actions:
                return self._error(
                    request,
                    AxWorkerErrorCode.OPERATION_UNSUPPORTED,
                    "operation_unsupported",
                )
            return self._success(
                request,
                AxDispatchResult(
                    path_name=f"semantic_{operation.value}",
                    provider_operation=operation,
                    call_started=True,
                    call_returned=True,
                    provider_accepted=True,
                    provider_readback={"accepted": True},
                    cleanup_status=CleanupStatus.NOT_NEEDED,
                ),
                native_call_started=True,
                native_call_completed=True,
            )
        if request.command == AxCommand.RELEASE_LOOK:
            payload = request.payload
            assert isinstance(payload, AxReleaseLookPayload)
            owned = self._owned_look(payload.owner)
            already = owned is None
            if not already:
                self._looks.pop(payload.owner.look_id, None)
                self.released_looks.append(payload.owner.look_id)
            return self._success(
                request,
                AxReleaseLookResult(
                    released=not already,
                    already_absent=already,
                ),
            )
        if request.command == AxCommand.SHUTDOWN:
            return self._success(
                request,
                AxShutdownResult(acknowledged=True),
            )
        return self._error(
            request,
            AxWorkerErrorCode.OPERATION_UNSUPPORTED,
            "command_not_scripted",
        )

    def __call__(self, request: AxRequestEnvelope) -> AxResponseEnvelope:
        return self.send(request)

    def close(self) -> None:
        self.closed = True

    def _owned_look(
        self,
        owner: NativeLookOwner,
    ) -> tuple[AxSemanticTreeResult, int] | None:
        look = self._looks.get(owner.look_id)
        if look is None:
            return None
        _, provider_generation = look
        if (
            owner.owner_slot_id != self.slot_id
            or owner.owner_worker_generation != self.generation
            or owner.provider_generation != provider_generation
        ):
            return None
        return look

    def _resolved_node(
        self,
        owner: NativeLookOwner,
        element: NativeElementLocator,
    ) -> AxNormalizedNode | None:
        look = self._owned_look(owner)
        if look is None or element.look_id != owner.look_id:
            return None
        tree, _ = look
        return next(
            (
                node
                for node in tree.nodes
                if (
                    node.provider_node_identity
                    == element.provider_node_identity
                    and not isinstance(node.native_element_token, UnsetType)
                    and node.native_element_token
                    == element.native_element_token
                )
            ),
            None,
        )

    def _success(
        self,
        request: AxRequestEnvelope,
        data,
        *,
        native_call_started: bool = False,
        native_call_completed: bool = False,
    ) -> AxResponseEnvelope:
        return AxResponseEnvelope(
            contract_version=CONTRACT_VERSION,
            request_id=request.request_id,
            command=request.command,
            ok=True,
            worker_generation=self.generation,
            data=data,
            native_call_started=native_call_started,
            native_call_completed=native_call_completed,
        )

    def _error(
        self,
        request: AxRequestEnvelope,
        code: AxWorkerErrorCode,
        category: str,
    ) -> AxResponseEnvelope:
        return AxResponseEnvelope(
            contract_version=CONTRACT_VERSION,
            request_id=request.request_id,
            command=request.command,
            ok=False,
            worker_generation=self.generation,
            error=AxWorkerError(
                code=code,
                category=category,
                message="synthetic worker refusal",
                retryable=False,
                safe_details={},
            ),
            native_call_started=False,
            native_call_completed=False,
        )


def _synthetic_action_name(
    payload: AxDispatchSemanticPayload,
    advertised_actions: Sequence[SemanticActionName],
) -> SemanticActionName:
    action = payload.action
    mapping = {
        "scroll": {
            "up": SemanticActionName.SCROLL_UP,
            "down": SemanticActionName.SCROLL_DOWN,
            "left": SemanticActionName.SCROLL_LEFT,
            "right": SemanticActionName.SCROLL_RIGHT,
        },
    }
    if action.action == "click":
        if action.button.value == "right":
            return SemanticActionName.SHOW_MENU
        if SemanticActionName.PRESS in advertised_actions:
            return SemanticActionName.PRESS
        return SemanticActionName.INVOKE
    if action.action == "scroll":
        return mapping["scroll"][action.direction.value]
    return SemanticActionName(action.action)


def synthetic_semantic_handler_factory(
    generation: int,
) -> SyntheticSemanticWorkerClient:
    """Return a picklable child-process handler factory for transport tests."""

    return SyntheticSemanticWorkerClient(generation=generation)


__all__ = [
    "SyntheticSemanticWorkerClient",
    "build_ax_node",
    "build_ax_tree",
    "semantic_name",
    "semantic_text",
    "synthetic_semantic_handler_factory",
]
