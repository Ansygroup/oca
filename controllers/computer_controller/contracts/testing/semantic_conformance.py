"""Reusable worker-contract checks for platform semantic providers."""

from __future__ import annotations

from ..actions import PressAction
from ..base import CONTRACT_VERSION, UnsetType
from ..states import SemanticActionName, SemanticView
from ..stores import NativeLookOwner
from ..targets import SemanticRefTarget
from ..workers import (
    AxCommand,
    AxDispatchSemanticPayload,
    AxObserveSemanticPayload,
    AxProbePayload,
    AxReleaseLookPayload,
    AxRequestEnvelope,
    AxResolveTargetPayload,
    AxSemanticTreeResult,
    AxWorkerErrorCode,
    NativeElementLocator,
    NativeRootLocator,
)


class SemanticProviderConformanceMixin:
    """TestCase mixin implemented once by each AT-SPI, UIA, or AX adapter."""

    def make_semantic_provider_client(self):
        raise NotImplementedError

    def semantic_provider_root(self) -> NativeRootLocator:
        return NativeRootLocator(
            provider="synthetic",
            provider_generation=1,
            provider_identity="provider-root-conformance",
            native_surface_identity="surface-conformance",
        )

    def test_semantic_provider_contract(self):
        client = self.make_semantic_provider_client()
        self.addCleanup(client.close)
        tree, owner, element = self._observe(client)

        resolved = self._resolve(client, owner, element, SemanticActionName.PRESS)
        self.assertTrue(resolved.ok)
        self.assertEqual(resolved.data.element, element)

        invalid_targets = (
            (
                owner,
                element.model_copy(
                    update={"native_element_token": "native-token-forged"}
                ),
                AxWorkerErrorCode.ELEMENT_NOT_FOUND,
            ),
            (
                owner.model_copy(update={"look_id": "look_missing"}),
                element.model_copy(update={"look_id": "look_missing"}),
                AxWorkerErrorCode.LOOK_NOT_FOUND,
            ),
            (
                owner.model_copy(
                    update={"owner_worker_generation": client.generation + 1}
                ),
                element,
                AxWorkerErrorCode.LOOK_NOT_FOUND,
            ),
        )
        for invalid_owner, invalid_element, code in invalid_targets:
            with self.subTest(error=code.value):
                self._assert_error(
                    self._resolve(
                        client,
                        invalid_owner,
                        invalid_element,
                        SemanticActionName.PRESS,
                    ),
                    code,
                )

        dispatched = self._send(
            client,
            AxCommand.DISPATCH_SEMANTIC,
            AxDispatchSemanticPayload(
                transaction_id="txn_conformance",
                action_index=0,
                owner=owner,
                element=element,
                action=PressAction(
                    action="press",
                    target=SemanticRefTarget(ref="@e1"),
                ),
            ),
            "dispatch",
        )
        self.assertTrue(dispatched.ok)
        self.assertEqual(dispatched.data.provider_operation, SemanticActionName.PRESS)
        self.assertTrue(dispatched.data.call_started)
        self.assertTrue(dispatched.data.call_returned)

        unsupported = next(
            action
            for action in SemanticActionName
            if action not in resolved.data.advertised_actions
        )
        self._assert_error(
            self._resolve(client, owner, element, unsupported),
            AxWorkerErrorCode.OPERATION_UNSUPPORTED,
        )

        released = self._send(
            client,
            AxCommand.RELEASE_LOOK,
            AxReleaseLookPayload(owner=owner),
            "release",
        )
        self.assertTrue(released.ok)
        self.assertTrue(released.data.released)
        self._assert_error(
            self._resolve(client, owner, element, SemanticActionName.PRESS),
            AxWorkerErrorCode.LOOK_NOT_FOUND,
        )

        stale = self._send(
            client,
            AxCommand.PROBE,
            AxProbePayload(provider=self.semantic_provider_root().provider),
            "stale_generation",
            generation=client.generation + 1,
        )
        self._assert_error(stale, AxWorkerErrorCode.GENERATION_MISMATCH)
        self.assertTrue(tree.nodes)

    def _observe(self, client):
        response = self._send(
            client,
            AxCommand.OBSERVE_SEMANTIC,
            AxObserveSemanticPayload(
                root=self.semantic_provider_root(),
                view=SemanticView.TREE,
                roles=[],
                states=[],
                retain_look=True,
                max_nodes=5_000,
                max_depth=100,
                name_limit=512,
                description_limit=2_048,
                value_limit=2_048,
                context_name_limit=256,
            ),
            "observe",
        )
        self.assertTrue(response.ok)
        self.assertIsInstance(response.data, AxSemanticTreeResult)
        tree = response.data
        self.assertNotIsInstance(tree.look_id, UnsetType)
        node = next(
            node
            for node in tree.nodes
            if (
                not isinstance(node.native_element_token, UnsetType)
                and SemanticActionName.PRESS in node.actions
            )
        )
        owner = NativeLookOwner(
            look_id=tree.look_id,
            owner_slot_id=client.slot_id,
            owner_worker_generation=client.generation,
            provider_generation=self.semantic_provider_root().provider_generation,
            root_id="root_conformance",
            root_generation=1,
            resource_epoch=0,
        )
        return tree, owner, NativeElementLocator(
            look_id=tree.look_id,
            native_element_token=node.native_element_token,
            provider_node_identity=node.provider_node_identity,
        )

    def _resolve(self, client, owner, element, action):
        return self._send(
            client,
            AxCommand.RESOLVE_TARGET,
            AxResolveTargetPayload(
                owner=owner,
                element=element,
                required_action=action,
                allow_safe_reresolution=False,
            ),
            f"resolve_{action.value}",
        )

    def _assert_error(self, response, code):
        self.assertFalse(response.ok)
        self.assertEqual(response.error.code, code)

    @staticmethod
    def _send(client, command, payload, suffix, *, generation=None):
        return client.send(
            AxRequestEnvelope(
                contract_version=CONTRACT_VERSION,
                request_id=f"req_conformance_{suffix}",
                command=command,
                absolute_deadline_monotonic_ns=10_000_000_000,
                worker_generation=(
                    client.generation if generation is None else generation
                ),
                payload=payload,
            )
        )


__all__ = ["SemanticProviderConformanceMixin"]
