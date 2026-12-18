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

# Configures Agent Identity IAM, Cloud Run MCP invoker IAM, IAP access, and
# Agent Registry Bindings for portfolio-copilot-agent (Phase 3).
#
# Usage: ./scripts/setup_copilot_bindings.sh [PROJECT_ID] [REGION]
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=scripts/lib_gcp.sh
source "${SCRIPT_DIR}/lib_gcp.sh"

TMP_DIR="$(umask 077 && mktemp -d)"
trap 'rm -rf "${TMP_DIR}"' EXIT
CURL_AUTH_CFG="${TMP_DIR}/curl-auth.cfg"

PROJECT_ID="${1:-${GOOGLE_CLOUD_PROJECT:-$(gcloud config get-value project 2>/dev/null)}}"
REGION="${2:-${GOOGLE_CLOUD_LOCATION:-us-central1}}"
SERVICE_NAME="${COPILOT_SERVICE_NAME:-portfolio-copilot-agent}"
MCP_SERVICE_NAME="${MCP_SERVICE_NAME:-portfolio-copilot-advisory-mcp}"
SPENDING_MCP_SERVICE_NAME="${SPENDING_MCP_SERVICE_NAME:-portfolio-copilot-spending-mcp}"
FRONTEND_SA="${FRONTEND_SA:-portfolio-copilot-frontend-sa@${PROJECT_ID}.iam.gserviceaccount.com}"
SMOKE_SA="${SMOKE_SA:-agent-harness-smoke@${PROJECT_ID}.iam.gserviceaccount.com}"
WORKSPACE_PERSISTENCE_ENABLED="${WORKSPACE_PERSISTENCE_ENABLED:-true}"
WORKSPACE_FIRESTORE_DATABASE="${WORKSPACE_FIRESTORE_DATABASE:-agent-workspaces}"
MEMORY_BANK_TTL="${MEMORY_BANK_TTL:-1440h}"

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
echo "==> Agent Identity principal: ${AGENT_PRINCIPAL}"

echo "==> Granting project-level IAM roles to ${SERVICE_NAME} agent identity"
COPILOT_ROLES=(
  roles/agentregistry.viewer
  roles/aiplatform.user
  roles/logging.logWriter
  roles/mcp.toolUser
  roles/modelarmor.user
  roles/serviceusage.serviceUsageConsumer
  roles/telemetry.writer
)
for role in "${COPILOT_ROLES[@]}"; do
  gcloud projects add-iam-policy-binding "${PROJECT_ID}" \
    --member="${AGENT_PRINCIPAL}" \
    --role="${role}" \
    --condition=None \
    --quiet >/dev/null
  echo "    granted ${role}"
done

# Always strip any legacy unconditional roles/datastore.user binding so Copilot
# can never read or write the (default) Firestore DB holding BFF state (ADR-0035/0039).
gcloud projects remove-iam-policy-binding "${PROJECT_ID}" \
  --member="${AGENT_PRINCIPAL}" \
  --role="roles/datastore.user" \
  --condition=None \
  --quiet >/dev/null 2>&1 || true

if [[ "${WORKSPACE_PERSISTENCE_ENABLED}" == "true" ]]; then
  if [[ "${WORKSPACE_FIRESTORE_DATABASE}" == "(default)" ]]; then
    echo "ERROR: WORKSPACE_FIRESTORE_DATABASE cannot be '(default)' (reserved for BFF portfolio, HITL, and audit state). Use a dedicated database such as 'agent-workspaces'." >&2
    exit 1
  fi
  gcloud projects add-iam-policy-binding "${PROJECT_ID}" \
    --member="${AGENT_PRINCIPAL}" \
    --role="roles/datastore.user" \
    --condition="expression=resource.name=='projects/${PROJECT_ID}/databases/${WORKSPACE_FIRESTORE_DATABASE}',title=copilot-workspace-db-only,description=Restrict agent workspace persistence to dedicated Firestore database ${WORKSPACE_FIRESTORE_DATABASE}" \
    --quiet >/dev/null
  echo "    granted roles/datastore.user scoped to Firestore database ${WORKSPACE_FIRESTORE_DATABASE}"
else
  echo "    skipping roles/datastore.user (WORKSPACE_PERSISTENCE_ENABLED=${WORKSPACE_PERSISTENCE_ENABLED})"
fi

echo "==> Granting per-skill IAM (roles/agentregistry.viewer) for copilot skills only"
COPILOT_SKILLS=(
  "private-goals-onboarding"
  "private-spending-analysis"
  "private-portfolio-analysis"
  "private-research"
  "private-action-drafting"
  "private-equity-research"
  "private-suitability"
)
for skill_id in "${COPILOT_SKILLS[@]}"; do
  if gcloud agent-registry skills describe "${skill_id}" --project="${PROJECT_ID}" --location=global >/dev/null 2>&1; then
    gcloud agent-registry skills add-iam-policy-binding "${skill_id}" \
      --project="${PROJECT_ID}" \
      --location=global \
      --member="${AGENT_PRINCIPAL}" \
      --role="roles/agentregistry.viewer" \
      --quiet >/dev/null
    echo "    granted roles/agentregistry.viewer on skill ${skill_id}"
  else
    echo "    WARNING: skill ${skill_id} not found in global; run 'make register-skills' first" >&2
  fi
done

echo "==> Granting roles/aiplatform.agentContextEditor on passive GEAP ReasoningEngine"
TOKEN="$(gcloud auth application-default print-access-token 2>/dev/null || gcloud auth print-access-token)"
write_curl_auth_config "${TOKEN}" "${CURL_AUTH_CFG}"
AIPLATFORM_BASE="https://${REGION}-aiplatform.googleapis.com/v1beta1/projects/${PROJECT_ID}/locations/${REGION}"
GEAP_AGENT_ENGINE_ID="${GEAP_AGENT_ENGINE_ID:-}"
GEAP_ENGINE_DISPLAY_NAME="${GEAP_ENGINE_DISPLAY_NAME:-portfolio-copilot-state}"
if [[ -z "${GEAP_AGENT_ENGINE_ID}" ]]; then
  GEAP_AGENT_ENGINE_ID="$(curl -fsS -K "${CURL_AUTH_CFG}" -H "x-goog-user-project: ${PROJECT_ID}" \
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
    -K "${CURL_AUTH_CFG}" \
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
    -K "${CURL_AUTH_CFG}" \
    -H "x-goog-user-project: ${PROJECT_ID}" \
    -H "Content-Type: application/json" \
    "${RE_IAM_BASE}:setIamPolicy" \
    -d "${UPDATED_RE_POLICY}" >/dev/null
  echo "    granted roles/aiplatform.agentContextEditor on reasoningEngines/${GEAP_AGENT_ENGINE_ID}"
  RE_DISPLAY_NAME="$(curl -fsS -K "${CURL_AUTH_CFG}" -H "x-goog-user-project: ${PROJECT_ID}" \
    "${RE_IAM_BASE}" | jq -r '.displayName // empty' || true)"
  if [[ "${RE_DISPLAY_NAME}" == portfolio-copilot* ]]; then
    curl -fsSL -X PATCH \
      -K "${CURL_AUTH_CFG}" \
      -H "x-goog-user-project: ${PROJECT_ID}" \
      -H "Content-Type: application/json" \
      "${RE_IAM_BASE}?updateMask=labels" \
      -d '{"labels":{"appid":"portfolio-copilot"}}' >/dev/null 2>&1 || true
    echo "    ensured label appid=portfolio-copilot on reasoningEngines/${GEAP_AGENT_ENGINE_ID}"

    TTL_SECS="$(MEMORY_BANK_TTL="${MEMORY_BANK_TTL}" python3 - <<'PY'
import os, re, sys
raw = os.environ.get("MEMORY_BANK_TTL", "").strip()
if not raw or raw in ("0", "0s", "0m", "0h", "none", "off", "false"):
    print(0)
    sys.exit(0)
if not re.fullmatch(r"(?:\d+[hms])+", raw):
    print(
        f"ERROR: invalid MEMORY_BANK_TTL {raw!r} (expected Go duration using h/m/s such as '1440h', or '0s' to disable)",
        file=sys.stderr,
    )
    sys.exit(1)
total = 0
for val, unit in re.findall(r"(\d+)([hms])", raw):
    n = int(val)
    total += n * (3600 if unit == "h" else 60 if unit == "m" else 1)
print(total)
PY
)"
    if (( TTL_SECS > 0 )); then
      curl -fsSL -X PATCH \
        -K "${CURL_AUTH_CFG}" \
        -H "x-goog-user-project: ${PROJECT_ID}" \
        -H "Content-Type: application/json" \
        "${RE_IAM_BASE}?updateMask=contextSpec.memoryBankConfig.ttlConfig.defaultTtl" \
        -d "{\"contextSpec\":{\"memoryBankConfig\":{\"ttlConfig\":{\"defaultTtl\":\"${TTL_SECS}s\"}}}}" >/dev/null
      echo "    configured Memory Bank defaultTtl=${TTL_SECS}s on reasoningEngines/${GEAP_AGENT_ENGINE_ID}"
    else
      echo "    skipping Memory Bank defaultTtl reconciliation (MEMORY_BANK_TTL=${MEMORY_BANK_TTL})"
    fi
  fi
else
  echo "    WARNING: No passive GEAP ReasoningEngine found; skipping agentContextEditor binding." >&2
fi

echo "==> Granting roles/run.invoker on ${MCP_SERVICE_NAME} to ${SERVICE_NAME}"
gcloud run services add-iam-policy-binding "${MCP_SERVICE_NAME}" \
  --project="${PROJECT_ID}" \
  --region="${REGION}" \
  --member="${AGENT_PRINCIPAL}" \
  --role="roles/run.invoker" \
  --quiet >/dev/null

if gcloud run services describe "${SPENDING_MCP_SERVICE_NAME}" --project="${PROJECT_ID}" --region="${REGION}" >/dev/null 2>&1; then
  echo "==> Granting roles/run.invoker on ${SPENDING_MCP_SERVICE_NAME} to ${SERVICE_NAME}"
  gcloud run services add-iam-policy-binding "${SPENDING_MCP_SERVICE_NAME}" \
    --project="${PROJECT_ID}" \
    --region="${REGION}" \
    --member="${AGENT_PRINCIPAL}" \
    --role="roles/run.invoker" \
    --quiet >/dev/null
else
  echo "    WARNING: Cloud Run service ${SPENDING_MCP_SERVICE_NAME} not found in ${REGION}; run 'make deploy-spending-mcp' and re-run this script to grant roles/run.invoker." >&2
fi

echo "==> Granting roles/run.invoker on ${SERVICE_NAME} to IAP service agent"
IAP_SERVICE_AGENT="service-${PROJECT_NUMBER}@gcp-sa-iap.iam.gserviceaccount.com"
gcloud beta services identity create --service=iap.googleapis.com --project="${PROJECT_ID}" >/dev/null 2>&1 || true
gcloud run services add-iam-policy-binding "${SERVICE_NAME}" \
  --project="${PROJECT_ID}" \
  --region="${REGION}" \
  --member="serviceAccount:${IAP_SERVICE_AGENT}" \
  --role="roles/run.invoker" \
  --quiet >/dev/null

echo "==> Granting IAP access (roles/iap.httpsResourceAccessor) and programmaticClients on ${SERVICE_NAME}"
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
  IAP_SETTINGS_FILE="${TMP_DIR}/iap-settings.json"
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

echo "==> Resolving Agent Registry URNs"
SOURCE_AGENT_URN="$(gcloud agent-registry agents list \
  --project="${PROJECT_ID}" \
  --location="${REGION}" \
  --filter="agentId:run:services:${SERVICE_NAME}" \
  --format='value(agentId)' \
  --limit=1)"
if [[ -z "${SOURCE_AGENT_URN}" ]]; then
  SOURCE_AGENT_URN="urn:agent:projects-${PROJECT_NUMBER}:projects:${PROJECT_NUMBER}:locations:${REGION}:run:services:${SERVICE_NAME}"
  echo "    auto-registration pending; using canonical URN ${SOURCE_AGENT_URN}"
else
  echo "    source agent URN: ${SOURCE_AGENT_URN}"
fi

MCP_URN="$(gcloud agent-registry mcp-servers list \
  --project="${PROJECT_ID}" \
  --location="${REGION}" \
  --filter="mcpServerId:services:${MCP_SERVICE_NAME}" \
  --format='value(mcpServerId)' \
  --limit=1)"
if [[ -z "${MCP_URN}" ]]; then
  MCP_URN="urn:mcp:projects-${PROJECT_NUMBER}:projects:${PROJECT_NUMBER}:locations:${REGION}:agentregistry:services:${MCP_SERVICE_NAME}"
fi
echo "    MCP URN: ${MCP_URN}"

# Agent Identity auth-providers update currently accepts --update-labels with HTTP 200
# without persisting labels on describe, so labels are not reconciled here.

MCP_AUTH_PROVIDER="${MCP_AUTH_PROVIDER:-}"
# Use Google's canonical userinfo.email scope URL (not the shorthand "email")
# so Auth Manager's granted-scope check matches Google OAuth's token response.
MCP_AUTH_SCOPES="${MCP_AUTH_SCOPES:-openid,https://www.googleapis.com/auth/userinfo.email}"
MCP_BINDING_ID="${SERVICE_NAME}-advisory"
if [[ -n "${MCP_AUTH_PROVIDER}" ]]; then
  echo "==> Granting roles/agentidentity.user on ${MCP_AUTH_PROVIDER}"
  gcloud agent-identity auth-providers add-iam-policy-binding "${MCP_AUTH_PROVIDER}" \
    --project="${PROJECT_ID}" \
    --location="${REGION}" \
    --member="${AGENT_PRINCIPAL}" \
    --role="roles/agentidentity.user" \
    --quiet >/dev/null
  if gcloud agent-registry bindings describe "${MCP_BINDING_ID}" --project="${PROJECT_ID}" --location="${REGION}" >/dev/null 2>&1; then
    echo "==> Binding ${MCP_BINDING_ID} already exists"
  else
    echo "==> Creating Agent Registry binding ${MCP_BINDING_ID}"
    gcloud agent-registry bindings create "${MCP_BINDING_ID}" \
      --project="${PROJECT_ID}" \
      --location="${REGION}" \
      --display-name="Portfolio Copilot Agent to Portfolio Copilot Advisory MCP" \
      --description="Binds ${SERVICE_NAME} to private Cloud Run MCP ${MCP_SERVICE_NAME} (X-Serverless-Authorization Cloud Run IAM + Auth Manager OBO)" \
      --source-identifier="${SOURCE_AGENT_URN}" \
      --target-identifier="${MCP_URN}" \
      --auth-provider-binding="projects/${PROJECT_ID}/locations/${REGION}/authProviders/${MCP_AUTH_PROVIDER}" \
      --auth-provider-binding-scopes="${MCP_AUTH_SCOPES}"
  fi
else
  echo "==> Skipping Agent Registry binding ${MCP_BINDING_ID} (Agent Registry CreateBinding requires --auth-provider-binding; set MCP_AUTH_PROVIDER=<provider-id> or configure STATIC_MCP_CONFIG with cloud_run_iam:true)"
fi

SPENDING_AUTH_PROVIDER="${SPENDING_AUTH_PROVIDER:-${MCP_AUTH_PROVIDER}}"
SPENDING_AUTH_SCOPES="${SPENDING_AUTH_SCOPES:-openid,https://www.googleapis.com/auth/userinfo.email,https://www.googleapis.com/auth/bigquery.readonly}"
SPENDING_BINDING_ID="${SERVICE_NAME}-spending"
if [[ -n "${SPENDING_AUTH_PROVIDER}" ]]; then
  if [[ "${SPENDING_AUTH_PROVIDER}" != "${MCP_AUTH_PROVIDER}" ]]; then
    echo "==> Granting roles/agentidentity.user on ${SPENDING_AUTH_PROVIDER}"
    gcloud agent-identity auth-providers add-iam-policy-binding "${SPENDING_AUTH_PROVIDER}" \
      --project="${PROJECT_ID}" \
      --location="${REGION}" \
      --member="${AGENT_PRINCIPAL}" \
      --role="roles/agentidentity.user" \
      --quiet >/dev/null
  fi

  SPENDING_MCP_URN="$(gcloud agent-registry mcp-servers list \
    --project="${PROJECT_ID}" \
    --location="${REGION}" \
    --filter="mcpServerId:services:${SPENDING_MCP_SERVICE_NAME}" \
    --format='value(mcpServerId)' \
    --limit=1)"
  if [[ -z "${SPENDING_MCP_URN}" ]]; then
    SPENDING_MCP_URN="urn:mcp:projects-${PROJECT_NUMBER}:projects:${PROJECT_NUMBER}:locations:${REGION}:agentregistry:services:${SPENDING_MCP_SERVICE_NAME}"
  fi
  echo "    Spending MCP URN: ${SPENDING_MCP_URN}"

  if gcloud agent-registry bindings describe "${SPENDING_BINDING_ID}" --project="${PROJECT_ID}" --location="${REGION}" >/dev/null 2>&1; then
    echo "==> Binding ${SPENDING_BINDING_ID} already exists"
  else
    echo "==> Creating Agent Registry binding ${SPENDING_BINDING_ID}"
    gcloud agent-registry bindings create "${SPENDING_BINDING_ID}" \
      --project="${PROJECT_ID}" \
      --location="${REGION}" \
      --display-name="Portfolio Copilot Agent to Spending MCP (3LO OBO)" \
      --description="Binds ${SERVICE_NAME} to private Cloud Run MCP ${SPENDING_MCP_SERVICE_NAME} (Cloud Run IAM + Auth Manager 3LO OBO with bigquery.readonly)" \
      --source-identifier="${SOURCE_AGENT_URN}" \
      --target-identifier="${SPENDING_MCP_URN}" \
      --auth-provider-binding="projects/${PROJECT_ID}/locations/${REGION}/authProviders/${SPENDING_AUTH_PROVIDER}" \
      --auth-provider-binding-scopes="${SPENDING_AUTH_SCOPES}"
  fi
else
  echo "==> Skipping Agent Registry binding ${SPENDING_BINDING_ID} (set SPENDING_AUTH_PROVIDER or MCP_AUTH_PROVIDER=<provider-id>)"
fi

echo "==> Granting Cloud KMS access on user-broker-credentials (encrypt/decrypt to ${FRONTEND_SA}, decrypt-only to advisory MCP SA)"
ADVISORY_SA="portfolio-copilot-advisory-sa@${PROJECT_ID}.iam.gserviceaccount.com"
if gcloud kms keys describe "user-broker-credentials" \
  --keyring="portfolio-copilot" \
  --location="${REGION}" \
  --project="${PROJECT_ID}" >/dev/null 2>&1; then
  if gcloud iam service-accounts describe "${FRONTEND_SA}" --project="${PROJECT_ID}" >/dev/null 2>&1; then
    gcloud kms keys add-iam-policy-binding "user-broker-credentials" \
      --keyring="portfolio-copilot" \
      --location="${REGION}" \
      --project="${PROJECT_ID}" \
      --member="serviceAccount:${FRONTEND_SA}" \
      --role="roles/cloudkms.cryptoKeyEncrypterDecrypter" \
      --condition=None \
      --quiet >/dev/null
    echo "    granted roles/cloudkms.cryptoKeyEncrypterDecrypter on user-broker-credentials to ${FRONTEND_SA}"
  else
    echo "    WARNING: service account ${FRONTEND_SA} not found; skipping Cloud KMS grant. Run setup_cloudrun.sh and re-run." >&2
  fi
  if gcloud iam service-accounts describe "${ADVISORY_SA}" --project="${PROJECT_ID}" >/dev/null 2>&1; then
    gcloud kms keys add-iam-policy-binding "user-broker-credentials" \
      --keyring="portfolio-copilot" \
      --location="${REGION}" \
      --project="${PROJECT_ID}" \
      --member="serviceAccount:${ADVISORY_SA}" \
      --role="roles/cloudkms.cryptoKeyDecrypter" \
      --condition=None \
      --quiet >/dev/null
    echo "    granted roles/cloudkms.cryptoKeyDecrypter on user-broker-credentials to ${ADVISORY_SA}"
  else
    echo "    WARNING: service account ${ADVISORY_SA} not found; skipping Cloud KMS grant. Run setup_mcp_sa.sh and re-run." >&2
  fi
else
  echo "    NOTE: Cloud KMS key user-broker-credentials not found in ${REGION}; run ./scripts/setup_kms.sh ${PROJECT_ID} ${REGION} to enable optional per-user Alpaca paper execution and quote lookup."
fi

for LEGACY_BINDING in "${SERVICE_NAME}-bigquery" "${SERVICE_NAME}-mcp"; do
  if gcloud agent-registry bindings describe "${LEGACY_BINDING}" --project="${PROJECT_ID}" --location="${REGION}" >/dev/null 2>&1; then
    echo "    WARNING: legacy Agent Registry binding ${LEGACY_BINDING} still exists in ${REGION}. Once cutover is verified, delete it with:" >&2
    echo "      gcloud agent-registry bindings delete ${LEGACY_BINDING} --project=${PROJECT_ID} --location=${REGION} --quiet" >&2
  fi
done

echo "==> Bindings and IAM setup complete for ${SERVICE_NAME}"
