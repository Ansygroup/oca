"""Independent Phase 1 computer-interaction service."""

__version__ = "1.0.0"

# Pre-rename compatibility: copy legacy NOCA_* environment variables to
# their OCA_* names when the new name is unset (new name wins), so
# existing operator setups keep working. See docs/oca-migration.md.
import os as _os

for _name, _value in list(_os.environ.items()):
    if _name.startswith("NOCA_"):
        _os.environ.setdefault("OCA_" + _name[len("NOCA_"):], _value)
del _os
