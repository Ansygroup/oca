# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Computer Interaction response fixtures shared by agent integration tests."""

import base64
import hashlib

PNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+/X1sAAAAASUVORK5CYII="


def image_payload(disposition="inline"):
    raw = base64.b64decode(PNG)
    value = {"disposition": disposition, "media_type": "image/png",
             "decoded_bytes": len(raw), "sha256": hashlib.sha256(raw).hexdigest()}
    if disposition == "inline":
        value["base64"] = PNG
    else:
        value.update(artifact_id="artifact_test", kind="screenshot", expires_at="2026-09-23T20:00:00Z")
    return value


def screenshot(payload=None):
    return {"ok": True, "request_id": "request_test", "warnings": [],
            "data": {"state": {"header": {"state_id": "state_test", "lane": "visual"},
                               "geometry": {"image_width_px": 1, "image_height_px": 1},
                               "image": payload or image_payload()}}}


def action_result():
    return {"ok": True, "request_id": "request_test", "warnings": [], "data": {
        "transaction_id": "transaction_test", "base_state_id": "state_test",
        "results": [{"action": "click", "dispatched": True,
                     "execution": {"status": "dispatched"}}]}}


def type_action(text):
    return {"state_id": "state_test", "actions": [
        {"action": "type_text", "target": {"focused": True}, "text": text}]}
