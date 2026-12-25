# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

import ctypes
import errno
import json
import os
import select
import signal
import subprocess
import sys
import unittest
from unittest.mock import patch

from noca_agent.mcp_relay_identity import verify_runtime
from tests.fixtures.linux_runtime import capability_free_source, without_effective_capabilities


class RuntimeVerificationTests(unittest.TestCase):
    def test_verification_does_not_change_dumpability(self):
        with patch("noca_agent.mcp_relay_identity.sys") as system, \
                patch("noca_agent.mcp_relay_identity.immutable_path"), \
                patch("noca_agent.mcp_relay_identity.protect_process") as protect:
            system.flags.isolated = True
            system.platform = "linux"
            system.executable = sys.executable
            system.path = []
            verify_runtime()
            protect.assert_not_called()


@unittest.skipUnless(sys.platform == "linux", "Linux process protection and peer credentials")
class RuntimeIOTests(unittest.TestCase):
    def run_python(self, source):
        result = subprocess.run([sys.executable, "-c", capability_free_source(source)],
                                capture_output=True, text=True, timeout=45)
        self.assertEqual(result.returncode, 0, result.stderr)
        return json.loads(result.stdout)

    def read_manifest(self, process):
        self.assertTrue(select.select([process.stdout], [], [], 10)[0],
                        "Runtime fixture did not publish its identity within 10 seconds")
        line = process.stdout.readline()
        if not line:
            _, stderr = process.communicate(timeout=10)
            self.fail(f"Runtime fixture exited with status {process.returncode} before bootstrap:\n{stderr}")
        return json.loads(line)

    def test_runtime_and_supervisor_stop_together(self):
        source = '''
import json, os, signal
from noca_agent.mcp_relay_identity import protect_process
from noca_agent.mcp_runtime_io import RuntimeIO
protect_process()
network = RuntimeIO()
print(json.dumps({"runtime": os.getpid(), "supervisor": network.pid}), flush=True)
signal.pause()
'''
        for target in ("runtime", "supervisor"):
            with self.subTest(target=target):
                process = subprocess.Popen([sys.executable, "-c", capability_free_source(source)], stdout=subprocess.PIPE,
                                           stderr=subprocess.PIPE, text=True)
                identities = {}
                try:
                    identities = self.read_manifest(process)
                    os.kill(identities[target], signal.SIGKILL)
                    _, stderr = process.communicate(timeout=10)
                    self.assertEqual(process.returncode, 137 if target == "runtime" else -9, stderr)
                finally:
                    for pid in (identities.get("runtime"), process.pid):
                        if pid is not None:
                            try:
                                os.kill(pid, signal.SIGKILL)
                            except ProcessLookupError:
                                pass
                    process.wait()
                    process.stdout.close()
                    process.stderr.close()

    def test_protected_unix_tcp_dns_bind_and_socket_errors(self):
        data = self.run_python('''
import ctypes, errno, json, os, socket, struct, tempfile
from pathlib import Path
from noca_agent.mcp_relay_identity import protect_process, RuntimeIdentity
from noca_agent.mcp_runtime_io import RuntimeIO
libc = ctypes.CDLL(None)
# Reproduce the broker's address-read failure outside OpenShell too.
for name in ("connect", "connect_ex", "bind"):
    original = getattr(socket.socket, name)
    def checked(stream, address, original=original):
        if libc.prctl(3, 0, 0, 0, 0) == 0:
            raise PermissionError(errno.EACCES, "Broker cannot read sockaddr")
        return original(stream, address)
    setattr(socket.socket, name, checked)
with tempfile.TemporaryDirectory() as root:
    unix = socket.socket(socket.AF_UNIX)
    unix.bind(root + "/socket")
    unix.listen()
    tcp = socket.socket()
    tcp.bind(("127.0.0.1", 0))
    tcp.listen()
    protect_process()
    network = RuntimeIO()
    try:
        network.install()
        identity = RuntimeIdentity("scope", "broker", peer_pid=network.pid)
        with socket.socket(socket.AF_UNIX) as client:
            client.connect(root + "/socket")
            connection, _ = unix.accept()
            with connection:
                peer, uid, _ = struct.unpack("3i", connection.getsockopt(socket.SOL_SOCKET, socket.SO_PEERCRED, 12))
                assert peer == network.pid and uid == os.getuid()
                client.sendall(b"signed frame")
                assert connection.recv(32) == b"signed frame"
        # The helper has only its IPC socket; inherited listener, launch and
        # log descriptors must be closed before it permits memory inspection.
        descriptors = list(Path(f"/proc/{network.pid}/fd").iterdir())
        assert len(descriptors) == 1
        assert os.readlink(descriptors[0]).startswith("socket:")
        try:
            network.request("sign", args=["forged approval"])
            raise AssertionError("helper exposed signing authority")
        except OSError as error:
            assert error.errno == errno.EINVAL
        address = socket.getaddrinfo("localhost", tcp.getsockname()[1], socket.AF_INET, socket.SOCK_STREAM)[0][4]
        with socket.socket() as client:
            client.settimeout(2)
            assert client.connect_ex(address) == 0
            connection, _ = tcp.accept()
            connection.close()
        with socket.socket() as bound:
            bound.bind(("127.0.0.1", 0))
            assert bound.getsockname()[1] > 0
        try:
            socket.getaddrinfo("invalid", 0, flags=socket.AI_NUMERICHOST)
            raise AssertionError("bad DNS accepted")
        except socket.gaierror:
            pass
        with socket.socket(socket.AF_UNIX) as client:
            try:
                client.connect(root + "/absent")
                raise AssertionError("missing socket accepted")
            except FileNotFoundError:
                pass
        assert libc.prctl(3, 0, 0, 0, 0) == 0
        manifest = identity.manifest()
        assert manifest["runtime_pid"] == os.getpid()
        assert manifest["pid"] == network.pid
        print(json.dumps({"protected": True, "peer_bound": True}))
    finally:
        network.close()
        unix.close()
        tcp.close()
# The original subprocess is the supervisor. Its successful exit also checks
# that it reaped the protected runtime and propagated its exit status.
''')
        self.assertTrue(data["protected"])
        self.assertTrue(data["peer_bound"])

    def test_same_uid_cannot_read_write_or_duplicate_protected_runtime_state(self):
        source = '''
import ctypes, json, os, sys
from noca_agent.mcp_relay_identity import protect_process, RuntimeIdentity
from noca_agent.mcp_runtime_io import RuntimeIO
protect_process()
network = RuntimeIO()
try:
    network.install()
    identity = RuntimeIdentity("scope", "broker", peer_pid=network.pid)
    memory = ctypes.create_string_buffer(b"private signing process")
    reader, writer = os.pipe()
    print(json.dumps({"pid": os.getpid(), "address": ctypes.addressof(memory), "fd": writer}), flush=True)
    sys.stdin.readline()
    assert memory.value == b"private signing process"
finally:
    network.close()
'''
        process = subprocess.Popen([sys.executable, "-c", capability_free_source(source)], stdin=subprocess.PIPE,
                                   stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
        try:
            data = self.read_manifest(process)
            with without_effective_capabilities():
                self.assert_memory_access_denied(data)
            process.stdin.write("done\n")
            process.stdin.flush()
            self.assertEqual(process.wait(timeout=10), 0, process.stderr.read())
        finally:
            if process.poll() is None:
                process.kill()
                process.wait()
            process.stdin.close()
            process.stdout.close()
            process.stderr.close()

    def assert_memory_access_denied(self, data):
        for path in (f'/proc/{data["pid"]}/mem', f'/proc/{data["pid"]}/fd/{data["fd"]}'):
            with self.assertRaises(PermissionError):
                descriptor = os.open(path, os.O_RDWR | os.O_NONBLOCK)
                os.close(descriptor)
        class IOVec(ctypes.Structure):
            _fields_ = [("base", ctypes.c_void_p), ("length", ctypes.c_size_t)]
        library = ctypes.CDLL(None, use_errno=True)
        buffer = ctypes.create_string_buffer(24)
        local = IOVec(ctypes.addressof(buffer), 24)
        remote = IOVec(data["address"], 24)
        for name in ("process_vm_readv", "process_vm_writev"):
            result = getattr(library, name)(data["pid"], ctypes.byref(local), 1, ctypes.byref(remote), 1, 0)
            self.assertEqual(result, -1)
            self.assertIn(ctypes.get_errno(), (errno.EPERM, errno.EACCES))
        self.assertEqual(library.ptrace(16, data["pid"], 0, 0), -1)  # PTRACE_ATTACH
        self.assertIn(ctypes.get_errno(), (errno.EPERM, errno.EACCES))

    def test_closed_helper_channel_fails_closed(self):
        self.assertTrue(self.run_python('''
import json, socket
from noca_agent.mcp_runtime_io import RuntimeIO
from noca_agent.mcp_relay_protocol import RelayError
network = RuntimeIO()
try:
    network.install()
    network.channel.shutdown(socket.SHUT_RDWR)
    with socket.socket(socket.AF_UNIX) as stream:
        try:
            stream.connect("/missing")
            raise AssertionError("closed helper accepted")
        except RelayError as error:
            assert error.code == "mcp_relay_io_unavailable"
    print(json.dumps(True))
finally:
    network.close()
'''))
