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

# Usage: ./scripts/setup_cloudrun.sh [PROJECT_ID] [REGION]
# Optional env vars: BIGQUERY_DATASET (default: portfolio_copilot), COPILOT_USERS_GROUP

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_ID="${1:-${PROJECT_ID:-$(gcloud config get-value project 2>/dev/null || true)}}"
REGION="${2:-${REGION:-us-central1}}"
BIGQUERY_DATASET="${BIGQUERY_DATASET:-portfolio_copilot}"
COPILOT_USERS_GROUP="${COPILOT_USERS_GROUP:-}"

if [ -z "$PROJECT_ID" ]; then
  echo "Usage: $0 <PROJECT_ID> [REGION]" >&2
  exit 1
fi
if ! [[ "${PROJECT_ID}" =~ ^[a-z][a-z0-9-]{4,28}[a-z0-9]$ ]]; then
  echo "ERROR: invalid PROJECT_ID '${PROJECT_ID}'." >&2
  exit 1
fi
if ! [[ "${REGION}" =~ ^[a-z]+-[a-z]+[0-9]+$ ]]; then
  echo "ERROR: invalid REGION '${REGION}'." >&2
  exit 1
fi
if ! [[ "${BIGQUERY_DATASET}" =~ ^[A-Za-z0-9_]{1,128}$ ]]; then
  echo "ERROR: invalid BIGQUERY_DATASET '${BIGQUERY_DATASET}'." >&2
  exit 1
fi

bash "${SCRIPT_DIR}/setup_iam_roles.sh" "${PROJECT_ID}"

PROJECT_NUMBER="$(gcloud projects describe "$PROJECT_ID" --format='value(projectNumber)')"
echo "Setting up Cloud Run service (portfolio-copilot-frontend) in project $PROJECT_ID ($REGION)..."

# Enable Cloud Run and IAP APIs
gcloud services enable run.googleapis.com iap.googleapis.com --project="$PROJECT_ID"

# 1. Create dedicated service account for the unified frontend BFF service
FRONTEND_SA="portfolio-copilot-frontend-sa@${PROJECT_ID}.iam.gserviceaccount.com"
if ! gcloud iam service-accounts describe "$FRONTEND_SA" --project="$PROJECT_ID" &>/dev/null; then
  echo "Creating service account: portfolio-copilot-frontend-sa"
  gcloud iam service-accounts create portfolio-copilot-frontend-sa \
    --project="$PROJECT_ID" \
    --display-name="Portfolio Copilot frontend"
else
  echo "Service account portfolio-copilot-frontend-sa already exists."
fi

# 2. Grant least-privilege IAM roles to portfolio-copilot-frontend-sa
echo "Configuring IAM policy bindings for portfolio-copilot-frontend-sa..."
gcloud projects add-iam-policy-binding "$PROJECT_ID" \
  --member="serviceAccount:$FRONTEND_SA" \
  --role="projects/${PROJECT_ID}/roles/portfolio_copilot_frontend_fs" \
  --condition="expression=resource.name=='projects/${PROJECT_ID}/databases/(default)',title=frontend-default-db-only,description=Restrict frontend Firestore access to (default) database" \
  --quiet >/dev/null

for ROLE in \
  "projects/${PROJECT_ID}/roles/portfolio_copilot_bq_job" \
  "projects/${PROJECT_ID}/roles/portfolio_copilot_trace_writer" \
  "roles/documentai.apiUser"; do
  gcloud projects add-iam-policy-binding "$PROJECT_ID" \
    --member="serviceAccount:$FRONTEND_SA" \
    --role="$ROLE" \
    --condition=None \
    --quiet >/dev/null
done

BQ_RW_ROLE="projects/${PROJECT_ID}/roles/portfolio_copilot_bq_rw"
if bq show --project_id="$PROJECT_ID" "${BIGQUERY_DATASET}" &>/dev/null; then
  (
    tmp_json="$(mktemp)"
    trap 'rm -f "$tmp_json"' EXIT
    bq show --project_id="$PROJECT_ID" --format=prettyjson "${PROJECT_ID}:${BIGQUERY_DATASET}" > "$tmp_json"
    status="$(python3 - "$tmp_json" "$BQ_RW_ROLE" "$FRONTEND_SA" <<'PY'
import json
import sys

path, role, email = sys.argv[1], sys.argv[2], sys.argv[3]
with open(path, "r", encoding="utf-8") as f:
    dataset = json.load(f)

access = dataset.setdefault("access", [])
if any(
    entry.get("role") == role
    and entry.get("userByEmail") == email
    and not entry.get("condition")
    for entry in access
):
    print("unchanged")
    sys.exit(0)

access.append({"role": role, "userByEmail": email})
with open(path, "w", encoding="utf-8") as f:
    json.dump(dataset, f)
print("changed")
PY
    )"
    if [ "$status" = "changed" ]; then
      bq update --project_id="$PROJECT_ID" --source "$tmp_json" "${PROJECT_ID}:${BIGQUERY_DATASET}" >/dev/null
      echo "Granted ${BQ_RW_ROLE} on dataset ${BIGQUERY_DATASET} to ${FRONTEND_SA}"
    else
      echo "Dataset ${BIGQUERY_DATASET} already grants portfolio_copilot_bq_rw to ${FRONTEND_SA}."
    fi
  )
else
  echo "Notice: BigQuery dataset ${BIGQUERY_DATASET} does not exist yet; re-run $0 after scripts/setup_bigquery.sh to grant portfolio_copilot_bq_rw."
fi

# Remove superseded broad predefined roles after custom roles are in place.
for OLD_ROLE in roles/datastore.user roles/bigquery.dataEditor roles/bigquery.jobUser roles/cloudtrace.agent; do
  gcloud projects remove-iam-policy-binding "$PROJECT_ID" \
    --member="serviceAccount:$FRONTEND_SA" \
    --role="$OLD_ROLE" \
    --condition=None \
    --quiet >/dev/null 2>&1 || true
done

# 3. Deploy Cloud Run placeholder with Native Cloud Run IAP enabled (if not yet deployed)
if ! gcloud run services describe portfolio-copilot-frontend --project="$PROJECT_ID" --region="$REGION" &>/dev/null; then
  IMAGE="us-docker.pkg.dev/cloudrun/container/hello"
  echo "Deploying Cloud Run placeholder service: portfolio-copilot-frontend (with IAP)"
  gcloud beta run deploy portfolio-copilot-frontend \
    --project="$PROJECT_ID" \
    --image="$IMAGE" \
    --region="$REGION" \
    --service-account="$FRONTEND_SA" \
    --labels="app=portfolio-copilot,appid=portfolio-copilot,component=frontend" \
    --no-allow-unauthenticated \
    --iap \
    --min-instances=0 \
    --max=1 \
    --max-instances=1 \
    --quiet
else
  echo "Ensuring Native Cloud Run IAP, labels, and max=1 scaling are configured on portfolio-copilot-frontend..."
  gcloud beta run services update portfolio-copilot-frontend \
    --project="$PROJECT_ID" \
    --region="$REGION" \
    --iap \
    --invoker-iam-check \
    --update-labels="app=portfolio-copilot,appid=portfolio-copilot,component=frontend" \
    --max=1 \
    --quiet
fi

# 4. Grant IAP service agent invoker access and active user IAP web access
IAP_SERVICE_AGENT="service-${PROJECT_NUMBER}@gcp-sa-iap.iam.gserviceaccount.com"
gcloud beta services identity create --service=iap.googleapis.com --project="$PROJECT_ID" >/dev/null 2>&1 || true
gcloud run services add-iam-policy-binding portfolio-copilot-frontend \
  --project="$PROJECT_ID" \
  --region="$REGION" \
  --member="serviceAccount:${IAP_SERVICE_AGENT}" \
  --role="roles/run.invoker" \
  --quiet >/dev/null

if [ -n "$COPILOT_USERS_GROUP" ] && gcloud run services describe portfolio-copilot-frontend --project="$PROJECT_ID" --region="$REGION" &>/dev/null; then
  gcloud beta iap web add-iam-policy-binding \
    --project="$PROJECT_ID" \
    --resource-type=cloud-run \
    --region="$REGION" \
    --service=portfolio-copilot-frontend \
    --member="group:${COPILOT_USERS_GROUP}" \
    --role="roles/iap.httpsResourceAccessor" \
    --quiet >/dev/null
  echo "Granted IAP access (roles/iap.httpsResourceAccessor) to group:${COPILOT_USERS_GROUP}"
else
  ACTIVE_ACCOUNT="${IAP_USER_ACCOUNT:-$(gcloud config get-value account 2>/dev/null || true)}"
  if [ -n "$ACTIVE_ACCOUNT" ] && [[ "$ACTIVE_ACCOUNT" != *".gserviceaccount.com" ]]; then
    gcloud beta iap web add-iam-policy-binding \
      --project="$PROJECT_ID" \
      --resource-type=cloud-run \
      --region="$REGION" \
      --service=portfolio-copilot-frontend \
      --member="user:${ACTIVE_ACCOUNT}" \
      --role="roles/iap.httpsResourceAccessor" \
      --quiet >/dev/null
    echo "Granted IAP access (roles/iap.httpsResourceAccessor) to user:${ACTIVE_ACCOUNT}"
  fi
fi

echo "Cloud Run frontend and IAP setup complete."
