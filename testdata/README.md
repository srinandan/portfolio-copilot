# Input Data Formats

This directory contains the canonical seed fixtures for Portfolio Copilot and documents each supported input format.

Portfolio Copilot ingests data into two stores:

| Input | Format | Destination | Fixture |
|---|---|---|---|
| **Account transactions** | CSV | BigQuery (`portfolio_copilot.<table>`) | `checking_transactions.csv` |
| **Holdings** | JSON | Firestore (`holdings/<user_id>`) | `holdings.json` |
| **Liabilities** | JSON | Firestore (`liabilities/<user_id>`) | `liabilities.json` |
| **Investment Policy Statement (IPS)** | JSON | Firestore (`ips/<ips_id>_v<version>`) | `ips.json` |
| **User Profile** | JSON | Firestore (`user_profiles/<user_id>`) | `user_profile.json` |
| **Drift Report** | JSON | Firestore (`drift_reports/<user_id>`) | `drift_report.json` |
| **Spending Report** | JSON | Firestore (`spending_reports/<user_id>`) | `spending_report.json` |
| **Form W-2** | PDF | Document AI to Firestore (`w2_documents/<doc_id>`) | `w2_alex_mercer.pdf` |

Transactions use CSV; holdings, liabilities, user profiles, reports, and IPS records use JSON validated against [`/schemas`](../schemas).

Load all fixtures or run offline validation:

```bash
./scripts/load_test_data.sh <PROJECT_ID> <REGION>

# Validate fixtures against /schemas without uploading
python3 scripts/load_test_data.py --dry-run
```

See [`install/README.md`](../install/README.md) for the full setup sequence.

## 1. Account Transactions (CSV)

Transaction history feeds spending categorization, savings rate, reserve months, and anomaly detection. `setup_bigquery.sh` creates `portfolio_copilot.checking_transactions`, and `load_test_data.py` loads CSV files with `WRITE_TRUNCATE` against a fixed schema. Column order and the single UTF-8 header row must match the table below.

| # | Column | Type | Required | Notes |
|---|---|---|---|---|
| 1 | `user_id` | STRING | Yes | Owner of the row used to scope queries. |
| 2 | `transaction_date` | DATE | Yes | `YYYY-MM-DD`. |
| 3 | `amount` | FLOAT64 | Yes | Signed value (positive for inflow, negative for outflow). |
| 4 | `description` | STRING | Optional | Raw statement description. |
| 5 | `raw_category` | STRING | Optional | Institution category before normalization. |
| 6 | `normalized_category` | STRING | Yes | Standard taxonomy value listed below. |

`account_type` appears in [`account-transaction.schema.json`](../schemas/account-transaction.schema.json) rather than as a BigQuery table column; choose the target table (`checking_transactions`) to identify the account.

Standard `normalized_category` values (`income` for inflows; all others represent outflows):

```text
income · housing · utilities · groceries · dining · transportation ·
entertainment · subscriptions · healthcare · travel · shopping ·
transfers · fees · other
```

Example (`checking_transactions.csv`):

```csv
user_id,transaction_date,amount,description,raw_category,normalized_category
demo_user,2026-05-01,6000.00,EMPLOYER PAYROLL DIRECT DEP,Income,income
demo_user,2026-05-02,-2000.00,MAIN STREET APARTMENTS RENT,Mortgage & Rent,housing
demo_user,2026-05-05,-150.00,CITY POWER & WATER,Utilities,utilities
demo_user,2026-05-08,-245.50,WHOLE FOODS MARKET #102,Groceries,groceries
demo_user,2026-05-12,-15.00,NETFLIX.COM STREAMING,Entertainment,subscriptions
```

## 2. Liabilities (JSON)

Current debts (credit cards, mortgage, loans) are stored at Firestore `liabilities/<user_id>` and overwritten as balances change. Schema: [`liabilities.schema.json`](../schemas/liabilities.schema.json).

Top-level fields: `user_id`, `as_of` (RFC 3339), `liabilities` (array), and `total_liabilities_usd` (sum of balances). Each liability requires `liability_id`, `type`, `balance_usd`, and `minimum_payment_usd`.

| Field | Type | Notes |
|---|---|---|
| `liability_id` | string | Stable identifier such as `liab_cc_001`. |
| `type` | enum | `credit_card`, `mortgage`, `auto_loan`, `student_loan`, `heloc`, or `other`. |
| `description` | string | Label such as `"Premium Rewards Card"`. |
| `balance_usd` | number | Non-negative outstanding balance. |
| `interest_rate_percent` | number | Non-negative self-reported APR. |
| `minimum_payment_usd` | number | Non-negative minimum monthly payment. |

```json
{
  "user_id": "demo_user",
  "as_of": "2026-08-01T00:00:00Z",
  "liabilities": [
    {
      "liability_id": "liab_cc_001",
      "type": "credit_card",
      "description": "Premium Rewards Card",
      "balance_usd": 4500,
      "interest_rate_percent": 24.99,
      "minimum_payment_usd": 150
    }
  ],
  "total_liabilities_usd": 4500
}
```

## 3. Holdings (JSON)

Current portfolio positions are stored at Firestore `holdings/<user_id>` and overwritten as holdings change. Schema: [`holdings.schema.json`](../schemas/holdings.schema.json).

Top-level fields: `user_id`, `as_of` (RFC 3339), `positions` (array), `cash_usd`, and `total_value_usd` (sum of position market values plus cash, used as the denominator for drift and concentration checks). Each position requires `ticker`, `quantity`, `asset_class`, and `market_value_usd`.

| Field | Type | Notes |
|---|---|---|
| `ticker` | string | Ticker symbol such as `VTI`. |
| `quantity` | number | Non-negative shares or units held. |
| `asset_class` | string | Must match an IPS `target_allocation` asset class (for example `Equity`, `Bonds`, `Crypto`). |
| `market_value_usd` | number | Non-negative current market value. |
| `account_type` | enum | `taxable` or `retirement`. |

```json
{
  "user_id": "demo_user",
  "as_of": "2026-08-01T00:00:00Z",
  "positions": [
    { "ticker": "VTI", "quantity": 400, "asset_class": "Equity", "market_value_usd": 110000, "account_type": "taxable" },
    { "ticker": "BND", "quantity": 400, "asset_class": "Bonds", "market_value_usd": 35000, "account_type": "taxable" }
  ],
  "cash_usd": 20000,
  "total_value_usd": 165000
}
```

## 4. Investment Policy Statement (JSON)

The IPS defines the target allocation bands and governance constraints used across drift analysis and trade review. Revisions are append-only: updating a policy writes a new document at `ips/<ips_id>_v<version>` and marks the prior version `superseded`. Schema: [`ips.schema.json`](../schemas/ips.schema.json) and [`docs/spec/03-contracts.md`](../docs/spec/03-contracts.md).

Primary fields: `ips_id`, `user_id`, `version`, `status` (`active` or `superseded`), `risk_tolerance`, `time_horizon_years`, `goals[]`, `liquidity_needs`, `target_allocation[]` (`target_percent`, `min_percent`, `max_percent`), and `constraints` (`concentration_limit_percent`, `excluded_tickers`, `excluded_sectors`). See `ips.json` for a full fixture.

## 5. User Profile (JSON)

User demographic, employment, family, retirement timeline, and financial goal notes are edited in the Profile and Policy Hub (`/profile`) and stored at Firestore `user_profiles/<user_id>`. Schema: [`user-profile.schema.json`](../schemas/user-profile.schema.json).

Primary fields: `user_id`, `full_name`, `email`, `date_of_birth`, `age`, `marital_status`, `dependents_count`, `family_members[]`, `employment_status`, `occupation`, `annual_income_usd`, `target_retirement_age`, `monthly_housing_payment_usd`, `risk_tolerance_notes`, `financial_goals_notes`, and `updated_at`.

```json
{
  "user_id": "demo_user",
  "full_name": "Alex Mercer",
  "email": "alex.mercer@example.com",
  "date_of_birth": "1980-06-15",
  "age": 46,
  "marital_status": "married",
  "dependents_count": 2,
  "employment_status": "employed",
  "occupation": "Staff Systems Engineer",
  "annual_income_usd": 220000,
  "target_retirement_age": 61,
  "monthly_housing_payment_usd": 4200,
  "risk_tolerance_notes": "Comfortable with moderate volatility in pursuit of long-term capital appreciation; prefers broad-market index funds.",
  "financial_goals_notes": "Build a $1.5M nest egg for retirement by 2041 and maintain 6 months of liquid emergency reserves.",
  "updated_at": "2026-08-01T00:00:00Z"
}
```

## 6. Form W-2 (PDF)

`w2_alex_mercer.pdf` is a synthetic Form W-2 sample used to test W-2 ingestion through Document AI (`POST /api/profile/w2/upload`). The backend masks SSNs to `***-**-XXXX` before writing to Firestore `w2_documents/<doc_id>`. All values are fictitious test data matching the offline `MockW2Parser` (`pkg/documentai/mock.go`).

| W-2 box | Field | Value |
|---|---|---|
| None | Tax year | `2025` |
| a | Employee SSN | `123-45-4589` (stored masked as `***-**-4589`) |
| b | Employer EIN | `12-3456789` |
| c | Employer | Acme Corporation, 500 Roadrunner Way, San Jose, CA 95110 |
| e/f | Employee | Alex Mercer, 1024 Mission Street, San Francisco, CA 94103 |
| 1 | Wages, tips, other comp. | `220,000.00` |
| 2 | Federal income tax withheld | `38,450.00` |
| 3 / 4 | Social security wages / tax | `168,600.00` / `10,453.20` |
| 5 / 6 | Medicare wages / tax | `220,000.00` / `3,190.00` |
| 12a / 12b | Code D (401k) / Code W (HSA) | `23,000.00` / `4,150.00` |
| 13 | Retirement plan | Checked |
| 14 | Other (CA SDI) | `1,378.48` |
| 15 to 17 | State (CA) wages / tax | `220,000.00` / `18,250.00` |
| 18 to 20 | Local (San Francisco) wages / tax | `220,000.00` / `0.00` |

Regenerate the sample PDF (keep it aligned with `pkg/documentai/mock.go`):

```bash
python3 scripts/generate_w2_sample.py   # requires: pip install reportlab
```

## Validation

Run offline fixture validation against `/schemas` without contacting GCP:

```bash
python3 scripts/load_test_data.py --dry-run
```

If this document and a JSON Schema in `/schemas` disagree, the schema is authoritative.
