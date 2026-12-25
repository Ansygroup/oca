"""
Configuration management for the Browser Use API.
"""

import os
import threading
from pathlib import Path
from typing import Optional

import tomllib
from pydantic import BaseModel, Field


def get_project_root() -> Path:
    """Get the project root directory"""
    return Path(__file__).resolve().parent.parent


PROJECT_ROOT = get_project_root()


class BrowserConfig(BaseModel):
    """Browser configuration settings for the browser_use library."""

    # Core browser settings
    headless: bool = Field(
        default=False, description="Whether to run the browser in headless mode"
    )
    disable_security: bool = Field(
        default=True, description="Whether to disable security features"
    )
    keep_alive: bool = Field(
        default=False, description="Whether to keep browser alive between sessions"
    )
    bypass_csp: bool = Field(
        default=True, description="Whether to bypass Content-Security-Policy"
    )

    # Browser paths and directories
    executable_path: Optional[str] = Field(
        default=None, description="Path to the Chrome/Chromium executable to use"
    )
    profile_directory: Optional[str] = Field(
        default=None, description="Chrome profile directory name (e.g. 'Default')"
    )
    user_data_dir: Optional[str] = Field(
        default=None, description="Path to user data directory for browser profile"
    )
    downloads_path: Optional[str] = Field(
        default=None,
        description="Path where downloaded files will be stored",
    )

    # Remote browser connection
    wss_url: Optional[str] = Field(
        default=None, description="The URL to use for the WebSocket connection"
    )
    cdp_url: Optional[str] = Field(
        default=None, description="The URL to use for the CDP connection"
    )

    # Additional browser arguments
    extra_chromium_args: Optional[list] = Field(
        default_factory=list, description="Extra arguments to pass to the browser"
    )


class AppConfig(BaseModel):
    browser_config: Optional[BrowserConfig] = None
    max_sessions: int = 5


class Config:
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
    def _get_config_path() -> Path:
        root = PROJECT_ROOT
        config_path = root / "config" / "config.toml"
        if config_path.exists():
            return config_path
        else:
            # Return None if config file doesn't exist, use defaults
            return None

    def _load_config(self) -> dict:
        config_path = self._get_config_path()
        if config_path is None:
            return {}

        try:
            with open(config_path, "rb") as f:
                return tomllib.load(f)
        except Exception as e:
            print(f"Warning: Could not load config file: {e}")
            return {}

    def _load_initial_config(self) -> None:
        raw_config = self._load_config()
        browser_config = raw_config.get("browser", {})
        app_config = raw_config.get("app", {})

        browser_settings = None

        if browser_config:
            valid_browser_params = {
                k: v
                for k, v in browser_config.items()
                if k in BrowserConfig.__annotations__ and v is not None
            }

            if valid_browser_params:
                browser_settings = BrowserConfig(**valid_browser_params)

        # Load environment variables (override config file)
        if os.getenv("BROWSER_HEADLESS"):
            if browser_settings is None:
                browser_settings = BrowserConfig()
            browser_settings.headless = os.getenv("BROWSER_HEADLESS").lower() == "true"

        if os.getenv("BROWSER_DISABLE_SECURITY"):
            if browser_settings is None:
                browser_settings = BrowserConfig()
            browser_settings.disable_security = (
                os.getenv("BROWSER_DISABLE_SECURITY").lower() == "true"
            )

        if os.getenv("BROWSER_BYPASS_CSP"):
            if browser_settings is None:
                browser_settings = BrowserConfig()
            browser_settings.bypass_csp = (
                os.getenv("BROWSER_BYPASS_CSP").lower() == "true"
            )

        # Browser paths and session options
        if os.getenv("BROWSER_KEEP_ALIVE"):
            if browser_settings is None:
                browser_settings = BrowserConfig()
            browser_settings.keep_alive = (
                os.getenv("BROWSER_KEEP_ALIVE").lower() == "true"
            )

        if os.getenv("BROWSER_USER_DATA_DIR"):
            if browser_settings is None:
                browser_settings = BrowserConfig()
            browser_settings.user_data_dir = os.getenv("BROWSER_USER_DATA_DIR")

        if os.getenv("BROWSER_DOWNLOADS_PATH"):
            if browser_settings is None:
                browser_settings = BrowserConfig()
            browser_settings.downloads_path = os.getenv("BROWSER_DOWNLOADS_PATH")

        # Remote browser connection options
        if os.getenv("BROWSER_EXECUTABLE_PATH"):
            if browser_settings is None:
                browser_settings = BrowserConfig()
            browser_settings.executable_path = os.getenv("BROWSER_EXECUTABLE_PATH")

        if os.getenv("BROWSER_WSS_URL"):
            if browser_settings is None:
                browser_settings = BrowserConfig()
            browser_settings.wss_url = os.getenv("BROWSER_WSS_URL")

        if os.getenv("BROWSER_CDP_URL"):
            if browser_settings is None:
                browser_settings = BrowserConfig()
            browser_settings.cdp_url = os.getenv("BROWSER_CDP_URL")

        # Max sessions from config or environment
        max_sessions = app_config.get("max_sessions", 5)
        if os.getenv("MAX_SESSIONS"):
            try:
                max_sessions = int(os.getenv("MAX_SESSIONS"))
            except ValueError:
                pass

        self._config = AppConfig(
            browser_config=browser_settings, max_sessions=max_sessions
        )

    @property
    def browser_config(self) -> Optional[BrowserConfig]:
        return self._config.browser_config

    @property
    def max_sessions(self) -> int:
        return self._config.max_sessions


# Global config instance
config = Config()
