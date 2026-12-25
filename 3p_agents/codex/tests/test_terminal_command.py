import json
from unittest.mock import patch
import pytest
from app.commands import terminal
from app.commands._common import ToolServiceHTTPError


def test_remote_failure_exits_nonzero_and_preserves_result(monkeypatch,capsys):
    monkeypatch.setattr('sys.argv',['noca-terminal','--json','run_command','--shell-command','exit 7'])
    with patch.object(terminal,'request',return_value={'success':False,'return_code':7,'output':'detail','error':'exit 7'}):
        with pytest.raises(SystemExit) as error: terminal.main()
    assert error.value.code == 1
    assert json.loads(capsys.readouterr().out)['result']['return_code']==7


def test_terminal_http_error_is_structured(monkeypatch,capsys):
    monkeypatch.setattr('sys.argv',['noca-terminal','--json','read_file','--path','/missing'])
    with patch.object(terminal,'request',side_effect=ToolServiceHTTPError(404,{'detail':'absent'})):
        with pytest.raises(SystemExit) as error: terminal.main()
    assert error.value.code == 1
    assert json.loads(capsys.readouterr().out)=={'status_code':404,'response':{'detail':'absent'}}
