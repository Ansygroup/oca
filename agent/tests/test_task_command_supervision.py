# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Process ownership regressions, also runnable inside OpenShell."""
import asyncio
import os
from pathlib import Path
import shlex
import shutil
import sys
import tempfile
import unittest
from unittest.mock import patch

from noca_agent.task_command import prepare_workspace, run_local_command


@unittest.skipUnless(sys.platform == 'linux', 'requires Linux subreaper')
class CommandSupervisionTests(unittest.IsolatedAsyncioTestCase):
    async def asyncSetUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.identity = Path(temporary.name) / 'task'
        self.root = prepare_workspace(self.identity)
        self.addCleanup(shutil.rmtree, self.root)
        mode = patch.dict(os.environ, {'OPENSHELL': 'true'})
        mode.start()
        self.addCleanup(mode.stop)

    def detached(self, *, wait=False):
        # A double-forked, detached child escapes both the original parent and
        # process group. It deliberately retains stdout/stderr.
        code = ("import os,time; p=os.fork(); "
                "os._exit(0) if p else None; os.setsid(); "
                "p=os.fork(); os._exit(0) if p else None; "
                "open('child.pid','w').write(str(os.getpid())); time.sleep(60)")
        command = shlex.quote(sys.executable) + ' -c ' + shlex.quote(code)
        # Keep the shell alive until the pid file is written, avoiding a race
        # between intended test setup and immediate post-command cleanup.
        command += '; while [ ! -s child.pid ]; do sleep 0.01; done'
        return command + ('; sleep 60' if wait else '')

    async def ready(self):
        for _ in range(300):
            path = self.root / 'child.pid'
            if path.exists() and path.read_text():
                return int(path.read_text())
            await asyncio.sleep(0.01)
        self.fail('child did not start')

    def assert_reaped(self, pid):
        self.assertFalse(Path(f'/proc/{pid}').exists(), f'child {pid} survived or was not reaped')

    async def test_success_reaps_detached_grandchild_and_closes_pipes(self):
        result = await run_local_command(self.identity, self.detached(), 10)
        self.assertEqual(result['return_code'], 0, result)
        self.assert_reaped(int((self.root / 'child.pid').read_text()))

    async def test_timeout_reaps_detached_grandchild(self):
        with self.assertRaises(TimeoutError):
            await run_local_command(self.identity, self.detached(wait=True), 1)
        self.assert_reaped(int((self.root / 'child.pid').read_text()))

    async def test_cancel_reaps_detached_grandchild_without_harming_another_command(self):
        other = asyncio.create_task(run_local_command(self.identity, 'sleep 1; echo unrelated', 10))
        running = asyncio.create_task(run_local_command(self.identity, self.detached(wait=True), 20))
        try:
            pid = await self.ready()
        finally:
            running.cancel()
            await asyncio.sleep(0)
            running.cancel()  # Repeated cancellation must still await cleanup.
            with self.assertRaises(asyncio.CancelledError):
                await running
        self.assert_reaped(pid)
        result = await other
        self.assertEqual(result['stdout'], 'unrelated\n')
        self.assertEqual(result['return_code'], 0)

    async def test_agent_exit_closes_control_pipe_and_cleans_descendants(self):
        # The separate caller exits abruptly, without Python finally blocks.
        code = ("import asyncio,os; from pathlib import Path; "
                "from noca_agent.task_command import run_local_command; "
                "async def main():\n"
                f"    asyncio.create_task(run_local_command(Path({str(self.identity)!r}), {self.detached(wait=True)!r}, 30))\n"
                f"    while not Path({str(self.root / 'child.pid')!r}).exists(): await asyncio.sleep(.01)\n"
                "    os._exit(0)\n"
                "asyncio.run(main())")
        code = code.replace('; async def', '\nasync def')
        caller = await asyncio.create_subprocess_exec(sys.executable, '-c', code,
                    stdout=asyncio.subprocess.DEVNULL, stderr=asyncio.subprocess.PIPE)
        _, stderr = await asyncio.wait_for(caller.communicate(), 10)
        self.assertEqual(caller.returncode, 0, stderr)
        pid = await self.ready()
        for _ in range(300):
            if not Path(f'/proc/{pid}').exists():
                break
            await asyncio.sleep(.01)
        self.assert_reaped(pid)
