"""Principal-bound base-artifact download seam for P1-11."""

from __future__ import annotations

import hashlib
from dataclasses import dataclass
from pathlib import Path

from computer_controller.core.artifacts import ArtifactNotFoundError


class HttpArtifactNotFound(RuntimeError):
    pass


class HttpArtifactScopeRequired(RuntimeError):
    def __init__(self, required_scope: str) -> None:
        super().__init__("artifact scope is unavailable")
        self.required_scope = required_scope


@dataclass(frozen=True)
class HttpArtifactDownload:
    body: bytes
    media_type: str
    required_scope: str
    decoded_bytes: int
    sha256: str


class Phase1ArtifactService:
    def __init__(self, store) -> None:
        self._store = store

    def download(
        self,
        artifact_id: str,
        *,
        principal_hash: str,
        scopes,
    ) -> HttpArtifactDownload:
        try:
            record = self._store.record(
                artifact_id,
                principal_hash=principal_hash,
            )
            if record.required_scope not in scopes:
                raise HttpArtifactScopeRequired(record.required_scope)
            with self._store.download_path(
                artifact_id,
                principal_hash=principal_hash,
            ) as path:
                body = Path(path).read_bytes()
        except ArtifactNotFoundError:
            raise HttpArtifactNotFound("artifact is unavailable") from None
        if len(body) != record.decoded_bytes:
            raise RuntimeError("artifact length no longer matches its record")
        if hashlib.sha256(body).hexdigest() != record.sha256:
            raise RuntimeError("artifact digest no longer matches its record")
        return HttpArtifactDownload(
            body=body,
            media_type=record.media_type,
            required_scope=record.required_scope,
            decoded_bytes=record.decoded_bytes,
            sha256=record.sha256,
        )


__all__ = [
    "HttpArtifactDownload",
    "HttpArtifactNotFound",
    "HttpArtifactScopeRequired",
    "Phase1ArtifactService",
]
