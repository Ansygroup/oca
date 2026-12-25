"""Generate deterministic OpenAPI 3.1 for the P1-01/P1-02 core."""

from __future__ import annotations

import argparse
import json
import sys
from pathlib import Path

from computer_controller.schema.openapi_app import app


SERVICE_ROOT = Path(__file__).resolve().parents[1]
DEFAULT_OUTPUT = (
    SERVICE_ROOT / "tests" / "fixtures" / "contracts" / "v1" / "openapi.json"
)


def openapi_bytes() -> bytes:
    return (
        json.dumps(
            app.openapi(),
            ensure_ascii=False,
            sort_keys=True,
            indent=2,
        )
        + "\n"
    ).encode("utf-8")


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--output", type=Path, default=DEFAULT_OUTPUT)
    parser.add_argument("--check", action="store_true")
    args = parser.parse_args()
    generated = openapi_bytes()
    if args.check:
        if not args.output.is_file() or args.output.read_bytes() != generated:
            print(f"OpenAPI snapshot is stale: {args.output}", file=sys.stderr)
            return 1
        return 0
    args.output.parent.mkdir(parents=True, exist_ok=True)
    args.output.write_bytes(generated)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
