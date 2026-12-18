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

# Registers (or updates) a deployed Portfolio Copilot MCP Cloud Run service in
# Agent Registry using `gcloud agent-registry services create` with the live
# `--mcp-server-spec-type=tool-spec` JSON generated directly from cmd/mcp-server.
#
# Note:
# - We intentionally do NOT use Cloud Run `--functional-type=MCP_SERVER`, because
#   that model does not introspect Cloud Run to populate the MCP tool schema.
#
# Usage: ./scripts/register_mcp.sh [PROJECT_ID] [REGION] [SERVICE_NAME] [MODE=advisory|spending]
set -euo pipefail

PROJECT_ID="${1:-${GOOGLE_CLOUD_PROJECT:-$(gcloud config get-value project 2>/dev/null)}}"
REGION="${2:-${GOOGLE_CLOUD_LOCATION:-us-central1}}"
SERVICE_NAME="${3:-}"
MODE="${4:-advisory}"

if [[ -z "${PROJECT_ID}" ]]; then
  echo "Usage: $0 <PROJECT_ID> [REGION] [SERVICE_NAME] [MODE=advisory|spending]" >&2
  exit 1
fi

case "${MODE}" in
  advisory)
    SERVICE_NAME="${SERVICE_NAME:-portfolio-copilot-advisory-mcp}"
    DISPLAY_NAME="Portfolio Copilot Advisory MCP"
    DESCRIPTION="Read-only portfolio snapshot, drift calculation, compliant rebalance drafting, DCF equity valuation, IPS suitability, and IPS compliance rule checks."
    ;;
  spending)
    SERVICE_NAME="${SERVICE_NAME:-portfolio-copilot-spending-mcp}"
    DISPLAY_NAME="Portfolio Copilot Spending MCP"
    DESCRIPTION="Read-only spending summary, checking transactions, deterministic spending metrics, and dryRun-validated GoogleSQL analytics via BigQuery 3LO OBO and Row Access Policies."
    ;;
  *)
    echo "ERROR: MODE must be 'advisory' or 'spending' (got '${MODE}')." >&2
    exit 1
    ;;
esac

MCP_BASE_URL="$(gcloud run services describe "${SERVICE_NAME}" \
  --project="${PROJECT_ID}" \
  --region="${REGION}" \
  --format='value(status.url)')"
if [[ -z "${MCP_BASE_URL}" ]]; then
  echo "ERROR: Cloud Run service ${SERVICE_NAME} not found in ${PROJECT_ID}/${REGION}. Run 'make deploy-mcp' first." >&2
  exit 1
fi
MCP_ENDPOINT="${MCP_BASE_URL%/}/mcp"

echo "==> Generating canonical MCP tool spec from cmd/mcp-server (--mode=${MODE})"
TOOL_SPEC="$(go run ./cmd/mcp-server --mode="${MODE}" --print-tool-spec)"
SPEC_BYTES="${#TOOL_SPEC}"
if (( SPEC_BYTES >= 10240 )); then
  echo "ERROR: Tool spec is ${SPEC_BYTES} bytes, exceeding Agent Registry's 10KB (10240-byte) limit." >&2
  exit 1
fi
echo "    Tool spec size: ${SPEC_BYTES} bytes (< 10240 limit)"
echo "    MCP endpoint:   ${MCP_ENDPOINT}"

INTERFACES="protocolBinding=jsonrpc,url=${MCP_ENDPOINT}"

if gcloud agent-registry services describe "${SERVICE_NAME}" \
  --project="${PROJECT_ID}" \
  --location="${REGION}" &>/dev/null; then
  echo "==> Updating existing Agent Registry service ${SERVICE_NAME} in ${REGION}"
  gcloud agent-registry services update "${SERVICE_NAME}" \
    --project="${PROJECT_ID}" \
    --location="${REGION}" \
    --display-name="${DISPLAY_NAME}" \
    --description="${DESCRIPTION}" \
    --mcp-server-spec-content="${TOOL_SPEC}" \
    --interfaces="${INTERFACES}"
else
  echo "==> Registering Agent Registry service ${SERVICE_NAME} in ${REGION}"
  gcloud agent-registry services create "${SERVICE_NAME}" \
    --project="${PROJECT_ID}" \
    --location="${REGION}" \
    --display-name="${DISPLAY_NAME}" \
    --description="${DESCRIPTION}" \
    --mcp-server-spec-type=tool-spec \
    --mcp-server-spec-content="${TOOL_SPEC}" \
    --interfaces="${INTERFACES}"
fi

echo "==> Verifying projected McpServer resource in Agent Registry:"
gcloud agent-registry mcp-servers list \
  --project="${PROJECT_ID}" \
  --location="${REGION}" \
  --filter="displayName=\"${DISPLAY_NAME}\""
