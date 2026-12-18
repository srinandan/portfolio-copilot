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
        self.assertIn("--clear-secrets", text)
        self.assertIn("advisory mode requires _SEC_EDGAR_USER_AGENT", text)
        self.assertIn("BROKER_KMS_KEY_NAME=", text)
        self.assertNotIn("--max=1", text)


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


if __name__ == "__main__":
    unittest.main()
