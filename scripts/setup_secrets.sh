#!/bin/bash
set -e

# Usage: ./setup_secrets.sh [PROJECT_ID]

PROJECT_ID=${1:-$PROJECT_ID}

if [ -z "$PROJECT_ID" ]; then
  PROJECT_ID=$(gcloud config get-value project)
fi

echo "Setting up Secret Manager secrets in project $PROJECT_ID..."

# Enable Secret Manager API
gcloud services enable secretmanager.googleapis.com --project="$PROJECT_ID"

# Per-user BYO Alpaca paper API key encryption key (ADR-0040).
# Used exclusively by portfolio-copilot-frontend to AES-256-GCM encrypt/decrypt
# user-supplied Alpaca paper credentials stored in Firestore (user_broker_credentials).
# Neither portfolio-copilot-mcp nor the LLM agents have access to this secret.
# Note: Shared ALPACA_API_KEY_ID / ALPACA_API_SECRET secrets are no longer required;
# Alpaca is purely optional and configured per user in /profile?tab=brokerage.
CRED_ENC_SECRET="USER_CREDENTIALS_ENCRYPTION_KEY"
if ! gcloud secrets describe "$CRED_ENC_SECRET" --project="$PROJECT_ID" &>/dev/null; then
  echo "Creating secret: $CRED_ENC_SECRET"
  gcloud secrets create "$CRED_ENC_SECRET" --replication-policy="automatic" \
    --labels="app=portfolio-copilot,appid=portfolio-copilot" --project="$PROJECT_ID"
  python3 -c 'import secrets; print(secrets.token_hex(32), end="")' | \
    gcloud secrets versions add "$CRED_ENC_SECRET" --data-file=- --project="$PROJECT_ID"
  echo "Secret $CRED_ENC_SECRET created with generated 256-bit AES key."
else
  echo "Secret $CRED_ENC_SECRET already exists. Preserving existing key and ensuring labels..."
  gcloud secrets update "$CRED_ENC_SECRET" --update-labels="app=portfolio-copilot,appid=portfolio-copilot" \
    --project="$PROJECT_ID" --quiet 2>/dev/null || true
fi

FRONTEND_SA_EMAIL="portfolio-copilot-frontend-sa@${PROJECT_ID}.iam.gserviceaccount.com"
if gcloud iam service-accounts describe "$FRONTEND_SA_EMAIL" --project="$PROJECT_ID" &>/dev/null; then
  gcloud secrets add-iam-policy-binding "$CRED_ENC_SECRET" \
    --project="$PROJECT_ID" \
    --member="serviceAccount:${FRONTEND_SA_EMAIL}" \
    --role="roles/secretmanager.secretAccessor" \
    --quiet >/dev/null
  echo "Granted secretAccessor on $CRED_ENC_SECRET to $FRONTEND_SA_EMAIL"
else
  echo "Service account $FRONTEND_SA_EMAIL does not exist yet; run setup_copilot_bindings.sh after service account creation."
fi

# Ensure MANAGED_AGENT_ID secret exists
MA_SECRET_NAME="MANAGED_AGENT_ID"
MA_DEFAULT_VALUE="projects/${PROJECT_ID}/locations/us-central1/agents/portfolio-copilot-worker"
if ! gcloud secrets describe "$MA_SECRET_NAME" --project="$PROJECT_ID" &>/dev/null; then
  echo "Creating secret: $MA_SECRET_NAME"
  gcloud secrets create "$MA_SECRET_NAME" --replication-policy="automatic" --labels="app=portfolio-copilot,appid=portfolio-copilot" --project="$PROJECT_ID"
  echo -n "$MA_DEFAULT_VALUE" | gcloud secrets versions add "$MA_SECRET_NAME" --data-file=- --project="$PROJECT_ID"
  echo "Secret $MA_SECRET_NAME created with default value."
else
  echo "Secret $MA_SECRET_NAME already exists. Ensuring labels..."
  gcloud secrets update "$MA_SECRET_NAME" --update-labels="app=portfolio-copilot,appid=portfolio-copilot" \
    --project="$PROJECT_ID" --quiet 2>/dev/null || true
fi

# Scoped headless Reviewer -> MCP HMAC signing key (ADR-0039).
# Shared exclusively between portfolio-copilot-frontend (mints 5-minute user_id scope tokens)
# and portfolio-copilot-mcp (verifies them); neither LLM agent has access to this secret.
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
for SA_NAME in portfolio-copilot-frontend-sa portfolio-copilot-mcp-sa; do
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

# Grant Secret Manager access to the Agent Platform Service Agent
# (Required during deployment when secrets are passed as env vars to Reasoning Engine)
PROJECT_NUMBER=$(gcloud projects describe "$PROJECT_ID" --format="value(projectNumber)" 2>/dev/null || echo "")
if [ -n "$PROJECT_NUMBER" ]; then
  AI_SERVICE_AGENT="service-${PROJECT_NUMBER}@gcp-sa-aiplatform.iam.gserviceaccount.com"
  echo "Granting Secret Manager access to Agent Platform Service Agent ($AI_SERVICE_AGENT)..."
  gcloud projects add-iam-policy-binding "$PROJECT_ID" \
    --member="serviceAccount:${AI_SERVICE_AGENT}" \
    --role="roles/secretmanager.secretAccessor" \
    --condition=None \
    --quiet || echo "Warning: Failed to grant Secret Manager access to AI Service Agent $AI_SERVICE_AGENT"
fi

echo "Secret Manager setup complete."
