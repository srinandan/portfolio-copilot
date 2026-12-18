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

# Deploys the unmodified agent-harness Google Chat companion adapter (v0.9.1+)
# as a private Cloud Run service speaking A2A v1.0 to portfolio-copilot-agent.
# Uses a dedicated least-privilege portfolio-copilot-gchat-sa by default
# (overridable via GCHAT_RUNTIME_SA), created idempotently when absent.
#
# Usage: ./scripts/deploy_gchat.sh [PROJECT_ID] [REGION]
set -euo pipefail

IAP_TMP=""
RENDERED_TMP=""
IAM_POLICY_TMP=""
cleanup_tmp_files() {
  if [[ -n "${IAP_TMP}" ]]; then
    rm -f "${IAP_TMP}"
  fi
  if [[ -n "${RENDERED_TMP}" ]]; then
    rm -f "${RENDERED_TMP}"
  fi
  if [[ -n "${IAM_POLICY_TMP}" ]]; then
    rm -f "${IAM_POLICY_TMP}"
  fi
}
trap cleanup_tmp_files EXIT

PROJECT_ID="${1:-${GOOGLE_CLOUD_PROJECT:-$(gcloud config get-value project 2>/dev/null)}}"
REGION="${2:-${GOOGLE_CLOUD_LOCATION:-us-central1}}"
COPILOT_SERVICE_NAME="${COPILOT_SERVICE_NAME:-portfolio-copilot-agent}"
GCHAT_SERVICE_NAME="${GCHAT_SERVICE_NAME:-portfolio-copilot-gchat}"
GCHAT_CHAT_PROJECT_ID="${GCHAT_CHAT_PROJECT_ID:-${PROJECT_ID}}"
HARNESS_AR_REPO="${HARNESS_AR_REPO:-agent-harness}"
HARNESS_TAG="${HARNESS_TAG:-v0.9.8}"
GCHAT_RUNTIME_SA="${GCHAT_RUNTIME_SA:-portfolio-copilot-gchat-sa@${PROJECT_ID}.iam.gserviceaccount.com}"

A2A_TARGET_URL="${A2A_TARGET_URL:-}"
A2A_IAP_AUDIENCE="${A2A_IAP_AUDIENCE:-}"
A2A_USE_CLOUD_RUN_IAM="${A2A_USE_CLOUD_RUN_IAM:-false}"
A2A_REQUEST_TIMEOUT="${A2A_REQUEST_TIMEOUT:-240s}"
IAP_ENABLED="${IAP_ENABLED:-true}"
GCHAT_OIDC_VERIFY="${GCHAT_OIDC_VERIFY:-cloud_run_iam}"
GCHAT_ASYNC_MODE="${GCHAT_ASYNC_MODE:-card_refresh}"
GCHAT_SYNC_BUDGET="${GCHAT_SYNC_BUDGET:-15s}"
GCHAT_MULTIUSER_SPACES="${GCHAT_MULTIUSER_SPACES:-false}"
GCHAT_WELCOME_MESSAGE="${GCHAT_WELCOME_MESSAGE:-}"
GCHAT_CARD_TITLE="${GCHAT_CARD_TITLE:-Portfolio Copilot}"
GCHAT_ALLOWED_CALLER_EMAILS="${GCHAT_ALLOWED_CALLER_EMAILS:-}"
GCHAT_SIMULATOR_SA="${GCHAT_SIMULATOR_SA:-}"

if [[ -z "${PROJECT_ID}" ]]; then
  echo "Usage: $0 <PROJECT_ID> [REGION]" >&2
  exit 1
fi

GCHAT_IMAGE="${REGION}-docker.pkg.dev/${PROJECT_ID}/${HARNESS_AR_REPO}/agent-harness-gchat:${HARNESS_TAG}"

echo "==> [1/5] Ensuring dedicated least-privilege runtime SA ${GCHAT_RUNTIME_SA}"
if ! gcloud iam service-accounts describe "${GCHAT_RUNTIME_SA}" --project="${PROJECT_ID}" >/dev/null 2>&1; then
  if [[ "${GCHAT_RUNTIME_SA}" != *"@${PROJECT_ID}.iam.gserviceaccount.com" ]]; then
    echo "ERROR: Runtime service account ${GCHAT_RUNTIME_SA} does not exist in ${PROJECT_ID} and is outside ${PROJECT_ID}.iam.gserviceaccount.com. Create it first." >&2
    exit 1
  fi
  GCHAT_SA_NAME="${GCHAT_RUNTIME_SA%@*}"
  if [[ -z "${GCHAT_SA_NAME}" || "${GCHAT_SA_NAME}" == *@* ]]; then
    echo "ERROR: Invalid runtime service account email: ${GCHAT_RUNTIME_SA}" >&2
    exit 1
  fi
  gcloud iam service-accounts create "${GCHAT_SA_NAME}" \
    --project="${PROJECT_ID}" \
    --display-name="Portfolio Copilot Google Chat Adapter" \
    --description="Least-privilege runtime identity for the optional Google Chat companion adapter"
  echo "    Waiting briefly for IAM propagation (re-run if a subsequent IAM binding hits eventual consistency)..."
  for _ in 1 2 3 4 5 6; do
    if [[ -n "$(gcloud iam service-accounts describe "${GCHAT_RUNTIME_SA}" --project="${PROJECT_ID}" --format='value(oauth2ClientId)' 2>/dev/null || true)" ]]; then
      break
    fi
    sleep 2
  done
  sleep 5
fi

if [[ -z "${A2A_TARGET_URL}" ]]; then
  A2A_TARGET_URL="$(gcloud run services describe "${COPILOT_SERVICE_NAME}" \
    --project="${PROJECT_ID}" \
    --region="${REGION}" \
    --format='value(status.url)')"
fi
if [[ -z "${A2A_TARGET_URL}" ]]; then
  echo "ERROR: A2A_TARGET_URL could not be resolved. Deploy ${COPILOT_SERVICE_NAME} first or set A2A_TARGET_URL." >&2
  exit 1
fi

echo "==> [2/5] Ensuring adapter access to ${COPILOT_SERVICE_NAME} (${A2A_TARGET_URL})"
BRAIN_IAP="$(gcloud run services describe "${COPILOT_SERVICE_NAME}" \
  --project="${PROJECT_ID}" \
  --region="${REGION}" \
  --format='value(metadata.annotations["run.googleapis.com/iap-enabled"])' 2>/dev/null || true)"

if [[ "${IAP_ENABLED}" == "true" || "${BRAIN_IAP}" == "true" ]]; then
  ADAPTER_CLIENT_ID="$(gcloud iam service-accounts describe "${GCHAT_RUNTIME_SA}" \
    --project="${PROJECT_ID}" \
    --format='value(oauth2ClientId)')"
  if [[ -z "${ADAPTER_CLIENT_ID}" ]]; then
    echo "ERROR: Could not resolve oauth2ClientId for ${GCHAT_RUNTIME_SA}." >&2
    exit 1
  fi
  if [[ -z "${A2A_IAP_AUDIENCE}" ]]; then
    A2A_IAP_AUDIENCE="${ADAPTER_CLIENT_ID}"
  fi
  gcloud beta iap web add-iam-policy-binding \
    --project="${PROJECT_ID}" \
    --resource-type=cloud-run \
    --region="${REGION}" \
    --service="${COPILOT_SERVICE_NAME}" \
    --member="serviceAccount:${GCHAT_RUNTIME_SA}" \
    --role="roles/iap.httpsResourceAccessor" \
    --quiet >/dev/null

  IAP_SETTINGS_JSON="$(gcloud beta iap settings get \
    --project="${PROJECT_ID}" \
    --resource-type=cloud-run \
    --region="${REGION}" \
    --service="${COPILOT_SERVICE_NAME}" \
    --format=json)"
  IAP_TMP="$(mktemp -t gchat-iap-XXXXXX.json)"
  IAP_SETTINGS_JSON="${IAP_SETTINGS_JSON}" ADAPTER_CLIENT_ID="${ADAPTER_CLIENT_ID}" python3 - <<'PY' > "${IAP_TMP}"
import json, os
doc = json.loads(os.environ["IAP_SETTINGS_JSON"])
doc.pop("name", None)
oauth = doc.setdefault("accessSettings", {}).setdefault("oauthSettings", {})
clients = list(oauth.get("programmaticClients") or [])
cid = os.environ["ADAPTER_CLIENT_ID"]
if cid not in clients:
    clients.append(cid)
oauth["programmaticClients"] = clients
print(json.dumps(doc, indent=2))
PY
  gcloud beta iap settings set "${IAP_TMP}" \
    --project="${PROJECT_ID}" \
    --resource-type=cloud-run \
    --region="${REGION}" \
    --service="${COPILOT_SERVICE_NAME}" >/dev/null
  rm -f "${IAP_TMP}"
  IAP_TMP=""
  echo "    Configured IAP access for ${GCHAT_RUNTIME_SA} (clientId=${ADAPTER_CLIENT_ID})"
else
  A2A_USE_CLOUD_RUN_IAM="true"
  gcloud run services add-iam-policy-binding "${COPILOT_SERVICE_NAME}" \
    --project="${PROJECT_ID}" \
    --region="${REGION}" \
    --member="serviceAccount:${GCHAT_RUNTIME_SA}" \
    --role="roles/run.invoker" \
    --quiet >/dev/null
  echo "    Granted Cloud Run IAM roles/run.invoker on ${COPILOT_SERVICE_NAME} to ${GCHAT_RUNTIME_SA}"
fi

echo "==> [3/5] Resolving Workspace Add-on service agent for ${GCHAT_CHAT_PROJECT_ID}"
ADDON_SA="$(gcloud workspace-add-ons get-authorization \
  --project="${GCHAT_CHAT_PROJECT_ID}" \
  --format='value(serviceAccountEmail)' 2>/dev/null || true)"
if [[ -z "${ADDON_SA}" ]]; then
  CHAT_PROJECT_NUMBER="$(gcloud projects describe "${GCHAT_CHAT_PROJECT_ID}" --format='value(projectNumber)')"
  ADDON_SA="service-${CHAT_PROJECT_NUMBER}@gcp-sa-gsuiteaddons.iam.gserviceaccount.com"
fi
echo "    Workspace Add-on SA: ${ADDON_SA}"

CALLERS="${ADDON_SA}"
if [[ -n "${GCHAT_SIMULATOR_SA}" ]]; then
  CALLERS="${CALLERS},${GCHAT_SIMULATOR_SA}"
fi
if [[ -n "${GCHAT_ALLOWED_CALLER_EMAILS}" ]]; then
  CALLERS="${CALLERS},${GCHAT_ALLOWED_CALLER_EMAILS}"
fi
GCHAT_ALLOWED_CALLER_EMAILS="${CALLERS}"

EXISTING_URL="$(gcloud run services describe "${GCHAT_SERVICE_NAME}" \
  --project="${PROJECT_ID}" \
  --region="${REGION}" \
  --format='value(status.url)' 2>/dev/null || true)"
GCHAT_HTTP_ENDPOINT="${EXISTING_URL:-https://pending.invalid}"

render_and_replace() {
  local rendered
  rendered="$(mktemp -t gchat-service-XXXXXX.yaml)"
  RENDERED_TMP="${rendered}"
  export GCHAT_SERVICE_NAME GCHAT_RUNTIME_SA GCHAT_IMAGE A2A_TARGET_URL A2A_IAP_AUDIENCE A2A_USE_CLOUD_RUN_IAM A2A_REQUEST_TIMEOUT GCHAT_OIDC_VERIFY GCHAT_HTTP_ENDPOINT GCHAT_ALLOWED_CALLER_EMAILS GCHAT_ASYNC_MODE GCHAT_SYNC_BUDGET GCHAT_MULTIUSER_SPACES GCHAT_WELCOME_MESSAGE GCHAT_CARD_TITLE
  python3 - <<'PY' > "${rendered}"
import os
with open("deploy/service-gchat.yaml.tmpl", "r", encoding="utf-8") as f:
    text = f.read()
for key in (
    "GCHAT_SERVICE_NAME",
    "GCHAT_RUNTIME_SA",
    "GCHAT_IMAGE",
    "A2A_TARGET_URL",
    "A2A_IAP_AUDIENCE",
    "A2A_USE_CLOUD_RUN_IAM",
    "A2A_REQUEST_TIMEOUT",
    "GCHAT_OIDC_VERIFY",
    "GCHAT_HTTP_ENDPOINT",
    "GCHAT_ALLOWED_CALLER_EMAILS",
    "GCHAT_ASYNC_MODE",
    "GCHAT_SYNC_BUDGET",
    "GCHAT_MULTIUSER_SPACES",
    "GCHAT_WELCOME_MESSAGE",
    "GCHAT_CARD_TITLE",
):
    text = text.replace("${" + key + "}", os.environ.get(key, ""))
print(text, end="")
PY
  gcloud run services replace "${rendered}" \
    --project="${PROJECT_ID}" \
    --region="${REGION}" \
    --quiet
  rm -f "${rendered}"
  RENDERED_TMP=""
}

echo "==> [4/5] Deploying private Cloud Run service ${GCHAT_SERVICE_NAME} (${GCHAT_IMAGE})"
render_and_replace

DEPLOYED_URL="$(gcloud run services describe "${GCHAT_SERVICE_NAME}" \
  --project="${PROJECT_ID}" \
  --region="${REGION}" \
  --format='value(status.url)')"

if [[ "${GCHAT_HTTP_ENDPOINT}" != "${DEPLOYED_URL}" ]]; then
  echo "    Updating GCHAT_HTTP_ENDPOINT=${DEPLOYED_URL}"
  GCHAT_HTTP_ENDPOINT="${DEPLOYED_URL}"
  render_and_replace
fi

echo "==> [5/5] Setting declarative least-privilege roles/run.invoker on ${GCHAT_SERVICE_NAME}"
# cloud_run_iam relies on roles/run.invoker as the trust boundary. Do not grant
# project-level roles/run.invoker to untrusted principals; omitting
# GCHAT_SIMULATOR_SA on a later deploy revokes it automatically.
IAM_POLICY_JSON="$(gcloud run services get-iam-policy "${GCHAT_SERVICE_NAME}" \
  --project="${PROJECT_ID}" \
  --region="${REGION}" \
  --format=json)"
IAM_POLICY_TMP="$(mktemp -t gchat-iam-policy-XXXXXX.json)"
IAM_POLICY_JSON="${IAM_POLICY_JSON}" ADDON_SA="${ADDON_SA}" GCHAT_SIMULATOR_SA="${GCHAT_SIMULATOR_SA}" python3 - <<'PY' > "${IAM_POLICY_TMP}"
import json, os

policy = json.loads(os.environ["IAM_POLICY_JSON"])
desired_members = [f"serviceAccount:{os.environ['ADDON_SA']}"]
sim_sa = os.environ.get("GCHAT_SIMULATOR_SA", "")
if sim_sa:
    sim_member = f"serviceAccount:{sim_sa}"
    if sim_member not in desired_members:
        desired_members.append(sim_member)

bindings = [
    b for b in (policy.get("bindings") or []) if b.get("role") != "roles/run.invoker"
]
bindings.append({"role": "roles/run.invoker", "members": desired_members})
policy["bindings"] = bindings
print(json.dumps(policy, indent=2))
PY
gcloud run services set-iam-policy "${GCHAT_SERVICE_NAME}" "${IAM_POLICY_TMP}" \
  --project="${PROJECT_ID}" \
  --region="${REGION}" \
  --quiet >/dev/null
rm -f "${IAM_POLICY_TMP}"
IAM_POLICY_TMP=""
echo "    Set roles/run.invoker to serviceAccount:${ADDON_SA}"
if [[ -n "${GCHAT_SIMULATOR_SA}" && "${GCHAT_SIMULATOR_SA}" != "${ADDON_SA}" ]]; then
  echo "    Set roles/run.invoker to serviceAccount:${GCHAT_SIMULATOR_SA}"
fi

echo ""
echo "Deployed ${GCHAT_SERVICE_NAME}:"
echo "  URL:              ${DEPLOYED_URL}"
echo "  Image:            ${GCHAT_IMAGE}"
echo "  Runtime SA:       ${GCHAT_RUNTIME_SA}"
echo "  Target Brain:     ${A2A_TARGET_URL}"
echo "  Async Mode:       ${GCHAT_ASYNC_MODE}"
echo "  Workspace Add-on: ${ADDON_SA}"
