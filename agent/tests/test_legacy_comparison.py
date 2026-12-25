# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Optional behavior comparisons against actual legacy source, never its docs.

Set NOCA_LEGACY_ROOT explicitly. No production code imports the old repo.
Extract only its pure settings classes to avoid global config initialization.
"""

import ast
import json
import os
from pathlib import Path
import subprocess
import sys
import unittest

from pydantic import BaseModel, Field, SecretStr, ValidationError, model_validator

from noca_agent.cli import build_parser
from noca_agent.config import ModelSettings, ParserSettings, ServiceSettings


@unittest.skipUnless(os.environ.get("NOCA_LEGACY_ROOT"), "set NOCA_LEGACY_ROOT for source comparisons")
class LegacyComparisonTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.root = Path(os.environ["NOCA_LEGACY_ROOT"]).resolve()
        tree = ast.parse((cls.root / "app/config.py").read_text())
        classes = [node for node in tree.body if isinstance(node, ast.ClassDef) and node.name in {
            "LLMGatewaySettings", "ParserSettings", "ToolServersSettings"}]
        assert len(classes) == 3
        from typing import Literal, Optional
        namespace = dict(BaseModel=BaseModel, Field=Field, SecretStr=SecretStr,
                         model_validator=model_validator, Optional=Optional, Literal=Literal)
        exec(compile(ast.Module(body=classes, type_ignores=[]), "legacy_settings", "exec"), namespace)
        cls.old = namespace

    def test_explicit_legacy_model_settings_remain_supported(self):
        values = dict(model="m", base_url="https://example.com/v1", api_key="test-secret")
        old = self.old["LLMGatewaySettings"](**values)
        new = ModelSettings(**values, max_output_tokens=old.max_output_tokens,
                            context_window=old.context_window, temperature=old.temperature)
        for field in ("model", "base_url", "max_output_tokens", "context_window", "temperature", "reasoning_effort"):
            self.assertEqual(getattr(old, field), getattr(new, field))
        for settings in (self.old["LLMGatewaySettings"], ModelSettings):
            for bad in ({"max_output_tokens": 0}, {"context_window": 64000, "max_output_tokens": 64000}):
                with self.assertRaises(ValidationError):
                    settings(**(values | bad))

    def test_service_addresses_ca_and_auth_remain_expressible(self):
        old = self.old["ToolServersSettings"](base_host="target.example", auth_token="test-token")
        new = ServiceSettings(computer_use_url=old.computer_use_url,
                              browser_url=old.browser_use_url,
                              terminal_use_url=old.terminal_use_url,
                              auth_token="test-token", auth_header=old.auth_header)
        self.assertEqual(new.computer_use_url, "http://target.example:8000")
        self.assertEqual(new.browser_url, "https://target.example:8001")
        self.assertEqual(new.terminal_use_url, "https://target.example:8002")
        self.assertEqual(old.auth_headers, {new.auth_header: f"Bearer {new.auth_token.get_secret_value()}"})
        self.assertNotIn("test-token", new.model_dump_json())

    def test_parser_enablement_model_and_timeout_preserved(self):
        old, new = self.old["ParserSettings"](), ParserSettings()
        self.assertEqual(old.enabled, new.enabled)
        self.assertEqual(old.model, new.model)
        self.assertEqual(old.timeout, new.timeout_seconds)
        self.assertIsNone(new.base_url)  # Intentional: no hard-coded enterprise endpoint.

    def test_both_cli_modes_and_queries_preserved(self):
        for mode in ("sequential", "parallel"):
            old_code = """
import json,sys
sys.path.insert(0,sys.argv[1])
from app.cli import _build_run_parser
p=_build_run_parser().parse_args(['--mode',sys.argv[2],'--query','build and verify'])
print(json.dumps({'mode':p.mode,'query':p.query}))
"""
            result = subprocess.run([sys.executable, "-I", "-B", "-c", old_code, str(self.root), mode],
                                    capture_output=True, text=True, check=True)
            old = json.loads(result.stdout)
            new = build_parser().parse_args(["run", "--task-id", "t", "--query", old["query"], "--mode", mode])
            self.assertEqual((new.mode, new.query), (old["mode"], old["query"]))


if __name__ == "__main__":
    unittest.main()
