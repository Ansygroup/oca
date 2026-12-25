# NeMo Guardrails input checks for the router

The router can preflight the text of user input through a standalone NeMo Guardrails server before forwarding Chat Completions or Responses requests to a model. This is an opt-in deployment setting until the companion service is provisioned; once enabled, it applies to every chat-capability route by default. A `blocked` check returns HTTP 403. A `modified` check or a failed/unavailable check stops the request with HTTP 503 rather than forwarding the original text.

This initial integration checks text input only. It does not inspect model output, tool-call arguments, tool results, images, files, parser completions, or embeddings. Requests with non-text user content are rejected while the check is enabled. Requests with no user message (such as tool continuations) are not checked.

## Managed CLI commands

The CLI builds and runs a pinned NeMo Guardrails Docker image based on Python 3.12. Docker must be available to the same user account that runs the router. The editable policy and private CLI settings remain under `~/.oca/guardrails/` and are not included in the image:

```sh
oca guardrail setup
oca guardrail configure \
  --model nvidia/nemotron-3-ultra-550b-a55b \
  --endpoint https://api.openai.com/v1 \
  --api-key-env OPENAI_API_KEY
oca guardrail start
oca guardrail status
oca guardrail disable
oca guardrail enable
oca guardrail stop
```

`start` uses the credential source selected by `configure` and verifies a real input check before enabling the router's input policy. With `--api-key-env`, the key must be set in the environment of the `start` command. Alternatively, pipe a key into `oca guardrail configure --api-key-stdin`; the CLI stores it in a 0600 file under a 0700 directory, without putting the key in command arguments or router configuration. The last credential option configured determines which source `start` uses. `status` shows the model, direct endpoint, service URL, and router policy state without printing the key. `disable` turns off router input checks without stopping the service; `enable` verifies a running service with a real input check before turning them back on. `stop` deliberately leaves the router policy enabled, so requests fail closed until the service starts again or you explicitly run `oca guardrail disable`. No manual `router.yaml` edit is needed.

`configure` also accepts `--port` and `--timeout-seconds`. Stop the service before changing its model, endpoint, or credentials. Use `docker logs oca-guardrail` for server logs. The container publishes only to host loopback at the configured port.

## Operational notes

The image installs NeMo Guardrails `0.24.1` and starts it with the bundled `oca-input` policy. `--endpoint` is an API base URL, not just a host: Guardrails appends `/chat/completions`, so the OpenAI endpoint needs `https://api.openai.com/v1`. Restart with `oca guardrail stop` and `oca guardrail start` after changing the model or endpoint.

The container binds port 8000 (or your configured port) to `127.0.0.1` on the host; do not expose the unauthenticated checks API through another proxy. The sample policy lives at `examples/guardrails/oca-input/` and is copied into `~/.oca/guardrails/policy/oca-input/` by `setup`, then mounted read-only into the container. Replace its self-check prompt with your approved safety policy before production use. The model endpoint must be direct, not this router's fixed `http://host.openshell.internal:8090/v1` endpoint or a loopback alias for it; otherwise checks recurse into the router. `start` and `enable` verify an input check; you can additionally test allowed and blocked inputs through `/v1/checks`:

```sh
curl -sS http://127.0.0.1:8000/v1/checks \
  -H 'Content-Type: application/json' \
  -d '{"model":"meta/llama-3.3-70b-instruct","messages":[{"role":"user","content":"Hello"}],"guardrails":{"config_id":"oca-input","rail_types":["input"]}}'
```

`GET /v1/health` alone does not validate model or policy readiness.

The configured model is the safety model NeMo Guardrails calls, independent of the route's inference model. The router sends only the user text and the configured model/config ID; it does not forward the inference provider's API key. The CLI updates router configuration for you, and router config hot reload applies the change without restarting. Use `oca guardrail disable` to roll back only when intentionally accepting unguarded inference.

The [Guardrails server documentation](https://docs.nvidia.com/nemo/guardrails/run-guardrailed-inference/using-fastapi-server/run-guardrails-server) describes multi-config serving, direct model endpoint settings, and why its health endpoint is shallow.
