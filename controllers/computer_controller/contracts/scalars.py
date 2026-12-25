"""Shared scalar, enum, geometry, timestamp, and bounded-JSON contracts."""

from __future__ import annotations

import json
import math
import re
from datetime import datetime
from enum import Enum
from typing import Annotated, Union
from urllib.parse import quote

from pydantic import (
    AfterValidator,
    BeforeValidator,
    Field,
    StrictBool,
    StrictFloat,
    StrictInt,
    StringConstraints,
)
from typing_extensions import TypeAliasType

from .base import (
    UNSET,
    FrozenDict,
    FrozenList,
    Omittable,
    StrictModel,
    wire_value,
)


MAX_SAFE_JSON_INTEGER = 9_007_199_254_740_991
MAX_JSON_SAFE_BYTES = 1_048_576
MAX_JSON_SAFE_DEPTH = 20
MAX_JSON_SAFE_ITEMS = 1_000
MAX_JSON_SAFE_STRING = 65_536


def _identifier(pattern: str):
    return Annotated[
        str,
        StringConstraints(
            strict=True,
            min_length=8,
            max_length=128,
            pattern=pattern,
        ),
    ]


RequestId = _identifier(r"^req_[A-Za-z0-9_-]{4,124}$")
ServiceId = _identifier(r"^svc_[A-Za-z0-9_-]{4,124}$")
RootId = _identifier(r"^root_[A-Za-z0-9_-]{4,123}$")
StateId = _identifier(r"^state_[A-Za-z0-9_-]{4,122}$")
TransactionId = _identifier(r"^txn_[A-Za-z0-9_-]{4,124}$")
RecordingId = _identifier(r"^rec_[A-Za-z0-9_-]{4,124}$")
ApplicationId = _identifier(r"^app_[A-Za-z0-9_-]{4,124}$")
ArtifactId = _identifier(r"^artifact_[A-Za-z0-9_-]{4,119}$")
PrincipalHash = Annotated[
    str,
    StringConstraints(
        strict=True,
        min_length=16,
        max_length=128,
        pattern=r"^[\x00-\x7F]+$",
    ),
]

OwnerId = Annotated[str, StringConstraints(strict=True, min_length=1, max_length=128)]
TokenId = Annotated[str, StringConstraints(strict=True, min_length=1, max_length=128)]
ResourceKey = Annotated[
    str, StringConstraints(strict=True, min_length=1, max_length=512)
]
BrowserSessionId = Annotated[
    str, StringConstraints(strict=True, min_length=1, max_length=256)
]
BrowserTargetId = Annotated[
    str, StringConstraints(strict=True, min_length=1, max_length=256)
]
RunId = Annotated[str, StringConstraints(strict=True, min_length=1, max_length=128)]
IdempotencyKey = Annotated[
    str, StringConstraints(strict=True, min_length=1, max_length=128)
]
ElementRef = Annotated[
    str,
    StringConstraints(
        strict=True,
        min_length=3,
        max_length=128,
        pattern=r"^@e[1-9][0-9]*$",
    ),
]
LookId = Annotated[str, StringConstraints(strict=True, min_length=1, max_length=128)]
Sha256Hex = Annotated[
    str,
    StringConstraints(
        strict=True,
        min_length=64,
        max_length=64,
        pattern=r"^[a-f0-9]{64}$",
    ),
]


class Lane(str, Enum):
    SEMANTIC = "semantic"
    VISUAL = "visual"


class RootKind(str, Enum):
    DESKTOP = "desktop"
    DISPLAY = "display"
    APPLICATION = "application"
    WINDOW = "window"
    MENU = "menu"
    SHEET = "sheet"
    POPOVER = "popover"
    DIALOG = "dialog"
    BROWSER_PAGE = "browser_page"


class CoordinateSpace(str, Enum):
    CAPTURE_PX = "capture_px"
    MODEL_PX = "model_px"
    DESKTOP_PX = "desktop_px"
    DISPLAY_PX = "display_px"


class MouseButton(str, Enum):
    LEFT = "left"
    RIGHT = "right"
    MIDDLE = "middle"


class RegionAnchor(str, Enum):
    CENTER = "center"
    TOP_LEFT = "top_left"
    TOP = "top"
    TOP_RIGHT = "top_right"
    LEFT = "left"
    RIGHT = "right"
    BOTTOM_LEFT = "bottom_left"
    BOTTOM = "bottom"
    BOTTOM_RIGHT = "bottom_right"


class LeaseMode(str, Enum):
    READ = "read"
    WRITE = "write"


class RoundingRule(str, Enum):
    NEAREST_HALF_AWAY_FROM_ZERO = "nearest_half_away_from_zero"
    FLOOR = "floor"
    CEIL = "ceil"


_TIMESTAMP_RE = re.compile(
    r"^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3,9}Z$"
)


def _validate_timestamp(value: str) -> str:
    if not _TIMESTAMP_RE.fullmatch(value):
        raise ValueError("timestamp must be RFC 3339 UTC with millisecond precision")
    try:
        datetime.fromisoformat(value[:-1] + "+00:00")
    except ValueError as exc:
        raise ValueError("timestamp is not a valid calendar time") from exc
    return value


Timestamp = Annotated[
    str,
    StringConstraints(strict=True, min_length=24, max_length=30),
    AfterValidator(_validate_timestamp),
]


class Deadline(StrictModel):
    deadline_ms: Annotated[int, Field(ge=100, le=120_000)]


FiniteCoordinate = Annotated[float, Field(ge=-1_000_000_000, le=1_000_000_000)]
PositiveDimension = Annotated[float, Field(gt=0, le=1_000_000_000)]


class Point(StrictModel):
    x: FiniteCoordinate
    y: FiniteCoordinate


class IntPoint(StrictModel):
    x: Annotated[int, Field(ge=-1_000_000_000, le=1_000_000_000)]
    y: Annotated[int, Field(ge=-1_000_000_000, le=1_000_000_000)]


class Size(StrictModel):
    width: Annotated[int, Field(ge=1, le=1_000_000)]
    height: Annotated[int, Field(ge=1, le=1_000_000)]


class Rect(StrictModel):
    x: FiniteCoordinate
    y: FiniteCoordinate
    width: PositiveDimension
    height: PositiveDimension


class IntRect(StrictModel):
    x: Annotated[int, Field(ge=-1_000_000_000, le=1_000_000_000)]
    y: Annotated[int, Field(ge=-1_000_000_000, le=1_000_000_000)]
    width: Annotated[int, Field(ge=1, le=1_000_000)]
    height: Annotated[int, Field(ge=1, le=1_000_000)]


class AffineTransform(StrictModel):
    a: float
    b: float
    c: float
    d: float
    tx: float
    ty: float


def _validate_json_safe_node(value: object, depth: int) -> None:
    if depth > MAX_JSON_SAFE_DEPTH:
        raise ValueError("safe JSON exceeds maximum depth")
    if value is None or isinstance(value, bool):
        return
    if isinstance(value, int):
        if abs(value) > MAX_SAFE_JSON_INTEGER:
            raise ValueError("safe JSON integer exceeds the JCS domain")
        return
    if isinstance(value, float):
        if not math.isfinite(value):
            raise ValueError("safe JSON number must be finite")
        return
    if isinstance(value, str):
        if len(value) > MAX_JSON_SAFE_STRING:
            raise ValueError("safe JSON string is too long")
        return
    if isinstance(value, (list, FrozenList)):
        if len(value) > MAX_JSON_SAFE_ITEMS:
            raise ValueError("safe JSON list has too many items")
        for item in value:
            _validate_json_safe_node(item, depth + 1)
        return
    if isinstance(value, (dict, FrozenDict)):
        if len(value) > MAX_JSON_SAFE_ITEMS:
            raise ValueError("safe JSON object has too many keys")
        for key, item in value.items():
            if not isinstance(key, str) or not 1 <= len(key) <= 128:
                raise ValueError("safe JSON object keys must be bounded strings")
            _validate_json_safe_node(item, depth + 1)
        return
    raise ValueError("value is not safe JSON")


def validate_json_safe(value: object) -> object:
    _validate_json_safe_node(value, 0)
    serialized = wire_value(value)
    try:
        encoded = json.dumps(
            serialized,
            allow_nan=False,
            ensure_ascii=False,
            separators=(",", ":"),
        ).encode("utf-8")
    except (TypeError, ValueError) as exc:
        raise ValueError("value is not JSON serializable") from exc
    if len(encoded) > MAX_JSON_SAFE_BYTES:
        raise ValueError("safe JSON exceeds maximum encoded size")
    return serialized


def validate_json_safe_scalar(value: object) -> object:
    if value is not None and not isinstance(value, (bool, int, float, str)):
        raise ValueError("value must be a safe JSON scalar")
    return validate_json_safe(value)


_JsonSafeString = Annotated[
    str,
    StringConstraints(strict=True, max_length=MAX_JSON_SAFE_STRING),
]
_JsonSafeInteger = Annotated[
    StrictInt,
    Field(ge=-MAX_SAFE_JSON_INTEGER, le=MAX_SAFE_JSON_INTEGER),
]
_JsonSafeFloat = Annotated[
    StrictFloat,
    Field(allow_inf_nan=False),
]
_JsonSafeObjectKey = Annotated[
    str,
    StringConstraints(strict=True, min_length=1, max_length=128),
]
_JSON_SAFE_SCHEMA_LIMITS = {
    "x-max-depth": MAX_JSON_SAFE_DEPTH,
    "x-max-encoded-bytes": MAX_JSON_SAFE_BYTES,
}
_JSON_SAFE_SCALAR_SCHEMA_LIMITS = {
    # JSON Schema treats an integral float and an integer as the same number,
    # so the JCS integer-token domain cannot be expressed as a standard branch
    # without also rejecting valid finite floats outside that domain.
    "x-integer-minimum": -MAX_SAFE_JSON_INTEGER,
    "x-integer-maximum": MAX_SAFE_JSON_INTEGER,
}

JsonSafeScalar = TypeAliasType(
    "JsonSafeScalar",
    Annotated[
        Union[
            None,
            StrictBool,
            _JsonSafeInteger,
            _JsonSafeFloat,
            _JsonSafeString,
        ],
        Field(json_schema_extra=_JSON_SAFE_SCALAR_SCHEMA_LIMITS),
        BeforeValidator(validate_json_safe_scalar),
    ],
)
JsonSafeValue = TypeAliasType(
    "JsonSafeValue",
    Annotated[
        Union[
            JsonSafeScalar,
            Annotated[
                list["JsonSafeValue"],
                Field(max_length=MAX_JSON_SAFE_ITEMS),
            ],
            Annotated[
                dict[_JsonSafeObjectKey, "JsonSafeValue"],
                Field(max_length=MAX_JSON_SAFE_ITEMS),
            ],
        ],
        Field(json_schema_extra=_JSON_SAFE_SCHEMA_LIMITS),
        BeforeValidator(validate_json_safe),
    ],
)
JsonSafeObject = TypeAliasType(
    "JsonSafeObject",
    Annotated[
        Annotated[
            dict[_JsonSafeObjectKey, JsonSafeValue],
            Field(max_length=MAX_JSON_SAFE_ITEMS),
        ],
        Field(json_schema_extra=_JSON_SAFE_SCHEMA_LIMITS),
        BeforeValidator(validate_json_safe),
    ],
)


class AuthContext(StrictModel):
    """Internal authorization context; raw bearer material is intentionally absent."""

    principal_id: Annotated[str, Field(min_length=1, max_length=256)]
    principal_hash: Annotated[str, Field(min_length=16, max_length=128)]
    scopes: Annotated[
        list[Annotated[str, Field(min_length=1, max_length=128)]],
        Field(
            min_length=1,
            max_length=64,
            json_schema_extra={"set_like": True},
        ),
    ]
    sandbox_id: Omittable[Annotated[str, Field(min_length=1, max_length=256)]] = Field(default_factory=lambda: UNSET)
    token_fingerprint: Annotated[str, Field(min_length=16, max_length=128)]


def canonical_desktop_resource_key(identity: str) -> str:
    if not identity:
        raise ValueError("desktop identity must not be empty")
    encoded = quote(identity, safe="-._~")
    key = f"desktop:{encoded}"
    if len(key) > 512:
        raise ValueError("desktop resource key exceeds 512 characters")
    return key
