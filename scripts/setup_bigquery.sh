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

set -e

# Usage: ./setup_bigquery.sh [PROJECT_ID]

PROJECT_ID=${1:-$PROJECT_ID}
if [ -z "$PROJECT_ID" ]; then
  PROJECT_ID=$(gcloud config get-value project)
fi

DATASET_NAME="${BIGQUERY_DATASET:-portfolio_copilot}"
TABLE_NAMES=("checking_transactions")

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
  bq query --project_id="$PROJECT_ID" --use_legacy_sql=false --nouse_cache \
    "CREATE OR REPLACE ROW ACCESS POLICY user_self_access
     ON \`${PROJECT_ID}.${DATASET_NAME}.${TABLE_NAME}\`
     GRANT TO (\"allAuthenticatedUsers\")
     FILTER USING (LOWER(user_email) = LOWER(SESSION_USER()));"

  FRONTEND_SA="portfolio-copilot-frontend-sa@${PROJECT_ID}.iam.gserviceaccount.com"
  if gcloud iam service-accounts describe "${FRONTEND_SA}" --project="${PROJECT_ID}" &>/dev/null; then
    bq query --project_id="$PROJECT_ID" --use_legacy_sql=false --nouse_cache \
      "CREATE OR REPLACE ROW ACCESS POLICY bff_service_account_access
       ON \`${PROJECT_ID}.${DATASET_NAME}.${TABLE_NAME}\`
       GRANT TO (\"serviceAccount:${FRONTEND_SA}\")
       FILTER USING (TRUE);"
  fi
  # Intentionally do NOT grant a Row Access Policy to portfolio-copilot-spending-sa:
  # it uses dryRun only (0 rows visible), while real queries execute as the end user's
  # 3LO OBO identity under user_self_access (SESSION_USER()).
done

DIR="$( cd "$( dirname "${BASH_SOURCE[0]}" )" && pwd )"
if [ -f "${DIR}/setup_mcp_sa.sh" ]; then
  BIGQUERY_DATASET="${DATASET_NAME}" bash "${DIR}/setup_mcp_sa.sh" "$PROJECT_ID" --grant-dataset-only
fi

echo "BigQuery setup complete."
