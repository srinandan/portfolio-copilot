# ADR-0044: Minimal Custom IAM Roles, Group Onboarding, and `appid`-Only Labeling

- **Status:** Accepted
- **Date:** 2026-12-18
- **Related PRs / Issues:** `#467`, `#471`, `#473`, `#475`, `#476`, `#479`
- **Related ADRs:** Extends [ADR-0011](0011-least-privilege-identities.md). Complements [ADR-0038](0038-iap-per-user-isolation-obo-mcp-and-bq-rls.md), [ADR-0040](0040-byo-alpaca-paper-keys-and-optional-execution.md), and [ADR-0042](0042-domain-scoped-mcp-servers-and-bq-obo.md).

## Context

Prior to `v0.10.2`, Portfolio Copilot's service accounts relied on broad predefined GCP IAM roles (`roles/datastore.user`, `roles/datastore.viewer`, `roles/bigquery.dataEditor`, `roles/bigquery.jobUser`, and `roles/cloudtrace.agent`). Those predefined roles granted permissions beyond what each service needs (for example, `roles/bigquery.dataEditor` includes table deletion and dataset mutation permissions, and `roles/datastore.user` applies to every Firestore database in the project unless conditioned).

At the same time:

1. Onboarding or offboarding a human user required updating BigQuery IAM, BigQuery Row Access Policies, and frontend IAP manually across separate scripts.
2. Resources carried overlapping `app=portfolio-copilot` and `appid=portfolio-copilot` labels (or none at all), and the reviewer agent used `portfolio-reviewer-agent` instead of the `portfolio-copilot-*` prefix.
3. BigQuery dataset ACL updates used `bq update --source` without `--etag` (risking silent lost updates on concurrent edits), and several scripts passed OAuth bearer tokens in `curl -H` command-line arguments.

## Decision

### 1. Replace broad predefined roles with seven minimal GA custom IAM roles

`scripts/setup_iam_roles.sh` idempotently creates, updates, and (if soft-deleted) undeletes seven underscore-named project-level custom IAM roles (`--stage=GA`):

| Role ID | Permissions | Scope / condition | Assigned principal(s) |
|---|---|---|---|
| `portfolio_copilot_bq_job` | `bigquery.jobs.create` | Project-level | `portfolio-copilot-frontend-sa`, `portfolio-copilot-spending-sa`, and `group:${COPILOT_USERS_GROUP}` (or individual user) |
| `portfolio_copilot_bq_meta` | `bigquery.datasets.get` | Dataset-level (`portfolio_copilot`) | `portfolio-copilot-spending-sa` |
| `portfolio_copilot_bq_table_reader` | `bigquery.tables.get`, `bigquery.tables.getData` | Table-level (`checking_transactions`) | `portfolio-copilot-spending-sa` (only after verifying an active RAP excludes it), `group:${COPILOT_USERS_GROUP}` (when set) |
| `portfolio_copilot_bq_rw` | `bigquery.datasets.get`, `bigquery.tables.get`, `bigquery.tables.getData`, `bigquery.tables.updateData` | Dataset-level (`portfolio_copilot`) | `portfolio-copilot-frontend-sa` |
| `portfolio_copilot_advisory_fs` | `datastore.entities.get`, `datastore.entities.list` | Conditioned on `databases/(default)` | `portfolio-copilot-advisory-sa` |
| `portfolio_copilot_frontend_fs` | `datastore.databases.get`, `datastore.entities.{create,get,list,update,delete}` | Conditioned on `databases/(default)` | `portfolio-copilot-frontend-sa` |
| `portfolio_copilot_trace_writer` | `cloudtrace.traces.patch` | Project-level | `portfolio-copilot-frontend-sa`, `portfolio-copilot-advisory-sa`, `portfolio-copilot-spending-sa` |

`scripts/setup_mcp_sa.sh` and `scripts/setup_cloudrun.sh` strip the superseded unconditional predefined roles (`roles/datastore.viewer`, `roles/datastore.user`, `roles/bigquery.dataEditor`, `roles/bigquery.dataViewer`, `roles/bigquery.jobUser`, and `roles/cloudtrace.agent`) and call `warn_conditional_legacy_roles` from `scripts/lib_gcp.sh` to report any remaining conditional legacy bindings.

### 2. Single-step user onboarding via `COPILOT_USERS_GROUP`

When `COPILOT_USERS_GROUP` is set (validated against whitespace, quotes, and backslashes), provisioning scripts bind all four user-level controls to `group:${COPILOT_USERS_GROUP}`:

1. `portfolio_copilot_bq_job` (`scripts/setup_iam_roles.sh`).
2. Table-level `portfolio_copilot_bq_table_reader` on `checking_transactions` (`scripts/setup_bigquery.sh`).
3. `roles/iap.httpsResourceAccessor` on `portfolio-copilot-frontend` (`scripts/setup_cloudrun.sh`).
4. BigQuery `user_self_access` Row Access Policy narrowed from `allAuthenticatedUsers` to `group:${COPILOT_USERS_GROUP}` (always ensuring `bff_service_account_access` exists first).

Once `user_self_access` is restricted to a group, re-running `scripts/setup_bigquery.sh` without `COPILOT_USERS_GROUP` fails closed instead of silently widening back to `allAuthenticatedUsers`, unless `ALLOW_ALL_AUTHENTICATED_USERS=true` is explicitly set. Leaving `COPILOT_USERS_GROUP` unset remains supported for single-operator projects (for example, cross-org test environments where creating a group or users in the hosting org is not possible).

### 3. Shared ETag-guarded ACL updates and `0600` `curl` auth files

`scripts/lib_gcp.sh` provides two shared primitives used across setup, deploy, and label scripts:

- `grant_bq_dataset_role`: updates BigQuery dataset ACLs using `bq update --etag` and a `077`-umask temporary file with case-insensitive `userByEmail` matching to avoid overwriting concurrent edits.
- `write_curl_auth_config`: writes `Authorization: Bearer` headers into a `0600` temporary config file consumed via `curl -K` so OAuth tokens never appear in process `argv`.

### 4. Consistent `portfolio-copilot-*` naming and single `appid=portfolio-copilot` label

- Renamed `portfolio-reviewer-agent` to `portfolio-copilot-reviewer-agent` (`#471`) and `portfolio-copilot-mcp` to `portfolio-copilot-advisory-mcp` (`#474`).
- Standardized on a **single** application label, `appid=portfolio-copilot` (plus `component` on Cloud Run services and `commit` where set by Cloud Build), removing the legacy `app=portfolio-copilot` label across templates, Cloud Build configs, BigQuery `jobs.query` runtime labels, setup scripts, and tests (`#479`).
- `scripts/ensure_labels.sh` (`make audit-labels` / `make ensure-labels`) audits (`--check`) and idempotently backfills `appid=portfolio-copilot` while flagging and stripping any leftover `app` label (`--remove-labels=app`, `--clear_label=app`, or `del(.app)`). APIs that do not currently expose or persist labels (such as Agent Registry resources, Agent Identity `AuthProvider`, Firestore databases, IAM roles/service accounts, Cloud KMS keyrings, Cloud DLP inspect templates, Document AI processors, and Cloud Build triggers) are explicitly excluded and listed in script output.

## Consequences

- `portfolio-copilot-advisory-sa` and `portfolio-copilot-frontend-sa` are isolated from `portfolio-copilot-agent`'s dedicated `agent-workspaces` Firestore database via explicit `(default)` IAM conditions, and `portfolio-copilot-spending-sa` holds zero Firestore or Secret Manager permissions.
- Adding or revoking a user in `COPILOT_USERS_GROUP` updates IAP, BigQuery job creation, table-level read access, and RLS membership in one action.
- Operators running GCP cost or inventory queries can filter cleanly on `appid=portfolio-copilot` without reconciling duplicate `app` vs `appid` keys.
- Verified offline by `scripts/test_iam_roles.py` and `scripts/test_ensure_labels.py`.
