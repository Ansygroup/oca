"""Control races use real Store transactions; no model needed to force timings."""
import asyncio
import json

import pytest
from noca_agent.planner import Plan
from noca_agent.config import ModelSettings
from noca_agent.store import Store, StoreError
from app.config import config
from app.runtime import Runtime
from test_shared_store import fake_runner, succeed


@pytest.fixture(autouse=True)
def environment(monkeypatch, tmp_path):
    monkeypatch.setenv('NOCA_WORKSPACE_ROOT', str(tmp_path / 'workspace'))
    monkeypatch.setattr(config, 'models', {'default': ModelSettings(model='test', base_url='https://example.test/v1')})


def test_native_plan_is_delivered_on_first_execution(tmp_path, monkeypatch):
    runtime = Runtime('plan', tmp_path, 'Verify receipts', mode='parallel')
    async def check(r):
        context = json.loads(r.prompt()[1]['content'])
        plan = Plan.model_validate(context['plan'])
        assert context['mode'] == 'parallel'
        assert plan.requirements == ['Verify receipts']
        assert plan.steps[0].description == 'Verify receipts'
        assert plan.steps[0].dependencies == []
        assert plan.steps[0].reuse is False
        await succeed(r)
    fake_runner(monkeypatch, runtime, check)
    result = asyncio.run(runtime.run())
    assert Plan.model_validate(result['plan']).model_dump() == result['plan']


def test_answer_before_process_exit_is_delivered(tmp_path, monkeypatch):
    runtime = Runtime('early-answer', tmp_path, 'Ask')
    launches = []
    async def execute(r):
        launches.append(r.run_id)
        if len(launches) == 1:
            r.handle('feedback', {'request_id': 'color', 'question': 'Color?'})
            Store(tmp_path).respond(r.task_id, 'color', {'answer': 'blue'})
            assert r.controls()[0]['status'] == 'answered'
        else:
            context = json.loads(r.prompt()[1]['content'])
            assert context['requests'][0]['response'] == {'answer': 'blue'}
            assert context['requests'][0]['status'] == 'consumed'
            await succeed(r)
    fake_runner(monkeypatch, runtime, execute)
    assert asyncio.run(runtime.run())['status'] == 'succeeded'
    assert len(launches) == len(set(launches)) == 2


@pytest.mark.parametrize('answer_first', [False, True])
def test_replan_supersedes_feedback_and_pause_before_prompt(tmp_path, monkeypatch, answer_first):
    runtime = Runtime('supersede', tmp_path, 'Work')
    launches = []
    async def execute(r):
        launches.append(r.run_id)
        if len(launches) == 1:
            r.handle('feedback', {'request_id': 'question', 'question': 'Old question?'})
            if answer_first:
                Store(tmp_path).respond(r.task_id, 'question', {'answer': 'old answer'})
            Store(tmp_path).queue_control(r.task_id, 'pause', 'pause')
            Store(tmp_path).queue_control(r.task_id, 'correction', 'replan', {'message': 'New objective'})
        else:
            context = json.loads(r.prompt()[1]['content'])
            assert [r['id'] for r in context['requests']] == ['correction']
            assert Plan.model_validate(context['plan']).requirements == ['Work', 'New objective']
            await succeed(r)
    fake_runner(monkeypatch, runtime, execute)
    result = asyncio.run(runtime.run())
    assert result['status'] == 'succeeded'
    assert {r['id']: r['status'] for r in result['requests']} == {
        'question': 'superseded', 'pause': 'superseded', 'correction': 'applied'}


@pytest.mark.parametrize('control', ['pause', 'stop', 'replan', 'input', 'answer'])
@pytest.mark.parametrize('successful_exit', [False, True])
def test_control_arriving_at_final_commit(tmp_path, monkeypatch, control, successful_exit):
    runtime = Runtime('race', tmp_path, 'Work')
    original = Store.save_progress
    injected = False
    launches = 0
    def save(store, task_id, token, **kwargs):
        nonlocal injected
        if kwargs.get('reason') == 'codex_finished' and not injected:
            injected = True
            if control in ('input', 'answer'):
                store.request_input(task_id, token, 'question', {'question': 'Continue?'})
                if control == 'answer':
                    Store(tmp_path).respond(task_id, 'question', {'answer': 'yes'})
            else:
                Store(tmp_path).queue_control(task_id, 'control', control,
                    {'message': 'Check again'} if control == 'replan' else None)
        return original(store, task_id, token, **kwargs)
    async def execute(r):
        nonlocal launches
        launches += 1
        if successful_exit or launches > 1:
            await succeed(r)
    monkeypatch.setattr(Store, 'save_progress', save)
    fake_runner(monkeypatch, runtime, execute)
    result = asyncio.run(runtime.run())
    assert injected
    assert result['status'] == {'pause': 'paused', 'stop': 'stopped', 'replan': 'succeeded',
                                'input': 'awaiting_input', 'answer': 'succeeded'}[control]
    assert launches == (2 if control in ('replan', 'answer') else 1)


def test_stop_wins_over_other_controls(tmp_path, monkeypatch):
    runtime = Runtime('stop', tmp_path, 'Work')
    async def execute(r):
        r.handle('feedback', {'request_id': 'q', 'question': 'Continue?'})
        for kind in ('pause', 'replan', 'stop'):
            Store(tmp_path).queue_control(r.task_id, kind, kind,
                {'message': 'Correction'} if kind == 'replan' else None)
        await succeed(r)
    fake_runner(monkeypatch, runtime, execute)
    result = asyncio.run(runtime.run())
    assert result['status'] == 'stopped'
    assert {r['id']: r['status'] for r in result['requests']} == {
        'q': 'superseded', 'pause': 'superseded', 'replan': 'superseded', 'stop': 'applied'}
    with pytest.raises(StoreError, match='terminal_task'):
        asyncio.run(Runtime('stop', tmp_path).run())


@pytest.mark.parametrize('reason', ['pending_input', 'human_input', 'control'])
@pytest.mark.parametrize('commit_started', [False, True])
def test_stop_arriving_at_input_or_pause_commit(tmp_path, monkeypatch, reason, commit_started):
    task_id = 'stop-at-commit'
    runtime = Runtime(task_id, tmp_path, 'Work')
    if reason == 'pending_input':
        store = Store(tmp_path, create=True)
        with store.runner(task_id, new_task=('Work', 'sequential')) as token:
            store.request_input(task_id, token, 'question', {'question': 'Continue?'})
            store.save_progress(task_id, token, expected_revision=store.read_task(task_id)['revision'],
                                status='awaiting_input', reason='setup')
        runtime = Runtime(task_id, tmp_path)
    injected = False
    launches = 0

    def inject(kwargs):
        nonlocal injected
        if kwargs.get('reason') == reason and not injected:
            injected = True
            Store(tmp_path).queue_control(task_id, 'stop', 'stop')

    original_commit = Store.save_progress
    original_save = runtime.save

    def commit(store, task_id, token, **kwargs):
        if commit_started:
            inject(kwargs)
        return original_commit(store, task_id, token, **kwargs)

    def save(**kwargs):
        if not commit_started:
            inject(kwargs)
        return original_save(**kwargs)

    async def execute(r):
        nonlocal launches
        launches += 1
        if reason == 'control':
            Store(tmp_path).queue_control(task_id, 'pause', 'pause')
        else:
            r.handle('feedback', {'request_id': 'question', 'question': 'Continue?'})

    monkeypatch.setattr(Store, 'save_progress', commit)
    monkeypatch.setattr(runtime, 'save', save)
    fake_runner(monkeypatch, runtime, execute)
    result = asyncio.run(runtime.run())
    assert injected
    assert result['status'] == 'stopped'
    assert launches == (0 if reason == 'pending_input' else 1)
    assert {r['id']: r['status'] for r in result['requests']} == {
        'pause' if reason == 'control' else 'question': 'superseded', 'stop': 'applied'}


def test_reply_idempotence_and_rejection(tmp_path, monkeypatch):
    runtime = Runtime('reply', tmp_path, 'Ask')
    async def ask(r):
        r.handle('feedback', {'request_id': 'q', 'question': 'Continue?'})
    fake_runner(monkeypatch, runtime, ask)
    assert asyncio.run(runtime.run())['status'] == 'awaiting_input'
    store = Store(tmp_path)
    with pytest.raises(StoreError, match='response_type_mismatch'):
        store.respond('reply', 'q', {'decision': 'approve'})
    with pytest.raises(StoreError, match='request_not_found'):
        store.respond('reply', 'missing', {'answer': 'yes'})
    first = store.respond('reply', 'q', {'answer': 'yes'})
    revision = store.read_task('reply')['revision']
    assert store.respond('reply', 'q', {'answer': 'yes'}) == first
    assert store.read_task('reply')['revision'] == revision
    with pytest.raises(StoreError, match='response_conflict'):
        store.respond('reply', 'q', {'answer': 'no'})


def test_replan_arriving_during_activation_is_in_first_prompt(tmp_path, monkeypatch):
    runtime = Runtime('activation', tmp_path, 'Work')
    async def pause(r):
        Store(tmp_path).queue_control(r.task_id, 'pause', 'pause')
    fake_runner(monkeypatch, runtime, pause)
    assert asyncio.run(runtime.run())['status'] == 'paused'
    runtime = Runtime('activation', tmp_path)
    original = Store.save_progress
    injected = False
    def save(store, task_id, token, **kwargs):
        nonlocal injected
        if kwargs.get('reason') == 'codex_started' and not injected:
            injected = True
            Store(tmp_path).queue_control(task_id, 'correction', 'replan', {'message':'Use the new receipt'})
        return original(store, task_id, token, **kwargs)
    async def execute(r):
        context = json.loads(r.prompt()[1]['content'])
        assert Plan.model_validate(context['plan']).requirements == ['Work', 'Use the new receipt']
        assert context['requests'][0]['status'] == 'applied'
        await succeed(r)
    monkeypatch.setattr(Store, 'save_progress', save)
    fake_runner(monkeypatch, runtime, execute)
    assert asyncio.run(runtime.run())['status'] == 'succeeded'
