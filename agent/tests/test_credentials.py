# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

import json
import os
from pathlib import Path
import tempfile
import sys
import subprocess
import unittest
from unittest.mock import patch

from pydantic import ValidationError

from noca_agent import credentials
from noca_agent.config import (
    ConfigurationError, MCPServerSettings, ModelSettings, ParserSettings,
    ServiceSettings, Settings, TransferSettings, load_settings,
)

REF = "ncu1:" + "a" * 32 + ":provider:" + "b" * 64 + ":" + "c" * 32
SCALAR_SOURCES = (
    (ModelSettings, "models.default", "api_key", {"model": "test", "base_url": "https://example.invalid"}),
    (ParserSettings, "parser", "api_key", {}),
    (ServiceSettings, "services", "auth_token", {}),
    (MCPServerSettings, "mcp.servers.example", "authorization", {"url": "https://example.invalid/mcp"}),
)


class CredentialTests(unittest.TestCase):
    def test_host_credential_root(self):
        with tempfile.TemporaryDirectory() as home, patch.object(Path, "home", return_value=Path(home)), \
                patch.object(credentials, "_credential_command", return_value="noca"), \
                patch.object(subprocess, "run", return_value=subprocess.CompletedProcess([], 0, b"synthetic")) as run:
            for override, expected in (("", Path(home) / ".noca"), ("custom-root", Path("custom-root"))):
                with self.subTest(root=override), patch.dict(os.environ, {"NOCA_CREDENTIAL_ROOT": override}):
                    credentials.read(REF)
                    self.assertEqual(run.call_args.args[0][1:4], ["credentials", "--root", str(expected)])

    def test_http_credential_sources_reject_line_endings_without_trimming(self):
        """Reject invalid HTTP tokens from files/references with sanitized diagnostics."""
        for model, name, field, required in SCALAR_SOURCES[:3]:
            for source in ("ref", "file"):
                for value, error in ((b"synthetic\n", "credential_invalid_header"),
                                     (b"synthetic\r", "credential_invalid_header"),
                                     (b"\xff", "credential_corrupt"),
                                     (b"synthetic-token", None)):
                    with self.subTest(section=name, source=source, value=value):
                        section = model(**required, **{field + "_" + source: REF if source == "ref" else "token"})
                        with patch.object(credentials, "read", return_value=value), \
                                patch.object(credentials, "read_runtime_file", return_value=value):
                            if error:
                                with self.assertRaisesRegex(ConfigurationError, "^" + error + "$"):
                                    credentials.resolve_settings(Settings(), sections=(section,))
                            else:
                                credentials.resolve_settings(Settings(), sections=(section,))
                                self.assertEqual(getattr(section, field).get_secret_value(), value.decode())

    @unittest.skipIf(os.name == "nt", "POSIX synthetic CLI fixture")
    def test_interruption_after_link_preserves_the_published_key(self):
        """Keep published keys usable even if interruption precedes os.link's return."""
        from noca_agent.mcp_authorization_store import AuthorizationStore
        from noca_agent.mcp_oauth import PrivateOAuthStore

        command = Path(__file__).parent / "fixtures" / "credential_cli.py"
        original_link = os.link
        for kind in ("authorization", "oauth"):
            module = "noca_agent.mcp_authorization_store" if kind == "authorization" else "noca_agent.mcp_oauth"
            with self.subTest(store=kind), tempfile.TemporaryDirectory(prefix="noca-test-vault-") as vault, \
                    tempfile.TemporaryDirectory() as directory, patch.dict(os.environ, {
                        "NOCA_CREDENTIAL_COMMAND": str(command.resolve()), "NOCA_CREDENTIAL_ROOT": vault}):
                settings = Settings(mcp={"registry_file": Path(directory).resolve() / "servers.yaml", "servers": {
                    "documents": {"url": "https://example.invalid/mcp", "oauth": {}}}})

                def interrupted_link(source, destination):
                    """Complete the real publication, then simulate a pending interrupt."""
                    original_link(source, destination)
                    raise KeyboardInterrupt

                def open_store():
                    """Open either cache using its real creation/reopening path."""
                    if kind == "authorization":
                        return AuthorizationStore(settings.mcp.registry_file)
                    return PrivateOAuthStore(settings, "documents", settings.mcp.servers["documents"])._cipher(create=True)

                with patch(module + ".protect_key", wraps=credentials.protect_key), \
                        patch(module + ".unprotect_key", wraps=credentials.unprotect_key), \
                        patch.object(credentials, "retire_key", wraps=credentials.retire_key) as retire:
                    with patch(module + ".os.link", side_effect=interrupted_link), self.assertRaises(KeyboardInterrupt):
                        open_store()
                    retire.assert_not_called()
                    self.assertEqual(len(json.loads((Path(vault) / "synthetic-values.json").read_text())), 1)
                    self.assertEqual(len(list(Path(directory).rglob("key"))), 1)
                    open_store()

    @unittest.skipIf(os.name == "nt", "POSIX executable ownership and permissions")
    def test_path_discovery_accepts_a_trusted_system_executable(self):
        """Keep direct runs working with executables in protected system directories."""
        with patch.dict(os.environ, {"NOCA_CREDENTIAL_COMMAND": ""}), \
                patch.object(credentials.shutil, "which", return_value="/bin/sh") as which:
            self.assertEqual(credentials._credential_command(), str(Path("/bin/sh").resolve()))
            which.assert_called_once_with("noca")

    @unittest.skipIf(os.name == "nt", "POSIX executable ownership and permissions")
    def test_unsafe_path_discovery_never_receives_secret_bytes(self):
        """Reject a replacement CLI in a shared writable directory before invocation."""
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory).resolve()
            root.chmod(0o777)
            command = root / "noca"
            command.write_text("#!/bin/sh\nexit 0\n"); command.chmod(0o755)
            with patch.dict(os.environ, {"NOCA_CREDENTIAL_COMMAND": "", "PATH": str(root)}), \
                    patch.object(subprocess, "run") as run:
                with self.assertRaisesRegex(ConfigurationError, "^credential_access_denied$"):
                    credentials.protect_key(b"synthetic-cache-key")
                run.assert_not_called()
            with patch.dict(os.environ, {"NOCA_CREDENTIAL_COMMAND": str(command)}):
                self.assertEqual(credentials._credential_command(), str(command))

    @unittest.skipIf(os.name == "nt", "POSIX synthetic CLI fixture")
    def test_key_publication_race_retires_only_the_losing_key(self):
        """Keep the winner's backend key usable when another creator publishes first."""
        from cryptography.fernet import Fernet
        from noca_agent.mcp_authorization_store import AuthorizationStore
        from noca_agent.mcp_oauth import PrivateOAuthStore

        command = Path(__file__).parent / "fixtures" / "credential_cli.py"
        for kind in ("authorization", "oauth"):
            module = "noca_agent.mcp_authorization_store" if kind == "authorization" else "noca_agent.mcp_oauth"
            with self.subTest(store=kind), tempfile.TemporaryDirectory(prefix="noca-test-vault-") as vault, \
                    tempfile.TemporaryDirectory() as directory, patch.dict(os.environ, {
                        "NOCA_CREDENTIAL_COMMAND": str(command.resolve()), "NOCA_CREDENTIAL_ROOT": vault}):
                winner = credentials.protect_key(Fernet.generate_key())

                def publish_winner(source, destination):
                    """Publish the competing creator's marker before reporting the race."""
                    Path(destination).write_bytes(winner)
                    Path(destination).chmod(0o600)
                    raise FileExistsError

                settings = Settings(mcp={"registry_file": Path(directory).resolve() / "servers.yaml", "servers": {
                    "documents": {"url": "https://example.invalid/mcp", "oauth": {}}}})
                with patch(module + ".protect_key", wraps=credentials.protect_key), \
                        patch(module + ".unprotect_key", wraps=credentials.unprotect_key), \
                        patch(module + ".os.link", side_effect=publish_winner), \
                        patch.object(credentials, "retire_key", wraps=credentials.retire_key) as retire:
                    if kind == "authorization":
                        AuthorizationStore(settings.mcp.registry_file)
                    else:
                        PrivateOAuthStore(settings, "documents", settings.mcp.servers["documents"])._cipher(create=True)
                    retire.assert_called_once()
                    self.assertNotEqual(retire.call_args.args[0], winner)
                self.assertEqual(len(json.loads((Path(vault) / "synthetic-values.json").read_text())), 1)
                self.assertTrue(credentials.unprotect_key(winner))

    @unittest.skipIf(os.name == "nt", "POSIX synthetic CLI fixture")
    def test_failed_key_publication_retires_returned_backend_credentials(self):
        """Retire both stores' unpublished keys after errors and interruptions."""
        from noca_agent.mcp_authorization_store import AuthorizationStore
        from noca_agent.mcp_oauth import PrivateOAuthStore

        command = Path(__file__).parent / "fixtures" / "credential_cli.py"
        for kind in ("authorization", "oauth"):
            module = "noca_agent.mcp_authorization_store" if kind == "authorization" else "noca_agent.mcp_oauth"
            for operation, error_type in (("fsync", OSError), ("link", OSError),
                                          ("fsync", KeyboardInterrupt), ("link", KeyboardInterrupt)):
                for cleanup_fails in (False, True):
                    with self.subTest(store=kind, operation=operation, error=error_type, cleanup_fails=cleanup_fails), \
                            tempfile.TemporaryDirectory(prefix="noca-test-vault-") as vault, \
                            tempfile.TemporaryDirectory() as directory:
                        root = Path(directory).resolve()
                        settings = Settings(mcp={"registry_file": root / "servers.yaml", "servers": {
                            "documents": {"url": "https://example.invalid/mcp", "oauth": {}}}})
                        error = error_type("synthetic publication failure")
                        environment = {"NOCA_CREDENTIAL_COMMAND": str(command.resolve()),
                                       "NOCA_CREDENTIAL_ROOT": vault}
                        with patch.dict(os.environ, environment), \
                                patch(module + ".protect_key", wraps=credentials.protect_key), \
                                patch(module + ".os." + operation, side_effect=error), \
                                patch.object(credentials, "retire_key", wraps=credentials.retire_key,
                                             side_effect=ConfigurationError("credential_locked") if cleanup_fails else None) as retire:
                            with self.assertRaises(error_type) as caught:
                                if kind == "authorization":
                                    AuthorizationStore(settings.mcp.registry_file)
                                else:
                                    PrivateOAuthStore(settings, "documents", settings.mcp.servers["documents"])._cipher(create=True)
                            self.assertIs(caught.exception, error)
                            retire.assert_called_once()
                        values = json.loads((Path(vault) / "synthetic-values.json").read_text())
                        self.assertEqual(len(values), 1 if cleanup_fails else 0)
                        self.assertEqual(list(root.rglob("key")), [])
                        self.assertEqual(list(root.rglob(".key-*")), [])

    def test_transfer_authentication_remains_on_the_host_relay(self):
        """Keep legacy SSH credentials out of the merged agent transfer settings."""
        for field, value in {"host": "vm.example", "username": "user", "port": 22,
                             "identity_file": "identity", "password": "synthetic",
                             "password_ref": REF, "password_file": "secret"}.items():
            with self.subTest(field=field), self.assertRaises(ValidationError):
                TransferSettings(**{field: value})
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            config = root / 'agent.toml'
            config.write_text('[transfer]\nrelay_socket="relay/socket"\n'
                              '[models.default]\nmodel="test"\nbase_url="https://example.invalid"\n'
                              f'api_key_ref="{REF}"\n')
            with patch.object(credentials, 'read', return_value=b'synthetic-key'):
                settings = load_settings(config, environ={})
            self.assertEqual(settings.transfer.relay_socket, (root / 'relay/socket').resolve())
            self.assertEqual(settings.models['default'].api_key.get_secret_value(), 'synthetic-key')

    def test_mutated_header_collisions_fail_before_credential_resolution(self):
        """Reject ambiguous headers from modified settings before fetching secrets."""
        from noca_agent.mcp import server_toolset

        for sources in (
            {"headers_ref": {"Authorization": REF}, "headers_env": {"authorization": "TOKEN"}},
            {"headers_ref": {"X-Key": REF, "x-key": REF}},
            {"headers_env": {"X-Key": "ONE", "x-key": "TWO"}},
            {"authorization_ref": REF, "headers_env": {"Authorization": "TOKEN"}},
        ):
            with self.subTest(sources=sources):
                server = MCPServerSettings(url="https://example.invalid/mcp")
                for field, value in sources.items():
                    setattr(server, field, value)
                with patch.object(credentials, 'read', return_value=b'synthetic') as read, \
                        patch.dict(os.environ, {name: 'synthetic' for name in ('TOKEN', 'ONE', 'TWO')}):
                    for resolve in (lambda: credentials.resolve_mcp(server),
                                    lambda: server_toolset('documents', server, Settings())):
                        with self.assertRaisesRegex(ConfigurationError, '^credential_source_conflict$'):
                            resolve()
                    read.assert_not_called()

    def test_ambiguous_transports_report_the_transport_conflict(self):
        """Reject multiple transports before diagnosing credential compatibility."""
        for sources in ({"authorization_ref": REF}, {"headers_ref": {"Authorization": REF}},
                        {"env_ref": {"TOKEN": REF}}):
            with self.subTest(sources=sources), self.assertRaisesRegex(
                    ValidationError, 'configure exactly one of url, command or relay'):
                MCPServerSettings(url="https://example.invalid/mcp", command='python', **sources)

    @unittest.skipIf(os.name == "nt", "POSIX synthetic CLI fixture")
    def test_linux_key_adapter_round_trip_and_retirement_through_cli(self):
        from noca_agent import mcp_host

        command = Path(__file__).parent / "fixtures" / "credential_cli.py"
        with tempfile.TemporaryDirectory(prefix="noca-test-vault-") as directory:
            environment = {"NOCA_CREDENTIAL_COMMAND": str(command.resolve()),
                           "NOCA_CREDENTIAL_ROOT": directory}
            with patch.dict(os.environ, environment), patch.object(mcp_host.sys, "platform", "linux"):
                marker = mcp_host.protect_key(b"synthetic-cache-key")
                self.assertTrue(marker.startswith(credentials.KEY_PREFIX))
                self.assertNotIn(b"synthetic-cache-key", marker)
                self.assertEqual(mcp_host.unprotect_key(marker), b"synthetic-cache-key")
                credentials.retire_key(marker)
                with self.assertRaisesRegex(ConfigurationError, "^credential_missing$"):
                    mcp_host.unprotect_key(marker)

    def test_scalar_references_reject_blank_values(self):
        """Reject blank references for every supported scalar credential source."""
        for model, section, field, required in SCALAR_SOURCES:
            for value in ("", " ", "\t\r\n"):
                with self.subTest(section=section, value=repr(value)):
                    with self.assertRaisesRegex(ValidationError, "must not be blank"):
                        model(**required, **{field + "_ref": value})

    def test_scalar_references_accept_none_and_nonblank_values(self):
        """Accept absent or nonblank references across credential settings."""
        for model, section, field, required in SCALAR_SOURCES:
            for value in (None, REF):
                with self.subTest(section=section, value=value):
                    settings = model(**required, **{field + "_ref": value})
                    self.assertEqual(getattr(settings, field + "_ref"), value)

    def test_blank_references_cannot_fall_back_to_other_sources(self):
        """Prevent blank references from selecting literal or file credentials."""
        with tempfile.TemporaryDirectory() as directory:
            config = Path(directory) / "agent.toml"
            with patch.object(credentials, "read") as read, \
                    patch.object(credentials, "read_runtime_file", return_value=b"unexpected-fallback") as read_file:
                for model, section, field, required in SCALAR_SOURCES:
                    fallbacks = (field,) if model is MCPServerSettings else (field, field + "_file")
                    for fallback in fallbacks:
                        for source in ("toml", "environment"):
                            for value in ("", " \t\n"):
                                with self.subTest(section=section, fallback=fallback, source=source, value=repr(value)):
                                    data = {**required, fallback: "synthetic-fallback"}
                                    environ = {}
                                    if source == "toml":
                                        data[field + "_ref"] = value
                                    else:
                                        key = "NOCA_AGENT_" + section.replace(".", "__").upper() + "__" + field.upper() + "_REF"
                                        environ[key] = value
                                    config.write_text(f"[{section}]\n" + "\n".join(f"{key}={json.dumps(item)}" for key, item in data.items()))
                                    with self.assertRaisesRegex(ConfigurationError, "must not be blank") as caught:
                                        load_settings(config, environ=environ)
                                    self.assertNotIn("synthetic-fallback", str(caught.exception))
                read.assert_not_called()
                read_file.assert_not_called()

    def test_bridge_passes_values_only_on_stdin_and_returns_reference(self):
        completed = type("Result", (), {"returncode": 0, "stdout": json.dumps({"reference": REF}).encode(), "stderr": b""})()
        with patch.dict(os.environ, {"NOCA_CREDENTIAL_COMMAND": "/trusted/noca"}), patch("subprocess.run", return_value=completed) as run:
            self.assertEqual(credentials.create("provider", "id", b"synthetic-secret"), REF)
            self.assertNotIn("synthetic-secret", repr(run.call_args.args))
            self.assertEqual(run.call_args.kwargs["input"], b"synthetic-secret")

    def test_backend_diagnostics_are_not_exposed(self):
        completed = type("Result", (), {"returncode": 1, "stdout": b"", "stderr": b"credential_locked secret-must-not-appear"})()
        with patch.dict(os.environ, {"NOCA_CREDENTIAL_COMMAND": "/trusted/noca"}), patch("subprocess.run", return_value=completed):
            with self.assertRaisesRegex(ConfigurationError, "^credential_locked$"):
                credentials.read(REF)

    def test_reference_config_resolves_only_at_runtime_and_masks_output(self):
        with tempfile.TemporaryDirectory() as directory:
            config = Path(directory) / "agent.toml"
            config.write_text(f'[models.default]\nmodel="test"\nbase_url="https://example.invalid"\napi_key_ref="{REF}"\n')
            with patch.object(credentials, "read", return_value=b"secret-from-vault"):
                settings = load_settings(config, environ={})
            self.assertEqual(settings.models["default"].api_key.get_secret_value(), "secret-from-vault")
            self.assertNotIn("secret-from-vault", settings.model_dump_json())
            self.assertNotIn("secret-from-vault", config.read_text())

    def test_conflicting_sources_fail_instead_of_falling_back(self):
        settings = Settings(models={"default": {"model": "test", "base_url": "https://example.invalid", "api_key": "literal", "api_key_ref": REF}})
        with self.assertRaisesRegex(ConfigurationError, "credential_source_conflict"):
            credentials.resolve_settings(settings)

    def test_empty_mcp_authorization_cannot_override_another_source(self):
        """Reject empty Authorization literals that conflict with another source."""
        for extra in ({"authorization_ref": REF}, {"headers_ref": {"Authorization": REF}},
                      {"headers_env": {"authorization": "TEST_TOKEN"}}):
            with self.subTest(source=extra), self.assertRaisesRegex(ValidationError, "conflicting"):
                MCPServerSettings(url="https://example.invalid/mcp", authorization="", **extra)

        # Validate the resolver too if trusted code modifies a parsed model.
        server = MCPServerSettings(url="https://example.invalid/mcp", authorization_ref=REF)
        from pydantic import SecretStr
        server.authorization = SecretStr("")
        with patch.object(credentials, "read") as read:
            with self.assertRaisesRegex(ConfigurationError, "^credential_source_conflict$"):
                credentials.resolve_mcp(server)
            read.assert_not_called()

    def test_key_marker_resolves_original_key_and_legacy_linux_key_fails(self):
        with patch.object(credentials, "read", return_value=b"original-key"):
            self.assertEqual(credentials.unprotect_key(b"NCU1:" + REF.encode() + b"\n"), b"original-key")
        with patch.object(credentials.sys, "platform", "linux"):
            with self.assertRaisesRegex(ConfigurationError, "credential_migration_required"):
                credentials.unprotect_key(b"old-adjacent-key")

    def test_runtime_files_reject_symlinks(self):
        with tempfile.TemporaryDirectory(dir="/dev/shm" if sys.platform == "linux" else None) as directory:
            root = Path(directory).resolve()
            source = root / "secret"
            source.write_bytes(b"private"); source.chmod(0o600)
            self.assertEqual(credentials.read_runtime_file(source), b"private")
            link = root / "link"; link.symlink_to(source)
            with self.assertRaisesRegex(ConfigurationError, "credential_access_denied"):
                credentials.read_runtime_file(link)

    def test_config_path_normalization_does_not_hide_a_runtime_symlink(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory).resolve()
            source = root / "source"
            source.write_bytes(b"synthetic"); source.chmod(0o600)
            (root / "link").symlink_to(source)
            config = root / "agent.toml"
            config.write_text('[services]\nauth_token_file="link"\n')
            with self.assertRaisesRegex(ConfigurationError, "credential_access_denied"):
                load_settings(config, environ={})

    def test_linux_mount_identity_ignores_stacked_and_escaped_mount_paths(self):
        """Use the descriptor's mount ID even when pathname matching is ambiguous."""
        for filesystem in ("overlay", "tmpfs", "ramfs"):
            records = ("41 1 0:1 / /runtime\\011secrets rw - tmpfs tmpfs rw\n"
                       f"42 41 0:2 / /runtime\\011secrets rw - {filesystem} source rw\n")
            with self.subTest(filesystem=filesystem), patch.object(
                    Path, "read_text", side_effect=["pos:\t0\nmnt_id:\t42\n", records]):
                self.assertEqual(credentials._runtime_filesystem(7), filesystem)
        with patch.object(Path, "read_text", side_effect=["mnt_id:\t99\n", records]):
            self.assertIsNone(credentials._runtime_filesystem(7))

    def test_linux_rejects_disk_mount_before_reading_credential_bytes(self):
        """Reject the opened disk file before attempting to consume its contents."""
        from contextlib import contextmanager
        original_fdopen = os.fdopen

        @contextmanager
        def unread_file(descriptor, *args):
            """Close the actual descriptor and fail if secret bytes are read."""
            with original_fdopen(descriptor, *args) as handle:
                with patch.object(handle, "read", side_effect=AssertionError("read before mount validation")):
                    yield handle

        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory).resolve() / "secret"
            path.write_bytes(b"synthetic"); path.chmod(0o600)
            with patch.object(credentials.sys, "platform", "linux"), \
                    patch.object(credentials, "_runtime_filesystem", return_value="ext4"), \
                    patch.object(os, "fdopen", side_effect=unread_file):
                with self.assertRaisesRegex(ConfigurationError, "runtime_credential_requires_memory_filesystem"):
                    credentials.read_runtime_file(path)

    @unittest.skipIf(os.name == "nt", "POSIX file modes")
    def test_runtime_file_mode_and_size_guards(self):
        """Accept private memory files and reject group access, empty and oversized data."""
        with tempfile.TemporaryDirectory(dir="/dev/shm" if sys.platform == "linux" else None) as directory:
            path = Path(directory).resolve() / "secret"
            for mode, value, error in ((0o600, b"synthetic", None),
                                       (0o640, b"synthetic", "credential_access_denied"),
                                       (0o600, b"", "credential_corrupt"),
                                       (0o600, b"x" * (credentials.MAX_BYTES + 1), "credential_corrupt")):
                with self.subTest(mode=mode, size=len(value)):
                    path.write_bytes(value); path.chmod(mode)
                    if error:
                        with self.assertRaisesRegex(ConfigurationError, "^" + error + "$"):
                            credentials.read_runtime_file(path)
                    else:
                        self.assertEqual(credentials.read_runtime_file(path), value)
