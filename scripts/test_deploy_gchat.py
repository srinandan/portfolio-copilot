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

"""Unit tests for scripts/deploy_gchat.sh guardrails, IAM, IAP, and rendering."""

import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import unittest

REPO_ROOT = Path(__file__).resolve().parent.parent
SCRIPT = REPO_ROOT / "scripts" / "deploy_gchat.sh"
PROJECT_ID = "example-project"
REGION = "us-central1"
ADAPTER_CLIENT_ID = "999999999999999999999"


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

if args[:2] == ["auth", "print-access-token"]:
    print("stub-token")
elif args[:3] == ["iam", "service-accounts", "describe"]:
    if "--format=value(oauth2ClientId)" in args:
        print("{ADAPTER_CLIENT_ID}")
    elif os.environ.get("STUB_SA_EXISTS", "true") != "true":
        sys.exit(1)
elif args[:4] == ["beta", "iap", "settings", "get"]:
    print(os.environ.get("STUB_IAP_SETTINGS", '{{}}'))
elif args[:3] == ["run", "services", "describe"]:
    svc = args[3]
    fmt = next((a for a in args if a.startswith("--format=")), "")
    if "iap-enabled" in fmt:
        print("true")
    elif svc == "portfolio-copilot-agent":
        print("https://copilot.example.invalid")
    elif svc == "portfolio-copilot-gchat":
        print(os.environ.get("STUB_GCHAT_URL", "https://gchat.example.invalid"))
elif args[:3] == ["run", "services", "replace"]:
    shutil.copyfile(args[3], os.environ["STUB_RENDERED"])
elif args[:3] == ["run", "services", "get-iam-policy"]:
    print('{{"bindings": [], "etag": "abc"}}')
elif args[:2] == ["workspace-add-ons", "get-authorization"]:
    print("service-12345@gcp-sa-gsuiteaddons.iam.gserviceaccount.com")
"""

    curl_stub = f"""#!{sys.executable}
import json, os, stat, sys
args = sys.argv[1:]
cfg_mode = None
cfg_has_bearer = False
body = None
if "-K" in args:
    cfg = args[args.index("-K") + 1]
    cfg_mode = stat.S_IMODE(os.stat(cfg).st_mode)
    cfg_has_bearer = "Authorization: Bearer stub-token" in open(cfg, encoding="utf-8").read()
if "--data-binary" in args:
    data_arg = args[args.index("--data-binary") + 1]
    if data_arg.startswith("@"):
        body = json.loads(open(data_arg[1:], encoding="utf-8").read())
with open(os.environ["STUB_LOG"], "a", encoding="utf-8") as fh:
    fh.write(json.dumps({{"cmd": "curl", "args": args, "cfg_mode": cfg_mode, "cfg_has_bearer": cfg_has_bearer, "body": body}}) + "\\n")
"""

    for name, body in (("gcloud", gcloud_stub), ("curl", curl_stub)):
        path = bin_dir / name
        path.write_text(body, encoding="utf-8")
        path.chmod(0o755)
    return bin_dir, log_path, rendered_path


class DeployGchatScriptTests(unittest.TestCase):
    def _run(
        self,
        extra_env: dict[str, str],
        *,
        iap_settings: dict | None = None,
    ) -> tuple[subprocess.CompletedProcess[str], list, str]:
        with tempfile.TemporaryDirectory() as td:
            tmp = Path(td)
            bin_dir, log_path, rendered_path = _make_stub_bin(tmp)
            env = {
                "PATH": f"{bin_dir}:{os.environ.get('PATH', '')}",
                "HOME": str(tmp),
                "STUB_LOG": str(log_path),
                "STUB_RENDERED": str(rendered_path),
                "STUB_IAP_SETTINGS": json.dumps(
                    iap_settings
                    if iap_settings is not None
                    else {"accessSettings": {"oauthSettings": {"programmaticClients": [ADAPTER_CLIENT_ID]}}}
                ),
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

    def test_refuses_sa_jwt_with_simulator_by_default(self) -> None:
        proc, calls, _ = self._run(
            {
                "GCHAT_USER_ASSERTION_MODE": "sa_jwt",
                "GCHAT_ALLOW_SA_JWT_WITH_CLOUD_RUN_IAM": "true",
                "GCHAT_SIMULATOR_SA": f"sim@{PROJECT_ID}.iam.gserviceaccount.com",
            }
        )
        self.assertNotEqual(proc.returncode, 0)
        self.assertIn("GCHAT_ALLOW_SIMULATOR_WITH_SA_JWT", proc.stderr)
        self.assertEqual(calls, [])

    def test_refuses_sa_jwt_with_cloud_run_iam_by_default(self) -> None:
        proc, calls, _ = self._run(
            {
                "GCHAT_USER_ASSERTION_MODE": "sa_jwt",
            }
        )
        self.assertNotEqual(proc.returncode, 0)
        self.assertIn("GCHAT_ALLOW_SA_JWT_WITH_CLOUD_RUN_IAM", proc.stderr)
        self.assertEqual(calls, [])

    def test_renders_otel_and_sa_jwt_env_vars_and_grants_iam(self) -> None:
        proc, calls, rendered = self._run(
            {
                "GCHAT_USER_ASSERTION_MODE": "sa_jwt",
                "GCHAT_ALLOW_SA_JWT_WITH_CLOUD_RUN_IAM": "true",
                "GCHAT_AUTH_CONTINUE_URI": "https://copilot.example.invalid/v1/auth/callback",
                "GCHAT_WELCOME_MESSAGE": 'Hello "investor"',
            }
        )
        self.assertEqual(proc.returncode, 0, msg=proc.stderr)
        self.assertIn("appid: portfolio-copilot", rendered)
        self.assertNotRegex(rendered, r"(?m)^\s+app:")

        env_vars = _parse_env_vars(rendered)
        self.assertEqual(env_vars["OTEL_MODE"], "otlp")
        self.assertEqual(env_vars["OTEL_EXPORTER_OTLP_ENDPOINT"], "https://telemetry.googleapis.com")
        self.assertEqual(env_vars["OTEL_SERVICE_NAME"], "portfolio-copilot-gchat")
        self.assertEqual(env_vars["GOOGLE_CLOUD_PROJECT"], PROJECT_ID)
        self.assertEqual(env_vars["GOOGLE_CLOUD_LOCATION"], REGION)
        self.assertEqual(env_vars["GCHAT_ALLOW_SHARED_SA_3LO"], "false")
        self.assertEqual(env_vars["GCHAT_USER_ASSERTION_MODE"], "sa_jwt")
        self.assertEqual(env_vars["GCHAT_ALLOW_SA_JWT_WITH_CLOUD_RUN_IAM"], "true")
        self.assertEqual(env_vars["GCHAT_AUTH_CONTINUE_URI"], "https://copilot.example.invalid/v1/auth/callback")
        self.assertEqual(env_vars["GCHAT_WELCOME_MESSAGE"], 'Hello "investor"')

        gcloud_calls = [c for c in calls if isinstance(c, list)]
        granted_roles = {
            next(a.split("=", 1)[1] for a in c if a.startswith("--role="))
            for c in gcloud_calls
            if c[1:4] == ["projects", "add-iam-policy-binding", PROJECT_ID]
        }
        self.assertEqual(
            granted_roles,
            {
                "roles/telemetry.writer",
                "roles/logging.logWriter",
                "roles/serviceusage.serviceUsageConsumer",
            },
        )
        sa_email = f"portfolio-copilot-gchat-sa@{PROJECT_ID}.iam.gserviceaccount.com"
        self.assertTrue(
            any(
                c[1:4] == ["iam", "service-accounts", "add-iam-policy-binding"]
                and sa_email in c
                and f"--member=serviceAccount:{sa_email}" in c
                and "--role=roles/iam.serviceAccountTokenCreator" in c
                for c in gcloud_calls
            ),
            msg=f"expected self serviceAccountTokenCreator binding in {gcloud_calls}",
        )
        for c in gcloud_calls:
            if c[1:3] == ["workspace-add-ons", "get-authorization"]:
                self.assertIn("--quiet", c)

    def test_skips_iap_settings_set_when_adapter_client_already_registered(self) -> None:
        proc, calls, _ = self._run(
            {},
            iap_settings={
                "accessSettings": {
                    "oauthSettings": {
                        "clientId": "custom-client.apps.googleusercontent.com",
                        "clientSecretSha256": "deadbeef",
                        "programmaticClients": ["111", ADAPTER_CLIENT_ID],
                    }
                }
            },
        )
        self.assertEqual(proc.returncode, 0, msg=proc.stderr)
        self.assertFalse(any(isinstance(c, list) and c[1:5] == ["beta", "iap", "settings", "set"] for c in calls))
        self.assertFalse(any(isinstance(c, dict) and c.get("cmd") == "curl" for c in calls))

    def test_patches_programmatic_clients_without_clobbering_custom_oauth(self) -> None:
        proc, calls, _ = self._run(
            {},
            iap_settings={
                "accessSettings": {
                    "oauthSettings": {
                        "clientId": "custom-client.apps.googleusercontent.com",
                        "clientSecretSha256": "deadbeef",
                        "programmaticClients": ["111"],
                    }
                }
            },
        )
        self.assertEqual(proc.returncode, 0, msg=proc.stderr)
        self.assertFalse(any(isinstance(c, list) and c[1:5] == ["beta", "iap", "settings", "set"] for c in calls))
        curl_calls = [c for c in calls if isinstance(c, dict) and c.get("cmd") == "curl"]
        self.assertEqual(len(curl_calls), 1)
        patch = curl_calls[0]
        self.assertEqual(patch["cfg_mode"], 0o600)
        self.assertTrue(patch["cfg_has_bearer"])
        self.assertIn("PATCH", patch["args"])
        self.assertIn(
            f"https://iap.googleapis.com/v1/projects/{PROJECT_ID}/iap_web/cloud_run-{REGION}/services/portfolio-copilot-agent:iapSettings?updateMask=accessSettings.oauthSettings.programmaticClients",
            patch["args"],
        )
        self.assertEqual(
            patch["body"],
            {"accessSettings": {"oauthSettings": {"programmaticClients": ["111", ADAPTER_CLIENT_ID]}}},
        )


if __name__ == "__main__":
    unittest.main()
