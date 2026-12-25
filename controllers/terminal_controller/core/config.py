"""
Configuration management for the Terminal Use API.
"""

import logging
import os
import threading
from pathlib import Path
from typing import Optional

import tomllib
from pydantic import BaseModel, Field

logger = logging.getLogger(__name__)


def get_project_root() -> Path:
    """Get the project root directory"""
    return Path(__file__).resolve().parent.parent


PROJECT_ROOT = get_project_root()


class TerminalConfig(BaseModel):
    """Terminal configuration settings."""

    default_timeout: float = Field(
        default=300.0, description="Default timeout for terminal operations in seconds"
    )
    max_operations: int = Field(
        default=100, description="Maximum number of concurrent operations"
    )
    operation_cleanup_interval: float = Field(
        default=3600.0,
        description="Interval to clean up completed operations in seconds",
    )
    working_directory: Optional[str] = Field(
        default=None, description="Default working directory for terminal operations"
    )
    shell: Optional[str] = Field(
        default=None,
        description="Shell to use for command execution (e.g., /bin/bash, cmd.exe)",
    )
    encoding: str = Field(
        default="utf-8", description="Default encoding for file operations"
    )


class AppConfig(BaseModel):
    """Application configuration."""

    terminal_config: Optional[TerminalConfig] = None
    host: str = Field(default="0.0.0.0", description="Host to bind the server to")
    port: int = Field(default=8002, description="Port to bind the server to")
    log_level: str = Field(default="INFO", description="Logging level")


class Config:
    """Singleton configuration manager."""

    _lock = threading.Lock()
    _instance = None
    _initialized = False

    def __new__(cls):
        if cls._instance is None:
            with cls._lock:
                if cls._instance is None:
                    cls._instance = super().__new__(cls)
        return cls._instance

    def __init__(self):
        if not self._initialized:
            with self._lock:
                if not self._initialized:
                    self._config = None
                    self._load_initial_config()
                    self._initialized = True

    @staticmethod
    def _get_config_path() -> Optional[Path]:
        """Get the configuration file path."""
        root = PROJECT_ROOT
        config_path = root / "config" / "config.toml"
        if config_path.exists():
            return config_path
        else:
            # Return None if config file doesn't exist, use defaults
            return None

    def _load_config(self) -> dict:
        """Load configuration from file."""
        config_path = self._get_config_path()
        if config_path is None:
            return {}

        try:
            with open(config_path, "rb") as f:
                return tomllib.load(f)
        except Exception as e:
            logger.warning(f"Could not load config file: {e}")
            return {}

    def _load_initial_config(self) -> None:
        """Load initial configuration from file and environment."""
        raw_config = self._load_config()
        terminal_config = raw_config.get("terminal", {})
        app_config = raw_config.get("app", {})

        terminal_settings = None

        if terminal_config:
            valid_terminal_params = {
                k: v
                for k, v in terminal_config.items()
                if k in TerminalConfig.__annotations__ and v is not None
            }

            if valid_terminal_params:
                terminal_settings = TerminalConfig(**valid_terminal_params)

        # Load environment variables (override config file)
        if os.getenv("TERMINAL_DEFAULT_TIMEOUT"):
            if terminal_settings is None:
                terminal_settings = TerminalConfig()
            try:
                terminal_settings.default_timeout = float(
                    os.getenv("TERMINAL_DEFAULT_TIMEOUT")
                )
            except ValueError:
                pass

        if os.getenv("TERMINAL_MAX_OPERATIONS"):
            if terminal_settings is None:
                terminal_settings = TerminalConfig()
            try:
                terminal_settings.max_operations = int(
                    os.getenv("TERMINAL_MAX_OPERATIONS")
                )
            except ValueError:
                pass

        if os.getenv("TERMINAL_WORKING_DIRECTORY"):
            if terminal_settings is None:
                terminal_settings = TerminalConfig()
            terminal_settings.working_directory = os.getenv(
                "TERMINAL_WORKING_DIRECTORY"
            )

        if os.getenv("TERMINAL_SHELL"):
            if terminal_settings is None:
                terminal_settings = TerminalConfig()
            terminal_settings.shell = os.getenv("TERMINAL_SHELL")

        if os.getenv("TERMINAL_ENCODING"):
            if terminal_settings is None:
                terminal_settings = TerminalConfig()
            terminal_settings.encoding = os.getenv("TERMINAL_ENCODING")

        # App configuration
        host = app_config.get("host", "0.0.0.0")
        if os.getenv("TERMINAL_HOST"):
            host = os.getenv("TERMINAL_HOST")

        port = app_config.get("port", 8002)
        if os.getenv("TERMINAL_PORT"):
            try:
                port = int(os.getenv("TERMINAL_PORT"))
            except ValueError:
                pass

        log_level = app_config.get("log_level", "INFO")
        if os.getenv("TERMINAL_LOG_LEVEL"):
            log_level = os.getenv("TERMINAL_LOG_LEVEL")

        self._config = AppConfig(
            terminal_config=terminal_settings, host=host, port=port, log_level=log_level
        )

    @property
    def terminal_config(self) -> Optional[TerminalConfig]:
        """Get terminal configuration."""
        return self._config.terminal_config

    @property
    def host(self) -> str:
        """Get server host."""
        return self._config.host

    @property
    def port(self) -> int:
        """Get server port."""
        return self._config.port

    @property
    def log_level(self) -> str:
        """Get log level."""
        return self._config.log_level


# Global config instance
config = Config()
