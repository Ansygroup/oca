#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Tests for verify_operator_openshell.py using synthetic stand-in binaries.

The stand-ins are tiny shell scripts that only answer ``--version``;
they are not OpenShell and prove nothing about a real OpenShell install.
Run: python3 -m unittest scripts/openshell/test_verify_operator_openshell.py
"""

from __future__ import annotations

import hashlib
import json
import os
import stat
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent
SCRIPT = HERE / "verify_operator_openshell.py"
GOOD_IMAGE = "ghcr.io/example-org/openshell-supervisor@sha256:" + "a" * 64


def make_stand_in(directory: Path, name: str, version_line: str) -> Path:
    path = directory / name
    path.write_text(f"#!/bin/sh\necho '{version_line}'\n", encoding="utf-8")
    path.chmod(path.stat().st_mode | stat.S_IXUSR)
    return path


class VerifyOperatorOpenShellTest(unittest.TestCase):
    def setUp(self) -> None:
        self.tmp = tempfile.TemporaryDirectory()
        self.dir = Path(self.tmp.name)
        self.cli = make_stand_in(self.dir, "openshell", "openshell 0.1.4")
        self.gateway = make_stand_in(self.dir, "openshell-gateway", "openshell-gateway v0.1.4")
        self.sandbox = make_stand_in(self.dir, "openshell-sandbox", "openshell-sandbox 0.1.4")

    def tearDown(self) -> None:
        self.tmp.cleanup()

    def run_verify(self, *extra: str, env_image: str | None = GOOD_IMAGE):
        env = {k: v for k, v in os.environ.items()
               if not k.startswith(("OCA_OPENSHELL", "NEMOCLAW_OPENSHELL"))}
        if env_image is not None:
            env["OCA_OPENSHELL_SUPERVISOR_IMAGE"] = env_image
        return subprocess.run(
            [sys.executable, str(SCRIPT),
             "--cli", str(self.cli), "--gateway", str(self.gateway),
             "--sandbox", str(self.sandbox), *extra],
            capture_output=True, text=True, env=env, check=False,
        )

    def test_pass_with_stand_ins_and_writes_outputs(self) -> None:
        env_file = self.dir / "openshell.env"
        manifest_file = self.dir / "manifest.json"
        proc = self.run_verify("--write-env", str(env_file),
                               "--write-manifest", str(manifest_file))
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertIn("PASS", proc.stdout)
        manifest = json.loads(manifest_file.read_text(encoding="utf-8"))
        self.assertEqual(manifest["openshell_version"], "v0.1.4")
        self.assertEqual(manifest["supervisor_image"], GOOD_IMAGE)
        for key, path in (("cli", self.cli), ("gateway", self.gateway),
                          ("sandbox", self.sandbox)):
            want = hashlib.sha256(path.read_bytes()).hexdigest()
            self.assertEqual(manifest["components"][key]["sha256"], want)
        env_text = env_file.read_text(encoding="utf-8")
        self.assertIn(f"export OCA_OPENSHELL_BIN={self.cli}", env_text)
        self.assertIn(f"export OCA_OPENSHELL_SUPERVISOR_IMAGE={GOOD_IMAGE}", env_text)

    def test_wrong_version_fails_closed(self) -> None:
        make_stand_in(self.dir, "openshell", "openshell 0.1.5")
        proc = self.run_verify()
        self.assertEqual(proc.returncode, 1)
        self.assertIn("want exactly v0.1.4", proc.stderr)

    def test_nvidia_image_refused(self) -> None:
        proc = self.run_verify(
            env_image="ghcr.io/nvidia/openshell/supervisor@sha256:" + "b" * 64)
        self.assertEqual(proc.returncode, 1)
        self.assertIn("NVIDIA's registry", proc.stderr)

    def test_unpinned_image_refused(self) -> None:
        proc = self.run_verify(
            env_image="ghcr.io/example-org/openshell-supervisor:v0.1.4")
        self.assertEqual(proc.returncode, 1)
        self.assertIn("digest-pinned", proc.stderr)

    def test_missing_image_fails(self) -> None:
        proc = self.run_verify(env_image=None)
        self.assertEqual(proc.returncode, 1)
        self.assertIn("OCA_OPENSHELL_SUPERVISOR_IMAGE is not set", proc.stderr)

    def test_relative_path_refused(self) -> None:
        env = {k: v for k, v in os.environ.items()
               if not k.startswith(("OCA_OPENSHELL", "NEMOCLAW_OPENSHELL"))}
        env["OCA_OPENSHELL_SUPERVISOR_IMAGE"] = GOOD_IMAGE
        proc = subprocess.run(
            [sys.executable, str(SCRIPT), "--cli", "relative/openshell",
             "--gateway", str(self.gateway), "--sandbox", str(self.sandbox)],
            capture_output=True, text=True, env=env, check=False)
        self.assertEqual(proc.returncode, 1)
        self.assertIn("must be an absolute path", proc.stderr)

    def test_checksums_mismatch_refused(self) -> None:
        sums = self.dir / "checksums.txt"
        sums.write_text("0" * 64 + "  openshell\n", encoding="utf-8")
        proc = self.run_verify("--checksums", str(sums))
        self.assertEqual(proc.returncode, 1)
        self.assertIn("does not match checksums", proc.stderr)

    def test_checksums_match_passes(self) -> None:
        sums = self.dir / "checksums.txt"
        lines = []
        for path in (self.cli, self.gateway, self.sandbox):
            lines.append(f"{hashlib.sha256(path.read_bytes()).hexdigest()}  {path.name}")
        sums.write_text("\n".join(lines) + "\n", encoding="utf-8")
        proc = self.run_verify("--checksums", str(sums))
        self.assertEqual(proc.returncode, 0, proc.stderr)


if __name__ == "__main__":
    unittest.main()
