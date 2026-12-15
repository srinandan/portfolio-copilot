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

# Configures least-privilege Agent Identity IAM, read-only MCP invoker IAM,
# and Native Cloud Run IAP access for portfolio-reviewer-agent (Phase 5).
#
# Usage: ./scripts/setup_reviewer_bindings.sh [PROJECT_ID] [REGION]
set -euo pipefail

PROJECT_ID="${1:-${GOOGLE_CLOUD_PROJECT:-$(gcloud config get-value project 2>/dev/null)}}"
REGION="${2:-${GOOGLE_CLOUD_LOCATION:-us-central1}}"
SERVICE_NAME="${REVIEWER_SERVICE_NAME:-portfolio-reviewer-agent}"
MCP_SERVICE_NAME="${MCP_SERVICE_NAME:-portfolio-copilot-mcp}"
FRONTEND_SA="${FRONTEND_SA:-portfolio-copilot-frontend-sa@${PROJECT_ID}.iam.gserviceaccount.com}"
SMOKE_SA="${SMOKE_SA:-agent-harness-smoke@${PROJECT_ID}.iam.gserviceaccount.com}"
WORKSPACE_PERSISTENCE_ENABLED="${WORKSPACE_PERSISTENCE_ENABLED:-false}"

if [[ -z "${PROJECT_ID}" ]]; then
  echo "Usage: $0 <PROJECT_ID> [REGION]" >&2
  exit 1
fi

PROJECT_NUMBER="$(gcloud projects describe "${PROJECT_ID}" --format='value(projectNumber)')"
ORG_ID="$(gcloud projects get-ancestors "${PROJECT_ID}" --format='json' | python3 -c '
import json, sys
for item in json.load(sys.stdin):
    if item.get("type") == "organization":
        print(item.get("id", ""))
        break
')"

if [[ -z "${ORG_ID}" ]]; then
  echo "ERROR: Could not resolve organization ID for ${PROJECT_ID}" >&2
  exit 1
fi

AGENT_PRINCIPAL="principal://agents.global.org-${ORG_ID}.system.id.goog/resources/run/projects/${PROJECT_NUMBER}/locations/${REGION}/services/${SERVICE_NAME}"
echo "==> Reviewer Agent Identity principal: ${AGENT_PRINCIPAL}"

echo "==> Granting least-privilege project-level IAM roles to ${SERVICE_NAME}"
REVIEWER_ROLES=(
  roles/agentregistry.viewer
  roles/aiplatform.user
  roles/logging.logWriter
  roles/mcp.toolUser
  roles/modelarmor.user
  roles/serviceusage.serviceUsageConsumer
  roles/telemetry.writer
)
if [[ "${WORKSPACE_PERSISTENCE_ENABLED}" == "true" ]]; then
  REVIEWER_ROLES+=(roles/datastore.user)
else
  echo "    skipping roles/datastore.user (WORKSPACE_PERSISTENCE_ENABLED=${WORKSPACE_PERSISTENCE_ENABLED})"
fi
for role in "${REVIEWER_ROLES[@]}"; do
  gcloud projects add-iam-policy-binding "${PROJECT_ID}" \
    --member="${AGENT_PRINCIPAL}" \
    --role="${role}" \
    --condition=None \
    --quiet >/dev/null
  echo "    granted ${role}"
done

echo "==> Granting per-skill IAM (roles/agentregistry.viewer) for reviewer skill only"
REVIEWER_SKILL="private-reviewer"
if gcloud agent-registry skills describe "${REVIEWER_SKILL}" --project="${PROJECT_ID}" --location=global >/dev/null 2>&1; then
  gcloud agent-registry skills add-iam-policy-binding "${REVIEWER_SKILL}" \
    --project="${PROJECT_ID}" \
    --location=global \
    --member="${AGENT_PRINCIPAL}" \
    --role="roles/agentregistry.viewer" \
    --quiet >/dev/null
  echo "    granted roles/agentregistry.viewer on skill ${REVIEWER_SKILL}"
else
  echo "    WARNING: skill ${REVIEWER_SKILL} not found in global; run 'make register-skills' first" >&2
fi

echo "==> Granting roles/aiplatform.agentContextEditor on passive GEAP ReasoningEngine"
TOKEN="$(gcloud auth application-default print-access-token 2>/dev/null || gcloud auth print-access-token)"
AIPLATFORM_BASE="https://${REGION}-aiplatform.googleapis.com/v1beta1/projects/${PROJECT_ID}/locations/${REGION}"
GEAP_AGENT_ENGINE_ID="${GEAP_AGENT_ENGINE_ID:-}"
GEAP_ENGINE_DISPLAY_NAME="${GEAP_ENGINE_DISPLAY_NAME:-portfolio-copilot-state}"
if [[ -z "${GEAP_AGENT_ENGINE_ID}" ]]; then
  GEAP_AGENT_ENGINE_ID="$(curl -fsS -H "Authorization: Bearer ${TOKEN}" -H "x-goog-user-project: ${PROJECT_ID}" \
    "${AIPLATFORM_BASE}/reasoningEngines" \
    | jq -r --arg pref "${GEAP_ENGINE_DISPLAY_NAME}" '
      ([.reasoningEngines[]? | select(.displayName == $pref) | .name] +
       [.reasoningEngines[]? | select(.displayName == "portfolio-copilot-state") | .name] +
       [.reasoningEngines[]? | select(.displayName == "agent-harness-state") | .name])
      | first // empty' \
    | awk -F'/' '{print $NF}' || true)"
fi
if [[ -n "${GEAP_AGENT_ENGINE_ID}" ]]; then
  RE_IAM_BASE="${AIPLATFORM_BASE}/reasoningEngines/${GEAP_AGENT_ENGINE_ID}"
  RE_POLICY="$(curl -fsSL -X POST \
    -H "Authorization: Bearer ${TOKEN}" \
    -H "x-goog-user-project: ${PROJECT_ID}" \
    -H "Content-Type: application/json" \
    "${RE_IAM_BASE}:getIamPolicy" \
    -d '{}')"
  UPDATED_RE_POLICY="$(RE_POLICY="${RE_POLICY}" AGENT_PRINCIPAL="${AGENT_PRINCIPAL}" python3 - <<'PY'
import json, os
policy = json.loads(os.environ["RE_POLICY"])
member = os.environ["AGENT_PRINCIPAL"]
role = "roles/aiplatform.agentContextEditor"
bindings = policy.setdefault("bindings", [])
for b in bindings:
    if b.get("role") == role:
        members = b.setdefault("members", [])
        if member not in members:
            members.append(member)
        break
else:
    bindings.append({"role": role, "members": [member]})
print(json.dumps({"policy": policy}))
PY
)"
  curl -fsSL -X POST \
    -H "Authorization: Bearer ${TOKEN}" \
    -H "x-goog-user-project: ${PROJECT_ID}" \
    -H "Content-Type: application/json" \
    "${RE_IAM_BASE}:setIamPolicy" \
    -d "${UPDATED_RE_POLICY}" >/dev/null
  echo "    granted roles/aiplatform.agentContextEditor on reasoningEngines/${GEAP_AGENT_ENGINE_ID}"
fi

echo "==> Granting roles/run.invoker on ${MCP_SERVICE_NAME} to ${SERVICE_NAME} (read-only Cloud Run IAM)"
gcloud run services add-iam-policy-binding "${MCP_SERVICE_NAME}" \
  --project="${PROJECT_ID}" \
  --region="${REGION}" \
  --member="${AGENT_PRINCIPAL}" \
  --role="roles/run.invoker" \
  --quiet >/dev/null

echo "==> Granting roles/run.invoker on ${SERVICE_NAME} to IAP service agent"
IAP_SERVICE_AGENT="service-${PROJECT_NUMBER}@gcp-sa-iap.iam.gserviceaccount.com"
gcloud run services add-iam-policy-binding "${SERVICE_NAME}" \
  --project="${PROJECT_ID}" \
  --region="${REGION}" \
  --member="serviceAccount:${IAP_SERVICE_AGENT}" \
  --role="roles/run.invoker" \
  --quiet >/dev/null

echo "==> Granting IAP access and programmaticClients on ${SERVICE_NAME}"
PROGRAMMATIC_CLIENT_IDS=()
for member in "serviceAccount:${FRONTEND_SA}" "serviceAccount:${SMOKE_SA}"; do
  sa_email="${member#serviceAccount:}"
  if gcloud iam service-accounts describe "${sa_email}" --project="${PROJECT_ID}" >/dev/null 2>&1; then
    gcloud beta iap web add-iam-policy-binding \
      --project="${PROJECT_ID}" \
      --resource-type=cloud-run \
      --region="${REGION}" \
      --service="${SERVICE_NAME}" \
      --member="${member}" \
      --role="roles/iap.httpsResourceAccessor" \
      --quiet >/dev/null
    echo "    granted IAP access to ${member}"
    cid="$(gcloud iam service-accounts describe "${sa_email}" --project="${PROJECT_ID}" --format='value(oauth2ClientId)')"
    if [[ -n "${cid}" ]]; then
      PROGRAMMATIC_CLIENT_IDS+=("${cid}")
    fi
  fi
done

if [[ "${#PROGRAMMATIC_CLIENT_IDS[@]}" -gt 0 ]]; then
  IAP_SETTINGS_JSON="$(gcloud beta iap settings get \
    --project="${PROJECT_ID}" \
    --resource-type=cloud-run \
    --region="${REGION}" \
    --service="${SERVICE_NAME}" \
    --format=json)"
  IAP_SETTINGS_FILE="$(mktemp -t reviewer-iap-XXXXXX.json)"
  trap 'rm -f "${IAP_SETTINGS_FILE}"' EXIT
  IAP_SETTINGS_JSON="${IAP_SETTINGS_JSON}" CLIENT_IDS="$(IFS=,; echo "${PROGRAMMATIC_CLIENT_IDS[*]}")" python3 - <<'PY' > "${IAP_SETTINGS_FILE}"
import json, os
doc = json.loads(os.environ["IAP_SETTINGS_JSON"])
doc.pop("name", None)
oauth = doc.setdefault("accessSettings", {}).setdefault("oauthSettings", {})
clients = list(oauth.get("programmaticClients") or [])
for cid in os.environ["CLIENT_IDS"].split(","):
    cid = cid.strip()
    if cid and cid not in clients:
        clients.append(cid)
oauth["programmaticClients"] = clients
print(json.dumps(doc, indent=2))
PY
  gcloud beta iap settings set "${IAP_SETTINGS_FILE}" \
    --project="${PROJECT_ID}" \
    --resource-type=cloud-run \
    --region="${REGION}" \
    --service="${SERVICE_NAME}" >/dev/null
  echo "    registered programmaticClients: ${PROGRAMMATIC_CLIENT_IDS[*]}"
fi

ACTIVE_ACCOUNT="${IAP_USER_ACCOUNT:-$(gcloud config get-value account 2>/dev/null || true)}"
if [[ -n "${ACTIVE_ACCOUNT}" && "${ACTIVE_ACCOUNT}" != *".gserviceaccount.com" ]]; then
  gcloud beta iap web add-iam-policy-binding \
    --project="${PROJECT_ID}" \
    --resource-type=cloud-run \
    --region="${REGION}" \
    --service="${SERVICE_NAME}" \
    --member="user:${ACTIVE_ACCOUNT}" \
    --role="roles/iap.httpsResourceAccessor" \
    --quiet >/dev/null
  echo "    granted IAP access to user:${ACTIVE_ACCOUNT}"
fi

echo "==> Ensuring REVIEWER_SCOPE_HMAC_KEY secret access for frontend and MCP service accounts (ADR-0039)"
MCP_SA="${MCP_SA:-portfolio-copilot-mcp-sa@${PROJECT_ID}.iam.gserviceaccount.com}"
if gcloud secrets describe REVIEWER_SCOPE_HMAC_KEY --project="${PROJECT_ID}" >/dev/null 2>&1; then
  for sa_email in "${FRONTEND_SA}" "${MCP_SA}"; do
    if gcloud iam service-accounts describe "${sa_email}" --project="${PROJECT_ID}" >/dev/null 2>&1; then
      gcloud secrets add-iam-policy-binding REVIEWER_SCOPE_HMAC_KEY \
        --project="${PROJECT_ID}" \
        --member="serviceAccount:${sa_email}" \
        --role="roles/secretmanager.secretAccessor" \
        --quiet >/dev/null
      echo "    granted secretAccessor on REVIEWER_SCOPE_HMAC_KEY to ${sa_email}"
    fi
  done
else
  echo "    NOTE: Secret REVIEWER_SCOPE_HMAC_KEY not found; run ./scripts/setup_secrets.sh ${PROJECT_ID} to enable scoped headless Reviewer enforcement."
fi

echo "==> Reviewer IAM and IAP setup complete for ${SERVICE_NAME}"
