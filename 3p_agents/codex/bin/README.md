# Codex Wrappers

This directory contains NOCA wrapper commands used by the Codex harness.

When the harness starts Codex, it prepends this directory to `PATH` so Codex can call commands like `noca-browser`, `noca-terminal`, `noca-feedback`, `noca-progress`, and `noca-task` directly.

Each executable here is a small Python shim that forwards to the matching `app.commands.*` module. They are kept in `bin/` so the harness has a stable, repo-local command surface even before package console scripts are installed into a virtualenv.

`noca-computer` exposes Computer Interaction v1 semantic and visual commands.
Use `--payload` / `--payload-file` for structured POST bodies and `--param` for
GET queries. Run `noca-computer --help` or consult the runtime skill.
