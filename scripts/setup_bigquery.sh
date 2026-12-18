#!/bin/bash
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

set -euo pipefail

# Usage: ./setup_bigquery.sh [PROJECT_ID]
# Optional env vars: BIGQUERY_DATASET (default: portfolio_copilot), COPILOT_USERS_GROUP

PROJECT_ID="${1:-${PROJECT_ID:-${GOOGLE_CLOUD_PROJECT:-$(gcloud config get-value project 2>/dev/null || true)}}}"
if [ -z "$PROJECT_ID" ]; then
  echo "Usage: $0 <PROJECT_ID>" >&2
  exit 1
fi
if ! [[ "${PROJECT_ID}" =~ ^[a-z][a-z0-9-]{4,28}[a-z0-9]$ ]]; then
  echo "ERROR: invalid PROJECT_ID '${PROJECT_ID}'." >&2
  exit 1
fi

DATASET_NAME="${BIGQUERY_DATASET:-portfolio_copilot}"
if ! [[ "${DATASET_NAME}" =~ ^[A-Za-z0-9_]{1,128}$ ]]; then
  echo "ERROR: invalid BIGQUERY_DATASET '${DATASET_NAME}'." >&2
  exit 1
fi
COPILOT_USERS_GROUP="${COPILOT_USERS_GROUP:-}"
if [[ -n "${COPILOT_USERS_GROUP}" ]]; then
  if [[ "${COPILOT_USERS_GROUP}" =~ [[:space:]\"\'\\] ]]; then
    echo "ERROR: COPILOT_USERS_GROUP must not contain whitespace, quotes, or backslashes." >&2
    exit 1
  fi
  USER_RAP_GRANTEE="group:${COPILOT_USERS_GROUP}"
else
  USER_RAP_GRANTEE="allAuthenticatedUsers"
fi
TABLE_NAMES=("checking_transactions")
FRONTEND_SA="portfolio-copilot-frontend-sa@${PROJECT_ID}.iam.gserviceaccount.com"
FRONTEND_SA_EXISTS=false
if gcloud iam service-accounts describe "${FRONTEND_SA}" --project="${PROJECT_ID}" &>/dev/null; then
  FRONTEND_SA_EXISTS=true
fi

echo "Setting up BigQuery in project $PROJECT_ID..."

# Create dataset if it doesn't exist
if ! bq show --project_id="$PROJECT_ID" "${DATASET_NAME}" &>/dev/null; then
  echo "Creating BigQuery dataset: ${DATASET_NAME}"
  bq mk --project_id="$PROJECT_ID" --dataset --label=app:portfolio-copilot --label=appid:portfolio-copilot "${DATASET_NAME}"
else
  echo "Dataset ${DATASET_NAME} already exists. Ensuring labels..."
  bq update --project_id="$PROJECT_ID" --set_label=app:portfolio-copilot --set_label=appid:portfolio-copilot "${DATASET_NAME}" 2>/dev/null || true
fi

# Create tables (including user_email for BigQuery Row-Level Access Policies)
for TABLE_NAME in "${TABLE_NAMES[@]}"; do
  if ! bq show --project_id="$PROJECT_ID" "${DATASET_NAME}.${TABLE_NAME}" &>/dev/null; then
    echo "Creating BigQuery table: ${DATASET_NAME}.${TABLE_NAME}"
    bq mk \
      --project_id="$PROJECT_ID" \
      --table \
      --label=app:portfolio-copilot \
      --label=appid:portfolio-copilot \
      "${DATASET_NAME}.${TABLE_NAME}" \
      user_id:STRING,user_email:STRING,transaction_date:DATE,amount:FLOAT64,description:STRING,raw_category:STRING,normalized_category:STRING
  else
    echo "Table ${TABLE_NAME} already exists. Ensuring labels and user_email column..."
    bq update --project_id="$PROJECT_ID" --set_label=app:portfolio-copilot --set_label=appid:portfolio-copilot "${DATASET_NAME}.${TABLE_NAME}" 2>/dev/null || true
    bq query --project_id="$PROJECT_ID" --use_legacy_sql=false --nouse_cache \
      "ALTER TABLE \`${PROJECT_ID}.${DATASET_NAME}.${TABLE_NAME}\` ADD COLUMN IF NOT EXISTS user_email STRING;"
  fi

  echo "Configuring BigQuery Row-Level Access Policies on ${DATASET_NAME}.${TABLE_NAME}..."
  # Ensure bff_service_account_access exists before replacing user_self_access
  # so the table always keeps a second row-access policy during updates.
  if [ "$FRONTEND_SA_EXISTS" = "true" ]; then
    bq query --project_id="$PROJECT_ID" --use_legacy_sql=false --nouse_cache \
      "CREATE OR REPLACE ROW ACCESS POLICY bff_service_account_access
       ON \`${PROJECT_ID}.${DATASET_NAME}.${TABLE_NAME}\`
       GRANT TO (\"serviceAccount:${FRONTEND_SA}\")
       FILTER USING (TRUE);"
  else
    echo "Notice: ${FRONTEND_SA} does not exist yet; re-run $0 after scripts/setup_cloudrun.sh to create bff_service_account_access."
  fi

  if [[ -z "${COPILOT_USERS_GROUP}" && "${ALLOW_ALL_AUTHENTICATED_USERS:-false}" != "true" ]]; then
    EXISTING_RAPS="$(bq ls --row_access_policies --format=json "${PROJECT_ID}:${DATASET_NAME}.${TABLE_NAME}" 2>/dev/null || true)"
    if [[ -n "${EXISTING_RAPS//[[:space:]]/}" ]]; then
      EXISTING_RAPS="${EXISTING_RAPS}" python3 - <<'PY'
import json, os, sys
try:
    policies = json.loads(os.environ["EXISTING_RAPS"])
except json.JSONDecodeError as exc:
    print(f"ERROR: could not parse existing row access policies: {exc}", file=sys.stderr)
    sys.exit(1)
if not isinstance(policies, list):
    print("ERROR: unexpected row access policy payload format", file=sys.stderr)
    sys.exit(1)
for pol in policies:
    ref = pol.get("rowAccessPolicyReference") or {}
    if ref.get("policyId") != "user_self_access":
        continue
    grantees = pol.get("grantees") or []
    restricted = [g for g in grantees if g != "allAuthenticatedUsers"]
    if restricted:
        print(
            "ERROR: refusing to widen restricted user_self_access row access policy "
            f"({', '.join(restricted)}) back to allAuthenticatedUsers. "
            "Export COPILOT_USERS_GROUP or set ALLOW_ALL_AUTHENTICATED_USERS=true.",
            file=sys.stderr,
        )
        sys.exit(1)
PY
    fi
  fi

  bq query --project_id="$PROJECT_ID" --use_legacy_sql=false --nouse_cache \
    "CREATE OR REPLACE ROW ACCESS POLICY user_self_access
     ON \`${PROJECT_ID}.${DATASET_NAME}.${TABLE_NAME}\`
     GRANT TO (\"${USER_RAP_GRANTEE}\")
     FILTER USING (LOWER(user_email) = LOWER(SESSION_USER()));"
  # Intentionally do NOT grant a Row Access Policy to portfolio-copilot-spending-sa:
  # it uses dryRun only (0 rows visible), while real queries execute as the end user's
  # 3LO OBO identity under user_self_access (SESSION_USER()).

  if [[ -n "${COPILOT_USERS_GROUP}" ]]; then
    if gcloud iam roles describe portfolio_copilot_bq_table_reader --project="${PROJECT_ID}" &>/dev/null; then
      echo "Granting table-level portfolio_copilot_bq_table_reader on ${DATASET_NAME}.${TABLE_NAME} to group:${COPILOT_USERS_GROUP}..."
      bq add-iam-policy-binding \
        --member="group:${COPILOT_USERS_GROUP}" \
        --role="projects/${PROJECT_ID}/roles/portfolio_copilot_bq_table_reader" \
        "${PROJECT_ID}:${DATASET_NAME}.${TABLE_NAME}" >/dev/null
    else
      echo "Notice: custom role portfolio_copilot_bq_table_reader does not exist yet; run scripts/setup_iam_roles.sh ${PROJECT_ID} and re-run $0."
    fi
  fi
done

DIR="$( cd "$( dirname "${BASH_SOURCE[0]}" )" && pwd )"
if [ -f "${DIR}/setup_mcp_sa.sh" ]; then
  BIGQUERY_DATASET="${DATASET_NAME}" bash "${DIR}/setup_mcp_sa.sh" "$PROJECT_ID" --grant-dataset-only
fi

BQ_RW_ROLE="projects/${PROJECT_ID}/roles/portfolio_copilot_bq_rw"
if [ "$FRONTEND_SA_EXISTS" = "true" ] && gcloud iam roles describe portfolio_copilot_bq_rw --project="${PROJECT_ID}" &>/dev/null; then
  (
    tmp_json="$(mktemp)"
    trap 'rm -f "$tmp_json"' EXIT
    bq show --project_id="$PROJECT_ID" --format=prettyjson "${PROJECT_ID}:${DATASET_NAME}" > "$tmp_json"
    status="$(python3 - "$tmp_json" "$BQ_RW_ROLE" "$FRONTEND_SA" <<'PY'
import json
import sys

path, role, email = sys.argv[1], sys.argv[2], sys.argv[3]
with open(path, "r", encoding="utf-8") as f:
    dataset = json.load(f)

access = dataset.setdefault("access", [])
if any(
    entry.get("role") == role
    and (entry.get("userByEmail") or "").lower() == email.lower()
    and not entry.get("condition")
    for entry in access
):
    print("unchanged")
    sys.exit(0)

access.append({"role": role, "userByEmail": email})
with open(path, "w", encoding="utf-8") as f:
    json.dump(dataset, f)
print("changed")
PY
    )"
    if [ "$status" = "changed" ]; then
      bq update --project_id="$PROJECT_ID" --source "$tmp_json" "${PROJECT_ID}:${DATASET_NAME}" >/dev/null
      echo "Granted ${BQ_RW_ROLE} on dataset ${DATASET_NAME} to ${FRONTEND_SA}"
    else
      echo "Dataset ${DATASET_NAME} already grants portfolio_copilot_bq_rw to ${FRONTEND_SA}."
    fi
  )
else
  echo "Notice: Skipping dataset-level portfolio_copilot_bq_rw grant (${FRONTEND_SA} or custom role does not exist yet; run scripts/setup_cloudrun.sh to grant it)."
fi
echo "BigQuery setup complete."
