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

echo "Firestore setup complete."
