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

# Builds and deploys portfolio-copilot-frontend (Vue SPA + Go BFF) to Cloud Run
# via Cloud Build, validating all substitution values before submitting.
# Usage: ./scripts/deploy_frontend.sh [PROJECT_ID] [REGION]
set -euo pipefail
LC_ALL=C

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"

PROJECT_ID="${1:-${GOOGLE_CLOUD_PROJECT:-$(gcloud config get-value project 2>/dev/null || true)}}"
REGION="${2:-${GOOGLE_CLOUD_LOCATION:-$(gcloud config get-value compute/region 2>/dev/null || true)}}"
COMMIT_SHA="${_COMMIT_SHA:-$(git -C "${REPO_ROOT}" rev-parse --short HEAD 2>/dev/null || echo local)}"
AGENT_SERVICE="${AGENT_SERVICE:-portfolio-copilot-agent}"
AGENT_IAP_AUDIENCE="${AGENT_IAP_AUDIENCE:-}"
DOCUMENT_AI_PROCESSOR_ID="${DOCUMENT_AI_PROCESSOR_ID:-}"
DOCUMENT_AI_LOCATION="${DOCUMENT_AI_LOCATION:-us}"
SEC_EDGAR_USER_AGENT="${SEC_EDGAR_USER_AGENT:-}"

if [[ -z "${PROJECT_ID}" || -z "${REGION}" ]]; then
  echo "Usage: $0 <PROJECT_ID> <REGION>" >&2
  exit 1
fi
[[ "${PROJECT_ID}" =~ ^[a-z][a-z0-9-]{4,28}[a-z0-9]$ ]] || { echo "ERROR: invalid PROJECT_ID '${PROJECT_ID}'." >&2; exit 1; }
[[ "${REGION}" =~ ^[a-z]+-[a-z]+[0-9]+$ ]] || { echo "ERROR: invalid REGION '${REGION}'." >&2; exit 1; }
[[ "${COMMIT_SHA}" =~ ^[A-Za-z0-9._-]{1,64}$ ]] || { echo "ERROR: invalid _COMMIT_SHA." >&2; exit 1; }
[[ "${AGENT_SERVICE}" =~ ^[a-z][a-z0-9-]{0,48}[a-z0-9]$ ]] || { echo "ERROR: invalid AGENT_SERVICE." >&2; exit 1; }
[[ "${DOCUMENT_AI_LOCATION}" =~ ^[a-z0-9-]{1,32}$ ]] || { echo "ERROR: invalid DOCUMENT_AI_LOCATION." >&2; exit 1; }

if [[ -n "${SEC_EDGAR_USER_AGENT}" ]]; then
  if (( ${#SEC_EDGAR_USER_AGENT} > 256 )) || [[ "${SEC_EDGAR_USER_AGENT}" =~ [[:cntrl:]] ]]; then
    echo "ERROR: SEC_EDGAR_USER_AGENT must be at most 256 characters and contain no control characters." >&2
    exit 1
  fi
fi

for val in "${COMMIT_SHA}" "${REGION}" "${AGENT_SERVICE}" "${AGENT_IAP_AUDIENCE}" \
  "${DOCUMENT_AI_PROCESSOR_ID}" "${DOCUMENT_AI_LOCATION}" "${SEC_EDGAR_USER_AGENT}"; do
  if [[ "${val}" == *"|"* || "${val}" == *$'\n'* || "${val}" == *$'\r'* ]]; then
    echo "ERROR: deploy_frontend.sh substitution values must not contain '|' or newlines." >&2
    exit 1
  fi
done

echo "==> Submitting Cloud Build for portfolio-copilot-frontend (${PROJECT_ID} / ${REGION}, sha=${COMMIT_SHA})"
cd "${REPO_ROOT}"
gcloud builds submit \
  --project="${PROJECT_ID}" \
  --config=frontend/cloudbuild.yaml \
  --region="${REGION}" \
  --substitutions="^|^_COMMIT_SHA=${COMMIT_SHA}|_REGION=${REGION}|_AGENT_SERVICE=${AGENT_SERVICE}|_AGENT_IAP_AUDIENCE=${AGENT_IAP_AUDIENCE}|_DOCUMENT_AI_PROCESSOR_ID=${DOCUMENT_AI_PROCESSOR_ID}|_DOCUMENT_AI_LOCATION=${DOCUMENT_AI_LOCATION}|_SEC_EDGAR_USER_AGENT=${SEC_EDGAR_USER_AGENT}" \
  .
