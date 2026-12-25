from __future__ import annotations

import argparse
import uuid

from app.commands._common import common_parser, emit_output, task_store_from_env
from app.task_channel import call as task_call
from datetime import datetime, timezone


def main() -> None:
    parser = common_parser("NOCA feedback wrapper")
    subparsers = parser.add_subparsers(dest="subcommand", required=True)
    ask_parser = subparsers.add_parser("ask")
    ask_parser.add_argument("--query", required=True)
    ask_parser.add_argument("--context", default="")
    ask_parser.add_argument("--reason", default="missing_info")
    ask_parser.add_argument("--agent-name", default="Codex")
    ask_parser.add_argument("--step-id", default="codex_main")
    subparsers.add_parser("list")
    args = parser.parse_args()

    store = task_store_from_env()
    if not store:
        emit_output({"error": "Run feedback commands through an active persisted task (NOCA_TASK_SOCKET is required)."}, args.as_json)
        raise SystemExit(2)

    if args.subcommand == "list":
        emit_output({"requests": task_call("feedback_list")}, args.as_json)
        return

    request_id = str(uuid.uuid4())
    payload = {
        "request_id": request_id,
        "step_id": args.step_id,
        "agent_name": args.agent_name,
        "question": args.query,
        "reason": args.reason,
        "summary": args.context or args.query,
        "status": "pending",
        "response": None,
        "created_at": datetime.now(timezone.utc).isoformat(),
        "answered_at": None,
        "consumed_at": None,
    }
    task_call("feedback", payload)
    emit_output({"request_id": request_id, "result": "Feedback request recorded. Exit the task cleanly now."}, args.as_json)
