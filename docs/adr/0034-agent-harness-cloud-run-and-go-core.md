# ADR-0034: Unmodified Agent Harness on Cloud Run and All-Go Deterministic Core

## Status
Accepted. Supersedes [ADR-0008](0008-python-for-orchestrator.md), [ADR-0009](0009-managed-agent-native-class.md), [ADR-0014](0014-managed-agents-subagent-execution-layer.md), and [ADR-0016](0016-deterministic-primitives-in-orchestrator.md). Tracked in [Issue #380](https://github.com/srinandan/portfolio-copilot/issues/380).

## Context
Portfolio Copilot originally deployed a Python ADK root orchestrator (`orchestrator/`) to Vertex AI Agent Runtime (Agent Engine) and dispatched reasoning skills to a Managed Agent worker (`portfolio-copilot-worker`). That architecture required maintaining two separate backend codebases (Go in `pkg/` and `frontend/server/`, Python in `orchestrator/`), duplicating data contracts and deterministic financial math, and relying on Agent Runtime's Python-only custom class contract (ADR-0008).

Meanwhile, [`srinandan/agent-harness`](https://github.com/srinandan/agent-harness) provides a production-hardened, reusable Cloud Run agent runtime built on Go, ACP (`agy`), Cloud Run Sandboxes (`hands`), passive GEAP Sessions and Memory Bank, Model Armor dual-layer guardrails, Agent Registry dynamic skill discovery, Agent Identity Auth Manager OBO, Native Cloud Run IAP, and A2A v1.0 streaming. Starting in `v0.8.1` (`agent-harness#105`), `agent-harness` publishes a clean `agent-harness-brain-base` container target without demo skills or profiles baked in.

## Decision

1. **Preserve Legacy Stack on a Permanent Archive Branch:**
   The legacy Python ADK / Agent Runtime / Managed Agents implementation is preserved permanently on branch `agent-runtime` (tag `v0.5-agent-runtime-archive`) and removed from `main`.

2. **Consume Unmodified `agent-harness` via Thin Container Layering (Zero Forked Go Code):**
   Portfolio Copilot does not copy or fork `agent-harness` Go source code. Each agent service (`portfolio-copilot-agent` and `portfolio-reviewer-agent`) builds from `${REGION}-docker.pkg.dev/${PROJECT_ID}/agent-harness/agent-harness-brain-base:v0.8.2` via a thin Dockerfile (`deploy/Dockerfile.copilot`, `deploy/Dockerfile.reviewer`) that copies only its declarative Markdown agent profile (`agents/copilot.md`, `agents/reviewer.md`). Any generic platform capability gaps are upstreamed to `srinandan/agent-harness` first (e.g., `#104`/`#105` clean base image split, `#107`/`#110` Cloud Run IAM `X-Serverless-Authorization` support, `#108`/`#109` BigQuery OneMCP documentation).

3. **Consolidate All Deterministic Logic into Go (`pkg/`):**
   All deterministic business logic previously in Python `orchestrator/` is ported to Go shared packages with high unit test coverage:
   - `pkg/finance`: Portfolio drift, rebalancing action drafting, spending metrics and anomaly detection, onboarding IPS generation, DCF equity valuation, suitability scoring, and fail-closed IPS compliance rules (`CheckAllRules`).
   - `pkg/market`: SEC EDGAR XBRL fundamentals client, in-memory TTL cache, and market quote provider.
   - `pkg/alpaca`: Paper-trading-only Alpaca REST order executor (hard-guarding against non-paper endpoints).

   Synchronous REST endpoints (`POST /api/onboarding`, `POST /api/analysis/equity`) in `frontend/server/` call `pkg/` directly without hopping through an LLM orchestrator.

4. **Parameterize All GCP Identifiers:**
   No personal GCP project IDs, project numbers, or environment-specific Cloud Run URLs are hardcoded in Dockerfiles, Cloud Build configs, scripts, or manifests. All deployment artifacts resolve `${PROJECT_ID}`, `${PROJECT_NUMBER}`, `${REGION}`, and Cloud Run URLs dynamically at build/deploy time.

## Consequences

- **Simpler, faster repository:** Removed over 32,000 lines of Python orchestrator, ADK plumbing, and duplicate contracts from `main`. CI and local verification (`make check`) run in Go and Vue only.
- **Clean platform boundary:** Upgrading the underlying agent runtime, Model Armor screening, OTel telemetry, or ACP harness is a single `HARNESS_TAG` version bump.
- **Tradeoff:** Custom agent runtime mechanics must be expressed through declarative Markdown profiles (`agents/*.md`), Agent Registry skills (`skills/*/SKILL.md`), MCP tool servers (`cmd/mcp-server`), or upstream `agent-harness` capabilities.
