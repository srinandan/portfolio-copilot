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

# Builds and deploys portfolio-copilot-advisory-mcp or portfolio-copilot-spending-mcp
# to Cloud Run via Cloud Build.
# Usage: ./scripts/deploy_mcp.sh [PROJECT_ID] [REGION] [MODE=advisory|spending]
set -euo pipefail

PROJECT_ID="${1:-${GOOGLE_CLOUD_PROJECT:-$(gcloud config get-value project 2>/dev/null)}}"
REGION="${2:-${GOOGLE_CLOUD_LOCATION:-us-central1}}"
MODE="${3:-advisory}"
COMMIT_SHA="${_COMMIT_SHA:-$(git rev-parse --short HEAD 2>/dev/null || echo local)}"
SEC_EDGAR_USER_AGENT="${SEC_EDGAR_USER_AGENT:-}"
OBO_ALLOWED_CLIENT_IDS="${OBO_ALLOWED_CLIENT_IDS:-}"
BIGQUERY_DATASET="${BIGQUERY_DATASET:-portfolio_copilot}"

if [[ -z "${PROJECT_ID}" ]]; then
  echo "Usage: $0 <PROJECT_ID> [REGION] [MODE=advisory|spending]" >&2
  exit 1
fi

case "${MODE}" in
  advisory)
    SERVICE="${MCP_SERVICE_NAME:-portfolio-copilot-advisory-mcp}"
    SERVICE_ACCOUNT="portfolio-copilot-advisory-sa@${PROJECT_ID}.iam.gserviceaccount.com"
    ALLOW_HEADLESS_IAM_CALLERS="true"
    OBO_REQUIRED_SCOPES="${OBO_REQUIRED_SCOPES:-}"
    MOUNT_REVIEWER_SECRET="true"
    COMPONENT="advisory-mcp"
    ;;
  spending)
    SERVICE="${SPENDING_MCP_SERVICE_NAME:-portfolio-copilot-spending-mcp}"
    SERVICE_ACCOUNT="portfolio-copilot-spending-sa@${PROJECT_ID}.iam.gserviceaccount.com"
    ALLOW_HEADLESS_IAM_CALLERS="false"
    OBO_ALLOWED_CLIENT_IDS="${SPENDING_OBO_ALLOWED_CLIENT_IDS:-${OBO_ALLOWED_CLIENT_IDS}}"
    OBO_REQUIRED_SCOPES="${SPENDING_OBO_REQUIRED_SCOPES:-openid,https://www.googleapis.com/auth/userinfo.email,https://www.googleapis.com/auth/bigquery.readonly}"
    MOUNT_REVIEWER_SECRET="false"
    COMPONENT="spending-mcp"
    SEC_EDGAR_USER_AGENT=""
    ;;
  *)
    echo "ERROR: MODE must be 'advisory' or 'spending' (got '${MODE}')." >&2
    exit 1
    ;;
esac

if [[ -z "${OBO_ALLOWED_CLIENT_IDS//[,[:space:]]/}" ]]; then
  echo "ERROR: OBO_ALLOWED_CLIENT_IDS (or SPENDING_OBO_ALLOWED_CLIENT_IDS for spending mode) is required for Cloud Run deploys." >&2
  exit 1
fi
if [[ "${MODE}" == "advisory" && -z "${SEC_EDGAR_USER_AGENT//[[:space:]]/}" ]]; then
  echo "ERROR: SEC_EDGAR_USER_AGENT is required for advisory Cloud Run deploys (for example, 'PortfolioCopilot you@example.com')." >&2
  exit 1
fi

if [[ -n "${SEC_EDGAR_USER_AGENT}" ]] && { (( ${#SEC_EDGAR_USER_AGENT} > 256 )) || [[ "${SEC_EDGAR_USER_AGENT}" =~ [[:cntrl:]] ]]; }; then
  echo "ERROR: SEC_EDGAR_USER_AGENT must be at most 256 characters and contain no control characters." >&2
  exit 1
fi
for val in "${COMMIT_SHA}" "${REGION}" "${SERVICE}" "${MODE}" "${SERVICE_ACCOUNT}" \
  "${ALLOW_HEADLESS_IAM_CALLERS}" "${SEC_EDGAR_USER_AGENT}" "${OBO_ALLOWED_CLIENT_IDS}" \
  "${OBO_REQUIRED_SCOPES}" "${MOUNT_REVIEWER_SECRET}" "${BIGQUERY_DATASET}" "${COMPONENT}"; do
  if [[ "${val}" == *"|"* || "${val}" == *$'\n'* || "${val}" == *$'\r'* ]]; then
    echo "ERROR: deploy_mcp.sh substitution values must not contain '|' or newlines." >&2
    exit 1
  fi
done

echo "==> Ensuring dedicated read-only service accounts exist"
./scripts/setup_mcp_sa.sh "${PROJECT_ID}"

echo "==> Submitting Cloud Build for ${SERVICE} (mode=${MODE}, ${PROJECT_ID} / ${REGION}, sha=${COMMIT_SHA})"
# Use ^|^ as the gcloud --substitutions delimiter so comma-separated values
# (such as OBO_ALLOWED_CLIENT_IDS and OBO_REQUIRED_SCOPES) stay a single substitution.
gcloud builds submit \
  --project="${PROJECT_ID}" \
  --region="${REGION}" \
  --config=deploy/cloudbuild.mcp.yaml \
  --substitutions="^|^_COMMIT_SHA=${COMMIT_SHA}|_REGION=${REGION}|_SERVICE=${SERVICE}|_MCP_MODE=${MODE}|_SERVICE_ACCOUNT=${SERVICE_ACCOUNT}|_ALLOW_HEADLESS_IAM_CALLERS=${ALLOW_HEADLESS_IAM_CALLERS}|_SEC_EDGAR_USER_AGENT=${SEC_EDGAR_USER_AGENT}|_OBO_ALLOWED_CLIENT_IDS=${OBO_ALLOWED_CLIENT_IDS}|_OBO_REQUIRED_SCOPES=${OBO_REQUIRED_SCOPES}|_MOUNT_REVIEWER_SECRET=${MOUNT_REVIEWER_SECRET}|_BIGQUERY_DATASET=${BIGQUERY_DATASET}|_COMPONENT=${COMPONENT}" \
  .
