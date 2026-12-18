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

"""Unit tests for ensure_labels.sh input validation and Cloud Build MCP config."""

import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import unittest

REPO_ROOT = Path(__file__).resolve().parent.parent
SCRIPTS_DIR = REPO_ROOT / "scripts"
CLOUDBUILD_MCP = REPO_ROOT / "deploy" / "cloudbuild.mcp.yaml"
CLOUDBUILD_FRONTEND = REPO_ROOT / "frontend" / "cloudbuild.yaml"
PROJECT_ID = "example-project"


def make_stub_bin(tmp_dir: Path, *, curl_body: str = "{}") -> tuple[Path, Path]:
    bin_dir = tmp_dir / "bin"
    bin_dir.mkdir(exist_ok=True)
    log_path = tmp_dir / "calls.jsonl"
    log_path.unlink(missing_ok=True)

    gcloud_stub = f"""#!{sys.executable}
import json, os, sys
args = sys.argv[1:]
with open(os.environ["STUB_LOG"], "a", encoding="utf-8") as f:
    f.write(json.dumps(["gcloud", *args]) + "\\n")
if "print-access-token" in args:
    print("stub-token")
    sys.exit(0)
if args[:3] == ["kms", "keys", "describe"]:
    rc = int(os.environ.get("STUB_KMS_DESCRIBE_RC", "0"))
    if rc != 0:
        sys.stderr.write(os.environ.get("STUB_KMS_DESCRIBE_ERR", "ERROR: (gcloud.kms.keys.describe) NOT_FOUND\\n"))
        sys.exit(rc)
    print(os.environ.get("STUB_GCLOUD_DESCRIBE", '{{"labels": {{}}}}'))
    sys.exit(0)
if args[:2] == ["projects", "describe"] and "--format=value(projectNumber)" in args:
    print("123456789012")
    sys.exit(0)
if args[:2] == ["projects", "get-ancestors"]:
    print(json.dumps([{{"type": "organization", "id": "999999999999"}}]))
    sys.exit(0)
if "describe" in args and "--format=value(installationState.stage)" in args:
    print("COMPLETE")
    sys.exit(0)
if "describe" in args:
    print(os.environ.get("STUB_GCLOUD_DESCRIBE", '{{"labels": {{}}}}'))
    sys.exit(0)
"""
    bq_stub = f"""#!{sys.executable}
import json, os, sys
args = sys.argv[1:]
with open(os.environ["STUB_LOG"], "a", encoding="utf-8") as f:
    f.write(json.dumps(["bq", *args]) + "\\n")
if "--row_access_policies" in args:
    print(os.environ.get("STUB_BQ_RAPS", '[{{"rowAccessPolicyReference": {{"policyId": "user_self_access"}}, "grantees": ["allAuthenticatedUsers"]}}]'))
    sys.exit(0)
print(os.environ.get("STUB_BQ_SHOW", '{{"labels": {{"appid": "portfolio-copilot"}}}}'))
"""
    curl_stub = f"""#!{sys.executable}
import json, os, stat, sys
args = sys.argv[1:]
cfg_mode = None
cfg_has_bearer = False
if "-K" in args:
    cfg_path = args[args.index("-K") + 1]
    st = os.stat(cfg_path)
    cfg_mode = stat.S_IMODE(st.st_mode)
    cfg_has_bearer = "Authorization: Bearer stub-token" in open(cfg_path, encoding="utf-8").read()
with open(os.environ["STUB_LOG"], "a", encoding="utf-8") as f:
    f.write(json.dumps(["curl", *args, f"__cfg_mode={{cfg_mode}}", f"__cfg_bearer={{cfg_has_bearer}}"]) + "\\n")
if "-o" in args:
    out_path = args[args.index("-o") + 1]
    with open(out_path, "w", encoding="utf-8") as out_f:
        out_f.write(os.environ["STUB_CURL_BODY"])
sys.stdout.write("200")
"""
    for name, body in (("gcloud", gcloud_stub), ("bq", bq_stub), ("curl", curl_stub)):
        path = bin_dir / name
        path.write_text(body, encoding="utf-8")
        path.chmod(0o755)
    return bin_dir, log_path


class EnsureLabelsValidationTest(unittest.TestCase):
    def test_rejects_malformed_identifiers_without_calling_tools(self) -> None:
        cases = [
            ("bad region host injection", [PROJECT_ID, "attacker.example#"], {}),
            ("bad region userinfo", [PROJECT_ID, "x@attacker.example#"], {}),
            ("bad project id", ["bad/project", "us-central1"], {}),
            ("bad engine id", [PROJECT_ID, "us-central1"], {"GEAP_AGENT_ENGINE_ID": "123?foo=bar"}),
            ("bad model armor id", [PROJECT_ID, "us-central1"], {"MODEL_ARMOR_TEMPLATE_ID": "../other"}),
        ]
        for label, args, extra_env in cases:
            with self.subTest(label=label), tempfile.TemporaryDirectory() as tmp:
                bin_dir, log_path = make_stub_bin(Path(tmp))
                env = {
                    "PATH": f"{bin_dir}:{os.environ['PATH']}",
                    "HOME": tmp,
                    "STUB_LOG": str(log_path),
                    "STUB_CURL_BODY": "{}",
                    **extra_env,
                }
                res = subprocess.run(
                    ["bash", str(SCRIPTS_DIR / "ensure_labels.sh"), "--check", *args],
                    env=env,
                    capture_output=True,
                    text=True,
                    check=False,
                )
                self.assertNotEqual(res.returncode, 0, f"{label}: expected failure")
                self.assertFalse(log_path.exists(), f"{label}: expected no external calls")

    def test_does_not_patch_on_invalid_json_or_non_matching_prefix(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            bin_dir, log_path = make_stub_bin(Path(tmp))
            env = {
                "PATH": f"{bin_dir}:{os.environ['PATH']}",
                "HOME": tmp,
                "STUB_LOG": str(log_path),
                "STUB_CURL_BODY": "<html>proxy error</html>",
                "GEAP_AGENT_ENGINE_ID": "123456",
            }
            res = subprocess.run(
                ["bash", str(SCRIPTS_DIR / "ensure_labels.sh"), PROJECT_ID, "us-central1"],
                env=env,
                capture_output=True,
                text=True,
                check=False,
            )
            self.assertNotEqual(res.returncode, 0)
            calls = [json.loads(line) for line in log_path.read_text(encoding="utf-8").splitlines() if line]
            curl_calls = [c for c in calls if c[0] == "curl"]
            self.assertTrue(curl_calls)
            for c in curl_calls:
                self.assertIn("-K", c, "curl must pass auth via -K config file")
                self.assertIn("__cfg_mode=384", c, "curl auth config must be mode 0600")
                self.assertIn("__cfg_bearer=True", c)
                self.assertFalse(any("stub-token" in arg for arg in c), f"token leaked in argv: {c}")
            patches = [c for c in curl_calls if "PATCH" in c]
            self.assertEqual(patches, [], "must never PATCH when REST response is invalid JSON")
            ap_calls = [c for c in calls if c[:3] == ["gcloud", "agent-identity", "auth-providers"]]
            self.assertEqual(ap_calls, [], "must exclude AuthProvider while labels are not persisted")
            self.assertIn("Agent Identity auth providers", res.stdout)

    def test_no_shell_script_passes_bearer_token_in_curl_header_arg(self) -> None:
        pattern = re.compile(r"""-H\s+["']Authorization:\s*Bearer""")
        for script in sorted(SCRIPTS_DIR.glob("*.sh")):
            text = script.read_text(encoding="utf-8")
            self.assertIsNone(pattern.search(text), f"{script.name} passes bearer token via curl -H argv")

    def test_flags_and_removes_legacy_app_label_while_keeping_appid(self) -> None:
        legacy = json.dumps({"labels": {"app": "portfolio-copilot", "appid": "portfolio-copilot", "env": "prod"}, "metadata": {"labels": {"app": "portfolio-copilot", "appid": "portfolio-copilot"}}, "displayName": "portfolio-copilot-state"})
        with tempfile.TemporaryDirectory() as tmp:
            bin_dir, log_path = make_stub_bin(Path(tmp))
            env = {
                "PATH": f"{bin_dir}:{os.environ['PATH']}",
                "HOME": tmp,
                "STUB_LOG": str(log_path),
                "STUB_GCLOUD_DESCRIBE": legacy,
                "STUB_BQ_SHOW": legacy,
                "STUB_CURL_BODY": legacy,
                "GEAP_AGENT_ENGINE_ID": "123456",
            }
            chk = subprocess.run(
                ["bash", str(SCRIPTS_DIR / "ensure_labels.sh"), "--check", PROJECT_ID, "us-central1"],
                env=env,
                capture_output=True,
                text=True,
                check=False,
            )
            self.assertNotEqual(chk.returncode, 0, f"expected --check failure on legacy app label: {chk.stdout}")
            self.assertIn("unexpected app", chk.stdout)

            log_path.unlink(missing_ok=True)
            app = subprocess.run(
                ["bash", str(SCRIPTS_DIR / "ensure_labels.sh"), PROJECT_ID, "us-central1"],
                env=env,
                capture_output=True,
                text=True,
                check=False,
            )
            self.assertEqual(app.returncode, 0, f"apply failed: {app.stdout}\n{app.stderr}")
            calls = [json.loads(line) for line in log_path.read_text(encoding="utf-8").splitlines() if line]
            gcloud_updates = [c for c in calls if c[0] == "gcloud" and "update" in c]
            self.assertTrue(gcloud_updates)
            for c in gcloud_updates:
                self.assertIn("--remove-labels=app", c)
                self.assertFalse(any("app=portfolio-copilot" in arg for arg in c), f"unexpected app= in {c}")
            bq_updates = [c for c in calls if c[:2] == ["bq", "update"]]
            self.assertEqual(len(bq_updates), 2)
            for c in bq_updates:
                self.assertIn("--clear_label=app", c)
                self.assertIn("--set_label=appid:portfolio-copilot", c)
                self.assertFalse(any("app:portfolio-copilot" in arg for arg in c), f"unexpected app: in {c}")
            patches = [c for c in calls if c[0] == "curl" and "PATCH" in c]
            self.assertEqual(len(patches), 2)
            for c in patches:
                body = json.loads(c[c.index("-d") + 1])
                self.assertEqual(body["labels"], {"appid": "portfolio-copilot", "env": "prod"})


class CloudBuildMcpConfigTest(unittest.TestCase):
    def test_bash_steps_have_no_unquoted_cloudbuild_substitutions(self) -> None:
        text = CLOUDBUILD_MCP.read_text(encoding="utf-8")
        # Extract the Step 1 and Step 4 bash scripts (lines under args after '-c').
        step1_match = re.search(r"entrypoint: 'bash'.*?args:\n\s+- '-c'\n\s+- '(.*?)'", text, re.S)
        self.assertIsNotNone(step1_match)
        step4_match = re.search(r"args:\n\s+- '-c'\n\s+- \|\n(.*?)\n\nimages:", text, re.S)
        self.assertIsNotNone(step4_match)

        for name, script in (("step1", step1_match.group(1)), ("step4", step4_match.group(1))):
            with self.subTest(step=name):
                # Reject any single-dollar Cloud Build substitution like ${_FOO} or ${PROJECT_ID}.
                bare = re.findall(r"(?<!\$)\$\{[^}]+\}", script)
                self.assertEqual(bare, [], f"{name} contains raw Cloud Build substitution: {bare}")
                rendered = "\n".join(line[8:] if line.startswith("        ") else line for line in script.splitlines())
                rendered = rendered.replace("$$", "$")
                chk = subprocess.run(["bash", "-n"], input=rendered, text=True, capture_output=True, check=False)
                self.assertEqual(chk.returncode, 0, f"{name} bash -n failed: {chk.stderr}")

        self.assertIn("--concurrency=10", text)
        self.assertIn("--memory=1Gi", text)
        self.assertIn("--clear-secrets", text)
        self.assertIn("advisory mode requires _SEC_EDGAR_USER_AGENT", text)
        self.assertIn("BROKER_KMS_KEY_NAME=", text)
        self.assertNotIn("--max=1", text)

    def _render_step4(self, path: Path) -> str:
        text = path.read_text(encoding="utf-8")
        m = re.search(r"args:\n\s+- '-c'\n\s+- \|\n(.*?)\n\nimages:", text, re.S)
        self.assertIsNotNone(m)
        rendered = "\n".join(line[8:] if line.startswith("        ") else line for line in m.group(1).splitlines())
        return rendered.replace("$$", "$")

    def test_mcp_step4_advisory_spending_and_kms_describe_errors(self) -> None:
        script = self._render_step4(CLOUDBUILD_MCP)
        base = {
            "PROJECT_ID": PROJECT_ID,
            "REGION": "us-central1",
            "AR_REPO": "portfolio-copilot",
            "COMMIT_SHA": "abc1234",
            "OBO_ALLOWED_CLIENT_IDS": "client-1.apps.googleusercontent.com",
            "BIGQUERY_DATASET": "portfolio_copilot",
            "SEC_EDGAR_USER_AGENT": "PortfolioCopilot, Inc. ops@example.com",
        }
        with tempfile.TemporaryDirectory() as tmp:
            bin_dir, log_path = make_stub_bin(Path(tmp))
            env = {"PATH": f"{bin_dir}:{os.environ['PATH']}", "HOME": tmp, "STUB_LOG": str(log_path), **base}

            # Advisory with KMS present: includes --memory=1Gi, BROKER_KMS_KEY_NAME, and SEC_EDGAR_USER_AGENT.
            adv = subprocess.run(
                ["bash", "-c", script],
                env={**env, "MCP_MODE": "advisory", "SERVICE": "portfolio-copilot-advisory-mcp", "COMPONENT": "advisory-mcp", "ALLOW_HEADLESS_IAM_CALLERS": "true", "MOUNT_REVIEWER_SECRET": "true"},
                capture_output=True, text=True, check=False,
            )
            self.assertEqual(adv.returncode, 0, adv.stderr)
            calls = [json.loads(line) for line in log_path.read_text(encoding="utf-8").splitlines() if line]
            deploy = [c for c in calls if c[:3] == ["gcloud", "run", "deploy"]][-1]
            self.assertIn("--memory=1Gi", deploy)
            env_arg = next(a for a in deploy if a.startswith("--set-env-vars="))
            self.assertIn("BROKER_KMS_KEY_NAME=projects/example-project/locations/us-central1/keyRings/portfolio-copilot/cryptoKeys/user-broker-credentials", env_arg)
            self.assertIn("SEC_EDGAR_USER_AGENT=PortfolioCopilot, Inc. ops@example.com", env_arg)

            # Advisory with KMS NOT_FOUND: warns and deploys without BROKER_KMS_KEY_NAME.
            log_path.unlink()
            nf = subprocess.run(
                ["bash", "-c", script],
                env={**env, "MCP_MODE": "advisory", "SERVICE": "portfolio-copilot-advisory-mcp", "COMPONENT": "advisory-mcp", "ALLOW_HEADLESS_IAM_CALLERS": "true", "MOUNT_REVIEWER_SECRET": "true", "STUB_KMS_DESCRIBE_RC": "1", "STUB_KMS_DESCRIBE_ERR": "ERROR: NOT_FOUND\n"},
                capture_output=True, text=True, check=False,
            )
            self.assertEqual(nf.returncode, 0, nf.stderr)
            calls = [json.loads(line) for line in log_path.read_text(encoding="utf-8").splitlines() if line]
            deploy = [c for c in calls if c[:3] == ["gcloud", "run", "deploy"]][-1]
            self.assertNotIn("BROKER_KMS_KEY_NAME=", next(a for a in deploy if a.startswith("--set-env-vars=")))

            # Advisory with KMS PERMISSION_DENIED: fails the build closed.
            pd = subprocess.run(
                ["bash", "-c", script],
                env={**env, "MCP_MODE": "advisory", "SERVICE": "portfolio-copilot-advisory-mcp", "COMPONENT": "advisory-mcp", "ALLOW_HEADLESS_IAM_CALLERS": "true", "MOUNT_REVIEWER_SECRET": "true", "STUB_KMS_DESCRIBE_RC": "1", "STUB_KMS_DESCRIBE_ERR": "ERROR: PERMISSION_DENIED\n"},
                capture_output=True, text=True, check=False,
            )
            self.assertNotEqual(pd.returncode, 0)
            self.assertIn("PERMISSION_DENIED", pd.stderr)

            # Spending mode omits both BROKER_KMS_KEY_NAME and SEC_EDGAR_USER_AGENT even when supplied.
            log_path.unlink()
            sp = subprocess.run(
                ["bash", "-c", script],
                env={**env, "MCP_MODE": "spending", "SERVICE": "portfolio-copilot-spending-mcp", "SERVICE_ACCOUNT": f"portfolio-copilot-spending-sa@{PROJECT_ID}.iam.gserviceaccount.com", "COMPONENT": "spending-mcp", "ALLOW_HEADLESS_IAM_CALLERS": "false", "MOUNT_REVIEWER_SECRET": "false"},
                capture_output=True, text=True, check=False,
            )
            self.assertEqual(sp.returncode, 0, sp.stderr)
            calls = [json.loads(line) for line in log_path.read_text(encoding="utf-8").splitlines() if line]
            deploy = [c for c in calls if c[:3] == ["gcloud", "run", "deploy"]][-1]
            self.assertNotIn("--memory=1Gi", deploy)
            env_arg = next(a for a in deploy if a.startswith("--set-env-vars="))
            self.assertNotIn("BROKER_KMS_KEY_NAME=", env_arg)
            self.assertNotIn("SEC_EDGAR_USER_AGENT=", env_arg)

    def test_frontend_cloudbuild_no_raw_substitutions_no_argv_bearer_and_kms_denied_fails(self) -> None:
        text = CLOUDBUILD_FRONTEND.read_text(encoding="utf-8")
        self.assertNotIn("Authorization: Bearer ${", text)
        self.assertNotIn('-H "Authorization: Bearer', text)
        step1_match = re.search(r"entrypoint: 'bash'.*?args:\n\s+- '-c'\n\s+- '(.*?)'", text, re.S)
        self.assertIsNotNone(step1_match)
        step4_match = re.search(r"args:\n\s+- '-c'\n\s+- \|\n(.*?)\n\nimages:", text, re.S)
        self.assertIsNotNone(step4_match)
        for name, script in (("step1", step1_match.group(1)), ("step4", step4_match.group(1))):
            bare = re.findall(r"(?<!\$)\$\{[^}]+\}", script)
            self.assertEqual(bare, [], f"frontend {name} contains raw Cloud Build substitution: {bare}")
        rendered = self._render_step4(CLOUDBUILD_FRONTEND)
        chk = subprocess.run(["bash", "-n"], input=rendered, text=True, capture_output=True, check=False)
        self.assertEqual(chk.returncode, 0, f"frontend step4 bash -n failed: {chk.stderr}")

        with tempfile.TemporaryDirectory() as tmp:
            bin_dir, log_path = make_stub_bin(Path(tmp))
            env = {
                "PATH": f"{bin_dir}:{os.environ['PATH']}",
                "HOME": tmp,
                "STUB_LOG": str(log_path),
                "PROJECT_ID": PROJECT_ID,
                "REGION": "us-central1",
                "AR_REPO": "portfolio-copilot",
                "SERVICE": "portfolio-copilot-frontend",
                "COMMIT_SHA": "abc1234",
                "AGENT_SERVICE": "portfolio-copilot-agent",
                "REVIEWER_SERVICE": "portfolio-copilot-reviewer-agent",
                "AGENT_IAP_AUDIENCE": "aud-1",
                "DOCUMENT_AI_PROCESSOR_ID": "none",
                "DOCUMENT_AI_LOCATION": "us",
                "SEC_EDGAR_USER_AGENT": "PortfolioCopilot ops@example.com",
            }
            # Reject delimiter smuggling via non-SEC_EDGAR variable.
            smuggle = subprocess.run(["bash", "-c", rendered], env={**env, "AGENT_IAP_AUDIENCE": "ok|REQUIRE_IAP=false"}, capture_output=True, text=True, check=False)
            self.assertNotEqual(smuggle.returncode, 0)
            # Fail closed on KMS PERMISSION_DENIED.
            pd = subprocess.run(["bash", "-c", rendered], env={**env, "STUB_KMS_DESCRIBE_RC": "1", "STUB_KMS_DESCRIBE_ERR": "ERROR: PERMISSION_DENIED\n"}, capture_output=True, text=True, check=False)
            self.assertNotEqual(pd.returncode, 0)
            self.assertIn("PERMISSION_DENIED", pd.stderr)


class DeployMcpScriptTest(unittest.TestCase):
    def test_requires_obo_allowed_client_ids(self) -> None:
        for mode in ("advisory", "spending"):
            with self.subTest(mode=mode), tempfile.TemporaryDirectory() as tmp:
                bin_dir, log_path = make_stub_bin(Path(tmp))
                env = {"PATH": f"{bin_dir}:{os.environ['PATH']}", "HOME": tmp, "STUB_LOG": str(log_path)}
                res = subprocess.run(
                    ["bash", str(SCRIPTS_DIR / "deploy_mcp.sh"), PROJECT_ID, "us-central1", mode],
                    env=env,
                    capture_output=True,
                    text=True,
                    check=False,
                )
                self.assertNotEqual(res.returncode, 0)
                self.assertIn("OBO_ALLOWED_CLIENT_IDS", res.stderr)
                self.assertFalse(log_path.exists())

    def test_advisory_requires_sec_edgar_user_agent_and_spending_omits_it(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            bin_dir, log_path = make_stub_bin(Path(tmp))
            base_env = {
                "PATH": f"{bin_dir}:{os.environ['PATH']}",
                "HOME": tmp,
                "STUB_LOG": str(log_path),
                "STUB_BQ_SHOW": json.dumps({"etag": "etag-1", "access": []}),
                "OBO_ALLOWED_CLIENT_IDS": "client-1.apps.googleusercontent.com",
            }
            missing = subprocess.run(
                ["bash", str(SCRIPTS_DIR / "deploy_mcp.sh"), PROJECT_ID, "us-central1", "advisory"],
                env=base_env,
                capture_output=True,
                text=True,
                check=False,
            )
            self.assertNotEqual(missing.returncode, 0)
            self.assertIn("SEC_EDGAR_USER_AGENT", missing.stderr)
            self.assertFalse(log_path.exists())

            ok_adv = subprocess.run(
                ["bash", str(SCRIPTS_DIR / "deploy_mcp.sh"), PROJECT_ID, "us-central1", "advisory"],
                env={**base_env, "SEC_EDGAR_USER_AGENT": "PortfolioCopilot ops@example.com"},
                capture_output=True,
                text=True,
                check=False,
            )
            self.assertEqual(ok_adv.returncode, 0, f"advisory deploy_mcp.sh failed: {ok_adv.stderr}")
            calls = [json.loads(line) for line in log_path.read_text(encoding="utf-8").splitlines() if line]
            submit = [c for c in calls if c[:3] == ["gcloud", "builds", "submit"]]
            self.assertEqual(len(submit), 1)
            subs = next(arg for arg in submit[0] if arg.startswith("--substitutions="))
            self.assertIn("_SEC_EDGAR_USER_AGENT=PortfolioCopilot ops@example.com", subs)

            log_path.unlink()
            ok_spend = subprocess.run(
                ["bash", str(SCRIPTS_DIR / "deploy_mcp.sh"), PROJECT_ID, "us-central1", "spending"],
                env=base_env,
                capture_output=True,
                text=True,
                check=False,
            )
            self.assertEqual(ok_spend.returncode, 0, f"spending deploy_mcp.sh failed: {ok_spend.stderr}")
            calls = [json.loads(line) for line in log_path.read_text(encoding="utf-8").splitlines() if line]
            submit = [c for c in calls if c[:3] == ["gcloud", "builds", "submit"]]
            subs = next(arg for arg in submit[0] if arg.startswith("--substitutions="))
            self.assertIn("_SEC_EDGAR_USER_AGENT=|", subs)

            # Reject delimiter and control characters in SEC_EDGAR_USER_AGENT.
            for bad_ua in ("App|evil=1", "App\nevil", "App\revil", "App\tevil"):
                log_path.unlink() if log_path.exists() else None
                bad = subprocess.run(
                    ["bash", str(SCRIPTS_DIR / "deploy_mcp.sh"), PROJECT_ID, "us-central1", "advisory"],
                    env={**base_env, "SEC_EDGAR_USER_AGENT": bad_ua},
                    capture_output=True, text=True, check=False,
                )
                self.assertNotEqual(bad.returncode, 0, f"expected rejection for {bad_ua!r}")
                self.assertFalse(log_path.exists())


class DeployFrontendScriptTest(unittest.TestCase):
    def test_make_and_script_preserve_special_chars_without_execution_and_reject_delimiters(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            bin_dir, log_path = make_stub_bin(Path(tmp))
            marker = Path(tmp) / "pwned"
            tricky_ua = f'Acme, "Co." $(touch {marker}) $(shell touch {marker}) `touch {marker}` ops@example.com'
            env = {
                "PATH": f"{bin_dir}:{os.environ['PATH']}",
                "HOME": tmp,
                "STUB_LOG": str(log_path),
                "GOOGLE_CLOUD_PROJECT": PROJECT_ID,
                "GOOGLE_CLOUD_LOCATION": "us-central1",
                "DOCUMENT_AI_PROCESSOR_ID": "none",
                "AGENT_IAP_AUDIENCE": "aud-1",
                "SEC_EDGAR_USER_AGENT": tricky_ua,
            }
            res = subprocess.run(
                ["make", "-C", str(REPO_ROOT / "frontend"), "deploy"],
                env=env, capture_output=True, text=True, check=False,
            )
            self.assertEqual(res.returncode, 0, f"make deploy failed: {res.stderr}")
            self.assertFalse(marker.exists(), "SEC_EDGAR_USER_AGENT was executed by Make or shell")
            calls = [json.loads(line) for line in log_path.read_text(encoding="utf-8").splitlines() if line]
            submit = [c for c in calls if c[:3] == ["gcloud", "builds", "submit"]]
            self.assertEqual(len(submit), 1)
            subs = next(arg for arg in submit[0] if arg.startswith("--substitutions="))
            self.assertIn(f"_SEC_EDGAR_USER_AGENT={tricky_ua}", subs)

            for bad_ua in ("App|_SERVICE=evil", "App\nevil", "App\revil", "App\x07evil"):
                log_path.unlink() if log_path.exists() else None
                bad = subprocess.run(
                    ["bash", str(SCRIPTS_DIR / "deploy_frontend.sh"), PROJECT_ID, "us-central1"],
                    env={**env, "SEC_EDGAR_USER_AGENT": bad_ua},
                    capture_output=True, text=True, check=False,
                )
                self.assertNotEqual(bad.returncode, 0, f"expected rejection for {bad_ua!r}")
                self.assertFalse(log_path.exists())


class SetupKmsScriptTest(unittest.TestCase):
    def test_grants_encrypt_decrypt_to_frontend_and_decrypt_only_to_advisory(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            bin_dir, log_path = make_stub_bin(Path(tmp))
            env = {"PATH": f"{bin_dir}:{os.environ['PATH']}", "HOME": tmp, "STUB_LOG": str(log_path)}
            res = subprocess.run(
                ["bash", str(SCRIPTS_DIR / "setup_kms.sh"), PROJECT_ID, "us-central1"],
                env=env,
                capture_output=True,
                text=True,
                check=False,
            )
            self.assertEqual(res.returncode, 0, f"setup_kms.sh failed: {res.stderr}")
            calls = [json.loads(line) for line in log_path.read_text(encoding="utf-8").splitlines() if line]
            bindings = [c for c in calls if c[:4] == ["gcloud", "kms", "keys", "add-iam-policy-binding"]]
            self.assertEqual(len(bindings), 2)
            for binding in bindings:
                self.assertIn("--condition=None", binding)
            by_member = {
                next(a.split("=", 1)[1] for a in c if a.startswith("--member=")): next(a.split("=", 1)[1] for a in c if a.startswith("--role="))
                for c in bindings
            }
            self.assertEqual(
                by_member,
                {
                    f"serviceAccount:portfolio-copilot-frontend-sa@{PROJECT_ID}.iam.gserviceaccount.com": "roles/cloudkms.cryptoKeyEncrypterDecrypter",
                    f"serviceAccount:portfolio-copilot-advisory-sa@{PROJECT_ID}.iam.gserviceaccount.com": "roles/cloudkms.cryptoKeyDecrypter",
                },
            )
            for label, args, extra in (
                ("bad project", ["bad/proj", "us-central1"], {}),
                ("bad region", [PROJECT_ID, "us central"], {}),
                ("bad keyring", [PROJECT_ID, "us-central1"], {"BROKER_KMS_KEYRING": "bad/ring"}),
            ):
                log_path.unlink() if log_path.exists() else None
                bad = subprocess.run(
                    ["bash", str(SCRIPTS_DIR / "setup_kms.sh"), *args],
                    env={**env, **extra}, capture_output=True, text=True, check=False,
                )
                self.assertNotEqual(bad.returncode, 0, f"expected failure for {label}")
                self.assertFalse(log_path.exists())


class CloudBuildTriggersScriptTest(unittest.TestCase):
    def test_requires_obo_and_sec_edgar_and_defines_split_mcp_triggers(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            bin_dir, log_path = make_stub_bin(Path(tmp))
            env = {"PATH": f"{bin_dir}:{os.environ['PATH']}", "HOME": tmp, "STUB_LOG": str(log_path)}
            res = subprocess.run(
                ["bash", str(SCRIPTS_DIR / "setup_cloudbuild_triggers.sh"), PROJECT_ID, "us-central1"],
                env=env,
                capture_output=True,
                text=True,
                check=False,
            )
            self.assertNotEqual(res.returncode, 0)
            self.assertIn("OBO_ALLOWED_CLIENT_IDS", res.stderr)
            self.assertFalse(log_path.exists())

            res_edgar = subprocess.run(
                ["bash", str(SCRIPTS_DIR / "setup_cloudbuild_triggers.sh"), PROJECT_ID, "us-central1"],
                env={**env, "OBO_ALLOWED_CLIENT_IDS": "client-1.apps.googleusercontent.com"},
                capture_output=True,
                text=True,
                check=False,
            )
            self.assertNotEqual(res_edgar.returncode, 0)
            self.assertIn("SEC_EDGAR_USER_AGENT", res_edgar.stderr)
            self.assertFalse(log_path.exists())

            for label, extra in (
                ("bad ar_repo", {"AR_REPO": "bad|repo"}),
                ("pipe in ua", {"SEC_EDGAR_USER_AGENT": "App|_SERVICE=evil"}),
                ("newline in ua", {"SEC_EDGAR_USER_AGENT": "App\nevil"}),
                ("tab in ua", {"SEC_EDGAR_USER_AGENT": "App\tevil"}),
            ):
                log_path.unlink() if log_path.exists() else None
                bad = subprocess.run(
                    ["bash", str(SCRIPTS_DIR / "setup_cloudbuild_triggers.sh"), PROJECT_ID, "us-central1"],
                    env={**env, "OBO_ALLOWED_CLIENT_IDS": "client-1.apps.googleusercontent.com", "SEC_EDGAR_USER_AGENT": "App ops@example.com", **extra},
                    capture_output=True, text=True, check=False,
                )
                self.assertNotEqual(bad.returncode, 0, f"expected failure for {label}")
                self.assertFalse(log_path.exists())

            log_path.unlink() if log_path.exists() else None
            ok = subprocess.run(
                ["bash", str(SCRIPTS_DIR / "setup_cloudbuild_triggers.sh"), PROJECT_ID, "us-central1"],
                env={**env, "OBO_ALLOWED_CLIENT_IDS": "client-1.apps.googleusercontent.com", "SEC_EDGAR_USER_AGENT": "App ops@example.com"},
                capture_output=True, text=True, check=False,
            )
            self.assertEqual(ok.returncode, 0, ok.stderr)
            calls = [json.loads(line) for line in log_path.read_text(encoding="utf-8").splitlines() if line]
            kms_viewer = [c for c in calls if c[:4] == ["gcloud", "kms", "keys", "add-iam-policy-binding"] and "--role=roles/cloudkms.viewer" in c]
            self.assertEqual(len(kms_viewer), 1)
            self.assertIn("--condition=None", kms_viewer[0])
            self.assertIn("--member=serviceAccount:123456789012@cloudbuild.gserviceaccount.com", kms_viewer[0])
            sm_viewer = [c for c in calls if c[:3] == ["gcloud", "secrets", "add-iam-policy-binding"] and "--role=roles/secretmanager.viewer" in c]
            self.assertEqual(len(sm_viewer), 1)
            self.assertIn("--condition=None", sm_viewer[0])

        text = (SCRIPTS_DIR / "setup_cloudbuild_triggers.sh").read_text(encoding="utf-8")
        self.assertIn('["advisory-mcp"]', text)
        self.assertIn('["spending-mcp"]', text)
        self.assertNotIn('["mcp"]', text)
        self.assertIn("_COMMIT_SHA=\\$SHORT_SHA", text)
        self.assertIn("_OBO_ALLOWED_CLIENT_IDS=${OBO_ALLOWED_CLIENT_IDS}", text)
        self.assertIn("_OBO_ALLOWED_CLIENT_IDS=${SPENDING_OBO_ALLOWED_CLIENT_IDS}", text)
        self.assertIn("_ALLOW_HEADLESS_IAM_CALLERS=false", text)
        self.assertIn("_MOUNT_REVIEWER_SECRET=false", text)
        self.assertIn("_SEC_EDGAR_USER_AGENT=${SEC_EDGAR_USER_AGENT}", text)
        self.assertIn('["copilot"]="^|^_REGION=${REGION}|_AR_REPO=${AR_REPO}"', text)
        self.assertIn('["reviewer"]="^|^_REGION=${REGION}|_AR_REPO=${AR_REPO}"', text)

        bindings_text = (SCRIPTS_DIR / "setup_copilot_bindings.sh").read_text(encoding="utf-8")
        self.assertIn("--role=\"roles/cloudkms.cryptoKeyDecrypter\"", bindings_text)
        self.assertIn("--condition=None", bindings_text)
        self.assertNotIn("spending-sa@${PROJECT_ID}.iam.gserviceaccount.com\"\n      --role=\"roles/cloudkms", bindings_text)


if __name__ == "__main__":
    unittest.main()
