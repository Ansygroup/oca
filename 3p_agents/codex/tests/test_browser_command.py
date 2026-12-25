import json

import pytest

from app.commands import browser


def test_init_session_persists_default_session_id(tmp_path, monkeypatch, capsys):
    monkeypatch.setenv("NOCA_TASK_SOCKET", "/test-socket")
    session = {}
    def channel(operation, payload=None):
        if operation == "browser_session": return session.get("session_id")
        if operation == "set_browser_session": session.update(payload)
        return {"pause_requested": False, "stop_requested": False}
    monkeypatch.setattr(browser, "task_call", channel)
    monkeypatch.setattr(browser, "control_preflight", lambda _: None)
    monkeypatch.setattr(browser, "append_wrapper_event", lambda *args: None)
    monkeypatch.setattr("sys.argv", ["noca-browser", "--json", "init_session"])

    def fake_request(method, url, *, json_payload=None):
        assert method == "POST"
        assert url.endswith("/session/initiate")
        assert "session_id" not in json_payload
        return {"session_id": "session-123"}

    monkeypatch.setattr(browser, "request", fake_request)

    browser.main()

    assert session == {"session_id": "session-123"}
    assert not list(tmp_path.glob("*.json"))
    assert json.loads(capsys.readouterr().out)["result"]["session_id"] == "session-123"


@pytest.mark.parametrize('persisted', [False, True])
def test_follow_up_browser_command_uses_session_id(monkeypatch, persisted):
    argv = ["noca-browser", "--json", "navigate", "--url", "https://example.test"]
    if persisted:
        monkeypatch.setenv("NOCA_TASK_SOCKET", "/test-socket")
        monkeypatch.setattr(browser, "task_call", lambda operation: "session-123")
        monkeypatch.setattr(browser, "control_preflight", lambda _: None)
        monkeypatch.setattr(browser, "append_wrapper_event", lambda *args: None)
    else:
        argv += ["--session-id", "session-123"]
    monkeypatch.setattr("sys.argv", argv)

    def fake_request(method, url, *, json_payload=None):
        assert method == "POST"
        assert url.endswith("/navigation/go_to_url")
        assert json_payload["session_id"] == "session-123"
        assert json_payload["url"] == "https://example.test"
        return {"result": "Navigated"}

    monkeypatch.setattr(browser, "request", fake_request)

    browser.main()


def test_dropdown_uses_current_schema_string_index(monkeypatch):
    monkeypatch.setattr("sys.argv", ["noca-browser", "select_dropdown", "--session-id", "owned", "--index", "4", "--option-index", "1"])
    def fake_request(method, url, *, json_payload=None):
        assert json_payload == {"session_id": "owned", "index": 4, "option_index": "1"}
        return {"result": "selected"}
    monkeypatch.setattr(browser, "request", fake_request)
    browser.main()
