# Codex Wrappers

This directory contains OCA wrapper commands used by the Codex harness.

When the harness starts Codex, it prepends this directory to `PATH` so Codex can call commands like `oca-browser`, `oca-terminal`, `oca-feedback`, `oca-progress`, and `oca-task` directly.

Each executable here is a small Python shim that forwards to the matching `app.commands.*` module. They are kept in `bin/` so the harness has a stable, repo-local command surface even before package console scripts are installed into a virtualenv.

`oca-computer` exposes Computer Interaction v1 semantic and visual commands.
Use `--payload` / `--payload-file` for structured POST bodies and `--param` for
GET queries. Run `oca-computer --help` or consult the runtime skill.
