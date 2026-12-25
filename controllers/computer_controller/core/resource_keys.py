"""Canonical scheduler resource-key construction and validation."""

from __future__ import annotations

from urllib.parse import quote, unquote

from computer_controller.contracts.scalars import canonical_desktop_resource_key

_SAFE_COMPONENT = "-._~"
_COMPONENT_COUNTS = {
    "desktop": 1,
    "display": 1,
    "process": 3,
    "window": 3,
    "browser": 2,
    "clipboard": 1,
    "recording": 1,
}


def _component(value: object, name: str) -> str:
    if not isinstance(value, str):
        raise TypeError(f"{name} must be a string")
    if not value:
        raise ValueError(f"{name} must not be empty")
    return quote(value, safe=_SAFE_COMPONENT)


def _positive_integer(value: int, name: str) -> str:
    if isinstance(value, bool) or not isinstance(value, int) or value < 1:
        raise ValueError(f"{name} must be a positive integer")
    return str(value)


def _build(resource_class: str, *components: str) -> str:
    key = ":".join((resource_class, *components))
    if len(key) > 512:
        raise ValueError("resource key exceeds 512 characters")
    return key


def desktop_resource_key(desktop_identity: str) -> str:
    """Return the existing P1-02 canonical desktop key."""

    if not isinstance(desktop_identity, str):
        raise TypeError("desktop_identity must be a string")
    return canonical_desktop_resource_key(desktop_identity)


def display_resource_key(display_identity: str) -> str:
    return _build("display", _component(display_identity, "display_identity"))


def process_resource_key(
    provider: str,
    pid: int,
    process_generation: int,
) -> str:
    return _build(
        "process",
        _component(provider, "provider"),
        _positive_integer(pid, "pid"),
        _positive_integer(process_generation, "process_generation"),
    )


def window_resource_key(
    provider: str,
    native_window_identity: str,
    root_generation: int,
) -> str:
    return _build(
        "window",
        _component(provider, "provider"),
        _component(native_window_identity, "native_window_identity"),
        _positive_integer(root_generation, "root_generation"),
    )


def browser_resource_key(browser_session_id: str, target_id: str) -> str:
    return _build(
        "browser",
        _component(browser_session_id, "browser_session_id"),
        _component(target_id, "target_id"),
    )


def clipboard_resource_key(desktop_identity: str) -> str:
    return _build(
        "clipboard",
        _component(desktop_identity, "desktop_identity"),
    )


def clipboard_resource_key_for_desktop(desktop_key: str) -> str:
    if resource_class(desktop_key) != "desktop":
        raise ValueError("clipboard ownership requires a desktop resource key")
    return _build("clipboard", desktop_key.split(":", 1)[1])


def recording_resource_key(recording_id: str) -> str:
    return _build("recording", _component(recording_id, "recording_id"))


def resource_class(resource_key: str) -> str:
    """Validate a canonical key and return its non-sensitive class."""

    if not isinstance(resource_key, str) or not resource_key:
        raise ValueError("resource key must be a non-empty string")
    if len(resource_key) > 512:
        raise ValueError("resource key exceeds 512 characters")
    parts = resource_key.split(":")
    kind = parts[0]
    expected = _COMPONENT_COUNTS.get(kind)
    if expected is None:
        raise ValueError(f"unsupported resource class: {kind!r}")
    components = parts[1:]
    if len(components) != expected:
        raise ValueError(f"{kind} resource key has the wrong component count")
    for component in components:
        if not component:
            raise ValueError("resource key components must not be empty")
        decoded = unquote(component)
        if quote(decoded, safe=_SAFE_COMPONENT) != component:
            raise ValueError("resource key component is not canonically encoded")
    if kind in {"process", "window"}:
        numeric = components[1:] if kind == "process" else components[2:]
        if any(
            not item.isdigit() or int(item) < 1 or str(int(item)) != item
            for item in numeric
        ):
            raise ValueError(f"{kind} generations and identifiers must be positive")
    return kind


__all__ = [
    "browser_resource_key",
    "clipboard_resource_key",
    "clipboard_resource_key_for_desktop",
    "desktop_resource_key",
    "display_resource_key",
    "process_resource_key",
    "recording_resource_key",
    "resource_class",
    "window_resource_key",
]
