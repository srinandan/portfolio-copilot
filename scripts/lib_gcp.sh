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

# Shared GCP IAM, BigQuery ACL, and curl credential helpers sourced by scripts/.

# Idempotently grants an unconditional userByEmail dataset ACL entry using the
# dataset's ETag so concurrent ACL edits or revocations cannot be overwritten.
grant_bq_dataset_role() {
  local project_id="$1" dataset="$2" role="$3" member_email="$4"
  (
    umask 077
    local tmp_json etag
    tmp_json="$(mktemp)"
    trap 'rm -f "${tmp_json}"' EXIT

    bq show --project_id="${project_id}" --format=prettyjson "${project_id}:${dataset}" > "${tmp_json}"
    etag="$(python3 - "${tmp_json}" "${role}" "${member_email}" <<'PY'
import json
import sys

path, role, email = sys.argv[1], sys.argv[2], sys.argv[3]
with open(path, "r", encoding="utf-8") as fh:
    dataset = json.load(fh)

access = dataset.setdefault("access", [])
if any(
    entry.get("role") == role
    and (entry.get("userByEmail") or "").lower() == email.lower()
    and not entry.get("condition")
    for entry in access
):
    print("unchanged")
    sys.exit(0)

etag = (dataset.get("etag") or "").strip()
if not etag:
    print("ERROR: BigQuery dataset payload is missing etag.", file=sys.stderr)
    sys.exit(1)

access.append({"role": role, "userByEmail": email})
with open(path, "w", encoding="utf-8") as fh:
    json.dump(dataset, fh)
print(etag)
PY
    )"
    if [[ "${etag}" == "unchanged" ]]; then
      echo "    Dataset ${dataset} already grants ${role} to ${member_email}."
    else
      bq update --project_id="${project_id}" --etag="${etag}" --source "${tmp_json}" "${project_id}:${dataset}" >/dev/null
      echo "    Granted ${role} on dataset ${dataset} to ${member_email}."
    fi
  )
}

# Writes an Authorization: Bearer header into a 0600 curl config file so OAuth
# tokens never appear on curl command-line arguments.
write_curl_auth_config() {
  local token="$1" out_file="$2"
  if [[ -z "${token}" ]]; then
    echo "ERROR: access token is empty." >&2
    return 1
  fi
  if [[ "${token}" == *'"'* || "${token}" == *'\'* || "${token}" == *$'\n'* || "${token}" == *$'\r'* ]]; then
    echo "ERROR: access token contains unsupported characters." >&2
    return 1
  fi
  (
    umask 077
    : > "${out_file}"
    chmod 600 "${out_file}"
    printf 'header = "Authorization: Bearer %s"\n' "${token}" > "${out_file}"
  )
}

# Warns if a member retains any conditional project IAM binding for legacy roles
# (remove-iam-policy-binding --condition=None removes only unconditional entries).
warn_conditional_legacy_roles() {
  local project_id="$1" member="$2"
  shift 2
  (( $# > 0 )) || return 0
  (
    umask 077
    local tmp_policy
    tmp_policy="$(mktemp)"
    trap 'rm -f "${tmp_policy}"' EXIT
    if ! gcloud projects get-iam-policy "${project_id}" --format=json > "${tmp_policy}" 2>/dev/null; then
      echo "    WARNING: could not inspect project IAM policy for conditional legacy bindings on ${member}." >&2
      return 0
    fi
    if [[ ! -s "${tmp_policy}" ]]; then
      return 0
    fi
    python3 - "${tmp_policy}" "${member}" "$@" <<'PY'
import json
import sys

path = sys.argv[1]
member = sys.argv[2].lower()
roles = set(sys.argv[3:])
with open(path, "r", encoding="utf-8") as fh:
    policy = json.load(fh)

for binding in policy.get("bindings") or []:
    role = binding.get("role")
    cond = binding.get("condition")
    if role not in roles or not cond:
        continue
    members = {m.lower() for m in (binding.get("members") or [])}
    if member in members:
        title = (cond.get("title") or "<untitled>").strip()
        print(
            f"    WARNING: conditional legacy binding remains for {sys.argv[2]}: "
            f"role={role} condition={title!r}. Review and remove manually if superseded.",
            file=sys.stderr,
        )
PY
  )
}
