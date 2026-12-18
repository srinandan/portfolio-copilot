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

"""Unit tests for custom IAM role and group-onboarding setup scripts."""

import json
import os
from pathlib import Path
import re
import shlex
import subprocess
import sys
import tempfile
import unittest

SCRIPTS_DIR = Path(__file__).resolve().parent
ROLE_ID_RE = re.compile(r"^[a-zA-Z0-9_\.]{3,64}$")
PROJECT_ID = "example-project"
FRONTEND_SA = f"portfolio-copilot-frontend-sa@{PROJECT_ID}.iam.gserviceaccount.com"
MCP_SA = f"portfolio-copilot-advisory-sa@{PROJECT_ID}.iam.gserviceaccount.com"
SPENDING_SA = f"portfolio-copilot-spending-sa@{PROJECT_ID}.iam.gserviceaccount.com"
BQ_RW_ROLE = f"projects/{PROJECT_ID}/roles/portfolio_copilot_bq_rw"

EXPECTED_ROLES: dict[str, set[str]] = {
    "portfolio_copilot_bq_job": {"bigquery.jobs.create"},
    "portfolio_copilot_bq_meta": {"bigquery.datasets.get"},
    "portfolio_copilot_bq_table_reader": {
        "bigquery.tables.get",
        "bigquery.tables.getData",
    },
    "portfolio_copilot_bq_rw": {
        "bigquery.datasets.get",
        "bigquery.tables.get",
        "bigquery.tables.getData",
        "bigquery.tables.updateData",
    },
    "portfolio_copilot_advisory_fs": {"datastore.entities.get", "datastore.entities.list"},
    "portfolio_copilot_frontend_fs": {
        "datastore.databases.get",
        "datastore.entities.create",
        "datastore.entities.get",
        "datastore.entities.list",
        "datastore.entities.update",
        "datastore.entities.delete",
    },
    "portfolio_copilot_trace_writer": {"cloudtrace.traces.patch"},
}

FORBIDDEN_PERMISSION_PREFIXES = (
    "dataform.",
    "cloudaicompanion.",
    "geminidataanalytics.",
    "bigquery.tables.export",
    "bigquery.tables.delete",
    "datastore.statistics.",
    "resourcemanager.projects.",
)

DISALLOWED_PREDEFINED_ROLES = (
    "roles/datastore.viewer",
    "roles/datastore.user",
    "roles/bigquery.dataEditor",
    "roles/bigquery.jobUser",
    "roles/cloudtrace.agent",
)

BAD_GROUP_VALUES = (
    "bad group@example.com",
    'bad"group@example.com',
    "bad'group@example.com",
    r"bad\group@example.com",
    "tab\tgroup@example.com",
)

GCLOUD_STUB = f"""#!{sys.executable}
import json, os, sys
args = sys.argv[1:]
with open(os.environ["STUB_LOG"], "a", encoding="utf-8") as f:
    f.write(json.dumps(["gcloud", *args]) + "\\n")
if args[:3] == ["iam", "roles", "describe"]:
    sys.exit(0 if os.environ["STUB_ROLES_EXIST"] == "1" else 1)
if args[:3] == ["iam", "service-accounts", "describe"]:
    sys.exit(0 if os.environ["STUB_FRONTEND_SA_EXISTS"] == "1" else 1)
if args[:3] == ["run", "services", "describe"]:
    sys.exit(0 if os.environ["STUB_FRONTEND_SVC_EXISTS"] == "1" else 1)
if args[:2] == ["projects", "get-iam-policy"]:
    sys.stdout.write(os.environ.get("STUB_IAM_POLICY_JSON", '{{"bindings": []}}'))
    sys.exit(0)
if args[:2] == ["projects", "describe"]:
    print("123456789012")
if args[:3] == ["config", "get-value", "account"]:
    print("operator@example.com")
"""

BQ_STUB = f"""#!{sys.executable}
import json, os, shutil, sys
args = sys.argv[1:]
with open(os.environ["STUB_LOG"], "a", encoding="utf-8") as f:
    f.write(json.dumps(["bq", *args]) + "\\n")
cmd = args[0] if args else ""
dataset_path = os.environ["STUB_DATASET_JSON"]
if cmd == "show":
    target = args[-1] if args else ""
    if "." in target and os.environ.get("STUB_TABLE_EXISTS", "1") != "1":
        sys.exit(1)
    if os.environ["STUB_DATASET_EXISTS"] != "1":
        sys.exit(1)
    if "--format=prettyjson" in args:
        sys.stdout.write(open(dataset_path, encoding="utf-8").read())
elif cmd == "update" and "--source" in args:
    shutil.copyfile(args[args.index("--source") + 1], dataset_path)
elif cmd == "ls" and "--row_access_policies" in args:
    sys.stdout.write(os.environ.get("STUB_RAPS_JSON", ""))
"""


def join_continuations(text: str) -> list[str]:
    lines: list[str] = []
    buf = ""
    for raw in text.splitlines():
        stripped = raw.strip()
        if not buf and (not stripped or stripped.startswith("#")):
            continue
        if stripped.endswith("\\"):
            buf += stripped[:-1] + " "
        else:
            lines.append((buf + stripped).strip())
            buf = ""
    return lines + ([buf.strip()] if buf else [])


def parse_upsert_roles(text: str) -> dict[str, list[str]]:
    roles: dict[str, list[str]] = {}
    for line in join_continuations(text):
        if not line.startswith("upsert_role "):
            continue
        tokens = shlex.split(line)
        if len(tokens) != 5:
            raise AssertionError(f"Expected 5 tokens in upsert_role call, got {tokens!r}")
        _, role_id, _title, _desc, perms = tokens
        roles[role_id] = [p for p in perms.split(",") if p]
    return roles


def flag_value(call: list[str], prefix: str) -> str | None:
    return next((arg[len(prefix):] for arg in call if arg.startswith(prefix)), None)


def project_bindings(calls: list[list[str]], action: str, member: str) -> dict[str, str | None]:
    return {
        flag_value(c, "--role="): flag_value(c, "--condition=")
        for c in calls
        if c[:3] == ["gcloud", "projects", action] and flag_value(c, "--member=") == member
    }


def run_script(
    script_name: str,
    args: list[str],
    tmp_dir: Path,
    *,
    extra_env: dict[str, str] | None = None,
    roles_exist: bool = False,
    frontend_sa_exists: bool = True,
    dataset_exists: bool = True,
    frontend_svc_exists: bool = True,
) -> tuple[subprocess.CompletedProcess[str], list[list[str]], Path]:
    bin_dir = tmp_dir / "bin"
    bin_dir.mkdir(exist_ok=True)
    for name, body in (("gcloud", GCLOUD_STUB), ("bq", BQ_STUB)):
        stub = bin_dir / name
        stub.write_text(body, encoding="utf-8")
        stub.chmod(0o755)

    log_path = tmp_dir / "calls.jsonl"
    log_path.unlink(missing_ok=True)
    dataset_path = tmp_dir / "dataset.json"
    if not dataset_path.exists():
        dataset_path.write_text(
            json.dumps({"etag": "etag-v1", "access": [{"role": "OWNER", "specialGroup": "projectOwners"}]}),
            encoding="utf-8",
        )

    default_raps = json.dumps([
        {
            "rowAccessPolicyReference": {"policyId": "user_self_access"},
            "grantees": ["allAuthenticatedUsers"],
        }
    ])
    env = {
        "PATH": f"{bin_dir}:{os.environ['PATH']}",
        "HOME": str(tmp_dir),
        "STUB_LOG": str(log_path),
        "STUB_DATASET_JSON": str(dataset_path),
        "STUB_ROLES_EXIST": "1" if roles_exist else "0",
        "STUB_FRONTEND_SA_EXISTS": "1" if frontend_sa_exists else "0",
        "STUB_DATASET_EXISTS": "1" if dataset_exists else "0",
        "STUB_TABLE_EXISTS": "1" if dataset_exists else "0",
        "STUB_FRONTEND_SVC_EXISTS": "1" if frontend_svc_exists else "0",
        "STUB_RAPS_JSON": default_raps,
        **(extra_env or {}),
    }
    res = subprocess.run(
        ["bash", str(SCRIPTS_DIR / script_name), *args],
        env=env,
        capture_output=True,
        text=True,
        check=False,
    )
    calls = (
        [json.loads(line) for line in log_path.read_text(encoding="utf-8").splitlines() if line]
        if log_path.exists()
        else []
    )
    return res, calls, dataset_path


class IamRolesDefinitionTest(unittest.TestCase):
    def test_defines_all_seven_minimal_roles_with_valid_ids(self) -> None:
        roles = parse_upsert_roles((SCRIPTS_DIR / "setup_iam_roles.sh").read_text(encoding="utf-8"))
        self.assertEqual(set(roles), set(EXPECTED_ROLES))
        for role_id, perms in roles.items():
            with self.subTest(role_id=role_id):
                self.assertRegex(role_id, ROLE_ID_RE)
                self.assertNotIn("-", role_id)
                self.assertEqual(len(perms), len(set(perms)), "duplicate permissions")
                self.assertEqual(set(perms), EXPECTED_ROLES[role_id])

    def test_excludes_forbidden_permissions(self) -> None:
        text = (SCRIPTS_DIR / "setup_iam_roles.sh").read_text(encoding="utf-8")
        roles = parse_upsert_roles(text)
        for prefix in FORBIDDEN_PERMISSION_PREFIXES:
            self.assertNotIn(prefix, text)
            for role_id, perms in roles.items():
                for perm in perms:
                    self.assertFalse(perm.startswith(prefix), f"{role_id}: {perm}")

    def test_rejects_malformed_copilot_users_group(self) -> None:
        for script_name in ("setup_iam_roles.sh", "setup_bigquery.sh"):
            for bad_group in BAD_GROUP_VALUES:
                with self.subTest(script=script_name, bad_group=bad_group), tempfile.TemporaryDirectory() as tmp:
                    res, calls, _ = run_script(
                        script_name, [PROJECT_ID], Path(tmp), extra_env={"COPILOT_USERS_GROUP": bad_group}
                    )
                    self.assertNotEqual(res.returncode, 0)
                    self.assertEqual(calls, [])

    def test_creates_updates_roles_and_binds_users_group(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            res, calls, _ = run_script(
                "setup_iam_roles.sh", [PROJECT_ID], Path(tmp), extra_env={"COPILOT_USERS_GROUP": "users@example.com"}
            )
            self.assertEqual(res.returncode, 0, res.stderr)
            creates = [c for c in calls if c[:4] == ["gcloud", "iam", "roles", "create"]]
            self.assertEqual({c[4] for c in creates}, set(EXPECTED_ROLES))
            self.assertTrue(all("--stage=GA" in c and "--quiet" in c for c in creates))
            self.assertEqual(
                project_bindings(calls, "add-iam-policy-binding", "group:users@example.com"),
                {f"projects/{PROJECT_ID}/roles/portfolio_copilot_bq_job": "None"},
            )

            res2, calls2, _ = run_script("setup_iam_roles.sh", [PROJECT_ID], Path(tmp), roles_exist=True)
            self.assertEqual(res2.returncode, 0, res2.stderr)
            updates = [c for c in calls2 if c[:4] == ["gcloud", "iam", "roles", "update"]]
            self.assertEqual({c[4] for c in updates}, set(EXPECTED_ROLES))
            self.assertEqual([c for c in calls2 if c[:3] == ["gcloud", "projects", "add-iam-policy-binding"]], [])


class ServiceAccountBindingsTest(unittest.TestCase):
    def test_cloudrun_and_mcp_never_grant_unconditional_broad_roles(self) -> None:
        for script_name in ("setup_cloudrun.sh", "setup_mcp_sa.sh"):
            lines = join_continuations((SCRIPTS_DIR / script_name).read_text(encoding="utf-8"))
            for idx, line in enumerate(lines):
                if "add-iam-policy-binding" in line:
                    for role in DISALLOWED_PREDEFINED_ROLES:
                        self.assertNotIn(role, line, f"{script_name} grants {role}")
                if line.startswith("for ") and "; do" in line:
                    body = []
                    for inner in lines[idx + 1:]:
                        if inner == "done":
                            break
                        body.append(inner)
                    if any("add-iam-policy-binding" in b for b in body):
                        for role in DISALLOWED_PREDEFINED_ROLES:
                            self.assertNotIn(role, line, f"{script_name} loop grants {role}")

    def test_cloudrun_grants_custom_roles_merges_bq_access_and_strips_old_roles(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            res, calls, dataset_path = run_script(
                "setup_cloudrun.sh",
                [PROJECT_ID, "us-central1"],
                Path(tmp),
                extra_env={"COPILOT_USERS_GROUP": "users@example.com"},
            )
            self.assertEqual(res.returncode, 0, res.stderr)
            adds = project_bindings(calls, "add-iam-policy-binding", f"serviceAccount:{FRONTEND_SA}")
            self.assertEqual(
                set(adds),
                {
                    f"projects/{PROJECT_ID}/roles/portfolio_copilot_frontend_fs",
                    f"projects/{PROJECT_ID}/roles/portfolio_copilot_bq_job",
                    f"projects/{PROJECT_ID}/roles/portfolio_copilot_trace_writer",
                    "roles/documentai.apiUser",
                },
            )
            self.assertIn(
                f"resource.name=='projects/{PROJECT_ID}/databases/(default)'",
                adds[f"projects/{PROJECT_ID}/roles/portfolio_copilot_frontend_fs"] or "",
            )
            removes = set(project_bindings(calls, "remove-iam-policy-binding", f"serviceAccount:{FRONTEND_SA}"))
            self.assertEqual(
                removes,
                {
                    "roles/datastore.user",
                    "roles/bigquery.dataEditor",
                    "roles/bigquery.dataViewer",
                    "roles/bigquery.jobUser",
                    "roles/cloudtrace.agent",
                },
            )
            dataset = json.loads(dataset_path.read_text(encoding="utf-8"))
            self.assertIn({"role": BQ_RW_ROLE, "userByEmail": FRONTEND_SA}, dataset["access"])
            bq_updates = [c for c in calls if c[:2] == ["bq", "update"]]
            self.assertEqual(len(bq_updates), 1)
            self.assertIn("--etag=etag-v1", bq_updates[0])
            iap_members = {
                flag_value(c, "--member=")
                for c in calls
                if c[:5] == ["gcloud", "beta", "iap", "web", "add-iam-policy-binding"]
            }
            self.assertEqual(iap_members, {"group:users@example.com"})

            res2, calls2, _ = run_script("setup_cloudrun.sh", [PROJECT_ID, "us-central1"], Path(tmp), roles_exist=True)
            self.assertEqual(res2.returncode, 0, res2.stderr)
            self.assertEqual([c for c in calls2 if c[:2] == ["bq", "update"]], [])

    def test_cloudrun_prints_notice_when_dataset_missing(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            res, calls, _ = run_script("setup_cloudrun.sh", [PROJECT_ID, "us-central1"], Path(tmp), dataset_exists=False)
            self.assertEqual(res.returncode, 0, res.stderr)
            self.assertEqual([c for c in calls if c[:2] == ["bq", "update"]], [])
            self.assertIn("setup_bigquery.sh", res.stdout)

    def test_mcp_sa_grants_scoped_custom_roles_and_strips_old_roles(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            res, calls, _ = run_script("setup_mcp_sa.sh", [PROJECT_ID], Path(tmp))
            self.assertEqual(res.returncode, 0, res.stderr)
            adds = project_bindings(calls, "add-iam-policy-binding", f"serviceAccount:{MCP_SA}")
            self.assertEqual(
                set(adds),
                {
                    f"projects/{PROJECT_ID}/roles/portfolio_copilot_advisory_fs",
                    f"projects/{PROJECT_ID}/roles/portfolio_copilot_trace_writer",
                },
            )
            self.assertIn(
                f"resource.name=='projects/{PROJECT_ID}/databases/(default)'",
                adds[f"projects/{PROJECT_ID}/roles/portfolio_copilot_advisory_fs"] or "",
            )
            self.assertEqual(adds[f"projects/{PROJECT_ID}/roles/portfolio_copilot_trace_writer"], "None")
            removes = set(project_bindings(calls, "remove-iam-policy-binding", f"serviceAccount:{MCP_SA}"))
            self.assertEqual(removes, {"roles/datastore.viewer", "roles/cloudtrace.agent"})
            spend_adds = project_bindings(calls, "add-iam-policy-binding", f"serviceAccount:{SPENDING_SA}")
            self.assertEqual(
                set(spend_adds),
                {
                    f"projects/{PROJECT_ID}/roles/portfolio_copilot_bq_job",
                    f"projects/{PROJECT_ID}/roles/portfolio_copilot_trace_writer",
                },
            )
            spend_removes = set(project_bindings(calls, "remove-iam-policy-binding", f"serviceAccount:{SPENDING_SA}"))
            self.assertEqual(
                spend_removes,
                {"roles/cloudtrace.agent", "roles/bigquery.dataViewer", "roles/bigquery.jobUser"},
            )

    def test_mcp_sa_binds_table_reader_and_rejects_missing_or_spending_raps(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            res, calls, _ = run_script("setup_mcp_sa.sh", [PROJECT_ID], Path(tmp), roles_exist=True)
            self.assertEqual(res.returncode, 0, res.stderr)
            table_bindings = [c for c in calls if c[:2] == ["bq", "add-iam-policy-binding"]]
            self.assertEqual(len(table_bindings), 1)
            self.assertEqual(flag_value(table_bindings[0], "--member="), f"serviceAccount:{SPENDING_SA}")
            self.assertEqual(
                flag_value(table_bindings[0], "--role="),
                f"projects/{PROJECT_ID}/roles/portfolio_copilot_bq_table_reader",
            )
            self.assertEqual(table_bindings[0][-1], f"{PROJECT_ID}:portfolio_copilot.checking_transactions")
            bq_updates = [c for c in calls if c[:2] == ["bq", "update"]]
            self.assertTrue(bq_updates and all("--etag=etag-v1" in c for c in bq_updates))

        for label, raps in (
            ("empty list", "[]"),
            ("empty output", ""),
            (
                "direct spending SA grant",
                json.dumps([
                    {
                        "rowAccessPolicyReference": {"policyId": "bad_policy"},
                        "grantees": [f"serviceAccount:{SPENDING_SA}"],
                    }
                ]),
            ),
        ):
            with self.subTest(case=label), tempfile.TemporaryDirectory() as tmp:
                res, calls, _ = run_script(
                    "setup_mcp_sa.sh",
                    [PROJECT_ID, "--grant-dataset-only"],
                    Path(tmp),
                    roles_exist=True,
                    extra_env={"STUB_RAPS_JSON": raps},
                )
                self.assertNotEqual(res.returncode, 0, f"{label}: expected failure")
                self.assertEqual([c for c in calls if c[:2] == ["bq", "add-iam-policy-binding"]], [])

    def test_warns_when_conditional_legacy_role_remains(self) -> None:
        policy = json.dumps({
            "bindings": [
                {
                    "role": "roles/bigquery.dataViewer",
                    "members": [f"serviceAccount:{FRONTEND_SA}"],
                    "condition": {"title": "temp-reader", "expression": "true"},
                }
            ]
        })
        with tempfile.TemporaryDirectory() as tmp:
            res, _, _ = run_script(
                "setup_cloudrun.sh",
                [PROJECT_ID, "us-central1"],
                Path(tmp),
                roles_exist=True,
                extra_env={"STUB_IAM_POLICY_JSON": policy},
            )
            self.assertEqual(res.returncode, 0, res.stderr)
            self.assertIn("conditional legacy binding remains", res.stderr)
            self.assertIn("roles/bigquery.dataViewer", res.stderr)


class BigQuerySetupTest(unittest.TestCase):
    def test_uses_all_authenticated_users_by_default_and_orders_raps(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            res, calls, _ = run_script("setup_bigquery.sh", [PROJECT_ID], Path(tmp))
            self.assertEqual(res.returncode, 0, res.stderr)
            queries = [c[-1] for c in calls if c[:2] == ["bq", "query"]]
            bff_idx = next(i for i, q in enumerate(queries) if "bff_service_account_access" in q)
            user_idx = next(i for i, q in enumerate(queries) if "user_self_access" in q)
            self.assertLess(bff_idx, user_idx)
            self.assertIn("FILTER USING (TRUE)", queries[bff_idx])
            self.assertIn('GRANT TO ("allAuthenticatedUsers")', queries[user_idx])

    def test_tightens_user_rap_to_group_and_merges_dataset_role_idempotently(self) -> None:
        env = {"BIGQUERY_DATASET": "custom_ds", "COPILOT_USERS_GROUP": "users@example.com"}
        with tempfile.TemporaryDirectory() as tmp:
            res, calls, dataset_path = run_script(
                "setup_bigquery.sh", [PROJECT_ID], Path(tmp), extra_env=env, roles_exist=True
            )
            self.assertEqual(res.returncode, 0, res.stderr)
            queries = [c[-1] for c in calls if c[:2] == ["bq", "query"]]
            bff_idx = next(i for i, q in enumerate(queries) if "bff_service_account_access" in q)
            user_idx = next(i for i, q in enumerate(queries) if "user_self_access" in q)
            self.assertLess(bff_idx, user_idx)
            self.assertIn(f"{PROJECT_ID}.custom_ds.checking_transactions", queries[user_idx])
            self.assertIn('GRANT TO ("group:users@example.com")', queries[user_idx])
            table_bindings = [c for c in calls if c[:2] == ["bq", "add-iam-policy-binding"]]
            self.assertEqual(len(table_bindings), 2)
            members = {flag_value(c, "--member=") for c in table_bindings}
            self.assertEqual(members, {"group:users@example.com", f"serviceAccount:{SPENDING_SA}"})
            for binding in table_bindings:
                self.assertEqual(
                    flag_value(binding, "--role="),
                    f"projects/{PROJECT_ID}/roles/portfolio_copilot_bq_table_reader",
                )
                self.assertEqual(binding[-1], f"{PROJECT_ID}:custom_ds.checking_transactions")

            dataset = json.loads(dataset_path.read_text(encoding="utf-8"))
            self.assertIn({"role": BQ_RW_ROLE, "userByEmail": FRONTEND_SA}, dataset["access"])
            self.assertIn(
                {"role": f"projects/{PROJECT_ID}/roles/portfolio_copilot_bq_meta", "userByEmail": SPENDING_SA},
                dataset["access"],
            )
            bq_updates = [c for c in calls if c[:2] == ["bq", "update"] and "--source" in c]
            self.assertEqual(len(bq_updates), 2)
            self.assertTrue(all("--etag=etag-v1" in c for c in bq_updates))

            res2, calls2, _ = run_script("setup_bigquery.sh", [PROJECT_ID], Path(tmp), extra_env=env, roles_exist=True)
            self.assertEqual(res2.returncode, 0, res2.stderr)
            self.assertEqual([c for c in calls2 if c[:2] == ["bq", "update"] and "--source" in c], [])

    def test_skips_dataset_role_when_frontend_sa_missing(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            res, calls, _ = run_script(
                "setup_bigquery.sh", [PROJECT_ID], Path(tmp), roles_exist=True, frontend_sa_exists=False
            )
            self.assertEqual(res.returncode, 0, res.stderr)
            queries = [c[-1] for c in calls if c[:2] == ["bq", "query"]]
            self.assertFalse(any("bff_service_account_access" in q for q in queries))
            self.assertEqual([c for c in calls if c[:2] == ["bq", "update"] and "--source" in c], [])
            self.assertIn("setup_cloudrun.sh", res.stdout)

    def test_refuses_to_widen_restricted_user_rap_without_opt_in(self) -> None:
        restricted_raps = json.dumps([
            {
                "rowAccessPolicyReference": {"policyId": "user_self_access"},
                "grantees": ["group:users@example.com"],
            }
        ])
        with tempfile.TemporaryDirectory() as tmp:
            res, calls, _ = run_script(
                "setup_bigquery.sh", [PROJECT_ID], Path(tmp), extra_env={"STUB_RAPS_JSON": restricted_raps}
            )
            self.assertNotEqual(res.returncode, 0)
            self.assertIn("refusing to widen", res.stderr)
            queries = [c[-1] for c in calls if c[:2] == ["bq", "query"]]
            self.assertFalse(any("user_self_access" in q for q in queries))

            res_opt, calls_opt, _ = run_script(
                "setup_bigquery.sh",
                [PROJECT_ID],
                Path(tmp),
                extra_env={"STUB_RAPS_JSON": restricted_raps, "ALLOW_ALL_AUTHENTICATED_USERS": "true"},
            )
            self.assertEqual(res_opt.returncode, 0, res_opt.stderr)
            queries_opt = [c[-1] for c in calls_opt if c[:2] == ["bq", "query"]]
            self.assertTrue(any('GRANT TO ("allAuthenticatedUsers")' in q for q in queries_opt))

    def test_rejects_invalid_project_and_dataset_identifiers(self) -> None:
        for bad_proj in ("bad`proj", "bad;proj", f"{PROJECT_ID}\nevil", "ab"):
            with self.subTest(bad_proj=bad_proj), tempfile.TemporaryDirectory() as tmp:
                res, calls, _ = run_script("setup_bigquery.sh", [bad_proj], Path(tmp))
                self.assertNotEqual(res.returncode, 0)
                self.assertEqual(calls, [])
        for bad_ds in ("bad`ds;DROP", "bad-ds", "bad ds", "custom_ds\nevil"):
            with self.subTest(bad_ds=bad_ds), tempfile.TemporaryDirectory() as tmp:
                res, calls, _ = run_script(
                    "setup_bigquery.sh", [PROJECT_ID], Path(tmp), extra_env={"BIGQUERY_DATASET": bad_ds}
                )
                self.assertNotEqual(res.returncode, 0)
                self.assertEqual(calls, [])


    def test_dataset_acl_helper_rejects_missing_etag_and_matches_case_insensitively(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            ds_path = Path(tmp) / "dataset.json"
            ds_path.write_text(json.dumps({"access": []}), encoding="utf-8")
            res, calls, _ = run_script("setup_cloudrun.sh", [PROJECT_ID, "us-central1"], Path(tmp), roles_exist=True)
            self.assertNotEqual(res.returncode, 0)
            self.assertIn("missing etag", res.stderr)
            self.assertEqual([c for c in calls if c[:2] == ["bq", "update"]], [])

        with tempfile.TemporaryDirectory() as tmp:
            ds_path = Path(tmp) / "dataset.json"
            ds_path.write_text(
                json.dumps({"etag": "etag-v1", "access": [{"role": BQ_RW_ROLE, "userByEmail": FRONTEND_SA.upper()}]}),
                encoding="utf-8",
            )
            res, calls, _ = run_script("setup_cloudrun.sh", [PROJECT_ID, "us-central1"], Path(tmp), roles_exist=True)
            self.assertEqual(res.returncode, 0, res.stderr)
            self.assertEqual([c for c in calls if c[:2] == ["bq", "update"]], [])


if __name__ == "__main__":
    unittest.main()
