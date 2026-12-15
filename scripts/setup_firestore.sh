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

# Usage: ./setup_firestore.sh [PROJECT_ID] [REGION]

PROJECT_ID=${1:-$PROJECT_ID}
REGION=${2:-${REGION:-us-central1}}

if [ -z "$PROJECT_ID" ]; then
  PROJECT_ID=$(gcloud config get-value project)
fi

echo "Setting up Firestore in project $PROJECT_ID ($REGION)..."

# Enable Firestore API
gcloud services enable firestore.googleapis.com --project="$PROJECT_ID"

# Create default database if it doesn't exist
gcloud firestore databases create --project="$PROJECT_ID" --location="$REGION" --type=firestore-native || echo "Firestore default database already exists."

WORKSPACE_PERSISTENCE_ENABLED="${WORKSPACE_PERSISTENCE_ENABLED:-true}"
WORKSPACE_FIRESTORE_DATABASE="${WORKSPACE_FIRESTORE_DATABASE:-agent-workspaces}"
if [ "$WORKSPACE_PERSISTENCE_ENABLED" = "true" ]; then
  if [ "$WORKSPACE_FIRESTORE_DATABASE" = "(default)" ]; then
    echo "ERROR: WORKSPACE_FIRESTORE_DATABASE cannot be '(default)' (reserved for BFF portfolio, HITL, and audit state). Use a dedicated database such as 'agent-workspaces'." >&2
    exit 1
  fi
  if gcloud firestore databases describe \
    --database="$WORKSPACE_FIRESTORE_DATABASE" \
    --project="$PROJECT_ID" >/dev/null 2>&1; then
    echo "Firestore workspace database '${WORKSPACE_FIRESTORE_DATABASE}' already exists."
  else
    gcloud firestore databases create \
      --database="$WORKSPACE_FIRESTORE_DATABASE" \
      --project="$PROJECT_ID" \
      --location="$REGION" \
      --type=firestore-native
    echo "Created Firestore workspace database '${WORKSPACE_FIRESTORE_DATABASE}'."
  fi
  TTL_STATE="$(gcloud firestore indexes fields describe expireAt \
    --collection-group=files \
    --database="$WORKSPACE_FIRESTORE_DATABASE" \
    --project="$PROJECT_ID" \
    --format='value(ttlConfig.state)' 2>/dev/null || true)"
  if [ "$TTL_STATE" = "ACTIVE" ] || [ "$TTL_STATE" = "CREATING" ]; then
    echo "Firestore TTL policy on ${WORKSPACE_FIRESTORE_DATABASE}/files.expireAt is already ${TTL_STATE}."
  else
    gcloud firestore fields ttls update expireAt \
      --collection-group=files \
      --database="$WORKSPACE_FIRESTORE_DATABASE" \
      --project="$PROJECT_ID" \
      --enable-ttl \
      --quiet >/dev/null
    echo "Enabled Firestore TTL policy on database '${WORKSPACE_FIRESTORE_DATABASE}' collection group 'files' field 'expireAt'."
  fi
else
  echo "Skipping Firestore workspace database and TTL policy (WORKSPACE_PERSISTENCE_ENABLED=${WORKSPACE_PERSISTENCE_ENABLED})."
fi

echo "Firestore setup complete."
