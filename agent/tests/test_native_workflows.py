# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Opt-in full workflows through the installed CLI and an assigned POSIX VM.

These fixtures invoke noca-agent directly. The supported outer-CLI/OpenShell
workflow is exercised by live_tests/providers/run.py.
"""
import datetime
import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest
from uuid import uuid4


@unittest.skipUnless(os.environ.get("NOCA_NATIVE_ORCHESTRATOR_CONFIG") and os.environ.get("NOCA_NATIVE_VM"),
                     "requires a model and an exclusively assigned POSIX VM")
class NativeWorkflowTests(unittest.TestCase):
    def vm(self, script, *args):
        return subprocess.run(["multipass", "exec", os.environ["NOCA_NATIVE_VM"], "--",
                               "python3", "-c", script, *args], capture_output=True, text=True,
                              timeout=60, check=True).stdout

    def invoke(self, evidence, task, operation, *args):
        config = os.environ["NOCA_NATIVE_ORCHESTRATOR_CONFIG"]
        command = ["noca-agent", "--config", config, "--state-dir", str(evidence / "state"), operation]
        result = subprocess.run([*command, "--task-id", task, *args], capture_output=True,
                                text=True, timeout=900)
        self.assertTrue(result.stdout, "No JSON response; inspect runtime availability")
        payload = json.loads(result.stdout)
        (evidence / f"{operation}.json").write_text(json.dumps(payload, indent=2), encoding="utf-8")
        self.assertEqual(result.returncode, 0, payload)
        self.assertTrue(payload["ok"], payload)
        return payload["data"]

    def exercise_collection(self, mode):
        evidence = Path(tempfile.mkdtemp(prefix="noca-full-collection-"))
        task = "collection-" + uuid4().hex[:12]
        target = "/tmp/" + task
        print("Full collection evidence:", evidence, flush=True)
        expected = json.loads(self.vm(
            "import json,pathlib,socket,sys; p=pathlib.Path(sys.argv[1]); p.mkdir(); "
            "[(p/name).write_text(name) for name in ('alpha.txt','beta.txt','gamma.txt')]; "
            "print(json.dumps({'hostname':socket.gethostname(),'file_count':len(list(p.iterdir()))}))", target))
        start = datetime.datetime.now(datetime.timezone.utc)
        query = (
            "Complete the system-information collection workflow. Plan three separate independent "
            "terminal_use collection steps: current UTC date/time (ISO 8601), system hostname, and count "
            f"of regular files directly inside {target}. Then a dependent terminal_use summary step must "
            "consume all three results, without recollecting them, and write a JSON object with keys "
            f"datetime, hostname, file_count to {target}-summary.json. Read back and verify that object. "
            "Do not change the collection directory. Only write the summary file. Report the observations "
            "and final file. Shared terminal access may serialize even in parallel mode."
        )
        result = self.invoke(evidence, task, "run", "--query", query, "--mode", mode, "--approve-tools")
        self.assertEqual(result["status"], "succeeded", result.get("final"))
        persisted = self.invoke(evidence, task, "result")
        self.assertEqual(persisted["final"], result["final"])
        self.assertFalse(persisted["missing_artifacts"])
        actual = json.loads(self.vm("import pathlib,sys; print(pathlib.Path(sys.argv[1]).read_text())", target + "-summary.json"))
        self.assertEqual(actual["hostname"], expected["hostname"])
        self.assertEqual(actual["file_count"], expected["file_count"])
        observed_time = datetime.datetime.fromisoformat(actual["datetime"].replace("Z", "+00:00"))
        self.assertIsNotNone(observed_time.tzinfo)
        self.assertLessEqual(start - datetime.timedelta(seconds=5), observed_time)
        self.assertLessEqual(observed_time, datetime.datetime.now(datetime.timezone.utc) + datetime.timedelta(seconds=5))
        self.assertGreaterEqual(len(persisted["steps"]), 4)
        roots = {s["id"] for s in persisted["plan"]["steps"] if not s["dependencies"]}
        self.assertEqual(len(roots), 3)
        self.assertTrue(any(roots.issubset(set(s["dependencies"])) for s in persisted["plan"]["steps"]))
        events = self.invoke(evidence, task, "events", "--limit", "1000")["events"]
        self.assertTrue(events)
        (evidence / "independent-check.json").write_text(json.dumps({"expected": expected, "actual": actual, "mode": mode}), encoding="utf-8")

    def test_collection_sequential(self):
        self.exercise_collection("sequential")

    def test_collection_parallel(self):
        self.exercise_collection("parallel")

    def test_browser_desktop_terminal_report_with_revised_requirements(self):
        """New workflow: join distinct sources, then revise a verified report."""
        evidence = Path(tempfile.mkdtemp(prefix="noca-full-report-"))
        task = "report-" + uuid4().hex[:12]
        target = "/tmp/" + task
        print("Full report evidence:", evidence, flush=True)
        # The target setup is independent of the agent: each source contains
        # different information, and the desktop threshold is absent from its query.
        setup = self.vm('''import json,os,pathlib,subprocess,sys
p=pathlib.Path(sys.argv[1]); p.mkdir()
(p/'index.html').write_text('<h1>Warehouse stock</h1><table><tr><th>SKU</th><th>Units</th></tr><tr><td>Alpha</td><td>2</td></tr><tr><td>Bravo</td><td>9</td></tr><tr><td>Charlie</td><td>4</td></tr></table>')
(p/'adjustments.csv').write_text('sku,delta\\nAlpha,1\\nBravo,0\\nCharlie,-2\\n')
server_code="from http.server import ThreadingHTTPServer,SimpleHTTPRequestHandler; from functools import partial; import sys; server=ThreadingHTTPServer(('127.0.0.1',0),partial(SimpleHTTPRequestHandler,directory=sys.argv[1])); print(server.server_address[1],flush=True); server.serve_forever()"
server=subprocess.Popen([sys.executable,'-u','-c',server_code,str(p)],stdout=subprocess.PIPE,stderr=subprocess.DEVNULL,start_new_session=True)
port=int(server.stdout.readline()); server.stdout.close()
env=dict(os.environ,DISPLAY=':1',XAUTHORITY='/home/ubuntu/.Xauthority')
desktop=subprocess.Popen(['xmessage','-title','Warehouse review policy','-geometry','650x240+60+60','-fn','fixed','Minimum stock: 5 units. Reorder enough to reach this minimum.'],env=env,stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL,start_new_session=True)
print(json.dumps({'server':server.pid,'desktop':desktop.pid,'port':port}))
''', target)
        processes = json.loads(setup)
        try:
            query = (
                "Produce a warehouse replenishment report from three independent sources on the target. "
                f"Use browser_use to read the stock table at http://127.0.0.1:{processes['port']}/; use computer_use to "
                "read the minimum-stock rule from the visible Warehouse review policy desktop window "
                "and retain a screenshot; use terminal_use to read " + target + "/adjustments.csv. "
                "Apply the signed adjustments to each SKU, then calculate nonnegative units to reorder "
                "to reach the policy minimum. Use a dependent terminal_use step to write and read back "
                + target + "/report.json as an object mapping each SKU to adjusted_stock and reorder_units. "
                "Preserve all three source files/windows; write only the report. Then ask me whether "
                "to add a reserve to the report before finalizing; do not mark the task successful before "
                "my answer. Explain sources and calculation evidence. Use only target tools, no host commands."
            )
            current = self.invoke(evidence, task, "run", "--query", query, "--mode", "parallel", "--approve-tools")
            self.assertEqual(current["status"], "awaiting_input", current.get("final"))
            pending = [r for r in current["requests"] if r["status"] == "pending" and r["kind"] == "input"]
            self.assertEqual(len(pending), 1)
            self.assertFalse(any(s["status"] in {"failed", "interrupted"} for s in current["steps"]),
                             {"requests": pending, "steps": [(s["step_id"], s["status"], s.get("error")) for s in current["steps"]]})
            initial = json.loads(self.vm("import pathlib,sys;print(pathlib.Path(sys.argv[1]).read_text())", target + "/report.json"))
            self.assertEqual(initial, {"Alpha": {"adjusted_stock": 3, "reorder_units": 2}, "Bravo": {"adjusted_stock": 9, "reorder_units": 0}, "Charlie": {"adjusted_stock": 2, "reorder_units": 3}})
            self.invoke(evidence, task, "respond", "--request-id", pending[0]["id"], "--answer", "Add one reserve unit to the minimum-stock threshold for every SKU; update and verify the same report, then finish.")
            # Explicit new context replans the native task before resuming it.
            operation = "replan"
            self.invoke(evidence, task, operation, "--message", "Revised requirement: add one reserve unit to the observed minimum-stock threshold for every SKU. Reuse verified collected source data, update and verify the same report, then finish.")
            current = self.invoke(evidence, task, "resume")
            self.assertEqual(current["status"], "succeeded", current.get("final"))
            result = self.invoke(evidence, task, "result")
            self.assertFalse(result["missing_artifacts"])
            self.assertEqual({s["profile"] for s in result["steps"]}, {"browser_use", "computer_use", "terminal_use"})
            final = json.loads(self.vm("import pathlib,sys;print(pathlib.Path(sys.argv[1]).read_text())", target + "/report.json"))
            self.assertEqual(final, {"Alpha": {"adjusted_stock": 3, "reorder_units": 3}, "Bravo": {"adjusted_stock": 9, "reorder_units": 0}, "Charlie": {"adjusted_stock": 2, "reorder_units": 4}})
            (evidence / "independent-report-check.json").write_text(json.dumps({"initial": initial, "revised": final}), encoding="utf-8")
        finally:
            self.vm("import os,signal,sys;\nfor pid in sys.argv[1:]:\n try: os.kill(int(pid),signal.SIGTERM)\n except ProcessLookupError: pass", str(processes["server"]), str(processes["desktop"]))
