"""Exercise a running HTTPS service; --desktop-input uses a disposable GTK window.

Run on the Linux desktop host with DISPLAY, XAUTHORITY and the session D-Bus
address set. Authentication is read from a file and is never printed.
"""

from __future__ import annotations

import argparse
import base64
import hashlib
import json
import os
from pathlib import Path
import ssl
import subprocess
import tempfile
import time
import urllib.error
import urllib.request
import urllib.parse
import uuid


FIXTURE = r'''
import gi, json, sys
gi.require_version("Gtk", "3.0")
from gi.repository import Gtk, GLib
from pathlib import Path
output = Path(sys.argv[1])
window = Gtk.Window(title=sys.argv[2])
window.set_default_size(600, 300)
window.move(100, 100)
text = Gtk.TextView()
window.add(text)
window.connect("destroy", Gtk.main_quit)
window.show_all()
text.grab_focus()
def report():
    buf = text.get_buffer()
    output.write_text(json.dumps({"text": buf.get_text(*buf.get_bounds(), True)}))
    return True
GLib.timeout_add(100, report)
Gtk.main()
'''


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--url", default="https://127.0.0.1:8000")
    parser.add_argument("--token-file", type=Path, required=True)
    parser.add_argument("--ca-file", type=Path, required=True)
    parser.add_argument("--desktop-input", action="store_true")
    args = parser.parse_args()
    token = args.token_file.read_text().splitlines()[0].split("\t")[0].strip()
    opener = urllib.request.build_opener(
        urllib.request.ProxyHandler({}),
        urllib.request.HTTPSHandler(context=ssl.create_default_context(cafile=str(args.ca_file))),
    )

    def request(path, body=None, *, authenticated=True, expected=200):
        headers = {"Authorization": f"Bearer {token}"} if authenticated else {}
        if body is not None:
            headers["Content-Type"] = "application/json"
        req = urllib.request.Request(
            args.url.rstrip("/") + path,
            data=None if body is None else json.dumps(body).encode(),
            headers=headers,
        )
        try:
            response = opener.open(req, timeout=35)
        except urllib.error.HTTPError as exc:
            response = exc
        with response:
            data = response.read()
            assert response.status == expected, (path, response.status, data[:2000])
            if response.headers.get("Content-Type", "").startswith("image/"):
                return data
            document = json.loads(data)
            if expected == 200 and path != "/openapi.json":
                assert document.get("ok"), (path, document)
            return document

    request("/health/live", authenticated=False, expected=401)
    request("/health/live")
    ready = request("/health/ready")["data"]
    assert ready["ready"], ready
    schema = request("/openapi.json")
    assert schema["info"]["title"] == "Computer Interaction API"
    assert "/actions" in schema["paths"] and "/accessibility/snapshot" in schema["paths"]
    for path in ("/screenshot/screen", "/screenshot/capabilities", "/accessibility/capabilities",
                 "/accessibility/roots", "/debug/inputConfig", "/debug/validKeys"):
        request(path)

    def capture(root_id=None):
        query = "" if root_id is None else "?" + urllib.parse.urlencode({"root_id": root_id})
        state = request("/screenshot/" + query)["data"]["state"]
        image = state["image"]
        if image["disposition"] == "inline":
            payload = base64.b64decode(image["base64"], validate=True)
        else:
            payload = request("/artifacts/" + image["artifact_id"])
        assert payload.startswith(b"\x89PNG\r\n\x1a\n")
        assert hashlib.sha256(payload).hexdigest() == image["sha256"]
        return state["header"]["state_id"]

    capture()
    request("/keyboard/type", {"text": "invalid-without-state"}, expected=422)
    print("PASS: verified TLS, authentication, readiness, OpenAPI, diagnostics, roots, PNG and validation", flush=True)
    if not args.desktop_input:
        return

    with tempfile.TemporaryDirectory(prefix="interaction-smoke-") as directory:
        output = Path(directory) / "fixture.json"
        title = "Computer Interaction Smoke " + uuid.uuid4().hex[:8]
        env = dict(os.environ, NO_AT_BRIDGE="0", GTK_MODULES="gail:atk-bridge")
        fixture = subprocess.Popen(["/usr/bin/python3", "-c", FIXTURE, str(output), title], env=env)
        try:
            deadline = time.monotonic() + 15
            while not output.exists() and time.monotonic() < deadline:
                assert fixture.poll() is None, "GTK fixture exited"
                time.sleep(0.1)
            assert output.exists(), "GTK fixture did not start"
            window = subprocess.check_output(["xdotool", "search", "--name", title], text=True).splitlines()[-1]
            subprocess.run(["xdotool", "windowactivate", "--sync", window], check=True)
            geometry = dict(line.split("=", 1) for line in subprocess.check_output(
                ["xdotool", "getwindowgeometry", "--shell", window], text=True).splitlines())

            def action(path, body):
                data = request(path, body)["data"]
                assert all(item["dispatched"] and "error" not in item for item in data["results"]), data
                return data

            action("/mouse/click", {
                "state_id": capture(),
                "target": {"point": {"space": "desktop_px", "x": int(geometry["X"]) + 100, "y": int(geometry["Y"]) + 100}},
            })
            semantic = request("/accessibility/snapshot", {"scope": {"type": "active_window"}})
            assert semantic["data"]["retained"], semantic
            roots = request("/accessibility/windows?" + urllib.parse.urlencode({"query": title}))["data"]["roots"]
            root_id = next(root["root_id"] for root in roots if "visual_observe" in root["capabilities"])
            body = {"state_id": capture(root_id), "target": {"focused": True},
                    "text": "Computer Interaction VM smoke passed", "idempotency_key": uuid.uuid4().hex}
            first = action("/keyboard/type", body)
            second = action("/keyboard/type", body)
            assert second["replayed_result"] and first["transaction_id"] == second["transaction_id"]
            deadline = time.monotonic() + 5
            observed = None
            while time.monotonic() < deadline:
                try:
                    observed = json.loads(output.read_text())["text"]
                except json.JSONDecodeError:
                    continue
                if observed == body["text"]:
                    break
                time.sleep(0.1)
            assert observed == body["text"], repr(observed)
            action("/keyboard/hotkey", {"state_id": capture(root_id), "target": {"focused": True}, "keys": ["ctrl", "a"]})
            action("/keyboard/keyPress", {"state_id": capture(root_id), "target": {"focused": True}, "key": "backspace"})
            time.sleep(0.3)
            assert json.loads(output.read_text())["text"] == ""
            print("PASS: live mouse click, AT-SPI snapshot, keyboard text, idempotent replay, hotkey and key press", flush=True)
        finally:
            fixture.terminate()
            fixture.wait(timeout=10)


if __name__ == "__main__":
    main()
