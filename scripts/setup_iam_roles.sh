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

# Idempotently creates or updates the minimal custom IAM roles used by
# Portfolio Copilot, and optionally grants portfolio_copilot_bq_job to
# group:${COPILOT_USERS_GROUP} for one-step user onboarding.
#
# Why bigquery.tables.getData lives on portfolio_copilot_bq_table_reader (table-level):
#   BigQuery's jobs.insert with dryRun=true checks bigquery.tables.getData on
#   referenced tables during query planning. Keeping portfolio_copilot_bq_meta
#   at bigquery.datasets.get only and binding portfolio_copilot_bq_table_reader
#   strictly on checking_transactions ensures portfolio-copilot-spending-sa cannot
#   read any other table in the dataset. Because it holds no Row Access Policy on
#   checking_transactions (only user_self_access and bff_service_account_access
#   exist), dryRun succeeds while the SA can read zero rows. Actual query execution
#   runs under the end user's 3LO bearer token via jobs.query (bigquery.readonly),
#   enforcing SESSION_USER() RLS.
#
# Usage: ./scripts/setup_iam_roles.sh [PROJECT_ID]
set -euo pipefail

PROJECT_ID="${1:-${PROJECT_ID:-${GOOGLE_CLOUD_PROJECT:-$(gcloud config get-value project 2>/dev/null || true)}}}"
if [[ -z "${PROJECT_ID}" ]]; then
  echo "Usage: $0 [PROJECT_ID]" >&2
  exit 1
fi
if ! [[ "${PROJECT_ID}" =~ ^[a-z][a-z0-9-]{4,28}[a-z0-9]$ ]]; then
  echo "ERROR: invalid PROJECT_ID '${PROJECT_ID}'." >&2
  exit 1
fi

COPILOT_USERS_GROUP="${COPILOT_USERS_GROUP:-}"
if [[ -n "${COPILOT_USERS_GROUP}" && "${COPILOT_USERS_GROUP}" =~ [[:space:]\"\'\\] ]]; then
  echo "ERROR: COPILOT_USERS_GROUP must not contain whitespace, quotes, or backslashes." >&2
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

echo "==> Provisioning minimal custom IAM roles in project ${PROJECT_ID}"

upsert_role \
  "portfolio_copilot_bq_job" \
  "Portfolio Copilot BigQuery Job Creator" \
  "Minimal role allowing creation of BigQuery query jobs." \
  "bigquery.jobs.create"

upsert_role \
  "portfolio_copilot_bq_meta" \
  "Portfolio Copilot BigQuery Metadata Reader" \
  "Minimal dataset-level BigQuery metadata role (paired with table-level portfolio_copilot_bq_table_reader on checking_transactions for dryRun planning)." \
  "bigquery.datasets.get"

upsert_role \
  "portfolio_copilot_bq_table_reader" \
  "Portfolio Copilot BigQuery Table Reader" \
  "Minimal table-level BigQuery read role paired with Row Access Policies for onboarded end users and portfolio-copilot-spending-sa dryRun planning." \
  "bigquery.tables.get,bigquery.tables.getData"

upsert_role \
  "portfolio_copilot_bq_rw" \
  "Portfolio Copilot BigQuery Dataset Read-Write" \
  "Minimal dataset-scoped BigQuery read/write role for the frontend BFF service account." \
  "bigquery.datasets.get,bigquery.tables.get,bigquery.tables.getData,bigquery.tables.updateData"

upsert_role \
  "portfolio_copilot_advisory_fs" \
  "Portfolio Copilot Advisory Firestore Reader" \
  "Minimal read-only Firestore entity role scoped to the (default) database." \
  "datastore.entities.get,datastore.entities.list"

upsert_role \
  "portfolio_copilot_frontend_fs" \
  "Portfolio Copilot Frontend Firestore Read-Write" \
  "Minimal Firestore CRUD role scoped to the (default) database for the frontend BFF." \
  "datastore.databases.get,datastore.entities.create,datastore.entities.get,datastore.entities.list,datastore.entities.update,datastore.entities.delete"

upsert_role \
  "portfolio_copilot_trace_writer" \
  "Portfolio Copilot Cloud Trace Writer" \
  "Minimal role allowing services to export trace spans to Cloud Trace." \
  "cloudtrace.traces.patch"

if [[ -n "${COPILOT_USERS_GROUP}" ]]; then
  echo "    Granting projects/${PROJECT_ID}/roles/portfolio_copilot_bq_job to group:${COPILOT_USERS_GROUP}"
  gcloud projects add-iam-policy-binding "${PROJECT_ID}" \
    --member="group:${COPILOT_USERS_GROUP}" \
    --role="projects/${PROJECT_ID}/roles/portfolio_copilot_bq_job" \
    --condition=None \
    --quiet >/dev/null
fi

echo "==> Custom IAM roles ready in project ${PROJECT_ID}."
