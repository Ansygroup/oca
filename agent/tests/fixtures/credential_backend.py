# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Explicit test-only bridge, including persistence across child interpreters.

Never imported by production. Live qualification sets the real CLI explicitly;
ordinary Linux unit tests use only synthetic values in a temporary directory.
"""
import atexit
import os
from pathlib import Path
import sys
import tempfile


def install_unit_credential_backend():
    """Install an isolated synthetic backend for ordinary Linux unit tests."""
    if sys.platform != "linux" or os.environ.get("NOCA_CREDENTIAL_COMMAND"):
        return
    directory = tempfile.TemporaryDirectory(prefix="noca-test-vault-")
    atexit.register(directory.cleanup)
    os.environ["NOCA_CREDENTIAL_ROOT"] = directory.name
    os.environ["NOCA_CREDENTIAL_COMMAND"] = str(Path(__file__).with_name("credential_cli.py"))


def credential_environment():
    """Retain interpreter lookup and backend plumbing, excluding upstream secrets."""
    keys = {"PATH", "NOCA_CREDENTIAL_COMMAND", "NOCA_CREDENTIAL_ROOT",
            "DBUS_SESSION_BUS_ADDRESS", "XDG_RUNTIME_DIR", "GNOME_KEYRING_CONTROL"}
    return {name: value for name, value in os.environ.items() if name in keys}
