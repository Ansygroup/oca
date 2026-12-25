# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Installed/source CLI through real HTTP boundaries, SDK, orchestrator and SQLite."""

from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
from threading import Thread
import unittest


class OrchestratorCLITests(unittest.TestCase):
    def test_run_and_fresh_process_queries_with_approval_and_without(self):
        self.exercise()

    def exercise(self):
        calls = []

        class Handler(BaseHTTPRequestHandler):
            def log_message(self, *args):
                pass

            def do_POST(self):
                raw = self.rfile.read(int(self.headers.get("Content-Length", "0")))
                data = json.loads(raw) if raw else {}
                if self.path == "/v1/chat/completions":
                    tools = {t["function"]["name"] for t in data["tools"]}
                    if "propose_plan" in tools:
                        prompt = json.loads(data["messages"][-1]["content"])
                        tool, args = "propose_plan", {"steps": [{"id": "verify", "description": "Run echo check and verify output",
                            "profile": "terminal_use", "dependencies": []}]}
                        if "clarify" in prompt["query"] and not prompt["context"].get("responses"):
                            tool, args = "clarify", {"question": "Which release?"}
                    elif "assess" in tools:
                        prompt = json.loads(data["messages"][-1]["content"])
                        context = prompt["context"]
                        result = context["results"][0]
                        tool, args = "assess", {"conclusion": "Output verified", "requirements": [
                            {"requirement_id": r["requirement_id"], "status": "satisfied", "reason": "Observed command output",
                             "evidence": [{"step_id": "verify", "observation_id": result["output"]["evidence"][0]}]}
                            for r in context["requirements"]]}
                    else:
                        outputs = [m for m in data["messages"] if m["role"] == "tool"]
                        if outputs and "denied" in outputs[-1]["content"].lower():
                            tool, args = "ask_user", {"question": "Which alternative should I use?"}
                        elif outputs:
                            observed = json.loads(outputs[-1]["content"])
                            tool, args = "terminate", {"status": "completed", "conclusion": "check verified",
                                                      "evidence": [observed["observation_id"]]}
                        else:
                            tool, args = "terminal", {"command": "run", "shell_command": "echo check"}
                    response = {"id": "response", "object": "chat.completion", "created": 1, "model": "test",
                                "choices": [{"index": 0, "finish_reason": "tool_calls", "message": {
                                    "role": "assistant", "content": None, "tool_calls": [{"id": "call-" + tool,
                                        "type": "function", "function": {"name": tool, "arguments": json.dumps(args)}}]}}],
                                "usage": {"prompt_tokens": 10, "completion_tokens": 10, "total_tokens": 20}}
                else:
                    calls.append(self.path)
                    response = {"success": True, "return_code": 0, "output": "check", "working_directory": "/tmp"}
                body = json.dumps(response).encode()
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)

        server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        thread = Thread(target=server.serve_forever, daemon=True)
        thread.start()
        self.addCleanup(server.server_close)
        self.addCleanup(server.shutdown)
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            url = f"http://127.0.0.1:{server.server_port}"
            config = root / "config.toml"
            config.write_text(f'''state_dir = {json.dumps(str(root / "state"))}
[models.default]
model = "test"
base_url = "{url}/v1"
[services]
computer_use_url = "{url}"
browser_url = "{url}"
terminal_use_url = "{url}"
[limits]
max_model_requests = 10
request_timeout_seconds = 5
''', encoding="utf-8")
            env = {k: v for k, v in os.environ.items() if not k.startswith("NOCA_AGENT_")}
            if not env.get("NOCA_TEST_INSTALLED"):
                env["PYTHONPATH"] = str(Path(__file__).resolve().parents[1] / "src")
            env["PATH"] = str(Path(sys.executable).parent) + os.pathsep + env["PATH"]

            def invoke(*args, expect=0):
                command = [sys.executable, "-B", "-m", "noca_agent", "--config", str(config), *args]
                child = subprocess.run(command,
                                       cwd=root, env=env, capture_output=True, text=True, timeout=30)
                self.assertEqual(child.returncode, expect, child.stderr)
                return json.loads(child.stdout)["data" if expect == 0 else "error"]

            approved = invoke("run", "--task-id", "approved", "--query", "Verify check output",
                              "--mode", "parallel", "--approve-tools")
            self.assertEqual(approved["status"], "succeeded", approved)
            self.assertEqual(approved["used_requests"], 4)
            self.assertEqual(calls.count("/command/execute"), 1)
            self.assertEqual(invoke("result", "--task-id", "approved")["final"], approved["final"])
            pending = invoke("run", "--task-id", "pending", "--query", "Verify check output", "--mode", "sequential")
            self.assertEqual(pending["status"], "awaiting_input", pending)
            self.assertEqual(calls.count("/command/execute"), 1, "Unapproved tool must not reach the service")
            self.assertTrue(invoke("status", "--task-id", "pending")["requests"][0]["payload"]["approvals"])
            self.assertEqual(invoke("resume", "--task-id", "pending", expect=4)["code"], "unanswered_input")
            request = pending["requests"][0]["id"]
            invoke("respond", "--task-id", "pending", "--request-id", request, "--decision", "approve")
            completed = invoke("resume", "--task-id", "pending")
            self.assertEqual(completed["status"], "succeeded", completed)
            self.assertEqual(calls.count("/command/execute"), 2)
            self.assertEqual(invoke("resume", "--task-id", "pending", expect=4)["code"], "terminal_task")
            clarification = invoke("run", "--task-id", "clarify", "--query", "clarify release then verify",
                                   "--mode", "sequential", "--approve-tools")
            self.assertEqual(clarification["status"], "awaiting_input")
            answer = "--release A; 'quoted'\nsecond line"
            invoke("respond", "--task-id", "clarify", "--request-id", clarification["requests"][0]["id"], "--answer=" + answer)
            clarified = invoke("resume", "--task-id", "clarify")
            self.assertEqual(clarified["status"], "succeeded")
            self.assertTrue(any(answer in r["requirement"] for r in clarified["final"]["requirements"]))
            self.assertEqual(calls.count("/command/execute"), 3)
            denied = invoke("run", "--task-id", "denied", "--query", "Verify", "--mode", "sequential")
            invoke("respond", "--task-id", "denied", "--request-id", denied["requests"][0]["id"], "--decision", "deny")
            self.assertEqual(invoke("resume", "--task-id", "denied")["status"], "awaiting_input")
            self.assertEqual(calls.count("/command/execute"), 3)
            self.assertEqual(invoke("pause", "--task-id", "denied")["task_status"], "paused")
            self.assertEqual(invoke("stop", "--task-id", "denied")["task_status"], "stopped")
            self.assertEqual(invoke("stop", "--task-id", "denied")["status"], "applied")
