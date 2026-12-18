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

"""Unit tests for scripts/deploy_copilot_agent.sh assertion config and rendering."""

import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import unittest

REPO_ROOT = Path(__file__).resolve().parent.parent
SCRIPT = REPO_ROOT / "scripts" / "deploy_copilot_agent.sh"
PROJECT_ID = "example-project"
PROJECT_NUMBER = "123456789012"
REGION = "us-central1"


def _parse_env_vars(yaml_text: str) -> dict[str, str]:
    """Extract env name/value pairs from a rendered Knative Service YAML."""
    pairs = re.findall(
        r"-\s+name:\s+([A-Z0-9_]+)\n\s+value:\s+(.+)",
        yaml_text,
    )
    out: dict[str, str] = {}
    for name, raw_val in pairs:
        out[name] = json.loads(raw_val) if raw_val.startswith('"') else raw_val
    return out


def _make_stub_bin(tmp_dir: Path) -> tuple[Path, Path, Path]:
    bin_dir = tmp_dir / "bin"
    bin_dir.mkdir(exist_ok=True)
    log_path = tmp_dir / "calls.jsonl"
    rendered_path = tmp_dir / "rendered.yaml"

    gcloud_stub = f"""#!{sys.executable}
import json, os, shutil, sys
args = sys.argv[1:]
with open(os.environ["STUB_LOG"], "a", encoding="utf-8") as fh:
    fh.write(json.dumps(["gcloud", *args]) + "\\n")

if args[:2] == ["projects", "describe"]:
    print("{PROJECT_NUMBER}")
elif args[:4] == ["beta", "run", "services", "replace"]:
    shutil.copyfile(args[4], os.environ["STUB_RENDERED"])
elif args[:3] == ["run", "services", "describe"]:
    print("https://copilot.example.invalid")
"""
    path = bin_dir / "gcloud"
    path.write_text(gcloud_stub, encoding="utf-8")
    path.chmod(0o755)
    return bin_dir, log_path, rendered_path


class DeployCopilotAgentScriptTests(unittest.TestCase):
    def _run(self, extra_env: dict[str, str]) -> tuple[subprocess.CompletedProcess[str], list, str]:
        with tempfile.TemporaryDirectory() as td:
            tmp = Path(td)
            bin_dir, log_path, rendered_path = _make_stub_bin(tmp)
            env = {
                "PATH": f"{bin_dir}:{os.environ.get('PATH', '')}",
                "HOME": str(tmp),
                "GEAP_AGENT_ENGINE_ID": "987654321",
                "STUB_LOG": str(log_path),
                "STUB_RENDERED": str(rendered_path),
            }
            env.update(extra_env)
            proc = subprocess.run(
                ["bash", str(SCRIPT), PROJECT_ID, REGION],
                cwd=REPO_ROOT,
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
            rendered = rendered_path.read_text(encoding="utf-8") if rendered_path.exists() else ""
            return proc, calls, rendered

    def test_rejects_trusted_assertion_callers_combined_with_legacy_subjects(self) -> None:
        proc, calls, _ = self._run(
            {
                "OBO_TRUSTED_ASSERTION_CALLERS": json.dumps(
                    [{"subject": f"frontend@{PROJECT_ID}.iam.gserviceaccount.com", "mode": "iap", "audience": "aud"}]
                ),
                "OBO_TRUSTED_ASSERTION_SUBJECTS": f"frontend@{PROJECT_ID}.iam.gserviceaccount.com",
                "OBO_USER_ASSERTION_JWT_AUDIENCE": "aud",
            }
        )
        self.assertNotEqual(proc.returncode, 0)
        self.assertIn("cannot be combined", proc.stderr)
        self.assertEqual(calls, [])

    def test_rejects_invalid_json_in_trusted_assertion_callers(self) -> None:
        proc, calls, _ = self._run({"OBO_TRUSTED_ASSERTION_CALLERS": '{"not": "a list"}'})
        self.assertNotEqual(proc.returncode, 0)
        self.assertIn("non-empty JSON array", proc.stderr)
        self.assertEqual(calls, [])

    def test_rejects_callback_only_without_trusted_caller(self) -> None:
        proc, calls, _ = self._run(
            {
                "OBO_USER_ASSERTION_ENABLED": "false",
                "OBO_DIRECT_CALLER_CALLBACK_ONLY": "true",
            }
        )
        self.assertNotEqual(proc.returncode, 0)
        self.assertIn("OBO_DIRECT_CALLER_CALLBACK_ONLY=true requires", proc.stderr)
        self.assertEqual(calls, [])

    def test_renders_trusted_assertion_callers_without_auto_wiring_legacy_pair(self) -> None:
        callers = [
            {
                "subject": f"portfolio-copilot-frontend-sa@{PROJECT_ID}.iam.gserviceaccount.com",
                "mode": "iap",
                "audience": f"/projects/{PROJECT_NUMBER}/locations/{REGION}/services/portfolio-copilot-frontend",
            },
            {
                "subject": f"portfolio-copilot-gchat-sa@{PROJECT_ID}.iam.gserviceaccount.com",
                "mode": "sa_jwt",
                "audience": "https://copilot.example.invalid",
                "max_ttl": "5m",
            },
        ]
        pretty_callers = json.dumps(callers, indent=2)
        proc, _, rendered = self._run(
            {
                "PUBLIC_BASE_URL": "https://copilot.example.invalid",
                "OBO_TRUSTED_ASSERTION_CALLERS": pretty_callers,
                "OBO_ALLOWED_CONTINUE_URIS": "https://copilot.example.invalid/v1/auth/callback",
                "OBO_DIRECT_CALLER_CALLBACK_ONLY": "true",
            }
        )
        self.assertEqual(proc.returncode, 0, msg=proc.stderr)
        self.assertIn("appid: portfolio-copilot", rendered)
        self.assertNotRegex(rendered, r"(?m)^\s+app:")
        self.assertIn("subPath: $(SESSION_DIR)", rendered)

        env_vars = _parse_env_vars(rendered)
        self.assertEqual(json.loads(env_vars["OBO_TRUSTED_ASSERTION_CALLERS"]), callers)
        self.assertEqual(env_vars["OBO_TRUSTED_ASSERTION_SUBJECTS"], "")
        self.assertEqual(env_vars["OBO_USER_ASSERTION_JWT_AUDIENCE"], "")
        self.assertEqual(env_vars["OBO_USER_ASSERTION_MODE"], "")
        self.assertEqual(env_vars["OBO_ALLOWED_CONTINUE_URIS"], "https://copilot.example.invalid/v1/auth/callback")
        self.assertEqual(env_vars["OBO_DIRECT_CALLER_CALLBACK_ONLY"], "true")
        self.assertEqual(env_vars["PUBLIC_BASE_URL"], "https://copilot.example.invalid")

    def test_auto_wires_legacy_frontend_subject_when_callers_unset(self) -> None:
        proc, _, rendered = self._run({})
        self.assertEqual(proc.returncode, 0, msg=proc.stderr)
        env_vars = _parse_env_vars(rendered)
        self.assertEqual(
            env_vars["OBO_TRUSTED_ASSERTION_SUBJECTS"],
            f"portfolio-copilot-frontend-sa@{PROJECT_ID}.iam.gserviceaccount.com",
        )
        self.assertEqual(
            env_vars["OBO_USER_ASSERTION_JWT_AUDIENCE"],
            f"/projects/{PROJECT_NUMBER}/locations/{REGION}/services/portfolio-copilot-frontend",
        )
        self.assertEqual(env_vars["OBO_USER_ASSERTION_MODE"], "iap")
        self.assertEqual(env_vars["OBO_TRUSTED_ASSERTION_CALLERS"], "")
        self.assertEqual(env_vars["OBO_DIRECT_CALLER_CALLBACK_ONLY"], "false")


if __name__ == "__main__":
    unittest.main()
