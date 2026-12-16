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

# Usage: ./setup_model_armor.sh [PROJECT_ID] [ENABLE_MODEL_ARMOR] [ENFORCEMENT_MODE]
#
# Arguments:
#   PROJECT_ID          GCP Project ID (default: current gcloud configured project or $PROJECT_ID)
#   ENABLE_MODEL_ARMOR  Whether floor settings enforcement is enabled: "true" | "false" (default: true)
#   ENFORCEMENT_MODE    Sanitization mode: "INSPECT_ONLY" | "INSPECT_AND_BLOCK" (default: INSPECT_AND_BLOCK)

PROJECT_ID=${1:-${PROJECT_ID:-$(gcloud config get-value project 2>/dev/null || echo "")}}
ENABLE_MODEL_ARMOR=${2:-${ENABLE_MODEL_ARMOR:-true}}
ENFORCEMENT_MODE=${3:-${ENFORCEMENT_MODE:-INSPECT_AND_BLOCK}}

if [ -z "$PROJECT_ID" ]; then
  echo "Error: PROJECT_ID is not set and could not be determined from gcloud config." >&2
  exit 1
fi

echo "========================================"
echo "Configuring Google Cloud Model Armor"
echo "Project: $PROJECT_ID"
echo "Enforcement: $ENABLE_MODEL_ARMOR (default: true)"
echo "Mode: $ENFORCEMENT_MODE"
echo "========================================"

echo "--- 1. Enabling Model Armor & DLP APIs ---"
gcloud services enable modelarmor.googleapis.com dlp.googleapis.com --project="$PROJECT_ID" --quiet

echo "--- 2. Applying Floor Settings (Layer 1) ---"
DIR="$( cd "$( dirname "${BASH_SOURCE[0]}" )" && pwd )"
REPO_ROOT="$( cd "$DIR/.." && pwd )"

ENABLE_FLAG="--enable"
if [ "$ENABLE_MODEL_ARMOR" = "false" ] || [ "$ENABLE_MODEL_ARMOR" = "0" ] || [ "$ENABLE_MODEL_ARMOR" = "disabled" ]; then
  ENABLE_FLAG="--disable"
fi

if command -v uv &> /dev/null; then
  uv run --with google-auth --with requests --with httpx python "$DIR/model_armor_floor_settings.py" \
    --project="$PROJECT_ID" \
    $ENABLE_FLAG \
    --mode="$ENFORCEMENT_MODE"
elif command -v python3 &> /dev/null; then
  python3 "$DIR/model_armor_floor_settings.py" \
    --project="$PROJECT_ID" \
    $ENABLE_FLAG \
    --mode="$ENFORCEMENT_MODE"
else
  echo "Warning: Python environment not found. Attempting gcloud CLI update..."
  gcloud model-armor floorsettings update \
    --full-uri="projects/${PROJECT_ID}/locations/global/floorSetting" \
    --enable-floor-setting-enforcement="$([ "$ENABLE_FLAG" = "--enable" ] && echo "TRUE" || echo "FALSE")" \
    --add-integrated-services=AI_PLATFORM,GOOGLE_MCP_SERVER \
    --enable-google-mcp-server-cloud-logging \
    --google-mcp-server-enforcement-type="$ENFORCEMENT_MODE" \
    --enable-vertex-ai-cloud-logging \
    --vertex-ai-enforcement-type="$ENFORCEMENT_MODE" \
    --enable-multi-language-detection \
    --malicious-uri-filter-settings-enforcement=ENABLED \
    --basic-config-filter-enforcement=ENABLED \
    --pi-and-jailbreak-filter-settings-enforcement=ENABLE \
    --pi-and-jailbreak-filter-settings-confidence-level=medium-and-above \
    --quiet
fi

echo "--- 3. Provisioning Model Armor Template (Layer 2: portfolio-copilot) ---"
LOCATION=${REGION:-${GOOGLE_CLOUD_LOCATION:-us-central1}}
if command -v uv &> /dev/null; then
  uv run --with google-auth --with requests --with httpx python "$DIR/setup_model_armor_templates.py" \
    --project="$PROJECT_ID" \
    --location="$LOCATION"
elif command -v python3 &> /dev/null; then
  python3 "$DIR/setup_model_armor_templates.py" \
    --project="$PROJECT_ID" \
    --location="$LOCATION"
fi

echo "========================================"
echo "Model Armor configured successfully (Floor Settings & Template: portfolio-copilot)!"
echo "========================================"
