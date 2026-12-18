# ADR-0044: Custom IAM Roles and Resource Labeling

- Status: Accepted
- Date: 2026-12-18
- Related PRs and issues: `#467`, `#471`, `#473`, `#475`, `#476`, `#479`
- Related ADRs: extends [ADR-0011](0011-least-privilege-identities.md). Complements [ADR-0038](0038-iap-per-user-isolation-obo-mcp-and-bq-rls.md), [ADR-0040](0040-byo-alpaca-paper-keys-and-optional-execution.md), and [ADR-0042](0042-domain-scoped-mcp-servers-and-bq-obo.md).

## Context and operational problems

Before `v0.10.2`, Portfolio Copilot's service accounts relied on broad predefined GCP IAM roles (`roles/datastore.user`, `roles/datastore.viewer`, `roles/bigquery.dataEditor`, `roles/bigquery.jobUser`, and `roles/cloudtrace.agent`). Those roles granted excess permissions: `roles/bigquery.dataEditor` includes table deletion and dataset mutation, and `roles/datastore.user` applies to all Firestore databases in the project unless conditioned.

Three operational gaps compounded the broad IAM grants:

1. Onboarding or offboarding a human user required updating BigQuery IAM, BigQuery Row Access Policies (RAP), and frontend IAP manually across separate scripts.
2. Resources carried overlapping `app=portfolio-copilot` and `appid=portfolio-copilot` labels (or none), and the reviewer agent used `portfolio-reviewer-agent` instead of the `portfolio-copilot-*` prefix.
3. BigQuery dataset ACL updates used `bq update --source` without `--etag` (risking lost updates on concurrent edits), and several scripts passed OAuth bearer tokens in `curl -H` command-line arguments.

## Minimal IAM roles and labeling

**Seven minimal GA custom IAM roles replace broad predefined roles, `COPILOT_USERS_GROUP` consolidates user onboarding into one binding, and `appid=portfolio-copilot` becomes the single application label.**

`scripts/setup_iam_roles.sh` idempotently creates, updates, and (if soft-deleted) undeletes seven snake-case project-level custom IAM roles (`--stage=GA`):

| Role ID | Permissions | Scope or condition | Assigned principal(s) |
|---|---|---|---|
| `portfolio_copilot_bq_job` | `bigquery.jobs.create` | Project-level | `portfolio-copilot-frontend-sa`, `portfolio-copilot-spending-sa`, and `group:${COPILOT_USERS_GROUP}` (or individual user) |
| `portfolio_copilot_bq_meta` | `bigquery.datasets.get` | Dataset-level (`portfolio_copilot`) | `portfolio-copilot-spending-sa` |
| `portfolio_copilot_bq_table_reader` | `bigquery.tables.get`, `bigquery.tables.getData` | Table-level (`checking_transactions`) | `portfolio-copilot-spending-sa` (only after verifying an active RAP excludes it), `group:${COPILOT_USERS_GROUP}` (when set) |
| `portfolio_copilot_bq_rw` | `bigquery.datasets.get`, `bigquery.tables.get`, `bigquery.tables.getData`, `bigquery.tables.updateData` | Dataset-level (`portfolio_copilot`) | `portfolio-copilot-frontend-sa` |
| `portfolio_copilot_advisory_fs` | `datastore.entities.get`, `datastore.entities.list` | Conditioned on `databases/(default)` | `portfolio-copilot-advisory-sa` |
| `portfolio_copilot_frontend_fs` | `datastore.databases.get`, `datastore.entities.{create,get,list,update,delete}` | Conditioned on `databases/(default)` | `portfolio-copilot-frontend-sa` |
| `portfolio_copilot_trace_writer` | `cloudtrace.traces.patch` | Project-level | `portfolio-copilot-frontend-sa`, `portfolio-copilot-advisory-sa`, `portfolio-copilot-spending-sa` |

`scripts/setup_mcp_sa.sh` and `scripts/setup_cloudrun.sh` strip the superseded unconditional predefined roles (`roles/datastore.viewer`, `roles/datastore.user`, `roles/bigquery.dataEditor`, `roles/bigquery.dataViewer`, `roles/bigquery.jobUser`, and `roles/cloudtrace.agent`) and call `warn_conditional_legacy_roles` from `scripts/lib_gcp.sh` to report any remaining conditional legacy bindings.

When `COPILOT_USERS_GROUP` is set (validated against whitespace, quotes, and backslashes), provisioning scripts bind four user-level controls to `group:${COPILOT_USERS_GROUP}`:

1. `portfolio_copilot_bq_job` (`scripts/setup_iam_roles.sh`).
2. Table-level `portfolio_copilot_bq_table_reader` on `checking_transactions` (`scripts/setup_bigquery.sh`).
3. `roles/iap.httpsResourceAccessor` on `portfolio-copilot-frontend` (`scripts/setup_cloudrun.sh`).
4. BigQuery `user_self_access` RAP narrowed from `allAuthenticatedUsers` to `group:${COPILOT_USERS_GROUP}`, after verifying `bff_service_account_access` exists.

Once `user_self_access` is restricted to a group, re-running `scripts/setup_bigquery.sh` without `COPILOT_USERS_GROUP` fails closed instead of widening back to `allAuthenticatedUsers`, unless `ALLOW_ALL_AUTHENTICATED_USERS=true` is explicitly set. Leaving `COPILOT_USERS_GROUP` unset remains supported for single-operator projects (for example, cross-org test environments where you cannot create a group in the hosting org).

- `scripts/lib_gcp.sh` adds two helpers used across setup, deploy, and label scripts: `grant_bq_dataset_role` (updates BigQuery dataset ACLs with `bq update --etag`, a `077`-umask temporary file, and case-insensitive `userByEmail` matching to avoid overwriting concurrent edits) and `write_curl_auth_config` (writes `Authorization: Bearer` headers into a `0600` temporary config file consumed via `curl -K` so OAuth tokens stay out of process `argv`).
- We renamed `portfolio-reviewer-agent` to `portfolio-copilot-reviewer-agent` (`#471`) and `portfolio-copilot-mcp` to `portfolio-copilot-advisory-mcp` (`#474`), and standardized on a single application label, `appid=portfolio-copilot` (plus `component` on Cloud Run services and `commit` where Cloud Build sets it), removing `app=portfolio-copilot` across templates, Cloud Build configs, BigQuery `jobs.query` runtime labels, setup scripts, and tests (`#479`).
- `scripts/ensure_labels.sh` (`make audit-labels` and `make ensure-labels`) audits (`--check`) and idempotently backfills `appid=portfolio-copilot` while flagging and stripping any leftover `app` label (`--remove-labels=app`, `--clear_label=app`, or `del(.app)`). APIs that do not expose or persist labels (Agent Registry resources, Agent Identity `AuthProvider`, Firestore databases, IAM roles and service accounts, Cloud KMS keyrings, Cloud DLP inspect templates, Document AI processors, and Cloud Build triggers) are excluded and listed in script output.

## Consequences and offline verification

- `portfolio-copilot-advisory-sa` and `portfolio-copilot-frontend-sa` cannot reach `portfolio-copilot-agent`'s dedicated `agent-workspaces` Firestore database because of explicit `(default)` IAM conditions, and `portfolio-copilot-spending-sa` holds zero Firestore or Secret Manager permissions.
- Adding or revoking a user in `COPILOT_USERS_GROUP` updates IAP, BigQuery job creation, table-level read access, and RAP membership in one action.
- Operators running GCP cost or inventory queries filter on `appid=portfolio-copilot` without reconciling duplicate `app` and `appid` keys.
- `scripts/test_iam_roles.py` and `scripts/test_ensure_labels.py` verify these invariants offline.
