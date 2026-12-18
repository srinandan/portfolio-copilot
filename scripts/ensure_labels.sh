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

# Audits or idempotently ensures appid=portfolio-copilot (removing any legacy
# app label, plus component=<role> on Cloud Run services) across all
# label-capable GCP resources in PROJECT_ID / REGION.
#
# Usage: ./scripts/ensure_labels.sh [--check] [PROJECT_ID] [REGION]
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=scripts/lib_gcp.sh
source "${SCRIPT_DIR}/lib_gcp.sh"

LABEL_APPID="portfolio-copilot"
CHECK_ONLY=0
POSITIONAL=()

usage() {
  echo "Usage: $0 [--check] [PROJECT_ID] [REGION]" >&2
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --check)
      CHECK_ONLY=1
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    --*)
      echo "ERROR: unknown flag: $1" >&2
      usage
      exit 1
      ;;
    *)
      POSITIONAL+=("$1")
      ;;
  esac
  shift
done

if (( ${#POSITIONAL[@]} > 2 )); then
  usage
  exit 1
fi

for cmd in gcloud jq curl bq; do
  if ! command -v "${cmd}" >/dev/null 2>&1; then
    echo "ERROR: required command '${cmd}' not found in PATH." >&2
    exit 1
  fi
done

PROJECT_ID="${POSITIONAL[0]:-${GOOGLE_CLOUD_PROJECT:-${PROJECT_ID:-$(gcloud config get-value project 2>/dev/null || true)}}}"
REGION="${POSITIONAL[1]:-${GOOGLE_CLOUD_LOCATION:-${REGION:-$(gcloud config get-value compute/region 2>/dev/null || true)}}}"
[[ "${PROJECT_ID}" == "(unset)" ]] && PROJECT_ID=""
[[ -z "${REGION}" || "${REGION}" == "(unset)" ]] && REGION="us-central1"

if [[ -z "${PROJECT_ID}" ]]; then
  echo "ERROR: PROJECT_ID is required (pass as argument, set GOOGLE_CLOUD_PROJECT, or run gcloud config set project)." >&2
  usage
  exit 1
fi

AR_REPO="${AR_REPO:-portfolio-copilot}"
BIGQUERY_DATASET="${BIGQUERY_DATASET:-portfolio_copilot}"
BIGQUERY_TABLE="${BIGQUERY_TABLE:-checking_transactions}"
SECRET_NAME="REVIEWER_SCOPE_HMAC_KEY"
KMS_KEYRING="${BROKER_KMS_KEYRING:-portfolio-copilot}"
KMS_KEY="${BROKER_KMS_KEY:-user-broker-credentials}"
GEAP_ENGINE_DISPLAY_NAME="${GEAP_ENGINE_DISPLAY_NAME:-portfolio-copilot-state}"
GEAP_AGENT_ENGINE_ID="${GEAP_AGENT_ENGINE_ID:-}"
MODEL_ARMOR_TEMPLATE_ID="${MODEL_ARMOR_TEMPLATE_ID:-portfolio-copilot}"

validate_id() {
  local label="$1" value="$2" pattern="$3"
  local LC_ALL=C
  if ! [[ "${value}" =~ ${pattern} ]]; then
    echo "ERROR: invalid ${label} '${value}'." >&2
    exit 1
  fi
}

validate_id "PROJECT_ID" "${PROJECT_ID}" '^[a-z][a-z0-9-]{4,28}[a-z0-9]$'
validate_id "REGION" "${REGION}" '^[a-z]+-[a-z]+[0-9]+$'
validate_id "MODEL_ARMOR_TEMPLATE_ID" "${MODEL_ARMOR_TEMPLATE_ID}" '^[a-zA-Z0-9][a-zA-Z0-9_-]{0,62}$'
if [[ -n "${GEAP_AGENT_ENGINE_ID}" ]]; then
  validate_id "GEAP_AGENT_ENGINE_ID" "${GEAP_AGENT_ENGINE_ID}" '^[0-9]+$'
fi

TMP_DIR="$(umask 077 && mktemp -d)"
trap 'rm -rf "${TMP_DIR}"' EXIT
CURL_AUTH_CFG="${TMP_DIR}/curl-auth.cfg"

OK_COUNT=0
UPDATED_COUNT=0
MISSING_COUNT=0
NOT_FOUND_COUNT=0
ERROR_COUNT=0
NEEDS_UPDATE=0
HAS_LEGACY_APP=0
ADC_TOKEN=""
TOKEN=""

print_row() {
  printf '%-22s %-42s %-10s %s\n' "$1" "$2" "$3" "$4"
}

first_line() {
  printf '%s' "$1" | tr '\r' ' ' | awk 'NF {print; exit}'
}

is_not_found_err() {
  grep -qiE 'not[ _-]?found|cannot find|does not exist|\b404\b' <<<"$1"
}

record_not_found() {
  NOT_FOUND_COUNT=$((NOT_FOUND_COUNT + 1))
  print_row "$1" "$2" "NOT_FOUND" "skipped"
}

record_error() {
  ERROR_COUNT=$((ERROR_COUNT + 1))
  print_row "$1" "$2" "ERROR" "$(first_line "$3")"
}

# Sets NEEDS_UPDATE=1 when appid (or component, if provided) differs from desired
# or when a legacy app label is present (setting HAS_LEGACY_APP=1).
# In --check mode, missing/mismatched appid or an unexpected app label triggers
# MISSING and a non-zero exit.
evaluate_labels() {
  local kind="$1" name="$2" labels_json="$3" component="${4:-}"
  local cur_appid cur_comp has_app
  cur_appid="$(jq -r '.appid // empty' <<<"${labels_json}")"
  cur_comp="$(jq -r '.component // empty' <<<"${labels_json}")"
  has_app="$(jq -r 'has("app")' <<<"${labels_json}")"

  HAS_LEGACY_APP=0
  [[ "${has_app}" == "true" ]] && HAS_LEGACY_APP=1

  local issues=()
  [[ "${cur_appid}" == "${LABEL_APPID}" ]] || issues+=("missing appid")
  (( HAS_LEGACY_APP == 1 )) && issues+=("unexpected app")

  local comp_mismatch=0
  [[ -n "${component}" && "${cur_comp}" != "${component}" ]] && comp_mismatch=1

  NEEDS_UPDATE=0
  if (( ${#issues[@]} > 0 )); then
    NEEDS_UPDATE=1
    local detail
    detail="$(IFS=,; echo "${issues[*]}")"
    (( comp_mismatch == 1 )) && detail="${detail}; component=${cur_comp:-<unset>} (want ${component})"
    if (( CHECK_ONLY == 1 )); then
      MISSING_COUNT=$((MISSING_COUNT + 1))
      print_row "${kind}" "${name}" "MISSING" "${detail}"
    fi
    return 0
  fi

  if (( comp_mismatch == 1 )); then
    NEEDS_UPDATE=1
    if (( CHECK_ONLY == 1 )); then
      OK_COUNT=$((OK_COUNT + 1))
      print_row "${kind}" "${name}" "OK" "appid ok; component=${cur_comp:-<unset>} (want ${component})"
    fi
    return 0
  fi

  OK_COUNT=$((OK_COUNT + 1))
  local ok_detail="appid=${LABEL_APPID}"
  [[ -n "${component}" ]] && ok_detail="${ok_detail},component=${component}"
  print_row "${kind}" "${name}" "OK" "${ok_detail}"
}

apply_command() {
  local kind="$1" name="$2" detail="$3"
  shift 3
  local out_file="${TMP_DIR}/out" err_file="${TMP_DIR}/err"
  if "$@" >"${out_file}" 2>"${err_file}"; then
    UPDATED_COUNT=$((UPDATED_COUNT + 1))
    print_row "${kind}" "${name}" "UPDATED" "${detail}"
  else
    record_error "${kind}" "${name}" "$(cat "${err_file}" "${out_file}")"
  fi
}

fetch_cli_labels() {
  local kind="$1" name="$2" jq_expr="$3"
  shift 3
  local out_file="${TMP_DIR}/out" err_file="${TMP_DIR}/err"
  FETCHED_LABELS=""
  if ! "$@" >"${out_file}" 2>"${err_file}"; then
    local combined
    combined="$(cat "${err_file}" "${out_file}")"
    if is_not_found_err "${combined}"; then
      record_not_found "${kind}" "${name}"
    else
      record_error "${kind}" "${name}" "${combined}"
    fi
    return 1
  fi
  if ! FETCHED_LABELS="$(jq -ce "${jq_expr} // {}" "${out_file}" 2>/dev/null)"; then
    record_error "${kind}" "${name}" "unexpected JSON output"
    return 1
  fi
  return 0
}

ensure_token() {
  if [[ -n "${TOKEN}" ]]; then
    return 0
  fi
  ADC_TOKEN="$(gcloud auth application-default print-access-token 2>/dev/null || true)"
  TOKEN="${ADC_TOKEN:-$(gcloud auth print-access-token 2>/dev/null || true)}"
  [[ -n "${TOKEN}" ]] || return 1
  write_curl_auth_config "${TOKEN}" "${CURL_AUTH_CFG}"
}

rest_get() {
  local url="$1" body_file="$2" err_file="$3"
  curl -sS -o "${body_file}" -w '%{http_code}' \
    -K "${CURL_AUTH_CFG}" \
    -H "x-goog-user-project: ${PROJECT_ID}" \
    "${url}" 2>"${err_file}" || true
}

extract_rest_error() {
  local body_file="$1" err_file="$2" msg
  msg="$(jq -r '.error.message // empty' "${body_file}" 2>/dev/null || true)"
  if [[ -z "${msg}" ]]; then
    msg="$(cat "${err_file}")"
  fi
  printf '%s' "${msg}"
}

rest_patch_labels() {
  local kind="$1" name="$2" url="$3" existing_labels="$4"
  local body_file="${TMP_DIR}/out" err_file="${TMP_DIR}/err" payload http_code
  payload="$(jq -nc \
    --argjson existing "${existing_labels}" \
    --arg appid "${LABEL_APPID}" \
    '{labels: (($existing | del(.app)) + {appid: $appid})}')"
  http_code="$(curl -sS -o "${body_file}" -w '%{http_code}' -X PATCH \
    -K "${CURL_AUTH_CFG}" \
    -H "x-goog-user-project: ${PROJECT_ID}" \
    -H "Content-Type: application/json" \
    "${url}?updateMask=labels" \
    -d "${payload}" 2>"${err_file}" || true)"
  if [[ "${http_code}" =~ ^2 ]]; then
    UPDATED_COUNT=$((UPDATED_COUNT + 1))
    local detail="appid=${LABEL_APPID}"
    (( HAS_LEGACY_APP == 1 )) && detail="${detail} (removed app)"
    print_row "${kind}" "${name}" "UPDATED" "${detail}"
  else
    record_error "${kind}" "${name}" "HTTP ${http_code:-curl_err}: $(extract_rest_error "${body_file}" "${err_file}")"
  fi
}

check_rest_resource() {
  local kind="$1" name="$2" url="$3" require_display_prefix="${4:-}"
  if ! ensure_token; then
    record_error "${kind}" "${name}" "could not obtain gcloud/ADC access token"
    return 0
  fi
  local body_file="${TMP_DIR}/out" err_file="${TMP_DIR}/err" http_code
  http_code="$(rest_get "${url}" "${body_file}" "${err_file}")"
  if [[ "${http_code}" == "404" ]]; then
    record_not_found "${kind}" "${name}"
    return 0
  fi
  if [[ "${http_code}" != "200" ]]; then
    record_error "${kind}" "${name}" "HTTP ${http_code:-curl_err}: $(extract_rest_error "${body_file}" "${err_file}")"
    return 0
  fi
  local labels_json
  if ! labels_json="$(jq -ce 'if type == "object" then (.labels // {}) else error("not object") end | if type == "object" then . else error("labels not object") end' "${body_file}" 2>/dev/null)"; then
    record_error "${kind}" "${name}" "unexpected JSON response"
    return 0
  fi
  evaluate_labels "${kind}" "${name}" "${labels_json}"
  if (( CHECK_ONLY == 0 && NEEDS_UPDATE == 1 )); then
    if [[ -n "${require_display_prefix}" ]]; then
      local display_name
      display_name="$(jq -r '.displayName // empty' "${body_file}" 2>/dev/null || true)"
      if [[ "${display_name}" != "${require_display_prefix}"* ]]; then
        record_error "${kind}" "${name}" "refusing to update labels: displayName '${display_name}' does not start with '${require_display_prefix}'"
        return 0
      fi
    fi
    rest_patch_labels "${kind}" "${name}" "${url}" "${labels_json}"
  fi
}

check_cloud_run_services() {
  # Note: portfolio-copilot-gchat uses component=gchat-adapter to match deploy/service-gchat.yaml.tmpl.
  # portfolio-copilot-mcp and portfolio-reviewer-agent are included for in-flight migration compatibility.
  local entries=(
    "portfolio-copilot-frontend:frontend"
    "portfolio-copilot-agent:copilot-agent"
    "portfolio-copilot-reviewer-agent:reviewer-agent"
    "portfolio-copilot-gchat:gchat-adapter"
    "portfolio-copilot-advisory-mcp:advisory-mcp"
    "portfolio-copilot-spending-mcp:spending-mcp"
    "portfolio-copilot-mcp:mcp"
    "portfolio-reviewer-agent:reviewer-agent"
  )
  local entry svc comp labels_arg
  for entry in "${entries[@]}"; do
    svc="${entry%%:*}"
    comp="${entry#*:}"
    if fetch_cli_labels "Cloud Run" "${svc}" '.metadata.labels' \
      gcloud beta run services describe "${svc}" --project="${PROJECT_ID}" --region="${REGION}" --format=json; then
      evaluate_labels "Cloud Run" "${svc}" "${FETCHED_LABELS}" "${comp}"
      if (( CHECK_ONLY == 0 && NEEDS_UPDATE == 1 )); then
        labels_arg="appid=${LABEL_APPID},component=${comp}"
        local detail="${labels_arg}"
        local remove_flags=()
        if (( HAS_LEGACY_APP == 1 )); then
          remove_flags=(--remove-labels="app")
          detail="${detail} (removed app)"
        fi
        apply_command "Cloud Run" "${svc}" "${detail}" \
          gcloud beta run services update "${svc}" --project="${PROJECT_ID}" --region="${REGION}" \
            --update-labels="${labels_arg}" "${remove_flags[@]+"${remove_flags[@]}"}" --quiet
      fi
    fi
  done
}

check_reasoning_engine() {
  local base_url="https://${REGION}-aiplatform.googleapis.com/v1beta1/projects/${PROJECT_ID}/locations/${REGION}"
  local engine_id="${GEAP_AGENT_ENGINE_ID}"
  if [[ -z "${engine_id}" ]]; then
    if ! ensure_token; then
      record_error "GEAP ReasoningEngine" "${GEAP_ENGINE_DISPLAY_NAME}" "could not obtain gcloud/ADC access token"
      return 0
    fi
    local body_file="${TMP_DIR}/out" err_file="${TMP_DIR}/err" http_code
    http_code="$(rest_get "${base_url}/reasoningEngines" "${body_file}" "${err_file}")"
    if [[ "${http_code}" == "404" ]]; then
      record_not_found "GEAP ReasoningEngine" "${GEAP_ENGINE_DISPLAY_NAME}"
      return 0
    fi
    if [[ "${http_code}" != "200" ]]; then
      record_error "GEAP ReasoningEngine" "${GEAP_ENGINE_DISPLAY_NAME}" "HTTP ${http_code:-curl_err}: $(extract_rest_error "${body_file}" "${err_file}")"
      return 0
    fi
    engine_id="$(jq -r --arg pref "${GEAP_ENGINE_DISPLAY_NAME}" '
      ([.reasoningEngines[]? | select(.displayName == $pref) | .name] +
       [.reasoningEngines[]? | select(.displayName == "portfolio-copilot-state") | .name])
      | first // empty' "${body_file}" | awk -F'/' '{print $NF}')"
    if [[ -z "${engine_id}" ]]; then
      record_not_found "GEAP ReasoningEngine" "${GEAP_ENGINE_DISPLAY_NAME}"
      return 0
    fi
  fi
  check_rest_resource "GEAP ReasoningEngine" "${GEAP_ENGINE_DISPLAY_NAME} (${engine_id})" "${base_url}/reasoningEngines/${engine_id}" "portfolio-copilot"
}

MODE_LABEL="apply"
(( CHECK_ONLY == 1 )) && MODE_LABEL="check (audit-only)"
echo "Ensuring Portfolio Copilot labels (mode=${MODE_LABEL}, project=${PROJECT_ID}, region=${REGION})"
echo ""
print_row "RESOURCE" "NAME" "STATUS" "DETAILS"
print_row "--------" "----" "------" "-------"

check_cloud_run_services

if fetch_cli_labels "Artifact Registry" "${AR_REPO}" '.labels' \
  gcloud artifacts repositories describe "${AR_REPO}" --project="${PROJECT_ID}" --location="${REGION}" --format=json; then
  evaluate_labels "Artifact Registry" "${AR_REPO}" "${FETCHED_LABELS}"
  if (( CHECK_ONLY == 0 && NEEDS_UPDATE == 1 )); then
    detail="appid=${LABEL_APPID}"
    remove_flags=()
    if (( HAS_LEGACY_APP == 1 )); then
      remove_flags=(--remove-labels="app")
      detail="${detail} (removed app)"
    fi
    apply_command "Artifact Registry" "${AR_REPO}" "${detail}" \
      gcloud artifacts repositories update "${AR_REPO}" --project="${PROJECT_ID}" --location="${REGION}" \
        --update-labels="appid=${LABEL_APPID}" "${remove_flags[@]+"${remove_flags[@]}"}" --quiet
  fi
fi

if fetch_cli_labels "BigQuery Dataset" "${BIGQUERY_DATASET}" '.labels' \
  bq show --format=json --project_id="${PROJECT_ID}" "${PROJECT_ID}:${BIGQUERY_DATASET}"; then
  evaluate_labels "BigQuery Dataset" "${BIGQUERY_DATASET}" "${FETCHED_LABELS}"
  if (( CHECK_ONLY == 0 && NEEDS_UPDATE == 1 )); then
    detail="appid=${LABEL_APPID}"
    bq_flags=(--set_label="appid:${LABEL_APPID}")
    if (( HAS_LEGACY_APP == 1 )); then
      bq_flags+=(--clear_label="app")
      detail="${detail} (removed app)"
    fi
    apply_command "BigQuery Dataset" "${BIGQUERY_DATASET}" "${detail}" \
      bq update --project_id="${PROJECT_ID}" "${bq_flags[@]}" \
        "${PROJECT_ID}:${BIGQUERY_DATASET}"
  fi
fi

BQ_TABLE_DISPLAY="${BIGQUERY_DATASET}.${BIGQUERY_TABLE}"
if fetch_cli_labels "BigQuery Table" "${BQ_TABLE_DISPLAY}" '.labels' \
  bq show --format=json --project_id="${PROJECT_ID}" "${PROJECT_ID}:${BQ_TABLE_DISPLAY}"; then
  evaluate_labels "BigQuery Table" "${BQ_TABLE_DISPLAY}" "${FETCHED_LABELS}"
  if (( CHECK_ONLY == 0 && NEEDS_UPDATE == 1 )); then
    detail="appid=${LABEL_APPID}"
    bq_flags=(--set_label="appid:${LABEL_APPID}")
    if (( HAS_LEGACY_APP == 1 )); then
      bq_flags+=(--clear_label="app")
      detail="${detail} (removed app)"
    fi
    apply_command "BigQuery Table" "${BQ_TABLE_DISPLAY}" "${detail}" \
      bq update --project_id="${PROJECT_ID}" "${bq_flags[@]}" \
        "${PROJECT_ID}:${BQ_TABLE_DISPLAY}"
  fi
fi

if fetch_cli_labels "Secret Manager" "${SECRET_NAME}" '.labels' \
  gcloud secrets describe "${SECRET_NAME}" --project="${PROJECT_ID}" --format=json; then
  evaluate_labels "Secret Manager" "${SECRET_NAME}" "${FETCHED_LABELS}"
  if (( CHECK_ONLY == 0 && NEEDS_UPDATE == 1 )); then
    detail="appid=${LABEL_APPID}"
    remove_flags=()
    if (( HAS_LEGACY_APP == 1 )); then
      remove_flags=(--remove-labels="app")
      detail="${detail} (removed app)"
    fi
    apply_command "Secret Manager" "${SECRET_NAME}" "${detail}" \
      gcloud secrets update "${SECRET_NAME}" --project="${PROJECT_ID}" \
        --update-labels="appid=${LABEL_APPID}" "${remove_flags[@]+"${remove_flags[@]}"}" --quiet
  fi
fi

KMS_DISPLAY="${KMS_KEYRING}/${KMS_KEY}"
if fetch_cli_labels "Cloud KMS Key" "${KMS_DISPLAY}" '.labels' \
  gcloud kms keys describe "${KMS_KEY}" --keyring="${KMS_KEYRING}" --location="${REGION}" --project="${PROJECT_ID}" --format=json; then
  evaluate_labels "Cloud KMS Key" "${KMS_DISPLAY}" "${FETCHED_LABELS}"
  if (( CHECK_ONLY == 0 && NEEDS_UPDATE == 1 )); then
    detail="appid=${LABEL_APPID}"
    remove_flags=()
    if (( HAS_LEGACY_APP == 1 )); then
      remove_flags=(--remove-labels="app")
      detail="${detail} (removed app)"
    fi
    apply_command "Cloud KMS Key" "${KMS_DISPLAY}" "${detail}" \
      gcloud kms keys update "${KMS_KEY}" --keyring="${KMS_KEYRING}" --location="${REGION}" --project="${PROJECT_ID}" \
        --update-labels="appid=${LABEL_APPID}" "${remove_flags[@]+"${remove_flags[@]}"}" --quiet
  fi
fi

check_reasoning_engine

MODEL_ARMOR_URL="https://modelarmor.${REGION}.rep.googleapis.com/v1/projects/${PROJECT_ID}/locations/${REGION}/templates/${MODEL_ARMOR_TEMPLATE_ID}"
check_rest_resource "Model Armor Template" "${MODEL_ARMOR_TEMPLATE_ID}" "${MODEL_ARMOR_URL}"

if (( CHECK_ONLY == 1 )); then
  printf '\nSummary: %d OK, %d MISSING, %d NOT_FOUND, %d ERROR\n' \
    "${OK_COUNT}" "${MISSING_COUNT}" "${NOT_FOUND_COUNT}" "${ERROR_COUNT}"
else
  printf '\nSummary: %d OK, %d UPDATED, %d NOT_FOUND, %d ERROR\n' \
    "${OK_COUNT}" "${UPDATED_COUNT}" "${NOT_FOUND_COUNT}" "${ERROR_COUNT}"
fi

cat <<'NOTE'

Note: The following resource APIs do not currently expose or persist labels and are excluded:
  - Agent Registry services, bindings, and skills
  - Agent Identity auth providers (update currently returns HTTP 200 without persisting labels)
  - Firestore databases
  - IAM custom roles and service accounts
  - Cloud KMS keyrings
  - Cloud DLP inspect templates
  - Document AI processors
  - Cloud Build connections and triggers
NOTE

if (( ERROR_COUNT > 0 )); then
  exit 1
fi
if (( CHECK_ONLY == 1 && MISSING_COUNT > 0 )); then
  exit 1
fi
