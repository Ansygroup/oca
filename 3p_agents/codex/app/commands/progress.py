from __future__ import annotations

from app.commands._common import common_parser, emit_output, task_store_from_env, write_summary_update


def main() -> None:
    parser = common_parser("NOCA progress wrapper")
    subparsers = parser.add_subparsers(dest="subcommand", required=True)
    report_parser = subparsers.add_parser("report")
    report_parser.add_argument("--message", required=True)
    report_parser.add_argument("--details", default="")
    args = parser.parse_args()

    store = task_store_from_env()
    if not store:
        emit_output({"error": "Run progress commands through an active persisted task (NOCA_TASK_SOCKET is required)."}, args.as_json)
        raise SystemExit(2)

    details = {"details": args.details} if args.details else {}
    write_summary_update(args.message, details)
    emit_output({"result": "Progress recorded.", "message": args.message}, args.as_json)
