import itertools
import os
import time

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
from computer_controller.contracts.base import CONTRACT_VERSION, UnsetType
from computer_controller.contracts.scalars import MouseButton
from computer_controller.contracts.states import (
    ProtectedFieldState,
    SemanticActionName,
    SemanticView,
)
from computer_controller.contracts.stores import NativeLookOwner
from computer_controller.contracts.targets import SemanticRefTarget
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
from computer_controller.platforms.windows.semantic import (
    WINDOWS_UIA_PROVIDER,
    windows_uia_semantic_handler_factory,
)


GENERATION = 1
TARGET_PID = int(os.environ["P1_07_WIN_UIA_PID"])
request_sequence = itertools.count()
action_sequence = itertools.count()
worker = windows_uia_semantic_handler_factory(GENERATION)


def request(command, payload, label):
    return AxRequestEnvelope(
        contract_version=CONTRACT_VERSION,
        request_id=f"req_win_live_{next(request_sequence)}_{label}",
        command=command,
        absolute_deadline_monotonic_ns=time.monotonic_ns() + 30_000_000_000,
        worker_generation=GENERATION,
        payload=payload,
    )


def send(command, payload, label):
    response = worker.send(request(command, payload, label))
    if not response.ok:
        raise AssertionError((label, response.error))
    return response


def semantic_name(node):
    value = node.name.value
    return None if isinstance(value, UnsetType) else value


def descriptor_title(root):
    return None if isinstance(root.title, UnsetType) else root.title


try:
    probe = send(
        AxCommand.PROBE,
        AxProbePayload(provider=WINDOWS_UIA_PROVIDER),
        "probe",
    )
    assert probe.data.ready, probe.data
    assert {
        "observe_semantic",
        "resolve_target",
        "dispatch_semantic",
        "release_look",
    }.issubset(set(probe.data.capabilities)), probe.data.capabilities

    all_roots = send(
        AxCommand.ENUMERATE_ROOTS,
        AxEnumerateRootsPayload(
            provider=WINDOWS_UIA_PROVIDER,
            include_transient=True,
        ),
        "enumerate_all",
    )
    assert any(root.native_surface_identity == "desktop" for root in all_roots.data.roots)

    filtered = send(
        AxCommand.ENUMERATE_ROOTS,
        AxEnumerateRootsPayload(
            provider=WINDOWS_UIA_PROVIDER,
            include_transient=True,
            pid=TARGET_PID,
        ),
        "enumerate_pid",
    )
    roots = filtered.data.roots
    titles = [descriptor_title(root) for root in roots]
    assert "P1-07 Windows UIA Smoke" in titles, titles
    assert len(roots) >= 2, roots
    assert all(root.pid == TARGET_PID for root in roots), roots
    assert len({root.native_surface_identity for root in roots}) == len(roots), roots
    assert len({root.provider_identity for root in roots}) == len(roots), roots
    target_root = next(
        root for root in roots if descriptor_title(root) == "P1-07 Windows UIA Smoke"
    )
    assert target_root.native_surface_identity.startswith("window:")
    assert not isinstance(target_root.process_generation, UnsetType)
    locator = NativeRootLocator(
        provider=target_root.provider,
        provider_generation=filtered.data.provider_generation,
        provider_identity=target_root.provider_identity,
        native_surface_identity=target_root.native_surface_identity,
        pid=target_root.pid,
        process_generation=target_root.process_generation,
    )

    observed = send(
        AxCommand.OBSERVE_SEMANTIC,
        AxObserveSemanticPayload(
            root=locator,
            view=SemanticView.TREE,
            roles=[],
            states=[],
            retain_look=True,
            max_nodes=1_000,
            max_depth=30,
            name_limit=256,
            description_limit=512,
            value_limit=65_536,
            context_name_limit=256,
        ),
        "observe",
    )
    tree = observed.data
    assert tree.nodes and not isinstance(tree.look_id, UnsetType), tree
    assert tree.root_indices, tree
    truncation_reason = (
        None
        if isinstance(tree.truncation_reason, UnsetType)
        else tree.truncation_reason.value
    )
    for parent_index, node in enumerate(tree.nodes):
        for child_index in node.child_indices:
            assert child_index < len(tree.nodes), (parent_index, child_index)
            assert tree.nodes[child_index].parent_index == parent_index

    print({
        "root_titles": titles,
        "target_surface": target_root.native_surface_identity,
        "target_bounds": None if isinstance(target_root.bounds, UnsetType) else target_root.bounds.model_dump(),
        "nodes": len(tree.nodes),
        "truncated": tree.truncated,
        "truncation_reason": truncation_reason,
        "frontier_indices": tree.frontier_indices,
    })
    assert not tree.truncated, (
        truncation_reason,
        tree.frontier_indices,
    )
    for index, node in enumerate(tree.nodes):
        print({
            "index": index,
            "role": node.role,
            "name": semantic_name(node),
            "actions": [action.value for action in node.actions],
            "protected": node.protected,
        })

    protected = [node for node in tree.nodes if node.protected]
    assert protected, "the WPF PasswordBox was not exposed as protected"
    assert all(node.text.status == ProtectedFieldState.REDACTED for node in protected)
    assert all(node.value.status == ProtectedFieldState.REDACTED for node in protected)
    assert all(SemanticActionName.SET_TEXT not in node.actions for node in protected)
    assert all(SemanticActionName.SET_VALUE not in node.actions for node in protected)
    protected_node = next(
        (
            node
            for node in protected
            if semantic_name(node) == "Protected password input"
            and not isinstance(node.native_element_token, UnsetType)
        ),
        None,
    )
    assert protected_node is not None, "no actionable protected PasswordBox was found"

    def find_node(name, action):
        matches = [
            node
            for node in tree.nodes
            if semantic_name(node) == name
            and action in node.actions
            and not isinstance(node.native_element_token, UnsetType)
        ]
        assert len(matches) == 1, (name, action, len(matches))
        return matches[0]

    def find_scroll_node():
        preferred = [
            node
            for node in tree.nodes
            if semantic_name(node) == "Semantic scroll area"
            and SemanticActionName.SCROLL_DOWN in node.actions
            and not isinstance(node.native_element_token, UnsetType)
        ]
        fallback = [
            node
            for node in tree.nodes
            if SemanticActionName.SCROLL_DOWN in node.actions
            and not isinstance(node.native_element_token, UnsetType)
        ]
        matches = preferred or fallback
        assert matches, "no vertical UIA ScrollPattern target was found"
        return matches[0]

    owner = NativeLookOwner(
        look_id=tree.look_id,
        owner_slot_id=0,
        owner_worker_generation=GENERATION,
        provider_generation=GENERATION,
        root_id="root_win_live_smoke",
        root_generation=1,
        resource_epoch=0,
    )

    def element_for(node):
        return NativeElementLocator(
            look_id=tree.look_id,
            native_element_token=node.native_element_token,
            provider_node_identity=node.provider_node_identity,
        )

    def resolve(node, action, label):
        response = send(
            AxCommand.RESOLVE_TARGET,
            AxResolveTargetPayload(
                owner=owner,
                element=element_for(node),
                required_action=action,
                allow_safe_reresolution=False,
            ),
            f"resolve_{label}",
        )
        assert response.data.resolved and not response.data.reresolved
        return response.data.element

    def dispatch(node, required_action, action, label):
        element = resolve(node, required_action, label)
        response = send(
            AxCommand.DISPATCH_SEMANTIC,
            AxDispatchSemanticPayload(
                transaction_id=f"txn_win_live_{next(action_sequence)}",
                action_index=0,
                owner=owner,
                element=element,
                action=action,
            ),
            f"dispatch_{label}",
        )
        assert response.native_call_started and response.native_call_completed, response
        assert response.data.provider_accepted is True, response.data
        return response

    protected_mutation = worker.send(
        request(
            AxCommand.RESOLVE_TARGET,
            AxResolveTargetPayload(
                owner=owner,
                element=element_for(protected_node),
                required_action=SemanticActionName.SET_TEXT,
                allow_safe_reresolution=False,
            ),
            "protected_set_text_rejected",
        )
    )
    assert not protected_mutation.ok
    assert protected_mutation.error.code == AxWorkerErrorCode.OPERATION_UNSUPPORTED
    assert not protected_mutation.native_call_started

    text_node = find_node("Semantic text input", SemanticActionName.SET_TEXT)
    button_node = find_node("Semantic invoke button", SemanticActionName.PRESS)
    toggle_node = find_node("Semantic toggle", SemanticActionName.PRESS)
    slider_node = find_node("Semantic range", SemanticActionName.SET_VALUE)
    choice_node = find_node("Semantic choice beta", SemanticActionName.SELECT)
    expander_node = find_node("Semantic expander", SemanticActionName.EXPAND)
    scroll_node = find_scroll_node()
    assert SemanticActionName.INVOKE in button_node.actions, button_node.actions
    assert SemanticActionName.INCREMENT in slider_node.actions, slider_node.actions
    assert SemanticActionName.DECREMENT in slider_node.actions, slider_node.actions
    assert SemanticActionName.SCROLL_UP in scroll_node.actions, scroll_node.actions

    forged = element_for(button_node).model_copy(
        update={"native_element_token": "uia_forged_token"}
    )
    forged_result = worker.send(
        request(
            AxCommand.RESOLVE_TARGET,
            AxResolveTargetPayload(
                owner=owner,
                element=forged,
                required_action=SemanticActionName.PRESS,
                allow_safe_reresolution=False,
            ),
            "forged_token",
        )
    )
    assert not forged_result.ok
    assert forged_result.error.code == AxWorkerErrorCode.ELEMENT_NOT_FOUND
    assert not forged_result.native_call_started

    results = []
    results.append(dispatch(
        text_node,
        SemanticActionName.FOCUS,
        FocusAction(action="focus", target=SemanticRefTarget(ref="@e1")),
        "focus",
    ))
    text_value = "Windows UIA live smoke ✅"
    results.append(dispatch(
        text_node,
        SemanticActionName.SET_TEXT,
        SetTextAction(action="set_text", target=SemanticRefTarget(ref="@e1"), text=text_value),
        "set_text",
    ))
    assert results[-1].data.provider_readback.get("value") == text_value
    results.append(dispatch(
        button_node,
        SemanticActionName.PRESS,
        ClickAction(action="click", target=SemanticRefTarget(ref="@e1")),
        "click",
    ))
    results.append(dispatch(
        button_node,
        SemanticActionName.INVOKE,
        InvokeAction(action="invoke", target=SemanticRefTarget(ref="@e1")),
        "invoke",
    ))
    results.append(dispatch(
        toggle_node,
        SemanticActionName.PRESS,
        PressAction(action="press", target=SemanticRefTarget(ref="@e1")),
        "toggle",
    ))
    results.append(dispatch(
        slider_node,
        SemanticActionName.SET_VALUE,
        SetValueAction(action="set_value", target=SemanticRefTarget(ref="@e1"), value=7),
        "set_value",
    ))
    assert float(results[-1].data.provider_readback["value"]) == 7.0
    results.append(dispatch(
        slider_node,
        SemanticActionName.INCREMENT,
        IncrementAction(action="increment", target=SemanticRefTarget(ref="@e1"), amount=1),
        "increment",
    ))
    assert float(results[-1].data.provider_readback["value"]) == 8.0
    results.append(dispatch(
        slider_node,
        SemanticActionName.DECREMENT,
        DecrementAction(action="decrement", target=SemanticRefTarget(ref="@e1"), amount=2),
        "decrement",
    ))
    assert float(results[-1].data.provider_readback["value"]) == 6.0
    results.append(dispatch(
        choice_node,
        SemanticActionName.SELECT,
        SelectAction(action="select", target=SemanticRefTarget(ref="@e1")),
        "select",
    ))
    results.append(dispatch(
        expander_node,
        SemanticActionName.EXPAND,
        ExpandAction(action="expand", target=SemanticRefTarget(ref="@e1")),
        "expand",
    ))
    results.append(dispatch(
        expander_node,
        SemanticActionName.COLLAPSE,
        CollapseAction(action="collapse", target=SemanticRefTarget(ref="@e1")),
        "collapse",
    ))
    scroll_down_result = dispatch(
        scroll_node,
        SemanticActionName.SCROLL_DOWN,
        ScrollAction(
            action="scroll",
            target=SemanticRefTarget(ref="@e1"),
            direction=ScrollDirection.DOWN,
            amount=2,
        ),
        "scroll_down",
    )
    assert scroll_down_result.data.provider_readback == {
        "accepted": True,
        "scroll_unit": "uia_large_increment",
        "requested_units": 2,
        "completed_units": 2,
    }
    scroll_up_result = dispatch(
        scroll_node,
        SemanticActionName.SCROLL_UP,
        ScrollAction(
            action="scroll",
            target=SemanticRefTarget(ref="@e1"),
            direction=ScrollDirection.UP,
            amount=1,
        ),
        "scroll_up",
    )
    assert scroll_up_result.data.provider_readback == {
        "accepted": True,
        "scroll_unit": "uia_large_increment",
        "requested_units": 1,
        "completed_units": 1,
    }

    unsupported = worker.send(
        request(
            AxCommand.DISPATCH_SEMANTIC,
            AxDispatchSemanticPayload(
                transaction_id=f"txn_win_live_{next(action_sequence)}",
                action_index=0,
                owner=owner,
                element=element_for(button_node),
                action=ClickAction(
                    action="click",
                    target=SemanticRefTarget(ref="@e1"),
                    button=MouseButton.RIGHT,
                ),
            ),
            "right_click_rejected",
        )
    )
    assert not unsupported.ok
    assert unsupported.error.code == AxWorkerErrorCode.OPERATION_UNSUPPORTED
    assert not unsupported.native_call_started
    time.sleep(0.25)
    refreshed = send(
        AxCommand.OBSERVE_SEMANTIC,
        AxObserveSemanticPayload(
            root=locator,
            view=SemanticView.TREE,
            roles=[],
            states=[],
            retain_look=False,
            max_nodes=1_000,
            max_depth=30,
            name_limit=256,
            description_limit=512,
            value_limit=65_536,
            context_name_limit=256,
        ),
        "observe_after_actions",
    )
    refreshed_names = {semantic_name(node) for node in refreshed.data.nodes}
    assert "Invoked: 2" in refreshed_names, sorted(str(name) for name in refreshed_names)

    released = send(
        AxCommand.RELEASE_LOOK,
        AxReleaseLookPayload(owner=owner),
        "release",
    )
    assert released.data.released
    stale = worker.send(
        request(
            AxCommand.RESOLVE_TARGET,
            AxResolveTargetPayload(
                owner=owner,
                element=element_for(button_node),
                required_action=SemanticActionName.PRESS,
                allow_safe_reresolution=False,
            ),
            "stale_after_release",
        )
    )
    assert not stale.ok and stale.error.code == AxWorkerErrorCode.LOOK_NOT_FOUND

    print({
        "probe": "ready",
        "pid_roots": titles,
        "protected": "redacted",
        "protected_set_text": "operation_unsupported",
        "operations": [result.data.provider_operation.value for result in results],
        "scroll_down_readback": scroll_down_result.data.provider_readback,
        "scroll_up_readback": scroll_up_result.data.provider_readback,
        "forged_token": "element_not_found",
        "right_click": "operation_unsupported",
        "after_release": "look_not_found",
    })
finally:
    worker.close()
