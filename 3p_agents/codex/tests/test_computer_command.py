import json

import pytest

from app.commands import computer
from app.commands._common import ToolServiceHTTPError


def run(monkeypatch, capsys, argv, result=None):
    captured = {}
    def request(method, url, *, json_payload=None):
        captured.update(method=method, url=url, payload=json_payload)
        return result or {"ok": True, "data": {}}
    monkeypatch.setattr(computer, "request", request)
    monkeypatch.setattr(computer, "append_wrapper_event", lambda *a: None)
    monkeypatch.setattr("sys.argv", ["noca-computer", "--json", *argv])
    computer.main()
    captured["output"] = json.loads(capsys.readouterr().out)
    return captured


def test_structured_snapshot(monkeypatch, capsys):
    body = {"scope": {"type": "root", "root_id": "root_example"}, "retain": True}
    result = run(monkeypatch, capsys, ["ax_snapshot", "--payload", json.dumps(body)])
    assert result["payload"] == body
    assert result["url"].endswith('/accessibility/snapshot')


def test_window_query_encoded(monkeypatch, capsys):
    result = run(monkeypatch, capsys, ["ax_windows", "--param", "query=Test & document"])
    assert result["url"].endswith('?query=Test+%26+document')
    assert result["payload"] is None


def test_action_payload_file_and_output(monkeypatch, capsys, tmp_path):
    body = {"state_id": "state_test", "action": {"action": "focus", "target": {"ref": "@e1"}}}
    payload = tmp_path / 'payload.json'
    output = tmp_path / 'result.json'
    payload.write_text(json.dumps(body))
    result = run(monkeypatch, capsys, ['ax_action', '--payload-file', str(payload), '--output', str(output)])
    assert result['payload'] == body
    assert json.loads(output.read_text())['ok']


@pytest.mark.parametrize('args', [
    ['ax_snapshot', '--payload', '[]'], ['ax_snapshot', '--payload', '{'],
    ['ax_windows', '--payload', '{}'], ['ax_snapshot', '--param', 'a=b'],
    ['ax_windows', '--param', 'broken'], ['ax_action', '--node-token', 'old'],
])
def test_invalid_arguments(monkeypatch, capsys, args):
    with pytest.raises(SystemExit) as exc:
        run(monkeypatch, capsys, args)
    assert exc.value.code == 2


def test_mutation_control(monkeypatch, capsys):
    monkeypatch.setattr(computer, 'control_preflight', lambda mutating: {'error': 'paused'} if mutating else None)
    with pytest.raises(SystemExit) as exc:
        run(monkeypatch, capsys, ['type', '--payload', '{}'])
    assert exc.value.code == 2
    capsys.readouterr()
    run(monkeypatch, capsys, ['ax_roots'])


def test_dispatch_failure_is_not_success(monkeypatch, capsys):
    with pytest.raises(SystemExit) as exc:
        run(monkeypatch, capsys, ['actions', '--payload', '{}'], {'ok': True, 'data': {'results': [{'dispatched': False}]}})
    assert exc.value.code == 1


def test_structured_error(monkeypatch, capsys):
    def request(*a, **kw):
        raise ToolServiceHTTPError(409, {'ok': False, 'error': {'code': 'state_stale'}})
    monkeypatch.setattr(computer, 'request', request)
    monkeypatch.setattr('sys.argv', ['noca-computer', '--json', 'ax_snapshot', '--payload', '{}'])
    with pytest.raises(SystemExit) as exc:
        computer.main()
    assert exc.value.code == 1
    assert json.loads(capsys.readouterr().out)['error']['response']['error']['code'] == 'state_stale'


def test_artifact_download(monkeypatch, capsys, tmp_path):
    output = tmp_path / 'image.png'
    captured = {}
    def request(method, url, **kwargs):
        captured.update(method=method, url=url, **kwargs)
        return b'\x89PNGtest'
    monkeypatch.setattr(computer, 'request', request)
    monkeypatch.setattr('sys.argv', ['noca-computer', '--json', 'artifact', '--artifact-id', 'artifact_test', '--output', str(output)])
    computer.main()
    assert output.read_bytes() == b'\x89PNGtest'
    assert captured['binary'] is True
    assert captured['url'].endswith('/artifacts/artifact_test')


def test_verification_failure_exits_nonzero(monkeypatch, capsys):
    with pytest.raises(SystemExit) as exc:
        run(monkeypatch, capsys, ['actions', '--payload', '{}'], {'ok': True, 'data': {'results': [{'dispatched': True, 'verification': {'status': 'failed'}}]}})
    assert exc.value.code == 1
