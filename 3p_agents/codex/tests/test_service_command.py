import json
from unittest.mock import Mock

import pytest

from app.commands import service


def test_current_schema_path_parameters_and_json(monkeypatch, capsys):
    mock = Mock(side_effect=[{'paths': {'/operation/{operation_id}': {'get': {}}}}, {'status': 'done'}])
    monkeypatch.setattr(service, 'request', mock)
    monkeypatch.setattr('sys.argv', ['noca-service', '--service', 'terminal', '--method', 'GET', '--path', '/operation/owned-id'])
    service.main()
    assert mock.call_args.args[1].endswith('/operation/owned-id')
    assert json.loads(capsys.readouterr().out)['body']['status'] == 'done'


def test_unadvertised_path_and_escape_rejected(monkeypatch):
    mock = Mock(return_value={'paths': {'/health': {'get': {}}}})
    monkeypatch.setattr(service, 'request', mock)
    for path in ['/not-advertised', '/../../admin', 'https://other.example']:
        monkeypatch.setattr('sys.argv', ['noca-service', '--service', 'computer', '--method', 'GET', '--path', path])
        with pytest.raises(SystemExit) as exc:
            service.main()
        assert exc.value.code == 2
    assert mock.call_count == 1  # Only schema discovery, no unadvertised request.


@pytest.mark.parametrize('result', [
    {"dispatched": False, "error": {"code": "visual_target_stale"}},
    {"dispatched": True, "verification": {"status": "failed"}},
])
def test_computer_refusal_has_nonzero_exit_even_with_http_200(monkeypatch, capsys, result):
    refusal = {"ok": True, "data": {"results": [result]}}
    monkeypatch.setattr(service, 'request', Mock(side_effect=[{'paths': {'/mouse/moveTo': {'post': {}}}}, refusal]))
    monkeypatch.setattr('sys.argv', ['noca-service', '--service', 'computer', '--method', 'POST', '--path', '/mouse/moveTo', '--json', '{}'])
    with pytest.raises(SystemExit) as exc:
        service.main()
    assert exc.value.code == 1
    assert json.loads(capsys.readouterr().out)['body'] == refusal
