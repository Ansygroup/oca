from __future__ import annotations

import pickle
import unittest
from dataclasses import dataclass, field
from unittest import mock

from computer_controller.contracts.actions import (
    ClickAction,
    IncrementAction,
    SetTextAction,
)
from computer_controller.contracts.base import CONTRACT_VERSION, UnsetType
from computer_controller.contracts.roots import NativeRootDescriptor, RootCapability
from computer_controller.contracts.scalars import MouseButton, RootKind
from computer_controller.contracts.states import (
    ProtectedFieldState,
    SemanticActionName,
    SemanticView,
    TruncationReason,
)
from computer_controller.contracts.stores import NativeLookOwner
from computer_controller.contracts.targets import SemanticRefTarget
from computer_controller.contracts.testing.semantic_conformance import (
    SemanticProviderConformanceMixin,
)
from computer_controller.contracts.workers import (
    AxCommand,
    AxDispatchSemanticPayload,
    AxEnumerateRootsPayload,
    AxObserveSemanticPayload,
    AxProbePayload,
    AxReleaseLookPayload,
    AxRequestEnvelope,
    AxResolveTargetPayload,
    AxWorkerErrorCode,
    NativeElementLocator,
    NativeRootLocator,
)
from computer_controller.platforms.macos.semantic import (
    MACOS_AX_PROVIDER,
    MacAxAttribute,
    MacAxAttributeState,
    MacAxAttributeValue,
    MacAxChildren,
    MacAxDeadlineExceeded,
    MacAxNativeAction,
    MacAxNativeError,
    MacAxSemanticWorker,
    PyObjCMacAxBackend,
    _macos_process_generation,
    mac_ax_semantic_handler_factory,
)
from computer_controller.platforms.native_window_identity import (
    NativeWindowIdentityMap,
)


@dataclass(eq=False)
class FakeAxElement:
    attributes: dict[MacAxAttribute, object] = field(default_factory=dict)
    children: list["FakeAxElement"] = field(default_factory=list)
    actions: set[str] = field(default_factory=set)
    settable: set[MacAxAttribute] = field(default_factory=set)


class FakeMacAxBackend:
    def __init__(self, root: FakeAxElement, *, trusted: bool = True) -> None:
        self.root = root
        self.trusted = trusted
        self.performed: list[tuple[FakeAxElement, str]] = []
        self.set_values: list[tuple[FakeAxElement, MacAxAttribute, object]] = []
        self.fail_action: MacAxNativeError | None = None
        self.fail_readback_after_mutation = False
        self.child_limits: list[int] = []
        self.fail_attributes: set[MacAxAttribute] = set()
        self.fail_children = False
        self.deadline_attribute_element: FakeAxElement | None = None
        self.deadline_children_element: FakeAxElement | None = None

    def is_trusted(self) -> bool:
        return self.trusted

    def resolve_root(self, root: NativeRootLocator, deadline_ns: int) -> object:
        if root.provider != MACOS_AX_PROVIDER:
            raise MacAxNativeError(
                code=AxWorkerErrorCode.ROOT_NOT_FOUND,
                category="fake_root_not_found",
                message="fake root not found",
            )
        return self.root

    def enumerate_roots(
        self,
        *,
        pid: int | None,
        include_transient: bool,
        deadline_ns: int,
    ) -> tuple[NativeRootDescriptor, ...]:
        roots = [
            NativeRootDescriptor(
                provider=MACOS_AX_PROVIDER,
                provider_identity="ax:desktop",
                native_surface_identity="desktop",
                kind=RootKind.DESKTOP,
                active=True,
                focused=False,
                transient=False,
                capabilities=[
                    RootCapability.SEMANTIC_OBSERVE,
                    RootCapability.SEMANTIC_ACTION,
                ],
            ),
            NativeRootDescriptor(
                provider=MACOS_AX_PROVIDER,
                provider_identity="ax:123:1:window:7",
                native_surface_identity="window:7",
                pid=123,
                process_generation=1,
                kind=RootKind.WINDOW,
                active=True,
                focused=True,
                transient=False,
                capabilities=[
                    RootCapability.SEMANTIC_OBSERVE,
                    RootCapability.SEMANTIC_ACTION,
                ],
            ),
        ]
        return tuple(
            root
            for root in roots
            if (pid is None or root.pid == pid)
            and (include_transient or not root.transient)
        )

    def attribute(
        self,
        element: FakeAxElement,
        name: MacAxAttribute,
        deadline_ns: int,
    ) -> MacAxAttributeValue:
        if (
            element is self.deadline_attribute_element
            and name == MacAxAttribute.ROLE
        ):
            raise MacAxDeadlineExceeded()
        if name in self.fail_attributes:
            raise MacAxNativeError(
                code=AxWorkerErrorCode.NATIVE_ERROR,
                category=f"ax_native_error:copy_{name.value}",
                message="fake optional attribute failure",
            )
        if self.fail_readback_after_mutation and (
            self.performed or self.set_values
        ):
            raise MacAxNativeError(
                code=AxWorkerErrorCode.NATIVE_ERROR,
                category="fake_readback_failure",
                message="fake readback failed",
            )
        if name not in element.attributes:
            return MacAxAttributeValue.unsupported()
        value = element.attributes[name]
        if value is None:
            return MacAxAttributeValue.no_value()
        return MacAxAttributeValue.present(value)

    def children(
        self,
        element: FakeAxElement,
        limit: int,
        deadline_ns: int,
    ) -> MacAxChildren:
        if element is self.deadline_children_element:
            raise MacAxDeadlineExceeded()
        if self.fail_children:
            raise MacAxNativeError(
                code=AxWorkerErrorCode.NATIVE_ERROR,
                category="ax_native_error:copy_AXChildren",
                message="fake structural metadata failure",
            )
        self.child_limits.append(limit)
        return MacAxChildren(tuple(element.children[:limit]), len(element.children))

    def action_names(
        self,
        element: FakeAxElement,
        deadline_ns: int,
    ) -> tuple[str, ...]:
        return tuple(sorted(element.actions))

    def is_settable(
        self,
        element: FakeAxElement,
        name: MacAxAttribute,
        deadline_ns: int,
    ) -> bool:
        return name in element.settable

    def perform_action(
        self,
        element: FakeAxElement,
        action: str,
        deadline_ns: int,
    ) -> None:
        if self.fail_action is not None:
            raise self.fail_action
        self.performed.append((element, action))
        if action == MacAxNativeAction.INCREMENT.value:
            current = element.attributes.get(MacAxAttribute.VALUE, 0)
            element.attributes[MacAxAttribute.VALUE] = current + 1

    def set_attribute(
        self,
        element: FakeAxElement,
        name: MacAxAttribute,
        value: object,
        deadline_ns: int,
    ) -> None:
        if self.fail_action is not None:
            raise self.fail_action
        self.set_values.append((element, name, value))
        element.attributes[name] = value


def ax_element(
    role: str,
    *,
    title: str = "",
    value: object = None,
    actions: tuple[str, ...] = (),
    settable: tuple[MacAxAttribute, ...] = (),
    protected: bool = False,
    children: tuple[FakeAxElement, ...] = (),
) -> FakeAxElement:
    attributes: dict[MacAxAttribute, object] = {
        MacAxAttribute.ROLE: role,
        MacAxAttribute.TITLE: title,
        MacAxAttribute.ENABLED: True,
        MacAxAttribute.HIDDEN: False,
        MacAxAttribute.POSITION: (10.0, 20.0),
        MacAxAttribute.SIZE: (100.0, 30.0),
    }
    if value is not None:
        attributes[MacAxAttribute.VALUE] = value
    if protected:
        attributes[MacAxAttribute.PROTECTED] = True
    return FakeAxElement(
        attributes=attributes,
        children=list(children),
        actions=set(actions),
        settable=set(settable),
    )


def semantic_root() -> NativeRootLocator:
    return NativeRootLocator(
        provider=MACOS_AX_PROVIDER,
        provider_generation=1,
        provider_identity="pid:123",
        native_surface_identity="application:123",
        pid=123,
        process_generation=1,
    )


def worker_for(
    root: FakeAxElement,
    *,
    trusted: bool = True,
    looks_max: int = 8,
) -> tuple[MacAxSemanticWorker, FakeMacAxBackend]:
    backend = FakeMacAxBackend(root, trusted=trusted)
    return (
        MacAxSemanticWorker(
            generation=1,
            backend=backend,
            monotonic_ns=lambda: 1,
            looks_max=looks_max,
        ),
        backend,
    )


def request(command: AxCommand, payload, suffix: str, *, deadline: int = 1_000):
    return AxRequestEnvelope(
        contract_version=CONTRACT_VERSION,
        request_id=f"req_mac_{suffix}",
        command=command,
        absolute_deadline_monotonic_ns=deadline,
        worker_generation=1,
        payload=payload,
    )


def observe(
    worker: MacAxSemanticWorker,
    *,
    retain: bool = True,
    max_nodes: int = 5_000,
    max_depth: int = 100,
    name_limit: int = 512,
    value_limit: int = 2_048,
    suffix: str = "observe",
):
    return worker.send(
        request(
            AxCommand.OBSERVE_SEMANTIC,
            AxObserveSemanticPayload(
                root=semantic_root(),
                view=SemanticView.TREE,
                roles=[],
                states=[],
                retain_look=retain,
                max_nodes=max_nodes,
                max_depth=max_depth,
                name_limit=name_limit,
                description_limit=2_048,
                value_limit=value_limit,
                context_name_limit=256,
            ),
            suffix,
        )
    )


def owner_and_element(response) -> tuple[NativeLookOwner, NativeElementLocator]:
    tree = response.data
    node = tree.nodes[0]
    owner = NativeLookOwner(
        look_id=tree.look_id,
        owner_slot_id=0,
        owner_worker_generation=1,
        provider_generation=1,
        root_id="root_mac_test",
        root_generation=1,
        resource_epoch=0,
    )
    return owner, NativeElementLocator(
        look_id=tree.look_id,
        native_element_token=node.native_element_token,
        provider_node_identity=node.provider_node_identity,
    )


class MacAxSemanticConformanceTests(
    SemanticProviderConformanceMixin,
    unittest.TestCase,
):
    def make_semantic_provider_client(self):
        root = ax_element(
            "AXButton",
            title="Save",
            actions=(MacAxNativeAction.PRESS.value,),
        )
        worker, _ = worker_for(root)
        return worker

    def semantic_provider_root(self) -> NativeRootLocator:
        return semantic_root()


class MacAxSemanticProviderTests(unittest.TestCase):
    def test_process_generation_falls_back_when_launch_date_is_missing(self):
        application = mock.Mock()
        application.launchDate.return_value = None
        application.processIdentifier.return_value = 123
        fallback = mock.Mock(return_value=1_700_000_000_000_000)

        self.assertEqual(
            _macos_process_generation(
                application,
                process_generation=fallback,
            ),
            1_700_000_000_000_000,
        )
        fallback.assert_called_once_with(123)

    def test_worker_enumerates_semantic_roots_for_http_discovery(self):
        worker, _ = worker_for(ax_element("AXApplication"))
        response = worker.send(
            request(
                AxCommand.ENUMERATE_ROOTS,
                AxEnumerateRootsPayload(
                    provider=MACOS_AX_PROVIDER,
                    include_transient=False,
                ),
                "enumerate_roots",
            )
        )
        self.assertTrue(response.ok, response.error)
        self.assertEqual(response.data.provider_generation, 1)
        self.assertEqual(
            [root.kind for root in response.data.roots],
            [RootKind.DESKTOP, RootKind.WINDOW],
        )

    def test_application_discovery_pumps_notifications_before_reading_cache(self):
        backend = object.__new__(PyObjCMacAxBackend)
        backend._appkit = mock.Mock()
        backend._check_deadline = mock.Mock()
        workspace = backend._appkit.NSWorkspace.sharedWorkspace.return_value
        workspace.runningApplications.return_value = []
        newly_launched = object()
        def process_notifications(_date):
            workspace.runningApplications.return_value = [newly_launched]
        loop = backend._appkit.NSRunLoop.currentRunLoop.return_value
        loop.runUntilDate_.side_effect = process_notifications
        self.assertEqual(backend._running_applications(123), [newly_launched])
        loop.runUntilDate_.assert_called_once()
        self.assertEqual(backend._check_deadline.call_count, 2)

    def test_native_enumeration_forms_resolvable_descriptors(self):
        backend = object.__new__(PyObjCMacAxBackend)
        application = mock.Mock()
        application.processIdentifier.return_value = 123
        application.isTerminated.return_value = False
        application.isActive.return_value = True
        application.localizedName.return_value = "Fixture"
        application.bundleIdentifier.return_value = "test.fixture"
        launch_date = mock.Mock()
        launch_date.timeIntervalSince1970.return_value = 1_700_000_000.0
        application.launchDate.return_value = launch_date
        window = object()
        native_application = object()
        backend._appkit = mock.Mock()
        backend._appkit.NSWorkspace.sharedWorkspace.return_value.runningApplications.return_value = [
            application
        ]
        backend._ax = mock.Mock()
        backend._ax.AXUIElementCreateApplication.return_value = native_application
        backend._require_available = mock.Mock()
        backend._check_deadline = mock.Mock()
        backend._bounded_attribute_values = mock.Mock(return_value=((window,), 1))

        values = {
            (native_application, MacAxAttribute.FRONTMOST): MacAxAttributeValue.present(True),
            (native_application, MacAxAttribute.ROLE): (
                MacAxAttributeValue.present("AXApplication")
            ),
            (native_application, MacAxAttribute.FOCUSED_WINDOW): (
                MacAxAttributeValue.present(window)
            ),
            (window, MacAxAttribute.ROLE): MacAxAttributeValue.present("AXWindow"),
            (window, MacAxAttribute.SUBROLE): MacAxAttributeValue.unsupported(),
            (window, MacAxAttribute.WINDOW_NUMBER): MacAxAttributeValue.present(7),
            (window, MacAxAttribute.IDENTIFIER): MacAxAttributeValue.unsupported(),
            (window, MacAxAttribute.TITLE): MacAxAttributeValue.present("Main"),
            (window, MacAxAttribute.MINIMIZED): MacAxAttributeValue.present(False),
            (window, MacAxAttribute.POSITION): MacAxAttributeValue.present((10, 20)),
            (window, MacAxAttribute.SIZE): MacAxAttributeValue.present((300, 200)),
        }
        backend.attribute = lambda element, attribute, deadline: values[
            (element, attribute)
        ]

        roots = backend.enumerate_roots(
            pid=None,
            include_transient=False,
            deadline_ns=1_000,
        )
        window_root = next(root for root in roots if root.kind == RootKind.WINDOW)
        self.assertEqual(window_root.native_surface_identity, "window:7")
        self.assertEqual(window_root.pid, 123)
        self.assertTrue(window_root.active)
        self.assertTrue(window_root.focused)

        # An inactive application still remembers its own focused window.
        # Keep AppKit's cached isActive=True while native foreground changes.
        values[(native_application, MacAxAttribute.FRONTMOST)] = MacAxAttributeValue.present(False)
        inactive_roots = backend.enumerate_roots(
            pid=None, include_transient=False, deadline_ns=1_000,
        )
        for root in inactive_roots:
            if root.kind in {RootKind.APPLICATION, RootKind.WINDOW}:
                self.assertFalse(root.active)
                self.assertFalse(root.focused)
        values[(native_application, MacAxAttribute.FRONTMOST)] = MacAxAttributeValue.no_value()
        no_focus = backend.enumerate_roots(pid=None, include_transient=False, deadline_ns=1_000)
        self.assertFalse(any(root.focused for root in no_focus))

    def test_active_application_does_not_guess_first_window_is_active(self):
        backend = object.__new__(PyObjCMacAxBackend)
        window = object()
        values = {
            (window, MacAxAttribute.ROLE): MacAxAttributeValue.present("AXWindow"),
            (window, MacAxAttribute.SUBROLE): MacAxAttributeValue.unsupported(),
            (window, MacAxAttribute.WINDOW_NUMBER): MacAxAttributeValue.present(7),
            (window, MacAxAttribute.IDENTIFIER): MacAxAttributeValue.unsupported(),
            (window, MacAxAttribute.TITLE): MacAxAttributeValue.present("Main"),
            (window, MacAxAttribute.MINIMIZED): MacAxAttributeValue.present(False),
            (window, MacAxAttribute.POSITION): MacAxAttributeValue.present((10, 20)),
            (window, MacAxAttribute.SIZE): MacAxAttributeValue.present((300, 200)),
        }
        backend.attribute = lambda element, attribute, deadline: values[
            (element, attribute)
        ]

        descriptor = backend._window_descriptor(
            window=window,
            index=0,
            application_pid=123,
            process_generation=1_700_000_000_000_000,
            app_identity="ax:123:1700000000000000:application",
            app_name="Fixture",
            bundle_id="test.fixture",
            focused_window=None,
            deadline_ns=1_000,
        )

        self.assertFalse(descriptor.active)
        self.assertFalse(descriptor.focused)

    def test_windows_without_native_ids_use_stable_non_retargetable_tokens(self):
        backend = object.__new__(PyObjCMacAxBackend)
        tokens = iter(("window-a", "window-b"))
        backend._window_identities = NativeWindowIdentityMap(
            prefix="window-token",
            token_source=lambda: next(tokens),
        )
        window_a = object()
        window_b = object()

        def attribute(element, name, deadline):
            if name == MacAxAttribute.ROLE:
                return MacAxAttributeValue.present("AXWindow")
            if name in {
                MacAxAttribute.SUBROLE,
                MacAxAttribute.WINDOW_NUMBER,
                MacAxAttribute.IDENTIFIER,
                MacAxAttribute.POSITION,
                MacAxAttribute.SIZE,
            }:
                return MacAxAttributeValue.unsupported()
            if name == MacAxAttribute.TITLE:
                return MacAxAttributeValue.present(
                    "Window A" if element is window_a else "Window B"
                )
            if name == MacAxAttribute.MINIMIZED:
                return MacAxAttributeValue.present(False)
            raise AssertionError(name)

        backend.attribute = attribute

        def describe(window, index):
            return backend._window_descriptor(
                window,
                index=index,
                application_pid=123,
                process_generation=7,
                app_identity="ax:application:123:7",
                app_name="Fixture",
                bundle_id=None,
                focused_window=None,
                deadline_ns=1_000,
            )

        first = describe(window_a, 0)
        reordered = describe(window_a, 1)
        replacement = describe(window_b, 0)

        self.assertEqual(
            first.native_surface_identity,
            reordered.native_surface_identity,
        )
        self.assertNotEqual(
            first.native_surface_identity,
            replacement.native_surface_identity,
        )
        self.assertTrue(first.native_surface_identity.startswith("window-token:"))

    def test_authorization_controls_readiness_and_native_commands(self):
        worker, backend = worker_for(ax_element("AXApplication"), trusted=False)
        probe = worker.send(
            request(AxCommand.PROBE, AxProbePayload(), "probe_unauthorized")
        )
        self.assertTrue(probe.ok)
        self.assertFalse(probe.data.ready)

        response = observe(worker)
        self.assertFalse(response.ok)
        self.assertEqual(response.error.code, AxWorkerErrorCode.PROVIDER_UNAVAILABLE)
        self.assertEqual(response.error.category, "accessibility_not_authorized")

        backend.trusted = True
        restored = worker.send(
            request(AxCommand.PROBE, AxProbePayload(), "probe_restored")
        )
        self.assertTrue(restored.data.ready)
        self.assertTrue(observe(worker, suffix="observe_restored").ok)

    def test_release_look_remains_available_after_authorization_revocation(self):
        worker, backend = worker_for(ax_element("AXApplication"))
        observed = observe(worker, suffix="before_revocation")
        owner, _ = owner_and_element(observed)

        backend.trusted = False
        released = worker.send(
            request(
                AxCommand.RELEASE_LOOK,
                AxReleaseLookPayload(owner=owner),
                "release_after_revocation",
            )
        )

        self.assertTrue(released.ok)
        self.assertTrue(released.data.released)
        refused = observe(worker, suffix="observe_after_revocation")
        self.assertEqual(
            refused.error.code,
            AxWorkerErrorCode.PROVIDER_UNAVAILABLE,
        )

    def test_traversal_is_bounded_and_keeps_valid_topology(self):
        grandchildren = tuple(ax_element("AXStaticText", title=str(i)) for i in range(4))
        child = ax_element("AXGroup", title="child", children=grandchildren)
        root = ax_element("AXApplication", title="app", children=(child,))
        worker, _ = worker_for(root)

        node_limited = observe(worker, max_nodes=3, suffix="node_limit")
        self.assertTrue(node_limited.ok)
        self.assertEqual(len(node_limited.data.nodes), 3)
        self.assertTrue(node_limited.data.truncated)
        self.assertEqual(
            node_limited.data.truncation_reason,
            TruncationReason.NODE_LIMIT,
        )
        self.assertEqual(node_limited.data.nodes[0].child_indices, [1])
        self.assertEqual(node_limited.data.nodes[1].child_indices, [2])
        self.assertIn(1, node_limited.data.frontier_indices)

        depth_limited = observe(worker, max_depth=1, suffix="depth_limit")
        self.assertEqual(len(depth_limited.data.nodes), 2)
        self.assertEqual(
            depth_limited.data.truncation_reason,
            TruncationReason.DEPTH_LIMIT,
        )
        self.assertEqual(depth_limited.data.frontier_indices, [1])

    def test_large_native_child_collection_never_exceeds_contract_capacity(self):
        children = tuple(ax_element("AXStaticText") for _ in range(5_001))
        worker, backend = worker_for(
            ax_element("AXApplication", children=children)
        )
        response = observe(worker, max_nodes=5_000)
        self.assertTrue(response.ok)
        self.assertEqual(len(response.data.nodes), 5_000)
        self.assertEqual(
            response.data.truncation_reason,
            TruncationReason.NODE_LIMIT,
        )
        self.assertEqual(backend.child_limits[0], 4_999)
        self.assertTrue(all(limit <= 5_000 for limit in backend.child_limits))

    def test_later_node_deadline_preserves_completed_tree_and_parent_frontier(self):
        first = ax_element("AXStaticText", title="first")
        second = ax_element("AXStaticText", title="second")
        worker, backend = worker_for(
            ax_element("AXApplication", children=(first, second))
        )
        backend.deadline_attribute_element = second

        response = observe(worker, suffix="later_node_deadline")

        self.assertTrue(response.ok)
        self.assertEqual(
            [node.role for node in response.data.nodes],
            ["application", "text"],
        )
        self.assertTrue(response.data.truncated)
        self.assertEqual(
            response.data.truncation_reason,
            TruncationReason.DEADLINE,
        )
        self.assertEqual(response.data.frontier_indices, [0])
        self.assertEqual(response.data.nodes[0].child_indices, [1])

    def test_clock_deadline_preserves_nodes_completed_before_timeout(self):
        first = ax_element("AXStaticText", title="first")
        second = ax_element("AXButton", title="second")
        worker, _ = worker_for(
            ax_element("AXApplication", children=(first, second))
        )
        ticks = iter((1, 1, 1, 1_000))
        worker._monotonic_ns = lambda: next(ticks)

        response = observe(worker, suffix="clock_deadline_after_first_child")

        self.assertTrue(response.ok)
        self.assertEqual(
            [(node.role, node.name.value) for node in response.data.nodes],
            [("application", ""), ("text", "first")],
        )
        self.assertEqual(response.data.root_indices, [0])
        self.assertEqual(response.data.nodes[0].child_indices, [1])
        self.assertEqual(response.data.nodes[1].parent_index, 0)
        self.assertTrue(response.data.truncated)
        self.assertEqual(
            response.data.truncation_reason,
            TruncationReason.DEADLINE,
        )
        self.assertEqual(response.data.frontier_indices, [0])

    def test_child_discovery_deadline_preserves_completed_node_as_frontier(self):
        child = ax_element("AXGroup", title="child")
        worker, backend = worker_for(
            ax_element("AXApplication", children=(child,))
        )
        backend.deadline_children_element = child

        response = observe(worker, suffix="child_deadline")

        self.assertTrue(response.ok)
        self.assertEqual(len(response.data.nodes), 2)
        self.assertTrue(response.data.truncated)
        self.assertEqual(
            response.data.truncation_reason,
            TruncationReason.DEADLINE,
        )
        self.assertEqual(response.data.frontier_indices, [1])

    def test_root_deadline_remains_a_typed_hard_failure(self):
        root = ax_element("AXApplication")
        worker, backend = worker_for(root)
        backend.deadline_attribute_element = root

        response = observe(worker, suffix="root_deadline")

        self.assertFalse(response.ok)
        self.assertEqual(
            response.error.code,
            AxWorkerErrorCode.DEADLINE_EXCEEDED,
        )

    def test_fields_are_bounded_and_protected_values_are_redacted(self):
        secret = ax_element(
            "AXSecureTextField",
            title="Password",
            value="super-secret",
            protected=True,
            settable=(MacAxAttribute.VALUE,),
        )
        root = ax_element("AXApplication", title="application-name", children=(secret,))
        worker, _ = worker_for(root)
        response = observe(worker, name_limit=4, value_limit=4)

        self.assertEqual(response.data.truncation_reason, TruncationReason.FIELD_LIMIT)
        self.assertEqual(response.data.nodes[0].name.value, "appl")
        protected = response.data.nodes[1]
        self.assertTrue(protected.protected)
        self.assertEqual(protected.value.status, ProtectedFieldState.REDACTED)
        self.assertEqual(protected.text.status, ProtectedFieldState.REDACTED)
        wire = response.to_wire()
        self.assertNotIn("super-secret", repr(wire))

        owner, _ = owner_and_element(response)
        protected_element = NativeElementLocator(
            look_id=response.data.look_id,
            native_element_token=protected.native_element_token,
            provider_node_identity=protected.provider_node_identity,
        )
        refused = worker.send(
            request(
                AxCommand.DISPATCH_SEMANTIC,
                AxDispatchSemanticPayload(
                    transaction_id="txn_mac_protected",
                    action_index=0,
                    owner=owner,
                    element=protected_element,
                    action=SetTextAction(
                        action="set_text",
                        target=SemanticRefTarget(ref="@e2"),
                        text="replacement-secret",
                    ),
                ),
                "protected_set_text",
            )
        )
        self.assertFalse(refused.ok)
        self.assertEqual(refused.error.code, AxWorkerErrorCode.PROTECTED_VALUE)
        self.assertFalse(refused.native_call_started)
        self.assertNotIn("replacement-secret", repr(refused.to_wire()))

    def test_optional_metadata_faults_underreport_but_required_role_stays_strict(self):
        root = ax_element("AXButton", title="Save")
        worker, backend = worker_for(root)
        backend.fail_attributes.add(MacAxAttribute.TITLE)
        degraded = observe(worker, suffix="optional_fault")
        self.assertTrue(degraded.ok)
        self.assertEqual(
            degraded.data.nodes[0].name.status,
            ProtectedFieldState.NOT_SUPPORTED,
        )

        backend.fail_attributes = {MacAxAttribute.ROLE}
        required = observe(worker, suffix="required_fault")
        self.assertFalse(required.ok)
        self.assertEqual(required.error.code, AxWorkerErrorCode.NATIVE_ERROR)

    def test_incomplete_children_are_retained_as_an_explicit_frontier(self):
        root = ax_element("AXGroup")
        worker, backend = worker_for(root)
        backend.fail_children = True
        response = observe(worker, suffix="children_fault")
        self.assertTrue(response.ok)
        self.assertEqual(len(response.data.nodes), 1)
        self.assertTrue(response.data.truncated)
        self.assertEqual(
            response.data.truncation_reason,
            TruncationReason.FIELD_LIMIT,
        )
        self.assertEqual(response.data.frontier_indices, [0])

    def test_platform_roles_and_capabilities_are_normalized(self):
        role_cases = (
            ("AXButton", "button"),
            ("AXTextField", "textbox"),
            ("AXMenuItem", "menu_item"),
            ("AXTable", "table"),
            ("AXList", "list"),
            ("AXDialog", "dialog"),
            ("AXSheet", "sheet"),
        )
        children = tuple(
            ax_element(role, title=normalized)
            for role, normalized in role_cases
        )
        worker, _ = worker_for(
            ax_element("AXApplication", children=children)
        )
        response = observe(worker)
        self.assertEqual(
            [node.role for node in response.data.nodes[1:]],
            [normalized for _, normalized in role_cases],
        )

    def test_focused_node_supplies_missing_enabled_and_visible_states(self):
        text = ax_element(
            "AXTextArea",
            settable=(MacAxAttribute.VALUE,),
        )
        text.attributes.pop(MacAxAttribute.ENABLED)
        text.attributes.pop(MacAxAttribute.HIDDEN)
        text.attributes[MacAxAttribute.FOCUSED] = True
        worker, _ = worker_for(
            ax_element("AXApplication", children=(text,))
        )

        response = observe(worker)

        self.assertTrue(response.ok)
        self.assertEqual(
            set(response.data.nodes[1].states),
            {"editable", "enabled", "focused", "visible"},
        )

    def test_missing_hidden_infers_visibility_only_in_visible_window(self):
        for scenario, expected in (
            ("visible", True), ("partial_overlap", True),
            ("hidden", False), ("hidden_ancestor", False),
            ("minimized", False), ("unknown_window", False),
            ("outside", False), ("zero_size", False),
            ("missing_bounds", False), ("hidden_focused", False),
        ):
            with self.subTest(scenario=scenario):
                button = ax_element("AXButton", actions=(MacAxNativeAction.PRESS.value,))
                button.attributes.pop(MacAxAttribute.HIDDEN)
                container = ax_element("AXGroup", children=(button,))
                container.attributes.pop(MacAxAttribute.HIDDEN)
                window = ax_element("AXWindow", children=(container,))
                window.attributes.pop(MacAxAttribute.HIDDEN)
                window.attributes[MacAxAttribute.MINIMIZED] = False
                if scenario == "partial_overlap":
                    button.attributes[MacAxAttribute.POSITION] = (0, 20)
                elif scenario == "hidden":
                    button.attributes[MacAxAttribute.HIDDEN] = True
                elif scenario in {"hidden_ancestor", "hidden_focused"}:
                    container.attributes[MacAxAttribute.HIDDEN] = True
                    button.attributes[MacAxAttribute.FOCUSED] = scenario == "hidden_focused"
                elif scenario == "minimized":
                    window.attributes[MacAxAttribute.MINIMIZED] = True
                elif scenario == "unknown_window":
                    window.attributes.pop(MacAxAttribute.MINIMIZED)
                elif scenario == "outside":
                    button.attributes[MacAxAttribute.POSITION] = (110, 20)
                elif scenario == "zero_size":
                    button.attributes[MacAxAttribute.SIZE] = (0, 30)
                elif scenario == "missing_bounds":
                    button.attributes.pop(MacAxAttribute.SIZE)
                worker, _ = worker_for(window)
                response = observe(worker)
                self.assertTrue(response.ok, response.error)
                self.assertEqual("visible" in response.data.nodes[2].states, expected)

    def test_explicit_disabled_and_hidden_states_override_focus(self):
        text = ax_element(
            "AXTextArea",
            settable=(MacAxAttribute.VALUE,),
        )
        text.attributes[MacAxAttribute.ENABLED] = False
        text.attributes[MacAxAttribute.HIDDEN] = True
        text.attributes[MacAxAttribute.FOCUSED] = True
        worker, _ = worker_for(
            ax_element("AXApplication", children=(text,))
        )

        response = observe(worker)

        self.assertTrue(response.ok)
        states = set(response.data.nodes[1].states)
        self.assertTrue({"disabled", "editable", "focused", "hidden"} <= states)
        self.assertNotIn("enabled", states)
        self.assertNotIn("visible", states)

    def test_exact_look_binding_and_bounded_retention(self):
        root = ax_element(
            "AXButton",
            actions=(MacAxNativeAction.PRESS.value,),
        )
        worker, _ = worker_for(root, looks_max=2)
        first = observe(worker, suffix="look_first")
        second = observe(worker, suffix="look_second")
        third = observe(worker, suffix="look_third")
        first_owner, first_element = owner_and_element(first)

        stale = worker.send(
            request(
                AxCommand.RESOLVE_TARGET,
                AxResolveTargetPayload(
                    owner=first_owner,
                    element=first_element,
                    required_action=SemanticActionName.PRESS,
                    allow_safe_reresolution=False,
                ),
                "evicted_look",
            )
        )
        self.assertFalse(stale.ok)
        self.assertEqual(stale.error.code, AxWorkerErrorCode.LOOK_NOT_FOUND)

        current_owner, current_element = owner_and_element(third)
        forged = current_element.model_copy(
            update={"native_element_token": "axn_forged"}
        )
        rejected = worker.send(
            request(
                AxCommand.RESOLVE_TARGET,
                AxResolveTargetPayload(
                    owner=current_owner,
                    element=forged,
                    required_action=SemanticActionName.PRESS,
                    allow_safe_reresolution=False,
                ),
                "forged_element",
            )
        )
        self.assertEqual(rejected.error.code, AxWorkerErrorCode.ELEMENT_NOT_FOUND)

        second_owner, _ = owner_and_element(second)
        released = worker.send(
            request(
                AxCommand.RELEASE_LOOK,
                AxReleaseLookPayload(owner=second_owner),
                "release_second",
            )
        )
        self.assertTrue(released.data.released)

    def test_actions_use_only_advertised_provider_operations_and_read_back(self):
        button = ax_element(
            "AXButton",
            actions=(
                MacAxNativeAction.PRESS.value,
                MacAxNativeAction.SHOW_MENU.value,
            ),
        )
        worker, backend = worker_for(button)
        response = observe(worker)
        owner, element = owner_and_element(response)

        right_click = worker.send(
            request(
                AxCommand.DISPATCH_SEMANTIC,
                AxDispatchSemanticPayload(
                    transaction_id="txn_mac_right_click",
                    action_index=0,
                    owner=owner,
                    element=element,
                    action=ClickAction(
                        action="click",
                        target=SemanticRefTarget(ref="@e1"),
                        button=MouseButton.RIGHT,
                    ),
                ),
                "right_click",
            )
        )
        self.assertTrue(right_click.ok)
        self.assertEqual(
            right_click.data.provider_operation,
            SemanticActionName.SHOW_MENU,
        )
        self.assertEqual(
            backend.performed[-1][1],
            MacAxNativeAction.SHOW_MENU.value,
        )
        self.assertTrue(right_click.native_call_started)
        self.assertTrue(right_click.native_call_completed)

        performed_count = len(backend.performed)
        middle_click = worker.send(
            request(
                AxCommand.DISPATCH_SEMANTIC,
                AxDispatchSemanticPayload(
                    transaction_id="txn_mac_middle_click",
                    action_index=0,
                    owner=owner,
                    element=element,
                    action=ClickAction(
                        action="click",
                        target=SemanticRefTarget(ref="@e1"),
                        button=MouseButton.MIDDLE,
                    ),
                ),
                "middle_click",
            )
        )
        self.assertEqual(
            middle_click.error.code,
            AxWorkerErrorCode.OPERATION_UNSUPPORTED,
        )
        self.assertFalse(middle_click.native_call_started)
        self.assertEqual(len(backend.performed), performed_count)

        multi_click = worker.send(
            request(
                AxCommand.DISPATCH_SEMANTIC,
                AxDispatchSemanticPayload(
                    transaction_id="txn_mac_multi_click",
                    action_index=0,
                    owner=owner,
                    element=element,
                    action=ClickAction(
                        action="click",
                        target=SemanticRefTarget(ref="@e1"),
                        count=2,
                    ),
                ),
                "multi_click",
            )
        )
        self.assertEqual(
            multi_click.error.code,
            AxWorkerErrorCode.OPERATION_UNSUPPORTED,
        )
        self.assertFalse(multi_click.native_call_started)

    def test_text_and_repeated_increment_use_native_ax_without_input_fallback(self):
        text = ax_element(
            "AXTextField",
            value="old",
            settable=(MacAxAttribute.VALUE,),
        )
        worker, backend = worker_for(text)
        response = observe(worker)
        owner, element = owner_and_element(response)
        typed = worker.send(
            request(
                AxCommand.DISPATCH_SEMANTIC,
                AxDispatchSemanticPayload(
                    transaction_id="txn_mac_text",
                    action_index=0,
                    owner=owner,
                    element=element,
                    action=SetTextAction(
                        action="set_text",
                        target=SemanticRefTarget(ref="@e1"),
                        text="new value",
                    ),
                ),
                "set_text",
            )
        )
        self.assertTrue(typed.ok)
        self.assertEqual(typed.data.provider_readback, {"value": "new value"})
        self.assertEqual(backend.set_values[-1][1:], (MacAxAttribute.VALUE, "new value"))

        incrementor = ax_element(
            "AXIncrementor",
            value=1,
            actions=(MacAxNativeAction.INCREMENT.value,),
        )
        worker, backend = worker_for(incrementor)
        response = observe(worker, suffix="increment_observe")
        owner, element = owner_and_element(response)
        incremented = worker.send(
            request(
                AxCommand.DISPATCH_SEMANTIC,
                AxDispatchSemanticPayload(
                    transaction_id="txn_mac_increment",
                    action_index=0,
                    owner=owner,
                    element=element,
                    action=IncrementAction(
                        action="increment",
                        target=SemanticRefTarget(ref="@e1"),
                        amount=3,
                    ),
                ),
                "increment",
            )
        )
        self.assertTrue(incremented.ok)
        self.assertEqual(len(backend.performed), 3)
        self.assertEqual(incremented.data.provider_readback, {"value": 4})

    def test_native_dispatch_fault_preserves_causal_start_facts(self):
        root = ax_element(
            "AXButton",
            actions=(MacAxNativeAction.PRESS.value,),
        )
        worker, backend = worker_for(root)
        response = observe(worker)
        owner, element = owner_and_element(response)
        backend.fail_action = MacAxNativeError(
            code=AxWorkerErrorCode.NATIVE_ERROR,
            category="ax_cannot_complete:perform_action",
            message="native operation did not complete",
        )
        failed = worker.send(
            request(
                AxCommand.DISPATCH_SEMANTIC,
                AxDispatchSemanticPayload(
                    transaction_id="txn_mac_fault",
                    action_index=0,
                    owner=owner,
                    element=element,
                    action=ClickAction(
                        action="click",
                        target=SemanticRefTarget(ref="@e1"),
                    ),
                ),
                "native_fault",
            )
        )
        self.assertFalse(failed.ok)
        self.assertTrue(failed.native_call_started)
        self.assertTrue(failed.native_call_completed)
        self.assertEqual(failed.error.code, AxWorkerErrorCode.NATIVE_ERROR)

    def test_readback_fault_does_not_erase_known_mutation_acceptance(self):
        text = ax_element(
            "AXTextField",
            value="before",
            settable=(MacAxAttribute.VALUE,),
        )
        worker, backend = worker_for(text)
        response = observe(worker)
        owner, element = owner_and_element(response)
        backend.fail_readback_after_mutation = True
        result = worker.send(
            request(
                AxCommand.DISPATCH_SEMANTIC,
                AxDispatchSemanticPayload(
                    transaction_id="txn_mac_readback_fault",
                    action_index=0,
                    owner=owner,
                    element=element,
                    action=SetTextAction(
                        action="set_text",
                        target=SemanticRefTarget(ref="@e1"),
                        text="after",
                    ),
                ),
                "readback_fault",
            )
        )
        self.assertTrue(result.ok)
        self.assertTrue(result.data.provider_accepted)
        self.assertEqual(result.data.provider_readback, {"accepted": True})
        self.assertTrue(result.native_call_completed)

    def test_deadline_and_unretained_observation_fail_closed(self):
        worker, _ = worker_for(ax_element("AXApplication"))
        expired = worker.send(
            request(
                AxCommand.PROBE,
                AxProbePayload(),
                "expired",
                deadline=1,
            )
        )
        self.assertEqual(expired.error.code, AxWorkerErrorCode.DEADLINE_EXCEEDED)

        unretained = observe(worker, retain=False, suffix="unretained")
        self.assertTrue(unretained.ok)
        self.assertIsInstance(unretained.data.look_id, UnsetType)

    def test_production_factory_is_picklable_and_platform_safe(self):
        factory = pickle.loads(pickle.dumps(mac_ax_semantic_handler_factory))
        worker = factory(7)
        self.addCleanup(worker.close)
        self.assertEqual(worker.generation, 7)
        probe = worker.send(
            AxRequestEnvelope(
                contract_version=CONTRACT_VERSION,
                request_id="req_mac_factory",
                command=AxCommand.PROBE,
                absolute_deadline_monotonic_ns=10**20,
                worker_generation=7,
                payload=AxProbePayload(provider=MACOS_AX_PROVIDER),
            )
        )
        self.assertTrue(probe.ok)
        self.assertEqual(probe.data.provider, MACOS_AX_PROVIDER)
        self.assertIn("ax_invoke", probe.data.capabilities)

    def test_attribute_value_fixture_distinguishes_absent_and_unsupported(self):
        self.assertEqual(
            MacAxAttributeValue.no_value().state,
            MacAxAttributeState.NO_VALUE,
        )
        self.assertEqual(
            MacAxAttributeValue.unsupported().state,
            MacAxAttributeState.UNSUPPORTED,
        )

    def test_pyobjc_backend_decodes_ax_geometry_values(self):
        class FakeApplicationServices:
            kAXErrorSuccess = 0
            kAXErrorIllegalArgument = -1
            kAXErrorAttributeUnsupported = -2
            kAXErrorNoValue = -3
            kAXErrorNotImplemented = -4
            kAXValueCGPointType = 1
            kAXValueCGSizeType = 2

            @staticmethod
            def AXUIElementSetMessagingTimeout(_element, _seconds):
                return 0

            @staticmethod
            def AXUIElementCopyAttributeValue(_element, name, _output):
                return 0, ("encoded", name)

            @staticmethod
            def AXValueGetType(value):
                return (
                    1
                    if value[1] == MacAxAttribute.POSITION.value
                    else 2
                )

            @staticmethod
            def AXValueGetValue(_value, value_type, _output):
                return True, ((1.5, 2.5) if value_type == 1 else (30.0, 40.0))

        backend = object.__new__(PyObjCMacAxBackend)
        backend._ax = FakeApplicationServices()
        backend._appkit = object()
        backend._import_error = False
        backend._monotonic_ns = lambda: 1
        position = backend.attribute(object(), MacAxAttribute.POSITION, 1_000)
        size = backend.attribute(object(), MacAxAttribute.SIZE, 1_000)
        self.assertEqual(position.value, (1.5, 2.5))
        self.assertEqual(size.value, (30.0, 40.0))

    def test_desktop_root_filters_processes_that_cannot_answer_ax(self):
        class RunningApplication:
            def __init__(self, pid: int, terminated: bool = False) -> None:
                self.pid = pid
                self.terminated = terminated

            def processIdentifier(self):
                return self.pid

            def isTerminated(self):
                return self.terminated

        class Workspace:
            @staticmethod
            def sharedWorkspace():
                return Workspace()

            @staticmethod
            def runningApplications():
                return [
                    RunningApplication(1),
                    RunningApplication(2),
                    RunningApplication(3, terminated=True),
                ]

        class ApplicationServices:
            @staticmethod
            def AXUIElementCreateApplication(pid):
                return pid

        class DesktopBackend(PyObjCMacAxBackend):
            def attribute(self, element, name, deadline_ns):
                if element == 2:
                    raise MacAxNativeError(
                        code=AxWorkerErrorCode.NATIVE_ERROR,
                        category="ax_cannot_complete:copy_attribute",
                        message="application did not answer AX",
                    )
                return MacAxAttributeValue.present("AXApplication")

        backend = object.__new__(DesktopBackend)
        backend._ax = ApplicationServices()
        backend._appkit = type("AppKit", (), {
            "NSWorkspace": Workspace, "NSRunLoop": mock.Mock(), "NSDate": mock.Mock(),
        })
        backend._import_error = False
        backend._monotonic_ns = lambda: 1
        desktop = backend.resolve_root(
            NativeRootLocator(
                provider=MACOS_AX_PROVIDER,
                provider_generation=1,
                provider_identity="desktop",
                native_surface_identity="desktop",
            ),
            1_000,
        )
        children = PyObjCMacAxBackend.children(backend, desktop, 10, 1_000)
        self.assertEqual(children.values, (1,))
        self.assertEqual(children.total_count, 1)

    def test_pyobjc_child_range_is_bounded_before_native_copy(self):
        class ApplicationServices:
            kAXErrorSuccess = 0
            kAXErrorIllegalArgument = -1
            kAXErrorAttributeUnsupported = -2
            kAXErrorNoValue = -3
            kAXErrorNotImplemented = -4
            requested = None

            @staticmethod
            def AXUIElementSetMessagingTimeout(_element, _seconds):
                return 0

            @staticmethod
            def AXUIElementGetAttributeValueCount(_element, _name, _output):
                return 0, 6_000

            @classmethod
            def AXUIElementCopyAttributeValues(
                cls,
                _element,
                _name,
                _start,
                count,
                _output,
            ):
                cls.requested = count
                return 0, tuple(range(count))

        backend = object.__new__(PyObjCMacAxBackend)
        backend._ax = ApplicationServices()
        backend._appkit = object()
        backend._import_error = False
        backend._monotonic_ns = lambda: 1
        children = backend.children(object(), 4_999, 1_000)
        self.assertEqual(len(children.values), 4_999)
        self.assertEqual(children.total_count, 6_000)
        self.assertEqual(ApplicationServices.requested, 4_999)


if __name__ == "__main__":
    unittest.main()
