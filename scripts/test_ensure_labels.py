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
    print('{{"labels": {{}}}}')
    sys.exit(0)
"""
    bq_stub = f"""#!{sys.executable}
import sys
print('{{"labels": {{"app": "portfolio-copilot", "appid": "portfolio-copilot"}}}}')
"""
    curl_stub = f"""#!{sys.executable}
import json, os, sys
args = sys.argv[1:]
with open(os.environ["STUB_LOG"], "a", encoding="utf-8") as f:
    f.write(json.dumps(["curl", *args]) + "\\n")
if "-o" in args:
    out_path = args[args.index("-o") + 1]
    Path_ = open(out_path, "w", encoding="utf-8")
    Path_.write(os.environ["STUB_CURL_BODY"])
    Path_.close()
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
            ("bad auth provider path", [PROJECT_ID, "us-central1"], {"MCP_AUTH_PROVIDER": "projects/other/locations/us/authProviders/x"}),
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
                "MCP_AUTH_PROVIDER": "shared-google-3lo",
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
            patches = [c for c in calls if c[0] == "curl" and "PATCH" in c]
            self.assertEqual(patches, [], "must never PATCH when REST response is invalid JSON")
            ap_updates = [c for c in calls if c[:4] == ["gcloud", "agent-identity", "auth-providers", "update"]]
            self.assertEqual(ap_updates, [], "must not update AuthProvider lacking portfolio-copilot prefix")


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


if __name__ == "__main__":
    unittest.main()
