"""RFC 8785 canonical serialization for validated contract requests."""

from __future__ import annotations

import hashlib
import math
from collections.abc import Mapping, Sequence

import rfc8785

from .base import StrictModel, wire_value
from .scalars import MAX_SAFE_JSON_INTEGER


__all__ = ["canonical_request_bytes", "canonical_request_hash"]


def _validate_canonical_value(value: object, path: str = "$") -> None:
    if value is None or isinstance(value, (bool, str)):
        return
    if isinstance(value, int):
        if abs(value) > MAX_SAFE_JSON_INTEGER:
            raise ValueError(f"{path}: integer exceeds the RFC 8785 interoperable domain")
        return
    if isinstance(value, float):
        if not math.isfinite(value):
            raise ValueError(f"{path}: non-finite numbers are forbidden")
        return
    if isinstance(value, Mapping):
        for key, item in value.items():
            if not isinstance(key, str):
                raise TypeError(f"{path}: canonical object keys must be strings")
            _validate_canonical_value(item, f"{path}.{key}")
        return
    if isinstance(value, Sequence) and not isinstance(value, (str, bytes, bytearray)):
        for index, item in enumerate(value):
            _validate_canonical_value(item, f"{path}[{index}]")
        return
    raise TypeError(f"{path}: arbitrary objects are forbidden in canonical requests")


def canonical_request_bytes(model: StrictModel) -> bytes:
    """Return RFC 8785 bytes after defaults, aliases, and omission are normalized."""

    if not isinstance(model, StrictModel):
        raise TypeError("canonical requests must be validated StrictModel instances")
    normalized = wire_value(model)
    _validate_canonical_value(normalized)
    try:
        return rfc8785.dumps(normalized)
    except (rfc8785.CanonicalizationError, TypeError, ValueError) as exc:
        raise ValueError("request cannot be canonicalized") from exc


def canonical_request_hash(model: StrictModel) -> str:
    """Return lower-case SHA-256 for :func:`canonical_request_bytes`."""

    return hashlib.sha256(canonical_request_bytes(model)).hexdigest()
