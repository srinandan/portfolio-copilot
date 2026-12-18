# Skill Validation and Testing

This document covers how Portfolio Copilot validates runtime skills, deterministic financial math, and governance gates in CI and locally.

## Skill Validation in CI

When a pull request touches `skills/`, `.github/workflows/skill-evals.yml` runs structural checks across all 8 skill directories:

1. Verifies each `SKILL.md` begins with valid YAML frontmatter.
2. Fails if any `SKILL.md` contains unresolved `TODO` markers.
3. Verifies each sibling `manifest.json` parses cleanly and defines a non-empty `id`.
4. Validates all `.evalset.json` fixture files as well-formed JSON.

## EvalSet Fixtures

Each skill directory retains a `.evalset.json` dataset documenting golden prompts, boundary cases, and refusal criteria:

| Skill | EvalSet File | Focus |
|---|---|---|
| [`skills/goals-onboarding/`](../skills/goals-onboarding/) | [`goals_onboarding.evalset.json`](../skills/goals-onboarding/goals_onboarding.evalset.json) | Risk mapping, IPS versioning, refusal on incomplete interviews, feasibility checks. |
| [`skills/portfolio-analysis/`](../skills/portfolio-analysis/) | [`portfolio_analysis.evalset.json`](../skills/portfolio-analysis/portfolio_analysis.evalset.json) | Allocation drift bands, unclassified holdings, missing IPS refusal. |
| [`skills/action-drafting/`](../skills/action-drafting/) | [`action_drafting.evalset.json`](../skills/action-drafting/action_drafting.evalset.json) | Order sizing, exclusions, concentration limits, read-only drafted status. |
| [`skills/spending-analysis/`](../skills/spending-analysis/) | [`spending_analysis.evalset.json`](../skills/spending-analysis/spending_analysis.evalset.json) | Read-only SQL scoping, anomaly thresholds, savings rate and reserve months. |
| [`skills/research/`](../skills/research/) | [`research.evalset.json`](../skills/research/research.evalset.json) | Public market grounding, data isolation, low-confidence transparency. |
| [`skills/equity-research/`](../skills/equity-research/) | [`equity_research.evalset.json`](../skills/equity-research/equity_research.evalset.json) | Two-stage DCF valuation, missing FCF refusal, mandatory disclaimers. |
| [`skills/suitability/`](../skills/suitability/) | [`suitability.evalset.json`](../skills/suitability/suitability.evalset.json) | IPS headroom checks, concentration ceilings, advisory-only boundary. |
| [`skills/reviewer/`](../skills/reviewer/) | [`reviewer.evalset.json`](../skills/reviewer/reviewer.evalset.json) | Exclusions, concentration limits, target band direction, active IPS version check. |

## Deterministic Go and Frontend Test Suites

Because financial math, IPS rule enforcement, MCP tool handlers, A2A streaming, OAuth 3LO callbacks, and HITL execution live in Go and Vue, automated unit tests cover golden paths and adversarial failures without LLM nondeterminism:

```bash
# Run schema sync check, go vet, Go tests, Vue tests, and Python script tests
DOCUMENT_AI_PROCESSOR_ID=none make check
```

- `pkg/finance/`: Covers drift calculation, order drafting, spending anomalies, DCF valuation, suitability scoring, and all 5 fail-closed IPS compliance rules (`CheckAllRules`).
- `pkg/mcpserver/`: Verifies all 10 read-only MCP tools across `advisory` (6) and `spending` (4) modes, 3LO OBO and reviewer scope-token auth, and flat Agent Registry tool-spec generation.
- `pkg/bigquery/`: Verifies two-step SA `dryRun` validation, RLS `rowLevelSecurityApplied` enforcement, SQL precheck rules, error sanitization, and bounded `jobs.query` polling.
- `frontend/server/`: Tests A2A streaming translation, fail-closed Reviewer verdict merging, CSRF-protected `/auth/callback` finalization, HITL approve/edit/reject guards, and Alpaca paper-only enforcement.
- `frontend/src/tests/`: Verifies Vue components, progress stepper reactivity, authorization auto-resume, and HITL approval cards.
- `scripts/test_*.py`: Stdlib `unittest` suites covering custom IAM roles, BigQuery RAP/ACL setup, label enforcement, Model Armor setup, and `deploy_copilot_agent.sh` / `deploy_gchat.sh` guardrails and rendering.

## Live Governance Verification

- **Live skill revocation:** Follow [`docs/demos/live-revocation.md`](demos/live-revocation.md) to disable and restore a skill in Agent Registry without container restarts.
- **Legacy ADK eval runner:** The historical Python `evals/` harness is preserved on archive branch `agent-runtime` (tag `v0.5-agent-runtime-archive`).
