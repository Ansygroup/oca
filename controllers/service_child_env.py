"""Environment for programs the packaged NOCA services start on the host."""

from __future__ import annotations

import os
import sys
from collections.abc import Iterable, Mapping

# The PyInstaller bootloader points these at its extraction directory and keeps
# the host's values in <name>_ORIG; it unsets <name> when there was none.
_BUNDLE_LIBRARY_PATHS = ("LD_LIBRARY_PATH", "LIBPATH")


def host_child_environment(
    environ: Mapping[str, str] | None = None,
    *,
    frozen: bool | None = None,
    drop: Iterable[str] = (),
) -> dict[str, str]:
    """Return ``environ`` without the executable bundle's library search path.

    Host programs (shells, desktop apps, Chromium) must load the host's shared
    libraries, not the older or newer copies extracted from the bundle.
    """
    values = dict(os.environ if environ is None else environ)
    if frozen is None:
        frozen = bool(getattr(sys, "frozen", False))
    if frozen:
        for name in _BUNDLE_LIBRARY_PATHS:
            original = values.pop(name + "_ORIG", None)
            if original is None:
                values.pop(name, None)
            else:
                values[name] = original
        # Bootloader state for this executable; another bundle started from
        # the child must not mistake itself for one of our subprocesses.
        for name in [key for key in values if key.startswith("_PYI_")]:
            del values[name]
    for name in drop:
        values.pop(name, None)
    return values
