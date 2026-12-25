"""Raw JSON validation for strict Pydantic request contracts."""

from __future__ import annotations

from collections.abc import Callable

from fastapi import Request
from fastapi.exceptions import RequestValidationError
from pydantic import BaseModel, ValidationError


STRICT_BODY_MODELS: dict[str, type[BaseModel]] = {}


def strict_json_body(model: type[BaseModel]) -> Callable:
    """Return an async dependency that validates the original JSON bytes."""

    STRICT_BODY_MODELS[model.__name__] = model

    async def parse(request: Request):
        try:
            return model.model_validate_json(await request.body())
        except ValidationError as exc:
            raise RequestValidationError(exc.errors()) from exc

    return parse


def strict_body_openapi(model: type[BaseModel]) -> dict[str, str]:
    STRICT_BODY_MODELS[model.__name__] = model
    return {"x-computer-interaction-strict-body": model.__name__}


def install_strict_body_schemas(schema: dict) -> None:
    components = schema.setdefault("components", {}).setdefault("schemas", {})
    for name, model in STRICT_BODY_MODELS.items():
        model_schema = model.model_json_schema(
            ref_template="#/components/schemas/{model}"
        )
        definitions = model_schema.pop("$defs", {})
        for definition_name, definition in definitions.items():
            components.setdefault(definition_name, definition)
        components.setdefault(name, model_schema)
    for path_item in schema.get("paths", {}).values():
        for operation in path_item.values():
            if not isinstance(operation, dict):
                continue
            model_name = operation.pop(
                "x-computer-interaction-strict-body", None
            )
            if model_name is None:
                continue
            operation["requestBody"] = {
                "required": True,
                "content": {
                    "application/json": {
                        "schema": {
                            "$ref": f"#/components/schemas/{model_name}"
                        }
                    }
                },
            }


__all__ = [
    "STRICT_BODY_MODELS",
    "install_strict_body_schemas",
    "strict_body_openapi",
    "strict_json_body",
]
