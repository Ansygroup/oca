from __future__ import annotations

import asyncio
import os
import json
import shutil
import signal
import sys
import psutil
from asyncio.subprocess import Process
from pathlib import Path
from typing import Dict, List

from app.config import config
from app.logger import logger


class CodexRunner:
    def __init__(self, workspace_dir: Path, env_overrides: Dict[str, str] | None = None, *, provider_base_url: str | None = None):
        self.workspace_dir = workspace_dir
        self.provider_base_url = provider_base_url
        self.env_overrides = env_overrides or {}
        self._stream_tasks: Dict[int, List[asyncio.Task]] = {}
        self._descendants: dict[int, dict[int, psutil.Process]] = {}

    async def start(self, bootstrap_messages: List[Dict[str, str]], stdout_path: Path, stderr_path: Path) -> Process:
        self.workspace_dir.mkdir(parents=True, exist_ok=True)
        env = os.environ.copy()
        env.update(self.env_overrides)
        env["PATH"] = f"{Path(sys.executable).parent}:{config.resolved_project_codex_dir.parent / 'bin'}:{env.get('PATH', '')}"
        env["NOCA_RUN_ID"] = stdout_path.parent.name
        if config.resolved_codex_home:
            config.resolved_codex_home.mkdir(parents=True, exist_ok=True)
            (config.resolved_codex_home / "sessions").mkdir(parents=True, exist_ok=True)
            (config.resolved_codex_home / "log").mkdir(parents=True, exist_ok=True)
            project_codex_config = config.resolved_project_codex_dir / "config.toml"
            if config.codex.project_config_enabled and project_codex_config.exists():
                codex_home_config = config.resolved_codex_home / "config.toml"
                codex_home_config.write_text(
                    project_codex_config.read_text(encoding="utf-8"),
                    encoding="utf-8",
                )
            skill_source = config.resolved_project_codex_dir.parent / "skills" / config.codex.skill_name
            if skill_source.is_dir():
                shutil.copytree(skill_source, config.resolved_codex_home / "skills" / config.codex.skill_name, dirs_exist_ok=True)
            env["CODEX_HOME"] = str(config.resolved_codex_home)
        api_key_env_var = "NOCA_PROVIDER_API_KEY"
        model_settings = config.default_model_settings
        if not env.get(api_key_env_var) and model_settings and model_settings.api_key:
            env[api_key_env_var] = model_settings.api_key.get_secret_value()
        if not env.get(api_key_env_var):
            raise RuntimeError(
                f"Missing required provider API key environment variable '{api_key_env_var}'. "
                f"Export it before starting the harness."
            )
        provider_metadata = config.codex_provider_metadata
        # Main-config model settings override Codex execution defaults.
        config_overrides = []
        provider_id = provider_metadata["provider_id"]
        base_url = self.provider_base_url or provider_metadata["base_url"]
        config_overrides.extend([
            f'model_provider={json.dumps(provider_id)}',
            f'model={json.dumps(provider_metadata["model"])}',
            f'model_providers.{provider_id}.name="NOCA"',
            f'model_providers.{provider_id}.env_key={json.dumps(api_key_env_var)}',
            f'model_providers.{provider_id}.wire_api="responses"',
            f'model_providers.{provider_id}.base_url={json.dumps(base_url)}',
        ])
        if model_settings:
            if model_settings.context_window is not None:
                config_overrides.append(f'model_context_window={model_settings.context_window}')
            if model_settings.reasoning_effort is not None:
                config_overrides.append(f'model_reasoning_effort={json.dumps(model_settings.reasoning_effort)}')
        command = [config.codex.binary]
        for override in config_overrides:
            command.extend(["-c", override])
        command.extend(config.codex.args)
        command.extend(["--cd", str(self.workspace_dir)])
        logger.info(
            "Launching Codex runtime: command=%s workspace=%s provider=%s model=%s config_source=%s",
            command,
            self.workspace_dir,
            provider_metadata["provider_id"],
            provider_metadata["model"],
            provider_metadata["config_source"],
        )
        if env.get("NOCA_TASK_ID") and env.get("NOCA_RUNS_DIR"):
            from app.audit import record
            record("codex_bootstrap",
                {"messages": bootstrap_messages, "provider": provider_metadata}, source="model", run_id=stdout_path.parent.name)
        self.audit_env = env
        self.audit_run_id = stdout_path.parent.name
        process = await asyncio.create_subprocess_exec(
            *command,
            cwd=str(config.resolved_project_codex_dir.parent),
            env=env,
            start_new_session=True,
            stdin=asyncio.subprocess.PIPE,
            stdout=asyncio.subprocess.PIPE,
            stderr=asyncio.subprocess.PIPE,
        )
        stream_tasks = self._stream_tasks[process.pid] = []
        try:
            for stream, path in ((process.stdout, stdout_path), (process.stderr, stderr_path)):
                stream_tasks.append(asyncio.create_task(self._stream(stream, path)))
            prompt_text = "\n\n".join(message["content"] for message in bootstrap_messages) + "\n"
            assert process.stdin is not None
            process.stdin.write(prompt_text.encode("utf-8"))
            await process.stdin.drain()
            process.stdin.close()
        except BaseException:
            # Until start returns, Runtime.run cannot clean up this process.
            try:
                self.stop(process, force=True)
                for task in stream_tasks:
                    task.cancel()
                await asyncio.gather(*stream_tasks, return_exceptions=True)
                # Drain abandoned pipes so buffered output cannot block reaping.
                await process.communicate()
            finally:
                self._stream_tasks.pop(process.pid, None)
                self._descendants.pop(process.pid, None)
            raise
        return process

    def _track_descendants(self, process: Process) -> None:
        children = self._descendants.setdefault(process.pid, {})
        try:
            for child in psutil.Process(process.pid).children(recursive=True):
                # psutil retains process identity, preventing signals to reused PIDs.
                child.create_time()
                children[child.pid] = child
        except psutil.NoSuchProcess:
            pass

    def stop(self, process: Process, *, force: bool = False) -> None:
        # Codex's npm launcher and its tools are descendants of this session.
        # Settle all of them before releasing the native runner lock.
        self._track_descendants(process)
        for child in reversed(list(self._descendants.get(process.pid, {}).values())):
            try:
                child.send_signal(signal.SIGKILL if force else signal.SIGTERM)
            except psutil.NoSuchProcess:
                pass
        try:
            if process.returncode is None:
                process.send_signal(signal.SIGKILL if force else signal.SIGTERM)
        except ProcessLookupError:
            pass

    async def wait(self, process: Process) -> int:
        stream_tasks = self._stream_tasks.get(process.pid, [])
        try:
            # Codex tools can create new sessions/process groups. Track the tree
            # while its parent exists; OpenShell only permits positive-PID signals.
            while process.returncode is None:
                self._track_descendants(process)
                for task in stream_tasks:
                    if task.done():
                        task.result()
                await asyncio.sleep(.05)
            self.stop(process, force=True)
            if stream_tasks:
                await asyncio.gather(*stream_tasks)
            return await process.wait()
        except BaseException:
            self.stop(process, force=True)
            for task in stream_tasks:
                task.cancel()
            await asyncio.gather(*stream_tasks, return_exceptions=True)
            # Drain abandoned pipes so buffered output cannot block reaping.
            await process.communicate()
            raise
        finally:
            self.stop(process, force=True)
            self._stream_tasks.pop(process.pid, None)
            self._descendants.pop(process.pid, None)

    async def _stream(self, stream, destination: Path) -> None:
        from app.audit import record, redact, configured_secrets
        destination.parent.mkdir(parents=True, exist_ok=True)
        env = self.audit_env
        task_id = env.get("NOCA_TASK_ID")
        audited = bool(task_id and env.get("NOCA_RUNS_DIR"))
        source = "codex.stdout" if destination.name.endswith("stdout.log") else "codex.stderr"
        secrets = configured_secrets() + [v for k, v in env.items() if "API_KEY" in k or "AUTH_TOKEN" in k]
        def export_line(raw, fh):
            line = raw.decode("utf-8", errors="replace")
            try:
                payload = json.loads(line)
            except ValueError:
                payload = {"text": line}
            if not isinstance(payload, dict):
                payload = {"value": payload}
            payload = redact(payload, secrets)
            if audited:
                record(payload.get("type", source), payload, source=source, run_id=self.audit_run_id)
            # Human-readable export; SQLite remains the query source.
            fh.write(json.dumps(payload, ensure_ascii=False) + "\n")
            fh.flush()
        pending = b""
        with destination.open("a", encoding="utf-8") as fh:
            while True:
                chunk = await stream.read(4096)
                if not chunk:
                    break
                pending += chunk
                while b"\n" in pending:
                    line, pending = pending.split(b"\n", 1)
                    export_line(line, fh)
            if pending:
                export_line(pending, fh)
