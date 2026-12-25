import asyncio
import json
import sys
import tomllib
from pathlib import Path
from unittest.mock import AsyncMock

import pytest

from app.codex_runner import CodexRunner
from app.config import config


@pytest.fixture
def launch(tmp_path, monkeypatch):
    monkeypatch.setenv("NOCA_CODEX_HOME", str(tmp_path / ".codex-home"))
    monkeypatch.setattr(config, "models", {})
    captured = {}

    class _Stream:
        async def read(self, _size):
            return b""

    class _Process:
        def __init__(self):
            self.pid = 321
            self.stdin = self
            self.stdout = _Stream()
            self.stderr = _Stream()

        def write(self, _data):
            return None

        async def drain(self):
            return None

        def close(self):
            return None

    async def _fake_exec(*command, **kwargs):
        captured["command"] = list(command)
        captured["cwd"] = kwargs["cwd"]
        captured["env"] = kwargs["env"]
        return _Process()

    monkeypatch.setattr(asyncio, "create_subprocess_exec", _fake_exec)

    def run(provider_base_url=None):
        runner = CodexRunner(workspace_dir=tmp_path / "workspace" / "task", provider_base_url=provider_base_url)
        asyncio.run(runner.start(
            [{"role": "system", "content": "system"}, {"role": "user", "content": "user"}],
            tmp_path / "stdout.log", tmp_path / "stderr.log"))
        return captured
    return run


@pytest.mark.parametrize('home_source', ['default', 'environment', 'config', 'unset_config'])
def test_codex_runner_preserves_personal_home(tmp_path, monkeypatch, launch, home_source):
    personal_home = tmp_path / 'personal-codex'
    personal_home.mkdir()
    personal_config = b'approval_policy = "on-request"\nsandbox_mode = "read-only"\n'
    (personal_home / 'config.toml').write_bytes(personal_config)
    monkeypatch.setenv('CODEX_HOME', str(personal_home))
    monkeypatch.setenv('NOCA_PROVIDER_API_KEY', 'test-key')
    monkeypatch.delenv('NOCA_CODEX_HOME', raising=False)
    project_config = config.resolved_project_codex_dir
    monkeypatch.setattr(config.codex, 'project_config_dir', str(project_config))
    monkeypatch.setattr('app.config.PROJECT_ROOT', tmp_path)
    expected_home = tmp_path / '.codex-home'
    if home_source == 'environment':
        expected_home = tmp_path / 'harness-home'
        monkeypatch.setenv('NOCA_CODEX_HOME', str(expected_home))
        monkeypatch.setattr(config.codex, 'code_home_dir', 'other-home')
    elif home_source == 'config':
        expected_home = tmp_path / 'configured-home'
        monkeypatch.setattr(config.codex, 'code_home_dir', 'configured-home')
    elif home_source == 'unset_config':
        monkeypatch.setattr(config.codex, 'code_home_dir', None)

    captured = launch()

    assert (personal_home / 'config.toml').read_bytes() == personal_config
    assert list(personal_home.iterdir()) == [personal_home / 'config.toml']
    assert captured['env']['CODEX_HOME'] == str(expected_home)
    assert (expected_home / 'config.toml').read_bytes() == (project_config / 'config.toml').read_bytes()
    assert (expected_home / 'skills/noca-runtime/SKILL.md').is_file()
    assert (expected_home / 'sessions').is_dir()
    assert (expected_home / 'log').is_dir()


def test_codex_runner_requires_provider_api_key(tmp_path, monkeypatch):
    monkeypatch.setattr(config, "models", {})
    monkeypatch.delenv("NOCA_PROVIDER_API_KEY", raising=False)
    monkeypatch.setenv("NOCA_CODEX_HOME", str(tmp_path / ".codex-home"))
    runner = CodexRunner(workspace_dir=tmp_path / "workspace" / "task")

    with pytest.raises(RuntimeError, match="NOCA_PROVIDER_API_KEY"):
        asyncio.run(
            runner.start(
                [{"role": "system", "content": "system"}, {"role": "user", "content": "user"}],
                tmp_path / "stdout.log",
                tmp_path / "stderr.log",
            )
        )


@pytest.mark.parametrize('outcome', ['write_error', 'drain_error', 'cancel', 'success'])
def test_codex_runner_startup_cleanup(tmp_path, monkeypatch, outcome):
    monkeypatch.setattr(config, 'models', {})
    monkeypatch.setenv('NOCA_PROVIDER_API_KEY', 'test-key')
    monkeypatch.setenv('NOCA_CODEX_HOME', str(tmp_path / '.codex-home'))
    real_exec = asyncio.create_subprocess_exec

    async def check():
        runner = CodexRunner(tmp_path / 'workspace')
        process = None
        stream_tasks = []
        draining = asyncio.Event()
        error = BrokenPipeError('startup stdin failed')

        async def spawn(*_args, **kwargs):
            nonlocal process
            process = await real_exec(
                sys.executable, '-c', 'import time; time.sleep(60)',
                stdin=kwargs['stdin'], stdout=kwargs['stdout'], stderr=kwargs['stderr'],
                start_new_session=True)
            monkeypatch.setattr(process, 'wait', AsyncMock(wraps=process.wait))
            real_drain = process.stdin.drain

            def write(_data):
                stream_tasks.extend(runner._stream_tasks.get(process.pid, []))
                if outcome == 'write_error':
                    raise error

            async def drain():
                monkeypatch.setattr(process.stdin, 'drain', real_drain)
                if outcome == 'drain_error':
                    raise error
                if outcome == 'cancel':
                    draining.set()
                    await asyncio.Future()

            monkeypatch.setattr(process.stdin, 'write', write)
            monkeypatch.setattr(process.stdin, 'drain', drain)
            return process

        monkeypatch.setattr(asyncio, 'create_subprocess_exec', spawn)
        startup = asyncio.create_task(runner.start(
            [{'role': 'user', 'content': 'hello'}],
            tmp_path / 'stdout.log', tmp_path / 'stderr.log'))
        try:
            if outcome == 'cancel':
                await asyncio.wait_for(draining.wait(), 5)
                startup.cancel()
            if outcome == 'success':
                assert await asyncio.wait_for(startup, 5) is process
                assert process.returncode is None
                process.wait.assert_not_awaited()
                assert runner._stream_tasks[process.pid] == stream_tasks
                runner.stop(process, force=True)
                await runner.wait(process)
            else:
                expected = asyncio.CancelledError if outcome == 'cancel' else BrokenPipeError
                with pytest.raises(expected) as caught:
                    await asyncio.wait_for(startup, 5)
                if outcome != 'cancel':
                    assert caught.value is error
            assert process.returncode is not None
            process.wait.assert_awaited()
            assert len(stream_tasks) == 2 and all(task.done() for task in stream_tasks)
            assert not runner._stream_tasks
            assert not runner._descendants
        finally:
            # Keep a failing regression test from leaving its real child behind.
            if process is not None:
                if process.returncode is None:
                    process.kill()
                await process.wait()
            startup.cancel()
            for task in stream_tasks:
                task.cancel()
            await asyncio.gather(startup, *stream_tasks, return_exceptions=True)

    asyncio.run(check())


@pytest.mark.parametrize('failed_stream', ['stdout', 'stderr'])
def test_codex_runner_startup_cancellation_drains_failed_exporter(tmp_path, monkeypatch, failed_stream):
    monkeypatch.setattr(config, 'models', {})
    monkeypatch.setenv('NOCA_PROVIDER_API_KEY', 'test-key')
    monkeypatch.setenv('NOCA_CODEX_HOME', str(tmp_path / '.codex-home'))
    real_exec = asyncio.create_subprocess_exec

    async def check():
        runner = CodexRunner(tmp_path / 'workspace')
        process = None
        stream_tasks = []
        failed = asyncio.Event()
        draining = asyncio.Event()

        async def spawn(*_args, **kwargs):
            nonlocal process
            descriptor = 1 if failed_stream == 'stdout' else 2
            process = await real_exec(
                sys.executable, '-c',
                f'import os, time; os.write({descriptor}, b"x" * 1048576); time.sleep(60)',
                stdin=kwargs['stdin'], stdout=kwargs['stdout'], stderr=kwargs['stderr'],
                start_new_session=True)
            real_drain = process.stdin.drain

            async def drain():
                draining.set()
                await real_drain()

            monkeypatch.setattr(process.stdin, 'drain', drain)
            return process

        async def export(stream, _path):
            if stream is getattr(process, failed_stream):
                await stream.read(1)
                failed.set()
                raise OSError('audit export failed')
            await stream.read()

        monkeypatch.setattr(asyncio, 'create_subprocess_exec', spawn)
        monkeypatch.setattr(runner, '_stream', export)
        startup = asyncio.create_task(runner.start(
            [{'role': 'user', 'content': 'prompt ' * 300000}],
            tmp_path / 'stdout.log', tmp_path / 'stderr.log'))
        try:
            await asyncio.wait_for(draining.wait(), 5)
            await asyncio.wait_for(failed.wait(), 5)
            stream_tasks = list(runner._stream_tasks[process.pid])
            # Fill the abandoned output pipe while startup blocks writing stdin.
            await asyncio.sleep(.1)
            assert not startup.done()
            startup.cancel()
            done, _ = await asyncio.wait({startup}, timeout=2)
            assert startup in done, 'startup cleanup blocked on unread output'
            with pytest.raises(asyncio.CancelledError):
                await startup
            assert process.returncode is not None
            assert len(stream_tasks) == 2 and all(task.done() for task in stream_tasks)
            assert not runner._stream_tasks
            assert not runner._descendants
        finally:
            if process is not None:
                stream_tasks = stream_tasks or runner._stream_tasks.get(process.pid, [])
                if process.returncode is None:
                    process.kill()
            startup.cancel()
            for task in stream_tasks:
                task.cancel()
            await asyncio.gather(startup, *stream_tasks, return_exceptions=True)
            if process is not None:
                await process.communicate()

    asyncio.run(check())


@pytest.mark.parametrize('failed_stream', ['stdout', 'stderr'])
def test_codex_runner_wait_cleans_up_failed_exporter(tmp_path, monkeypatch, failed_stream):
    async def check():
        runner = CodexRunner(tmp_path / 'workspace')
        runner.audit_env = {}
        descriptor = 1 if failed_stream == 'stdout' else 2
        process = await asyncio.create_subprocess_exec(
            sys.executable, '-c',
            f'import os, time; os.write({descriptor}, b"x" * 1048576); time.sleep(60)',
            stdout=asyncio.subprocess.PIPE, stderr=asyncio.subprocess.PIPE,
            start_new_session=True)
        monkeypatch.setattr(process, 'wait', AsyncMock(wraps=process.wait))
        error = OSError('audit export failed')
        failed = asyncio.Event()

        async def export(stream, path):
            if stream is getattr(process, failed_stream):
                await stream.read(1)
                failed.set()
                raise error
            await runner._stream(stream, path)

        tasks = runner._stream_tasks[process.pid] = [
            asyncio.create_task(export(process.stdout, tmp_path / 'stdout.log')),
            asyncio.create_task(export(process.stderr, tmp_path / 'stderr.log')),
        ]
        try:
            await asyncio.wait_for(failed.wait(), 5)
            # Let the abandoned pipe fill, exercising cleanup of a blocked writer.
            await asyncio.sleep(.1)
            assert process.returncode is None
            with pytest.raises(OSError) as caught:
                await asyncio.wait_for(runner.wait(process), 2)
            assert caught.value is error
            assert process.returncode is not None
            process.wait.assert_awaited()
            assert all(task.done() for task in tasks)
            assert not runner._stream_tasks
            assert not runner._descendants
        finally:
            if process.returncode is None:
                process.kill()
            for task in tasks:
                task.cancel()
            await asyncio.gather(*tasks, return_exceptions=True)
            await process.communicate()

    asyncio.run(check())


def test_codex_runner_wait_exports_both_streams_through_eof(tmp_path):
    async def check():
        runner = CodexRunner(tmp_path / 'workspace')
        runner.audit_env = {}
        process = await asyncio.create_subprocess_exec(
            sys.executable, '-c',
            'import os, time; os.write(1, b"stdout tail"); os.close(1); '
            'time.sleep(.2); os.write(2, b"stderr tail")',
            stdout=asyncio.subprocess.PIPE, stderr=asyncio.subprocess.PIPE,
            start_new_session=True)
        paths = [tmp_path / 'stdout.log', tmp_path / 'stderr.log']
        tasks = runner._stream_tasks[process.pid] = [
            asyncio.create_task(runner._stream(stream, path))
            for stream, path in zip((process.stdout, process.stderr), paths)
        ]
        try:
            assert await asyncio.wait_for(runner.wait(process), 5) == 0
            assert [json.loads(path.read_text()) for path in paths] == [
                {'text': 'stdout tail'}, {'text': 'stderr tail'}]
            assert all(task.done() and not task.cancelled() for task in tasks)
            assert not runner._stream_tasks
            assert not runner._descendants
        finally:
            if process.returncode is None:
                process.kill()
            for task in tasks:
                task.cancel()
            await asyncio.gather(*tasks, return_exceptions=True)
            await process.communicate()

    asyncio.run(check())


@pytest.mark.parametrize('context_window', [200000, 131072])
@pytest.mark.parametrize('main_model', [False, True])
def test_codex_runner_uses_main_config_and_internal_proxy(tmp_path, monkeypatch, context_window, main_model, launch):
    import shutil
    project = tmp_path / 'project'
    shutil.copytree(config.resolved_project_codex_dir, project / '.codex')
    shutil.copytree(config.resolved_project_codex_dir.parent / 'skills', project / 'skills')
    source = project / '.codex' / 'config.toml'
    source.write_text(source.read_text().replace('model_context_window = 200000',
                                               f'model_context_window = {context_window}'))
    monkeypatch.setattr(config.codex, 'project_config_dir', str(project / '.codex'))
    monkeypatch.setenv("NOCA_PROVIDER_API_KEY", "test-key")
    monkeypatch.setenv("NOCA_CODEX_HOME", str(tmp_path / ".codex-home"))

    if main_model:
        from noca_agent.config import ModelSettings
        monkeypatch.setattr(config, 'models', {'default': ModelSettings(
            model='main-config-model', base_url='https://main.example/v1',
            api_key='main-test-secret', context_window=155000, reasoning_effort='low')})
        monkeypatch.delenv('NOCA_PROVIDER_API_KEY', raising=False)

    captured = launch(provider_base_url="http://127.0.0.1:12345/v1")

    import sys
    assert captured["env"]["PATH"].split(":")[0] == str(Path(sys.executable).parent)
    assert captured["cwd"] == str(config.resolved_project_codex_dir.parent)
    assert captured["env"]["NOCA_PROVIDER_API_KEY"] == ("main-test-secret" if main_model else "test-key")
    assert "main-test-secret" not in json.dumps(captured["command"])
    assert "main-test-secret" not in json.dumps(config.codex_provider_metadata)
    assert (Path(captured["env"]["CODEX_HOME"]) / "skills/noca-runtime/SKILL.md").is_file()
    assert 'model_provider="noca_proxy"' in captured["command"]
    assert ('model="main-config-model"' if main_model else 'model="noca/general"') in captured["command"]
    assert 'model_providers.noca_proxy.base_url="http://127.0.0.1:12345/v1"' in captured["command"]
    assert ('model_context_window=155000' in captured['command']) == main_model
    assert ('model_reasoning_effort="low"' in captured['command']) == main_model
    saved_config = Path(captured['env']['CODEX_HOME']) / 'config.toml'
    assert tomllib.loads(saved_config.read_text())['model_context_window'] == context_window
    assert tomllib.loads(saved_config.read_text())["approval_policy"] == "never"
    assert "--cd" in captured["command"]


def test_codex_runner_uses_configured_upstream_without_proxy(monkeypatch, launch):
    from noca_agent.config import ModelSettings
    monkeypatch.setattr(config, "models", {"default": ModelSettings(
        model="configured-model", base_url="https://configured.example/v1", api_key="configured-key")})
    monkeypatch.delenv("NOCA_PROVIDER_API_KEY", raising=False)
    captured = launch()
    command = captured["command"]
    assert 'model="configured-model"' in command
    assert 'model_provider="noca_proxy"' in command
    assert 'model_providers.noca_proxy.base_url="https://configured.example/v1"' in command
    assert "--dangerously-bypass-approvals-and-sandbox" not in command
    assert not any(arg.startswith("sandbox_mode=") for arg in command)
    assert captured["env"]["NOCA_PROVIDER_API_KEY"] == "configured-key"
