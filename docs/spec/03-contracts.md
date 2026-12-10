# Shared Contracts

These contracts define the data structures shared across runtime skills, the Go MCP server, the reviewer agent, the Go BFF, and the Vue 3 frontend.

The JSON Schema files under [`/schemas`](../../schemas) are the authoritative source of truth used to validate fixtures and keep Go structs (`pkg/contracts/`) and TypeScript interfaces (`frontend/src/types/`) in sync. This document explains the intent and relationships behind each contract.

## Contract Flow

```text
HoldingsSnapshot          LiabilitiesSnapshot
(current state)            (current state)
        │                          │
        └──────────┬───────────────┘
                    │ read by
                    ▼
          Goals and Onboarding
                    │
                    ▼
  Investment Policy Statement (IPS)  ◄──────────────┐
        │                                            │
        │ read by (IPS + Holdings)                   │ read by
        ▼                                            │
Portfolio Analysis ── drift ──► Action Drafting       │
                                       │               │
                                       ▼               │
                              Proposed Action ─────────┘
                                       │
                                       ▼
                              Reviewer Agent + Go Floor
                                       │
                                       ▼
                              Reviewer Verdict
                                       │
                              (if requires_human_approval)
                                       ▼
                              Human Approval Gate
                                       │
                                       ▼
                              Go BFF Paper Execution

State changes write an immutable Audit Log Entry in Firestore.
```

## 1. Holdings Snapshot

Current portfolio positions stored at Firestore `holdings/{user_id}` and overwritten as positions change. Goals and Onboarding uses it to check goal feasibility, and Portfolio Analysis uses it to compute allocation drift.

Each position's `asset_class` must match an asset class in the active IPS `target_allocation` so drift calculations can compare current weights to target bands. Schema: [`holdings.schema.json`](../../schemas/holdings.schema.json).

## 2. Liabilities Snapshot

Current debts (credit cards, mortgage, loans) stored at Firestore `liabilities/{user_id}` and overwritten as balances change. Liabilities are self-reported during onboarding or in `/profile` rather than derived from checking transactions, because transaction feeds show payments without balances or APRs.

`interest_rate_percent` enables future reviewer rules to flag high-APR debt alongside equity purchase proposals. Schema: [`liabilities.schema.json`](../../schemas/liabilities.schema.json).

## 3. Investment Policy Statement

The active investment policy produced during onboarding and updated on major life events. Revisions are append-only: updating goals or risk tolerance creates a new version at `ips/{ips_id}_v{version}` and marks the previous document `superseded`. That history lets audits verify a reviewer verdict against the exact IPS version active when the review ran.

Primary fields:

- `target_allocation`: Allocation bands (`min_percent`, `target_percent`, `max_percent`) so Portfolio Analysis can distinguish tolerated variance from actionable drift.
- `approval_required_above_usd` and `approval_required_above_percent`: User-defined thresholds for flagging high-stakes proposals for human sign-off.
- `excluded_tickers`, `excluded_sectors`, and `concentration_limit_percent`: Hard constraints evaluated by `pkg/finance.CheckAllRules` and the reviewer agent.

Schema: [`ips.schema.json`](../../schemas/ips.schema.json).

## 4. Proposed Action

A structured trade drafted by Action Drafting, audited by the reviewer, and approved, edited, or rejected by you. `type` currently supports `"trade"`.

Primary fields:

- `ips_version_referenced`: Pins the proposal to a specific IPS version so stale-policy checks catch mid-flight policy updates.
- `proposed_by_skill_version`: Records which skill and revision drafted the action.
- `rationale` and `supporting_research_refs`: Gives both the approving user and later auditors the reasoning behind the order.

Schema: [`proposed-action.schema.json`](../../schemas/proposed-action.schema.json).

## 5. Reviewer Verdict

Itemized compliance audit output listing each checked rule (`rule_results`) with its individual pass/fail result and detail string. Itemized results let you and automated tests pinpoint the exact rule that caught a violation.

Baseline deterministic checks (`pkg/finance.CheckAllRules`):

- Ticker is not in `excluded_tickers` or `excluded_sectors`.
- Post-trade position weight stays within `concentration_limit_percent`.
- Trade moves portfolio weight toward the `target_allocation` band.
- Order size stays within portfolio sanity bounds.
- `ips_version_referenced` matches the active IPS version.

`requires_human_approval` can be true even when all policy checks pass if the trade exceeds the IPS approval thresholds. Schema: [`reviewer-verdict.schema.json`](../../schemas/reviewer-verdict.schema.json).

## 6. Audit Log Entry

Immutable Firestore record written for governance events: proposals drafted, reviews completed, approvals granted or rejected, orders executed or failed, and policy updates.

- **Agent actions:** Carry `skill_name`, `skill_version`, `a2a_task_id`, `geap_session_id`, and `trace_id`.
- **Reviewer and BFF gates:** Carry `reviewer_task_id` on `REVIEW_COMPLETED` and user identity on `APPROVAL_GRANTED`, `APPROVAL_REJECTED`, `ACTION_EXECUTED`, and `ACTION_FAILED`.

Schema: [`audit-log-entry.schema.json`](../../schemas/audit-log-entry.schema.json).

## 7. User Profile

User demographics, employment, family dependents, retirement timeline, and financial goal notes edited in `/profile` and stored at Firestore `user_profiles/{user_id}`.

Primary fields: `user_id`, `full_name`, `email`, `date_of_birth`, `age`, `marital_status`, `dependents_count`, `family_members[]`, `employment_status`, `occupation`, `annual_income_usd`, `monthly_housing_payment_usd`, `target_retirement_age`, `risk_tolerance_notes`, and `financial_goals_notes`. Schema: [`user-profile.schema.json`](../../schemas/user-profile.schema.json).

## 8. Drift Report

Output of portfolio drift analysis comparing current allocations against active IPS target bands.

Primary fields: `user_id`, `as_of`, `ips_id`, `ips_version`, `drift_detected`, and `allocations[]` (`current_percent`, `target_percent`, `min_percent`, `max_percent`, `drift_percent`, `status`). Schema: [`drift-report.schema.json`](../../schemas/drift-report.schema.json).

## 9. Spending Report

Output of 30-day cashflow analysis reporting income, outflows, savings rate, reserve runway, category breakdown, and anomalies.

Primary fields: `user_id`, `analysis_period_start`, `analysis_period_end`, `total_income_usd`, `total_outflow_usd`, `net_savings_usd`, `savings_rate_percent`, `reserve_months`, `category_breakdown[]`, and `anomalies[]` (flagged when category spend exceeds both $100 and 2x the trailing monthly average). Schema: [`spending-report.schema.json`](../../schemas/spending-report.schema.json).

## 10. Account Transaction

Individual bank or card transaction stored in BigQuery table `portfolio_copilot.checking_transactions`.

Primary fields: `user_id` (used for query scoping), `transaction_date` (`YYYY-MM-DD`), `amount` (positive for inflows, negative for outflows), `description`, `raw_category`, and `normalized_category`. Schema: [`account-transaction.schema.json`](../../schemas/account-transaction.schema.json).

## 11. W-2 Document

Form W-2 statement parsed by Document AI and stored in Firestore collection `w2_documents`.

Primary fields: `id` (`w2-{uuid}`), `user_id`, `tax_year`, `employer` (`name`, `ein`, `address`), `employee` (`name`, masked SSN `***-**-XXXX`, `address`), `wages_and_compensation`, `box12_items[]`, `box13_checkboxes`, `state_taxes[]`, `local_taxes[]`, `confidence_score`, and `status` (`SUCCESS`, `FAILED`, `PENDING_REVIEW`). Schema: [`w2-document.schema.json`](../../schemas/w2-document.schema.json).

## 12. Equity Assessment and Recommendation

Transient advisory structures defined in Go (`pkg/contracts/equity.go`) and mirrored in TypeScript (`frontend/src/types/`). They are computed on demand and not persisted in Firestore.

- **`CompanyFundamentals`:** Normalized public financials (revenue, net income, free cash flow, debt, cash, shares) plus latest price and data source.
- **`EquityAssessment`:** Standalone valuation containing DCF intrinsic value, upside percentage, quality ratios, multiples, `valuation_verdict` (`undervalued`, `fairly_valued`, `overvalued`, or `unknown`), confidence, drivers, risks, and disclaimers.
- **`EquityRecommendation`:** Suitability-adjusted advisory lean (`buy`, `add`, `hold`, `trim`, or `avoid`), conviction, rationale, suitability factors, concentration metrics, risks, and disclaimers. Advisory only.

See [ADR-0028](../adr/0028-equity-research-and-suitability-advisory-analysis.md).

## Contract Evolution

Additive optional fields can land in a standard pull request. Breaking changes (renaming, removing, or retyping fields) require an ADR first so Go structs, JSON schemas, TypeScript types, and runtime skills stay aligned.
