from __future__ import annotations

import argparse
import json
import os
import sys
from urllib.parse import urlsplit, parse_qsl
from uuid import uuid4
from typing import Any, Dict, Optional

import httpx

from app.config import config
from app.task_channel import call as task_call


class ToolServiceHTTPError(RuntimeError):
    """Structured HTTP failure returned by a tool service."""

    def __init__(self, status_code: int, payload: Any):
        self.status_code = status_code
        self.payload = payload
        super().__init__(f"tool service returned HTTP {status_code}")

    def as_payload(self) -> Dict[str, Any]:
        return {"status_code": self.status_code, "response": self.payload}


def task_store_from_env():
    return bool(os.environ.get("NOCA_TASK_SOCKET"))


def common_parser(description: str) -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(description=description)
    parser.add_argument("--json", action="store_true", dest="as_json")
    return parser


def emit_output(payload: Dict[str, Any], as_json: bool) -> None:
    if as_json:
        print(json.dumps(payload, indent=2, sort_keys=True))
        return
    if "error" in payload and payload["error"]:
        print(payload["error"], file=sys.stderr)
        return
    result = payload.get("result", payload)
    if isinstance(result, (dict, list)):
        print(json.dumps(result, indent=2, sort_keys=True))
    else:
        print(result)


def append_wrapper_event(operation: str, payload: Dict[str, Any]) -> None:
    if task_store_from_env():
        task_call("audit", {"event": operation, "source": "wrapper", **payload})


def write_summary_update(message: str, details=None) -> None:
    if task_store_from_env():
        task_call("summary", {"message": message, "details": details or {}})


def check_control_state():
    if task_store_from_env():
        return task_call("control")
    return {"pause_requested": False, "stop_requested": False, "pending_injections": 0}


def control_preflight(mutating: bool) -> Optional[Dict[str, Any]]:
    if not mutating:
        return None
    state = check_control_state()
    if state["stop_requested"] or state["pause_requested"]:
        return {"error": "A pause or stop request is pending; checkpoint and exit the run cleanly.", "control": state}
    return None


def request(method: str, url: str, *, json_payload: Optional[Dict[str, Any]] = None, binary: bool = False) -> Dict[str, Any] | bytes:
    timeout = httpx.Timeout(config.http.timeout_seconds, connect=min(config.http.timeout_seconds, 30))
    headers = config.services.auth_headers
    # A timeout may follow a successful dispatch. Never replay mutations blindly.
    verify = config.services.tls_context
    client_request_id = uuid4().hex
    def audit(status_code, response=None, error=None, *, event="service_request"):
        from app.audit import record
        service = next((name for name, base in (
            ("computer", config.services.computer_use_url),
            ("browser", config.services.browser_url),
            ("terminal", config.services.terminal_use_url)) if url.startswith(base + "/")), "")
        record(event, {
            "client_request_id": client_request_id, "request": json_payload, "query": dict(parse_qsl(urlsplit(url).query)), "response": response, "error": error,
        }, source="service", run_id=os.environ.get("NOCA_RUN_ID", ""), service=service,
            method=method.upper(), path=urlsplit(url).path, status_code=status_code)

    audit(None, event="service_request_started")
    try:
        with httpx.Client(timeout=timeout, verify=verify) as client:
            response = client.request(method, url, json=json_payload, headers=headers)
            status_code = response.status_code
            if isinstance(status_code, int) and 400 <= status_code:
                try:
                    payload: Any = response.json()
                except ValueError:
                    payload = {"detail": response.text}
                audit(status_code, response=payload)
                raise ToolServiceHTTPError(status_code, payload)
            response.raise_for_status()
            payload = response.content if binary else response.json()
            audit(status_code, response=payload)
            return payload
    except httpx.RequestError as exc:
        audit(None, error=str(exc))
        raise RuntimeError(str(exc)) from exc


def computer_response_failed(result: dict) -> bool:
    """Computer dispatch refusals are failures even when transport is HTTP 200."""
    data = result.get("data", {})
    failed_states = {"failed", "inconclusive", "cancelled"}
    return result.get("ok") is False or any(
        item.get("error") or item.get("dispatched") is False
        or item.get("verification", {}).get("status") in failed_states
        for item in data.get("results", [])
    ) or data.get("batch_verification", {}).get("status") in failed_states
