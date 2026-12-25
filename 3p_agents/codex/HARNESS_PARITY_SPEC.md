# Shared native task contract

Codex imports `noca_agent.store.Store` from the native-agent package in the pinned
NOCA release image. Local development installs the repository's `agent` package.
No schema is copied or maintained in this harness.

Both runtimes use `tasks.sqlite3`, schema version 1, with these exact columns:

| Table | Columns |
| --- | --- |
| tasks | id, query, mode, status, plan, used_requests, revision, final, owner |
| steps | task_id, id, revision, result |
| requests | task_id, id, kind, payload, status, response |
| events | seq, task_id, kind, payload |

The native Store also owns indexes, foreign keys, WAL transactions, revision
checks, runner locking, request accounting, recovery and state transitions.
`test_shared_store.py` compares the complete SQLite catalog and schema version,
then reads Codex results through the native Store.

## Lifecycle

The entrypoint exposes native `run`, `resume`, `list`, `status`, `result`,
`events`, `pause`, `stop`, `respond` and `replan` commands and JSON envelopes.
The Go CLI uses the same startup acknowledgement and task adapter for both
runtimes; only the Python entrypoint differs. `task start` selects run/resume.
`task inject` queues a replan; `task respond` records an answer. Inactive tasks
resume with `task start`. Terminal tasks cannot be reopened.

States are native `planning`, `running`, `pausing`, `paused`, `awaiting_input`,
`interrupted`, `succeeded`, `failed` and `stopped`. Request and result payloads
use the native serializers. Plans are constructed with native `Plan` and
`PlanStep` and saved with `model_dump()`: an object with `steps` and
`requirements`, including all native step defaults. One `codex_main` step
represents the Codex task, with the original query as its description and the
query plus applied corrections as requirements. The committed plan is included
in Codex's prompt. This is an execution envelope, not a native planner call;
Codex controls its own internal planning.

Injection ends the current execution and launches a fresh `codex exec` with
the correction. Resume also launches a fresh execution with persisted query,
plan, checkpoint, responses and previous results; it does not replay the full
Codex conversation or use `codex exec resume`. A response received before the
asking process exits is delivered by the next execution. Replies received
after the task becomes inactive require `task start`. Terminal commits and
plan activation use revision checks so concurrent controls are re-evaluated.

Only the runner commits execution progress/results. CLI processes may queue
controls and record responses through the native Store. Tool subprocesses submit audit records,
feedback and completion intents through a private Unix socket. Controls are
checked before tool mutations; the runner terminates an unresponsive Codex
process after a grace period. Process-tree tracking also settles workers that
create separate sessions/process groups. Resume must reobserve uncertain external effects.

## Parallel execution

There remains exactly one task owner per Store directory, as in native NOCA.
Codex may delegate agents and launch concurrent tool processes beneath that
owner. All share its private IPC channel and model proxy; concurrent requests
are counted and audit records are serialized by the Store. The coordinator
joins workers and owns feedback and terminal intent. Shared desktop/browser
mutations must be serialized. The `parallel` mode is provided to Codex as task
context; it does not enable the native DAG scheduler or create extra Store
owners. Separate top-level tasks require separate state directories to run
concurrently.

Regression tests cover native plan validation, early replies, control/final
commit races, supersession, response idempotence, competing owners, concurrent
model accounting, and cancellation of ordinary/detached child processes.
Live lifecycle validation uses the public CLI's task start, pause, inject,
respond, resume and stop operations against a disposable managed sandbox.

## Logging

Native lifecycle events retain their native kinds and payloads. Codex JSON
output, stderr, wrapper activity, and service/model requests and responses use
native `audit` events; their payload includes `event`, `source`, `run_id`, and
service metadata where applicable. Credentials and image bytes are redacted.
Each actual upstream model request reserves one native model request before
forwarding. The local proxy cancels in-flight requests when the run ends.

SQLite is the task authority. Native result-history artifacts and redacted
stdout/stderr exports are ancillary files. The browser session ID also uses the native checkpoint payload. No JSON task
manifests, control files, checkpoint stores, result stores, browser-session
caches or separate audit databases exist.
