#!/usr/bin/env bash
# Copyright 2026 Google LLC
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

# Creates the dedicated, strictly read-only Service Accounts for
# portfolio-copilot-advisory-mcp and portfolio-copilot-spending-mcp.
# Usage: ./scripts/setup_mcp_sa.sh [PROJECT_ID] [--grant-dataset-only]
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=scripts/lib_gcp.sh
source "${SCRIPT_DIR}/lib_gcp.sh"
PROJECT_ID="${1:-${PROJECT_ID:-${GOOGLE_CLOUD_PROJECT:-$(gcloud config get-value project 2>/dev/null || true)}}}"
GRANT_DATASET_ONLY="${2:-}"
BIGQUERY_DATASET="${BIGQUERY_DATASET:-portfolio_copilot}"
if [[ -z "${PROJECT_ID}" ]]; then
  echo "Usage: $0 <PROJECT_ID> [--grant-dataset-only]" >&2
  exit 1
fi
if ! [[ "${PROJECT_ID}" =~ ^[a-z][a-z0-9-]{4,28}[a-z0-9]$ ]]; then
  echo "ERROR: invalid PROJECT_ID '${PROJECT_ID}'." >&2
  exit 1
fi
if ! [[ "${BIGQUERY_DATASET}" =~ ^[A-Za-z0-9_]{1,128}$ ]]; then
  echo "ERROR: invalid BIGQUERY_DATASET '${BIGQUERY_DATASET}'." >&2
  exit 1
fi

SPENDING_SA_NAME="portfolio-copilot-spending-sa"
SPENDING_SA_EMAIL="${SPENDING_SA_NAME}@${PROJECT_ID}.iam.gserviceaccount.com"
BQ_JOB_ROLE="projects/${PROJECT_ID}/roles/portfolio_copilot_bq_job"
BQ_META_ROLE="projects/${PROJECT_ID}/roles/portfolio_copilot_bq_meta"
BQ_TABLE_READER_ROLE="projects/${PROJECT_ID}/roles/portfolio_copilot_bq_table_reader"
BIGQUERY_TABLE="checking_transactions"
TRACE_ROLE="projects/${PROJECT_ID}/roles/portfolio_copilot_trace_writer"

verify_table_raps_exclude_spending_sa() {
  local table_ref="${PROJECT_ID}:${BIGQUERY_DATASET}.${BIGQUERY_TABLE}"
  local raps_json
  raps_json="$(bq ls --row_access_policies --format=json "${table_ref}" 2>/dev/null || true)"
  RAPS_JSON="${raps_json}" SPENDING_MEMBER="serviceAccount:${SPENDING_SA_EMAIL}" python3 - <<'PY'
import json
import os
import sys

raw = (os.environ.get("RAPS_JSON") or "").strip()
if not raw:
    print("ERROR: refusing to grant table reader role without at least one active row access policy.", file=sys.stderr)
    sys.exit(1)
try:
    policies = json.loads(raw)
except json.JSONDecodeError as exc:
    print(f"ERROR: could not parse row access policies: {exc}", file=sys.stderr)
    sys.exit(1)
if not isinstance(policies, list) or len(policies) == 0:
    print("ERROR: refusing to grant table reader role without at least one active row access policy.", file=sys.stderr)
    sys.exit(1)

forbidden = os.environ["SPENDING_MEMBER"].lower()
for pol in policies:
    ref = pol.get("rowAccessPolicyReference") or {}
    pid = ref.get("policyId") or "<unknown>"
    grantees = [g.lower() for g in (pol.get("grantees") or [])]
    if forbidden in grantees:
        print(
            f"ERROR: row access policy {pid!r} directly grants access to {os.environ['SPENDING_MEMBER']}; "
            "refusing to bind portfolio_copilot_bq_table_reader.",
            file=sys.stderr,
        )
        sys.exit(1)
PY
}

grant_spending_dataset_meta() {
  if ! gcloud iam service-accounts describe "${SPENDING_SA_EMAIL}" --project="${PROJECT_ID}" &>/dev/null; then
    echo "    NOTE: ${SPENDING_SA_EMAIL} does not exist yet; run ./scripts/setup_mcp_sa.sh ${PROJECT_ID} to grant dataset metadata access."
    return 0
  fi
  if ! gcloud iam roles describe "portfolio_copilot_bq_meta" --project="${PROJECT_ID}" &>/dev/null; then
    echo "    NOTE: custom role portfolio_copilot_bq_meta does not exist yet; run ./scripts/setup_iam_roles.sh ${PROJECT_ID}."
    return 0
  fi
  if ! bq show --project_id="${PROJECT_ID}" "${BIGQUERY_DATASET}" &>/dev/null; then
    echo "    WARNING: BigQuery dataset ${PROJECT_ID}:${BIGQUERY_DATASET} does not exist yet; skipping ${BQ_META_ROLE} dataset grant. Run ./scripts/setup_bigquery.sh ${PROJECT_ID} and re-run ./scripts/setup_mcp_sa.sh ${PROJECT_ID}." >&2
    return 0
  fi

  grant_bq_dataset_role "${PROJECT_ID}" "${BIGQUERY_DATASET}" "${BQ_META_ROLE}" "${SPENDING_SA_EMAIL}"

  local table_ref="${PROJECT_ID}:${BIGQUERY_DATASET}.${BIGQUERY_TABLE}"
  if ! bq show --project_id="${PROJECT_ID}" "${BIGQUERY_DATASET}.${BIGQUERY_TABLE}" &>/dev/null; then
    echo "    NOTE: BigQuery table ${table_ref} does not exist yet; run ./scripts/setup_bigquery.sh ${PROJECT_ID} to create it and grant table-level reader access."
    return 0
  fi
  if ! gcloud iam roles describe "portfolio_copilot_bq_table_reader" --project="${PROJECT_ID}" &>/dev/null; then
    echo "    NOTE: custom role portfolio_copilot_bq_table_reader does not exist yet; run ./scripts/setup_iam_roles.sh ${PROJECT_ID}."
    return 0
  fi
  verify_table_raps_exclude_spending_sa
  echo "    Granting ${BQ_TABLE_READER_ROLE} to ${SPENDING_SA_EMAIL} on table ${BIGQUERY_DATASET}.${BIGQUERY_TABLE}"
  bq add-iam-policy-binding \
    --member="serviceAccount:${SPENDING_SA_EMAIL}" \
    --role="${BQ_TABLE_READER_ROLE}" \
    "${table_ref}" >/dev/null
}

if [[ "${GRANT_DATASET_ONLY}" == "--grant-dataset-only" ]]; then
  grant_spending_dataset_meta
  exit 0
fi

bash "${SCRIPT_DIR}/setup_iam_roles.sh" "${PROJECT_ID}"

# Omitting "-mcp" because GCP service account IDs are capped at 30 chars (this is 29).
SA_NAME="portfolio-copilot-advisory-sa"
SA_EMAIL="${SA_NAME}@${PROJECT_ID}.iam.gserviceaccount.com"

echo "==> Provisioning dedicated read-only service account ${SA_EMAIL}"
if ! gcloud iam service-accounts describe "${SA_EMAIL}" --project="${PROJECT_ID}" &>/dev/null; then
  gcloud iam service-accounts create "${SA_NAME}" \
    --project="${PROJECT_ID}" \
    --display-name="Portfolio Copilot Advisory MCP Server"
else
  echo "    Service account ${SA_EMAIL} already exists."
fi

# Strictly least-privilege custom roles:
# - portfolio_copilot_advisory_fs: read-only Firestore access scoped to (default).
# - portfolio_copilot_trace_writer: export distributed trace spans.
# Explicitly NO Firestore writes, NO Secret Manager Alpaca keys, NO BigQuery roles
# (BigQuery is accessed separately through portfolio-copilot-spending-mcp).
# Decrypt-only roles/cloudkms.cryptoKeyDecrypter on user-broker-credentials is granted
# by scripts/setup_kms.sh (and scripts/setup_copilot_bindings.sh) for per-user Alpaca quotes.
echo "    Granting projects/${PROJECT_ID}/roles/portfolio_copilot_advisory_fs (default DB only) to ${SA_EMAIL}"
gcloud projects add-iam-policy-binding "${PROJECT_ID}" \
  --member="serviceAccount:${SA_EMAIL}" \
  --role="projects/${PROJECT_ID}/roles/portfolio_copilot_advisory_fs" \
  --condition="expression=resource.name=='projects/${PROJECT_ID}/databases/(default)',title=advisory-default-db-only,description=Restrict read-only MCP Firestore access to (default) database" \
  --quiet >/dev/null

echo "    Granting ${TRACE_ROLE} to ${SA_EMAIL}"
gcloud projects add-iam-policy-binding "${PROJECT_ID}" \
  --member="serviceAccount:${SA_EMAIL}" \
  --role="${TRACE_ROLE}" \
  --condition=None \
  --quiet >/dev/null

# Remove superseded broad predefined roles after custom roles are in place.
ADVISORY_LEGACY_ROLES=(roles/datastore.viewer roles/cloudtrace.agent)
for OLD_ROLE in "${ADVISORY_LEGACY_ROLES[@]}"; do
  gcloud projects remove-iam-policy-binding "${PROJECT_ID}" \
    --member="serviceAccount:${SA_EMAIL}" \
    --role="${OLD_ROLE}" \
    --condition=None \
    --quiet >/dev/null 2>&1 || true
done
warn_conditional_legacy_roles "${PROJECT_ID}" "serviceAccount:${SA_EMAIL}" "${ADVISORY_LEGACY_ROLES[@]}"

echo "==> ${SA_EMAIL} ready."

# portfolio-copilot-spending-sa (29 chars, within GCP's 30-char SA ID limit).
# Strictly least-privilege:
# - portfolio_copilot_bq_job (project-level): bigquery.jobs.create for dryRun validation only.
# - portfolio_copilot_bq_meta (dataset-level): bigquery.datasets.get only.
# - portfolio_copilot_bq_table_reader (table-level): checking_transactions dryRun planning.
# - portfolio_copilot_trace_writer (project-level): export distributed trace spans.
# Explicitly NO Firestore roles, NO REVIEWER_SCOPE_HMAC_KEY secret access, and
# NO BigQuery Row Access Policy on checking_transactions (reads 0 rows).
echo "==> Provisioning dedicated spending MCP service account ${SPENDING_SA_EMAIL}"
if ! gcloud iam service-accounts describe "${SPENDING_SA_EMAIL}" --project="${PROJECT_ID}" &>/dev/null; then
  gcloud iam service-accounts create "${SPENDING_SA_NAME}" \
    --project="${PROJECT_ID}" \
    --display-name="Portfolio Copilot Spending MCP Server"
else
  echo "    Service account ${SPENDING_SA_EMAIL} already exists."
fi

for ROLE in "${BQ_JOB_ROLE}" "${TRACE_ROLE}"; do
  echo "    Granting ${ROLE} to ${SPENDING_SA_EMAIL}"
  gcloud projects add-iam-policy-binding "${PROJECT_ID}" \
    --member="serviceAccount:${SPENDING_SA_EMAIL}" \
    --role="${ROLE}" \
    --condition=None \
    --quiet >/dev/null
done

# Remove superseded broad roles after custom roles are in place.
SPENDING_LEGACY_ROLES=(roles/cloudtrace.agent roles/bigquery.dataViewer roles/bigquery.jobUser)
for OLD_ROLE in "${SPENDING_LEGACY_ROLES[@]}"; do
  gcloud projects remove-iam-policy-binding "${PROJECT_ID}" \
    --member="serviceAccount:${SPENDING_SA_EMAIL}" \
    --role="${OLD_ROLE}" \
    --condition=None \
    --quiet >/dev/null 2>&1 || true
done
warn_conditional_legacy_roles "${PROJECT_ID}" "serviceAccount:${SPENDING_SA_EMAIL}" "${SPENDING_LEGACY_ROLES[@]}"

grant_spending_dataset_meta

echo "==> ${SPENDING_SA_EMAIL} ready."
