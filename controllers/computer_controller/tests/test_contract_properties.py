"""Property and explicit boundary coverage for the Phase 1 contracts."""

from __future__ import annotations

import json
import importlib
import inspect
import pkgutil
import unittest

from hypothesis import HealthCheck, given, settings, strategies as st
from jsonschema import Draft202012Validator
from pydantic import Field, TypeAdapter, ValidationError

import computer_controller.contracts as contract_package
from computer_controller.contracts.actions import (
    ActionTransactionRequest,
    HoldKeyAction,
    HotkeyAction,
    SetValueAction,
    TypeTextAction,
)
from computer_controller.contracts.base import UNSET, Omittable, StrictModel
from computer_controller.contracts.scalars import (
    MAX_JSON_SAFE_BYTES,
    MAX_JSON_SAFE_DEPTH,
    MAX_JSON_SAFE_ITEMS,
    MAX_JSON_SAFE_STRING,
    MAX_SAFE_JSON_INTEGER,
    JsonSafeObject,
    JsonSafeScalar,
    JsonSafeValue,
)
from computer_controller.contracts.serialization import (
    canonical_request_bytes,
    canonical_request_hash,
)
from computer_controller.contracts.targets import (
    FocusedTarget,
    SemanticRefTarget,
)
from computer_controller.contracts.verification import (
    TextMatch,
    TextVerificationCondition,
    ValueVerificationCondition,
)


class JsonFixture(StrictModel):
    value: JsonSafeValue


class JsonObjectFixture(StrictModel):
    value: JsonSafeObject


class JsonScalarFixture(StrictModel):
    value: JsonSafeScalar


class OmissionPropertyFixture(StrictModel):
    required_null: str | None
    omitted: Omittable[str] = Field(default_factory=lambda: UNSET)


json_scalar = st.one_of(
    st.none(),
    st.booleans(),
    st.integers(min_value=-(2**53) + 1, max_value=2**53 - 1),
    st.floats(allow_nan=False, allow_infinity=False),
    st.text(max_size=64),
)
json_value = st.recursive(
    json_scalar,
    lambda children: st.one_of(
        st.lists(children, max_size=8),
        st.dictionaries(
            st.text(min_size=1, max_size=16),
            children,
            max_size=8,
        ),
    ),
    max_leaves=20,
)


# The corrected and externally visible constraints retain explicit edge cases;
# randomized tests below supplement these named boundaries.
BOUNDARY_TABLE = (
    ("transaction.deadline_ms", 100, 120_000, 99, 120_001),
    ("transaction.actions", 1, 20, 0, 21),
    ("action.confidence", 0.0, 1.0, -0.000001, 1.000001),
    ("type_text.text", 0, 65_536, None, 65_537),
    ("hold_key.duration_ms", 1, 120_000, 0, 120_001),
    ("hotkey.keys", 1, 32, 0, 33),
    ("verification.regex", 1, 1_024, None, 1_025),
)


class ContractPropertyTests(unittest.TestCase):
    def test_safe_json_schema_publishes_recursive_standard_bounds(self):
        schema = JsonFixture.model_json_schema()
        value_schema = schema["$defs"]["JsonSafeValue"]
        scalar_schema = schema["$defs"]["JsonSafeScalar"]

        self.assertEqual(value_schema["x-max-depth"], MAX_JSON_SAFE_DEPTH)
        self.assertEqual(
            value_schema["x-max-encoded-bytes"],
            MAX_JSON_SAFE_BYTES,
        )
        self.assertIn(
            {
                "items": {"$ref": "#/$defs/JsonSafeValue"},
                "maxItems": MAX_JSON_SAFE_ITEMS,
                "type": "array",
            },
            value_schema["anyOf"],
        )
        object_schema = next(
            branch
            for branch in value_schema["anyOf"]
            if branch.get("type") == "object"
        )
        self.assertEqual(object_schema["maxProperties"], MAX_JSON_SAFE_ITEMS)
        self.assertEqual(
            object_schema["propertyNames"],
            {"minLength": 1, "maxLength": 128},
        )
        string_schema = next(
            branch
            for branch in scalar_schema["anyOf"]
            if branch.get("type") == "string"
        )
        self.assertEqual(string_schema["maxLength"], MAX_JSON_SAFE_STRING)
        self.assertEqual(
            scalar_schema["x-integer-minimum"],
            -MAX_SAFE_JSON_INTEGER,
        )
        self.assertEqual(
            scalar_schema["x-integer-maximum"],
            MAX_SAFE_JSON_INTEGER,
        )

    def test_safe_json_schema_rejects_the_runtime_structural_boundaries(self):
        fixtures = (
            (JsonFixture, "x" * (MAX_JSON_SAFE_STRING + 1)),
            (JsonFixture, [None] * (MAX_JSON_SAFE_ITEMS + 1)),
            (JsonFixture, {"": None}),
            (JsonFixture, {"x" * 129: None}),
            (JsonFixture, set()),
            (JsonObjectFixture, []),
            (JsonScalarFixture, []),
        )
        for model_type, value in fixtures:
            with self.subTest(model=model_type.__name__, value_type=type(value)):
                payload = {"value": value}
                schema_errors = list(
                    Draft202012Validator(
                        model_type.model_json_schema()
                    ).iter_errors(payload)
                )
                self.assertTrue(schema_errors)
                with self.assertRaises(ValidationError):
                    model_type.model_validate(payload)

        verification_payload = {
            "type": "value",
            "source": "semantic",
            "ref": "@e1",
            "value": "x" * (MAX_JSON_SAFE_STRING + 1),
        }
        self.assertTrue(
            list(
                Draft202012Validator(
                    ValueVerificationCondition.model_json_schema()
                ).iter_errors(verification_payload)
            )
        )
        with self.assertRaises(ValidationError):
            ValueVerificationCondition.model_validate(verification_payload)

    def test_safe_json_aggregate_limits_remain_runtime_enforced(self):
        too_deep: object = None
        for _ in range(MAX_JSON_SAFE_DEPTH + 1):
            too_deep = [too_deep]
        too_large = [
            "x" * MAX_JSON_SAFE_STRING
            for _ in range(MAX_JSON_SAFE_BYTES // MAX_JSON_SAFE_STRING + 1)
        ]

        for value in (too_deep, too_large):
            with self.subTest(limit=type(value)):
                with self.assertRaises(ValidationError):
                    JsonFixture(value=value)

    def test_every_exported_schema_bound_has_generated_boundary_cases(self):
        """Discover and exercise every numeric, string, and list schema bound."""

        constrained = {}
        for module_info in pkgutil.walk_packages(
            contract_package.__path__, contract_package.__name__ + "."
        ):
            module = importlib.import_module(module_info.name)
            for _, model_type in inspect.getmembers(module, inspect.isclass):
                if not (
                    issubclass(model_type, StrictModel)
                    and model_type.__module__ == module.__name__
                ):
                    continue
                schema = model_type.model_json_schema()

                def visit(value, path):
                    if isinstance(value, dict):
                        bound_keys = {
                            "minimum",
                            "maximum",
                            "exclusiveMinimum",
                            "exclusiveMaximum",
                            "minLength",
                            "maxLength",
                            "minItems",
                            "maxItems",
                        }
                        present = bound_keys.intersection(value)
                        if present:
                            constrained[(model_type.__name__, *path)] = {
                                key: value[key]
                                for key in ({"type"} | present)
                                if key in value
                            }
                        for key, child in value.items():
                            visit(child, (*path, str(key)))
                    elif isinstance(value, list):
                        for index, child in enumerate(value):
                            visit(child, (*path, str(index)))

                visit(schema, ())

        self.assertTrue(constrained)
        registered = set()
        for identifier, schema in constrained.items():
            validator = Draft202012Validator(schema)
            candidates = []
            schema_type = schema.get("type")
            if schema_type is None and {"minLength", "maxLength"}.intersection(schema):
                schema_type = "string"
            elif schema_type is None and {"minItems", "maxItems"}.intersection(schema):
                schema_type = "array"
            elif schema_type is None and {
                "minimum",
                "maximum",
                "exclusiveMinimum",
                "exclusiveMaximum",
            }.intersection(schema):
                schema_type = "number"
            if schema_type == "string":
                if "minLength" in schema:
                    limit = schema["minLength"]
                    candidates.append(("x" * limit, True))
                    if limit:
                        candidates.append(("x" * (limit - 1), False))
                if "maxLength" in schema:
                    limit = schema["maxLength"]
                    candidates.extend((("x" * limit, True), ("x" * (limit + 1), False)))
            elif schema_type == "array":
                if "minItems" in schema:
                    limit = schema["minItems"]
                    candidates.append(([None] * limit, True))
                    if limit:
                        candidates.append(([None] * (limit - 1), False))
                if "maxItems" in schema:
                    limit = schema["maxItems"]
                    candidates.extend((([None] * limit, True), ([None] * (limit + 1), False)))
            elif schema_type in {"integer", "number"}:
                delta = 1 if schema_type == "integer" else 0.000001
                if "minimum" in schema:
                    limit = schema["minimum"]
                    candidates.extend(((limit, True), (limit - delta, False)))
                if "maximum" in schema:
                    limit = schema["maximum"]
                    candidates.extend(((limit, True), (limit + delta, False)))
                if "exclusiveMinimum" in schema:
                    limit = schema["exclusiveMinimum"]
                    candidates.extend(((limit + delta, True), (limit, False)))
                if "exclusiveMaximum" in schema:
                    limit = schema["exclusiveMaximum"]
                    candidates.extend(((limit - delta, True), (limit, False)))
            self.assertTrue(candidates, identifier)
            for candidate, valid in candidates:
                errors = list(validator.iter_errors(candidate))
                self.assertEqual(not errors, valid, (identifier, candidate, errors))
            registered.add(identifier)
        self.assertEqual(registered, set(constrained))

    def test_explicit_boundary_table(self):
        self.assertEqual(len({row[0] for row in BOUNDARY_TABLE}), len(BOUNDARY_TABLE))
        for value in (100, 120_000):
            ActionTransactionRequest(
                state_id="state_synthetic",
                deadline_ms=value,
                actions=[SetValueAction(action="set_value", target=SemanticRefTarget(ref="@e1"), value=1)],
            )
        for value in (99, 120_001):
            with self.assertRaises(ValidationError):
                ActionTransactionRequest(
                    state_id="state_synthetic",
                    deadline_ms=value,
                    actions=[SetValueAction(action="set_value", target=SemanticRefTarget(ref="@e1"), value=1)],
                )
        action = SetValueAction(action="set_value", target=SemanticRefTarget(ref="@e1"), value=1)
        for size in (1, 20):
            ActionTransactionRequest(
                state_id="state_synthetic",
                actions=[action] * size,
            )
        for size in (0, 21):
            with self.assertRaises(ValidationError):
                ActionTransactionRequest(
                    state_id="state_synthetic",
                    actions=[action] * size,
                )
        for confidence in (0.0, 1.0):
            SetValueAction(
                action="set_value",
                target=SemanticRefTarget(ref="@e1"),
                value=1,
                confidence=confidence,
            )
        for confidence in (-0.000001, 1.000001):
            with self.assertRaises(ValidationError):
                SetValueAction(
                    action="set_value",
                    target=SemanticRefTarget(ref="@e1"),
                    value=1,
                    confidence=confidence,
                )

        for value in (1, 120_000):
            HoldKeyAction(
                action="hold_key",
                target=FocusedTarget(focused=True),
                key="shift",
                duration_ms=value,
            )
        for value in (0, 120_001):
            with self.assertRaises(ValidationError):
                HoldKeyAction(
                    action="hold_key",
                    target=FocusedTarget(focused=True),
                    key="shift",
                    duration_ms=value,
                )

        for size in (1, 32):
            HotkeyAction(
                action="hotkey",
                target=FocusedTarget(focused=True),
                keys=[f"key-{index}" for index in range(size)],
            )
        for size in (0, 33):
            with self.assertRaises(ValidationError):
                HotkeyAction(
                    action="hotkey",
                    target=FocusedTarget(focused=True),
                    keys=[f"key-{index}" for index in range(size)],
                )

        TypeTextAction(
            action="type_text",
            target=SemanticRefTarget(ref="@e1"),
            text="x" * 65_536,
        )
        with self.assertRaises(ValidationError):
            TypeTextAction(
                action="type_text",
                target=SemanticRefTarget(ref="@e1"),
                text="x" * 65_537,
            )
        TextVerificationCondition(
            type="text",
            source="semantic",
            value="x" * 1_024,
            match=TextMatch.REGEX,
        )
        with self.assertRaises(ValidationError):
            TextVerificationCondition(
                type="text",
                source="semantic",
                value="x" * 1_025,
                match=TextMatch.REGEX,
            )

    @given(st.text(max_size=512))
    def test_unicode_round_trip_and_canonical_serialization(self, value: str):
        model = TypeTextAction(
            action="type_text",
            target=SemanticRefTarget(ref="@e1"),
            text=value,
        )
        round_tripped = TypeTextAction.model_validate_json(
            model.model_dump_json(exclude_unset=True)
        )
        self.assertEqual(round_tripped, model)
        self.assertEqual(
            canonical_request_hash(model),
            canonical_request_hash(round_tripped),
        )

    @settings(suppress_health_check=[HealthCheck.too_slow])
    @given(json_value)
    def test_bounded_json_is_valid_and_hash_stable(self, value):
        fixture = JsonFixture(value=value)
        TypeAdapter(JsonSafeValue).validate_python(fixture.value)
        self.assertEqual(len(canonical_request_hash(fixture)), 64)
        self.assertEqual(
            canonical_request_bytes(fixture),
            canonical_request_bytes(
                JsonFixture.model_validate_json(
                    json.dumps(fixture.to_wire(), ensure_ascii=False)
                )
            ),
        )

    @given(st.one_of(st.none(), st.text(max_size=32)))
    def test_null_and_omission_remain_distinct(self, required_null):
        fixture = OmissionPropertyFixture(required_null=required_null)
        self.assertNotIn("omitted", fixture.to_wire())
        with self.assertRaises(ValidationError):
            OmissionPropertyFixture(
                required_null=required_null,
                omitted=None,
            )


if __name__ == "__main__":
    unittest.main()
