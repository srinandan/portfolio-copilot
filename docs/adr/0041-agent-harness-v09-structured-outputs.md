# ADR-0041: Agent Harness v0.9.0 and JSON Schema Structured Outputs

- **Status:** Accepted (amended by [ADR-0042](0042-domain-scoped-mcp-servers-and-bq-obo.md) for reviewer rename and [ADR-0043](0043-multi-user-standalone-gchat-3lo-obo.md) for `agent-harness` `v0.9.10`)
- **Date:** 2026-12-13
- **Related Issues:** `#440`, `srinandan/agent-harness#121`, `srinandan/agent-harness#122`, `srinandan/agent-harness#123`
- **Related ADRs:** [ADR-0034](0034-agent-harness-cloud-run-and-go-core.md), [ADR-0036](0036-two-agent-a2a-streaming-and-go-hitl-gate.md), [ADR-0039](0039-adversarial-logged-in-user-hardening-and-reviewer-scope-tokens.md), `agent-harness/docs/adr/0020-configurable-structured-output-schemas.md`

## Context

Under [ADR-0036](0036-two-agent-a2a-streaming-and-go-hitl-gate.md), both `portfolio-copilot-agent` and `portfolio-reviewer-agent` returned structured payloads by embedding Markdown fenced JSON blocks (```` ```hitl_proposal ```` and ```` ```reviewer_verdict ````) inside free-form assistant text, which the Go BFF (`frontend/server/a2a.go` and `frontend/server/reviewer.go`) extracted via regular expressions after the A2A stream ended.

That pattern had three operational weaknesses:
1. Formatting drift or partial JSON fences could only be discovered after the turn completed, forcing a full turn failure instead of allowing the model to self-correct against schema validation errors in-turn.
2. Mixed-mode conversational responses risked leaking raw JSON syntax if fencing differed slightly from the prompt example.
3. Downstream A2A v1.0 clients could not consume typed `DataPart` (`application/json`) artifacts or discover `application/json` output capabilities on `/.well-known/agent-card.json`.

`srinandan/agent-harness` `v0.9.0` introduces opt-in Draft 2020-12 JSON Schema structured output enforcement (`ADR-0020`) via a synthetic loopback Hands MCP tool (`emit_structured_output`), supporting both `optional` (mixed-mode conversational) and `required` (deterministic machine-to-machine) modes, bounded automatic repair retries, Model Armor screening on serialized JSON payloads, and A2A v1.0 `DataPart` artifacts.

## Decision

1. **Upgrade unmodified `agent-harness` base images to `v0.9.0`:**
   - Bump `HARNESS_TAG` from `v0.8.4` to `v0.9.0` across `deploy/cloudbuild.copilot.yaml`, `deploy/cloudbuild.reviewer.yaml`, `deploy/Dockerfile.copilot`, `deploy/Dockerfile.reviewer`, `scripts/deploy_copilot_agent.sh`, and `scripts/deploy_reviewer_agent.sh` (zero forked `agent-harness` Go code).

2. **Configure per-agent JSON Schema structured output modes:**
   - **`portfolio-copilot-agent` (`HARNESS_OUTPUT_SCHEMA_MODE=optional`):**
     - Bakes `schemas/proposed-action.schema.json` into `/app/schemas/proposed-action.schema.json`.
     - Sets `HARNESS_OUTPUT_SCHEMA_FILE=/app/schemas/proposed-action.schema.json`, `HARNESS_OUTPUT_SCHEMA_MODE=optional`, `HARNESS_OUTPUT_ARTIFACT_NAME=hitl_proposal`, and `HARNESS_OUTPUT_MAX_RETRIES=1`.
     - Ordinary Q&A, drift analysis, spending analytics, and equity research turns stream normal Markdown prose without invoking `emit_structured_output`. When `draft_rebalance_action` warrants a trade, the Copilot emits the validated `ProposedAction` via `emit_structured_output` alongside a concise executive narrative, delivered as a separate A2A v1.0 `DataPart` artifact (`name: "hitl_proposal"`, `mediaType: "application/json"`).
   - **`portfolio-reviewer-agent` (`HARNESS_OUTPUT_SCHEMA_MODE=required`):**
     - Bakes `schemas/reviewer-verdict.schema.json` into `/app/schemas/reviewer-verdict.schema.json`.
     - Sets `HARNESS_OUTPUT_SCHEMA_FILE=/app/schemas/reviewer-verdict.schema.json`, `HARNESS_OUTPUT_SCHEMA_MODE=required`, `HARNESS_OUTPUT_ARTIFACT_NAME=reviewer_verdict`, and `HARNESS_OUTPUT_MAX_RETRIES=2`.
     - Every completed audit turn must emit a schema-validated `ReviewerVerdict` `DataPart` artifact (`name: "reviewer_verdict"`). If the model fails to emit a valid verdict after up to 2 automatic harness repair turns, `agent-harness` fails closed with `TASK_STATE_FAILED` and `metadata.error_code = "output_schema_violation"`.

3. **Draft 2020-12 schema nullable field alignment:**
   - Updated `schemas/reviewer-verdict.schema.json` (`rule_results[].detail` and `reviewer_skill_version.registry_entry_id`) and `schemas/proposed-action.schema.json` (`proposed_by_skill_version.registry_entry_id`) to permit `["string", "null"]`, matching the Go `*string` contract types and preventing spurious validation failures when an agent explicitly sets optional fields to `null`. Synced into `pkg/store/schemas/` via `./scripts/sync-schemas.sh`.

4. **A2A v1.0 `DataPart`-first parsing in the trusted Go BFF with backwards-compatible fallback:**
   - `frontend/server/a2a.go` (`HandlePlanA2A`) and `frontend/server/reviewer.go` (`invokeReviewer`) decode `DataPart` (`parts[].data` as `json.RawMessage`) from matching `artifactUpdate` frames (`hitl_proposal` / `reviewer_verdict` / `structured_output`) and terminal `statusUpdate.status.message.parts` first.
   - Legacy fenced JSON extraction (`extractHITLProposal` / `extractReviewerVerdict`) remains as a fallback during rolling upgrades, and `stripHITLProposalFence` removes any accidental duplicate fence from chat prose.
   - `TASK_STATE_FAILED` frames carrying `metadata.error_code` (such as `output_schema_violation`) surface the error code in BFF logs, SSE error events, and fail-closed `reviewer_service_availability` audit details.

5. **Preserve all domain trust-boundary invariants in trusted Go:**
   - Harness-level JSON Schema validation guarantees structural conformance and screens structured payloads through Model Armor, but **never** replaces BFF trust checks from [ADR-0039](0039-adversarial-logged-in-user-hardening-and-reviewer-scope-tokens.md) and [ADR-0040](0040-byo-alpaca-paper-keys-and-optional-execution.md): `frontend/server/` still mints server-side `action_id`, binds `action.UserID`, recomputes authoritative live quotes, enforces the deterministic Go IPS floor, and gates Alpaca paper execution behind explicit human approval.

## Consequences

- Eliminates fragile JSON fence prompt engineering in `agents/copilot.md`, `agents/reviewer.md`, `skills/action-drafting/SKILL.md`, and `skills/reviewer/SKILL.md`.
- Provides immediate in-turn field-level schema validation errors to the model plus bounded automatic repair retries for the deterministic Reviewer.
- Advertises `application/json` on both agents' `/.well-known/agent-card.json` and reports `output_schema_mode` / `output_artifact_name` on `GET /v1/health`.
- Requires building and pushing `agent-harness-brain-base:v0.9.0` and `agent-harness-hands:v0.9.0` to Artifact Registry before redeploying `portfolio-copilot-agent` and `portfolio-reviewer-agent`.
