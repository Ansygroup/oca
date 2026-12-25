import sys

import pytest

from app.audit import redact


@pytest.mark.parametrize('depth', [sys.getrecursionlimit() + 100, 10000])
def test_deep_json_is_omitted_without_exposing_unconfigured_secrets(depth):
    payload = '[' * depth + '{"password":"private-password","encrypted_content":"private-content"}' + ']' * depth
    assert redact(payload) == '[nested JSON omitted]'


@pytest.mark.parametrize('prefix', ['[', '{'])
def test_invalid_json_keeps_plain_string_redaction(prefix):
    payload = prefix + 'not JSON; known-secret Bearer unknown-token https://user:pass@example.com/path?token=unknown#fragment'
    assert redact(payload, ['known-secret']) == prefix + 'not JSON; [redacted] Bearer [redacted] https://example.com/path'
