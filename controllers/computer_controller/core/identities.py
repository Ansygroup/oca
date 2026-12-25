"""Service-scoped opaque identifier generation and verification."""

from __future__ import annotations

import base64
import hashlib
import hmac
import re
import secrets
import threading
from collections.abc import Callable
from dataclasses import dataclass
from enum import Enum

from pydantic import TypeAdapter, ValidationError

from computer_controller.contracts.scalars import (
    ApplicationId,
    ArtifactId,
    LookId,
    OwnerId,
    RecordingId,
    RequestId,
    RootId,
    RunId,
    ServiceId,
    StateId,
    TokenId,
    TransactionId,
)


_ENTROPY_BYTES = 10
_COUNTER_BYTES = 8
_TOKEN_BYTES = _ENTROPY_BYTES + _COUNTER_BYTES
_TAG_BYTES = 18
_KEY_BYTES_MIN = 32
_PRINCIPAL_HASH_MIN = 16
_PRINCIPAL_HASH_MAX = 128
_ID_RE = re.compile(r"^[A-Za-z0-9_-]{8,128}$")


class OpaqueIdKind(str, Enum):
    SERVICE = "service"
    REQUEST = "request"
    ROOT = "root"
    STATE = "state"
    TRANSACTION = "transaction"
    RUN = "run"
    LOOK = "look"
    RECORDING = "recording"
    APPLICATION = "application"
    ARTIFACT = "artifact"
    OWNER = "owner"
    TOKEN = "token"


@dataclass(frozen=True)
class _IdSpec:
    prefix: str
    principal_bound: bool


_SPECS = {
    OpaqueIdKind.SERVICE: _IdSpec("svc_", False),
    OpaqueIdKind.REQUEST: _IdSpec("req_", False),
    OpaqueIdKind.ROOT: _IdSpec("root_", True),
    OpaqueIdKind.STATE: _IdSpec("state_", True),
    OpaqueIdKind.TRANSACTION: _IdSpec("txn_", True),
    OpaqueIdKind.RUN: _IdSpec("run_", True),
    OpaqueIdKind.LOOK: _IdSpec("look_", True),
    OpaqueIdKind.RECORDING: _IdSpec("rec_", True),
    OpaqueIdKind.APPLICATION: _IdSpec("app_", True),
    OpaqueIdKind.ARTIFACT: _IdSpec("artifact_", True),
    OpaqueIdKind.OWNER: _IdSpec("owner_", True),
    OpaqueIdKind.TOKEN: _IdSpec("token_", True),
}
_TYPE_ADAPTERS = {
    OpaqueIdKind.SERVICE: TypeAdapter(ServiceId),
    OpaqueIdKind.REQUEST: TypeAdapter(RequestId),
    OpaqueIdKind.ROOT: TypeAdapter(RootId),
    OpaqueIdKind.STATE: TypeAdapter(StateId),
    OpaqueIdKind.TRANSACTION: TypeAdapter(TransactionId),
    OpaqueIdKind.RUN: TypeAdapter(RunId),
    OpaqueIdKind.LOOK: TypeAdapter(LookId),
    OpaqueIdKind.RECORDING: TypeAdapter(RecordingId),
    OpaqueIdKind.APPLICATION: TypeAdapter(ApplicationId),
    OpaqueIdKind.ARTIFACT: TypeAdapter(ArtifactId),
    OpaqueIdKind.OWNER: TypeAdapter(OwnerId),
    OpaqueIdKind.TOKEN: TypeAdapter(TokenId),
}


class OpaqueIdAuthority:
    """Mint and authenticate opaque IDs for one service process generation."""

    def __init__(
        self,
        *,
        key: bytes | None = None,
        nonce_source: Callable[[int], bytes] = secrets.token_bytes,
    ) -> None:
        resolved_key = secrets.token_bytes(32) if key is None else bytes(key)
        if len(resolved_key) < _KEY_BYTES_MIN:
            raise ValueError("opaque ID HMAC key must contain at least 32 bytes")
        self._key = resolved_key
        self._nonce_source = nonce_source
        self._lock = threading.Lock()
        self._counter = 0
        self._service_instance_id = self._mint(OpaqueIdKind.SERVICE, None)

    @property
    def service_instance_id(self) -> str:
        return self._service_instance_id

    def principal_hash(self, principal_id: str) -> str:
        if not isinstance(principal_id, str) or not principal_id:
            raise ValueError("principal_id must not be empty")
        return hmac.new(
            self._key,
            b"computer-interaction-principal-v1\0" + principal_id.encode("utf-8"),
            hashlib.sha256,
        ).hexdigest()

    def new(self, kind: OpaqueIdKind, principal_hash: str | None = None) -> str:
        if kind == OpaqueIdKind.SERVICE:
            return self._service_instance_id
        return self._mint(kind, principal_hash)

    def verify(
        self,
        kind: OpaqueIdKind,
        value: str,
        principal_hash: str | None = None,
    ) -> bool:
        spec = _SPECS[kind]
        if not isinstance(value, str) or not _ID_RE.fullmatch(value):
            return False
        try:
            _TYPE_ADAPTERS[kind].validate_python(value)
        except ValidationError:
            return False
        if not value.startswith(spec.prefix):
            return False
        if not self._valid_principal(kind, principal_hash):
            return False
        encoded = value[len(spec.prefix) :]
        try:
            raw = base64.urlsafe_b64decode(
                encoded + "=" * (-len(encoded) % 4)
            )
        except (ValueError, TypeError):
            return False
        if len(raw) != _TOKEN_BYTES + _TAG_BYTES:
            return False
        nonce = raw[:_TOKEN_BYTES]
        actual_tag = raw[_TOKEN_BYTES:]
        expected_tag = self._tag(kind, nonce, principal_hash)
        return hmac.compare_digest(actual_tag, expected_tag)

    def new_request_id(self) -> str:
        return self.new(OpaqueIdKind.REQUEST)

    def new_root_id(self, principal_hash: str) -> str:
        return self.new(OpaqueIdKind.ROOT, principal_hash)

    def new_state_id(self, principal_hash: str) -> str:
        return self.new(OpaqueIdKind.STATE, principal_hash)

    def new_transaction_id(self, principal_hash: str) -> str:
        return self.new(OpaqueIdKind.TRANSACTION, principal_hash)

    def new_run_id(self, principal_hash: str) -> str:
        return self.new(OpaqueIdKind.RUN, principal_hash)

    def new_look_id(self, principal_hash: str) -> str:
        return self.new(OpaqueIdKind.LOOK, principal_hash)

    def new_recording_id(self, principal_hash: str) -> str:
        return self.new(OpaqueIdKind.RECORDING, principal_hash)

    def new_application_id(self, principal_hash: str) -> str:
        return self.new(OpaqueIdKind.APPLICATION, principal_hash)

    def new_artifact_id(self, principal_hash: str) -> str:
        return self.new(OpaqueIdKind.ARTIFACT, principal_hash)

    def new_owner_id(self, principal_hash: str) -> str:
        return self.new(OpaqueIdKind.OWNER, principal_hash)

    def new_token_id(self, principal_hash: str) -> str:
        return self.new(OpaqueIdKind.TOKEN, principal_hash)

    def _mint(
        self,
        kind: OpaqueIdKind,
        principal_hash: str | None,
    ) -> str:
        spec = _SPECS[kind]
        if not self._valid_principal(kind, principal_hash):
            raise ValueError(f"{kind.value} IDs require a valid principal_hash")
        with self._lock:
            entropy = bytes(self._nonce_source(_ENTROPY_BYTES))
            if len(entropy) != _ENTROPY_BYTES:
                raise ValueError("opaque ID nonce source returned the wrong size")
            if self._counter >= 1 << (_COUNTER_BYTES * 8):
                raise RuntimeError("opaque ID issuance counter exhausted")
            nonce = entropy + self._counter.to_bytes(_COUNTER_BYTES, "big")
            self._counter += 1
        raw = nonce + self._tag(kind, nonce, principal_hash)
        encoded = base64.urlsafe_b64encode(raw).rstrip(b"=").decode("ascii")
        value = spec.prefix + encoded
        try:
            _TYPE_ADAPTERS[kind].validate_python(value)
        except ValidationError as exc:
            raise RuntimeError("opaque ID encoding violated its contract") from exc
        if not _ID_RE.fullmatch(value):
            raise RuntimeError("opaque ID encoding violated its contract")
        return value

    def _tag(
        self,
        kind: OpaqueIdKind,
        nonce: bytes,
        principal_hash: str | None,
    ) -> bytes:
        service_scope = (
            b"bootstrap"
            if kind == OpaqueIdKind.SERVICE
            else self._service_instance_id.encode("ascii")
        )
        principal_scope = (principal_hash or "").encode("ascii")
        message = b"\0".join(
            (
                b"computer-interaction-id-v1",
                kind.value.encode("ascii"),
                service_scope,
                principal_scope,
                nonce,
            )
        )
        return hmac.new(self._key, message, hashlib.sha256).digest()[:_TAG_BYTES]

    @staticmethod
    def _valid_principal(
        kind: OpaqueIdKind,
        principal_hash: str | None,
    ) -> bool:
        if not _SPECS[kind].principal_bound:
            return principal_hash is None
        return bool(
            isinstance(principal_hash, str)
            and _PRINCIPAL_HASH_MIN <= len(principal_hash) <= _PRINCIPAL_HASH_MAX
            and principal_hash.isascii()
        )


identity_authority = OpaqueIdAuthority()
