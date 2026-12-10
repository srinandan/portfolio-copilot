#!/usr/bin/env bash
# Builds and deploys portfolio-copilot-mcp to Cloud Run via Cloud Build.
# Usage: ./scripts/deploy_mcp.sh [PROJECT_ID] [REGION]
set -euo pipefail

PROJECT_ID="${1:-${GOOGLE_CLOUD_PROJECT:-$(gcloud config get-value project 2>/dev/null)}}"
REGION="${2:-${GOOGLE_CLOUD_LOCATION:-us-central1}}"
COMMIT_SHA="${_COMMIT_SHA:-$(git rev-parse --short HEAD 2>/dev/null || echo local)}"
SEC_EDGAR_USER_AGENT="${SEC_EDGAR_USER_AGENT:-}"

if [[ -z "${PROJECT_ID}" ]]; then
  echo "Usage: $0 <PROJECT_ID> [REGION]" >&2
  exit 1
fi

echo "==> Ensuring dedicated read-only service account exists"
./scripts/setup_mcp_sa.sh "${PROJECT_ID}"

echo "==> Submitting Cloud Build for portfolio-copilot-mcp (${PROJECT_ID} / ${REGION}, sha=${COMMIT_SHA})"
gcloud builds submit \
  --project="${PROJECT_ID}" \
  --region="${REGION}" \
  --config=deploy/cloudbuild.mcp.yaml \
  --substitutions="_COMMIT_SHA=${COMMIT_SHA},_REGION=${REGION},_SEC_EDGAR_USER_AGENT=${SEC_EDGAR_USER_AGENT}" \
  .
