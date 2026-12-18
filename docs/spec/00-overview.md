# Overview

## Purpose

Portfolio Copilot is a personal finance and investment assistant that demonstrates registry-driven dynamic planning on GEAP. Rather than hardcoding agent capabilities in code, the copilot agent discovers and composes authorized skills from Agent Registry at runtime.

This project is a reference implementation with per-user IAP, 3LO OBO, and BigQuery Row-Level Access Policy isolation ([ADR-0038](../adr/0038-iap-per-user-isolation-obo-mcp-and-bq-rls.md)). It is not intended for production brokerage execution.

## Dynamic Planning

A fixed pipeline hardcodes an org chart of agents (Spending Analyst, Portfolio Analyst, Reviewer, Human) directly in application code.

Portfolio Copilot keeps the skill roster outside application code. Given a user goal, the copilot agent queries Agent Registry at runtime, discovers which skills it is authorized to run, and builds its plan from the active set. See [ADR-0004](../adr/0004-dynamic-planning-over-fixed-pipeline.md).

That architecture turns governance into live runtime behavior: skill revocation, revisioning, and audit trails happen inside an active session without container restarts.

## Demo Scenarios

1. **Live skill revocation:** Revoke one of the copilot agent's authorized skills mid-session in Agent Registry. On the next turn, the agent routes around the disabled skill without errors or restarts.
2. **Adversarial resilience:** When a tool result attempts to steer the agent toward an unauthorized trade, the independent reviewer agent and the fail-closed Go compliance engine block the proposal before you approve it.

## Completion Criteria

- The Cloud Run copilot agent (`portfolio-copilot-agent`) discovers skills from Agent Registry dynamically without a hardcoded roster.
- An independent read-only Cloud Run reviewer agent (`portfolio-copilot-reviewer-agent`) and the fail-closed Go IPS rule engine audit drafted trades before human approval.
- The end-to-end flow connects goal input, dynamic skill discovery, read-only Go MCP tools, action drafting, independent review, human approval, and Go BFF Alpaca paper execution.
- Revoking a skill changes the next turn without restarting services.
- Firestore records an immutable audit trail linking each action to skill version, reviewer task ID, trace ID, and human decision.
- Five core least-privilege Cloud Run services (`portfolio-copilot-frontend`, `portfolio-copilot-agent`, `portfolio-copilot-reviewer-agent`, `portfolio-copilot-advisory-mcp`, and `portfolio-copilot-spending-mcp`) — plus the optional `portfolio-copilot-gchat` companion adapter — run behind Native Cloud Run IAP and Agent Identity Auth Manager 3LO, while the legacy Agent Runtime stack remains archived on branch `agent-runtime`.

## Non-Goals

- Live (non-paper) brokerage execution
- Production SLAs
- Feature parity with a commercial robo-advisor
