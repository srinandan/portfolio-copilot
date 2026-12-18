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

# Builds and deploys portfolio-copilot-advisory-mcp to Cloud Run via Cloud Build.
# Usage: ./scripts/deploy_mcp.sh [PROJECT_ID] [REGION]
set -euo pipefail

PROJECT_ID="${1:-${GOOGLE_CLOUD_PROJECT:-$(gcloud config get-value project 2>/dev/null)}}"
REGION="${2:-${GOOGLE_CLOUD_LOCATION:-us-central1}}"
COMMIT_SHA="${_COMMIT_SHA:-$(git rev-parse --short HEAD 2>/dev/null || echo local)}"
SEC_EDGAR_USER_AGENT="${SEC_EDGAR_USER_AGENT:-}"
OBO_ALLOWED_CLIENT_IDS="${OBO_ALLOWED_CLIENT_IDS:-}"

if [[ -z "${PROJECT_ID}" ]]; then
  echo "Usage: $0 <PROJECT_ID> [REGION]" >&2
  exit 1
fi

for val in "${COMMIT_SHA}" "${REGION}" "${SEC_EDGAR_USER_AGENT}" "${OBO_ALLOWED_CLIENT_IDS}"; do
  if [[ "${val}" == *"|"* ]]; then
    echo "ERROR: deploy_mcp.sh substitution values must not contain '|'." >&2
    exit 1
  fi
done

echo "==> Ensuring dedicated read-only service account exists"
./scripts/setup_mcp_sa.sh "${PROJECT_ID}"

echo "==> Submitting Cloud Build for portfolio-copilot-advisory-mcp (${PROJECT_ID} / ${REGION}, sha=${COMMIT_SHA})"
# Use ^|^ as the gcloud --substitutions delimiter so comma-separated values
# (such as OBO_ALLOWED_CLIENT_IDS) are preserved as a single substitution.
gcloud builds submit \
  --project="${PROJECT_ID}" \
  --region="${REGION}" \
  --config=deploy/cloudbuild.mcp.yaml \
  --substitutions="^|^_COMMIT_SHA=${COMMIT_SHA}|_REGION=${REGION}|_SEC_EDGAR_USER_AGENT=${SEC_EDGAR_USER_AGENT}|_OBO_ALLOWED_CLIENT_IDS=${OBO_ALLOWED_CLIENT_IDS}" \
  .
