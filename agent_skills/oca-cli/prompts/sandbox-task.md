# Sandbox Task Workflow

Use this workflow for autonomous native or Codex tasks. For a Lite sandbox, use the Lite session instructions in `SKILL.md`.

1. Run `oca sandbox list` and `oca vm list`.
2. Reuse a suitable regular sandbox or run `oca sandbox create` for native tasks. If the user requests Codex, check the image and router prerequisites in `reference/commands.md` before running `oca sandbox create --codex`.
3. If the sandbox is not linked, run `oca sandbox link <sandbox> <vm>`.
4. Start a new task with `oca task start <sandbox> --task-id <id> --query "<goal>"`. Use a new task ID for each new goal.
5. Watch progress with `oca task status <sandbox> --task-id <id>` and `oca task logs <sandbox> --task-id <id>`.
6. If the task needs input, inspect the pending request. Use `oca task respond <sandbox> --task-id <id> --request-id <id>` with `--message "<answer>"` for questions or `--decision approve|deny` for the user’s tool approval decision. Resume a suspended task with `oca task start <sandbox> --task-id <id>`.
7. Check `oca task result <sandbox> --task-id <id>` before reporting completion.
