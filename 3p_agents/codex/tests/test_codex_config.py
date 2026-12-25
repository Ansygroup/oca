import tomllib
from pathlib import Path


def test_repo_codex_config_only_supplies_execution_defaults():
    config_path = Path(__file__).resolve().parent.parent / ".codex" / "config.toml"
    payload = tomllib.loads(config_path.read_text(encoding="utf-8"))

    assert "profile" not in payload
    assert "profiles" not in payload
    assert "model" not in payload
    assert "base_url" not in payload["model_providers"]["noca_proxy"]
    assert payload["approval_policy"] == "never"
    assert payload["model_context_window"] == 200000
    assert payload["model_provider"] == "noca_proxy"
    assert payload["model_providers"]["noca_proxy"]["env_key"] == "NOCA_PROVIDER_API_KEY"
    assert payload["model_providers"]["noca_proxy"]["wire_api"] == "responses"


def test_generated_config_loads_in_installed_codex(tmp_path, monkeypatch):
    import os
    import shutil
    import subprocess
    import pytest

    binary = shutil.which('codex')
    if not binary:
        pytest.skip('Codex CLI is not installed; Docker build separately checks config loading')
    source = Path(__file__).resolve().parent.parent / '.codex' / 'config.toml'
    config = source.read_text()
    (tmp_path / 'config.toml').write_text(config)
    result = subprocess.run([binary, '-c', 'model_providers.noca_proxy.base_url="http://127.0.0.1:9999/v1"', 'features', 'list'], cwd=tmp_path,
                            env={**os.environ, 'CODEX_HOME': str(tmp_path)},
                            capture_output=True, text=True, timeout=30)
    assert result.returncode == 0, result.stderr
