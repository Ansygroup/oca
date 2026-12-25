import json
import tomllib
from pathlib import Path

from app.config import AppConfig, PROJECT_ROOT, _load_toml_config, config
from app.audit import configured_secrets, redact


def test_main_config_controls_model_services_and_state(tmp_path, monkeypatch):
    for name in ('NOCA_RUNS_DIR', 'NOCA_CODEX_HOME', 'NOCA_WORKSPACE_ROOT'):
        monkeypatch.delenv(name, raising=False)
    source = tmp_path / 'config.toml'
    source.write_text('''state_dir = "/tmp/main-config-state"
[models.default]
model = "router/custom-model"
base_url = "https://router.example/v1"
api_key = "test-main-secret"
[services]
base_host = "test-vm"
''')
    monkeypatch.setenv('NOCA_CONFIG_FILE', str(source))
    settings = AppConfig.model_validate(_load_toml_config())
    assert settings.codex_provider_metadata['model'] == 'router/custom-model'
    assert settings.codex_provider_metadata['base_url'] == 'https://router.example/v1'
    assert settings.codex_provider_metadata['config_source'] == str(source)
    assert settings.resolved_runs_dir == Path('/tmp/main-config-state').resolve()
    assert settings.resolved_workspace_root == PROJECT_ROOT / 'workspace'
    assert settings.resolved_codex_home == PROJECT_ROOT / '.codex-home'
    assert settings.services.browser_url == 'https://test-vm:8001'
    assert 'test-main-secret' not in json.dumps(settings.codex_provider_metadata)
    monkeypatch.setattr(config, 'models', settings.models)
    assert redact('echo test-main-secret', configured_secrets()) == 'echo [redacted]'


def test_example_uses_shared_config_without_path_overrides():
    data = tomllib.loads((Path(__file__).parents[1] / 'config/config.toml.example').read_text())
    assert 'harness' not in data and 'codex' not in data
    assert AppConfig.model_validate(data).default_model_settings is not None


def test_noca_image_state_directory_and_explicit_harness_override(tmp_path, monkeypatch):
    monkeypatch.delenv('NOCA_RUNS_DIR', raising=False)
    monkeypatch.setenv('NOCA_AGENT_STATE_DIR', str(tmp_path / 'image-state'))
    settings = AppConfig(state_dir=str(tmp_path / 'config-state'))
    assert settings.resolved_runs_dir == tmp_path / 'image-state'
    monkeypatch.setenv('NOCA_RUNS_DIR', str(tmp_path / 'override'))
    assert settings.resolved_runs_dir == tmp_path / 'override'
