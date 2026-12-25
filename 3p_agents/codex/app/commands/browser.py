from __future__ import annotations

import os

from app.commands._common import append_wrapper_event, common_parser, control_preflight, emit_output, request, ToolServiceHTTPError
from app.config import config
from app.task_channel import call as task_call


COMMANDS = {
    "init_session": ("POST", "/session/initiate", True),
    "navigate": ("POST", "/navigation/go_to_url", True),
    "refresh": ("POST", "/navigation/refresh", True),
    "list_sessions": ("GET", "/session/list", False),
    "count_sessions": ("GET", "/session/count", False),
    "health_check": ("GET", "/health", False),
    "go_back": ("POST", "/navigation/go_back", True),
    "click": ("POST", "/interaction/click_element", True),
    "input_text": ("POST", "/interaction/input_text", True),
    "scroll": ("POST", "/interaction/scroll", True),
    "scroll_to_text": ("POST", "/navigation/scroll_to_text", True),
    "get_content": ("POST", "/state/get_page_content", False),
    "get_state": ("POST", "/state/get_current_state", False),
    "get_dropdown_options": ("POST", "/interaction/get_dropdown_options", False),
    "select_dropdown": ("POST", "/interaction/select_dropdown_option", True),
    "get_download_status": ("POST", "/download/get_status", False),
    "get_download_progress": ("POST", "/download/get_progress", False),
    "get_all_downloads": ("POST", "/download/get_all", False),
    "create_new_tab": ("POST", "/navigation/create_new_tab", True),
    "switch_tab": ("POST", "/navigation/switch_tab", True),
    "close_tab": ("POST", "/navigation/close_tab", True),
    "copy_element_text": ("POST", "/interaction/copy_element_text", True),
    "paste_text": ("POST", "/interaction/paste_text", True),
    "get_clipboard": ("GET", "/interaction/clipboard/{session_id}", False),
    "clear_clipboard": ("DELETE", "/interaction/clipboard/{session_id}", True),
    "cleanup": ("POST", "/session/cleanup", True),
}


def _read_default_session_id() -> str | None:
    if os.environ.get("NOCA_TASK_SOCKET"):
        return task_call("browser_session")
    return None


def _write_default_session_id(session_id: str | None) -> None:
    if os.environ.get("NOCA_TASK_SOCKET"):
        task_call("set_browser_session", {"session_id": session_id})


def main() -> None:
    parser = common_parser("NOCA browser wrapper")
    parser.add_argument("command", choices=sorted(COMMANDS))
    parser.add_argument("--session-id")
    parser.add_argument("--url")
    parser.add_argument("--index", type=int)
    parser.add_argument("--text")
    parser.add_argument("--x", type=int, default=0)
    parser.add_argument("--y", type=int, default=0)
    parser.add_argument("--option-index")
    parser.add_argument("--download-id")
    parser.add_argument("--target-id")
    parser.add_argument("--query")
    args = parser.parse_args()

    method, endpoint, mutating = COMMANDS[args.command]
    blocked = control_preflight(mutating)
    if blocked:
        emit_output(blocked, args.as_json)
        raise SystemExit(2)

    session_id = args.session_id or _read_default_session_id() or "default-session"
    if "{session_id}" in endpoint:
        endpoint = endpoint.format(session_id=session_id)
    url = f"{config.services.browser_url}{endpoint}"
    payload = {"session_id": session_id}
    if args.command == "init_session":
        payload = {"browser_args": ["--enable-clipboard-read", "--enable-clipboard-write"]}
    elif args.command == "navigate":
        payload["url"] = args.url
    elif args.command in {"click", "copy_element_text", "paste_text", "get_dropdown_options"}:
        payload["index"] = args.index
    elif args.command == "input_text":
        payload.update({"index": args.index, "text": args.text})
    elif args.command == "scroll":
        payload.update({"x": args.x, "y": args.y})
    elif args.command == "scroll_to_text":
        payload["text"] = args.text
    elif args.command == "select_dropdown":
        payload.update({"index": args.index, "option_index": args.option_index})
    elif args.command in {"get_download_status", "get_download_progress"}:
        payload["download_id"] = args.download_id
    elif args.command in {"switch_tab", "close_tab"}:
        payload["target_id"] = args.target_id
    elif args.command == "create_new_tab" and args.url:
        payload["url"] = args.url
    elif args.command == "get_state" and args.query:
        payload["query"] = args.query
    elif args.command == "cleanup":
        payload = {"session_id": session_id}
    try:
        result = request(method, url, json_payload=None if method == "GET" else payload)
    except ToolServiceHTTPError as error:
        emit_output(error.as_payload(), args.as_json)
        raise SystemExit(1)
    if args.command == "init_session":
        returned_session_id = result.get("session_id")
        if isinstance(returned_session_id, str) and returned_session_id:
            _write_default_session_id(returned_session_id)
    if args.command == "cleanup" and session_id == _read_default_session_id():
        _write_default_session_id(None)
    append_wrapper_event("browser_command", {"command": args.command, "url": url})
    emit_output({"command": args.command, "result": result}, args.as_json)
