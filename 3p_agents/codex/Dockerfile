# syntax=docker/dockerfile:1
# The released NOCA image supplies the exact native Store and its dependencies.
ARG NOCA_BASE_IMAGE=ghcr.io/ansygroup/oca@sha256:3428c54b5bf0eff4ce4fad57e80d9639af73d7c7da2b99664b2e1cd5e2c0354d
FROM ${NOCA_BASE_IMAGE}

USER root
WORKDIR /app

RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates git nodejs npm \
    && rm -rf /var/lib/apt/lists/*

ARG CODEX_VERSION=0.162.1
RUN npm install -g @openai/codex@${CODEX_VERSION} \
    && codex --version

COPY requirements.txt .
RUN python3 -m pip install --break-system-packages --no-cache-dir -r requirements.txt

# Only runtime inputs belong in the image.
COPY pyproject.toml run_with_harness.py LICENSE NOTICE THIRD_PARTY_NOTICES.md ./
COPY third_party ./third_party
COPY app ./app
COPY bin ./bin
COPY skills ./skills
COPY config/config.toml.example ./config/config.toml.example
COPY .codex/config.toml .codex/AGENTS.md ./.codex/
RUN python3 -m pip install --break-system-packages --no-cache-dir --no-deps . \
    && rm -rf build noca_agent_harnesses.egg-info pyproject.toml requirements.txt bin/README.md \
    && python -c "import importlib.util; from app.config import config; from noca_agent.store import Store; assert importlib.util.find_spec('pytest') is None" \
    && python run_with_harness.py --help >/dev/null \
    && mkdir /tmp/codex-config-check \
    && cp .codex/config.toml /tmp/codex-config-check/config.toml \
    && CODEX_HOME=/tmp/codex-config-check codex -c 'model_providers.noca_proxy.base_url="http://127.0.0.1:9999/v1"' features list >/dev/null \
    && rm -rf /tmp/codex-config-check

ENV PYTHONUNBUFFERED=1
ENV NOCA_PROJECT_ROOT=/app
ENV NOCA_AGENT_STATE_DIR=/app/.noca_runs
ENV PATH="/app/bin:${PATH}"

RUN mkdir -p /app/.noca_runs /app/workspace /app/.codex-home \
    && chown -R agent:agent /app/.noca_runs /app/workspace /app/.codex-home
USER agent
ENTRYPOINT []
CMD ["python", "run_with_harness.py", "--help"]
