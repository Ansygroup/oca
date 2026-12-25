from __future__ import annotations

import os
import ssl
import tomllib
from ipaddress import ip_address
from pathlib import Path
from typing import Any, Dict, List, Optional
from urllib.parse import urlsplit

from pydantic import BaseModel, ConfigDict, Field, model_validator


PROJECT_ROOT = Path(os.environ.get("NOCA_PROJECT_ROOT", Path(__file__).resolve().parent.parent)).resolve()


class HarnessSettings(BaseModel):
    runs_dir: str = "./.noca_runs"
    workspace_root: str = "./workspace"


class CodexSettings(BaseModel):
    binary: str = "codex"
    args: List[str] = Field(default_factory=lambda: ["exec", "--skip-git-repo-check", "--json"])
    skill_name: str = "noca-runtime"
    project_config_enabled: bool = True
    project_config_dir: str = ".codex"
    code_home_dir: Optional[str] = ".codex-home"
    default_model: str = "noca/general"
    graceful_shutdown_seconds: int = 5


from noca_agent.config import ModelSettings, ServiceSettings as NativeServiceSettings
from noca_agent.clients import tls_context


class ServiceSettings(NativeServiceSettings):
    base_host: str | None = "127.0.0.1"

    @model_validator(mode="after")
    def authenticated_service_urls(self) -> ServiceSettings:
        if self.auth_token:
            for field in ("computer_use_url", "browser_url", "terminal_use_url"):
                url = getattr(self, field)
                if not url:
                    continue
                parsed = urlsplit(url)
                if parsed.scheme != "http":
                    continue
                try:
                    loopback = ip_address(parsed.hostname).is_loopback
                except ValueError:
                    loopback = parsed.hostname in {"localhost", "localhost."}
                if not loopback:
                    raise ValueError(f"{field} requires HTTPS when auth_token is set, except for loopback hosts")
        return self

    @property
    def tls_context(self) -> ssl.SSLContext:
        return tls_context(self.ca_file)

    @property
    def auth_headers(self) -> Dict[str, str]:
        return {self.auth_header: "Bearer " + self.auth_token.get_secret_value()} if self.auth_token else {}


class HttpSettings(BaseModel):
    timeout_seconds: int = 120


class AppConfig(BaseModel):
    model_config = ConfigDict(hide_input_in_errors=True)

    state_dir: str | None = None
    models: Dict[str, ModelSettings] = Field(default_factory=dict)
    harness: HarnessSettings = Field(default_factory=HarnessSettings)
    codex: CodexSettings = Field(default_factory=CodexSettings)
    services: ServiceSettings = Field(default_factory=ServiceSettings)
    http: HttpSettings = Field(default_factory=HttpSettings)

    @property
    def resolved_runs_dir(self) -> Path:
        raw = os.environ.get("NOCA_RUNS_DIR") or os.environ.get("NOCA_AGENT_STATE_DIR") or self.state_dir or self.harness.runs_dir
        return (PROJECT_ROOT / raw).resolve() if not Path(raw).is_absolute() else Path(raw).resolve()

    @property
    def resolved_workspace_root(self) -> Path:
        raw = os.environ.get("NOCA_WORKSPACE_ROOT", self.harness.workspace_root)
        return (PROJECT_ROOT / raw).resolve() if not Path(raw).is_absolute() else Path(raw).resolve()

    @property
    def resolved_project_codex_dir(self) -> Path:
        raw = self.codex.project_config_dir
        return (PROJECT_ROOT / raw).resolve() if not Path(raw).is_absolute() else Path(raw).resolve()

    @property
    def resolved_codex_home(self) -> Path:
        # This directory is harness-owned; never overwrite an inherited Codex home.
        raw = os.environ.get("NOCA_CODEX_HOME") or self.codex.code_home_dir or ".codex-home"
        return (PROJECT_ROOT / raw).resolve() if not Path(raw).is_absolute() else Path(raw).resolve()

    @property
    def project_codex_config(self) -> Dict[str, Any]:
        config_path = self.resolved_project_codex_dir / "config.toml"
        if not config_path.exists():
            return {}
        with config_path.open("rb") as fh:
            return tomllib.load(fh)

    @property
    def default_model_settings(self) -> ModelSettings | None:
        return self.models.get("default")

    @property
    def codex_provider_metadata(self) -> Dict[str, str]:
        # Main agent config is authoritative. The Codex config contains only
        # execution defaults, not a second model/provider endpoint selection.
        model = self.default_model_settings
        return {
            "provider_id": "noca_proxy",
            "model": model.model if model else self.codex.default_model,
            "base_url": model.base_url if model else "http://host.openshell.internal:8090/v1",
            "config_source": os.environ.get("NOCA_CONFIG_FILE", "main agent config (or defaults)"),
        }


def _load_toml_config() -> dict:
    explicit = os.environ.get("NOCA_CONFIG_FILE")
    if explicit:
        with Path(explicit).open("rb") as fh:
            return tomllib.load(fh)
    config_paths = [
        PROJECT_ROOT / "config" / "config.toml",
        PROJECT_ROOT / "config" / "config.toml.local",
        PROJECT_ROOT / "config" / "config.toml.example",
    ]
    for path in config_paths:
        if path.exists():
            with path.open("rb") as fh:
                return tomllib.load(fh)
    return {}


config = AppConfig.model_validate(_load_toml_config())
