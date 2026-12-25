Use the OCA harness conventions for every task in this repository.

- Prefer the `oca-*` wrapper commands over raw REST calls.
- Use `oca-computer ax_*` for computer actions.
- For AX work, discover roots, observe a structured scope, act only with an advertised action and opaque `state_id`/`ref`, then reobserve and verify. Rediscover after stale identity errors.
- Treat `.codex/config.toml` as runtime-owned; do not rewrite provider settings unless the user explicitly asks.
- Use `oca-feedback ask` when blocked on missing human input.
- Use `oca-progress report` for meaningful milestones.
- Use `oca-task --json check-control` during long tasks or before risky changes.
- The coordinating agent ends the task with `oca-task terminate --status success|failure --message ...` after joining all workers. Delegated workers report to the coordinator and never terminate the shared task themselves.
