# Overview

## What this is

Portfolio Copilot is a personal finance/investment assistant, built to
demonstrate Gemini Enterprise Agent Platform capabilities — specifically
**registry-driven dynamic planning**, an approach to agent skill
governance where capabilities are discovered and composed at runtime
rather than hardcoded.

It is a personal-use demo. It is not a business solution, not multi-tenant,
and not intended for production or commercial use.

## Why this shape, not a simpler one

The obvious 2025-era version of this project is a fixed pipeline: a human
designs an org chart of agents (Spending Analyst → Portfolio Analyst →
Reviewer → Human), and the code hardcodes that sequence. That pattern is
commoditized — it's the default reference architecture in nearly every agent
framework's tutorial.

The distinguishing idea here: **the roster isn't fixed in code.** A single
root agent, given a goal, queries an Agent Registry at runtime to discover
which skills it's currently authorized to invoke, and composes its own plan
from what it finds. No skill is hardcoded into the orchestration logic. See
[ADR-0004](../adr/0004-dynamic-planning-over-fixed-pipeline.md).

This makes governance the actual subject of the demo, not a bolted-on
feature: skill revocation, versioning, and audit trail become visible,
live, in-session behaviors — not slides.

## Demo narrative (two centerpieces)

1. **Live skill revocation.** Mid-session, revoke one of the root agent's
   authorized skills (TTL expiry or explicit revocation via the registry).
   The next planning cycle visibly routes around it — no error, no restart,
   just a plan that no longer includes that capability.

2. **Adversarial resilience.** A tool result is deliberately poisoned to try
   to manipulate the agent into proposing an unauthorized trade. The
   Reviewer/Critic and governance layer catch it before it ever reaches the
   human approval gate.

## What "done" looks like

- Cloud Run agent (`portfolio-copilot-agent` on unmodified `agent-harness` v0.8.2)
  queries the Agent Registry dynamically and composes a plan with no hardcoded skill roster
- Independent read-only Cloud Run Reviewer service (`portfolio-reviewer-agent`)
  and fail-closed Go IPS floor audit drafted trades before human approval
- End-to-end flow wired: goal -> dynamic skill discovery -> read-only Go MCP & BigQuery OneMCP ->
  proposed action -> independent Reviewer -> human approval -> Go BFF Alpaca paper execution
- Live skill revocation demonstrably changes the next turn with zero restarts
- Full audit trail in Firestore: every action traceable to skill version, registry
  entry, reviewer task ID, trace ID, and human approval
- Deployed on GCP Cloud Run (four least-privilege services behind Native Cloud Run IAP and
  Agent Identity Auth Manager 3LO); legacy Agent Runtime stack archived on branch `agent-runtime`

## Non-goals

- Multi-tenant / multi-user support
- Real (non-paper) trade execution
- Production-grade reliability or SLAs
- Feature parity with a real robo-advisor
