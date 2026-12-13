#!/usr/bin/env bash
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

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"

SRC_DIR="${REPO_ROOT}/schemas"
DEST_DIR="${REPO_ROOT}/pkg/store/schemas"

if [[ "${1:-}" == "--check" ]]; then
  echo "Checking for drift between ${SRC_DIR} and ${DEST_DIR}..."
  if ! diff -r "${SRC_DIR}" "${DEST_DIR}"; then
    echo "ERROR: Schemas in ${DEST_DIR} do not match ${SRC_DIR}."
    echo "Run ./scripts/sync-schemas.sh to sync them."
    exit 1
  fi
  echo "Schemas are in sync."
  exit 0
fi

echo "Syncing schemas from ${SRC_DIR} to ${DEST_DIR}..."
mkdir -p "${DEST_DIR}"
rm -f "${DEST_DIR}"/*.json
cp -f "${SRC_DIR}"/*.json "${DEST_DIR}/"
echo "Schemas synced successfully."
