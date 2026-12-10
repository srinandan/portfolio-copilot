# ADR-0034: Unmodified Agent Harness on Cloud Run and Go Core

## Status

Accepted. Supersedes [ADR-0008](0008-python-for-orchestrator.md), [ADR-0009](0009-managed-agent-native-class.md), [ADR-0014](0014-managed-agents-subagent-execution-layer.md), and [ADR-0016](0016-deterministic-primitives-in-orchestrator.md). Tracked in [Issue #380](https://github.com/srinandan/portfolio-copilot/issues/380).

## Context

Portfolio Copilot originally deployed a Python ADK orchestrator (`orchestrator/`) to Agent Runtime and dispatched skills to a Managed Agent worker (`portfolio-copilot-worker`). That design maintained two backend codebases (Go in `pkg/` and `frontend/server/`, Python in `orchestrator/`), duplicated data contracts and financial math, and depended on Agent Runtime's Python custom class contract.

[`srinandan/agent-harness`](https://github.com/srinandan/agent-harness) provides a reusable Cloud Run agent runtime built on Go, ACP (`agy`), Cloud Run Sandboxes (`hands`), passive GEAP Sessions and Memory Bank, Model Armor guardrails, Agent Registry skill discovery, Agent Identity Auth Manager OBO, Native Cloud Run IAP, and A2A v1.0 streaming. Its clean `agent-harness-brain-base` image target omits demo skills and profiles so downstream applications can layer domain configuration directly.

## Decision

1. **Archive the legacy stack:** Preserve the legacy Python ADK, Agent Runtime, and Managed Agents code on branch `agent-runtime` (tag `v0.5-agent-runtime-archive`) and remove it from `main`.
2. **Layer unmodified base images without forking:** Do not copy `agent-harness` Go code into this repository. Both agent services (`portfolio-copilot-agent` and `portfolio-reviewer-agent`) build thin Dockerfiles (`deploy/Dockerfile.copilot`, `deploy/Dockerfile.reviewer`) on `agent-harness-brain-base` and copy only declarative Markdown profiles (`agents/copilot.md`, `agents/reviewer.md`). Upstream generic platform gaps to `srinandan/agent-harness` first.
3. **Consolidate deterministic logic in Go:** Port all deterministic financial logic into `pkg/`:
   - `pkg/finance`: Portfolio drift, rebalancing order drafting, spending metrics and anomaly detection, onboarding IPS generation, DCF valuation, suitability scoring, and fail-closed IPS compliance rules (`CheckAllRules`).
   - `pkg/market`: SEC EDGAR XBRL fundamentals client, in-memory TTL cache, and market quote provider.
   - `pkg/alpaca`: Paper-trading-only Alpaca REST order executor that rejects live endpoints.
   Synchronous REST endpoints (`POST /api/onboarding`, `POST /api/analysis/equity`) in `frontend/server/` call `pkg/` directly without routing through an LLM orchestrator.
4. **Parameterize GCP identifiers:** Keep personal GCP project IDs, project numbers, and environment-specific Cloud Run URLs out of Dockerfiles, Cloud Build configs, scripts, and manifests. Resolve `${PROJECT_ID}`, `${PROJECT_NUMBER}`, `${REGION}`, and Cloud Run URLs dynamically at build and deploy time.

## Consequences

- **Simpler repository:** Removing the Python orchestrator cut over 32,000 lines from `main`. Local checks and CI run Go and Vue only.
- **Clean platform boundary:** Upgrading the base runtime, Model Armor screening, telemetry, or ACP harness requires only a `HARNESS_TAG` bump.
- **Tradeoff:** Domain behavior is expressed through declarative Markdown profiles (`agents/*.md`), Agent Registry skills (`skills/*/SKILL.md`), read-only MCP tools (`cmd/mcp-server`), or upstream `agent-harness` changes.
