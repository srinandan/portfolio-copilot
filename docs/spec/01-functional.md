# Functional Spec

This document specifies what Portfolio Copilot does. Read [`02-architecture.md`](02-architecture.md) for system topology and [`../adr/`](../adr/) for architectural decisions.

## Core Behavior

When you submit a goal (for example, `"Analyze my portfolio drift"` or `"Suggest a rebalance"`), the copilot agent:

1. Queries Agent Registry at runtime for authorized skills.
2. Builds a plan dynamically from the active skill set without a hardcoded roster or fixed call sequence.
3. Calls read-only MCP tools to retrieve authoritative portfolio calculations and, when warranted, drafts a proposed trade as a schema-validated `hitl_proposal` artifact ([ADR-0041](../adr/0041-agent-harness-v09-structured-outputs.md)).
4. Hands the drafted proposal to the trusted Go BFF, which runs the deterministic IPS compliance engine and invokes the independent Cloud Run reviewer agent before surfacing the approval card.
5. Leaves execution exclusively to the Go BFF after you approve the order.

See [ADR-0004](../adr/0004-dynamic-planning-over-fixed-pipeline.md) for why planning is dynamic rather than a fixed pipeline.

## Candidate Skills

The copilot agent discovers and composes skills from [`/skills`](../../skills) based on your request rather than running a mandatory sequence.

### Goals and Onboarding

Interviews you for risk tolerance, financial goals, time horizon, and constraints. Reads current holdings, self-reported liabilities, and spending history to produce an Investment Policy Statement (IPS) and a Liabilities Snapshot. Runs during onboarding, on major life events, or directly through the Profile and Policy Hub (`/profile`).

### Profile and Policy Management

Provides a 7-tab settings hub (`/profile`) covering Personal and Family, Goals and Timeline, Risk Calibration and Allocation, Liabilities and Debt, Policy Guardrails, Income and Tax, and Brokerage (optional per-user BYO Alpaca Paper API keys encrypted with Cloud KMS per [ADR-0040](../adr/0040-byo-alpaca-paper-keys-and-optional-execution.md)). Updates user demographics (`UserProfile`), debt obligations (`LiabilitiesSnapshot`), Document AI parsed tax forms (`W2Document`), and append-only versioned IPS records.

### Typed Document Ingestion

Ingests statement files through `/documents` and `/profile`: streams bank transaction CSVs into BigQuery with deduplication, validates and persists holdings, liabilities, and IPS JSON snapshots to Firestore, and parses Form W-2 PDFs or images via Document AI with automatic SSN masking.

### Spending Analysis

Analyzes user-scoped checking transactions to report savings rate, emergency reserve months, category breakdowns, and spending anomalies.

### Portfolio Analysis

Compares current holdings against the active IPS target bands and reports allocation drift.

### Research

Gathers external market context to inform a decision. This skill is read-only and has no execution authority.

### Action Drafting

Combines portfolio drift and market context to draft a specific rebalancing trade (`status: drafted`). Action drafting has no write or execution authority.

### Equity Research and Suitability

Answers single-stock questions (such as `"Is NVDA overvalued?"` or `"Should I buy more AAPL?"`) in two stages. Equity Research calculates a standalone DCF intrinsic value, quality ratios, and multiples from SEC EDGAR fundamentals and market quotes (`undervalued`, `fairly_valued`, `overvalued`, or `unknown`). Suitability combines that assessment with your IPS, holdings, and drift into an advisory `buy`, `add`, `hold`, `trim`, or `avoid` recommendation. This path is advisory only, computes numbers deterministically in Go, and also serves synchronously at `POST /api/analysis/equity`. See [ADR-0028](../adr/0028-equity-research-and-suitability-advisory-analysis.md).

## Independent Reviewer

Validates drafted trade proposals against the active IPS and concentration limits before they reach the human approval card. The Go BFF runs deterministic IPS rules (`pkg/finance.CheckAllRules`) locally and calls `portfolio-copilot-reviewer-agent` over A2A v1.0, merging both verdicts fail-closed.

## Human Approval Gate

- The main `/` workspace provides a Copilot-first, multi-turn conversation canvas under a slim collapsible portfolio summary strip (with full holdings, drift bands, and equity analysis on `/portfolio`) and personalizes greetings, chat labels, and navigation chrome via `GET /api/me` (`UserProfile.full_name` with Cloud Run IAP email fallback; see [ADR-0037](../adr/0037-copilot-first-chat-workspace-and-iap-identity.md)).
- The Go BFF stages drafted actions in Firestore as `pending_approval` and renders an elevated `<ApprovalCard />` with an expanded trade ticket, an **Independent Reviewer Verdict** summary over itemized IPS rule checks, and approve, edit, or reject actions (collapsing to a compact summary once completed).
- Only after explicit human confirmation does `frontend/server/hitl.go` re-verify IPS rules and submit an order to Alpaca's paper trading API. Neither agent service holds write permissions or brokerage secrets.
- **Optional Google Chat channel:** When deployed, `portfolio-copilot-gchat` exposes conversational portfolio analysis, spending checks, research, and drafted proposals directly in Google Chat with per-user `sa_jwt` 3LO OBO assertions ([ADR-0043](../adr/0043-multi-user-standalone-gchat-3lo-obo.md)); HITL trade approval and execution remain strictly in the web BFF.

## Skills and Governance

- Skills follow the Agent Skills format (`SKILL.md` with YAML frontmatter plus a sibling `manifest.json`).
- Skills live in Agent Registry (`agentregistry.googleapis.com`), supporting live revocation via `targetState` ([ADR-0006](../adr/0006-agent-registry-api-alignment.md)).
- Audit log entries in Firestore record actor, skill version, reviewer task ID, trace ID, and human decision.

## Acceptance Criteria

1. **Live revocation:** Disable a skill mid-session in Agent Registry and verify the next turn excludes it without errors or restarts.
2. **Adversarial resilience:** Present a trade violating IPS exclusions, concentration limits, or order-size bounds and verify the reviewer and Go compliance floor flag it before human approval.
3. **End-to-end flow:** Run a goal through dynamic skill discovery, read-only MCP calculation, action drafting, independent review, human approval, Alpaca paper execution, and immutable audit logging.
