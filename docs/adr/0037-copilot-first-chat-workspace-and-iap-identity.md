# ADR-0037: Copilot-First Multi-Turn Workspace, Elevated HITL Cards, and IAP Display Identity

## Status

Accepted. Extends [ADR-0017](0017-unified-gateway-and-frontend.md) and [ADR-0036](0036-two-agent-a2a-streaming-and-go-hitl-gate.md).

## Context

The initial Dashboard (`/`) layout split desktop width 42% for the Copilot desk on the left and 58% for Net Worth, Asset Allocation, and Top Holdings on the right:

1. The right-hand holdings ledger duplicated `/portfolio` and remained static across a conversation, constraining long Markdown agent analyses, tables, 3LO OAuth cards, and HITL trade approval cards to a narrow column.
2. Each new prompt cleared `messages.value = []`, breaking multi-turn follow-up workflows (for example, analyzing drift, drafting a rebalance, and approving a trade in one session).
3. `ApprovalCard.vue` displayed only three trade fields (`Ticker`, `Side`, `Quantity`), overwrote streamed agent prose when the HITL event arrived, omitted an explicit Independent Reviewer Verdict header, and remained fully expanded after completion.
4. Cloud Run Native IAP authenticates callers to `portfolio-copilot-frontend`, but the SPA had no identity endpoint and labeled user messages as `"User"`. Cloud Run IAP forwards `X-Goog-Authenticated-User-Email` and `X-Goog-IAP-JWT-Assertion` (`email` and `sub` claims), not a `given_name` claim.

## Decision

1. **Copilot-first multi-turn `/` canvas with a slim collapsible portfolio strip:**
   - Replace the 42/58 split on `/` with a slim, full-width `PortfolioSummaryBar` (Total Net Worth, Cash, inline segmented Asset Allocation bar, a collapsible quick-peek holdings drawer collapsed by default, and a direct link to `/portfolio`) above a centered `max-w-4xl` conversation workspace.
   - Open `/` into a personalized empty state (`Welcome back, <FirstName>`) with a 2-column suggested inquiries grid, transitioning to a multi-turn message stream with a sticky bottom prompt composer, compact follow-up suggestions strip, and a **New chat** session reset button.
   - Keep `/portfolio` as the dedicated deep ledger for holdings, IPS drift bands, and synchronous equity analysis.
2. **Elevated HITL `ApprovalCard` with Independent Reviewer Verdict and compact completed state:**
   - Preserve streamed agent Markdown analysis text above the attached `ApprovalCard` when a `hitl_approval_request` event arrives.
   - Expand the trade ticket to surface `Order type` and `Estimated value` (and unit price) whenever populated on `ProposedAction`.
   - Render a dedicated **Independent Reviewer Verdict** section header showing the pass/fail rule summary, IPS version checked against, overall verdict pill, and per-rule descriptions and details.
   - Collapse completed (approved or rejected) cards by default to a compact summary strip plus status banner, with an inline **Details** toggle to inspect the full ticket and Reviewer audit on demand.
3. **Read-only `GET /api/me` display identity endpoint (`frontend/server/me.go`):**
   - Expose `GET /api/me` (`Cache-Control: no-store`) returning `{ first_name, full_name, email, source }` strictly for UI personalization (empty-state greeting, top-right Navbar user chip with IAP email tooltip, and user chat bubble label). It is never used for authorization decisions.
   - Resolve the display name in deterministic order without adding external Google People API or OIDC userinfo calls:
     1. First token of Firestore `UserProfile.FullName` (skipping blank or placeholder values such as `demo_user`), while still surfacing the verified IAP email when present.
     2. Cleaned, capitalized first segment of the local-part from `X-Goog-Authenticated-User-Email` (or `X-Goog-IAP-JWT-Assertion` `email` claim).
     3. Local fallback default profile when running without Firestore or IAP headers.
     4. Anonymous empty identity (`first_name: ""`, `source: "anonymous"`), handled gracefully across all UI surfaces.

## Consequences

- **Higher readability for long analyses and governance demos:** Wide Markdown tables, multi-paragraph suitability reports, 3LO consent cards, and HITL approval tickets render cleanly across `max-w-4xl` without competing sidebars.
- **Multi-turn continuity with minimal state:** Keeping multi-turn history in-memory (paired with the existing GEAP `session_id` and a **New chat** reset) supports follow-up demos without introducing Firestore chat-history storage or migration complexity.
- **Zero extra OAuth scopes or external identity dependencies:** Combining `UserProfile.FullName` with IAP email fallback avoids adding People API scopes while personalizing both live IAP sessions and demo fixtures.
