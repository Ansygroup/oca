"""Live credential consumers: real terminal service and router with an auth fixture.

The terminal command runs through the production agent client and service. The
inference upstream is an explicitly synthetic authenticated HTTP fixture.
"""
import asyncio
import hashlib
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
import os
from pathlib import Path
import socket
import ssl
import subprocess
import sys
import threading
import time
import urllib.error
import urllib.request

from check import CLI, command, put, run


def port():
    with socket.socket() as listener:
        listener.bind(("127.0.0.1", 0))
        return listener.getsockname()[1]


def request(url, data=None, token=None, context=None):
    headers = {"Content-Type": "application/json"}
    if token:
        headers["Authorization"] = "Bearer " + token
    req = urllib.request.Request(url, data=json.dumps(data).encode() if data is not None else None, headers=headers)
    try:
        with urllib.request.urlopen(req, context=context, timeout=5) as response:
            return response.status, json.load(response)
    except urllib.error.HTTPError as response:
        return response.code, json.load(response)


def wait_ready(url, token=None, context=None):
    for _ in range(100):
        try:
            if request(url, token=token, context=context)[0] == 200:
                return
        except (OSError, ValueError):
            pass
        time.sleep(.1)
    raise AssertionError("live consumer readiness failed")


def stop(process):
    process.terminate()
    try:
        process.wait(timeout=8)
    except subprocess.TimeoutExpired:
        process.kill(); process.wait()


def terminal(root, home):
    from noca_agent import credentials
    from noca_agent.clients import ServiceClients
    from noca_agent.config import load_settings
    runtime = Path(os.environ["XDG_RUNTIME_DIR"]) / "terminal-qualification"
    runtime.mkdir(mode=0o700)
    key, cert = runtime / "key.pem", runtime / "cert.pem"
    run(["openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-keyout", str(key),
         "-out", str(cert), "-subj", "/CN=localhost", "-addext", "subjectAltName=IP:127.0.0.1", "-days", "1"])
    key.chmod(0o600)
    key_ref = put(root, key.read_bytes(), family="service-tls", resource="qualification-terminal")
    token = "synthetic-real-terminal-authentication"
    token_ref = put(root, token.encode(), family="service", resource="qualification-terminal")
    verifiers = home / "terminal-verifiers"
    verifiers.write_text("sha256:" + hashlib.sha256(token.encode()).hexdigest() + "\n")
    verifiers.chmod(0o600)
    endpoint = "https://127.0.0.1:" + str(port())
    config = home / "terminal-agent.toml"
    config.write_text('[services]\nterminal_use_url=' + json.dumps(endpoint) + '\nca_file=' + json.dumps(str(cert)) + '\nauth_token_ref=' + json.dumps(token_ref) + '\n')
    config.chmod(0o600)
    environment = {**os.environ, "PYTHONPATH": "/work/services", "NOCA_SERVICE_AUTH_TOKEN_FILE": str(verifiers),
                   "NOCA_SERVICE_CREDENTIAL_FORMAT": "sha256-v1", "NOCA_SERVICE_AUTH_PUBLIC_DOCS": "false"}
    arguments = [sys.executable, "-m", "uvicorn", "main:app", "--app-dir", "/work/services/terminal_use", "--host", "127.0.0.1", "--port", endpoint.rsplit(":", 1)[1], "--ssl-keyfile", str(key), "--ssl-certfile", str(cert)]
    context = ssl.create_default_context(cafile=cert)
    log = Path("/evidence/live-terminal-service.log").open("wb")
    process = subprocess.Popen(arguments, env=environment, stdout=log, stderr=log)
    try:
        wait_ready(endpoint + "/health", token, context)
        assert request(endpoint + "/health", token="wrong", context=context)[0] == 403

        async def execute():
            settings = load_settings(config)
            async with ServiceClients(settings) as client:
                result = await client.terminal("run", shell_command="printf credential-live-command-proof", timeout=10)
                assert result["return_code"] == 0 and "credential-live-command-proof" in result["output"]
        asyncio.run(execute())
        stop(process)
        key.unlink()
        key.write_bytes(credentials.read(key_ref)); key.chmod(0o600)
        process = subprocess.Popen(arguments, env=environment, stdout=log, stderr=log)
        wait_ready(endpoint + "/health", token, context)
        asyncio.run(execute())
        assert token not in config.read_text() and token not in verifiers.read_text()
    finally:
        stop(process); log.close()
    return "passed: production agent client, vault reference, TLS trust, real terminal command, denied token, restart"


def router(root, home):
    state = {"token": "synthetic-router-key-generation-one", "calls": 0}
    class Upstream(BaseHTTPRequestHandler):
        def do_POST(self):
            if self.headers.get("Authorization") != "Bearer " + state["token"]:
                self.send_response(403); self.end_headers(); self.wfile.write(b'{}'); return
            state["calls"] += 1
            self.send_response(200); self.send_header("Content-Type", "application/json"); self.end_headers()
            self.wfile.write(b'{"id":"credential-live-router-proof","choices":[{"message":{"role":"assistant","content":"authenticated"}}]}')
        def log_message(self, *args): pass
    upstream = ThreadingHTTPServer(("127.0.0.1", 0), Upstream)
    threading.Thread(target=upstream.serve_forever, daemon=True).start()
    reference = put(root, state["token"].encode())
    config = home / "router.yaml"
    # Each qualification run has its own container network namespace. Match the
    # fixed inference endpoint required by the production router.
    listen = "127.0.0.1:8090"
    def write(reference):
        text = f'listen: {listen}\nproviders:\n  fixture:\n    type: openai\n    base_url: http://127.0.0.1:{upstream.server_port}\n    api_key_ref: {reference}\nroutes:\n  qualification:\n    provider: fixture\n    model: synthetic-model\n    timeout: 10\n'
        temp = config.with_suffix(".new"); temp.write_text(text); temp.chmod(0o600); temp.replace(config)
    write(reference)
    log = Path("/evidence/live-router.log").open("wb")
    process = subprocess.Popen([CLI, "_router-serve", "--router-config", str(config)], stdout=log, stderr=log)
    url = "http://" + listen
    payload = {"model": "qualification", "messages": [{"role": "user", "content": "synthetic qualification"}]}
    try:
        wait_ready(url + "/health")
        assert request(url + "/v1/chat/completions", payload)[0] == 200
        state["token"] = "synthetic-router-key-generation-two"
        rotated = put(root, state["token"].encode())
        write(rotated)
        for _ in range(100):
            if request(url + "/v1/chat/completions", payload)[0] == 200: break
            time.sleep(.1)
        else: raise AssertionError("router reference generation did not reload")
        # A broken new snapshot leaves the last verified configuration in use.
        invalid = put(root, b"synthetic-retired-before-reload")
        command(root, "delete", invalid)
        write(invalid)
        for _ in range(100):
            if request(url + "/health")[0] == 503: break
            time.sleep(.1)
        else: raise AssertionError("router did not report credential reload failure")
        assert request(url + "/v1/chat/completions", payload)[0] == 200
        write(rotated); wait_ready(url + "/health")
        stop(process)
        process = subprocess.Popen([CLI, "_router-serve", "--router-config", str(config)], stdout=log, stderr=log)
        wait_ready(url + "/health")
        assert request(url + "/v1/chat/completions", payload)[0] == 200
        assert state["calls"] >= 4 and state["token"] not in config.read_text()
    finally:
        stop(process); log.close(); upstream.shutdown(); upstream.server_close()
    return "passed: real router and vault, authenticated synthetic upstream, rotation reload, failed-reload retention, restart"


def main(root, home):
    # The Go host MCP client must resolve saved credentials directly, without
    # launching a host agent or requiring a credential bridge on PATH.
    marker = "synthetic-cli-companion-proof"
    reference = put(root, marker.encode(), family="mcp", resource="host-companion-proof")
    fixture = home / "credential_mcp.py"
    fixture.write_text('import os,traceback\nfrom pathlib import Path\ntry:\n from mcp.server import MCPServer\n assert os.environ["CREDENTIAL_PROOF"] == "synthetic-cli-companion-proof"\n s=MCPServer("credential-proof")\n @s.tool()\n def proof() -> str: return "ready"\n s.run()\nexcept BaseException:\n Path("/evidence/live-companion-fixture.log").write_text(traceback.format_exc())\n raise\n')
    registry = home / "credential-mcp.json"
    registry.write_text(json.dumps({"servers": {"proof": {"command": sys.executable, "args": [str(fixture)], "env_ref": {"CREDENTIAL_PROOF": reference}}}}))
    registry.chmod(0o600)
    environment = dict(os.environ); environment.pop("NOCA_CREDENTIAL_COMMAND", None)
    checked = run([CLI, "mcp", "--registry", str(registry), "check", "proof"], env=environment)
    assert json.loads(checked)["tool_count"] == 1
    results = {"terminal_service": terminal(root, home), "router": router(root, home),
               "cli_native_mcp": "passed: real Go CLI, private reference resolution, real stdio MCP catalog without a host agent"}
    Path("/evidence/live-consumer-results.json").write_text(json.dumps(results, indent=2) + "\n")
    print(json.dumps(results))
