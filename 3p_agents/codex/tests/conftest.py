"""Keep unit tests independent of any enclosing live harness task."""

import pytest


@pytest.fixture(autouse=True)
def isolate_task_channel(monkeypatch):
    # Tests needing a channel install their own socket or mock. Never send
    # mocked service events or browser session changes to a real task owner.
    for name in ("OCA_TASK_SOCKET", "OCA_TASK_ID", "OCA_AGENT_STATE_DIR"):
        monkeypatch.delenv(name, raising=False)
