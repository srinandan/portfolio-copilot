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

# Creates the dedicated, strictly read-only Service Account for portfolio-copilot-advisory-mcp.
# Usage: ./scripts/setup_mcp_sa.sh [PROJECT_ID]
set -euo pipefail

PROJECT_ID="${1:-${GOOGLE_CLOUD_PROJECT:-$(gcloud config get-value project 2>/dev/null)}}"
if [[ -z "${PROJECT_ID}" ]]; then
  echo "Usage: $0 <PROJECT_ID>" >&2
  exit 1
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
# (BigQuery is accessed separately through Google Cloud OneMCP in Agent Registry).
for ROLE in roles/datastore.viewer roles/cloudtrace.agent; do
  echo "    Granting ${ROLE} to ${SA_EMAIL}"
  gcloud projects add-iam-policy-binding "${PROJECT_ID}" \
    --member="serviceAccount:${SA_EMAIL}" \
    --role="${ROLE}" \
    --condition=None \
    --quiet >/dev/null
done

echo "==> ${SA_EMAIL} ready."
