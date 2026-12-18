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

set -e

# Usage: ./setup_secrets.sh [PROJECT_ID]

PROJECT_ID=${1:-$PROJECT_ID}

if [ -z "$PROJECT_ID" ]; then
  PROJECT_ID=$(gcloud config get-value project)
fi

echo "Setting up Secret Manager secrets in project $PROJECT_ID..."

# Enable Secret Manager API
gcloud services enable secretmanager.googleapis.com --project="$PROJECT_ID"

# Note: Shared ALPACA_API_KEY_ID / ALPACA_API_SECRET and legacy MANAGED_AGENT_ID secrets
# are no longer used. Alpaca paper trading is purely optional and configured per user in
# /profile?tab=brokerage, encrypted via Cloud KMS (provisioned by scripts/setup_kms.sh per ADR-0040).

# Scoped headless Reviewer -> MCP HMAC signing key (ADR-0039).
# Shared exclusively between portfolio-copilot-frontend (mints 5-minute user_id scope tokens)
# and portfolio-copilot-advisory-mcp (verifies them); neither LLM agent has access to this secret.
SCOPE_SECRET="REVIEWER_SCOPE_HMAC_KEY"
if ! gcloud secrets describe "$SCOPE_SECRET" --project="$PROJECT_ID" &>/dev/null; then
  echo "Creating secret: $SCOPE_SECRET"
  gcloud secrets create "$SCOPE_SECRET" --replication-policy="automatic" \
    --labels="app=portfolio-copilot,appid=portfolio-copilot" --project="$PROJECT_ID"
  python3 -c 'import secrets; print(secrets.token_hex(32), end="")' | \
    gcloud secrets versions add "$SCOPE_SECRET" --data-file=- --project="$PROJECT_ID"
  echo "Secret $SCOPE_SECRET created with generated 256-bit HMAC key."
else
  echo "Secret $SCOPE_SECRET already exists. Preserving existing key and ensuring labels..."
  gcloud secrets update "$SCOPE_SECRET" --update-labels="app=portfolio-copilot,appid=portfolio-copilot" \
    --project="$PROJECT_ID" --quiet 2>/dev/null || true
fi

# Grant secret-level secretAccessor on REVIEWER_SCOPE_HMAC_KEY strictly to the two trusted Go SAs.
for SA_NAME in portfolio-copilot-frontend-sa portfolio-copilot-advisory-sa; do
  SA_EMAIL="${SA_NAME}@${PROJECT_ID}.iam.gserviceaccount.com"
  if gcloud iam service-accounts describe "$SA_EMAIL" --project="$PROJECT_ID" &>/dev/null; then
    gcloud secrets add-iam-policy-binding "$SCOPE_SECRET" \
      --project="$PROJECT_ID" \
      --member="serviceAccount:${SA_EMAIL}" \
      --role="roles/secretmanager.secretAccessor" \
      --quiet >/dev/null
    echo "Granted secretAccessor on $SCOPE_SECRET to $SA_EMAIL"
  else
    echo "Service account $SA_EMAIL does not exist yet; run setup_reviewer_bindings.sh after service account creation."
  fi
done

echo "Secret Manager setup complete."
