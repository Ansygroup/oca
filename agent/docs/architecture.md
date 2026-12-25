# Architecture

This page explains how the NOCA agent turns a request into finished work: the
components involved, the life of a task, what the agent can do on a target, and how it
keeps state so that work can be paused, inspected and recovered.

## Overview

The agent is a Python program, `noca-agent`, built on [Pydantic AI](https://ai.pydantic.dev).
It does not host the target machine itself. It controls a **target** (a VM or a physical
machine) through three HTTPS **services** that run there, and it asks one or more models
what to do next.

```mermaid
flowchart LR
    User([You / the NOCA CLI]) -->|run, status, respond, ...| CLI[noca-agent CLI]
    CLI --> Orch[Orchestrator]
    Orch <--> Store[(Local SQLite store<br>+ artifacts)]
    Orch --> Planner[Planner]
    Orch --> Exec[Executors]
    Orch --> Assess[Assessor]
    Planner & Exec & Assess <--> Models[[Model endpoints]]
    Exec --> Tools[Profile tools]
    Tools --> Computer[Computer service :8000]
    Tools --> Browser[Browser service :8001]
    Tools --> Terminal[Terminal service :8002]
    Exec -.-> MCP[[MCP servers]]
```

| Component | Responsibility |
|---|---|
| **CLI** | Parses commands, validates configuration and prints one JSON result per command. |
| **Orchestrator** | Owns the task lifecycle: planning, scheduling steps, controls (pause, stop, resume, replan), approvals, budgets and the final result. |
| **Planner** | Turns the request into a typed plan. It proposes; the orchestrator validates and activates. |
| **Executors** | Run one plan step each with a model and a set of tools, and return a result or an interruption. |
| **Assessor** | Judges whether every requirement in the request is supported by evidence. |
| **Store** | SQLite database of tasks, plans, step results, events, requests and usage, plus files for large artifacts. |
| **Service clients** | HTTPS clients for the target's computer, browser and terminal services. |

The orchestrator is the only part that decides what a task's state is. Models propose
and report; they never mark a task as complete on their own.

## The life of a task

1. **Plan.** `run` creates a task with your query and a mode (`sequential` or
   `parallel`). The planner proposes a plan: a set of steps, each with a description, a
   toolset (profile) and its dependencies. The orchestrator validates it and rejects
   unknown references and cycles.
2. **Execute.** Steps whose dependencies are done run. Sequential mode runs one at a
   time; parallel mode runs independent steps together, up to the configured
   concurrency, and serializes steps that would conflict on the target.
3. **Pause for people when needed.** If a step needs approval or an answer, the whole
   task pauses at a safe point and the request is saved. It survives a process exit.
   You `respond`, then `resume`.
4. **Replan when reality differs.** New instructions from you, a failed or unexpected
   result, or a failed completion check can lead to a replacement plan. The old plan
   stays in place until the new one is validated. Work already verified is reused.
5. **Assess and finish.** When the work is done, the assessor checks the result against
   your requirements. Only if every check passes is the task marked `succeeded`.

### States

```mermaid
stateDiagram-v2
    [*] --> planning: run
    planning --> running: plan activated
    running --> planning: replan
    planning --> pausing: pause / input needed
    running --> pausing: pause / input needed
    pausing --> paused
    pausing --> awaiting_input
    paused --> running: resume
    awaiting_input --> running: respond + resume
    planning --> interrupted: runner died
    running --> interrupted: runner died
    interrupted --> awaiting_input: resume (recovery question)
    interrupted --> running: resume
    interrupted --> planning: resume
    running --> succeeded
    running --> failed
    planning --> failed
    paused --> stopped: stop
    running --> stopped: stop
    succeeded --> [*]
    failed --> [*]
    stopped --> [*]
```

`succeeded`, `failed` and `stopped` are final. The diagram shows the main paths. A stop
can be applied from any state that is not final. A crashed runner leaves the task in
its last state until the next runner starts or `resume` runs, which marks the abandoned
task `interrupted`. The store rejects transitions it does not allow, and a stop or
pause that was recorded first is always honored before a task can finish.
Commands that do not apply to the current state (for example resuming a stopped task)
fail without changing anything.

### Commands

| Command | What it does |
|---|---|
| `run` | Create a task and start it. Refuses to start while another runner holds the state directory, and refuses a task ID that already exists. |
| `status`, `result`, `events`, `list` | Read saved progress. No model calls. |
| `pause` | Stop scheduling new work, let active work settle, save, then acknowledge. |
| `stop` | Settle and end the task. A stopped task cannot be resumed. |
| `respond` | Answer a question or approve or deny an action. Stale or mismatched responses are rejected, and a repeated identical response is not consumed twice. |
| `resume` | Continue a paused, interrupted or answered task from saved progress, once any pending question is answered and with an unchanged configuration. |
| `replan` | Add new context. The plan is replaced once a valid replacement exists. |

## What the agent can do

Each step runs under one of three **profiles**. A profile decides which tools the
executor gets and what instructions it follows.

| Profile | Tools |
|---|---|
| `computer_use` | Screenshots and zoom, mouse and keyboard actions (click, drag, scroll, type), clipboard, file transfers and accessibility information, through the target's computer service. Actions are tied to the screen state the model last saw, so a stale action is rejected instead of landing in the wrong place. |
| `browser_use` | Browser sessions: navigation, page content, forms and dropdowns, tabs, clipboard and download checks. Browser steps do not run commands or move files. |
| `terminal_use` | Commands on the target with operation tracking and cancellation, file operations, [file transfers](guides/host-vm-transfer.md), and explicit local files and commands on the agent side. |

Every profile can also use `recall_context` (see [Context compaction](guides/context-compaction.md)),
`step_details`, the tools of any registered [MCP servers](guides/mcp.md), and the model-visible
catalog of skills described below. Planner and assessor are not profiles. The assessor
has no tools: verification is done by ordinary plan steps under these profiles, and the
assessor only judges the evidence they recorded.

### Approvals

Anything that could change the target needs your approval before it runs: all computer
actions that are not reads, commands that are not known to be read-only (this includes every command the agent
runs on its own side), every
[MCP tool call](guides/mcp.md#approval-and-results), and any browser call (the first one opens
a browser window on the target). Screenshots, accessibility reads, zooms, waits and
other read-only calls run without asking.

You can pre-approve tool execution for a whole task with `run --approve-tools`; the choice is saved with the task, so a normal `resume` after a pause or an answer
keeps it. If a task is recovered after a crash or a target change, the pre-approval is
dropped and each action needs approval again. The one exception is a file transfer that
requests overwrite (`overwrite`), which always needs an explicit approval, even with
`--approve-tools`. Otherwise,
an approval covers only the exact action and arguments that were proposed. A denied or
out-of-date approval cannot authorize anything else, and an approved action that
cannot be shown to be safe to repeat is reconciled, not replayed.

### Skills

A skill is a folder with a `SKILL.md`: a short description plus instructions in
Markdown, with an optional "Verification" section that says how to check the result.
Skills come in two kinds: **planning** skills change how a task is split into steps,
and **execution** skills explain how to do something within a step. The planner sees
the catalog and can assign skills to steps; executors get their step's skills in their
instructions and can load others from their profile's catalog on demand. The assessor
receives the Verification sections of the skills the planner assigned to each step. Set
`NOCA_SKILLS_DIR` to use a skills directory outside the package in place of the
bundled skills.

## How the agent decides a task is done

A task is marked `succeeded` only when all of these hold:

1. Every required step in the active plan succeeded, and none is pending, failed or blocked.
2. No step or action has an unresolved, unknown outcome.
3. Every requirement and constraint you gave, including later updates, is supported by
   evidence, and no question or response is still open.
4. A final typed result lists the conclusion and, for each requirement, whether it was
   satisfied, unmet or unknown, with references to the evidence.

The model proposes the assessment. The orchestrator checks that it covers every
requirement and that the evidence it cites exists and is eligible. If only the
citations or the requirement coverage are wrong, the assessor is asked to correct them,
up to twice. After that, a task driven from the CLI pauses with `assessment_evidence_invalid` and
resumes into a fresh assessment. (A program that embeds the orchestrator can run it
unattended, and the task then fails instead.) Before pausing, the agent once per task
restores completed steps that were dropped from the plan and assesses again. If the
work is incomplete, the agent continues or replans within its budget. A model ending its own turn does not
count as success.

## How steps share information

Steps do not receive each other's raw tool output. The store keeps every observation
and stays the source of truth, but each model sees a compact **ledger** of earlier steps:

| Role | What it sees about earlier steps |
|---|---|
| Executor | Each step's outcome, the state it left on the target, and the facts it recorded. For the steps it depends on (directly or indirectly), cited evidence up to 2,000 characters each, plus their last three observations shortened to 240 characters. For other steps, cited evidence shortened to 240 characters. Steps that did not complete also show their last three observations. |
| Planner | Outcome, state, facts and brief cited evidence for every step. |
| Assessor | Full observations for steps in the current plan, which it may cite. Earlier steps are compact. |

When an executor finishes a step it records a short **state** (what it left on the
target) and **facts** (exact values later steps need, citing observations). Later steps
can read full observations with the read-only `step_details` tool, in pages of 6,000
characters. What that tool returns is history. A step cannot cite it as its own evidence.

## State and recovery

Everything a task needs to continue is stored under the state directory
(`~/.noca-agent` by default, configurable with `state_dir`):

- A SQLite database with the task, plan, step results, human requests and responses,
  control requests, events, and consumed usage.
- Files for large artifacts such as screenshots and archived history.

Writes are short transactions, and no model or tool call ever runs inside one. That
means a crash can lose only the work in flight.

**Crash recovery.** If a runner dies, the task becomes `interrupted` and keeps its
committed progress. On `resume` the agent revalidates the target (comparing its
identity, screen geometry and browser URL) and earlier results. A read-only call that
was cut off is simply answered again. A step that was in flight, or whose outcome is
uncertain, is marked interrupted: the agent asks you what took effect, and fresh
approval is required before anything is repeated. (An embedding program running
unattended replans to verify instead of asking.) Consumed budget carries over; resuming never resets it. See
[Budgets, retries and audit](guides/budgets-and-audit.md).

**Configuration is part of a task.** A task remembers the configuration it started with.
Resuming with different models (including their token settings), services, parser,
skills, transfer or MCP settings is refused, so a continuation never silently runs under
a different setup. Only `[limits]` and the state directory may differ, and API keys are
not part of the check. For limits, on resume, the request, step and substep limits become the stricter of the saved
and current values.

**Host context.** Programs that embed the orchestrator can pass an `execution_context`
describing what the environment allows or forbids. It is given to planning, execution and
assessment separately from your request, and it must be the same when a task resumes.

## Safety boundaries

- **Approvals** gate anything that can change the target (see above).
- **Write guard.** File writes by commands the agent runs on its own side are limited to
  the active task's directory (plus `/dev/null` and `/dev/shm`) using Linux Landlock.
  Reads are not restricted, and metadata changes such as permissions and timestamps are
  not covered. Without Landlock support (non-Linux systems), these commands are refused
  rather than run unguarded. On Linux, a small supervisor process cleans up a command's
  descendants when it finishes, times out or is cancelled. See the [README](../README.md#running-in-a-sandbox)
  for running under OpenShell.
- **Secrets.** API keys and tokens are redacted from configuration output and from
  [audit events](guides/budgets-and-audit.md#audit-traces). Host credentials for MCP servers stay
  on the host and never enter the sandbox. See [MCP servers](guides/mcp.md#linked-sandboxes-and-host-credentials).
- **TLS.** Service connections verify certificates. Set `ca_file` to trust a private CA.
- **Bounded work.** Step, prediction and request limits keep a task from running without
  end.

## Source layout

| Path | Contents |
|---|---|
| `src/noca_agent/cli.py`, `config.py` | Commands, configuration loading and validation. |
| `orchestrator.py`, `planner.py`, `executor.py` | Lifecycle, planning and assessment, and step execution. |
| `store.py`, `ledger.py` | Persistence, and the compact step ledger. |
| `profiles.py`, `interaction.py`, `clients.py`, `visual_tools.py`, `transfer.py` | Toolsets, service clients and host-relayed file transfers. |
| `mcp*.py` | MCP discovery, relay, OAuth and authorization. |
| `compaction.py`, `audit.py` | Context compaction, retries and audit events. |
| `lite.py` | Model-free [Lite mode](guides/lite.md). |
| `skill_library.py` | Skill loading. |
| `tests/` | Unit tests with no external dependencies. |
