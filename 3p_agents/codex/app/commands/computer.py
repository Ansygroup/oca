from __future__ import annotations

import json
import re
from pathlib import Path
from urllib.parse import urlencode

from app.commands._common import (
    computer_response_failed,
    ToolServiceHTTPError, append_wrapper_event, common_parser,
    control_preflight, emit_output, request,
)
from app.config import config

# Names remain stable where possible; payloads follow Computer Interaction v1.
ACTIONS = {
    "health": ("GET", "/health/ready", False),
    "ax_capabilities": ("GET", "/accessibility/capabilities", False),
    "ax_windows": ("GET", "/accessibility/windows", False),
    "ax_roots": ("GET", "/accessibility/roots", False),
    "ax_snapshot": ("POST", "/accessibility/snapshot", False),
    "ax_search": ("POST", "/accessibility/search", False),
    "ax_expand": ("POST", "/accessibility/expand", False),
    "ax_inspect": ("POST", "/accessibility/inspect", False),
    "ax_read_text": ("POST", "/accessibility/read-text", False),
    "ax_action": ("POST", "/accessibility/action", True),
    "ax_diagnostics": ("GET", "/accessibility/diagnostics", False),
    "screenshot": ("GET", "/screenshot/", False),
    "screen": ("GET", "/screenshot/screen", False),
    "visual_capabilities": ("GET", "/screenshot/capabilities", False),
    "actions": ("POST", "/actions", True),
    "click": ("POST", "/mouse/click", True),
    "move": ("POST", "/mouse/moveTo", True),
    "drag": ("POST", "/mouse/drag", True),
    "scroll": ("POST", "/mouse/scroll", True),
    "type": ("POST", "/keyboard/type", True),
    "key": ("POST", "/keyboard/keyPress", True),
    "hotkey": ("POST", "/keyboard/hotkey", True),
    "key_down_up": ("POST", "/keyboard/keyDownUp", True),
    "input_config": ("GET", "/debug/inputConfig", False),
    "valid_keys": ("GET", "/debug/validKeys", False),
    "artifact": ("GET", "/artifacts/{artifact_id}", False),
    "schema": ("GET", "/openapi.json", False),
}


def main() -> None:
    parser = common_parser("Computer Interaction v1: discover, observe, act, verify")
    parser.add_argument("action", choices=sorted(ACTIONS))
    body = parser.add_mutually_exclusive_group()
    body.add_argument("--payload", help="JSON request body matching the live service schema")
    body.add_argument("--payload-file", type=Path, help="Read a JSON request body from a file")
    parser.add_argument("--param", action="append", default=[], metavar="KEY=VALUE", help="GET query parameter (repeatable)")
    parser.add_argument("--artifact-id", help="Opaque ID returned by an artifact image response")
    parser.add_argument("--output", type=Path, help="Save the full JSON response for later inspection")
    args = parser.parse_args()
    method, endpoint, mutating = ACTIONS[args.action]
    if args.action == "artifact":
        if not args.output or not re.fullmatch(r"artifact_[A-Za-z0-9_-]{4,119}", args.artifact_id or ""):
            parser.error("artifact requires a valid --artifact-id and --output file")
        endpoint = endpoint.format(artifact_id=args.artifact_id)
    elif args.artifact_id:
        parser.error("--artifact-id is only valid for artifact")
    try:
        payload = json.loads(args.payload_file.read_text() if args.payload_file else args.payload or "{}")
    except (OSError, ValueError) as exc:
        parser.error(f"Invalid JSON payload: {exc}")
    if not isinstance(payload, dict):
        parser.error("Payload must be a JSON object")
    if method == "GET" and (args.payload is not None or args.payload_file):
        parser.error("GET commands use --param, not --payload")
    if method != "GET" and args.param:
        parser.error("POST commands use --payload, not --param")
    query = []
    for param in args.param:
        key, sep, value = param.partition("=")
        if not sep or not key:
            parser.error("--param requires KEY=VALUE")
        query.append((key, value))
    blocked = control_preflight(mutating)
    if blocked:
        emit_output(blocked, args.as_json)
        raise SystemExit(2)
    url = config.services.computer_use_url + endpoint
    if query:
        url += "?" + urlencode(query)
    try:
        if args.action == "artifact":
            result = request(method, url, binary=True)
        else:
            result = request(method, url, json_payload=payload if method == "POST" else None)
    except (ToolServiceHTTPError, RuntimeError) as exc:
        error = exc.as_payload() if isinstance(exc, ToolServiceHTTPError) else str(exc)
        append_wrapper_event("computer_action", {"action": args.action, "outcome": "failed"})
        emit_output({"action": args.action, "error": error}, args.as_json)
        raise SystemExit(1) from exc
    if args.action == "artifact":
        args.output.parent.mkdir(parents=True, exist_ok=True)
        args.output.write_bytes(result)
        append_wrapper_event("computer_action", {"action": args.action, "outcome": "succeeded"})
        emit_output({"action": args.action, "path": str(args.output), "bytes": len(result)}, args.as_json)
        return
    # HTTP 200 may still carry a failed dispatch or verification result.
    failed = computer_response_failed(result)
    append_wrapper_event("computer_action", {"action": args.action, "url": url, "outcome": "failed" if failed else "succeeded"})
    if args.output:
        args.output.parent.mkdir(parents=True, exist_ok=True)
        args.output.write_text(json.dumps(result, indent=2) + "\n")
        emit_output({"action": args.action, "path": str(args.output), "ok": not failed}, args.as_json)
    else:
        emit_output({"action": args.action, "result": result}, args.as_json)
    if failed:
        raise SystemExit(1)
