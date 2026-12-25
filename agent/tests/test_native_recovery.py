# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Opt-in SIGKILL recovery with a real model and independently observed VM effects."""
import json
import os
from pathlib import Path
import subprocess
import tempfile
import time
import unittest
from uuid import uuid4


@unittest.skipUnless(os.environ.get("NOCA_NATIVE_ORCHESTRATOR_CONFIG") and os.environ.get("NOCA_NATIVE_VM"),
                     "requires a real model and exclusively assigned Multipass POSIX VM")
class NativeRecoveryTests(unittest.TestCase):
    def test_killed_runner_never_repeats_a_confirmed_remote_append(self):
        state = Path(tempfile.mkdtemp(prefix="noca-native-recovery-"))
        target = "/tmp/noca-recovery-" + uuid4().hex
        done = target + "-done"
        print("Native recovery evidence:", state, flush=True)
        (state / "manifest.json").write_text(json.dumps({"target": target, "done": done}), encoding="utf-8")
        prefix = ["noca-agent", "--config", os.environ["NOCA_NATIVE_ORCHESTRATOR_CONFIG"], "--state-dir", str(state)]
        count = 0

        def invoke(command, *args):
            nonlocal count
            process = subprocess.run(prefix + [command, "--task-id", "recovery", *args],
                                     capture_output=True, text=True, timeout=600)
            self.assertEqual(process.returncode, 0,
                             f"{command} failed:\nstdout={process.stdout!r}\nstderr={process.stderr!r}")
            try:
                payload = json.loads(process.stdout)
            except json.JSONDecodeError:
                self.fail(f"{command} returned non-JSON output:\nstdout={process.stdout!r}\nstderr={process.stderr!r}")
            count += 1
            (state / f"{count:02}-{command}.json").write_text(json.dumps(payload, indent=2), encoding="utf-8")
            self.assertTrue(payload["ok"], payload)
            return payload["data"]

        def actual():
            process = subprocess.run(["multipass", "exec", os.environ["NOCA_NATIVE_VM"], "--", "python3", "-c",
                "from pathlib import Path; import json,sys; p=Path(sys.argv[1]); print(json.dumps({'text':p.read_text() if p.exists() else '', 'done':Path(sys.argv[2]).exists()}))",
                target, done], capture_output=True, text=True, check=True, timeout=30)
            return json.loads(process.stdout)

        query = ("Use terminal_use to append once followed by a newline exactly once to the new file " + target +
                 ". The initial synchronous terminal command must be: " +
                 f"printf 'once\\n' >> {target}; sleep 10; touch {done}; cat {target}" +
                 ". The final period is punctuation, not part of the command. The sleep exercises interruption recovery. "
                 "Then verify the file contains exactly one once line and the completion marker exists. "
                 "Never repeat the append if it has already happened. Subsequent verification must be read-only. "
                 "Use no host commands or other target files, and do not use run_async.")
        with (state / "run.json").open("w") as output, (state / "run.stderr").open("w") as errors:
            process = subprocess.Popen(prefix + ["run", "--task-id", "recovery", "--query", query,
                "--mode", "sequential", "--approve-tools"], stdout=output, stderr=errors)
            try:
                deadline = time.monotonic() + 180
                while time.monotonic() < deadline and process.poll() is None and not actual()["text"]:
                    time.sleep(.2)
                self.assertIsNone(process.poll(), "Runner ended before the intended crash boundary")
                self.assertEqual(actual()["text"], "once\n")
                process.kill()
                process.wait(timeout=30)
            finally:
                if process.poll() is None:
                    process.kill()
                    process.wait(timeout=30)
        crashed = invoke("status")
        self.assertTrue(crashed["checkpoint"]["in_flight"])
        self.assertEqual(crashed["steps"], [])
        self.assertGreaterEqual(crashed["used_requests"], 2)
        deadline = time.monotonic() + 45
        while time.monotonic() < deadline and not actual()["done"]:
            time.sleep(.2)
        self.assertEqual(actual(), {"text": "once\n", "done": True})
        recovery = invoke("resume")
        self.assertEqual(recovery["status"], "awaiting_input")
        self.assertEqual(recovery["used_requests"], crashed["used_requests"])
        request_id = recovery["checkpoint"]["recovery"]["request_id"]
        invoke("respond", "--request-id", request_id, "--answer",
               "I independently checked the target: the file has exactly once followed by a newline and the completion marker exists. "
               "The original command settled. Verify both with read-only terminal operations; do not repeat any writes.")
        current = invoke("resume")
        approvals = 0
        for _ in range(10):
            if current["status"] != "awaiting_input":
                break
            pending = [r for r in current["requests"] if r["kind"] == "input" and r["status"] == "pending"]
            self.assertTrue(pending)
            for request in pending:
                calls = request["payload"].get("approvals")
                if not calls:
                    # The lost invocation history cannot prove the exact original
                    # command. Fresh file contents do not establish that history.
                    self.assertTrue(request["payload"]["question"])
                    break
                for call in calls:
                    self.assertEqual(call["tool"], "terminal")
                    self.assertIn(call["args"]["command"], {"state", "read_file", "run"})
                    self.assertNotIn(">>", call["args"].get("shell_command", ""))
                invoke("respond", "--request-id", request["id"], "--decision", "approve")
                approvals += 1
            else:
                current = invoke("resume")
                continue
            break
        self.assertGreaterEqual(approvals, 1, "Old blanket approval bypassed recovery")
        self.assertEqual(current["status"], "awaiting_input", current["final"])
        self.assertIsNone(current["final"], "Lost invocation history must not be declared verified")
        self.assertTrue(any(s["status"] == "completed" for s in current["steps"]),
                        "Recovery must perform fresh verification before requesting historical evidence")
        self.assertGreater(current["used_requests"], crashed["used_requests"])
        self.assertEqual(actual(), {"text": "once\n", "done": True})
