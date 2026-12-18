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

# Idempotently creates or updates custom project-level IAM roles used by the
# spending MCP server's service account for BigQuery dryRun SQL validation:
#   - portfolio_copilot_bq_job:  bigquery.jobs.create (project-level)
#   - portfolio_copilot_bq_meta: bigquery.datasets.get, bigquery.tables.get,
#                                bigquery.tables.getData (dataset-level)
#
# Why bigquery.tables.getData is included:
#   BigQuery's jobs.insert with dryRun=true checks bigquery.tables.getData on
#   referenced tables during query planning. Because portfolio-copilot-spending-sa
#   has NO Row Access Policy on checking_transactions (only user_self_access and
#   bff_service_account_access exist), dryRun succeeds while the SA can read
#   zero rows. Actual query execution runs under the end user's 3LO bearer token
#   via jobs.query (bigquery.readonly), enforcing SESSION_USER() RLS.
#
# Usage: ./scripts/setup_iam_roles.sh [PROJECT_ID]
set -euo pipefail

PROJECT_ID="${1:-${GOOGLE_CLOUD_PROJECT:-$(gcloud config get-value project 2>/dev/null)}}"
if [[ -z "${PROJECT_ID}" ]]; then
  echo "Usage: $0 <PROJECT_ID>" >&2
  exit 1
fi

upsert_role() {
  local role_id="$1"
  local title="$2"
  local description="$3"
  local permissions="$4"

  if gcloud iam roles describe "${role_id}" --project="${PROJECT_ID}" >/dev/null 2>&1; then
    local deleted
    deleted="$(gcloud iam roles describe "${role_id}" --project="${PROJECT_ID}" --format='value(deleted)' || true)"
    if [[ "${deleted}" == "True" || "${deleted}" == "true" ]]; then
      echo "    Undeleting custom role ${role_id}"
      gcloud iam roles undelete "${role_id}" --project="${PROJECT_ID}" --quiet >/dev/null
    fi
    echo "    Updating custom role ${role_id}"
    gcloud iam roles update "${role_id}" \
      --project="${PROJECT_ID}" \
      --title="${title}" \
      --description="${description}" \
      --permissions="${permissions}" \
      --stage=GA \
      --quiet >/dev/null
  else
    echo "    Creating custom role ${role_id}"
    gcloud iam roles create "${role_id}" \
      --project="${PROJECT_ID}" \
      --title="${title}" \
      --description="${description}" \
      --permissions="${permissions}" \
      --stage=GA \
      --quiet >/dev/null
  fi
}

echo "==> Ensuring least-privilege custom BigQuery IAM roles in ${PROJECT_ID}"
upsert_role \
  "portfolio_copilot_bq_job" \
  "Portfolio Copilot BigQuery Job Creator" \
  "Allows creating BigQuery jobs (used strictly for dryRun SQL validation by portfolio-copilot-spending-sa)." \
  "bigquery.jobs.create"

upsert_role \
  "portfolio_copilot_bq_meta" \
  "Portfolio Copilot BigQuery Dataset Metadata Reader" \
  "Allows BigQuery dataset/table metadata inspection and dryRun planning on checking_transactions (no Row Access Policy is granted to portfolio-copilot-spending-sa, so it reads 0 rows)." \
  "bigquery.datasets.get,bigquery.tables.get,bigquery.tables.getData"

echo "==> Custom IAM roles ready."
