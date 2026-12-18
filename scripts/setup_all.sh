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

# Main script to run all infrastructure scaffolding scripts
# Usage: ./setup_all.sh [PROJECT_ID] [REGION]

PROJECT_ID=${1:-$PROJECT_ID}
REGION=${2:-${REGION:-us-central1}}

if [ -z "$PROJECT_ID" ]; then
  PROJECT_ID=$(gcloud config get-value project)
fi
if [ -z "$PROJECT_ID" ]; then
  echo "Error: PROJECT_ID is not set and could not be determined from gcloud config."
  exit 1
fi

echo "========================================"
echo "Starting GCP Infra Scaffolding"
echo "Project: $PROJECT_ID"
echo "Region: $REGION"
echo "========================================"

DIR="$( cd "$( dirname "${BASH_SOURCE[0]}" )" && pwd )"

echo "--- 1. Setting up Cloud Run (creates portfolio-copilot-frontend-sa) ---"
bash "$DIR/setup_cloudrun.sh" "$PROJECT_ID" "$REGION"

echo "--- 2. Setting up MCP Service Accounts & Custom IAM Roles ---"
bash "$DIR/setup_mcp_sa.sh" "$PROJECT_ID"

echo "--- 3. Setting up Secret Manager ---"
bash "$DIR/setup_secrets.sh" "$PROJECT_ID"

echo "--- 4. Setting up BigQuery ---"
bash "$DIR/setup_bigquery.sh" "$PROJECT_ID"

echo "--- 5. Setting up Firestore ---"
bash "$DIR/setup_firestore.sh" "$PROJECT_ID" "$REGION"

echo "--- 6. Setting up Cloud KMS (Optional BYO Alpaca Credential Encryption) ---"
bash "$DIR/setup_kms.sh" "$PROJECT_ID" "$REGION"

echo "--- 7. Setting up Document AI ---"
bash "$DIR/setup_documentai.sh" "$PROJECT_ID" "${DOCUMENT_AI_LOCATION:-us}"

echo "--- 8. Configuring Model Armor Floor Settings ---"
ENABLE_MODEL_ARMOR=${ENABLE_MODEL_ARMOR:-true}
bash "$DIR/setup_model_armor.sh" "$PROJECT_ID" "$ENABLE_MODEL_ARMOR"

echo "--- 9. Registering Agent Skills ---"
bash "$DIR/register_all_skills.sh" "$PROJECT_ID" "global"

echo "========================================"
echo "All GCP Infra scaffolding completed successfully!"
echo "========================================"

