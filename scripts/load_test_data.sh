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

# Usage: ./scripts/load_test_data.sh [PROJECT_ID] [LOCATION]
# Loads canonical test fixtures into GCP BigQuery and Firestore owned by a
# dedicated service account identity (portfolio-copilot-seed-sa), so seeded
# fixtures are strictly isolated from human IAP users.

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

PROJECT_ID=${1:-${PROJECT_ID}}
LOCATION=${2:-${LOCATION:-${REGION:-us-central1}}}
SEED_SA_NAME="${SEED_SA_NAME:-portfolio-copilot-seed-sa}"

if [ -z "$PROJECT_ID" ]; then
  PROJECT_ID=$(gcloud config get-value project 2>/dev/null || true)
fi

if [ -z "$PROJECT_ID" ] || [ "$PROJECT_ID" = "(unset)" ]; then
  echo "Error: PROJECT_ID is not set. Specify as first argument, set PROJECT_ID env var, or configure gcloud."
  exit 1
fi

SEED_SA_EMAIL="${SEED_SA_NAME}@${PROJECT_ID}.iam.gserviceaccount.com"

echo "=================================================="
echo "Portfolio Copilot - Loading SA-Owned Test Fixtures"
echo "Project:  $PROJECT_ID"
echo "Location: $LOCATION"
echo "Owner SA: $SEED_SA_EMAIL"
echo "=================================================="

# 1. Ensure dedicated non-human seed service account exists (identity only; no IAM roles)
echo "1. Ensuring seed service account identity exists..."
if ! gcloud iam service-accounts describe "$SEED_SA_EMAIL" --project="$PROJECT_ID" &>/dev/null; then
  gcloud iam service-accounts create "$SEED_SA_NAME" \
    --project="$PROJECT_ID" \
    --display-name="Portfolio Copilot Seed Fixture Owner" \
    --description="Owns seeded test fixtures in Firestore and BigQuery; isolated from human IAP users."
fi

SEED_USER_ID=$(gcloud iam service-accounts describe "$SEED_SA_EMAIL" \
  --project="$PROJECT_ID" \
  --format="value(oauth2ClientId)")

if [ -z "$SEED_USER_ID" ]; then
  echo "Error: Could not resolve oauth2ClientId for $SEED_SA_EMAIL" >&2
  exit 1
fi
echo "   Resolved seed tenant user_id=${SEED_USER_ID}"

# 2. Ensure BigQuery dataset, schema (with user_email), and Row-Level Access Policies exist
echo "2. Ensuring BigQuery schema and Row-Level Access Policies exist..."
"$SCRIPT_DIR/setup_bigquery.sh" "$PROJECT_ID"

# 3. Ensure Firestore database exists
echo "3. Ensuring Firestore database exists..."
"$SCRIPT_DIR/setup_firestore.sh" "$PROJECT_ID" "$LOCATION"

# 4. Run Python loader to seed data scoped strictly to the seed service account
echo "4. Seeding data fixtures under service account identity..."
EXTRA_ARGS=("--project=$PROJECT_ID" "--location=$LOCATION" "--user-id=$SEED_USER_ID" "--user-email=$SEED_SA_EMAIL")
if [ "${CLEAR_LEGACY_DEMO:-false}" = "true" ]; then
  EXTRA_ARGS+=("--clear-legacy-demo")
fi

if command -v uv &> /dev/null; then
  uv run --with jsonschema --with google-cloud-bigquery --with google-cloud-firestore python "$SCRIPT_DIR/load_test_data.py" "${EXTRA_ARGS[@]}"
elif command -v python3 &> /dev/null; then
  python3 "$SCRIPT_DIR/load_test_data.py" "${EXTRA_ARGS[@]}"
fi

echo "=================================================="
echo "✓ SA-owned test fixtures loaded successfully!"
echo "  Owner: $SEED_SA_EMAIL (user_id=$SEED_USER_ID)"
echo "  Human IAP users will NOT see these records."
echo "=================================================="
