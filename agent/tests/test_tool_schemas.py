# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

import json
from copy import deepcopy
import unittest

from pydantic_ai import Tool
from pydantic import ValidationError
from pydantic_ai.profiles.openai import OpenAIJsonSchemaTransformer

from noca_agent.interaction import ComputerInteraction
from noca_agent.planner import Plan, Assessment
from noca_agent.tool_schemas import TaggedUnionJsonSchemaTransformer


class TaggedUnionSchemaTests(unittest.TestCase):
    @staticmethod
    def transform(schema):
        return TaggedUnionJsonSchemaTransformer(schema, strict=False).walk()

    def test_action_union_retains_bounds_references_and_local_validation(self):
        tool = Tool(ComputerInteraction(object()).computer_action)
        schema = deepcopy(tool.function_schema.json_schema)
        adapted = self.transform(schema)
        actions = adapted["properties"]["actions"]
        self.assertEqual((actions["minItems"], actions["maxItems"]), (1, 20))
        self.assertNotIn("oneOf", actions["items"])
        self.assertGreater(len(actions["items"]["anyOf"]), 1)
        self.assertTrue(all("$ref" in branch for branch in actions["items"]["anyOf"]))
        self.assertEqual(adapted["$defs"]["Click"]["properties"]["action"]["enum"], ["click"])
        self.assertEqual((adapted["$defs"]["Hotkey"]["properties"]["keys"]["minItems"],
                          adapted["$defs"]["Hotkey"]["properties"]["keys"]["maxItems"]), (1, 32))
        self.assertIn("from", adapted["$defs"]["Drag"]["properties"])
        self.assertEqual(tool.function_schema.json_schema, schema)
        action = {"action": "click", "target": {"point": {"space": "capture_px", "x": 1, "y": 2}}}
        for invalid in ([], [action] * 21, [json.dumps(action)],
                        [{"action": "click", "point": action["target"]["point"]}]):
            with self.subTest(actions=invalid), self.assertRaises(ValidationError):
                tool.function_schema.validator.validate_python({"state_id": "state-1", "actions": invalid})
        self.assertEqual(tool.function_schema.validator.validate_python(
            {"state_id": "state-1", "actions": [action]})["actions"][0].action, "click")

    def test_planner_and_assessment_schemas_keep_native_constraints(self):
        for model, field in ((Plan, "steps"), (Assessment, "requirements")):
            with self.subTest(model=model.__name__):
                schema = model.model_json_schema()
                expected = OpenAIJsonSchemaTransformer(schema, strict=False).walk()
                self.assertEqual(self.transform(schema), expected)
                self.assertEqual(expected["properties"][field]["minItems"], 1)

    def test_property_names_and_literal_values_are_not_rewritten(self):
        schema = {"type": "object", "required": ["const"], "dependentRequired": {
            "oneOf": ["const"], "maxItems": ["name"]}, "properties": {
            "const": {"const": "x"},
            "maxItems": {"type": "object", "default": {"oneOf": 1}, "enum": [{"const": 2}]}}}
        adapted = self.transform(schema)
        self.assertEqual(adapted["dependentRequired"], schema["dependentRequired"])
        self.assertEqual(set(adapted["properties"]), {"const", "maxItems"})
        self.assertEqual(adapted["properties"]["maxItems"]["default"], {"oneOf": 1})
        self.assertEqual(adapted["properties"]["maxItems"]["enum"], [{"const": 2}])
        self.assertEqual(adapted["properties"]["const"]["enum"], ["x"])

    def test_untagged_overlapping_unions_are_not_relaxed(self):
        schema = {"oneOf": [{"type": "integer"}, {"type": "number"}]}
        self.assertEqual(self.transform(schema), schema)

    def test_tagged_conversion_requires_distinct_required_values(self):
        def branch(values, required=True):
            return {"type": "object", "properties": {"kind": {"enum": values}},
                    "required": ["kind"] if required else []}
        for branches in ([branch(["a"]), branch(["a", "b"])],
                         [branch(["a"]), branch(["b"], required=False)]):
            with self.subTest(branches=branches):
                schema = {"discriminator": {"propertyName": "kind"}, "oneOf": branches}
                self.assertIn("oneOf", self.transform(schema))
        schema = {"discriminator": {"propertyName": "kind"},
                  "oneOf": [branch(["a"]), branch(["b", "c"])]}
        self.assertIn("anyOf", self.transform(schema))

    def test_coexisting_union_and_literal_constraints_are_preserved(self):
        schema = {"oneOf": [{"type": "string"}, {"type": "integer"}],
                  "anyOf": [{"type": "string", "minLength": 3}]}
        self.assertEqual(self.transform(schema), OpenAIJsonSchemaTransformer(schema, strict=False).walk())
        for enum in ([1], [2]):
            with self.subTest(enum=enum):
                schema = {"const": 1, "enum": enum}
                self.assertEqual(self.transform(schema), schema)

    def test_unresolved_and_cyclic_references_are_not_relaxed(self):
        for ref, defs in (("https://example.test/schema", {}),
                          ("#/$defs/missing", {}),
                          ("#/$defs/loop", {"loop": {"$ref": "#/$defs/loop"}})):
            with self.subTest(ref=ref):
                schema = {"discriminator": {"propertyName": "kind"},
                          "oneOf": [{"$ref": ref}, {"type": "object", "required": ["kind"],
                                    "properties": {"kind": {"enum": ["b"]}}}]}
                if defs:
                    schema["$defs"] = defs
                self.assertIn("oneOf", self.transform(schema))


if __name__ == "__main__":
    unittest.main()
