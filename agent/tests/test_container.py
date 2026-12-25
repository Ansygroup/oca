# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Opt-in checks against an already built container; no model or VM required."""
import json
import hashlib
import zipfile
import os
import subprocess
import unittest
from uuid import uuid4


@unittest.skipUnless(os.environ.get("NOCA_CONTAINER_IMAGE"), "requires a built image and Docker")
class ContainerTests(unittest.TestCase):
    def docker(self, *args, success=True):
        result = subprocess.run(["docker", *args], capture_output=True, text=True, timeout=120)
        self.assertEqual(result.returncode == 0, success, result.stderr)
        return result.stdout

    def run_image(self, *args, options=(), success=True):
        return self.docker("run", "--rm", "--read-only", "--tmpfs", "/tmp",
                           *options, os.environ["NOCA_CONTAINER_IMAGE"], *args, success=success)

    def test_apt_packages_include_cve_2026_109518_fix(self):
        """Reject a final image with missing or vulnerable Ubuntu 24.04 APT packages."""
        self.run_image("-ec", """
for package in apt libapt-pkg6.0t64; do
    status="$(dpkg-query -W -f='${db:Status-Status}' "$package")"
    version="$(dpkg-query -W -f='${Version}' "$package")"
    if [ "$status" != installed ] || ! dpkg --compare-versions "$version" ge 2.8.4ubuntu0.1; then
        printf '%s %s (%s): CVE-2026-109518 requires 2.8.4ubuntu0.1 or later\\n' \
            "$package" "$version" "$status" >&2
        exit 1
    fi
done
""", options=("--entrypoint", "/bin/sh"))

    def test_python_on_system_path_without_shell_initialization(self):
        for executable in ("python", "python3", "/usr/local/bin/python3"):
            with self.subTest(executable=executable):
                details = json.loads(self.run_image(
                    "-i", "PATH=/usr/bin:/bin", executable, "-c",
                    "import json, os, sys, noca_agent; "
                    "print(json.dumps([os.getuid(), os.path.realpath(sys.executable), "
                    "list(sys.version_info[:2]), noca_agent.__file__]))",
                    options=("--entrypoint", "/usr/bin/env")))
                self.assertEqual(details[0], 10001)
                self.assertEqual(details[1], "/usr/bin/python3.12")
                self.assertEqual(details[2], [3, 12])
                self.assertIn("/dist-packages/", details[3])

    def test_source_and_attribution_are_readable_by_the_runtime_user(self):
        self.run_image("-c", """
import json, os
from pathlib import Path
root = Path('/opt/noca/open-source')
index = json.loads((root / 'SOURCE_INDEX.json').read_text())
plan = json.loads(Path('/opt/noca/build-inputs/compliance/source-plan.json').read_text())
assert os.getuid() == 10001
assert index['delivery'] == 'in-container'
assert index['base_image'] == plan['base_image']
assert (Path('/THIRD-PARTY.txt').read_bytes() == (root / 'THIRD-PARTY.txt').read_bytes())
assert index['archives']
for item in index['archives']:
    with (root / item['path']).open('rb') as stream:
        assert stream.read(1), item['path']
""", options=("--entrypoint", "python"))

    def test_interactive_and_login_bash_in_container_terminal(self):
        # Exercise a real PTY through docker exec, independent of terminal tools.
        name = "noca-shell-test-" + uuid4().hex
        self.docker("run", "-d", "--name", name, "--read-only", "--tmpfs", "/tmp",
                    "--entrypoint", "/bin/sleep", os.environ["NOCA_CONTAINER_IMAGE"], "120")
        self.addCleanup(self.docker, "rm", "-f", name)
        script = """
set -euo pipefail
[[ $- == *i* && -n $BASH_VERSION && $SHELL == /bin/bash ]]
[[ -t 1 && $(id -u) == 10001 ]]
[[ $(getent passwd agent) == *:/bin/bash ]]
for executable in python python3; do
    "$executable" -c 'import noca_agent, sys; assert sys.version_info[:2] == (3, 12)'
done
printf 'terminal-ok\\n'
"""
        for flags in ("-ic", "-lic"):
            with self.subTest(flags=flags):
                output = self.docker("exec", "-t", "-e", "PATH=/usr/bin:/bin", name,
                                     "bash", flags, script)
                self.assertIn("terminal-ok", output)

    def test_installed_nonroot_runtime_and_external_configuration(self):
        self.assertIn("usage:", self.run_image())
        details = json.loads(self.run_image("-c", """
import importlib.metadata, json, os, platform, shutil, sys
from pathlib import Path
import noca_agent
print(json.dumps({'uid': os.getuid(), 'package': noca_agent.__file__,
                  'version': importlib.metadata.version('noca-agent'),
                  'scp': shutil.which('scp'), 'sshpass': shutil.which('sshpass'),
                  'os_release': dict(line.split('=', 1) for line in Path('/etc/os-release').read_text().splitlines() if '=' in line),
                  'python': list(sys.version_info[:2]), 'libc': platform.libc_ver()}))
""", options=("--entrypoint", "python")))
        self.assertEqual(details["uid"], 10001)
        self.assertIn("/dist-packages/", details["package"])
        self.assertTrue(details["scp"] and details["sshpass"])
        self.assertEqual(details["os_release"]["ID"].strip('"'), "ubuntu")
        self.assertEqual(details["os_release"]["VERSION_ID"].strip('"'), "24.04")
        self.assertEqual(details["python"], [3, 12])
        self.assertEqual(details["libc"][0], "glibc")
        self.assertGreaterEqual(tuple(map(int, details["libc"][1].split('.'))), (2, 39))
        config = json.loads(self.run_image("config", options=(
            "-e", "NOCA_AGENT_MODELS__DEFAULT__MODEL=test-model",
            "-e", "NOCA_AGENT_MODELS__DEFAULT__BASE_URL=https://example.com/v1",
            "-e", "NOCA_AGENT_MODELS__DEFAULT__API_KEY=container-secret-marker")))
        self.assertTrue(config["ok"])
        self.assertNotIn("container-secret-marker", json.dumps(config))
        error = json.loads(self.run_image("--config", "/missing.toml", "config", success=False))
        self.assertFalse(error["ok"])

    def test_human_state_survives_container_replacement(self):
        volume = "noca-container-test-" + uuid4().hex
        self.docker("volume", "create", volume)
        self.addCleanup(self.docker, "volume", "rm", volume)
        # Environment configuration works with remote Docker daemons (including
        # CI's docker:dind), where host bind-mount paths are unavailable.
        options = ("--mount", f"type=volume,src={volume},dst=/var/lib/noca",
                   "-e", "NOCA_AGENT_MODELS__DEFAULT__MODEL=test",
                   "-e", "NOCA_AGENT_MODELS__DEFAULT__BASE_URL=https://example.com/v1")
        # Real orchestrator/store/SDK, with a deterministic planning question.
        self.run_image("-c", """
import asyncio
from pydantic_ai.messages import ModelResponse, ToolCallPart
from pydantic_ai.models.function import FunctionModel
from noca_agent.clients import ServiceClients
from noca_agent.config import load_settings
from noca_agent.orchestrator import Orchestrator
from noca_agent.store import Store
async def main():
    settings = load_settings()
    async with ServiceClients(settings) as clients:
        model = FunctionModel(lambda messages, info: ModelResponse(parts=[
            ToolCallPart('clarify', {'question': 'Which release?'})]))
        runner = Orchestrator(settings, Store(settings.state_dir, create=True), clients,
                              approval_required=lambda *args: True, planner_model=model)
        result = await runner.run('persistent', 'Verify release', 'sequential')
        assert result['status'] == 'awaiting_input'
asyncio.run(main())
""", options=(*options, "--entrypoint", "python"))

        def invoke(command, *args):
            return json.loads(self.run_image(command,
                "--task-id", "persistent", *args, options=options))["data"]

        first = invoke("status")
        self.assertEqual(first["status"], "awaiting_input")
        request = next(r for r in first["requests"] if r["kind"] == "input")
        invoke("respond", "--request-id", request["id"], "--answer", "release-A")
        answered = invoke("status")
        self.assertEqual(answered["requests"][0]["response"], {"answer": "release-A"})
        self.assertEqual(answered["used_requests"], first["used_requests"])
        self.assertEqual(invoke("stop")["task_status"], "stopped")
        self.assertEqual(invoke("status")["status"], "stopped")

    @unittest.skipUnless(os.environ.get("NOCA_TEST_WHEEL"), "requires the exported application wheel")
    def test_image_contains_the_exported_application_wheel(self):
        with zipfile.ZipFile(os.environ["NOCA_TEST_WHEEL"]) as wheel:
            expected = {name: hashlib.sha256(wheel.read(name)).hexdigest()
                        for name in wheel.namelist() if name.startswith("noca_agent/") and not name.endswith("/")}
        self.assertTrue(expected)
        actual = json.loads(self.run_image("-c", """
import hashlib,json,pathlib,noca_agent
root=pathlib.Path(noca_agent.__file__).parent
print(json.dumps({"noca_agent/"+str(p.relative_to(root)):hashlib.sha256(p.read_bytes()).hexdigest()
                  for p in root.rglob("*") if p.is_file() and "__pycache__" not in p.parts}))
""", options=("--entrypoint", "python")))
        self.assertEqual(actual, expected)
