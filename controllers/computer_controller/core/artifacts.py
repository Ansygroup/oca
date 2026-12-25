"""Bounded service-owned storage for base visual artifacts."""

from __future__ import annotations

import os
import tempfile
import threading
from contextlib import contextmanager
from dataclasses import dataclass
from datetime import datetime, timezone
from pathlib import Path

from computer_controller.contracts.protocols import Clock
from computer_controller.contracts.states import ArtifactKind, ArtifactPayload
from computer_controller.contracts.stores import ArtifactRecord, StateEvictionEvent
from computer_controller.core.identities import OpaqueIdAuthority, OpaqueIdKind


_UNIX_EPOCH = datetime(1970, 1, 1, tzinfo=timezone.utc)


class ArtifactStoreError(RuntimeError):
    pass


class ArtifactCapacityError(ArtifactStoreError):
    pass


class ArtifactNotFoundError(ArtifactStoreError):
    pass


@dataclass(frozen=True)
class ArtifactStoreDiagnostics:
    entries: int
    bytes_used: int
    count_capacity: int
    byte_capacity: int
    staging_count_capacity: int
    staging_byte_capacity: int
    active_downloads: int
    pending_deletes: int


@dataclass
class _StoredArtifact:
    record: ArtifactRecord
    expires_monotonic_ns: int
    inserted_order: int
    active_downloads: int = 0
    pending_delete: bool = False


class BaseArtifactStore:
    """Principal-bound immutable screenshot bytes with bounded retention."""

    def __init__(
        self,
        *,
        root: Path,
        identities: OpaqueIdAuthority,
        clock: Clock,
        count_max: int,
        bytes_max: int,
        staging_count_max: int | None = None,
        staging_bytes_max: int | None = None,
    ) -> None:
        if count_max < 1 or bytes_max < 1:
            raise ValueError("artifact limits must be positive")
        self._root = Path(root)
        self._root.mkdir(parents=True, exist_ok=True)
        self._identities = identities
        self._clock = clock
        self._count_max = count_max
        self._bytes_max = bytes_max
        self._staging_count_max = (
            count_max if staging_count_max is None else staging_count_max
        )
        self._staging_bytes_max = (
            bytes_max if staging_bytes_max is None else staging_bytes_max
        )
        if self._staging_count_max < count_max:
            raise ValueError("staging count capacity cannot be below steady capacity")
        if self._staging_bytes_max < bytes_max:
            raise ValueError("staging byte capacity cannot be below steady capacity")
        self._records: dict[str, _StoredArtifact] = {}
        self._bytes_used = 0
        self._sequence = 0
        self._lock = threading.RLock()

    def put_screenshot(
        self,
        image_bytes: bytes,
        *,
        principal_hash: str,
        media_type: str,
        sha256: str,
        expires_at: str,
        state_id: str,
        required_scope: str = "computer.observe.visual",
    ) -> ArtifactPayload:
        payload = bytes(image_bytes)
        if not payload:
            raise ValueError("artifact bytes must not be empty")
        now_ns = self._clock.monotonic_ns()
        now_wall = self._clock.wall_timestamp()
        expires_ns = now_ns + _timestamp_ns(expires_at) - _timestamp_ns(now_wall)
        if expires_ns <= now_ns:
            raise ValueError("artifact expiry must be in the future")

        with self._lock:
            self._cleanup_locked(now_ns)
            if len(payload) > self._bytes_max:
                raise ArtifactCapacityError("artifact exceeds the byte capacity")
            if (
                len(self._records) >= self._staging_count_max
                or self._bytes_used + len(payload) > self._staging_bytes_max
            ):
                raise ArtifactCapacityError("artifact store capacity is full")

            artifact_id = self._identities.new_artifact_id(principal_hash)
            destination = self._root / artifact_id
            descriptor, temporary_name = tempfile.mkstemp(
                prefix=".capture-",
                dir=self._root,
            )
            try:
                temporary_file = os.fdopen(descriptor, "wb")
                descriptor = -1
                with temporary_file:
                    temporary_file.writelines((payload,))
                    temporary_file.flush()
                    os.fsync(temporary_file.fileno())
                os.replace(temporary_name, destination)
            except BaseException:
                if descriptor >= 0:
                    os.close(descriptor)
                try:
                    os.unlink(temporary_name)
                except FileNotFoundError:
                    pass
                raise

            self._sequence += 1
            record = ArtifactRecord(
                contract_version=1,
                artifact_id=artifact_id,
                principal_hash=principal_hash,
                kind=ArtifactKind.SCREENSHOT,
                required_scope=required_scope,
                media_type=media_type,
                storage_path=str(destination),
                decoded_bytes=len(payload),
                sha256=sha256,
                created_at=now_wall,
                expires_at=expires_at,
                state_id=state_id,
                active_downloads=0,
            )
            self._records[artifact_id] = _StoredArtifact(
                record=record,
                expires_monotonic_ns=expires_ns,
                inserted_order=self._sequence,
            )
            self._bytes_used += len(payload)
        return ArtifactPayload(
            disposition="artifact",
            artifact_id=record.artifact_id,
            kind=record.kind,
            media_type=record.media_type,
            decoded_bytes=record.decoded_bytes,
            sha256=record.sha256,
            expires_at=record.expires_at,
        )

    def record(self, artifact_id: str, *, principal_hash: str) -> ArtifactRecord:
        if not self._identities.verify(
            OpaqueIdKind.ARTIFACT,
            artifact_id,
            principal_hash,
        ):
            raise ArtifactNotFoundError("artifact does not exist")
        with self._lock:
            self._cleanup_locked(self._clock.monotonic_ns())
            stored = self._records.get(artifact_id)
            if stored is None or stored.record.principal_hash != principal_hash:
                raise ArtifactNotFoundError("artifact does not exist")
            return stored.record.model_copy(
                update={"active_downloads": stored.active_downloads}
            )

    @contextmanager
    def download_path(self, artifact_id: str, *, principal_hash: str):
        with self._lock:
            record = self.record(artifact_id, principal_hash=principal_hash)
            stored = self._records[artifact_id]
            stored.active_downloads += 1
            path = Path(record.storage_path)
        try:
            yield path
        finally:
            with self._lock:
                current = self._records.get(artifact_id)
                if current is None:
                    return
                current.active_downloads -= 1
                if (
                    current.pending_delete
                    or self._clock.monotonic_ns() >= current.expires_monotonic_ns
                ):
                    self._delete_locked(artifact_id)

    def delete(self, artifact_id: str) -> bool:
        with self._lock:
            stored = self._records.get(artifact_id)
            if stored is None:
                return False
            if stored.active_downloads:
                stored.pending_delete = True
                return False
            self._delete_locked(artifact_id)
            return True

    def delete_state_artifacts(self, event: StateEvictionEvent) -> None:
        for artifact_id in event.media_artifact_ids:
            self.delete(artifact_id)

    def diagnostics(self) -> ArtifactStoreDiagnostics:
        with self._lock:
            self._cleanup_locked(self._clock.monotonic_ns())
            return ArtifactStoreDiagnostics(
                entries=len(self._records),
                bytes_used=self._bytes_used,
                count_capacity=self._count_max,
                byte_capacity=self._bytes_max,
                staging_count_capacity=self._staging_count_max,
                staging_byte_capacity=self._staging_bytes_max,
                active_downloads=sum(
                    stored.active_downloads for stored in self._records.values()
                ),
                pending_deletes=sum(
                    stored.pending_delete for stored in self._records.values()
                ),
            )

    def shutdown(self) -> None:
        with self._lock:
            for artifact_id in tuple(self._records):
                stored = self._records[artifact_id]
                if stored.active_downloads:
                    stored.pending_delete = True
                else:
                    self._delete_locked(artifact_id)

    def _cleanup_locked(self, now_ns: int) -> None:
        for artifact_id, stored in tuple(self._records.items()):
            if now_ns < stored.expires_monotonic_ns:
                continue
            if stored.active_downloads:
                stored.pending_delete = True
            else:
                self._delete_locked(artifact_id)

    def _delete_locked(self, artifact_id: str) -> None:
        stored = self._records.get(artifact_id)
        if stored is None or stored.active_downloads:
            return
        self._records.pop(artifact_id, None)
        self._bytes_used -= stored.record.decoded_bytes
        try:
            Path(stored.record.storage_path).unlink()
        except FileNotFoundError:
            pass


def _timestamp_ns(value: str) -> int:
    parsed = datetime.fromisoformat(value[:-1] + "+00:00")
    whole_seconds = parsed.replace(microsecond=0) - _UNIX_EPOCH
    fractional_ns = int(value.rsplit(".", 1)[1][:-1].ljust(9, "0"))
    return (
        whole_seconds.days * 86_400 + whole_seconds.seconds
    ) * 1_000_000_000 + fractional_ns


__all__ = [
    "ArtifactCapacityError",
    "ArtifactNotFoundError",
    "ArtifactStoreDiagnostics",
    "ArtifactStoreError",
    "BaseArtifactStore",
]
