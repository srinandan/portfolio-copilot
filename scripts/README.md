# Automation and Infrastructure Scripts (`scripts/`)

Operational, provisioning, deployment, Agent Registry, and test-data scripts for **Portfolio Copilot**.

---

## 1. Environment & Infrastructure Setup

| Script | Description | Usage |
|---|---|---|
| [`setup_all.sh`](setup_all.sh) | Runs end-to-end base GCP setup (secrets, BigQuery, Firestore, Cloud Run frontend SA, MCP SA, Document AI, Model Armor, and skill registration). | `./scripts/setup_all.sh <PROJECT_ID> <REGION>` |
| [`setup_secrets.sh`](setup_secrets.sh) | Creates Secret Manager secrets (`ALPACA_API_KEY_ID`, `ALPACA_API_SECRET`) with placeholder values. | `./scripts/setup_secrets.sh <PROJECT_ID>` |
| [`setup_bigquery.sh`](setup_bigquery.sh) | Creates BigQuery dataset `portfolio_copilot` and `checking_transactions` table. | `./scripts/setup_bigquery.sh <PROJECT_ID>` |
| [`setup_firestore.sh`](setup_firestore.sh) | Provisions the default Firestore database in Native mode. | `./scripts/setup_firestore.sh <PROJECT_ID> <REGION>` |
| [`setup_cloudrun.sh`](setup_cloudrun.sh) | Creates the dedicated `portfolio-copilot-frontend-sa` service account and grants its roles. | `./scripts/setup_cloudrun.sh <PROJECT_ID> <REGION>` |
| [`setup_mcp_sa.sh`](setup_mcp_sa.sh) | Creates the dedicated read-only `portfolio-copilot-mcp-sa` service account (`roles/datastore.viewer`, `roles/cloudtrace.agent`). | `./scripts/setup_mcp_sa.sh <PROJECT_ID>` |
| [`setup_documentai.sh`](setup_documentai.sh) | Enables Document AI, grants frontend SA permissions, and creates/reuses the US Form W-2 processor via `setup_processor.go`. | `./scripts/setup_documentai.sh <PROJECT_ID> <LOCATION>` |
| [`setup_processor.go`](setup_processor.go) | Go helper resolving or creating the Form W-2 Document AI processor ID. | `go run ./scripts/setup_processor.go -project=<PROJECT_ID> -location=<LOCATION>` |
| [`setup_model_armor.sh`](setup_model_armor.sh) | Configures project-wide Model Armor Floor Settings and regional DLP/Model Armor templates (`uv run --with google-auth --with httpx`). | `./scripts/setup_model_armor.sh [PROJECT_ID] [ENABLE_MODEL_ARMOR] [ENFORCEMENT_MODE]` |
| [`setup_cloudbuild_triggers.sh`](setup_cloudbuild_triggers.sh) | Configures Developer Connect GitHub triggers for `mcp`, `copilot`, and `frontend` Cloud Build pipelines. | `./scripts/setup_cloudbuild_triggers.sh <PROJECT_ID> <REGION>` |

---

## 2. Cloud Run Deployments & IAM / IAP / Bindings

| Script | Description | Usage |
|---|---|---|
| [`deploy_mcp.sh`](deploy_mcp.sh) | Ensures `portfolio-copilot-mcp-sa` and deploys private read-only `portfolio-copilot-mcp` via `deploy/cloudbuild.mcp.yaml`. | `make deploy-mcp` |
| [`deploy_copilot_agent.sh`](deploy_copilot_agent.sh) | Builds thin `portfolio-copilot-agent` image (`FROM agent-harness-brain-base:v0.8.2`) and deploys to Cloud Run with IAP, GEAP, Model Armor, and pinned `AGENT_REGISTRY_SOURCE_AGENT_URN`. | `make deploy-copilot-agent` |
| [`deploy_reviewer_agent.sh`](deploy_reviewer_agent.sh) | Builds thin independent `portfolio-reviewer-agent` image (`FROM agent-harness-brain-base:v0.8.2`) and deploys to Cloud Run with IAP and headless Cloud Run IAM MCP access. | `make deploy-reviewer-agent` |
| [`setup_copilot_bindings.sh`](setup_copilot_bindings.sh) | Grants `portfolio-copilot-agent` SPIFFE Agent Identity roles, `roles/aiplatform.agentContextEditor` on passive GEAP engine, `roles/run.invoker` on MCP, Native Cloud Run IAP (`programmaticClients`), Alpaca secret access on frontend SA, and Agent Registry Bindings (`MCP_AUTH_PROVIDER`, `BQ_AUTH_PROVIDER`). | `MCP_AUTH_PROVIDER=... BQ_AUTH_PROVIDER=... make bind-copilot-agent` |
| [`setup_reviewer_bindings.sh`](setup_reviewer_bindings.sh) | Grants least-privilege Agent Identity IAM, GEAP context editor, read-only MCP invoker, and Native Cloud Run IAP (`programmaticClients`) for `portfolio-reviewer-agent`. | `make bind-reviewer-agent` |

---

## 3. Agent Registry Management

| Script | Description | Usage |
|---|---|---|
| [`register_mcp.sh`](register_mcp.sh) | Exports flat tool spec from `cmd/mcp-server --print-tool-spec` and registers `portfolio-copilot-mcp` in Agent Registry via `gcloud agent-registry services create --mcp-server-spec-type=tool-spec`. | `make register-mcp` |
| [`register_all_skills.sh`](register_all_skills.sh) | Packages and registers/updates all 8 runtime skills from `skills/` in Agent Registry (`global`) as `private-<skill-name>`. | `make register-skills` |
| [`register_skill.sh`](register_skill.sh) | Registers or pushes a new revision for a single skill in Agent Registry. | `./scripts/register_skill.sh <skill-name> <PROJECT_ID> global` |
| [`revoke_skill.sh`](revoke_skill.sh) | Disables/deprecates a skill in Agent Registry for live revocation testing. | `./scripts/revoke_skill.sh <skill-name>` |
| [`restore_skill.sh`](restore_skill.sh) | Restores a revoked skill to active state in Agent Registry. | `./scripts/restore_skill.sh <skill-name>` |

---

## 4. Data Loading, Schema Sync & Utilities

| Script | Description | Usage |
|---|---|---|
| [`load_test_data.sh`](load_test_data.sh) / [`load_test_data.py`](load_test_data.py) | Validates fixtures against `/schemas` and seeds BigQuery and Firestore (`--dry-run` supported). | `make load-testdata` |
| [`sync-schemas.sh`](sync-schemas.sh) | Syncs `/schemas` to `pkg/store/schemas` and checks for drift (`--check`). | `./scripts/sync-schemas.sh --check` |
| [`generate_w2_sample.py`](generate_w2_sample.py) | Generates synthetic IRS Form W-2 PDFs for testing Document AI ingestion. | `python3 scripts/generate_w2_sample.py` |
| [`build_evalsets.py`](build_evalsets.py) | Compiles `.evalset.json` datasets for runtime skills. | `python3 scripts/build_evalsets.py` |
