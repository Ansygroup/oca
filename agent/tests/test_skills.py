# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Skills: valid SKILL.md files, planner assignment, preloaded or on-demand loading, never evidence.

The agent ships no packaged skills on main, so these tests use the fixture skills in
tests/fixtures/skills as the default library."""
import os
import tempfile
import unittest
import unittest.mock
from pathlib import Path

import httpx2
from pydantic_ai.messages import ModelResponse, ToolCallPart, ToolReturnPart
from pydantic_ai.models.function import FunctionModel

from noca_agent.clients import ServiceClients
from noca_agent.config import load_settings
from noca_agent.executor import Observation, execute_step, needs_approval
from noca_agent.orchestrator import eligible_evidence
from noca_agent.planner import PlanStep
from noca_agent.skill_library import (KINDS, MAX_ASSIGNED, PROFILES, SkillError, assigned_instructions,
                                          catalog, load_library, parse_skill, skills_for)
from test_config import VALID
from interaction_fixtures import action_result, screenshot
import noca_agent.skill_library as skill_library

FIXTURE_SKILLS = Path(__file__).parent / "fixtures" / "skills"
PACKAGED_SKILLS = skill_library.SKILLS_DIR
_fixture_library = unittest.mock.patch.object(skill_library, "SKILLS_DIR", FIXTURE_SKILLS)


def setUpModule():
    _fixture_library.start()


def tearDownModule():
    _fixture_library.stop()


def write_skill(root: Path, name: str, frontmatter: str, body: str = "Do the thing.") -> Path:
    path = root / name / "SKILL.md"
    path.parent.mkdir(parents=True)
    path.write_text(f"---\n{frontmatter}\n---\n{body}\n")
    return path


class SkillLibraryTests(unittest.TestCase):
    def test_configured_directory_replaces_the_packaged_default(self):
        with tempfile.TemporaryDirectory() as uploads:
            skill = Path(uploads) / "upload-check"
            skill.mkdir()
            (skill / "SKILL.md").write_text("---\nname: upload-check\ndescription: Verify uploaded skills load.\n"
                                            "profiles: [terminal_use]\n---\nCheck uploads.\n")
            with unittest.mock.patch.dict(os.environ, {skill_library.SKILLS_DIR_ENV: uploads}):
                self.assertEqual(skill_library.skills_directory(), Path(uploads))
                self.assertEqual([s.name for s in skill_library.skills_for("terminal_use")], ["upload-check"])
        with unittest.mock.patch.dict(os.environ, {}, clear=False):
            os.environ.pop(skill_library.SKILLS_DIR_ENV, None)
            self.assertEqual(skill_library.skills_directory(), skill_library.SKILLS_DIR)

    def test_packaged_skills_load(self):
        # Packaged skills are optional; whatever ships must parse.
        self.assertIsInstance(load_library(PACKAGED_SKILLS), dict)

    def test_fixture_skills_are_valid_and_verifiable(self):
        library = load_library()
        self.assertGreaterEqual(len(library), 4)
        for skill in library.values():
            with self.subTest(skill=skill.name):
                self.assertIn(skill.kind, KINDS)
                self.assertTrue(set(skill.profiles) <= set(PROFILES))
                self.assertLessEqual(len(skill.description), 1024)
                self.assertTrue(skill.verification, "every skill says how to check its result")
                self.assertTrue(skill.instructions.startswith(f"# Skill: {skill.name}\n"))

    def test_catalog_is_scoped_by_profile(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            write_skill(root, "cli-only", "description: Terminal recipe.\nprofiles: [terminal_use]")
            write_skill(root, "everywhere", "description: General know-how.")
            self.assertEqual([s.name for s in skills_for("terminal_use", root)], ["cli-only", "everywhere"])
            self.assertEqual([s.name for s in skills_for("browser_use", root)], ["everywhere"])

    def test_verification_section_stops_at_next_heading(self):
        with tempfile.TemporaryDirectory() as temp:
            path = write_skill(Path(temp), "checked", "description: Something.",
                               "Steps.\n\n## Verification\n- It exists.\n\n## Notes\nOther.")
            self.assertEqual(parse_skill(path).verification, "- It exists.")

    def test_invalid_skills_fail_loudly(self):
        cases = {
            "wrong-name": "name: other\ndescription: x",
            "no-description": "kind: execution",
            "bad-kind": "description: x\nkind: magic",
            "bad-profile": "description: x\nprofiles: [planner]",
            "long-description": "description: " + "x" * 1025,
        }
        for name, frontmatter in cases.items():
            with self.subTest(case=name), tempfile.TemporaryDirectory() as temp:
                with self.assertRaises(SkillError):
                    parse_skill(write_skill(Path(temp), name, frontmatter))
        with tempfile.TemporaryDirectory() as temp:
            path = Path(temp) / "plain" / "SKILL.md"
            path.parent.mkdir()
            path.write_text("No frontmatter here.")
            with self.assertRaises(SkillError):
                parse_skill(path)

    def test_planner_catalog_has_descriptions_and_planning_notes_only(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            write_skill(root, "splitting", "description: How to split work.\nkind: planning",
                        "## Planning\n- Plan it in two parts.\n\n## Steps\nSecret detail.")
            write_skill(root, "howto", "description: How to do it.", "## Planning\nIgnored.\n\n## Steps\nDetail.")
            entries = {e["name"]: e for e in catalog(root)}
        self.assertEqual(entries["splitting"]["planning_notes"], "- Plan it in two parts.")
        self.assertNotIn("planning_notes", entries["howto"])  # Execution skills: catalog entry only.
        self.assertNotIn("Secret detail", str(entries))
        self.assertEqual(entries["howto"]["profiles"], list(PROFILES))

    def test_plan_steps_accept_only_catalog_skills_for_their_profile(self):
        step = {"id": "s", "description": "Edit the sheet", "profile": "computer_use"}
        self.assertEqual(PlanStep.model_validate({**step, "skills": ["doc-editing"]}).skills, ["doc-editing"])
        self.assertEqual(PlanStep.model_validate(step).skills, [])
        for skills, message in ((["no-such-skill"], "Unknown skill"), (["web-browsing", "web-browsing"], "unique"),
                                (sorted(load_library())[:MAX_ASSIGNED + 1], "at most")):
            with self.subTest(skills=skills), self.assertRaisesRegex(ValueError, message):
                PlanStep.model_validate({**step, "skills": skills})
        with self.assertRaisesRegex(ValueError, "not available to terminal_use"):
            PlanStep.model_validate({**step, "profile": "terminal_use", "skills": ["web-browsing"]})

    def test_reused_steps_may_omit_their_definition_and_skills(self):
        # Reuse is by reference: no profile to check skills against until the record is restored.
        self.assertEqual(PlanStep.model_validate({"id": "a", "reuse": True}).skills, [])
        PlanStep.model_validate({"id": "a", "reuse": True, "skills": ["web-browsing"]})

    def test_assigned_instructions_hold_full_skill_text(self):
        text = assigned_instructions(["doc-editing", "missing"])
        self.assertIn(load_library()["doc-editing"].instructions, text)
        self.assertIn("not evidence", text)
        self.assertEqual(assigned_instructions([]), "")

    def test_loading_a_skill_never_needs_approval(self):
        self.assertFalse(needs_approval("load_capability", {"id": "media-recipe"}))

    def test_ledger_records_assigned_and_loaded_skills_without_their_text(self):
        from types import SimpleNamespace
        from noca_agent.ledger import record
        result = SimpleNamespace(step_id="a", profile="terminal_use", status="completed", error=None, output=None,
                                 uncertain_call_id=None,
                                 observations=[Observation("obs-skill", "load_capability", "c1", {"instructions": "x"},
                                                           arguments={"id": "desktop-basics"})])
        entry = record(result, {"description": "Convert", "skills": ["media-recipe"]}, "summary")
        self.assertEqual((entry["skills_assigned"], entry["skills_loaded"]), (["media-recipe"], ["desktop-basics"]))
        self.assertNotIn("instructions", str(entry))

    def test_loaded_skills_are_not_eligible_evidence(self):
        from types import SimpleNamespace
        result = SimpleNamespace(
            status="completed", uncertain_call_id=None, error=None, operation_ids=[], human_request=None,
            output=SimpleNamespace(status="completed"),
            observations=[Observation("obs-skill", "load_capability", "c1", {"instructions": "x"}),
                          Observation("obs-run", "terminal", "c2", {"output": "ok"})])
        self.assertEqual(eligible_evidence({"a": result}), {"a": ["obs-run"]})


class ExecutorSkillTests(unittest.IsolatedAsyncioTestCase):
    async def asyncSetUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        (self.root / "config.toml").write_text(VALID)

        def service(request):
            if "/screenshot/" in request.url.path:
                return httpx2.Response(200, json=screenshot())
            if request.url.path == "/actions":
                return httpx2.Response(200, json=action_result())
            return httpx2.Response(200, json={"success": True, "return_code": 0, "output": "verified"})
        self.transport = httpx2.MockTransport(service)

    async def run_step(self, model, environ=None, profile="terminal_use", skills=()):
        settings = load_settings(self.root / "config.toml", environ=environ or {})
        async with ServiceClients(settings, transport=self.transport) as clients:
            return await execute_step(step_id="s1", instructions="Convert the video", profile=profile,
                                      settings=settings, clients=clients, workspace=self.root,
                                      approval_required=needs_approval, model=FunctionModel(model),
                                      request_budget=5, skills=skills)

    async def test_assigned_skills_are_preloaded_and_the_rest_stay_loadable(self):
        seen = {}

        def model(messages, info):
            seen["instructions"] = info.instructions
            return ModelResponse(parts=[ToolCallPart(
                "terminate", {"status": "failed", "conclusion": "nothing to do", "evidence": []})])

        await self.run_step(model, skills=["media-recipe"])
        library = load_library()
        self.assertIn(library["media-recipe"].instructions, seen["instructions"])
        # Preloaded skills leave the deferred catalog; other skills remain listed there.
        self.assertNotIn(library["media-recipe"].description, seen["instructions"])
        self.assertIn(library["desktop-basics"].description, seen["instructions"])
        self.assertNotIn(library["desktop-basics"].instructions, seen["instructions"])

        await self.run_step(model, skills=["media-recipe"], environ={"NOCA_AGENT_SKILLS__ENABLED": "false"})
        self.assertNotIn("# Skill: media-recipe", seen["instructions"])

    async def test_executor_sees_catalog_and_loads_a_skill_without_approval(self):
        seen, feedback = {}, []

        def model(messages, info):
            returns = [p for m in messages for p in m.parts if isinstance(p, ToolReturnPart)]
            feedback.extend(str(p.content) for m in messages for p in m.parts if type(p).__name__ == "RetryPromptPart")
            if not returns:
                seen["tools"] = {t.name for t in info.function_tools}
                seen["instructions"] = info.instructions
                return ModelResponse(parts=[ToolCallPart("load_capability", {"id": "media-recipe"}, "load")])
            seen["loaded"] = str(returns[0].content)
            if not feedback:  # Try citing the loaded skill as evidence.
                return ModelResponse(parts=[ToolCallPart(
                    "terminate", {"status": "completed", "conclusion": "done", "evidence": [seen["obs"]]})])
            return ModelResponse(parts=[ToolCallPart(
                "terminate", {"status": "failed", "conclusion": "needs a fresh check", "evidence": []})])

        from unittest.mock import patch
        import noca_agent.executor as executor_module
        original = executor_module.uuid4
        def record(*args):  # Capture the observation ID the executor assigns to the load.
            value = original()
            seen.setdefault("obs", "obs-" + value.hex)
            return value
        with patch.object(executor_module, "uuid4", record):
            result = await self.run_step(model)
        self.assertIn("load_capability", seen["tools"])
        for skill in skills_for("terminal_use"):
            self.assertIn(skill.name, seen["instructions"])
        self.assertIn("# Skill: media-recipe", seen["loaded"])
        self.assertIsNone(result.human_request)  # Read-only: no approval was requested.
        self.assertEqual([o.tool for o in result.observations], ["load_capability"])
        self.assertIn("# Skill: media-recipe", str(result.observations[0].result))
        self.assertTrue(any("not this step's evidence" in f for f in feedback))
        self.assertEqual(result.status, "failed")

    async def test_skills_can_be_disabled(self):
        seen = {}

        def model(messages, info):
            seen["tools"] = {t.name for t in info.function_tools}
            seen["instructions"] = info.instructions
            return ModelResponse(parts=[ToolCallPart(
                "terminate", {"status": "failed", "conclusion": "nothing to do", "evidence": []})])

        await self.run_step(model, environ={"NOCA_AGENT_SKILLS__ENABLED": "false"})
        self.assertNotIn("load_capability", seen["tools"])
        self.assertNotIn("media-recipe", seen["instructions"])

    async def test_profiles_without_skills_get_no_catalog(self):
        seen = {}

        def model(messages, info):
            seen["tools"] = {t.name for t in info.function_tools}
            return ModelResponse(parts=[ToolCallPart(
                "terminate", {"status": "failed", "conclusion": "nothing to do", "evidence": []})])

        from unittest.mock import patch
        import noca_agent.executor as executor_module
        with patch.object(executor_module, "skills_for", lambda profile: []):
            await self.run_step(model, profile="browser_use")
        self.assertNotIn("load_capability", seen["tools"])


class OrchestratorSkillTests(unittest.IsolatedAsyncioTestCase):
    """The planner sees the catalog and assigns skills; the step's executor gets them preloaded."""
    async def asyncSetUp(self):
        import test_controls
        self.controls = test_controls
        await test_controls.ControlTests.asyncSetUp(self)
        self.plans = [{"steps": [{"id": "a", "description": "Convert and verify", "profile": "terminal_use",
                                  "dependencies": [], "skills": ["media-recipe"]}]}]
        self.planner_contexts, self.executor_instructions, self.assessor_contexts = [], [], []

    async def planning(self, messages, info):
        if any(t.name == "propose_plan" for t in info.output_tools):
            self.planner_contexts.append(self.controls.prompt_payload(messages)["context"])
        if any(t.name == "assess" for t in info.output_tools):
            self.assessor_contexts.append(self.controls.prompt_payload(messages)["context"])
        return await self.controls.ControlTests.planning(self, messages, info)

    async def executing(self, messages, info):
        self.executor_instructions.append(info.instructions)
        return await self.controls.ControlTests.executing(self, messages, info)

    service = __import__("test_controls").ControlTests.service

    async def invoke(self, environ=None):
        from noca_agent.orchestrator import Orchestrator
        from noca_agent.store import Store
        if environ:
            self.settings = load_settings(self.root / "agent.toml", state_dir=self.root / "state", environ=environ)
        self.store = Store(self.settings.state_dir)
        async with ServiceClients(self.settings, transport=httpx2.MockTransport(self.service)) as clients:
            runner = Orchestrator(self.settings, self.store, clients, approve_tools=True,
                                  approval_required=lambda tool, args: False,
                                  planner_model=FunctionModel(self.planning), executor_model=FunctionModel(self.executing))
            return await runner.run("t", "Convert the video", "sequential")

    async def test_planner_assigns_and_executor_receives_skills(self):
        state = await self.invoke()
        self.assertEqual(state["status"], "succeeded", state["final"])
        catalog_names = {e["name"] for e in self.planner_contexts[0]["skills"]}
        self.assertEqual(catalog_names, set(load_library()))
        self.assertNotIn("## Recipes", str(self.planner_contexts[0]["skills"]))
        self.assertIn(load_library()["media-recipe"].instructions, self.executor_instructions[0])
        self.assertEqual(state["checkpoint"]["step_definitions"]["a"]["skills"], ["media-recipe"])

    async def test_assessor_gets_assigned_skills_verification_only(self):
        self.plans[0]["steps"].append({"id": "b", "description": "Check the result", "profile": "terminal_use",
                                       "dependencies": ["a"]})
        state = await self.invoke()
        self.assertEqual(state["status"], "succeeded", state["final"])
        checks = self.assessor_contexts[0]["skill_checks"]
        self.assertEqual(checks, {"a": {"media-recipe": load_library()["media-recipe"].verification}})
        self.assertNotIn("## Recipes", str(checks))
        self.assertNotIn("skill_checks", self.planner_contexts[0])

    async def test_reused_step_restores_recorded_skills(self):
        from noca_agent.orchestrator import Orchestrator
        from noca_agent.planner import Plan
        async with ServiceClients(self.settings, transport=httpx2.MockTransport(self.service)) as clients:
            runner = Orchestrator(self.settings, self.store, clients, approve_tools=True,
                                  approval_required=lambda tool, args: False)
            runner.plan = Plan.model_validate(self.plans[0])
            runner.step_definitions = {"old": {"id": "old", "description": "Earlier", "profile": "terminal_use",
                                               "dependencies": []}}  # Saved before skills existed.
            replacement = Plan.model_validate({"steps": [{"id": "a", "reuse": True, "skills": ["web-browsing"]},
                                                         {"id": "old", "reuse": True}]})
            runner._resolve_reuse(replacement)
        restored = {s.id: (s.description, s.profile, s.skills) for s in replacement.steps}
        self.assertEqual(restored["a"], ("Convert and verify", "terminal_use", ["media-recipe"]))
        self.assertEqual(restored["old"], ("Earlier", "terminal_use", []))

    async def test_disabled_skills_hide_the_catalog_from_the_planner(self):
        self.plans[0]["steps"][0]["skills"] = []
        state = await self.invoke(environ={"NOCA_AGENT_SKILLS__ENABLED": "false"})
        self.assertEqual(state["status"], "succeeded", state["final"])
        self.assertNotIn("skills", self.planner_contexts[0])
        self.assertNotIn("# Skill:", self.executor_instructions[0])
        self.assertNotIn("skill_checks", self.assessor_contexts[0])


if __name__ == "__main__":
    unittest.main()
