from __future__ import annotations

import pickle
import platform
import unittest
from dataclasses import dataclass, field
from pathlib import Path
from unittest import mock

from computer_controller.contracts.actions import (
    ClickAction,
    FocusAction,
    IncrementAction,
    PressAction,
    ScrollAction,
    ScrollDirection,
    SetTextAction,
    SetValueAction,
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
from computer_controller.platforms.linux.semantic import (
    LINUX_ATSPI_PROVIDER,
    AtspiActionDescriptor,
    AtspiChildren,
    AtspiTextValue,
    LinuxAtspiDeadlineExceeded,
    LinuxAtspiNativeError,
    LinuxAtspiSemanticWorker,
    PyGObjectAtspiBackend,
    _linux_process_generation,
    linux_atspi_semantic_handler_factory,
)
from computer_controller.platforms.native_window_identity import (
    NativeWindowIdentityMap,
)


@dataclass
class NativeNode:
    identity: str
    role: str
    name: str | None = None
    description: str | None = None
    attributes: dict[str, str] = field(default_factory=dict)
    states: set[str] = field(default_factory=lambda: {"enabled", "visible", "showing"})
    interfaces: set[str] = field(default_factory=lambda: {"component"})
    action_names: list[str] = field(default_factory=list)
    children: list["NativeNode"] = field(default_factory=list)
    text: str | None = None
    value: float | None = None
    bounds: tuple[float, float, float, float] | None = (1, 2, 30, 40)


class FakeAtspiBackend:
    def __init__(self, root: NativeNode, *, ready: bool = True) -> None:
        self.root = root
        self.ready = ready
        self.calls: list[tuple] = []
        self.failures: dict[str, LinuxAtspiNativeError] = {}

    def is_ready(self, deadline_ns: int | None = None) -> bool:
        return self.ready

    def resolve_root(self, root: NativeRootLocator, deadline_ns: int) -> object:
        self._fail("resolve_root")
        if root.provider != LINUX_ATSPI_PROVIDER:
            raise LinuxAtspiNativeError(
                code=AxWorkerErrorCode.ROOT_NOT_FOUND,
                category="root_not_found",
                message="root not found",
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
                provider=LINUX_ATSPI_PROVIDER,
                provider_identity="atspi:desktop",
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
                provider=LINUX_ATSPI_PROVIDER,
                provider_identity="atspi:1234:1:window-token:fixture",
                native_surface_identity="window-token:fixture",
                pid=1234,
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

    def role_name(self, element: NativeNode, deadline_ns: int) -> str:
        self._fail("role_name")
        return element.role

    def name(self, element: NativeNode, deadline_ns: int) -> str | None:
        self._fail("name")
        return element.name

    def description(self, element: NativeNode, deadline_ns: int) -> str | None:
        self._fail("description")
        return element.description

    def attributes(self, element: NativeNode, deadline_ns: int):
        self._fail("attributes")
        return element.attributes

    def states(self, element: NativeNode, deadline_ns: int) -> frozenset[str]:
        self._fail("states")
        return frozenset(element.states)

    def interfaces(self, element: NativeNode, deadline_ns: int) -> frozenset[str]:
        self._fail("interfaces")
        return frozenset(element.interfaces)

    def actions(self, element: NativeNode, deadline_ns: int):
        self._fail("actions")
        return tuple(
            AtspiActionDescriptor(index=index, name=name)
            for index, name in enumerate(element.action_names)
        )

    def children(self, element: NativeNode, limit: int, deadline_ns: int) -> AtspiChildren:
        self._fail("children")
        self.calls.append(("children", element.identity, limit))
        return AtspiChildren(tuple(element.children[:limit]), len(element.children))

    def text(self, element: NativeNode, limit: int, deadline_ns: int) -> AtspiTextValue:
        self._fail("text")
        self.calls.append(("text", element.identity, limit))
        if "text" not in element.interfaces:
            return AtspiTextValue(supported=False)
        value = element.text or ""
        return AtspiTextValue(True, value[:limit], len(value))

    def value(self, element: NativeNode, deadline_ns: int) -> float | None:
        self._fail("value")
        self.calls.append(("value", element.identity))
        return element.value if "value" in element.interfaces else None

    def bounds(self, element: NativeNode, deadline_ns: int):
        self._fail("bounds")
        return element.bounds

    def identity_hint(self, element: NativeNode, deadline_ns: int) -> str:
        self._fail("identity_hint")
        return element.identity

    def perform_action(self, element: NativeNode, index: int, deadline_ns: int) -> None:
        self.calls.append(("perform_action", element.identity, index))
        self._fail("perform_action")
        action = element.action_names[index].replace("-", "_").replace(" ", "_")
        if action == "expand":
            element.states.discard("collapsed")
            element.states.add("expanded")
        elif action == "collapse":
            element.states.discard("expanded")
            element.states.add("collapsed")
        elif action in {"increment", "increase"}:
            element.value = (element.value or 0) + 1
        elif action in {"decrement", "decrease"}:
            element.value = (element.value or 0) - 1

    def grab_focus(self, element: NativeNode, deadline_ns: int) -> None:
        self.calls.append(("grab_focus", element.identity))
        self._fail("grab_focus")
        element.states.add("focused")

    def set_text(self, element: NativeNode, value: str, deadline_ns: int) -> None:
        self.calls.append(("set_text", element.identity, value))
        self._fail("set_text")
        element.text = value

    def set_value(self, element: NativeNode, value: float, deadline_ns: int) -> None:
        self.calls.append(("set_value", element.identity, value))
        self._fail("set_value")
        element.value = value

    def _fail(self, operation: str) -> None:
        failure = self.failures.get(operation)
        if failure is not None:
            raise failure


def provider_root() -> NativeRootLocator:
    return NativeRootLocator(
        provider=LINUX_ATSPI_PROVIDER,
        provider_generation=1,
        provider_identity="pid:1234",
        native_surface_identity="application:1234",
        pid=1234,
        process_generation=1,
    )


def make_button() -> NativeNode:
    return NativeNode(
        identity="button-ok",
        role="push button",
        name="OK",
        states={"enabled", "visible", "showing", "focusable"},
        interfaces={"component", "action"},
        action_names=["click"],
    )


def worker_for(
    root: NativeNode,
    *,
    ready: bool = True,
    looks_max: int = 8,
) -> tuple[LinuxAtspiSemanticWorker, FakeAtspiBackend]:
    backend = FakeAtspiBackend(root, ready=ready)
    return (
        LinuxAtspiSemanticWorker(
            generation=1,
            backend=backend,
            monotonic_ns=lambda: 0,
            looks_max=looks_max,
        ),
        backend,
    )


def send(worker, command, payload, suffix, *, deadline=10_000_000_000):
    return worker.send(
        AxRequestEnvelope(
            contract_version=CONTRACT_VERSION,
            request_id=f"req_lnx_{suffix}",
            command=command,
            absolute_deadline_monotonic_ns=deadline,
            worker_generation=worker.generation,
            payload=payload,
        )
    )


def observe(worker, *, max_nodes=100, max_depth=20, retain=True, value_limit=256):
    return send(
        worker,
        AxCommand.OBSERVE_SEMANTIC,
        AxObserveSemanticPayload(
            root=provider_root(),
            view=SemanticView.TREE,
            roles=[],
            states=[],
            retain_look=retain,
            max_nodes=max_nodes,
            max_depth=max_depth,
            name_limit=128,
            description_limit=256,
            value_limit=value_limit,
            context_name_limit=128,
        ),
        f"observe_{max_nodes}_{max_depth}_{int(retain)}",
    )


def owner_and_element(worker, tree, index=0):
    node = tree.nodes[index]
    owner = NativeLookOwner(
        look_id=tree.look_id,
        owner_slot_id=worker.slot_id,
        owner_worker_generation=worker.generation,
        provider_generation=1,
        root_id="root_lnx_test",
        root_generation=1,
        resource_epoch=0,
    )
    return owner, NativeElementLocator(
        look_id=tree.look_id,
        native_element_token=node.native_element_token,
        provider_node_identity=node.provider_node_identity,
    )


class LinuxAtspiConformanceTests(
    SemanticProviderConformanceMixin,
    unittest.TestCase,
):
    def make_semantic_provider_client(self):
        worker, _ = worker_for(make_button())
        return worker

    def semantic_provider_root(self):
        return provider_root()


class LinuxAtspiSemanticProviderTests(unittest.TestCase):
    def test_worker_enumerates_semantic_roots_for_http_discovery(self):
        worker, _ = worker_for(make_button())
        response = send(
            worker,
            AxCommand.ENUMERATE_ROOTS,
            AxEnumerateRootsPayload(
                provider=LINUX_ATSPI_PROVIDER,
                include_transient=False,
            ),
            "enumerate_roots",
        )
        self.assertTrue(response.ok, response.error)
        self.assertEqual(response.data.provider_generation, 1)
        self.assertEqual(
            [root.kind for root in response.data.roots],
            [RootKind.DESKTOP, RootKind.WINDOW],
        )

    def test_native_enumeration_forms_resolvable_descriptors(self):
        backend = object.__new__(PyGObjectAtspiBackend)
        desktop = object()
        application = mock.Mock()
        application.get_process_id.return_value = 1234
        window = object()
        backend._atspi = mock.Mock()
        backend._atspi.get_desktop.return_value = desktop
        backend._process_generation = lambda pid: 77
        backend._require_ready = mock.Mock()
        backend._call = lambda operation, deadline, callback: callback()
        backend.children = lambda element, limit, deadline: AtspiChildren(
            (application,), 1
        )
        backend.states = lambda element, deadline: (
            frozenset({"active"})
            if element is application
            else frozenset({"focused", "visible"})
        )
        backend.name = lambda element, deadline: (
            "Fixture" if element is application else "Main"
        )
        backend._window_children = lambda element, deadline: [window]
        backend.role_name = lambda element, deadline: "frame"
        backend.identity_hint = lambda element, deadline: "main-window"
        backend.bounds = lambda element, deadline: (10, 20, 300, 200)

        roots = backend.enumerate_roots(
            pid=None,
            include_transient=False,
            deadline_ns=1_000,
        )
        window_root = next(root for root in roots if root.kind == RootKind.WINDOW)
        self.assertEqual(
            window_root.native_surface_identity,
            "accessible-id:main-window",
        )
        self.assertEqual(window_root.pid, 1234)
        self.assertEqual(window_root.process_generation, 77)
        self.assertTrue(window_root.active)
        self.assertTrue(window_root.focused)

    def test_active_application_does_not_guess_first_window_is_active(self):
        backend = object.__new__(PyGObjectAtspiBackend)
        desktop = object()
        application = mock.Mock()
        application.get_process_id.return_value = 1234
        window = object()
        backend._atspi = mock.Mock()
        backend._atspi.get_desktop.return_value = desktop
        backend._process_generation = lambda pid: 77
        backend._require_ready = mock.Mock()
        backend._call = lambda operation, deadline, callback: callback()
        backend.children = lambda element, limit, deadline: AtspiChildren(
            (application,), 1
        )
        backend.states = lambda element, deadline: (
            frozenset({"active"}) if element is application else frozenset()
        )
        backend.name = lambda element, deadline: "Fixture"
        backend._window_children = lambda element, deadline: [window]
        backend.role_name = lambda element, deadline: "frame"
        backend.identity_hint = lambda element, deadline: "main-window"
        backend.bounds = lambda element, deadline: (10, 20, 300, 200)

        roots = backend.enumerate_roots(
            pid=None,
            include_transient=False,
            deadline_ns=1_000,
        )

        window_root = next(root for root in roots if root.kind == RootKind.WINDOW)
        self.assertFalse(window_root.active)
        self.assertFalse(window_root.focused)

    def test_windows_without_accessible_ids_use_non_retargetable_tokens(self):
        backend = object.__new__(PyGObjectAtspiBackend)
        tokens = iter(("window-a", "window-b"))
        backend._window_identities = NativeWindowIdentityMap(
            prefix="window-token",
            token_source=lambda: next(tokens),
        )
        desktop = object()
        application = mock.Mock()
        application.get_process_id.return_value = 1234
        window_a = object()
        window_b = object()
        current_windows = [window_a]
        backend._atspi = mock.Mock()
        backend._atspi.get_desktop.return_value = desktop
        backend._process_generation = lambda pid: 77
        backend._require_ready = mock.Mock()
        backend._call = lambda operation, deadline, callback: callback()
        backend.children = lambda element, limit, deadline: AtspiChildren(
            (application,), 1
        )
        backend.states = lambda element, deadline: (
            frozenset({"active"})
            if element is application
            else frozenset({"focused", "visible"})
        )
        backend.name = lambda element, deadline: (
            "Fixture" if element is application else "Window"
        )
        backend._window_children = lambda element, deadline: list(current_windows)
        backend.role_name = lambda element, deadline: "frame"
        backend.identity_hint = lambda element, deadline: None
        backend.bounds = lambda element, deadline: (10, 20, 300, 200)

        def window_identity():
            roots = backend.enumerate_roots(
                pid=None,
                include_transient=False,
                deadline_ns=1_000,
            )
            return next(
                root.native_surface_identity
                for root in roots
                if root.kind == RootKind.WINDOW
            )

        first = window_identity()
        reordered = window_identity()
        current_windows[0] = window_b
        replacement = window_identity()

        self.assertEqual(first, reordered)
        self.assertNotEqual(first, replacement)
        self.assertTrue(first.startswith("window-token:"))

    def test_readiness_controls_probe_and_native_commands(self):
        worker, _ = worker_for(make_button(), ready=False)
        probe = send(
            worker,
            AxCommand.PROBE,
            AxProbePayload(provider=LINUX_ATSPI_PROVIDER),
            "probe_unready",
        )
        self.assertTrue(probe.ok)
        self.assertFalse(probe.data.ready)
        refused = observe(worker)
        self.assertFalse(refused.ok)
        self.assertEqual(refused.error.code, AxWorkerErrorCode.PROVIDER_UNAVAILABLE)

    def test_traversal_is_bounded_and_topology_stays_valid(self):
        root = NativeNode("root", "application")
        root.children = [make_button(), NativeNode("label", "label", name="Label")]
        worker, backend = worker_for(root)
        result = observe(worker, max_nodes=2).data
        self.assertEqual(len(result.nodes), 2)
        self.assertEqual(result.nodes[0].child_indices, [1])
        self.assertEqual(result.nodes[1].parent_index, 0)
        self.assertTrue(result.truncated)
        self.assertEqual(result.truncation_reason, TruncationReason.NODE_LIMIT)
        self.assertIn(0, result.frontier_indices)
        self.assertIn(("children", "root", 1), backend.calls)

    def test_depth_limit_retains_an_explicit_frontier(self):
        leaf = make_button()
        child = NativeNode("child", "panel", children=[leaf])
        root = NativeNode("root", "application", children=[child])
        worker, _ = worker_for(root)
        result = observe(worker, max_depth=1).data
        self.assertEqual(len(result.nodes), 2)
        self.assertEqual(result.truncation_reason, TruncationReason.DEPTH_LIMIT)
        self.assertEqual(result.frontier_indices, [1])

    def test_incomplete_child_read_is_a_field_frontier(self):
        root = NativeNode("root", "application", children=[make_button()])
        worker, backend = worker_for(root)
        backend.failures["children"] = LinuxAtspiNativeError(
            code=AxWorkerErrorCode.NATIVE_ERROR,
            category="child_fault",
            message="child fault",
        )
        result = observe(worker).data
        self.assertEqual(len(result.nodes), 1)
        self.assertTrue(result.truncated)
        self.assertEqual(result.truncation_reason, TruncationReason.FIELD_LIMIT)
        self.assertEqual(result.frontier_indices, [0])

    def test_protected_text_is_redacted_without_native_value_reads(self):
        password = NativeNode(
            "password",
            "password text",
            name="Password",
            states={"enabled", "editable", "focusable"},
            interfaces={"component", "text", "editabletext", "value"},
            text="do-not-export",
            value=123,
        )
        worker, backend = worker_for(password)
        node = observe(worker).data.nodes[0]
        self.assertTrue(node.protected)
        self.assertEqual(node.text.status, ProtectedFieldState.REDACTED)
        self.assertEqual(node.value.status, ProtectedFieldState.REDACTED)
        self.assertNotIn(SemanticActionName.SET_TEXT, node.actions)
        self.assertNotIn(SemanticActionName.SET_VALUE, node.actions)
        self.assertFalse(any(call[0] in {"text", "value"} for call in backend.calls))

    def test_failed_protection_metadata_fails_closed(self):
        text = NativeNode(
            "possibly-protected",
            "text",
            states={"enabled", "editable"},
            interfaces={"text", "editabletext", "value"},
            text="must-not-export",
            value=123,
        )
        worker, backend = worker_for(text)
        backend.failures["attributes"] = LinuxAtspiNativeError(
            code=AxWorkerErrorCode.NATIVE_ERROR,
            category="attribute_fault",
            message="attribute fault",
        )

        node = observe(worker).data.nodes[0]

        self.assertTrue(node.protected)
        self.assertEqual(node.text.status, ProtectedFieldState.REDACTED)
        self.assertEqual(node.value.status, ProtectedFieldState.REDACTED)
        self.assertNotIn(SemanticActionName.SET_TEXT, node.actions)
        self.assertNotIn(SemanticActionName.SET_VALUE, node.actions)
        self.assertFalse(any(call[0] in {"text", "value"} for call in backend.calls))

    def test_fields_are_bounded_and_unicode_text_uses_character_counts(self):
        node = NativeNode(
            "unicode",
            "text",
            name="n" * 200,
            description="d" * 300,
            interfaces={"text"},
            text="A😀界B",
        )
        worker, _ = worker_for(node)
        result = observe(worker, value_limit=3).data
        public = result.nodes[0]
        self.assertEqual(len(public.name.value), 128)
        self.assertTrue(public.name.truncated)
        self.assertEqual(public.name.original_length, 200)
        self.assertEqual(public.text.value, "A😀界")
        self.assertTrue(public.text.truncated)
        self.assertEqual(public.text.original_length, 4)
        self.assertEqual(result.truncation_reason, TruncationReason.FIELD_LIMIT)

    def test_capabilities_come_from_interfaces_and_machine_action_names(self):
        node = NativeNode(
            "capabilities",
            "push button",
            states={"enabled", "focusable", "editable"},
            interfaces={"component", "action", "editabletext", "value"},
            action_names=[
                "click",
                "activate",
                "expand",
                "collapse",
                "show-context-menu",
                "open",
            ],
        )
        worker, _ = worker_for(node)
        actions = set(observe(worker).data.nodes[0].actions)
        self.assertEqual(
            actions,
            {
                SemanticActionName.PRESS,
                SemanticActionName.INVOKE,
                SemanticActionName.EXPAND,
                SemanticActionName.COLLAPSE,
                SemanticActionName.SHOW_MENU,
                SemanticActionName.FOCUS,
                SemanticActionName.SET_TEXT,
                SemanticActionName.SET_VALUE,
            },
        )

    def test_native_action_text_value_and_focus_dispatch_read_back(self):
        node = NativeNode(
            "control",
            "spin button",
            states={"enabled", "focusable", "editable"},
            interfaces={"component", "action", "editabletext", "text", "value"},
            action_names=["click", "increment"],
            text="before",
            value=2,
        )
        worker, backend = worker_for(node)
        tree = observe(worker).data
        owner, element = owner_and_element(worker, tree)
        actions = (
            PressAction(action="press", target=SemanticRefTarget(ref="@e1")),
            FocusAction(action="focus", target=SemanticRefTarget(ref="@e1")),
            SetTextAction(
                action="set_text",
                target=SemanticRefTarget(ref="@e1"),
                text="after😀",
            ),
            SetValueAction(
                action="set_value",
                target=SemanticRefTarget(ref="@e1"),
                value=7.5,
            ),
            IncrementAction(
                action="increment",
                target=SemanticRefTarget(ref="@e1"),
                amount=2,
            ),
        )
        results = []
        for index, action in enumerate(actions):
            result = send(
                worker,
                AxCommand.DISPATCH_SEMANTIC,
                AxDispatchSemanticPayload(
                    transaction_id="txn_lnx_dispatch",
                    action_index=index,
                    owner=owner,
                    element=element,
                    action=action,
                ),
                f"dispatch_{index}",
            )
            self.assertTrue(result.ok, result.error)
            self.assertTrue(result.native_call_started)
            self.assertTrue(result.native_call_completed)
            results.append(result.data)
        self.assertEqual(node.text, "after😀")
        self.assertEqual(node.value, 9.5)
        self.assertIn("focused", node.states)
        self.assertEqual(results[2].provider_readback["value"], "after😀")
        self.assertEqual(results[-1].provider_readback["value"], 9.5)
        self.assertFalse(any(call[0].startswith("pointer") for call in backend.calls))

    def test_non_numeric_set_value_refuses_before_native_call(self):
        node = NativeNode(
            "value",
            "slider",
            interfaces={"value"},
            value=1,
        )
        worker, backend = worker_for(node)
        tree = observe(worker).data
        owner, element = owner_and_element(worker, tree)
        result = send(
            worker,
            AxCommand.DISPATCH_SEMANTIC,
            AxDispatchSemanticPayload(
                transaction_id="txn_lnx_bad_value",
                action_index=0,
                owner=owner,
                element=element,
                action=SetValueAction(
                    action="set_value",
                    target=SemanticRefTarget(ref="@e1"),
                    value="not numeric",
                ),
            ),
            "bad_value",
        )
        self.assertFalse(result.ok)
        self.assertEqual(result.error.code, AxWorkerErrorCode.OPERATION_UNSUPPORTED)
        self.assertFalse(result.native_call_started)
        self.assertFalse(any(call[0] == "set_value" for call in backend.calls))

    def test_semantic_click_respects_button_and_count_contract(self):
        node = NativeNode(
            "menu",
            "menu item",
            interfaces={"action"},
            action_names=["click", "show-context-menu"],
        )
        worker, backend = worker_for(node)
        tree = observe(worker).data
        owner, element = owner_and_element(worker, tree)
        right = send(
            worker,
            AxCommand.DISPATCH_SEMANTIC,
            AxDispatchSemanticPayload(
                transaction_id="txn_lnx_right",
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
        self.assertTrue(right.ok)
        self.assertEqual(right.data.provider_operation, SemanticActionName.SHOW_MENU)
        multi = send(
            worker,
            AxCommand.DISPATCH_SEMANTIC,
            AxDispatchSemanticPayload(
                transaction_id="txn_lnx_multi",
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
        self.assertFalse(multi.ok)
        self.assertEqual(multi.error.code, AxWorkerErrorCode.OPERATION_UNSUPPORTED)
        self.assertEqual(
            [call for call in backend.calls if call[0] == "perform_action"],
            [("perform_action", "menu", 1)],
        )

    def test_dispatch_fault_preserves_native_start_and_return_facts(self):
        worker, backend = worker_for(make_button())
        tree = observe(worker).data
        owner, element = owner_and_element(worker, tree)
        backend.failures["perform_action"] = LinuxAtspiNativeError(
            code=AxWorkerErrorCode.NATIVE_ERROR,
            category="atspi_action_fault",
            message="action fault",
        )
        result = send(
            worker,
            AxCommand.DISPATCH_SEMANTIC,
            AxDispatchSemanticPayload(
                transaction_id="txn_lnx_fault",
                action_index=0,
                owner=owner,
                element=element,
                action=PressAction(
                    action="press", target=SemanticRefTarget(ref="@e1")
                ),
            ),
            "dispatch_fault",
        )
        self.assertFalse(result.ok)
        self.assertTrue(result.native_call_started)
        self.assertTrue(result.native_call_completed)

    def test_dispatch_deadline_is_unknown_completion(self):
        worker, backend = worker_for(make_button())
        tree = observe(worker).data
        owner, element = owner_and_element(worker, tree)
        backend.failures["perform_action"] = LinuxAtspiDeadlineExceeded()
        result = send(
            worker,
            AxCommand.DISPATCH_SEMANTIC,
            AxDispatchSemanticPayload(
                transaction_id="txn_lnx_deadline",
                action_index=0,
                owner=owner,
                element=element,
                action=PressAction(
                    action="press", target=SemanticRefTarget(ref="@e1")
                ),
            ),
            "dispatch_deadline",
        )
        self.assertFalse(result.ok)
        self.assertEqual(result.error.code, AxWorkerErrorCode.DEADLINE_EXCEEDED)
        self.assertTrue(result.native_call_started)
        self.assertFalse(result.native_call_completed)

    def test_native_timeout_is_also_unknown_completion(self):
        worker, backend = worker_for(make_button())
        tree = observe(worker).data
        owner, element = owner_and_element(worker, tree)
        backend.failures["perform_action"] = LinuxAtspiNativeError(
            code=AxWorkerErrorCode.NATIVE_ERROR,
            category="atspi_timeout:do_action",
            message="native timeout",
            native_call_completed=False,
        )
        result = send(
            worker,
            AxCommand.DISPATCH_SEMANTIC,
            AxDispatchSemanticPayload(
                transaction_id="txn_lnx_native_timeout",
                action_index=0,
                owner=owner,
                element=element,
                action=PressAction(
                    action="press", target=SemanticRefTarget(ref="@e1")
                ),
            ),
            "native_timeout",
        )
        self.assertFalse(result.ok)
        self.assertTrue(result.native_call_started)
        self.assertFalse(result.native_call_completed)

    def test_directional_scroll_uses_advertised_action_and_amount(self):
        node = NativeNode(
            "scrollable",
            "scroll pane",
            interfaces={"action"},
            action_names=["scroll-down"],
        )
        worker, backend = worker_for(node)
        tree = observe(worker).data
        owner, element = owner_and_element(worker, tree)
        result = send(
            worker,
            AxCommand.DISPATCH_SEMANTIC,
            AxDispatchSemanticPayload(
                transaction_id="txn_lnx_scroll",
                action_index=0,
                owner=owner,
                element=element,
                action=ScrollAction(
                    action="scroll",
                    target=SemanticRefTarget(ref="@e1"),
                    direction=ScrollDirection.DOWN,
                    amount=3,
                ),
            ),
            "scroll",
        )
        self.assertTrue(result.ok, result.error)
        self.assertEqual(
            [call for call in backend.calls if call[0] == "perform_action"],
            [("perform_action", "scrollable", 0)] * 3,
        )

    def test_readback_exception_does_not_erase_known_acceptance(self):
        node = NativeNode(
            "value",
            "slider",
            interfaces={"value"},
            value=1,
        )
        worker, backend = worker_for(node)
        tree = observe(worker).data
        owner, element = owner_and_element(worker, tree)
        original_value = backend.value

        def value_with_readback_failure(element, deadline_ns):
            if element.value == 2:
                raise RuntimeError("readback transport failed")
            return original_value(element, deadline_ns)

        backend.value = value_with_readback_failure
        result = send(
            worker,
            AxCommand.DISPATCH_SEMANTIC,
            AxDispatchSemanticPayload(
                transaction_id="txn_lnx_readback_failure",
                action_index=0,
                owner=owner,
                element=element,
                action=SetValueAction(
                    action="set_value",
                    target=SemanticRefTarget(ref="@e1"),
                    value=2,
                ),
            ),
            "readback_failure",
        )
        self.assertTrue(result.ok)
        self.assertTrue(result.data.provider_accepted)
        self.assertEqual(result.data.provider_readback, {"accepted": True})

    def test_look_retention_is_bounded_and_exact(self):
        worker, _ = worker_for(make_button(), looks_max=2)
        trees = [observe(worker).data for _ in range(3)]
        first_owner, first_element = owner_and_element(worker, trees[0])
        latest_owner, latest_element = owner_and_element(worker, trees[-1])
        first = send(
            worker,
            AxCommand.RESOLVE_TARGET,
            AxResolveTargetPayload(
                owner=first_owner,
                element=first_element,
                required_action=SemanticActionName.PRESS,
                allow_safe_reresolution=False,
            ),
            "evicted",
        )
        self.assertFalse(first.ok)
        self.assertEqual(first.error.code, AxWorkerErrorCode.LOOK_NOT_FOUND)
        forged = latest_element.model_copy(
            update={"native_element_token": "atn_forged"}
        )
        rejected = send(
            worker,
            AxCommand.RESOLVE_TARGET,
            AxResolveTargetPayload(
                owner=latest_owner,
                element=forged,
                required_action=SemanticActionName.PRESS,
                allow_safe_reresolution=False,
            ),
            "forged",
        )
        self.assertFalse(rejected.ok)
        self.assertEqual(rejected.error.code, AxWorkerErrorCode.ELEMENT_NOT_FOUND)
        released = send(
            worker,
            AxCommand.RELEASE_LOOK,
            AxReleaseLookPayload(owner=latest_owner),
            "release",
        )
        self.assertTrue(released.ok)
        self.assertTrue(released.data.released)

    def test_unretained_observation_cannot_be_resolved(self):
        worker, _ = worker_for(make_button())
        tree = observe(worker, retain=False).data
        self.assertIsInstance(tree.look_id, UnsetType)

    def test_release_remains_available_after_session_loss(self):
        worker, backend = worker_for(make_button())
        tree = observe(worker).data
        owner, _ = owner_and_element(worker, tree)
        backend.ready = False
        released = send(
            worker,
            AxCommand.RELEASE_LOOK,
            AxReleaseLookPayload(owner=owner),
            "release_after_session_loss",
        )
        self.assertTrue(released.ok)
        self.assertTrue(released.data.released)

    def test_defunct_nodes_fail_and_hidden_nodes_do_not_publish_bounds(self):
        defunct = make_button()
        defunct.states.add("defunct")
        worker, _ = worker_for(defunct)
        refused = observe(worker)
        self.assertFalse(refused.ok)
        self.assertEqual(refused.error.code, AxWorkerErrorCode.ELEMENT_NOT_FOUND)

        hidden = make_button()
        hidden.states.discard("visible")
        worker, _ = worker_for(hidden)
        node = observe(worker).data.nodes[0]
        self.assertIsInstance(node.bounds, UnsetType)

    def test_required_role_fault_is_strict_but_optional_metadata_underreports(self):
        worker, backend = worker_for(make_button())
        backend.failures["description"] = LinuxAtspiNativeError(
            code=AxWorkerErrorCode.NATIVE_ERROR,
            category="description_fault",
            message="description fault",
        )
        node = observe(worker).data.nodes[0]
        self.assertEqual(node.description.status, ProtectedFieldState.NOT_COLLECTED)
        backend.failures["role_name"] = LinuxAtspiNativeError(
            code=AxWorkerErrorCode.NATIVE_ERROR,
            category="role_fault",
            message="role fault",
        )
        refused = observe(worker)
        self.assertFalse(refused.ok)
        self.assertEqual(refused.error.code, AxWorkerErrorCode.NATIVE_ERROR)

    def test_factory_is_picklable_and_platform_safe(self):
        pickle.dumps(linux_atspi_semantic_handler_factory)
        worker = linux_atspi_semantic_handler_factory(7)
        self.addCleanup(worker.close)
        probe = send(
            worker,
            AxCommand.PROBE,
            AxProbePayload(provider=LINUX_ATSPI_PROVIDER),
            "production_probe",
            deadline=10**30,
        )
        self.assertTrue(probe.ok)
        if platform.system() != "Linux":
            self.assertFalse(probe.data.ready)

    def test_provider_source_has_no_system_input_fallback(self):
        source = (
            Path(__file__).parents[1]
            / "platforms"
            / "linux"
            / "semantic.py"
        ).read_text(encoding="utf-8")
        for forbidden in (
            "generate_mouse_event(",
            "generate_keyboard_event(",
            "pyautogui",
            "Xlib",
            "VisualPointerTarget",
        ):
            self.assertNotIn(forbidden, source)


class PyGObjectAtspiBackendTests(unittest.TestCase):
    @staticmethod
    def _backend(
        atspi,
        *,
        monotonic_ns=lambda: 0,
        process_generation=lambda _pid: 2,
    ):
        backend = PyGObjectAtspiBackend(
            monotonic_ns=monotonic_ns,
            environ={
                "DBUS_SESSION_BUS_ADDRESS": "unix:path=/tmp/fake-bus",
                "DISPLAY": ":99",
            },
            process_generation=process_generation,
        )
        backend._atspi = atspi
        backend._import_error = False
        backend._initialized = True
        return backend

    def test_missing_session_environment_is_not_ready(self):
        backend = PyGObjectAtspiBackend(environ={})
        self.assertFalse(backend.is_ready())

    def test_child_access_is_bounded_before_native_copy(self):
        class StubAtspi:
            def set_timeout(self, value, startup):
                self.timeout = (value, startup)

        class StubElement:
            def __init__(self):
                self.requested = []

            def get_child_count(self):
                return 10_000

            def get_child_at_index(self, index):
                self.requested.append(index)
                return object()

        backend = self._backend(StubAtspi())
        element = StubElement()
        children = backend.children(element, 3, 10_000_000_000)
        self.assertEqual(len(children.values), 3)
        self.assertEqual(children.total_count, 10_000)
        self.assertEqual(element.requested, [0, 1, 2])

    def test_native_call_returned_after_deadline_is_completed(self):
        class StubAtspi:
            @staticmethod
            def set_timeout(value, startup):
                return None

        # _prepare_call performs four clock reads before invoking the callback.
        # The fifth read is the post-call deadline check, after the callback has
        # returned and its completion is therefore known.
        times = iter((0, 0, 0, 0, 10))
        backend = self._backend(
            StubAtspi(), monotonic_ns=lambda: next(times)
        )
        callback_returns = []

        with self.assertRaises(LinuxAtspiDeadlineExceeded) as late:
            backend._call(
                "set_text_contents",
                10,
                lambda: callback_returns.append(True) or True,
            )

        self.assertEqual(callback_returns, [True])
        self.assertTrue(late.exception.native_call_completed)

    def test_text_read_uses_explicit_atspi_interface_method(self):
        class StubText:
            def get_character_count(self):
                return 4

            def get_text(self, start, end):
                raise AssertionError("ambiguous Accessible.get_text was called")

        class StubAtspi:
            class Text:
                calls = []

                @classmethod
                def get_text(cls, text, start, end):
                    cls.calls.append((text, start, end))
                    return "A😀界B"[start:end]

            @staticmethod
            def set_timeout(value, startup):
                return None

        class StubElement:
            def __init__(self):
                self.text = StubText()

            @staticmethod
            def get_interfaces():
                return ["Text"]

            def get_text_iface(self):
                return self.text

        atspi = StubAtspi()
        backend = self._backend(atspi)
        element = StubElement()

        result = backend.text(element, 3, 10_000_000_000)

        self.assertTrue(result.supported)
        self.assertEqual(result.value, "A😀界")
        self.assertEqual(result.total_characters, 4)
        self.assertEqual(atspi.Text.calls, [(element.text, 0, 3)])

    def test_readiness_initialization_uses_the_request_deadline(self):
        class StubDesktop:
            @staticmethod
            def get_child_count():
                return 1

        class StubAtspi:
            def __init__(self):
                self.timeouts = []
                self.initialized = False

            def set_timeout(self, value, startup):
                self.timeouts.append((value, startup))

            def init(self):
                self.initialized = True
                return 0

            @staticmethod
            def get_desktop(index):
                return StubDesktop()

        atspi = StubAtspi()
        backend = self._backend(atspi, monotonic_ns=lambda: 1_000_000)
        backend._initialized = False

        self.assertTrue(backend.is_ready(3_000_000))
        self.assertTrue(atspi.initialized)
        self.assertTrue(atspi.timeouts)
        self.assertTrue(all(timeout == (2, 0) for timeout in atspi.timeouts))

    def test_exact_application_and_window_root_resolution(self):
        class StubAccessible:
            def __init__(self, *, pid=0, role="application", identity="", children=()):
                self.pid = pid
                self.role = role
                self.identity = identity
                self.children = list(children)

            def get_child_count(self):
                return len(self.children)

            def get_child_at_index(self, index):
                return self.children[index]

            def get_process_id(self):
                return self.pid

            def get_role_name(self):
                return self.role

            def get_accessible_id(self):
                return self.identity

        class StubAtspi:
            def __init__(self, desktop):
                self.desktop = desktop

            @staticmethod
            def set_timeout(value, startup):
                return None

            def get_desktop(self, index):
                return self.desktop

        frame = StubAccessible(role="frame", identity="window-main")
        panel = StubAccessible(role="panel", identity="not-a-window")
        dialog = StubAccessible(role="dialog", identity="dialog-save")
        application = StubAccessible(
            pid=1234,
            children=(frame, panel, dialog),
        )
        other = StubAccessible(pid=4321)
        desktop = StubAccessible(children=(other, application))
        backend = self._backend(StubAtspi(desktop))

        def locator(surface, *, pid=1234):
            return NativeRootLocator(
                provider=LINUX_ATSPI_PROVIDER,
                provider_generation=7,
                provider_identity=f"pid:{pid}",
                native_surface_identity=surface,
                pid=pid,
                process_generation=2,
            )

        deadline = 10_000_000_000
        desktop_locator = NativeRootLocator(
            provider=LINUX_ATSPI_PROVIDER,
            provider_generation=7,
            provider_identity="desktop",
            native_surface_identity="desktop",
        )
        self.assertIs(
            backend.resolve_root(desktop_locator, deadline),
            desktop,
        )
        self.assertIs(
            backend.resolve_root(locator("application:1234"), deadline),
            application,
        )
        self.assertIs(
            backend.resolve_root(
                locator(
                    backend._window_identity_map().identity(
                        (1234, 2),
                        dialog,
                    )
                ),
                deadline,
            ),
            dialog,
        )
        self.assertIs(
            backend.resolve_root(locator("accessible-id:window-main"), deadline),
            frame,
        )
        with self.assertRaises(LinuxAtspiNativeError) as missing:
            backend.resolve_root(locator("window-index:2"), deadline)
        self.assertEqual(missing.exception.code, AxWorkerErrorCode.ROOT_NOT_FOUND)

        duplicate = StubAccessible(role="window", identity="window-main")
        application.children.append(duplicate)
        with self.assertRaises(LinuxAtspiNativeError) as ambiguous:
            backend.resolve_root(
                locator("accessible-id:window-main"),
                deadline,
            )
        self.assertEqual(ambiguous.exception.code, AxWorkerErrorCode.ROOT_NOT_FOUND)

        with self.assertRaises(LinuxAtspiNativeError) as replaced:
            backend.resolve_root(
                locator("application:1234").model_copy(
                    update={"process_generation": 3}
                ),
                deadline,
            )
        self.assertEqual(replaced.exception.code, AxWorkerErrorCode.ROOT_NOT_FOUND)

        unverifiable = self._backend(
            StubAtspi(desktop), process_generation=lambda _pid: None
        )
        with self.assertRaises(LinuxAtspiNativeError) as unknown:
            unverifiable.resolve_root(locator("application:1234"), deadline)
        self.assertEqual(unknown.exception.code, AxWorkerErrorCode.ROOT_NOT_FOUND)

    def test_exact_application_resolution_honors_ten_thousand_root_bound(self):
        class StubApplication:
            def __init__(self, pid):
                self.pid = pid

            def get_process_id(self):
                return self.pid

        target = StubApplication(1234)
        other = StubApplication(4321)

        class StubDesktop:
            requested = []

            @staticmethod
            def get_child_count():
                return 10_000

            @classmethod
            def get_child_at_index(cls, index):
                cls.requested.append(index)
                return target if index == 9_999 else other

        class StubAtspi:
            @staticmethod
            def set_timeout(value, startup):
                return None

            @staticmethod
            def get_desktop(index):
                return StubDesktop()

        backend = self._backend(StubAtspi())
        root = NativeRootLocator(
            provider=LINUX_ATSPI_PROVIDER,
            provider_generation=7,
            provider_identity="pid:1234",
            native_surface_identity="application:1234",
            pid=1234,
            process_generation=2,
        )

        self.assertIs(
            backend.resolve_root(root, 10_000_000_000),
            target,
        )
        self.assertEqual(StubDesktop.requested[-1], 9_999)

    def test_root_resolution_rechecks_process_identity_after_atspi_lookup(self):
        class StubApplication:
            @staticmethod
            def get_child_count():
                return 0

            @staticmethod
            def get_process_id():
                return 1234

        application = StubApplication()

        class StubDesktop:
            @staticmethod
            def get_child_count():
                return 1

            @staticmethod
            def get_child_at_index(index):
                return application

        class StubAtspi:
            @staticmethod
            def set_timeout(value, startup):
                return None

            @staticmethod
            def get_desktop(index):
                return StubDesktop()

        generations = iter((2, 3))
        backend = self._backend(
            StubAtspi(), process_generation=lambda _pid: next(generations)
        )
        root = NativeRootLocator(
            provider=LINUX_ATSPI_PROVIDER,
            provider_generation=7,
            provider_identity="pid:1234",
            native_surface_identity="application:1234",
            pid=1234,
            process_generation=2,
        )

        with self.assertRaises(LinuxAtspiNativeError) as replaced:
            backend.resolve_root(root, 10_000_000_000)

        self.assertEqual(replaced.exception.code, AxWorkerErrorCode.ROOT_NOT_FOUND)

    def test_process_generation_handles_spaces_in_process_name(self):
        suffix = ["S", *(str(value) for value in range(4, 22)), "98765"]
        stat = f"123 (semantic worker) {' '.join(suffix)}\n"
        with mock.patch("builtins.open", mock.mock_open(read_data=stat)):
            self.assertEqual(_linux_process_generation(123), 98765)

    def test_protection_marker_survives_attribute_diagnostic_bound(self):
        class StubAtspi:
            @staticmethod
            def set_timeout(value, startup):
                return None

        class StubElement:
            @staticmethod
            def get_attributes():
                attributes = {f"diagnostic-{index}": "x" for index in range(256)}
                attributes["password"] = "true"
                return attributes

        backend = self._backend(StubAtspi())
        attributes = backend.attributes(StubElement(), 10_000_000_000)
        self.assertEqual(attributes["password"], "true")
        self.assertLessEqual(len(attributes), 257)


if __name__ == "__main__":
    unittest.main()
