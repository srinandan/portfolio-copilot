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

"""Unit tests for scripts/setup_model_armor_templates.py."""

import contextlib
import importlib.util
import io
import pathlib
import sys
import types
import unittest
from unittest import mock


def _load_module():
    script_path = pathlib.Path(__file__).resolve().parent / "setup_model_armor_templates.py"
    stubs = {}
    if "google.auth" not in sys.modules:
        google_mod = types.ModuleType("google")
        auth_mod = types.ModuleType("google.auth")
        transport_mod = types.ModuleType("google.auth.transport")
        requests_mod = types.ModuleType("google.auth.transport.requests")
        requests_mod.Request = object
        auth_mod.transport = transport_mod
        google_mod.auth = auth_mod
        stubs.update(
            {
                "google": google_mod,
                "google.auth": auth_mod,
                "google.auth.transport": transport_mod,
                "google.auth.transport.requests": requests_mod,
            }
        )
    if "httpx" not in sys.modules:
        stubs["httpx"] = types.ModuleType("httpx")

    with mock.patch.dict(sys.modules, stubs):
        spec = importlib.util.spec_from_file_location("setup_model_armor_templates", script_path)
        assert spec is not None and spec.loader is not None
        mod = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(mod)
        return mod


EXPECTED_INFO_TYPES = [
    "GCP_API_KEY",
    "GCP_CREDENTIALS",
    "AUTH_TOKEN",
    "JSON_WEB_TOKEN",
    "AWS_CREDENTIALS",
    "US_SOCIAL_SECURITY_NUMBER",
    "CREDIT_CARD_NUMBER",
    "US_BANK_ROUTING_MICR",
    "IBAN_CODE",
    "US_INDIVIDUAL_TAXPAYER_IDENTIFICATION_NUMBER",
]

EXPECTED_TEMPLATE_METADATA = {
    "logTemplateOperations": True,
    "logSanitizeOperations": True,
    "multiLanguageDetection": {"enableMultiLanguageDetection": True},
}


class SetupModelArmorTemplatesTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.mod = _load_module()

    def test_single_default_template_id(self):
        self.assertEqual(self.mod.DEFAULT_TEMPLATE_ID, "portfolio-copilot")
        self.assertFalse(hasattr(self.mod, "DEFAULT_PROMPT_TEMPLATE_ID"))
        self.assertFalse(hasattr(self.mod, "DEFAULT_RESPONSE_TEMPLATE_ID"))

    def test_docstring_reflects_single_byo_template(self):
        doc = self.mod.__doc__ or ""
        self.assertIn("portfolio-copilot", doc)
        self.assertIn("MODEL_ARMOR_TEMPLATE_ID", doc)
        self.assertIn("MODEL_ARMOR_ENABLED", doc)
        self.assertNotIn("MODEL_ARMOR_PLUGIN_ENABLED", doc)
        self.assertNotIn("MODEL_ARMOR_PROMPT_TEMPLATE_ID", doc)
        self.assertNotIn("MODEL_ARMOR_RESPONSE_TEMPLATE_ID", doc)
        self.assertNotIn("NOT repeated", doc)

    def test_default_info_types_union_of_secrets_and_financial_pii(self):
        self.assertEqual(self.mod.DEFAULT_INFO_TYPES, EXPECTED_INFO_TYPES)
        cfg = self.mod.build_dlp_inspect_config()
        self.assertEqual([item["name"] for item in cfg["infoTypes"]], EXPECTED_INFO_TYPES)
        self.assertEqual(cfg["minLikelihood"], "POSSIBLE")
        self.assertIs(cfg["includeQuote"], False)

    def test_build_filter_config(self):
        inspect_name = "projects/example-project/locations/us-central1/inspectTemplates/portfolio-copilot-pii"
        cfg = self.mod.build_filter_config(inspect_name)
        self.assertEqual(
            cfg["raiSettings"]["raiFilters"],
            [
                {"filterType": "HATE_SPEECH", "confidenceLevel": "HIGH"},
                {"filterType": "DANGEROUS", "confidenceLevel": "HIGH"},
                {"filterType": "SEXUALLY_EXPLICIT", "confidenceLevel": "HIGH"},
                {"filterType": "HARASSMENT", "confidenceLevel": "HIGH"},
            ],
        )
        self.assertEqual(
            cfg["piAndJailbreakFilterSettings"],
            {"filterEnforcement": "ENABLED", "confidenceLevel": "MEDIUM_AND_ABOVE"},
        )
        self.assertEqual(cfg["maliciousUriFilterSettings"], {"filterEnforcement": "ENABLED"})
        self.assertEqual(cfg["sdpSettings"], {"advancedConfig": {"inspectTemplate": inspect_name}})

    def test_create_template_post_includes_metadata_and_labels(self):
        inspect_name = "projects/example-project/locations/us-central1/inspectTemplates/portfolio-copilot-pii"
        filter_config = self.mod.build_filter_config(inspect_name)
        fake_resp = mock.Mock()
        fake_resp.json.return_value = {"name": "projects/example-project/locations/us-central1/templates/portfolio-copilot"}
        fake_client = mock.MagicMock()
        fake_client.post.return_value = fake_resp
        fake_client.__enter__.return_value = fake_client

        with (
            mock.patch.object(self.mod, "get_auth_headers", return_value={"Authorization": "Bearer test"}),
            mock.patch.object(self.mod, "get_template", return_value={}),
            mock.patch.object(self.mod, "httpx") as httpx_mock,
        ):
            httpx_mock.Client.return_value = fake_client
            result = self.mod.create_or_update_template(
                "example-project", "us-central1", "portfolio-copilot", filter_config
            )

        self.assertEqual(
            result["name"],
            "projects/example-project/locations/us-central1/templates/portfolio-copilot",
        )
        fake_client.post.assert_called_once()
        fake_client.patch.assert_not_called()
        call_kwargs = fake_client.post.call_args.kwargs
        self.assertEqual(call_kwargs["params"], {"templateId": "portfolio-copilot"})
        self.assertEqual(call_kwargs["json"]["filterConfig"], filter_config)
        self.assertEqual(call_kwargs["json"]["templateMetadata"], EXPECTED_TEMPLATE_METADATA)
        self.assertEqual(call_kwargs["json"]["labels"], {"app": "portfolio-copilot", "appid": "portfolio-copilot"})
        fake_resp.raise_for_status.assert_called_once()

    def test_update_template_patch_includes_template_metadata_in_update_mask(self):
        inspect_name = "projects/example-project/locations/us-central1/inspectTemplates/portfolio-copilot-pii"
        filter_config = self.mod.build_filter_config(inspect_name)
        fake_resp = mock.Mock()
        fake_resp.json.return_value = {"name": "projects/example-project/locations/us-central1/templates/portfolio-copilot"}
        fake_client = mock.MagicMock()
        fake_client.patch.return_value = fake_resp
        fake_client.__enter__.return_value = fake_client

        with (
            mock.patch.object(self.mod, "get_auth_headers", return_value={"Authorization": "Bearer test"}),
            mock.patch.object(self.mod, "get_template", return_value={"name": "existing"}),
            mock.patch.object(self.mod, "httpx") as httpx_mock,
        ):
            httpx_mock.Client.return_value = fake_client
            self.mod.create_or_update_template(
                "example-project", "us-central1", "portfolio-copilot", filter_config
            )

        fake_client.patch.assert_called_once()
        fake_client.post.assert_not_called()
        call_kwargs = fake_client.patch.call_args.kwargs
        self.assertEqual(call_kwargs["params"], {"updateMask": "filterConfig,templateMetadata,labels"})
        self.assertEqual(call_kwargs["json"]["filterConfig"], filter_config)
        self.assertEqual(call_kwargs["json"]["templateMetadata"], EXPECTED_TEMPLATE_METADATA)
        self.assertEqual(call_kwargs["json"]["labels"], {"app": "portfolio-copilot", "appid": "portfolio-copilot"})
        fake_resp.raise_for_status.assert_called_once()

    def test_cli_defaults_to_single_portfolio_copilot_template(self):
        inspect_name = "projects/example-project/locations/us-central1/inspectTemplates/portfolio-copilot-pii"
        out = io.StringIO()
        with (
            mock.patch.object(
                self.mod, "create_or_update_dlp_inspect_template", return_value={"name": inspect_name}
            ) as dlp_mock,
            mock.patch.object(self.mod, "create_or_update_template", return_value={"name": "ok"}) as tpl_mock,
            contextlib.redirect_stdout(out),
        ):
            rc = self.mod.main(["--project=example-project"])

        self.assertEqual(rc, 0)
        dlp_mock.assert_called_once_with(
            "example-project",
            "us-central1",
            "portfolio-copilot-pii",
            info_types=EXPECTED_INFO_TYPES,
            min_likelihood="POSSIBLE",
        )
        tpl_mock.assert_called_once()
        self.assertEqual(tpl_mock.call_args.args[:3], ("example-project", "us-central1", "portfolio-copilot"))
        self.assertIn("MODEL_ARMOR_TEMPLATE_ID=portfolio-copilot", out.getvalue())

    def test_cli_accepts_template_id_override(self):
        inspect_name = "projects/example-project/locations/us-east1/inspectTemplates/portfolio-copilot-pii"
        out = io.StringIO()
        with (
            mock.patch.object(self.mod, "create_or_update_dlp_inspect_template", return_value={"name": inspect_name}),
            mock.patch.object(self.mod, "create_or_update_template", return_value={"name": "ok"}) as tpl_mock,
            contextlib.redirect_stdout(out),
        ):
            rc = self.mod.main(["--project=example-project", "--location=us-east1", "--template-id=custom-ma"])

        self.assertEqual(rc, 0)
        tpl_mock.assert_called_once()
        self.assertEqual(tpl_mock.call_args.args[:3], ("example-project", "us-east1", "custom-ma"))
        self.assertIn("MODEL_ARMOR_TEMPLATE_ID=custom-ma", out.getvalue())

    def test_cli_describe_reads_single_template_without_mutating(self):
        out = io.StringIO()
        with (
            mock.patch.object(self.mod, "get_dlp_inspect_template", return_value={"name": "dlp"}) as get_dlp,
            mock.patch.object(self.mod, "get_template", return_value={"name": "ma"}) as get_tpl,
            mock.patch.object(self.mod, "create_or_update_dlp_inspect_template") as set_dlp,
            mock.patch.object(self.mod, "create_or_update_template") as set_tpl,
            contextlib.redirect_stdout(out),
        ):
            rc = self.mod.main(["--project=example-project", "--describe"])

        self.assertEqual(rc, 0)
        get_dlp.assert_called_once_with("example-project", "us-central1", "portfolio-copilot-pii")
        get_tpl.assert_called_once_with("example-project", "us-central1", "portfolio-copilot")
        set_dlp.assert_not_called()
        set_tpl.assert_not_called()

    def test_cli_rejects_legacy_prompt_and_response_flags(self):
        for flag in ("--prompt-template-id=foo", "--response-template-id=bar"):
            with self.subTest(flag=flag):
                with contextlib.redirect_stderr(io.StringIO()):
                    with self.assertRaises(SystemExit) as ctx:
                        self.mod.main(["--project=example-project", flag])
                self.assertEqual(ctx.exception.code, 2)


if __name__ == "__main__":
    unittest.main()
