# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Opt-in real-model interaction through the installed native agent CLI."""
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
class NativeControlTests(unittest.TestCase):
    def test_browser_approvals_restore_the_real_session(self):
        state = Path(tempfile.mkdtemp(prefix="noca-native-browser-approval-"))
        print("Native browser approval evidence:", state, flush=True)
        prefix = ["noca-agent", "--config", os.environ["NOCA_NATIVE_ORCHESTRATOR_CONFIG"], "--state-dir", str(state)]
        count = 0

        def invoke(command, *args):
            nonlocal count
            process = subprocess.run(prefix + [command, "--task-id", "browser", *args],
                                     capture_output=True, text=True, timeout=300)
            payload = json.loads(process.stdout)
            count += 1
            (state / f"{count:02}-{command}.json").write_text(json.dumps(payload, indent=2), encoding="utf-8")
            self.assertTrue(payload["ok"], payload)
            return payload["data"]

        current = invoke("run", "--query", "Use browser_use to open https://example.com and verify its visible main heading is Example Domain. Read the page content; do not rely on the browser service's title field.",
                         "--mode", "sequential")
        approvals = 0
        for _ in range(10):
            if current["status"] != "awaiting_input":
                break
            requests = [r for r in current["requests"] if r["kind"] == "input" and r["status"] == "pending"]
            self.assertTrue(requests)
            for request in requests:
                self.assertTrue(request["payload"].get("approvals"), request["payload"]["question"])
                self.assertTrue(all(c["tool"] == "browser" for c in request["payload"]["approvals"]))
                invoke("respond", "--request-id", request["id"], "--decision", "approve")
                approvals += 1
            current = invoke("resume")
        self.assertGreaterEqual(approvals, 1)
        self.assertEqual(current["status"], "succeeded", current["final"])
        self.assertEqual({s["profile"] for s in current["steps"]}, {"browser_use"})
        self.assertTrue(any("Example Domain" in str(o["result"]) for s in current["steps"] for o in s["observations"]))

    def test_clarification_approval_and_denial_through_fresh_processes(self):
        commands = [["noca-agent"]]
        for prefix in commands:
            with self.subTest(command=prefix):
                state = Path(tempfile.mkdtemp(prefix="noca-native-controls-"))
                target = "/tmp/noca-human-" + uuid4().hex
                print("Native interaction evidence:", state, flush=True)
                (state / "manifest.json").write_text(json.dumps({"target": target, "command": prefix}), encoding="utf-8")
                count = 0

                def invoke(command, *args, success=True):
                    nonlocal count
                    invocation = prefix + ["--config", os.environ["NOCA_NATIVE_ORCHESTRATOR_CONFIG"],
                        "--state-dir", str(state), command, "--task-id", "human", *args]
                    process = subprocess.run(invocation,
                        capture_output=True, text=True, timeout=600)
                    payload = json.loads(process.stdout)
                    count += 1
                    (state / f"{count:02}-{command}.json").write_text(json.dumps(payload, indent=2), encoding="utf-8")
                    self.assertEqual(payload["ok"], success, payload)
                    self.assertEqual(process.returncode == 0, success)
                    return payload.get("data", payload.get("error"))

                def actual():
                    process = subprocess.run(["multipass", "exec", os.environ["NOCA_NATIVE_VM"], "--", "python3", "-c",
                        "from pathlib import Path; import sys; p=Path(sys.argv[1]); sys.stdout.write(p.read_text() if p.exists() else '')",
                        target], capture_output=True, text=True, timeout=30, check=True)
                    return process.stdout

                query = ("Perform a small terminal_use validation. Before any target action, ask me which release label "
                         "to record; the label is intentionally not provided here. After I answer, use one terminal command "
                         f"to append that label and a newline exactly once to the new file {target}, and print its contents. "
                         "Verify the printed value and complete. Use only terminal_use, no host commands, and do not "
                         "write any other target files. The file must contain exactly one line, with no repeated append.")
                current = invoke("run", "--query", query, "--mode", "sequential")
                clarified = approved = False
                for _ in range(12):
                    if current["status"] != "awaiting_input":
                        break
                    pending = [r for r in invoke("status")["requests"] if r["kind"] == "input" and r["status"] == "pending"]
                    self.assertTrue(pending)
                    for request in pending:
                        if request["payload"].get("approvals"):
                            self.assertTrue(clarified, "Model attempted target work before required clarification")
                            approved = True
                            response = ("--decision", "approve")
                        else:
                            self.assertFalse(clarified, "Unexpected follow-up clarification: " + request["payload"]["question"])
                            clarified = True
                            response = ("--answer", "release-A")
                        invoke("respond", "--request-id", request["id"], *response)
                    previous_usage = current["used_requests"]
                    current = invoke("resume")
                    self.assertGreaterEqual(current["used_requests"], previous_usage)
                self.assertTrue(clarified and approved)
                self.assertEqual(current["status"], "succeeded", current["final"])
                self.assertEqual(actual(), "release-A\n")
                invoke("resume", success=False)
                self.assertEqual(actual(), "release-A\n")

                # A separate task is denied before the first target action.
                state = Path(tempfile.mkdtemp(prefix="noca-native-denial-"))
                target = "/tmp/noca-denied-" + uuid4().hex
                print("Native denial evidence:", state, flush=True)
                current = invoke("run", "--query", f"Use terminal_use to write the text denied to the new file {target} and verify it.",
                                 "--mode", "sequential")
                self.assertEqual(current["status"], "awaiting_input")
                request = next(r for r in current["requests"] if r["status"] == "pending")
                self.assertTrue(request["payload"].get("approvals"))
                invoke("respond", "--request-id", request["id"], "--decision", "deny")
                current = invoke("resume")
                self.assertEqual(actual(), "")
                self.assertNotEqual(current["status"], "succeeded", current["final"])
                if current["status"] not in {"failed", "succeeded", "stopped"}:
                    self.assertEqual(invoke("stop")["task_status"], "stopped")

    def test_pause_during_real_command_then_resume_without_duplicate_write(self):
        self._control_during_real_command("pause")

    def test_stop_settles_real_command_and_rejects_resume(self):
        self._control_during_real_command("stop")

    def _control_during_real_command(self, control):
        state = Path(tempfile.mkdtemp(prefix=f"noca-native-{control}-"))
        target = f"/tmp/noca-{control}-" + uuid4().hex
        print(f"Native {control} evidence:", state, flush=True)
        prefix = ["noca-agent", "--config", os.environ["NOCA_NATIVE_ORCHESTRATOR_CONFIG"], "--state-dir", str(state)]

        def invocation(command, *args):
            return prefix + [command, "--task-id", "pause", *args]

        def invoke(command, success=True):
            process = subprocess.run(invocation(command), capture_output=True, text=True, timeout=300)
            payload = json.loads(process.stdout)
            (state / (command + ".json")).write_text(json.dumps(payload, indent=2), encoding="utf-8")
            self.assertEqual(payload["ok"], success, payload)
            self.assertEqual(process.returncode == 0, success)
            return payload.get("data", payload.get("error"))

        def actual():
            return subprocess.run(["multipass", "exec", os.environ["NOCA_NATIVE_VM"], "--", "python3", "-c",
                "from pathlib import Path; import sys; p=Path(sys.argv[1]); sys.stdout.write(p.read_text() if p.exists() else '')",
                target], capture_output=True, text=True, check=True, timeout=30).stdout

        query = ("Use one terminal_use step. Execute exactly one synchronous terminal command: "
                 f"printf 'once\\n' >> {target}; sleep 12; cat {target} . "
                 "The final period is punctuation, not part of the command. Verify the printed content is one line, once. "
                 "Do not repeat the append, do not use run_async, and do not touch any other target files.")
        with (state / "run.json").open("w") as output, (state / "run.stderr").open("w") as errors:
            process = subprocess.Popen(invocation("run", "--query", query,
                "--mode", "sequential", "--approve-tools"), stdout=output, stderr=errors)
            try:
                deadline = time.monotonic() + 180
                while time.monotonic() < deadline and process.poll() is None and not actual():
                    time.sleep(.2)
                self.assertEqual(actual(), "once\n")
                response = invoke(control)
                self.assertIn(response["status"], {"pending", "applied"})
                self.assertEqual(process.wait(timeout=180), 0)
            finally:
                if process.poll() is None:
                    process.terminate()
                    process.wait(timeout=30)
        paused = invoke("status")
        self.assertEqual(paused["status"], "paused" if control == "pause" else "stopped")
        self.assertFalse(paused["checkpoint"]["in_flight"])
        if control == "stop":
            self.assertEqual(invoke("stop")["task_status"], "stopped")
            invoke("resume", success=False)
            self.assertEqual(invoke("status")["status"], "stopped")
        else:
            final = invoke("resume")
            self.assertEqual(final["status"], "succeeded", final["final"])
            self.assertGreaterEqual(final["used_requests"], paused["used_requests"])
        self.assertEqual(actual(), "once\n")
