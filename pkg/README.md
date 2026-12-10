# Go Shared Packages (`pkg/`)

This directory contains the shared Go core for **Portfolio Copilot**, consumed by both the Go BFF server (`frontend/server/`) and the read-only Cloud Run MCP server (`cmd/mcp-server/`).

---

## Package Overview

```text
pkg/
├── contracts/          # Go data models matching /schemas JSON schemas & TS types
│   ├── audit_log.go        # AuditLogEntry, event types, actors
│   ├── equity.go           # EquityAssessment, EquityRecommendation, CompanyFundamentals
│   ├── holdings.go         # HoldingsSnapshot, Position, AccountType
│   ├── ips.go              # InvestmentPolicyStatement, AllocationBand, Constraints
│   ├── liabilities.go      # LiabilitiesSnapshot, Liability
│   ├── profile.go          # UserProfile, FamilyDependent, OnboardingProfile
│   ├── proposed_action.go  # ProposedAction, ActionType, ActionSide, ActionStatus
│   ├── reports.go          # DriftReport, SpendingReport, DocumentItem
│   ├── reviewer_verdict.go # ReviewerVerdict, RuleResult
│   └── w2.go               # W2Document, W2Wages, W2Box12Item, W2Employer/Employee
├── finance/            # Pure deterministic financial math & IPS compliance engine
│   ├── portfolio.go        # CalculateDrift (allocation bands, unclassified holdings)
│   ├── action.go           # DraftRebalanceAction (deterministic rebalance order sizing)
│   ├── spending.go         # CalculateSpendingMetrics & dual-condition anomaly detection
│   ├── onboarding.go       # BuildIPSFromProfile & risk-tier allocation templates
│   ├── equity.go           # CalculateDCFValuation & fundamental ratios
│   ├── suitability.go      # AssessSuitability (buy/add/hold/trim/avoid vs IPS)
│   └── rules.go            # CheckAllRules (5 fail-closed IPS compliance rules) & ComputeRequiresHumanApproval
├── market/             # External financial data providers & caching
│   ├── sec_edgar.go        # SEC EDGAR XBRL company facts client
│   ├── fundamentals.go     # FundamentalsProvider (+ offline mock)
│   ├── cache.go            # In-memory TTL cache
│   └── quote.go            # QuoteProvider (Alpaca paper quote + fallback)
├── alpaca/             # Paper-trading-only Alpaca REST order executor
│   └── executor.go         # PaperExecutor (hard-guards against live api.alpaca.markets)
├── mcpserver/          # Read-only MCP tool server (modelcontextprotocol/go-sdk)
│   └── server.go           # 7 read-only tools + flat ToolSpec export for Agent Registry
├── documentai/         # Form W-2 parsing via Google Cloud Document AI (+ offline mock)
├── store/              # Firestore repository (transactional CRUD, ISO timestamp fallback, audit log)
└── bigquery/           # BigQuery SQL sandboxing (user-scoped CTEs) & CSV streaming inserter
```

---

## Key Design Invariants

- **Deterministic Financial Math (`pkg/finance`):** LLMs never compute portfolio drift, order quantities, DCF intrinsic values, or IPS rule checks mentally. Both `frontend/server/` (for synchronous REST endpoints and fail-closed HITL checks) and `cmd/mcp-server/` (for agent tool calls) import the exact same `pkg/finance` functions.
- **Read-Only MCP Boundary (`pkg/mcpserver`):** Accepts a narrow read-only store interface (`GetActiveIPS`, `GetHoldings`, `GetLiabilities`, `GetSpendingReport`, `GetDriftReport`) and holds zero write or brokerage dependencies.
- **Paper-Trading Guard (`pkg/alpaca`):** `NewPaperExecutor` explicitly refuses any non-paper `api.alpaca.markets` endpoint and uses `client_order_id = action.ActionID` for idempotency.
- **Schema Synchronization:** Verified in CI via [`scripts/sync-schemas.sh`](../scripts/sync-schemas.sh).

## Testing

```bash
go test ./pkg/... ./cmd/... -cover
```
