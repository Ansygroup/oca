from __future__ import annotations

from urllib.parse import urlencode

from app.commands._common import append_wrapper_event, common_parser, control_preflight, emit_output, request, ToolServiceHTTPError
from app.config import config


COMMANDS = {
    "run_command": ("POST", "/command/execute", True),
    "run_command_async": ("POST", "/command/execute-async", True),
    "get_working_directory": ("GET", "/command/working-directory", False),
    "set_working_directory": ("POST", "/command/working-directory", True),
    "read_file": ("POST", "/file/read", False),
    "write_file": ("POST", "/file/write", True),
    "exists": ("POST", "/file/exists", False),
    "is_directory": ("POST", "/file/is-directory", False),
    "get_operation_status": ("GET", "/operation/{operation_id}", False),
    "get_active_operations": ("GET", "/operation/", False),
    "cancel_operation": ("DELETE", "/operation/{operation_id}", True),
    "health_check": ("GET", "/health", False),
}


def main() -> None:
    parser = common_parser("NOCA terminal wrapper")
    parser.add_argument("command", choices=sorted(COMMANDS))
    parser.add_argument("--shell-command")
    parser.add_argument("--working-directory")
    parser.add_argument("--path")
    parser.add_argument("--content")
    parser.add_argument("--operation-id")
    parser.add_argument("--timeout", type=float, default=300)
    parser.add_argument("--encoding", default="utf-8")
    args = parser.parse_args()

    method, endpoint, mutating = COMMANDS[args.command]
    blocked = control_preflight(mutating)
    if blocked:
        emit_output(blocked, args.as_json)
        raise SystemExit(2)

    if "{operation_id}" in endpoint:
        endpoint = endpoint.format(operation_id=args.operation_id)
    url = f"{config.services.terminal_use_url}{endpoint}"
    payload = {}
    if args.command in {"run_command", "run_command_async"}:
        payload = {"command": args.shell_command, "timeout": args.timeout}
        if args.working_directory:
            payload["working_directory"] = args.working_directory
    elif args.command == "set_working_directory":
        url = config.services.terminal_use_url + "/command/working-directory?" + urlencode({"path": args.working_directory})
    elif args.command in {"read_file", "write_file"}:
        payload = {"path": args.path, "encoding": args.encoding}
        if args.command == "write_file":
            payload["content"] = args.content
    elif args.command in {"exists", "is_directory"}:
        payload = {"path": args.path}
    try:
        result = request(method, url, json_payload=payload or None)
    except ToolServiceHTTPError as error:
        emit_output(error.as_payload(), args.as_json)
        raise SystemExit(1)
    append_wrapper_event("terminal_command", {"command": args.command, "url": url})
    emit_output({"command": args.command, "result": result}, args.as_json)
    if result.get("success") is False or result.get("error"):
        raise SystemExit(1)
