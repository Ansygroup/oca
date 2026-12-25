from __future__ import annotations

from app.commands._common import check_control_state, common_parser, emit_output, task_store_from_env, write_summary_update
from app.task_channel import call as task_call
from datetime import datetime, timezone
import os


def main() -> None:
    parser = common_parser("NOCA task wrapper")
    subparsers = parser.add_subparsers(dest="subcommand", required=True)
    terminate_parser = subparsers.add_parser("terminate")
    terminate_parser.add_argument("--status", required=True, choices=["success", "failure"])
    terminate_parser.add_argument("--message", default="")
    write_summary_parser = subparsers.add_parser("write-summary")
    write_summary_parser.add_argument("--message", required=True)
    subparsers.add_parser("check-control")
    args = parser.parse_args()

    store = task_store_from_env()
    if not store:
        emit_output({"error": "Run task commands through an active persisted task (NOCA_TASK_SOCKET is required)."}, args.as_json)
        raise SystemExit(2)

    if args.subcommand == "check-control":
        emit_output(check_control_state(), args.as_json)
        return

    if args.subcommand == "write-summary":
        write_summary_update(args.message)
        emit_output({"result": "Summary updated.", "message": args.message}, args.as_json)
        return

    payload = {"task_id": os.environ["NOCA_TASK_ID"], "status": args.status, "message": args.message, "created_at": datetime.now(timezone.utc).isoformat()}
    task_call("intent", payload)
    emit_output({"result": "Terminal intent recorded.", "status": args.status}, args.as_json)
