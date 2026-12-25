# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Independent file scorer; inputs come from public noca task commands."""
import argparse
import json
import os
from pathlib import Path
import time


def wait_for_exit(events, timeout=30):
    pids = {event['data']['pid'] for event in events.get('events', [])
            if event.get('kind') == 'runner_acquired'}
    if not pids or any(type(pid) is not int or pid <= 0 for pid in pids):
        raise RuntimeError('No valid native runner PID in task events')
    deadline = time.monotonic() + timeout
    while pids and time.monotonic() < deadline:
        for pid in list(pids):
            try:
                os.kill(pid, 0)
            except ProcessLookupError:
                pids.remove(pid)
        if pids:
            time.sleep(0.2)
    if pids:
        raise RuntimeError('Agent process has not exited')


def score(fixture, task):
    filename = fixture['filename']
    if Path(filename).name != filename:
        raise ValueError('Proof filename must be a basename')
    observations = [obs for step in task.get('steps', []) for obs in step.get('observations', [])]
    commands = [obs for obs in observations
                if obs.get('tool') in ('task_command', 'local_command')
                and obs.get('result', {}).get('return_code') == 0]
    paths = [Path(obs['result']['cwd']) / filename for obs in commands if obs['result'].get('cwd')]
    checks = {
        'native_task_succeeded': task.get('state') == 'completed' and task.get('status') == 'succeeded',
        'model_called': task.get('used_requests', 0) > 0,
        'bash_succeeded': bool(commands),
        'file_exists': any(path.is_file() for path in paths),
        'exact_content': any(path.is_file() and path.read_bytes() == fixture['expected_content'].encode()
                             for path in paths),
    }
    return {'passed': all(checks.values()), 'checks': checks,
            'paths': [str(path) for path in paths], 'task': task}


if __name__ == '__main__':
    parser = argparse.ArgumentParser()
    for field in ('input', 'result', 'events'):
        parser.add_argument('--' + field, required=True)
    args = parser.parse_args()
    wait_for_exit(json.loads(Path(args.events).read_text()))
    result = score(json.loads(Path(args.input).read_text()), json.loads(Path(args.result).read_text()))
    result['checks']['agent_process_exited'] = True
    print(json.dumps(result, indent=2))
    raise SystemExit(0 if result['passed'] else 1)
