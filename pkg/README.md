# Shared Go Packages

This directory holds the shared Go core consumed by both the Go BFF (`frontend/server/`) and the read-only Cloud Run MCP server (`cmd/mcp-server/`).

## Package Layout

```text
pkg/
├── contracts/          # Go models matching /schemas JSON schemas and TypeScript types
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
├── finance/            # Deterministic financial math and IPS compliance engine
│   ├── portfolio.go        # CalculateDrift (allocation bands, unclassified holdings)
│   ├── action.go           # DraftRebalanceAction (deterministic order sizing)
│   ├── spending.go         # CalculateSpendingMetrics and dual-condition anomaly checks
│   ├── onboarding.go       # BuildIPSFromProfile and risk-tier allocation templates
│   ├── equity.go           # CalculateDCFValuation and fundamental ratios
│   ├── suitability.go      # AssessSuitability (buy/add/hold/trim/avoid vs IPS)
│   └── rules.go            # CheckAllRules (5 fail-closed IPS compliance rules)
├── market/             # External financial data providers and caching
│   ├── sec_edgar.go        # SEC EDGAR XBRL company facts client
│   ├── fundamentals.go     # FundamentalsProvider and offline mock
│   ├── cache.go            # In-memory TTL cache
│   └── quote.go            # QuoteProvider (Alpaca paper quote and fallback)
├── alpaca/             # Paper-trading-only Alpaca REST order executor
│   └── executor.go         # PaperExecutor (refuses live api.alpaca.markets endpoints)
├── mcpserver/          # Read-only MCP tool server (modelcontextprotocol/go-sdk)
│   └── server.go           # 7 read-only tools and flat ToolSpec export for Agent Registry
├── documentai/         # Form W-2 parsing via Document AI and offline mock
├── store/              # Firestore repository (transactional CRUD and audit log)
└── bigquery/           # User-scoped BigQuery queries and CSV streaming inserter
```

## Design Invariants

- **Deterministic financial math:** Models do not compute portfolio drift, order quantities, DCF intrinsic values, or IPS rule checks in prose. Both the Go BFF and the MCP server import the same `pkg/finance` functions.
- **Read-only MCP boundary:** `pkg/mcpserver` accepts a narrow read-only store interface (`GetActiveIPS`, `GetHoldings`, `GetLiabilities`, `GetSpendingReport`, `GetDriftReport`) and holds no write or brokerage dependencies.
- **Paper-trading guard:** `NewPaperExecutor` rejects any live Alpaca brokerage endpoint and attaches the action ID as the idempotency key on submitted orders.
- **Schema synchronization:** CI verifies `/schemas` against `pkg/store/schemas` through [`scripts/sync-schemas.sh`](../scripts/sync-schemas.sh).

## Testing

```bash
go test ./pkg/... ./cmd/... -cover
```
