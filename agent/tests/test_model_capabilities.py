# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Provider capabilities must affect wire requests without weakening validation."""
import json
import unittest

import httpx2
from pydantic import BaseModel
from pydantic_ai import Agent, ToolOutput

from noca_agent.config import ModelSettings
from noca_agent.executor import configured_model


class Answer(BaseModel):
    value: int


class ModelCapabilitiesTests(unittest.IsolatedAsyncioTestCase):
    def test_anthropic_responses_rejected_at_configuration(self):
        for name in ("claude-sonnet-5-5", "claude-opus-5-5"):
            for base_url in ("https://inference.local/v1", "https://custom.example/v1"):
                config = dict(model='router/alias', base_url=base_url,
                              profile_model='anthropic:' + name)
                with self.subTest(name=name, base_url=base_url):
                    self.assertEqual(ModelSettings(**config).api, 'chat')
                    with self.assertRaisesRegex(ValueError, 'Anthropic profiles do not support api=responses'):
                        ModelSettings(**config, api='responses')

    async def test_responses_budget_uses_sdk_mapping_for_compatible_profiles(self):
        # Wire-format coverage only: a backend must also implement Responses.
        for identity in (
            "openai:gpt-6-luna",
            "nvidia:nvidia/nvidia/nemotron-3.5-super-vl",
        ):
            for budget in (None, 200):
                with self.subTest(identity=identity, budget=budget):
                    def provider(request):
                        body = json.loads(request.content)
                        self.assertEqual(str(request.url), 'https://inference.local/v1/responses')
                        self.assertEqual(body['model'], 'router/alias')
                        self.assertFalse(body['store'])
                        self.assertNotIn('max_tokens', body)
                        self.assertNotIn('max_completion_tokens', body)
                        if budget is None:
                            self.assertNotIn('max_output_tokens', body)
                        else:
                            self.assertEqual(body['max_output_tokens'], budget)
                        return httpx2.Response(200, json={
                            'id': 'resp-1', 'object': 'response', 'created_at': 1,
                            'model': 'aliased', 'status': 'completed',
                            'output': [{'type': 'function_call', 'id': 'fc-1',
                                'call_id': 'call-1', 'name': 'answer',
                                'arguments': '{"value":7}', 'status': 'completed'}],
                        })

                    config = ModelSettings(model='router/alias',
                        base_url='https://inference.local/v1', api='responses',
                        max_output_tokens=budget, profile_model=identity)
                    async with configured_model(config, 30, transport=httpx2.MockTransport(provider)) as model:
                        result = await Agent(model, output_type=ToolOutput(Answer, name='answer')).run('Return 7')
                    self.assertEqual(result.output.value, 7)

    async def test_alias_capabilities_and_text_retry(self):
        for identity, required, completion_tokens in (
            ("openai:gpt-6-luna", True, True),
            ("anthropic:claude-sonnet-5-5", False, False),
            ("anthropic:claude-opus-5-5", False, False),
            ("nvidia:nvidia/nvidia/nemotron-3.5-super-vl", True, True),
            ("nvidia:gpt-6-luna", True, True),
        ):
            with self.subTest(identity=identity):
                requests = []

                def provider(request):
                    body = json.loads(request.content)
                    requests.append(body)
                    self.assertEqual(body['model'], 'router/alias')
                    self.assertEqual(str(request.url), 'https://inference.local/v1/chat/completions')
                    self.assertEqual(body['tool_choice'], 'required' if required else 'auto')
                    token_field = 'max_completion_tokens' if completion_tokens else 'max_tokens'
                    self.assertEqual(body[token_field], 200)
                    self.assertNotIn('max_tokens' if completion_tokens else 'max_completion_tokens', body)
                    if len(requests) == 1:
                        message = {'role': 'assistant', 'content': 'Unvalidated prose'}
                        finish = 'stop'
                    else:
                        message = {'role': 'assistant', 'content': None, 'tool_calls': [{
                            'id': 'call-1', 'type': 'function', 'function': {
                                'name': 'answer', 'arguments': '{"value":7}'}}]}
                        finish = 'tool_calls'
                    return httpx2.Response(200, json={'id': 'r1', 'object': 'chat.completion',
                        'created': 0, 'model': 'aliased', 'choices': [
                            {'index': 0, 'message': message, 'finish_reason': finish}]})

                config = ModelSettings(model='router/alias', base_url='https://inference.local/v1',
                    max_output_tokens=200, profile_model=identity)
                async with configured_model(config, 30, transport=httpx2.MockTransport(provider)) as model:
                    result = await Agent(model, output_type=ToolOutput(Answer, name='answer'),
                                         retries=2).run('Return 7')
                self.assertEqual(result.output.value, 7)
                self.assertEqual(len(requests), 2)
                self.assertIn('please include your response in a tool call', json.dumps(requests[1]['messages']).lower())

    def test_unspecified_and_legacy_profiles(self):
        from noca_agent.executor import backend_model_profile
        from pydantic_ai.profiles.openai import openai_model_profile
        self.assertEqual(backend_model_profile(None), {})
        self.assertEqual(backend_model_profile("gpt-5.6-sol"), openai_model_profile("gpt-5.6-sol"))
        for name in ("nvidia/nvidia/nemotron-3.5-super-vl", "gpt-6-luna"):
            self.assertEqual(backend_model_profile("nvidia:" + name), openai_model_profile(name))

    def test_sdk_is_source_of_model_capabilities(self):
        from noca_agent.executor import backend_model_profile
        from pydantic_ai.providers.openai import OpenAIProvider
        from pydantic_ai.profiles.anthropic import anthropic_model_profile
        self.assertEqual(backend_model_profile("openai:gpt-6-luna"),
                         OpenAIProvider.model_profile("gpt-6-luna"))
        for name in ("claude-sonnet-5-5", "claude-opus-5-5", "claude-sonnet-4-6"):
            native = anthropic_model_profile(name)
            routed = backend_model_profile("anthropic:" + name)
            for key, value in native.items():
                self.assertEqual(routed[key], value, (name, key))

    async def test_unset_budget_is_not_invented(self):
        def provider(request):
            body = json.loads(request.content)
            self.assertNotIn('max_tokens', body)
            self.assertNotIn('max_completion_tokens', body)
            return httpx2.Response(200, json={'id': 'r1', 'object': 'chat.completion',
                'created': 0, 'model': 'aliased', 'choices': [{'index': 0,
                'message': {'role': 'assistant', 'content': 'OK'}, 'finish_reason': 'stop'}]})
        config = ModelSettings(model='router/alias', base_url='https://inference.local/v1',
                               profile_model='openai:gpt-6-luna')
        async with configured_model(config, 30, transport=httpx2.MockTransport(provider)) as model:
            self.assertEqual((await Agent(model).run('Reply OK')).output, 'OK')
