"""Concurrent, redacted, cursor-queryable task audit records."""
from __future__ import annotations

import json
import os
import re
from datetime import datetime, timezone
from urllib.parse import urlsplit, urlunsplit


def redact(value, secrets=()):
    if isinstance(value, bytes):
        return {'binary_bytes': len(value)}
    if isinstance(value, dict):
        return {str(k): '[redacted]' if any(s in str(k).lower() for s in
                ('api_key', 'auth_token', 'password', 'authorization', 'cookie', 'encrypted_content'))
                or str(k).lower() in {'headers', 'token', 'screenshot', 'base64'}
                else redact(v, secrets) for k, v in value.items()}
    if isinstance(value, (list, tuple)):
        return [redact(v, secrets) for v in value]
    if isinstance(value, str):
        for secret in sorted(set(secrets), key=len, reverse=True):
            if secret:
                value = value.replace(secret, '[redacted]')
        if value.lstrip().startswith(('{', '[')):
            try:
                return json.dumps(redact(json.loads(value), secrets), ensure_ascii=False)
            except RecursionError:
                return '[nested JSON omitted]'
            except ValueError:
                pass
        value = re.sub(r'(?i)Bearer\s+[A-Za-z0-9._~+/-]+=*', 'Bearer [redacted]', value)
        value = re.sub(r'[A-Za-z0-9+/]{2000,}={0,2}', '[binary text omitted]', value)
        value = re.sub(r'data:image/[^\s"\']+', '[image omitted]', value)
        def safe_url(match):
            try:
                p = urlsplit(match.group())
                return urlunsplit((p.scheme, p.netloc.rsplit('@', 1)[-1], p.path, '', ''))
            except ValueError:
                return '[URL omitted]'
        return re.sub(r'https?://[^\s"\'<>]+', safe_url, value)
    return value


def configured_secrets():
    from app.config import config
    return [*[m.api_key.get_secret_value() for m in config.models.values() if m.api_key],
            config.services.auth_token.get_secret_value() if config.services.auth_token else "", *[v for k, v in os.environ.items()
            if any(word in k.upper() for word in ('API_KEY', 'AUTH_TOKEN', 'PASSWORD'))]]


# The owning process supplies this sink; subprocesses use private IPC instead.
_sink = None


def record(kind, payload, *, source='harness', run_id='', service='',
           method='', path='', status_code=None):
    """Submit a redacted native audit event to the owning runner."""
    from app.task_channel import call
    event = redact({"event": kind, "timestamp": datetime.now(timezone.utc).isoformat(),
        "source": source, "run_id": run_id, "service": service, "method": method,
        "path": path, "status_code": status_code, **payload, "pid": os.getpid()}, configured_secrets())
    if _sink is not None:
        return _sink(event)
    if os.environ.get("NOCA_TASK_SOCKET"):
        return call("audit", event)
    if os.environ.get("NOCA_TASK_ID"):
        raise RuntimeError("Task audit requires the active runner's IPC channel")
    # Unscoped discovery does not create task persistence.
    return None
