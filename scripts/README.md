# Automation Scripts

Operational scripts for GCP provisioning, Cloud Run deployment, Agent Registry management, and demo data loading.

## Infrastructure Setup

| Script | Description | Usage |
|---|---|---|
| [`setup_all.sh`](setup_all.sh) | Runs base GCP setup (secrets, BigQuery, Firestore, service accounts, Cloud KMS key, Document AI, Model Armor, and skill registration). | `./scripts/setup_all.sh <PROJECT_ID> <REGION>` |
| [`setup_secrets.sh`](setup_secrets.sh) | Creates Secret Manager secrets (including `REVIEWER_SCOPE_HMAC_KEY` for scoped headless Reviewer calls). | `./scripts/setup_secrets.sh <PROJECT_ID>` |
| [`setup_kms.sh`](setup_kms.sh) | Creates the regional Cloud KMS symmetric key (`portfolio-copilot/user-broker-credentials`), granting `roles/cloudkms.cryptoKeyEncrypterDecrypter` to `portfolio-copilot-frontend-sa` and decrypt-only `roles/cloudkms.cryptoKeyDecrypter` to `portfolio-copilot-advisory-sa` for per-user Alpaca paper keys. | `make setup-kms` |
| [`setup_bigquery.sh`](setup_bigquery.sh) | Creates BigQuery dataset `portfolio_copilot` and table `checking_transactions`. | `./scripts/setup_bigquery.sh <PROJECT_ID>` |
| [`setup_firestore.sh`](setup_firestore.sh) | Provisions the default Firestore database in Native mode. | `./scripts/setup_firestore.sh <PROJECT_ID> <REGION>` |
| [`setup_cloudrun.sh`](setup_cloudrun.sh) | Creates `portfolio-copilot-frontend-sa` and grants its project roles. | `./scripts/setup_cloudrun.sh <PROJECT_ID> <REGION>` |
| [`lib_gcp.sh`](lib_gcp.sh) | Shared Bash helpers for ETag-guarded BigQuery dataset ACL grants, `0600` `curl -K` auth config files, and conditional legacy IAM binding warnings. | sourced by `scripts/*.sh` |
| [`setup_iam_roles.sh`](setup_iam_roles.sh) | Idempotently creates/updates the 7 minimal custom IAM roles (`portfolio_copilot_*`) and optionally grants `portfolio_copilot_bq_job` to `COPILOT_USERS_GROUP`. | `./scripts/setup_iam_roles.sh <PROJECT_ID>` |
| [`setup_mcp_sa.sh`](setup_mcp_sa.sh) | Creates `portfolio-copilot-advisory-sa` and `portfolio-copilot-spending-sa` with scoped minimal custom IAM roles (removing superseded predefined roles). | `./scripts/setup_mcp_sa.sh <PROJECT_ID>` |
| [`setup_documentai.sh`](setup_documentai.sh) | Enables Document AI, grants frontend SA permissions, and resolves or creates the Form W-2 processor. | `./scripts/setup_documentai.sh <PROJECT_ID> <LOCATION>` |
| [`setup_processor.go`](setup_processor.go) | Go helper that resolves or creates the Form W-2 Document AI processor ID. | `go run ./scripts/setup_processor.go -project=<PROJECT_ID> -location=<LOCATION>` |
| [`setup_model_armor.sh`](setup_model_armor.sh) | Configures project Model Armor floor settings and the self-contained regional `portfolio-copilot` template (backed by a Cloud DLP inspect template). | `./scripts/setup_model_armor.sh [PROJECT_ID] [ENABLE_MODEL_ARMOR] [ENFORCEMENT_MODE]` |
| [`setup_cloudbuild_triggers.sh`](setup_cloudbuild_triggers.sh) | Configures Developer Connect GitHub tag triggers for `advisory-mcp`, `spending-mcp`, `copilot`, `reviewer`, and `frontend` Cloud Build pipelines (requires `OBO_ALLOWED_CLIENT_IDS` and `SEC_EDGAR_USER_AGENT`). | `OBO_ALLOWED_CLIENT_IDS=... SEC_EDGAR_USER_AGENT=... ./scripts/setup_cloudbuild_triggers.sh <PROJECT_ID> <REGION>` |
| [`ensure_labels.sh`](ensure_labels.sh) | Audits (`--check`) or idempotently backfills `appid=portfolio-copilot` (removing legacy `app`, plus `component` on Cloud Run services) across all label-capable GCP resources. | `make audit-labels` / `make ensure-labels` |

## Deployments and Bindings

| Script | Description | Usage |
|---|---|---|
| [`deploy_mcp.sh`](deploy_mcp.sh) | Ensures `portfolio-copilot-advisory-sa` and `portfolio-copilot-spending-sa` exist and deploys private read-only `portfolio-copilot-advisory-mcp` or `portfolio-copilot-spending-mcp` (`advisory\|spending`). | `make deploy-mcp` |
| [`deploy_frontend.sh`](deploy_frontend.sh) | Validates all substitutions and deploys `portfolio-copilot-frontend` (Vue SPA + Go BFF) to Cloud Run via `frontend/cloudbuild.yaml` (invoked by `make deploy-frontend`). | `make deploy-frontend` |
| [`deploy_copilot_agent.sh`](deploy_copilot_agent.sh) | Builds and deploys `portfolio-copilot-agent` on Cloud Run with IAP, GEAP sessions, Model Armor, pinned source agent URN, and per-caller `OBO_TRUSTED_ASSERTION_CALLERS` / `OBO_DIRECT_CALLER_CALLBACK_ONLY` / `OBO_ALLOWED_CONTINUE_URIS` configuration (JSON-quoted YAML rendering). | `make deploy-copilot-agent` |
| [`deploy_reviewer_agent.sh`](deploy_reviewer_agent.sh) | Builds and deploys independent read-only `portfolio-copilot-reviewer-agent` on Cloud Run with IAP and direct Cloud Run IAM MCP access. | `make deploy-reviewer-agent` |
| [`setup_copilot_bindings.sh`](setup_copilot_bindings.sh) | Grants `portfolio-copilot-agent` SPIFFE Agent Identity roles, scoped GEAP editor access, MCP invoker IAM, Native Cloud Run IAP `programmaticClients`, Cloud KMS access on `user-broker-credentials` (encrypt/decrypt for `frontend-sa`, decrypt-only for `advisory-sa`), and Agent Registry MCP bindings. | `MCP_AUTH_PROVIDER=... make bind-copilot-agent` |
| [`setup_reviewer_bindings.sh`](setup_reviewer_bindings.sh) | Grants least-privilege Agent Identity IAM, scoped GEAP editor access, read-only MCP invoker IAM, and Native Cloud Run IAP `programmaticClients` for `portfolio-copilot-reviewer-agent`. | `make bind-reviewer-agent` |
| [`deploy_gchat.sh`](deploy_gchat.sh) | Deploys the unmodified `agent-harness-gchat` image as private Cloud Run service `portfolio-copilot-gchat` using `portfolio-copilot-gchat-sa` (overridable via `GCHAT_RUNTIME_SA`), granting telemetry export roles (`telemetry.writer`, `logging.logWriter`, `serviceusage.serviceUsageConsumer`), self `roles/iam.serviceAccountTokenCreator` for `sa_jwt` (with fail-closed simulator and `cloud_run_iam` guards), IAP access to `portfolio-copilot-agent` (preserving custom OAuth clients), and declarative `roles/run.invoker` for the Workspace Add-on service agent. | `make deploy-gchat` |
| [`configure_gchat_app.sh`](configure_gchat_app.sh) | Enables `chat.googleapis.com` and `gsuiteaddons.googleapis.com` on `GCHAT_CHAT_PROJECT_ID` and updates the Google Workspace Add-on Chat app config (`/new`, `/help`, `/status`) pointing at `portfolio-copilot-gchat`. | `make configure-gchat` |

## Agent Registry

| Script | Description | Usage |
|---|---|---|
| [`register_mcp.sh`](register_mcp.sh) | Exports flat tool schemas from `cmd/mcp-server --print-tool-spec` and registers `portfolio-copilot-advisory-mcp` or `portfolio-copilot-spending-mcp` (`advisory\|spending`) in Agent Registry using `--mcp-server-spec-type=tool-spec`. | `make register-mcp` |
| [`register_all_skills.sh`](register_all_skills.sh) | Packages and registers all 8 runtime skills from `skills/` in Agent Registry (`global`) as `private-<skill-name>`. | `make register-skills` |
| [`register_skill.sh`](register_skill.sh) | Registers or pushes a new revision for a single skill in Agent Registry. | `./scripts/register_skill.sh <skill-name> <PROJECT_ID> global` |
| [`revoke_skill.sh`](revoke_skill.sh) | Disables a skill in Agent Registry for live revocation demos. | `./scripts/revoke_skill.sh <skill-name>` |
| [`restore_skill.sh`](restore_skill.sh) | Restores a revoked skill to active state in Agent Registry. | `./scripts/restore_skill.sh <skill-name>` |

## Data Loading and Utilities

| Script | Description | Usage |
|---|---|---|
| [`load_test_data.sh`](load_test_data.sh) / [`load_test_data.py`](load_test_data.py) | Validates fixtures against `/schemas` and seeds BigQuery and Firestore (`--dry-run` supported). | `make load-testdata` |
| [`sync-schemas.sh`](sync-schemas.sh) | Syncs `/schemas` to `pkg/store/schemas` and checks for drift (`--check`). | `./scripts/sync-schemas.sh --check` |
| [`generate_w2_sample.py`](generate_w2_sample.py) | Generates synthetic Form W-2 PDFs for testing Document AI ingestion. | `python3 scripts/generate_w2_sample.py` |
