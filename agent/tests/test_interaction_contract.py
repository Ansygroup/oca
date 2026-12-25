# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Optional comparison against the actual service OpenAPI and golden actions.

Set NOCA_SERVICES_ROOT to the main-ax checkout and install jsonschema to run.
No service process or desktop is used.
"""

import json
import os
from pathlib import Path
import unittest

import httpx2
from pydantic import TypeAdapter, ValidationError

from noca_agent.interaction_models import Action
import test_interaction as fixtures


@unittest.skipUnless(os.environ.get("NOCA_SERVICES_ROOT"),
                     "set NOCA_SERVICES_ROOT for service contract comparison")
class ServiceContractTests(unittest.IsolatedAsyncioTestCase):
    asyncSetUp = fixtures.InteractionTests.asyncSetUp

    async def test_requests_validate_against_service_openapi(self):
        from jsonschema import Draft202012Validator

        root = Path(os.environ["NOCA_SERVICES_ROOT"])
        contract = root / "computer_interaction/tests/fixtures/contracts/v1"
        spec = json.loads((contract / "openapi.json").read_text())
        requests = []

        def service(request):
            operation = spec["paths"][request.url.path][request.method.lower()]
            if request.method == "POST":
                schema = operation["requestBody"]["content"]["application/json"]["schema"]
                validator = Draft202012Validator({**spec, **schema})
                validator.validate(json.loads(request.content))
            else:
                for param in operation.get("parameters", []):
                    if param["in"] == "query" and param["name"] in request.url.params:
                        value = request.url.params[param["name"]]
                        if param["schema"].get("type") == "integer":
                            value = int(value)
                        Draft202012Validator({**spec, **param["schema"]}).validate(value)
            requests.append(request)
            return httpx2.Response(200, json={"ok": True, "data": {}})

        from noca_agent.clients import ServiceClients
        async with ServiceClients(self.settings, transport=httpx2.MockTransport(service)) as clients:
            await clients.interaction.computer(root_id="root_test")
            await clients.interaction.computer("screen")
            await clients.interaction.computer("capabilities")
            for command in ("roots", "windows", "capabilities", "snapshot"):
                await clients.interaction.accessibility(command)
            for command in ("search", "expand", "inspect", "read_text"):
                await clients.interaction.accessibility(
                    command, state_id="state_test", ref="@e1", query="Save", fields=["value"])
            supported = set()
            for path in sorted((contract / "golden/manifest").glob("action-*.json")):
                example = json.loads(path.read_text())
                try:
                    action = TypeAdapter(Action).validate_python(example)
                except ValidationError:
                    continue  # Golden corpus also includes unexposed contract features.
                await clients.interaction.computer_action("state_test", [action])
                supported.add(action.action)
            exposed = set(TypeAdapter(Action).json_schema()["discriminator"]["mapping"])
            self.assertEqual(supported, exposed, "Every exposed action needs a service golden example")
            self.assertGreaterEqual(len(requests), 30)
