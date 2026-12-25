"""Provider-neutral semantic normalization and cached progressive reads."""

from __future__ import annotations

import base64
import hashlib
import hmac
import json
import unicodedata
from collections.abc import Mapping, Sequence
from dataclasses import dataclass
from typing import Any

from computer_controller.contracts.base import UNSET, UnsetType
from computer_controller.contracts.scalars import ElementRef, Lane
from computer_controller.contracts.states import (
    InspectField,
    MatchedField,
    PageInfo,
    ProtectedFieldState,
    SemanticActionName,
    SemanticCounts,
    SemanticExpandData,
    SemanticExpandRequest,
    SemanticExportNode,
    SemanticExportSummary,
    SemanticFieldBoundedText4096,
    SemanticFieldBoundedText65536,
    SemanticFieldJsonSafeScalar,
    SemanticInspectData,
    SemanticInspectRequest,
    SemanticNode,
    SemanticObserveRequest,
    SemanticReadTextData,
    SemanticReadTextRequest,
    SemanticSearchData,
    SemanticSearchMatch,
    SemanticSearchRequest,
    SemanticStateSummary,
    SemanticTruncation,
    StateHeader,
)
from computer_controller.contracts.stores import (
    InternalSemanticNode,
    NativeLookOwner,
    ReferenceRecord,
    RootRecord,
    SemanticStateRecord,
    StateFound,
    StatePurpose,
    StateStoreGet,
)
from computer_controller.contracts.workers import (
    AxNormalizedNode,
    AxSemanticTreeResult,
    NativeElementLocator,
)
from computer_controller.core.states import SemanticStateStore, estimate_state_bytes


class SemanticPipelineError(RuntimeError):
    """Base class for deterministic P1-07 refusals."""


class SemanticTreeError(SemanticPipelineError):
    """A provider returned an invalid normalized tree."""


class SemanticStateUnavailable(SemanticPipelineError):
    def __init__(self, reason: str) -> None:
        super().__init__("semantic state is unavailable")
        self.reason = reason


class SemanticReferenceError(SemanticPipelineError):
    """A state-scoped reference is absent or cannot be used exactly."""


class SemanticCapabilityError(SemanticPipelineError):
    def __init__(
        self,
        action: SemanticActionName,
        *alternatives: SemanticActionName,
    ) -> None:
        actions = (action, *alternatives)
        if alternatives:
            names = ", ".join(candidate.value for candidate in actions)
            message = f"none of the semantic operations are advertised: {names}"
        else:
            message = f"semantic operation is not advertised: {action.value}"
        super().__init__(message)
        self.action = action
        self.actions = actions


class SemanticContinuationError(SemanticPipelineError):
    """A cursor is invalid or belongs to different request semantics."""


class SemanticLiveReadUnsupported(SemanticPipelineError):
    """Phase 1 cached reads cannot silently become native reads."""


@dataclass(frozen=True)
class SemanticNormalizationContext:
    state_id: str
    principal_hash: str
    root: RootRecord
    resource_key: str
    resource_epoch: int
    worker_slot_id: int
    worker_generation: int
    created_at: str
    expires_at: str
    request: SemanticObserveRequest
    outline_nodes_max: int = 200


@dataclass(frozen=True)
class ExactSemanticTarget:
    owner: NativeLookOwner
    element: NativeElementLocator
    resource_key: str
    resource_epoch: int
    advertised_actions: tuple[SemanticActionName, ...]


class SemanticNormalizer:
    """Validate a worker tree and publish one complete immutable state record."""

    def normalize(
        self,
        tree: AxSemanticTreeResult,
        context: SemanticNormalizationContext,
    ) -> SemanticStateRecord:
        if not context.request.retain:
            raise SemanticTreeError(
                "retained normalization requires retain=true"
            )
        nodes = list(tree.nodes)
        _validate_observation_bounds(nodes, context)
        parents, preorder = _validate_worker_topology(tree)
        refs = [f"@e{index + 1}" for index in range(len(nodes))]
        native_look = self._native_look(tree, context)
        internal = self._normalize_nodes(
            nodes,
            parents,
            refs,
            context,
        )
        outline = _folded_outline(
            internal,
            list(tree.root_indices),
            preorder,
            context.request,
            context.outline_nodes_max,
        )
        internal = _with_returned_children(internal, outline)
        references = {
            ref: ReferenceRecord(
                ref=ref,
                node_index=index,
                root_id=context.root.descriptor.root_id,
                root_generation=context.root.descriptor.root_generation,
                resource_epoch=context.resource_epoch,
                provider=context.root.descriptor.provider,
                owner_worker_generation=(
                    context.worker_generation
                    if native_look is not None
                    else UNSET
                ),
            )
            for index, ref in enumerate(refs)
        }
        truncation = SemanticTruncation(
            truncated=tree.truncated,
            reason=tree.truncation_reason,
            frontier_refs=[refs[index] for index in tree.frontier_indices],
        )
        filtered = _filtered_count(internal, context.request)
        record = SemanticStateRecord(
            contract_version=1,
            header=StateHeader(
                state_id=context.state_id,
                lane=Lane.SEMANTIC,
                root_id=context.root.descriptor.root_id,
                root_generation=context.root.descriptor.root_generation,
                resource_key=context.resource_key,
                resource_epoch=context.resource_epoch,
                created_at=context.created_at,
                expires_at=context.expires_at,
                service_instance_id=context.root.service_instance_id,
            ),
            principal_hash=context.principal_hash,
            provider=context.root.descriptor.provider,
            provider_generation=context.root.provider_generation,
            nodes=internal,
            root_node_indices=list(tree.root_indices),
            outline_node_indices=outline,
            references=references,
            native_look=native_look or UNSET,
            collection_request=context.request,
            counts=SemanticCounts(
                retained_nodes=len(internal),
                returned_nodes=len(outline),
                filtered_nodes=filtered,
                truncated_nodes=len(tree.frontier_indices),
            ),
            truncation=truncation,
            stabilization_from_predecessor={},
            estimated_bytes=0,
        )
        return record.model_copy(
            update={"estimated_bytes": estimate_state_bytes(record)}
        )

    def export(
        self,
        tree: AxSemanticTreeResult,
        context: SemanticNormalizationContext,
    ) -> SemanticExportSummary:
        if context.request.retain:
            raise SemanticTreeError("export normalization requires retain=false")
        nodes = list(tree.nodes)
        _validate_observation_bounds(nodes, context)
        parents, preorder = _validate_worker_topology(tree)
        refs = [f"@e{index + 1}" for index in range(len(nodes))]
        internal = self._normalize_nodes(nodes, parents, refs, context)
        outline = _folded_outline(
            internal,
            list(tree.root_indices),
            preorder,
            context.request,
            context.outline_nodes_max,
        )
        included = set(outline)
        exports = [
            SemanticExportNode(
                node_index=index,
                parent_index=(parents[index] if parents[index] is not None else UNSET),
                depth=internal[index].public.depth,
                role=internal[index].public.role,
                name=internal[index].public.name,
                description=internal[index].public.description,
                value=internal[index].public.value,
                text=internal[index].public.text,
                states=list(internal[index].public.states),
                actions=list(internal[index].public.actions),
                bounds=internal[index].public.bounds,
                child_count=internal[index].public.child_count,
                returned_child_indices=[
                    child
                    for child in internal[index].retained_child_indices
                    if child in included
                ][:200],
                protected=internal[index].public.protected,
            )
            for index in outline
        ]
        return SemanticExportSummary(
            observation_id=context.state_id,
            lane="semantic",
            root_id=context.root.descriptor.root_id,
            root_generation=context.root.descriptor.root_generation,
            created_at=context.created_at,
            view=context.request.view,
            outline=exports,
            counts=SemanticCounts(
                retained_nodes=len(internal),
                returned_nodes=len(outline),
                filtered_nodes=_filtered_count(internal, context.request),
                truncated_nodes=len(tree.frontier_indices),
            ),
            truncation=SemanticTruncation(
                truncated=tree.truncated,
                reason=tree.truncation_reason,
                # A non-retained export has no state-scoped references that a
                # caller can use for later expansion.
                frontier_refs=[],
            ),
            retained=False,
        )

    @staticmethod
    def _native_look(
        tree: AxSemanticTreeResult,
        context: SemanticNormalizationContext,
    ) -> NativeLookOwner | None:
        retain = context.request.retain
        has_look = not isinstance(tree.look_id, UnsetType)
        if retain and not has_look:
            raise SemanticTreeError("retained semantic state requires a native look")
        if not retain:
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

    @staticmethod
    def _normalize_nodes(
        nodes: list[AxNormalizedNode],
        parents: list[int | None],
        refs: list[str],
        context: SemanticNormalizationContext,
    ) -> list[InternalSemanticNode]:
        result: list[InternalSemanticNode] = []
        for index, node in enumerate(nodes):
            parent = parents[index]
            depth = _node_depth(index, parents)
            if depth > context.request.max_depth:
                raise SemanticTreeError(
                    "worker tree exceeds the requested semantic depth"
                )
            protected = node.protected
            public = SemanticNode(
                ref=refs[index],
                parent_ref=(refs[parent] if parent is not None else UNSET),
                depth=depth,
                role=node.role,
                name=_bounded_text_4096(node.name, context.request.name_limit),
                description=_bounded_text_65536(
                    node.description,
                    context.request.description_limit,
                ),
                value=_bounded_scalar(
                    node.value,
                    context.request.value_limit,
                    redact=protected,
                ),
                text=_bounded_text_65536(
                    node.text,
                    context.request.value_limit,
                    redact=protected,
                ),
                states=sorted(set(node.states)),
                actions=sorted(set(node.actions), key=lambda item: item.value),
                bounds=node.bounds,
                child_count=len(node.child_indices),
                returned_child_refs=[],
                has_retained_children=bool(node.child_indices),
                selected="selected" in node.states,
                focused="focused" in node.states,
                enabled="enabled" in node.states,
                visible="visible" in node.states,
                protected=protected,
            )
            fingerprint = hashlib.sha256(
                json.dumps(
                    {
                        "provider_node_identity": node.provider_node_identity,
                        "role": node.role,
                        "ancestry": [
                            nodes[item].provider_node_identity
                            for item in _ancestor_indices(index, parents)
                        ],
                    },
                    ensure_ascii=False,
                    sort_keys=True,
                    separators=(",", ":"),
                ).encode("utf-8")
            ).hexdigest()
            result.append(
                InternalSemanticNode(
                    public=public,
                    retained_name=node.name,
                    retained_description=node.description,
                    retained_value=_redacted_scalar(node.value, protected),
                    retained_text=_redacted_text(node.text, protected),
                    provider_node_identity=node.provider_node_identity,
                    native_element_token=node.native_element_token,
                    structural_fingerprint=fingerprint,
                    retained_child_indices=list(node.child_indices),
                )
            )
        return result


class SemanticCursorCodec:
    """Authenticate pagination position and all non-pagination semantics."""

    def __init__(self, key: bytes) -> None:
        if len(key) < 32:
            raise ValueError("semantic cursor key must contain at least 32 bytes")
        self._key = bytes(key)

    def encode(self, semantics: Mapping[str, Any], position: int) -> str:
        payload = json.dumps(
            {"v": 1, "semantics": semantics, "position": position},
            ensure_ascii=False,
            allow_nan=False,
            sort_keys=True,
            separators=(",", ":"),
        ).encode("utf-8")
        encoded = _b64url(payload)
        tag = _b64url(hmac.new(self._key, payload, hashlib.sha256).digest())
        cursor = f"v1.{encoded}.{tag}"
        if len(cursor) > 4_096:
            raise SemanticContinuationError("semantic cursor exceeds its contract")
        return cursor

    def decode(self, cursor: str, semantics: Mapping[str, Any]) -> int:
        try:
            version, encoded, tag = cursor.split(".", 2)
            payload = _b64url_decode(encoded)
            supplied = _b64url_decode(tag)
        except (ValueError, UnicodeError) as exc:
            raise SemanticContinuationError("semantic cursor is malformed") from exc
        expected = hmac.new(self._key, payload, hashlib.sha256).digest()
        if version != "v1" or not hmac.compare_digest(supplied, expected):
            raise SemanticContinuationError("semantic cursor authentication failed")
        try:
            data = json.loads(payload)
        except (json.JSONDecodeError, UnicodeDecodeError) as exc:
            raise SemanticContinuationError("semantic cursor is malformed") from exc
        if (
            not isinstance(data, dict)
            or data.get("v") != 1
            or data.get("semantics") != semantics
            or not isinstance(data.get("position"), int)
            or isinstance(data.get("position"), bool)
            or data["position"] < 0
        ):
            raise SemanticContinuationError("semantic cursor does not match request")
        return data["position"]


class CachedSemanticReader:
    """Serve progressive operations from one retained immutable state."""

    def __init__(
        self,
        store: SemanticStateStore,
        cursor_codec: SemanticCursorCodec,
        service_instance_id: str,
    ) -> None:
        self._store = store
        self._cursors = cursor_codec
        self._service_instance_id = service_instance_id

    def search(
        self,
        request: SemanticSearchRequest,
        *,
        principal_hash: str,
    ) -> SemanticSearchData:
        record = self._record(request.state_id, principal_hash, StatePurpose.READ)
        semantics = {
            "operation": "search",
            "ranking_version": 1,
            "service_instance_id": self._service_instance_id,
            "principal_hash": principal_hash,
            "state_id": request.state_id,
            "query": _normalized_text(request.query),
            "roles": sorted(request.roles),
            "states": sorted(request.states),
        }
        position = self._cursor_position(request.cursor, semantics)
        matches = _search_matches(record, request)
        page_matches = matches[position : position + request.limit]
        next_position = position + len(page_matches)
        complete = next_position >= len(matches)
        return SemanticSearchData(
            state_id=request.state_id,
            matches=page_matches,
            page=PageInfo(
                next_cursor=(
                    UNSET
                    if complete
                    else self._cursors.encode(semantics, next_position)
                ),
                complete=complete,
            ),
        )

    def expand(
        self,
        request: SemanticExpandRequest,
        *,
        principal_hash: str,
    ) -> SemanticExpandData:
        if request.refresh:
            raise SemanticLiveReadUnsupported(
                "live semantic expansion is unavailable in Phase 1"
            )
        record = self._record(request.state_id, principal_hash, StatePurpose.READ)
        root_index = _reference_index(record, request.ref)
        semantics = {
            "operation": "expand",
            "service_instance_id": self._service_instance_id,
            "principal_hash": principal_hash,
            "state_id": request.state_id,
            "ref": request.ref,
            "depth": request.depth,
        }
        position = self._cursor_position(request.cursor, semantics)
        descendants = _descendant_indices(record, root_index, request.depth)
        page_indices = descendants[position : position + request.max_nodes]
        next_position = position + len(page_indices)
        complete = next_position >= len(descendants)
        included = set(page_indices)
        nodes = [
            _page_node(record, index, included)
            for index in page_indices
        ]
        return SemanticExpandData(
            base_state_id=request.state_id,
            result_state_id=request.state_id,
            root_ref=request.ref,
            nodes=nodes,
            page=PageInfo(
                next_cursor=(
                    UNSET
                    if complete
                    else self._cursors.encode(semantics, next_position)
                ),
                complete=complete,
            ),
            refreshed=False,
        )

    def inspect(
        self,
        request: SemanticInspectRequest,
        *,
        principal_hash: str,
    ) -> SemanticInspectData:
        if request.refresh:
            raise SemanticLiveReadUnsupported(
                "live semantic inspection is unavailable in Phase 1"
            )
        record = self._record(request.state_id, principal_hash, StatePurpose.READ)
        index = _reference_index(record, request.ref)
        node = record.nodes[index]
        fields = set(request.fields)
        return SemanticInspectData(
            base_state_id=request.state_id,
            result_state_id=request.state_id,
            node=_inspected_node(node, fields),
            field_status={
                field.value: _inspect_status(node, field)
                for field in request.fields
            },
            refreshed=False,
        )

    def read_text(
        self,
        request: SemanticReadTextRequest,
        *,
        principal_hash: str,
    ) -> SemanticReadTextData:
        if request.source == "live":
            raise SemanticLiveReadUnsupported(
                "live semantic text reads are unavailable in Phase 1"
            )
        record = self._record(request.state_id, principal_hash, StatePurpose.READ)
        index = _reference_index(record, request.ref)
        field = record.nodes[index].retained_text
        if field.status != ProtectedFieldState.PRESENT:
            if request.offset != 0:
                raise SemanticReferenceError(
                    "non-present semantic text cannot be read from a nonzero offset"
                )
            page = SemanticFieldBoundedText65536(status=field.status)
            next_offset = 0
            complete = True
        else:
            value = field.value
            if request.offset > len(value):
                raise SemanticReferenceError("semantic text offset is out of range")
            end = min(len(value), request.offset + request.length)
            page = SemanticFieldBoundedText65536(
                status=ProtectedFieldState.PRESENT,
                value=value[request.offset:end],
            )
            next_offset = end
            complete = end == len(value)
        return SemanticReadTextData(
            base_state_id=request.state_id,
            result_state_id=request.state_id,
            ref=request.ref,
            text=page,
            offset=request.offset,
            next_offset=next_offset,
            complete=complete,
            source="snapshot",
        )

    def exact_locator(
        self,
        state_id: str,
        ref: ElementRef,
        required_action: SemanticActionName,
        *,
        principal_hash: str,
    ) -> tuple[NativeLookOwner, NativeElementLocator]:
        binding = self.exact_target(
            state_id,
            ref,
            required_action,
            principal_hash=principal_hash,
        )
        return binding.owner, binding.element

    def exact_target(
        self,
        state_id: str,
        ref: ElementRef,
        required_action: SemanticActionName,
        *,
        principal_hash: str,
    ) -> ExactSemanticTarget:
        binding = self.action_target(
            state_id,
            ref,
            principal_hash=principal_hash,
        )
        if required_action not in binding.advertised_actions:
            raise SemanticCapabilityError(required_action)
        return binding

    def action_target(
        self,
        state_id: str,
        ref: ElementRef,
        *,
        principal_hash: str,
        retention_hold_id: str | None = None,
    ) -> ExactSemanticTarget:
        record = self._record(
            state_id,
            principal_hash,
            StatePurpose.ACTION,
            retention_hold_id=retention_hold_id,
        )
        index = _reference_index(record, ref)
        node = record.nodes[index]
        if isinstance(record.native_look, UnsetType):
            raise SemanticReferenceError("semantic state has no native look")
        if isinstance(node.native_element_token, UnsetType):
            raise SemanticReferenceError("semantic reference has no native locator")
        return ExactSemanticTarget(
            owner=record.native_look,
            element=NativeElementLocator(
                look_id=record.native_look.look_id,
                native_element_token=node.native_element_token,
                provider_node_identity=node.provider_node_identity,
            ),
            resource_key=record.header.resource_key,
            resource_epoch=record.header.resource_epoch,
            advertised_actions=tuple(node.public.actions),
        )

    def _record(
        self,
        state_id: str,
        principal_hash: str,
        purpose: StatePurpose,
        *,
        retention_hold_id: str | None = None,
    ) -> SemanticStateRecord:
        request_values: dict[str, object] = {
            "state_id": state_id,
            "principal_hash": principal_hash,
            "purpose": purpose,
        }
        if retention_hold_id is not None:
            request_values["retention_hold_id"] = retention_hold_id
        result = self._store.get(
            StateStoreGet(**request_values)
        )
        if not isinstance(result, StateFound):
            raise SemanticStateUnavailable(result.reason.value)
        if not isinstance(result.record, SemanticStateRecord) or not result.readable:
            raise SemanticStateUnavailable("wrong_lane")
        if purpose == StatePurpose.ACTION and not result.actionable:
            reason = (
                result.invalidation_reasons[0]
                if result.invalidation_reasons
                else "not_actionable"
            )
            raise SemanticStateUnavailable(reason)
        return result.record

    def _cursor_position(
        self,
        cursor: str | UnsetType,
        semantics: Mapping[str, Any],
    ) -> int:
        if isinstance(cursor, UnsetType):
            return 0
        return self._cursors.decode(cursor, semantics)


def _validate_worker_topology(
    tree: AxSemanticTreeResult,
) -> tuple[list[int | None], list[int]]:
    nodes = list(tree.nodes)
    count = len(nodes)
    roots = list(tree.root_indices)
    has_reason = not isinstance(tree.truncation_reason, UnsetType)
    if tree.truncated != has_reason:
        raise SemanticTreeError(
            "worker truncation status and reason must be supplied together"
        )
    if not tree.truncated and tree.frontier_indices:
        raise SemanticTreeError(
            "non-truncated worker trees cannot contain a frontier"
        )
    if len(set(tree.frontier_indices)) != len(tree.frontier_indices):
        raise SemanticTreeError("worker frontier indices must be unique")
    if len(set(roots)) != len(roots):
        raise SemanticTreeError("worker root indices must be unique")
    if any(index >= count for index in (*roots, *tree.frontier_indices)):
        raise SemanticTreeError("worker tree index is out of range")
    identities = [node.provider_node_identity for node in nodes]
    if len(set(identities)) != len(identities):
        raise SemanticTreeError("provider node identities must be unique")
    tokens = [
        node.native_element_token
        for node in nodes
        if not isinstance(node.native_element_token, UnsetType)
    ]
    if len(set(tokens)) != len(tokens):
        raise SemanticTreeError("native element tokens must be unique within a look")

    declared_parents = [
        None if isinstance(node.parent_index, UnsetType) else node.parent_index
        for node in nodes
    ]
    parents: list[int | None] = [None] * count
    for index, node in enumerate(nodes):
        if len(set(node.child_indices)) != len(node.child_indices):
            raise SemanticTreeError("worker child indices must be unique")
        declared_parent = declared_parents[index]
        if declared_parent is not None:
            if declared_parent >= count or declared_parent == index:
                raise SemanticTreeError("worker parent index is invalid")
        for child in node.child_indices:
            if child >= count or child == index:
                raise SemanticTreeError("worker child index is invalid")
            if parents[child] is not None and parents[child] != index:
                raise SemanticTreeError("worker node has multiple parents")
            parents[child] = index

    for index, declared in enumerate(declared_parents):
        if declared != parents[index]:
            raise SemanticTreeError("worker parent and child links disagree")
    actual_roots = {index for index, parent in enumerate(parents) if parent is None}
    if set(roots) != actual_roots:
        raise SemanticTreeError("worker roots disagree with parent relationships")

    preorder: list[int] = []
    active: set[int] = set()
    visited: set[int] = set()

    def visit(index: int) -> None:
        if index in active:
            raise SemanticTreeError("worker tree contains a cycle")
        if index in visited:
            raise SemanticTreeError("worker node is reachable more than once")
        active.add(index)
        visited.add(index)
        preorder.append(index)
        for child in nodes[index].child_indices:
            visit(child)
        active.remove(index)

    for root in roots:
        visit(root)
    if len(visited) != count:
        raise SemanticTreeError("worker tree contains unreachable nodes")
    return parents, preorder


def _validate_observation_bounds(
    nodes: Sequence[AxNormalizedNode],
    context: SemanticNormalizationContext,
) -> None:
    if len(nodes) > context.request.max_nodes:
        raise SemanticTreeError(
            "worker tree exceeds the requested semantic node limit"
        )
    if not 1 <= context.outline_nodes_max <= 200:
        raise SemanticTreeError("folded outline limit must be between 1 and 200")


def semantic_state_summary(record: SemanticStateRecord) -> SemanticStateSummary:
    return SemanticStateSummary(
        header=record.header,
        view=record.collection_request.view,
        outline=[record.nodes[index].public for index in record.outline_node_indices],
        counts=record.counts,
        truncation=record.truncation,
        retained=True,
        predecessor_state_id=record.predecessor_state_id,
    )


def _node_depth(index: int, parents: Sequence[int | None]) -> int:
    depth = 0
    parent = parents[index]
    while parent is not None:
        depth += 1
        if depth > 100:
            raise SemanticTreeError("worker tree exceeds semantic depth limit")
        parent = parents[parent]
    return depth


def _ancestor_indices(
    index: int,
    parents: Sequence[int | None],
) -> list[int]:
    result: list[int] = []
    parent = parents[index]
    while parent is not None:
        result.append(parent)
        parent = parents[parent]
    result.reverse()
    return result


def _bounded_text_4096(field, limit: int, *, redact: bool = False):
    return _bounded_text(field, limit, SemanticFieldBoundedText4096, redact)


def _bounded_text_65536(field, limit: int, *, redact: bool = False):
    return _bounded_text(field, limit, SemanticFieldBoundedText65536, redact)


def _bounded_text(field, limit: int, field_type, redact: bool):
    if redact:
        return field_type(status=ProtectedFieldState.REDACTED)
    if field.status != ProtectedFieldState.PRESENT:
        return field_type(status=field.status)
    value = field.value
    upstream_truncated = field.truncated is True
    truncated = upstream_truncated or len(value) > limit
    original_length = (
        field.original_length
        if upstream_truncated and not isinstance(field.original_length, UnsetType)
        else len(value)
    )
    return field_type(
        status=ProtectedFieldState.PRESENT,
        value=value[:limit],
        truncated=(True if truncated else UNSET),
        original_length=(original_length if truncated else UNSET),
    )


def _bounded_scalar(field, limit: int, *, redact: bool):
    if redact:
        return SemanticFieldJsonSafeScalar(status=ProtectedFieldState.REDACTED)
    if field.status != ProtectedFieldState.PRESENT:
        return SemanticFieldJsonSafeScalar(status=field.status)
    value = field.value
    if isinstance(value, str):
        upstream_truncated = field.truncated is True
        truncated = upstream_truncated or len(value) > limit
        original_length = (
            field.original_length
            if upstream_truncated and not isinstance(field.original_length, UnsetType)
            else len(value)
        )
        return SemanticFieldJsonSafeScalar(
            status=ProtectedFieldState.PRESENT,
            value=value[:limit],
            truncated=(True if truncated else UNSET),
            original_length=(original_length if truncated else UNSET),
        )
    return SemanticFieldJsonSafeScalar(
        status=ProtectedFieldState.PRESENT,
        value=value,
    )


def _redacted_text(field, protected: bool):
    if protected:
        return SemanticFieldBoundedText65536(
            status=ProtectedFieldState.REDACTED
        )
    return field


def _redacted_scalar(field, protected: bool):
    if protected:
        return SemanticFieldJsonSafeScalar(
            status=ProtectedFieldState.REDACTED
        )
    return field


def _folded_outline(
    nodes: Sequence[InternalSemanticNode],
    roots: list[int],
    preorder: list[int],
    request: SemanticObserveRequest,
    maximum: int,
) -> list[int]:
    if maximum < 1:
        raise ValueError("outline_nodes_max must be positive")
    parents = {
        index: (
            None
            if isinstance(node.public.parent_ref, UnsetType)
            else _ref_number(node.public.parent_ref) - 1
        )
        for index, node in enumerate(nodes)
    }
    filters_active = not (
        isinstance(request.query, UnsetType)
        and not request.roles
        and not request.states
    )
    candidate_indices = (
        [
            index
            for index, node in enumerate(nodes)
            if _node_matches_filters(node, request)
        ]
        if filters_active
        else list(range(len(nodes)))
    )
    candidates = sorted(
        candidate_indices,
        key=lambda index: (-_outline_score(nodes[index], request), index),
    )
    selected: set[int] = set()
    if not filters_active:
        for root in roots:
            if len(selected) < maximum:
                selected.add(root)
    for index in candidates:
        chain = [index]
        parent = parents[index]
        while parent is not None:
            chain.append(parent)
            parent = parents[parent]
        missing = [item for item in reversed(chain) if item not in selected]
        if len(selected) + len(missing) <= maximum:
            selected.update(missing)
        if len(selected) >= maximum:
            break
    return [index for index in preorder if index in selected]


def _outline_score(
    internal: InternalSemanticNode,
    request: SemanticObserveRequest,
) -> int:
    node = internal.public
    score = 0
    if _node_matches_filters(internal, request):
        score += 1_000
    if node.focused is True:
        score += 900
    if node.selected is True:
        score += 850
    if node.role in {"alert", "dialog", "menu", "sheet"}:
        score += 800
    if node.actions:
        score += 700
    if node.name.status == ProtectedFieldState.PRESENT and node.name.value:
        score += 500
    if isinstance(node.parent_ref, UnsetType):
        score += 400
    return score


def _with_returned_children(
    nodes: list[InternalSemanticNode],
    outline: list[int],
) -> list[InternalSemanticNode]:
    included = set(outline)
    result: list[InternalSemanticNode] = []
    for index, node in enumerate(nodes):
        public = node.public
        returned = [
            nodes[child].public.ref
            for child in node.retained_child_indices
            if child in included
        ][:200]
        result.append(
            InternalSemanticNode(
                public=_copy_node(public, returned_child_refs=returned),
                retained_name=node.retained_name,
                retained_description=node.retained_description,
                retained_value=node.retained_value,
                retained_text=node.retained_text,
                provider_node_identity=node.provider_node_identity,
                native_element_token=node.native_element_token,
                structural_fingerprint=node.structural_fingerprint,
                retained_child_indices=list(node.retained_child_indices),
            )
        )
    return result


def _copy_node(node: SemanticNode, **updates: Any) -> SemanticNode:
    return node.model_copy(update=updates)


def _filtered_count(
    nodes: Sequence[InternalSemanticNode],
    request: SemanticObserveRequest,
) -> int:
    if (
        isinstance(request.query, UnsetType)
        and not request.roles
        and not request.states
    ):
        return 0
    return sum(not _node_matches_filters(node, request) for node in nodes)


def _node_matches_filters(
    internal: InternalSemanticNode,
    request: SemanticObserveRequest,
) -> bool:
    node = internal.public
    if request.roles and node.role not in request.roles:
        return False
    if request.states and not set(request.states).issubset(node.states):
        return False
    if isinstance(request.query, UnsetType):
        return True
    query = _normalized_text(request.query)
    return any(query in value for _, value in _internal_searchable_fields(internal))


def _search_matches(
    record: SemanticStateRecord,
    request: SemanticSearchRequest,
) -> list[SemanticSearchMatch]:
    query = _normalized_text(request.query)
    scored: list[tuple[int, int, list[MatchedField]]] = []
    for index, internal in enumerate(record.nodes):
        node = internal.public
        if request.roles and node.role not in request.roles:
            continue
        if request.states and not set(request.states).issubset(node.states):
            continue
        matched: list[MatchedField] = []
        best = 0
        for field, value in _internal_searchable_fields(internal):
            position = value.find(query)
            if position < 0:
                continue
            matched.append(field)
            if value == query:
                best = max(best, 400)
            elif position == 0:
                best = max(best, 300)
            else:
                best = max(best, 200)
        if matched:
            scored.append((best + min(len(matched), 5) * 10, index, matched))
    scored.sort(key=lambda item: (-item[0], item[1]))
    result: list[SemanticSearchMatch] = []
    for rank, (_, index, matched) in enumerate(scored, start=1):
        node = record.nodes[index].public
        result.append(
            SemanticSearchMatch(
                node=node,
                matched_fields=matched,
                ancestor_refs=_ancestor_refs(record, index),
                rank=rank,
                rank_reason="normalized exact/prefix/substring field match",
            )
        )
    return result


def _internal_searchable_fields(
    node: InternalSemanticNode,
) -> list[tuple[MatchedField, str]]:
    result = [(MatchedField.ROLE, _normalized_text(node.public.role))]
    for kind, field in (
        (MatchedField.NAME, node.retained_name),
        (MatchedField.DESCRIPTION, node.retained_description),
        (MatchedField.VALUE, node.retained_value),
        (MatchedField.TEXT, node.retained_text),
    ):
        if field.status == ProtectedFieldState.PRESENT:
            result.append((kind, _normalized_text(str(field.value))))
    return result


def _normalized_text(value: str) -> str:
    return unicodedata.normalize("NFKC", value).casefold()


def _reference_index(record: SemanticStateRecord, ref: str) -> int:
    reference = record.references.get(ref)
    if reference is None:
        raise SemanticReferenceError("semantic reference is not in this state")
    return reference.node_index


def _ancestor_refs(record: SemanticStateRecord, index: int) -> list[str]:
    result: list[str] = []
    parent = record.nodes[index].public.parent_ref
    while not isinstance(parent, UnsetType):
        result.append(parent)
        parent_index = _reference_index(record, parent)
        parent = record.nodes[parent_index].public.parent_ref
    result.reverse()
    return result[-100:]


def _descendant_indices(
    record: SemanticStateRecord,
    root_index: int,
    depth: int,
) -> list[int]:
    result: list[int] = []
    pending = [
        (child, 1)
        for child in reversed(record.nodes[root_index].retained_child_indices)
    ]
    while pending:
        index, relative_depth = pending.pop()
        result.append(index)
        if relative_depth >= depth:
            continue
        pending.extend(
            (child, relative_depth + 1)
            for child in reversed(record.nodes[index].retained_child_indices)
        )
    return result


def _page_node(
    record: SemanticStateRecord,
    index: int,
    included: set[int],
) -> SemanticNode:
    returned = [
        record.nodes[child].public.ref
        for child in record.nodes[index].retained_child_indices
        if child in included
    ][:200]
    return _copy_node(
        record.nodes[index].public,
        returned_child_refs=returned,
    )


def _inspected_node(
    internal: InternalSemanticNode,
    fields: set[InspectField],
) -> SemanticNode:
    node = internal.public
    return SemanticNode(
        ref=node.ref,
        parent_ref=node.parent_ref,
        depth=node.depth,
        role=node.role,
        name=(
            internal.retained_name
            if InspectField.NAME in fields
            else SemanticFieldBoundedText4096(
                status=ProtectedFieldState.NOT_COLLECTED
            )
        ),
        description=(
            internal.retained_description
            if InspectField.DESCRIPTION in fields
            else SemanticFieldBoundedText65536(
                status=ProtectedFieldState.NOT_COLLECTED
            )
        ),
        value=(
            internal.retained_value
            if InspectField.VALUE in fields
            else SemanticFieldJsonSafeScalar(
                status=ProtectedFieldState.NOT_COLLECTED
            )
        ),
        text=(
            internal.retained_text
            if InspectField.TEXT in fields
            else SemanticFieldBoundedText65536(
                status=ProtectedFieldState.NOT_COLLECTED
            )
        ),
        states=(list(node.states) if InspectField.STATES in fields else []),
        actions=(list(node.actions) if InspectField.ACTIONS in fields else []),
        bounds=(node.bounds if InspectField.BOUNDS in fields else UNSET),
        child_count=node.child_count,
        returned_child_refs=(
            list(node.returned_child_refs)
            if InspectField.CHILDREN in fields
            else []
        ),
        has_retained_children=node.has_retained_children,
        selected=(node.selected if InspectField.SELECTION in fields else UNSET),
        focused=(node.focused if InspectField.FOCUS in fields else UNSET),
        enabled=node.enabled,
        visible=node.visible,
        protected=node.protected,
    )


def _inspect_status(
    internal: InternalSemanticNode,
    field: InspectField,
) -> ProtectedFieldState:
    node = internal.public
    semantic_fields = {
        InspectField.NAME: internal.retained_name,
        InspectField.DESCRIPTION: internal.retained_description,
        InspectField.VALUE: internal.retained_value,
        InspectField.TEXT: internal.retained_text,
    }
    if field in semantic_fields:
        return semantic_fields[field].status
    optional = {
        InspectField.BOUNDS: node.bounds,
        InspectField.SELECTION: node.selected,
        InspectField.FOCUS: node.focused,
    }
    if field in optional and isinstance(optional[field], UnsetType):
        return ProtectedFieldState.NOT_COLLECTED
    return ProtectedFieldState.PRESENT


def _ref_number(ref: str) -> int:
    return int(ref[2:])


def _b64url(value: bytes) -> str:
    return base64.urlsafe_b64encode(value).rstrip(b"=").decode("ascii")


def _b64url_decode(value: str) -> bytes:
    return base64.urlsafe_b64decode(value + "=" * (-len(value) % 4))


__all__ = [
    "CachedSemanticReader",
    "ExactSemanticTarget",
    "SemanticCapabilityError",
    "SemanticContinuationError",
    "SemanticCursorCodec",
    "SemanticLiveReadUnsupported",
    "SemanticNormalizationContext",
    "SemanticNormalizer",
    "SemanticPipelineError",
    "SemanticReferenceError",
    "SemanticStateUnavailable",
    "SemanticTreeError",
    "semantic_state_summary",
]
