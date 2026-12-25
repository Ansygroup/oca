"""Bounded worker-local identities for native windows without durable OS IDs."""

from __future__ import annotations

import secrets
from collections import OrderedDict
from collections.abc import Callable, Iterable


class NativeWindowIdentityMap:
    """Keep opaque window tokens stable only while the native object is known."""

    def __init__(
        self,
        *,
        prefix: str,
        maximum: int = 10_000,
        token_source: Callable[[], str] | None = None,
    ) -> None:
        if not prefix or ":" in prefix:
            raise ValueError("native window identity prefix must be non-empty")
        if maximum < 1:
            raise ValueError("native window identity maximum must be positive")
        self._prefix = prefix
        self._maximum = maximum
        self._token_source = token_source or (lambda: secrets.token_urlsafe(18))
        self._entries: OrderedDict[str, tuple[tuple[object, ...], object]] = (
            OrderedDict()
        )

    @property
    def identity_prefix(self) -> str:
        return f"{self._prefix}:"

    def identity(self, scope: tuple[object, ...], native_window: object) -> str:
        for identity, (candidate_scope, candidate) in tuple(self._entries.items()):
            if candidate_scope == scope and self._same_window(candidate, native_window):
                self._entries[identity] = (scope, native_window)
                self._entries.move_to_end(identity)
                return identity

        while True:
            token = self._token_source()
            if not isinstance(token, str) or not token or len(token) > 384:
                raise ValueError("native window token source returned an invalid token")
            identity = f"{self._prefix}:{token}"
            if identity not in self._entries:
                break
        self._entries[identity] = (scope, native_window)
        while len(self._entries) > self._maximum:
            self._entries.popitem(last=False)
        return identity

    def resolve(
        self,
        identity: str,
        scope: tuple[object, ...],
        candidates: Iterable[object],
    ) -> object | None:
        entry = self._entries.get(identity)
        if entry is None or entry[0] != scope:
            return None
        retained = entry[1]
        matches = [
            candidate
            for candidate in candidates
            if self._same_window(retained, candidate)
        ]
        if len(matches) != 1:
            return None
        resolved = matches[0]
        self._entries[identity] = (scope, resolved)
        self._entries.move_to_end(identity)
        return resolved

    @staticmethod
    def _same_window(left: object, right: object) -> bool:
        if left is right:
            return True
        try:
            result = left == right
        except Exception:
            return False
        return result if isinstance(result, bool) else False


__all__ = ["NativeWindowIdentityMap"]
