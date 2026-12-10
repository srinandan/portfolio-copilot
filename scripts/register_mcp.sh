#!/usr/bin/env bash
# Registers (or updates) the deployed portfolio-copilot-mcp Cloud Run service in
# Agent Registry using `gcloud agent-registry services create` with the live
# `--mcp-server-spec-type=tool-spec` JSON generated directly from cmd/mcp-server.
#
# Note:
# - We intentionally do NOT use Cloud Run `--functional-type=MCP_SERVER`, because
#   that model does not introspect Cloud Run to populate the MCP tool schema.
# - BigQuery MCP (`https://bigquery.googleapis.com/mcp`) is already registered in
#   Agent Registry via OneMCP and does not need manual registration here; go
#   directly to Agent Identity Auth Manager + Agent Registry Bindings for BigQuery.
#
# Usage: ./scripts/register_mcp.sh [PROJECT_ID] [REGION] [SERVICE_NAME]
set -euo pipefail

PROJECT_ID="${1:-${GOOGLE_CLOUD_PROJECT:-$(gcloud config get-value project 2>/dev/null)}}"
REGION="${2:-${GOOGLE_CLOUD_LOCATION:-us-central1}}"
SERVICE_NAME="${3:-portfolio-copilot-mcp}"

if [[ -z "${PROJECT_ID}" ]]; then
  echo "Usage: $0 <PROJECT_ID> [REGION] [SERVICE_NAME]" >&2
  exit 1
fi

MCP_BASE_URL="$(gcloud run services describe "${SERVICE_NAME}" \
  --project="${PROJECT_ID}" \
  --region="${REGION}" \
  --format='value(status.url)')"
if [[ -z "${MCP_BASE_URL}" ]]; then
  echo "ERROR: Cloud Run service ${SERVICE_NAME} not found in ${PROJECT_ID}/${REGION}. Run 'make deploy-mcp' first." >&2
  exit 1
fi
MCP_ENDPOINT="${MCP_BASE_URL%/}/mcp"

echo "==> Generating canonical MCP tool spec from cmd/mcp-server"
TOOL_SPEC="$(go run ./cmd/mcp-server --print-tool-spec)"
SPEC_BYTES="${#TOOL_SPEC}"
if (( SPEC_BYTES >= 10240 )); then
  echo "ERROR: Tool spec is ${SPEC_BYTES} bytes, exceeding Agent Registry's 10KB limit." >&2
  exit 1
fi
echo "    Tool spec size: ${SPEC_BYTES} bytes (< 10240 limit)"
echo "    MCP endpoint:   ${MCP_ENDPOINT}"

INTERFACES="protocolBinding=jsonrpc,url=${MCP_ENDPOINT}"
DISPLAY_NAME="Portfolio Copilot Read-Only MCP"
DESCRIPTION="Read-only portfolio snapshot, drift calculation, compliant rebalance drafting, DCF equity valuation, IPS suitability, spending metrics, and IPS compliance rule checks."

if gcloud agent-registry services describe "${SERVICE_NAME}" \
  --project="${PROJECT_ID}" \
  --location="${REGION}" &>/dev/null; then
  echo "==> Updating existing Agent Registry service ${SERVICE_NAME} in ${REGION}"
  gcloud agent-registry services update "${SERVICE_NAME}" \
    --project="${PROJECT_ID}" \
    --location="${REGION}" \
    --display-name="${DISPLAY_NAME}" \
    --description="${DESCRIPTION}" \
    --mcp-server-spec-type=tool-spec \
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
