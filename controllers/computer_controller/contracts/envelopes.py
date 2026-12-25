"""Universal HTTP envelopes."""

from __future__ import annotations

from typing import Annotated, Generic, Literal, TypeVar, get_args, get_origin

from pydantic import Field

from .base import UNSET, Omittable, StrictModel
from .errors import ErrorObject
from .scalars import JsonSafeObject, RequestId


T = TypeVar("T")


class WarningObject(StrictModel):
    code: Annotated[str, Field(min_length=1, max_length=64)]
    message: Annotated[str, Field(min_length=1, max_length=1_024)]
    details: Omittable[JsonSafeObject] = Field(default_factory=lambda: UNSET)


class SuccessEnvelope(StrictModel, Generic[T]):
    ok: Literal[True]
    request_id: RequestId
    data: T
    warnings: Annotated[list[WarningObject], Field(max_length=100)]

    @classmethod
    def model_parametrized_name(cls, params: tuple[type, ...]) -> str:
        parameter = params[0]
        name = None
        if get_origin(parameter) is Annotated:
            for metadata in get_args(parameter)[1:]:
                name = getattr(metadata, "title", None)
                if name:
                    break
        else:
            name = getattr(parameter, "__name__", None)
        if name is None:
            return super().model_parametrized_name(params)
        return f"{cls.__name__}[{name}]"


class ErrorEnvelope(StrictModel):
    ok: Literal[False]
    request_id: RequestId
    error: ErrorObject
