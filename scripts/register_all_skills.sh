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

# Main script to register all 5 Portfolio Copilot runtime skills in Agent Registry
# Usage: ./register_all_skills.sh [PROJECT_ID] [REGION]

PROJECT_ID=${1:-$PROJECT_ID}
REGION=${2:-${REGION:-global}}

if [ -z "$PROJECT_ID" ]; then
  PROJECT_ID=$(gcloud config get-value project 2>/dev/null || echo "")
fi

if [ -z "$PROJECT_ID" ]; then
  echo "Error: PROJECT_ID is not set and could not be determined from gcloud config."
  exit 1
fi

echo "========================================"
echo "Registering Portfolio Copilot Skills"
echo "Project: $PROJECT_ID"
echo "Region:  $REGION"
echo "========================================"

DIR="$( cd "$( dirname "${BASH_SOURCE[0]}" )" && pwd )"

SKILLS=(
  "goals-onboarding"
  "spending-analysis"
  "portfolio-analysis"
  "research"
  "action-drafting"
  "reviewer"
  "equity-research"
  "suitability"
)

for SKILL in "${SKILLS[@]}"; do
  echo "----------------------------------------"
  bash "$DIR/register_skill.sh" "$SKILL" "$PROJECT_ID" "$REGION"
done

echo "========================================"
echo "All runtime skills registered successfully in $PROJECT_ID ($REGION)!"
echo "========================================"
