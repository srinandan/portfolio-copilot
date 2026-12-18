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

# Provision Developer Connect + Cloud Build tag-triggered build triggers
# for the advisory MCP, spending MCP, Copilot agent, Reviewer agent, and frontend services.
#
# Usage:
#   ./setup_cloudbuild_triggers.sh [PROJECT_ID] [REGION]
#
# What this does (in order):
#   1. Enables the Developer Connect, Cloud Build, Artifact Registry, and
#      Secret Manager APIs.
#   2. Creates a Developer Connect GitHub connection (OAuth-based, 2nd-gen
#      Cloud Build integration per
#      https://docs.cloud.google.com/build/docs/automating-builds/github/connect-repo-github?generation=2nd-gen).
#      The first run pauses and prints an installation URL — open it, install
#      the Cloud Build GitHub App on the srinandan/portfolio-copilot repo,
#      then re-run this script. Subsequent runs are idempotent.
#   3. Links the srinandan/portfolio-copilot repo to the connection.
#   4. Creates an Artifact Registry Docker repository for images.
#   5. Grants the Cloud Build service account permission to deploy to
#      Cloud Run and act as each service account.
#   6. Creates a tag-triggered build trigger per service that fires on any
#      pushed git tag matching ^v.* (e.g. v1.2.3, v0.1.0-rc1).
#
# Manual builds outside a tag push are still available via the root Makefile
# (`make deploy-mcp`, `make deploy-copilot-agent`, `make deploy-reviewer-agent`,
# `make deploy-frontend`).

PROJECT_ID="${1:-${PROJECT_ID:-}}"
REGION="${2:-${REGION:-us-central1}}"
OBO_ALLOWED_CLIENT_IDS="${OBO_ALLOWED_CLIENT_IDS:-}"
SPENDING_OBO_ALLOWED_CLIENT_IDS="${SPENDING_OBO_ALLOWED_CLIENT_IDS:-${OBO_ALLOWED_CLIENT_IDS}}"
SEC_EDGAR_USER_AGENT="${SEC_EDGAR_USER_AGENT:-}"

if [ -z "$PROJECT_ID" ]; then
  PROJECT_ID="$(gcloud config get-value project 2>/dev/null || true)"
fi
if [ -z "$PROJECT_ID" ]; then
  echo "Error: PROJECT_ID is not set and could not be determined from gcloud config." >&2
  exit 1
fi
if [[ -z "${OBO_ALLOWED_CLIENT_IDS//[,[:space:]]/}" ]]; then
  echo "Error: OBO_ALLOWED_CLIENT_IDS is required (MCP servers fail closed on Cloud Run without it)." >&2
  exit 1
fi
if [[ -z "${SEC_EDGAR_USER_AGENT//[[:space:]]/}" ]]; then
  echo "Error: SEC_EDGAR_USER_AGENT is required (for example, 'PortfolioCopilot you@example.com')." >&2
  exit 1
fi
LC_ALL=C
[[ "${PROJECT_ID}" =~ ^[a-z][a-z0-9-]{4,28}[a-z0-9]$ ]] || { echo "Error: invalid PROJECT_ID '${PROJECT_ID}'." >&2; exit 1; }
[[ "${REGION}" =~ ^[a-z]+-[a-z]+[0-9]+$ ]] || { echo "Error: invalid REGION '${REGION}'." >&2; exit 1; }
GITHUB_OWNER=${GITHUB_OWNER:-srinandan}
GITHUB_REPO=${GITHUB_REPO:-portfolio-copilot}
CONNECTION_NAME=${CONNECTION_NAME:-portfolio-copilot-github}
REPO_LINK_NAME=${REPO_LINK_NAME:-portfolio-copilot}
AR_REPO=${AR_REPO:-portfolio-copilot}
TAG_PATTERN=${TAG_PATTERN:-'^v.*$'}
[[ "${AR_REPO}" =~ ^[a-z0-9][a-z0-9-]{0,62}$ ]] || { echo "Error: invalid AR_REPO '${AR_REPO}'." >&2; exit 1; }
if (( ${#SEC_EDGAR_USER_AGENT} > 256 )) || [[ "${SEC_EDGAR_USER_AGENT}" =~ [[:cntrl:]] ]]; then
  echo "Error: SEC_EDGAR_USER_AGENT must be at most 256 characters and contain no control characters." >&2
  exit 1
fi
for val in "${OBO_ALLOWED_CLIENT_IDS}" "${SPENDING_OBO_ALLOWED_CLIENT_IDS}" "${SEC_EDGAR_USER_AGENT}" "${REGION}" "${AR_REPO}"; do
  if [[ "${val}" == *"|"* || "${val}" == *$'\n'* || "${val}" == *$'\r'* ]]; then
    echo "Error: trigger substitution values must not contain '|' or newlines." >&2
    exit 1
  fi
done

PROJECT_NUMBER=$(gcloud projects describe "$PROJECT_ID" --format='value(projectNumber)')
CB_SA="${PROJECT_NUMBER}@cloudbuild.gserviceaccount.com"

echo "========================================"
echo "Cloud Build tag triggers setup"
echo "  Project: $PROJECT_ID ($PROJECT_NUMBER)"
echo "  Region:  $REGION"
echo "  Repo:    ${GITHUB_OWNER}/${GITHUB_REPO}"
echo "  Trigger: tag pattern '${TAG_PATTERN}'"
echo "========================================"

echo "--- 1. Enable required APIs ---"
gcloud services enable \
  cloudbuild.googleapis.com \
  developerconnect.googleapis.com \
  artifactregistry.googleapis.com \
  secretmanager.googleapis.com \
  run.googleapis.com \
  --project="$PROJECT_ID"

echo "--- 2. Create Developer Connect GitHub connection ---"
if gcloud builds connections describe "$CONNECTION_NAME" \
     --project="$PROJECT_ID" --region="$REGION" &>/dev/null; then
  echo "Connection $CONNECTION_NAME already exists."
else
  echo "Creating Developer Connect connection $CONNECTION_NAME..."
  gcloud builds connections create github "$CONNECTION_NAME" \
    --project="$PROJECT_ID" \
    --region="$REGION"
fi

# Verify the GitHub App is installed. If installation_state.stage != COMPLETE,
# print the actionURI and stop — the user needs to click through the OAuth flow.
STAGE=$(gcloud builds connections describe "$CONNECTION_NAME" \
  --project="$PROJECT_ID" --region="$REGION" \
  --format='value(installationState.stage)' 2>/dev/null || echo "")

if [ "$STAGE" != "COMPLETE" ]; then
  ACTION_URI=$(gcloud builds connections describe "$CONNECTION_NAME" \
    --project="$PROJECT_ID" --region="$REGION" \
    --format='value(installationState.actionUri)' 2>/dev/null || echo "")
  echo ""
  echo "!!! GitHub App installation required !!!"
  echo "Open the following URL in a browser, authorize the Cloud Build"
  echo "GitHub App on the ${GITHUB_OWNER}/${GITHUB_REPO} repository, then"
  echo "re-run this script:"
  echo ""
  echo "  $ACTION_URI"
  echo ""
  exit 1
fi

echo "--- 3. Link the GitHub repository to the connection ---"
if gcloud builds repositories describe "$REPO_LINK_NAME" \
     --connection="$CONNECTION_NAME" \
     --project="$PROJECT_ID" --region="$REGION" &>/dev/null; then
  echo "Repository link $REPO_LINK_NAME already exists."
else
  gcloud builds repositories create "$REPO_LINK_NAME" \
    --remote-uri="https://github.com/${GITHUB_OWNER}/${GITHUB_REPO}.git" \
    --connection="$CONNECTION_NAME" \
    --project="$PROJECT_ID" \
    --region="$REGION"
fi

REPO_RESOURCE="projects/${PROJECT_NUMBER}/locations/${REGION}/connections/${CONNECTION_NAME}/repositories/${REPO_LINK_NAME}"

echo "--- 4. Create Artifact Registry Docker repository ---"
if gcloud artifacts repositories describe "$AR_REPO" \
     --project="$PROJECT_ID" --location="$REGION" &>/dev/null; then
  echo "Artifact Registry repo $AR_REPO already exists. Ensuring labels..."
  gcloud artifacts repositories update "$AR_REPO" \
    --location="$REGION" \
    --update-labels="appid=portfolio-copilot" \
    --project="$PROJECT_ID" \
    --quiet >/dev/null
else
  gcloud artifacts repositories create "$AR_REPO" \
    --repository-format=docker \
    --location="$REGION" \
    --description="Portfolio Copilot container images" \
    --labels="appid=portfolio-copilot" \
    --project="$PROJECT_ID"
fi

echo "--- 5. Grant Cloud Build SA the roles it needs ---"
# roles/run.admin so Cloud Build can run `gcloud run deploy`;
# roles/iam.serviceAccountUser so the pipeline can act as per-service SAs on deploy;
# roles/artifactregistry.writer so it can push images.
for ROLE in roles/run.admin roles/iam.serviceAccountUser roles/artifactregistry.writer; do
  gcloud projects add-iam-policy-binding "$PROJECT_ID" \
    --member="serviceAccount:${CB_SA}" \
    --role="$ROLE" \
    --condition=None \
    --quiet
done
# Resource-scoped metadata-only viewers so Cloud Build can probe key/secret existence without access to payloads or decrypt.
if gcloud kms keys describe user-broker-credentials --keyring=portfolio-copilot --location="$REGION" --project="$PROJECT_ID" &>/dev/null; then
  gcloud kms keys add-iam-policy-binding user-broker-credentials \
    --keyring=portfolio-copilot \
    --location="$REGION" \
    --project="$PROJECT_ID" \
    --member="serviceAccount:${CB_SA}" \
    --role="roles/cloudkms.viewer" \
    --condition=None \
    --quiet
else
  echo "NOTE: Cloud KMS key portfolio-copilot/user-broker-credentials not found in ${REGION}; run make setup-kms and re-run to grant roles/cloudkms.viewer to ${CB_SA}."
fi
if gcloud secrets describe REVIEWER_SCOPE_HMAC_KEY --project="$PROJECT_ID" &>/dev/null; then
  gcloud secrets add-iam-policy-binding REVIEWER_SCOPE_HMAC_KEY \
    --project="$PROJECT_ID" \
    --member="serviceAccount:${CB_SA}" \
    --role="roles/secretmanager.viewer" \
    --condition=None \
    --quiet
fi

echo "--- 6. Create tag-triggered build triggers ---"
SPENDING_SA="portfolio-copilot-spending-sa@${PROJECT_ID}.iam.gserviceaccount.com"
declare -A SERVICES=(
  ["advisory-mcp"]="deploy/cloudbuild.mcp.yaml"
  ["spending-mcp"]="deploy/cloudbuild.mcp.yaml"
  ["copilot"]="deploy/cloudbuild.copilot.yaml"
  ["reviewer"]="deploy/cloudbuild.reviewer.yaml"
  ["frontend"]="frontend/cloudbuild.yaml"
)
declare -A SUBSTITUTIONS=(
  ["advisory-mcp"]="^|^_REGION=${REGION}|_AR_REPO=${AR_REPO}|_COMMIT_SHA=\$SHORT_SHA|_MCP_MODE=advisory|_SERVICE=portfolio-copilot-advisory-mcp|_COMPONENT=advisory-mcp|_ALLOW_HEADLESS_IAM_CALLERS=true|_MOUNT_REVIEWER_SECRET=true|_SEC_EDGAR_USER_AGENT=${SEC_EDGAR_USER_AGENT}|_OBO_ALLOWED_CLIENT_IDS=${OBO_ALLOWED_CLIENT_IDS}"
  ["spending-mcp"]="^|^_REGION=${REGION}|_AR_REPO=${AR_REPO}|_COMMIT_SHA=\$SHORT_SHA|_MCP_MODE=spending|_SERVICE=portfolio-copilot-spending-mcp|_SERVICE_ACCOUNT=${SPENDING_SA}|_COMPONENT=spending-mcp|_ALLOW_HEADLESS_IAM_CALLERS=false|_MOUNT_REVIEWER_SECRET=false|_OBO_ALLOWED_CLIENT_IDS=${SPENDING_OBO_ALLOWED_CLIENT_IDS}"
  ["copilot"]="^|^_REGION=${REGION}|_AR_REPO=${AR_REPO}"
  ["reviewer"]="^|^_REGION=${REGION}|_AR_REPO=${AR_REPO}"
  ["frontend"]="^|^_REGION=${REGION}|_AR_REPO=${AR_REPO}|_SEC_EDGAR_USER_AGENT=${SEC_EDGAR_USER_AGENT}"
)

for SERVICE in advisory-mcp spending-mcp copilot reviewer frontend; do
  BUILD_CONFIG="${SERVICES[$SERVICE]}"
  SUBS="${SUBSTITUTIONS[$SERVICE]}"
  TRIGGER_NAME="portfolio-copilot-${SERVICE}-tag"

  if gcloud builds triggers describe "$TRIGGER_NAME" \
       --project="$PROJECT_ID" --region="$REGION" &>/dev/null; then
    echo "Trigger $TRIGGER_NAME already exists — skipping."
    continue
  fi

  echo "Creating trigger $TRIGGER_NAME (config: $BUILD_CONFIG)..."
  gcloud builds triggers create github \
    --name="$TRIGGER_NAME" \
    --repository="$REPO_RESOURCE" \
    --tag-pattern="$TAG_PATTERN" \
    --build-config="$BUILD_CONFIG" \
    --substitutions="$SUBS" \
    --project="$PROJECT_ID" \
    --region="$REGION"
done

if gcloud builds triggers describe "portfolio-copilot-mcp-tag" \
     --project="$PROJECT_ID" --region="$REGION" &>/dev/null; then
  echo "WARNING: legacy trigger portfolio-copilot-mcp-tag still exists in ${REGION}. Delete it once replaced by advisory-mcp and spending-mcp triggers:" >&2
  echo "  gcloud builds triggers delete portfolio-copilot-mcp-tag --project=${PROJECT_ID} --region=${REGION} --quiet" >&2
fi

echo ""
echo "========================================"
echo "Cloud Build triggers ready."
echo "Push a tag (e.g. 'git tag v0.1.0 && git push origin v0.1.0')"
echo "to build and deploy all services."
echo ""
echo "For manual builds without a tag, use the Makefile:"
echo "  make deploy-mcp"
echo "  make deploy-copilot-agent"
echo "  make deploy-reviewer-agent"
echo "  make deploy-frontend"
echo "========================================"
