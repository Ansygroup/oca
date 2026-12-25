"""Real OS processes exercise the shared task socket, proxy and cancellation."""
import asyncio
import json
import os
from pathlib import Path
import sys

import pytest
import psutil
from noca_agent.config import ModelSettings
from noca_agent.store import Store
from app.config import config
from app.runtime import Runtime


@pytest.fixture
def executable(tmp_path, monkeypatch):
    monkeypatch.setenv('NOCA_WORKSPACE_ROOT', str(tmp_path/'workspace'))
    monkeypatch.setenv('NOCA_PROVIDER_API_KEY', 'multiprocess-test-key')
    monkeypatch.setenv('NOCA_CODEX_HOME', str(tmp_path/'home'))
    # Import the checkout under test in children, even with a normal installation.
    monkeypatch.setenv('PYTHONPATH', str(Path(__file__).resolve().parents[1]))
    script = tmp_path/'codex-process-fixture'
    monkeypatch.setattr(config.codex, 'binary', str(script))
    def write(source):
        script.write_text('#!'+sys.executable+'\n'+source)
        script.chmod(0o700)
    return write


def test_parallel_processes_share_ipc_and_request_accounting(tmp_path, monkeypatch, executable):
    worker = tmp_path/'worker.py'
    worker.write_text('''
import json, os, sys, time, urllib.request
from app.task_channel import call
worker = sys.argv[1]
call('audit', {'event':'worker_started', 'worker':worker, 'pid':os.getpid()})
request = urllib.request.Request(sys.argv[2]+'/responses',
    data=json.dumps({'model':'fixture','input':worker}).encode(), headers={'Content-Type':'application/json'})
with urllib.request.urlopen(request) as response:
    assert response.status == 200
for i in range(20):
    call('audit', {'event':'parallel_record','worker':worker,'index':i,'text':'multiprocess-test-key'})
call('audit', {'event':'worker_finished','worker':worker})
''')
    executable(f'''
import subprocess, sys, json
from app.task_channel import call
sys.stdin.read()
endpoint = next(json.loads(a.split('=',1)[1]) for a in sys.argv if a.startswith('model_providers.noca_proxy.base_url='))
children = [subprocess.Popen([sys.executable, {str(worker)!r}, str(i), endpoint]) for i in range(4)]
assert all(p.wait() == 0 for p in children)
call('intent', {{'status':'success','message':'all four workers joined'}})
''')
    async def run():
        arrived = 0
        barrier = asyncio.Event()
        async def upstream(reader, writer):
            nonlocal arrived
            await reader.readuntil(b'\r\n\r\n')
            arrived += 1
            if arrived == 4:
                barrier.set()
            # All four model requests must overlap; sequential execution fails.
            await asyncio.wait_for(barrier.wait(), 15)
            body = json.dumps({'id':'fixture','usage':{'input_tokens':3,'output_tokens':2}}).encode()
            writer.write(b'HTTP/1.1 200 OK\r\nContent-Length: '+str(len(body)).encode()+b'\r\nConnection: close\r\n\r\n'+body)
            await writer.drain()
            writer.close()
        server = await asyncio.start_server(upstream, '127.0.0.1', 0)
        monkeypatch.setattr(config, 'models', {'default': ModelSettings(model='test', base_url=f'http://127.0.0.1:{server.sockets[0].getsockname()[1]}/v1')})
        async with server:
            return await asyncio.wait_for(Runtime('parallel', tmp_path/'state', 'Work', mode='parallel').run(), 30)
    result = asyncio.run(run())
    assert result['status'] == 'succeeded'
    assert result['used_requests'] == 4
    assert result['steps'][0]['usage']['input_tokens'] == 12
    assert result['steps'][0]['usage']['output_tokens'] == 8
    events = Store(tmp_path/'state').events('parallel', limit=1000)
    records = [e['data'] for e in events if e['kind']=='audit' and e['data']['event']=='parallel_record']
    assert len(records) == 80
    assert len({(r['worker'], r['index']) for r in records}) == 80
    assert all(r['text'] == '[redacted]' for r in records)
    assert len({e['seq'] for e in events}) == len(events)


@pytest.mark.parametrize('kind', ['pause', 'stop', 'replan'])
@pytest.mark.parametrize('detached', [False, True])
def test_control_settles_descendant_processes(tmp_path, monkeypatch, executable, kind, detached):
    monkeypatch.setattr(config, 'models', {'default': ModelSettings(model='test', base_url='https://example.test/v1')})
    monkeypatch.setattr(config.codex, 'graceful_shutdown_seconds', 0)
    worker = tmp_path/'worker.py'
    worker.write_text('''
import os, time
from app.task_channel import call
call('audit', {'event':'child_ready','pid':os.getpid()})
while True:
    time.sleep(.05)
''')
    executable(f'''
import json, subprocess, sys, time
from app.task_channel import call
prompt = sys.stdin.read()
if 'Finish after cancellation' in prompt:
    call('intent', {{'status':'success','message':'replan resumed'}})
else:
    children = [subprocess.Popen([sys.executable, {str(worker)!r}], start_new_session={detached!r}) for _ in range(3)]
    call('audit', {{'event':'leader_ready','pid':__import__('os').getpid()}})
    for p in children:
        p.wait()
''')
    root = tmp_path/'state'
    async def run():
        running = asyncio.create_task(Runtime('cancel', root, 'Work').run())
        try:
            # Emulated architectures can take longer to import the shared store.
            deadline = asyncio.get_running_loop().time() + 60
            while asyncio.get_running_loop().time() < deadline:
                if (root/'tasks.sqlite3').exists():
                    events = Store(root).events('cancel', limit=1000)
                    ready = [e for e in events if e['kind']=='audit' and e['data']['event']=='child_ready']
                    if len(ready) == 3:
                        break
                await asyncio.sleep(.05)
            else:
                pytest.fail('workers never became ready')
            # A second process must not steal the owner, even for another task.
            contender = await asyncio.create_subprocess_exec(sys.executable, '-c',
                'from noca_agent.store import Store, StoreError\nfrom pathlib import Path\n'
                'try:\n with Store(Path('+repr(str(root))+')).runner("other", new_task=("Work","parallel")): pass\n'
                'except StoreError as e:\n assert e.code == "runner_active"\n'
                'else: raise AssertionError("stole owner")')
            assert await contender.wait() == 0
            Store(root).queue_control('cancel', 'control', kind,
                {'message':'Finish after cancellation'} if kind == 'replan' else None)
            result = await asyncio.wait_for(running, 20)
            return result, ready
        finally:
            if not running.done():
                running.cancel()
                await asyncio.gather(running, return_exceptions=True)
    result, ready = asyncio.run(run())
    assert result['status'] == {'pause':'paused','stop':'stopped','replan':'succeeded'}[kind]
    # No descendant may keep emitting after the task has settled.
    for event in ready:
        pid = event['data']['pid']
        try:
            assert psutil.Process(pid).status() == psutil.STATUS_ZOMBIE
        except psutil.NoSuchProcess:
            pass
    assert [t['task_id'] for t in Store(root).list_tasks()] == ['cancel']
