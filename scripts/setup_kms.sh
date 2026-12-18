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

# Provision the Cloud KMS symmetric key used to encrypt optional per-user BYO
# Alpaca paper API keys before storing them base64-encoded in Firestore (ADR-0040).
# Usage: ./scripts/setup_kms.sh [PROJECT_ID] [REGION]

PROJECT_ID="${1:-${PROJECT_ID:-$(gcloud config get-value project 2>/dev/null)}}"
REGION="${2:-${REGION:-us-central1}}"
KEYRING="${BROKER_KMS_KEYRING:-portfolio-copilot}"
CRYPTO_KEY="${BROKER_KMS_KEY:-user-broker-credentials}"

if [ -z "$PROJECT_ID" ]; then
  echo "Usage: $0 <PROJECT_ID> [REGION]" >&2
  exit 1
fi
LC_ALL=C
[[ "$PROJECT_ID" =~ ^[a-z][a-z0-9-]{4,28}[a-z0-9]$ ]] || { echo "ERROR: invalid PROJECT_ID '$PROJECT_ID'." >&2; exit 1; }
[[ "$REGION" =~ ^[a-z]+-[a-z]+[0-9]+$ ]] || { echo "ERROR: invalid REGION '$REGION'." >&2; exit 1; }
[[ "$KEYRING" =~ ^[a-zA-Z0-9_-]{1,63}$ ]] || { echo "ERROR: invalid BROKER_KMS_KEYRING '$KEYRING'." >&2; exit 1; }
[[ "$CRYPTO_KEY" =~ ^[a-zA-Z0-9_-]{1,63}$ ]] || { echo "ERROR: invalid BROKER_KMS_KEY '$CRYPTO_KEY'." >&2; exit 1; }

echo "Setting up Cloud KMS symmetric key in project $PROJECT_ID ($REGION)..."

gcloud services enable cloudkms.googleapis.com --project="$PROJECT_ID"

if ! gcloud kms keyrings describe "$KEYRING" \
  --location="$REGION" \
  --project="$PROJECT_ID" >/dev/null 2>&1; then
  echo "Creating KMS keyring: $KEYRING ($REGION)"
  gcloud kms keyrings create "$KEYRING" \
    --location="$REGION" \
    --project="$PROJECT_ID"
else
  echo "KMS keyring $KEYRING already exists."
fi

if ! gcloud kms keys describe "$CRYPTO_KEY" \
  --keyring="$KEYRING" \
  --location="$REGION" \
  --project="$PROJECT_ID" >/dev/null 2>&1; then
  echo "Creating symmetric KMS key: $CRYPTO_KEY"
  gcloud kms keys create "$CRYPTO_KEY" \
    --keyring="$KEYRING" \
    --location="$REGION" \
    --purpose="encryption" \
    --labels="appid=portfolio-copilot" \
    --project="$PROJECT_ID"
else
  echo "KMS key $CRYPTO_KEY already exists. Ensuring labels..."
  gcloud kms keys update "$CRYPTO_KEY" \
    --keyring="$KEYRING" \
    --location="$REGION" \
    --update-labels="appid=portfolio-copilot" \
    --project="$PROJECT_ID" \
    --quiet >/dev/null 2>&1 || true
fi

# Grant encrypt/decrypt permission strictly to portfolio-copilot-frontend-sa,
# and decrypt-only permission to portfolio-copilot-advisory-sa so advisory MCP tools
# can fetch Alpaca market-data quotes using each caller's own BYO paper key (preserving
# per-user rate-limit quotas). Neither portfolio-copilot-spending-sa nor the LLM agent
# service accounts receive KMS access.
FRONTEND_SA="portfolio-copilot-frontend-sa@${PROJECT_ID}.iam.gserviceaccount.com"
if gcloud iam service-accounts describe "$FRONTEND_SA" --project="$PROJECT_ID" >/dev/null 2>&1; then
  gcloud kms keys add-iam-policy-binding "$CRYPTO_KEY" \
    --keyring="$KEYRING" \
    --location="$REGION" \
    --project="$PROJECT_ID" \
    --member="serviceAccount:${FRONTEND_SA}" \
    --role="roles/cloudkms.cryptoKeyEncrypterDecrypter" \
    --condition=None \
    --quiet >/dev/null
  echo "Granted roles/cloudkms.cryptoKeyEncrypterDecrypter on $CRYPTO_KEY to $FRONTEND_SA"
else
  echo "Service account $FRONTEND_SA does not exist yet; run setup_cloudrun.sh or setup_copilot_bindings.sh to grant KMS access."
fi

ADVISORY_SA="portfolio-copilot-advisory-sa@${PROJECT_ID}.iam.gserviceaccount.com"
if gcloud iam service-accounts describe "$ADVISORY_SA" --project="$PROJECT_ID" >/dev/null 2>&1; then
  gcloud kms keys add-iam-policy-binding "$CRYPTO_KEY" \
    --keyring="$KEYRING" \
    --location="$REGION" \
    --project="$PROJECT_ID" \
    --member="serviceAccount:${ADVISORY_SA}" \
    --role="roles/cloudkms.cryptoKeyDecrypter" \
    --condition=None \
    --quiet >/dev/null
  echo "Granted roles/cloudkms.cryptoKeyDecrypter (decrypt-only) on $CRYPTO_KEY to $ADVISORY_SA"
else
  echo "Service account $ADVISORY_SA does not exist yet; run setup_mcp_sa.sh or setup_copilot_bindings.sh to grant KMS access."
fi

echo "Cloud KMS setup complete: projects/${PROJECT_ID}/locations/${REGION}/keyRings/${KEYRING}/cryptoKeys/${CRYPTO_KEY}"
echo "NOTE: Cloud KMS DATA_READ Data Access audit logs are disabled by default in GCP. Enable them on cloudkms.googleapis.com to audit every decrypt call (ADR-0040)."
