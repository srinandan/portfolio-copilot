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
PROJECT_ID="${1:-${GOOGLE_CLOUD_PROJECT:-$(gcloud config get-value project 2>/dev/null)}}"
GRANT_DATASET_ONLY="${2:-}"
BIGQUERY_DATASET="${BIGQUERY_DATASET:-portfolio_copilot}"
if [[ -z "${PROJECT_ID}" ]]; then
  echo "Usage: $0 <PROJECT_ID> [--grant-dataset-only]" >&2
  exit 1
fi

SPENDING_SA_NAME="portfolio-copilot-spending-sa"
SPENDING_SA_EMAIL="${SPENDING_SA_NAME}@${PROJECT_ID}.iam.gserviceaccount.com"
BQ_JOB_ROLE="projects/${PROJECT_ID}/roles/portfolio_copilot_bq_job"
BQ_META_ROLE="projects/${PROJECT_ID}/roles/portfolio_copilot_bq_meta"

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

  local tmp_file status=0
  tmp_file="$(mktemp -t bq-dataset-acl-XXXXXX.json)"
  local raw_json
  raw_json="$(bq show --format=prettyjson --project_id="${PROJECT_ID}" "${PROJECT_ID}:${BIGQUERY_DATASET}")"
  RAW_JSON="${raw_json}" ROLE="${BQ_META_ROLE}" MEMBER="${SPENDING_SA_EMAIL}" python3 - "${tmp_file}" <<'PY' || status=$?
import json, os, sys

doc = json.loads(os.environ["RAW_JSON"])
role = os.environ["ROLE"]
member = os.environ["MEMBER"].lower()
access = doc.setdefault("access", [])

for entry in access:
    if entry.get("role") == role and (entry.get("userByEmail") or "").lower() == member:
        sys.exit(2)

# Preserve existing access entries and accessPolicyVersion untouched.
access.append({"role": role, "userByEmail": os.environ["MEMBER"]})
with open(sys.argv[1], "w", encoding="utf-8") as fh:
    json.dump(doc, fh, indent=2)
PY

  if [[ "${status}" -eq 2 ]]; then
    echo "    ${BQ_META_ROLE} already granted to ${SPENDING_SA_EMAIL} on dataset ${BIGQUERY_DATASET}"
  elif [[ "${status}" -eq 0 ]]; then
    echo "    Granting ${BQ_META_ROLE} to ${SPENDING_SA_EMAIL} on dataset ${BIGQUERY_DATASET}"
    bq update --project_id="${PROJECT_ID}" --source "${tmp_file}" "${PROJECT_ID}:${BIGQUERY_DATASET}" >/dev/null
  else
    rm -f "${tmp_file}"
    return "${status}"
  fi
  rm -f "${tmp_file}"
}

if [[ "${GRANT_DATASET_ONLY}" == "--grant-dataset-only" ]]; then
  grant_spending_dataset_meta
  exit 0
fi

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

# Strictly least-privilege roles:
# - roles/datastore.viewer: read-only Firestore access (IPS, holdings, liabilities, profile).
# - roles/cloudtrace.agent: export distributed trace spans.
# Explicitly NO Firestore writes, NO Secret Manager Alpaca keys, NO BigQuery roles
# (BigQuery is accessed separately through portfolio-copilot-spending-mcp).
for ROLE in roles/datastore.viewer roles/cloudtrace.agent; do
  echo "    Granting ${ROLE} to ${SA_EMAIL}"
  gcloud projects add-iam-policy-binding "${PROJECT_ID}" \
    --member="serviceAccount:${SA_EMAIL}" \
    --role="${ROLE}" \
    --condition=None \
    --quiet >/dev/null
done

echo "==> ${SA_EMAIL} ready."

# portfolio-copilot-spending-sa (29 chars, within GCP's 30-char SA ID limit).
# Strictly least-privilege:
# - portfolio_copilot_bq_job (project-level): bigquery.jobs.create for dryRun validation only.
# - portfolio_copilot_bq_meta (dataset-level): dataset/table metadata + dryRun planning.
# - roles/cloudtrace.agent: export distributed trace spans.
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

bash "${SCRIPT_DIR}/setup_iam_roles.sh" "${PROJECT_ID}"

for ROLE in "${BQ_JOB_ROLE}" roles/cloudtrace.agent; do
  echo "    Granting ${ROLE} to ${SPENDING_SA_EMAIL}"
  gcloud projects add-iam-policy-binding "${PROJECT_ID}" \
    --member="serviceAccount:${SPENDING_SA_EMAIL}" \
    --role="${ROLE}" \
    --condition=None \
    --quiet >/dev/null
done

grant_spending_dataset_meta

echo "==> ${SPENDING_SA_EMAIL} ready."
