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

# Builds the thin portfolio-copilot-agent image (FROM agent-harness-brain-base)
# and deploys it to Cloud Run using deploy/service-copilot.yaml.tmpl.
#
# Usage: ./scripts/deploy_copilot_agent.sh [PROJECT_ID] [REGION]
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=scripts/lib_gcp.sh
source "${SCRIPT_DIR}/lib_gcp.sh"

TMP_DIR="$(umask 077 && mktemp -d)"
trap 'rm -rf "${TMP_DIR}"' EXIT

PROJECT_ID="${1:-${GOOGLE_CLOUD_PROJECT:-$(gcloud config get-value project 2>/dev/null)}}"
REGION="${2:-${GOOGLE_CLOUD_LOCATION:-us-central1}}"
SERVICE_NAME="${COPILOT_SERVICE_NAME:-portfolio-copilot-agent}"
AR_REPO="${AR_REPO:-portfolio-copilot}"
HARNESS_AR_REPO="${HARNESS_AR_REPO:-agent-harness}"
HARNESS_TAG="${HARNESS_TAG:-v0.9.10}"
COMMIT_SHA="${_COMMIT_SHA:-$(git rev-parse --short HEAD 2>/dev/null || echo local)}"

HARNESS_MODEL="${HARNESS_MODEL:-gemini-4-hydrogen-medium}"
AGENT_REGISTRY_LOCATION="${AGENT_REGISTRY_LOCATION:-global}"
AGENT_REGISTRY_FETCH_SERVICE_SPECS="${AGENT_REGISTRY_FETCH_SERVICE_SPECS:-true}"
MCP_SCHEMA_EMPTY_SPEC_POLICY="${MCP_SCHEMA_EMPTY_SPEC_POLICY:-deny}"
MCP_SCHEMA_AUDIT_DRIFT="${MCP_SCHEMA_AUDIT_DRIFT:-true}"
MCP_EAGER_SERVERS="${MCP_EAGER_SERVERS:-portfolio_copilot_advisory_mcp,portfolio_copilot_spending_mcp}"
SESSION_TTL="${SESSION_TTL:-1440h}"
MEMORY_BANK_TTL="${MEMORY_BANK_TTL:-1440h}"
GEAP_SYNC_MEMORY_BANK_TTL="${GEAP_SYNC_MEMORY_BANK_TTL:-false}"
WORKSPACE_PERSISTENCE_ENABLED="${WORKSPACE_PERSISTENCE_ENABLED:-true}"
WORKSPACE_FIRESTORE_DATABASE="${WORKSPACE_FIRESTORE_DATABASE:-agent-workspaces}"
WORKSPACE_FIRESTORE_COLLECTION="${WORKSPACE_FIRESTORE_COLLECTION:-workspaces}"
WORKSPACE_FIRESTORE_TTL="${WORKSPACE_FIRESTORE_TTL:-1440h}"
WORKSPACE_PERSIST_MAX_FILE_BYTES="${WORKSPACE_PERSIST_MAX_FILE_BYTES:-262144}"
WORKSPACE_PERSIST_MAX_FILES="${WORKSPACE_PERSIST_MAX_FILES:-50}"
IAP_ENABLED="${IAP_ENABLED:-true}"
OBO_PROVIDER="${OBO_PROVIDER:-auth_manager}"
SANDBOX_ALLOW_EGRESS="${SANDBOX_ALLOW_EGRESS:-false}"
MIN_SCALE="${MIN_SCALE:-0}"
MODEL_ARMOR_ENABLED="${MODEL_ARMOR_ENABLED:-true}"
MODEL_ARMOR_TEMPLATE_ID="${MODEL_ARMOR_TEMPLATE_ID:-portfolio-copilot}"
MCP_SERVICE_NAME="${MCP_SERVICE_NAME:-portfolio-copilot-advisory-mcp}"
USE_STATIC_MCP="${USE_STATIC_MCP:-false}"
MCP_URL="${MCP_URL:-}"
STATIC_MCP_CONFIG="${STATIC_MCP_CONFIG:-/app/deploy/mcp.json}"
GEAP_AGENT_ENGINE_ID="${GEAP_AGENT_ENGINE_ID:-}"
GEAP_ENGINE_DISPLAY_NAME="${GEAP_ENGINE_DISPLAY_NAME:-portfolio-copilot-state}"
PUBLIC_BASE_URL="${PUBLIC_BASE_URL:-}"
OBO_USER_ASSERTION_ENABLED="${OBO_USER_ASSERTION_ENABLED:-}"
OBO_TRUSTED_ASSERTION_SUBJECTS_SET="${OBO_TRUSTED_ASSERTION_SUBJECTS+true}"
OBO_USER_ASSERTION_JWT_AUDIENCE_SET="${OBO_USER_ASSERTION_JWT_AUDIENCE+true}"
OBO_TRUSTED_ASSERTION_SUBJECTS="${OBO_TRUSTED_ASSERTION_SUBJECTS:-}"
OBO_USER_ASSERTION_JWT_AUDIENCE="${OBO_USER_ASSERTION_JWT_AUDIENCE:-}"
OBO_USER_ASSERTION_MODE="${OBO_USER_ASSERTION_MODE:-}"
OBO_TRUSTED_ASSERTION_CALLERS_SET="${OBO_TRUSTED_ASSERTION_CALLERS+true}"
OBO_TRUSTED_ASSERTION_CALLERS="${OBO_TRUSTED_ASSERTION_CALLERS:-}"
OBO_ALLOWED_CONTINUE_URIS="${OBO_ALLOWED_CONTINUE_URIS:-}"
OBO_DIRECT_CALLER_CALLBACK_ONLY="${OBO_DIRECT_CALLER_CALLBACK_ONLY:-false}"

if [[ -z "${PROJECT_ID}" ]]; then
  echo "Usage: $0 <PROJECT_ID> [REGION]" >&2
  exit 1
fi

if [[ "${WORKSPACE_PERSISTENCE_ENABLED}" == "true" && "${WORKSPACE_FIRESTORE_DATABASE}" == "(default)" ]]; then
  echo "ERROR: WORKSPACE_FIRESTORE_DATABASE cannot be '(default)' (reserved for BFF portfolio, HITL, and audit state). Use a dedicated database such as 'agent-workspaces'." >&2
  exit 1
fi

if [[ ( -n "${OBO_TRUSTED_ASSERTION_SUBJECTS}" && -z "${OBO_USER_ASSERTION_JWT_AUDIENCE}" ) || ( -z "${OBO_TRUSTED_ASSERTION_SUBJECTS}" && -n "${OBO_USER_ASSERTION_JWT_AUDIENCE}" ) ]]; then
  echo "ERROR: OBO_TRUSTED_ASSERTION_SUBJECTS and OBO_USER_ASSERTION_JWT_AUDIENCE must either both be set or both be empty." >&2
  exit 1
fi

if [[ -n "${OBO_USER_ASSERTION_MODE}" && "${OBO_USER_ASSERTION_MODE}" != "oidc" && "${OBO_USER_ASSERTION_MODE}" != "iap" ]]; then
  echo "ERROR: OBO_USER_ASSERTION_MODE must be 'oidc' or 'iap' (got '${OBO_USER_ASSERTION_MODE}')." >&2
  exit 1
fi

if [[ -n "${OBO_TRUSTED_ASSERTION_CALLERS}" ]]; then
  if [[ -n "${OBO_TRUSTED_ASSERTION_SUBJECTS}" || -n "${OBO_USER_ASSERTION_JWT_AUDIENCE}" ]]; then
    echo "ERROR: OBO_TRUSTED_ASSERTION_CALLERS cannot be combined with OBO_TRUSTED_ASSERTION_SUBJECTS or OBO_USER_ASSERTION_JWT_AUDIENCE." >&2
    exit 1
  fi
  if ! OBO_TRUSTED_ASSERTION_CALLERS="${OBO_TRUSTED_ASSERTION_CALLERS}" python3 - <<'PY'
import json, os, sys
try:
    callers = json.loads(os.environ["OBO_TRUSTED_ASSERTION_CALLERS"])
except json.JSONDecodeError as exc:
    print(f"ERROR: OBO_TRUSTED_ASSERTION_CALLERS must be valid JSON: {exc}", file=sys.stderr)
    sys.exit(1)
if not isinstance(callers, list) or not callers or not all(isinstance(item, dict) for item in callers):
    print("ERROR: OBO_TRUSTED_ASSERTION_CALLERS must be a non-empty JSON array of objects.", file=sys.stderr)
    sys.exit(1)
PY
  then
    exit 1
  fi
fi

if [[ "${OBO_DIRECT_CALLER_CALLBACK_ONLY}" != "true" && "${OBO_DIRECT_CALLER_CALLBACK_ONLY}" != "false" ]]; then
  echo "ERROR: OBO_DIRECT_CALLER_CALLBACK_ONLY must be 'true' or 'false' (got '${OBO_DIRECT_CALLER_CALLBACK_ONLY}')." >&2
  exit 1
fi

WILL_AUTOWIRE_ASSERTION="false"
if [[ "${IAP_ENABLED}" == "true" && "${OBO_USER_ASSERTION_ENABLED}" != "false" && -z "${OBO_TRUSTED_ASSERTION_SUBJECTS_SET}" && -z "${OBO_USER_ASSERTION_JWT_AUDIENCE_SET}" && -z "${OBO_TRUSTED_ASSERTION_CALLERS_SET}" ]]; then
  WILL_AUTOWIRE_ASSERTION="true"
fi
if [[ "${OBO_DIRECT_CALLER_CALLBACK_ONLY}" == "true" && -z "${OBO_TRUSTED_ASSERTION_CALLERS}" && -z "${OBO_TRUSTED_ASSERTION_SUBJECTS}" && "${WILL_AUTOWIRE_ASSERTION}" != "true" ]]; then
  echo "ERROR: OBO_DIRECT_CALLER_CALLBACK_ONLY=true requires OBO_TRUSTED_ASSERTION_CALLERS or OBO_TRUSTED_ASSERTION_SUBJECTS." >&2
  exit 1
fi
if [[ ( "${OBO_DIRECT_CALLER_CALLBACK_ONLY}" == "true" || -n "${OBO_ALLOWED_CONTINUE_URIS}" ) && -z "${PUBLIC_BASE_URL}" ]]; then
  echo "WARNING: PUBLIC_BASE_URL is empty while OBO_DIRECT_CALLER_CALLBACK_ONLY or OBO_ALLOWED_CONTINUE_URIS is set. Set PUBLIC_BASE_URL=https://<service-url> so CSRF cookies stay Secure behind Cloud Run's Envoy proxy." >&2
fi

BRAIN_BASE_IMAGE="${REGION}-docker.pkg.dev/${PROJECT_ID}/${HARNESS_AR_REPO}/agent-harness-brain-base:${HARNESS_TAG}"
HANDS_IMAGE="${REGION}-docker.pkg.dev/${PROJECT_ID}/${HARNESS_AR_REPO}/agent-harness-hands:${HARNESS_TAG}"
BRAIN_IMAGE="${REGION}-docker.pkg.dev/${PROJECT_ID}/${AR_REPO}/${SERVICE_NAME}:${COMMIT_SHA}"

if [[ "${USE_STATIC_MCP}" == "true" && -z "${MCP_URL}" ]]; then
  MCP_URL="$(gcloud run services describe "${MCP_SERVICE_NAME}" \
    --project="${PROJECT_ID}" \
    --region="${REGION}" \
    --format='value(status.url)' 2>/dev/null || true)"
  if [[ -n "${MCP_URL}" ]]; then
    echo "==> Discovered ${MCP_SERVICE_NAME}: ${MCP_URL}"
  fi
fi
if [[ "${USE_STATIC_MCP}" != "true" ]]; then
  MCP_URL=""
  STATIC_MCP_CONFIG=""
fi

echo "==> Building ${BRAIN_IMAGE} from ${BRAIN_BASE_IMAGE}"
gcloud builds submit \
  --project="${PROJECT_ID}" \
  --region="${REGION}" \
  --config=deploy/cloudbuild.copilot.yaml \
  --substitutions="_COMMIT_SHA=${COMMIT_SHA},_REGION=${REGION},_SERVICE=${SERVICE_NAME},_AR_REPO=${AR_REPO},_HARNESS_AR_REPO=${HARNESS_AR_REPO},_HARNESS_TAG=${HARNESS_TAG},_MCP_URL=${MCP_URL}" \
  .

PROJECT_NUMBER="$(gcloud projects describe "${PROJECT_ID}" --format='value(projectNumber)')"
AGENT_REGISTRY_SOURCE_AGENT_URN="${AGENT_REGISTRY_SOURCE_AGENT_URN:-urn:agent:projects-${PROJECT_NUMBER}:projects:${PROJECT_NUMBER}:locations:${REGION}:run:services:${SERVICE_NAME}}"
IAP_VERIFY_JWT_AUDIENCE=""
if [[ "${IAP_ENABLED}" == "true" ]]; then
  IAP_VERIFY_JWT_AUDIENCE="/projects/${PROJECT_NUMBER}/locations/${REGION}/services/${SERVICE_NAME}"
  if [[ "${WILL_AUTOWIRE_ASSERTION}" == "true" ]]; then
    FRONTEND_SA="${FRONTEND_SA:-portfolio-copilot-frontend-sa@${PROJECT_ID}.iam.gserviceaccount.com}"
    FRONTEND_SERVICE_NAME="${FRONTEND_SERVICE_NAME:-portfolio-copilot-frontend}"
    OBO_TRUSTED_ASSERTION_SUBJECTS="${FRONTEND_SA}"
    OBO_USER_ASSERTION_JWT_AUDIENCE="/projects/${PROJECT_NUMBER}/locations/${REGION}/services/${FRONTEND_SERVICE_NAME}"
    OBO_USER_ASSERTION_MODE="${OBO_USER_ASSERTION_MODE:-iap}"
  fi
fi
if [[ -z "${OBO_TRUSTED_ASSERTION_CALLERS}" ]]; then
  OBO_USER_ASSERTION_MODE="${OBO_USER_ASSERTION_MODE:-oidc}"
fi

if [[ -z "${GEAP_AGENT_ENGINE_ID}" ]]; then
  echo "==> Discovering passive GEAP ReasoningEngine in ${PROJECT_ID}/${REGION}"
  TOKEN="$(gcloud auth application-default print-access-token 2>/dev/null || gcloud auth print-access-token)"
  CURL_AUTH_CFG="${TMP_DIR}/curl-auth.cfg"
  write_curl_auth_config "${TOKEN}" "${CURL_AUTH_CFG}"
  GEAP_AGENT_ENGINE_ID="$(curl -fsS -K "${CURL_AUTH_CFG}" -H "x-goog-user-project: ${PROJECT_ID}" \
    "https://${REGION}-aiplatform.googleapis.com/v1beta1/projects/${PROJECT_ID}/locations/${REGION}/reasoningEngines" \
    | jq -r --arg pref "${GEAP_ENGINE_DISPLAY_NAME}" '
      ([.reasoningEngines[]? | select(.displayName == $pref) | .name] +
       [.reasoningEngines[]? | select(.displayName == "portfolio-copilot-state") | .name] +
       [.reasoningEngines[]? | select(.displayName == "agent-harness-state") | .name])
      | first // empty' \
    | awk -F'/' '{print $NF}' || true)"
  if [[ -z "${GEAP_AGENT_ENGINE_ID}" ]]; then
    echo "ERROR: GEAP_AGENT_ENGINE_ID is unset and no passive GEAP state engine was found." >&2
    exit 1
  fi
  echo "    Using GEAP_AGENT_ENGINE_ID=${GEAP_AGENT_ENGINE_ID}"
fi

RENDERED="${TMP_DIR}/service.yaml"

export PROJECT_ID PROJECT_NUMBER REGION SERVICE_NAME BRAIN_IMAGE HANDS_IMAGE HARNESS_MODEL \
  IAP_ENABLED IAP_VERIFY_JWT_AUDIENCE OBO_PROVIDER SANDBOX_ALLOW_EGRESS MIN_SCALE \
  AGENT_REGISTRY_LOCATION AGENT_REGISTRY_SOURCE_AGENT_URN AGENT_REGISTRY_FETCH_SERVICE_SPECS \
  MCP_SCHEMA_EMPTY_SPEC_POLICY MCP_SCHEMA_AUDIT_DRIFT MCP_EAGER_SERVERS \
  GEAP_AGENT_ENGINE_ID SESSION_TTL MEMORY_BANK_TTL GEAP_SYNC_MEMORY_BANK_TTL \
  WORKSPACE_PERSISTENCE_ENABLED WORKSPACE_FIRESTORE_DATABASE WORKSPACE_FIRESTORE_COLLECTION \
  WORKSPACE_FIRESTORE_TTL WORKSPACE_PERSIST_MAX_FILE_BYTES WORKSPACE_PERSIST_MAX_FILES \
  MODEL_ARMOR_ENABLED MODEL_ARMOR_TEMPLATE_ID \
  PUBLIC_BASE_URL OBO_TRUSTED_ASSERTION_SUBJECTS OBO_USER_ASSERTION_JWT_AUDIENCE OBO_USER_ASSERTION_MODE \
  OBO_TRUSTED_ASSERTION_CALLERS OBO_ALLOWED_CONTINUE_URIS OBO_DIRECT_CALLER_CALLBACK_ONLY STATIC_MCP_CONFIG

# JSON-encode each substituted scalar so values containing quotes or newlines
# (such as OBO_TRUSTED_ASSERTION_CALLERS) remain valid YAML 1.2 strings while
# leaving $(SESSION_DIR) untouched.
python3 - <<'PY' > "${RENDERED}"
import json, os, re

with open("deploy/service-copilot.yaml.tmpl", "r", encoding="utf-8") as f:
    text = f.read()

keys = {
    "PROJECT_ID",
    "PROJECT_NUMBER",
    "REGION",
    "SERVICE_NAME",
    "BRAIN_IMAGE",
    "HANDS_IMAGE",
    "HARNESS_MODEL",
    "IAP_ENABLED",
    "IAP_VERIFY_JWT_AUDIENCE",
    "OBO_PROVIDER",
    "SANDBOX_ALLOW_EGRESS",
    "MIN_SCALE",
    "AGENT_REGISTRY_LOCATION",
    "AGENT_REGISTRY_SOURCE_AGENT_URN",
    "AGENT_REGISTRY_FETCH_SERVICE_SPECS",
    "MCP_SCHEMA_EMPTY_SPEC_POLICY",
    "MCP_SCHEMA_AUDIT_DRIFT",
    "MCP_EAGER_SERVERS",
    "GEAP_AGENT_ENGINE_ID",
    "SESSION_TTL",
    "MEMORY_BANK_TTL",
    "GEAP_SYNC_MEMORY_BANK_TTL",
    "WORKSPACE_PERSISTENCE_ENABLED",
    "WORKSPACE_FIRESTORE_DATABASE",
    "WORKSPACE_FIRESTORE_COLLECTION",
    "WORKSPACE_FIRESTORE_TTL",
    "WORKSPACE_PERSIST_MAX_FILE_BYTES",
    "WORKSPACE_PERSIST_MAX_FILES",
    "MODEL_ARMOR_ENABLED",
    "MODEL_ARMOR_TEMPLATE_ID",
    "PUBLIC_BASE_URL",
    "OBO_TRUSTED_ASSERTION_SUBJECTS",
    "OBO_USER_ASSERTION_JWT_AUDIENCE",
    "OBO_USER_ASSERTION_MODE",
    "OBO_TRUSTED_ASSERTION_CALLERS",
    "OBO_ALLOWED_CONTINUE_URIS",
    "OBO_DIRECT_CALLER_CALLBACK_ONLY",
    "STATIC_MCP_CONFIG",
}

def replace_var(match):
    key = match.group(1) or match.group(2)
    if key not in keys:
        return match.group(0)
    return json.dumps(os.environ.get(key, ""))

print(re.sub(r'"\$\{([A-Z0-9_]+)\}"|\$\{([A-Z0-9_]+)\}', replace_var, text), end="")
PY

echo "==> Deploying ${SERVICE_NAME} to Cloud Run (${PROJECT_ID}/${REGION}, IAP_ENABLED=${IAP_ENABLED})"
gcloud beta run services replace "${RENDERED}" \
  --project="${PROJECT_ID}" \
  --region="${REGION}"

SERVICE_URL="$(gcloud run services describe "${SERVICE_NAME}" \
  --project="${PROJECT_ID}" \
  --region="${REGION}" \
  --format='value(status.url)')"
echo "==> Deployed ${SERVICE_NAME}: ${SERVICE_URL}"
