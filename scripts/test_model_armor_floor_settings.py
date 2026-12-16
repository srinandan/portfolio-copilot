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

"""Unit tests for scripts/model_armor_floor_settings.py."""

import unittest
from unittest import mock

from _model_armor_test_helpers import load_model_armor_module


class BuildFloorSettingPayloadTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.mod = load_model_armor_module("model_armor_floor_settings")

    def test_default_is_inspect_and_block(self):
        payload = self.mod.build_floor_setting_payload()
        for key in ("aiPlatformFloorSetting", "googleMcpServerFloorSetting"):
            self.assertEqual(payload[key].get("inspectAndBlock"), True)
            self.assertNotIn("inspectOnly", payload[key])

    def test_inspect_only_case_insensitive(self):
        payload = self.mod.build_floor_setting_payload(enforcement_mode="inspect_only")
        for key in ("aiPlatformFloorSetting", "googleMcpServerFloorSetting"):
            self.assertEqual(payload[key].get("inspectOnly"), True)
            self.assertNotIn("inspectAndBlock", payload[key])

    def test_inspect_and_block_emits_oneof_field(self):
        payload = self.mod.build_floor_setting_payload(enforcement_mode="INSPECT_AND_BLOCK")
        for key in ("aiPlatformFloorSetting", "googleMcpServerFloorSetting"):
            self.assertEqual(payload[key].get("inspectAndBlock"), True)
            self.assertNotIn("inspectOnly", payload[key])

    def test_invalid_enforcement_mode_raises_value_error(self):
        for bad_mode in ("", "BLOCK", "INSPECT_BLOCK", "unknown"):
            with self.subTest(bad_mode=bad_mode):
                with self.assertRaises(ValueError):
                    self.mod.build_floor_setting_payload(enforcement_mode=bad_mode)

    def test_cli_defaults_to_inspect_and_block(self):
        with mock.patch.object(self.mod, "update_floor_setting", return_value={}) as update_mock:
            rc = self.mod.main(["--project=example-project"])
        self.assertEqual(rc, 0)
        self.assertEqual(update_mock.call_args.kwargs["enforcement_mode"], "INSPECT_AND_BLOCK")

    def test_cli_accepts_inspect_only_override(self):
        with mock.patch.object(self.mod, "update_floor_setting", return_value={}) as update_mock:
            rc = self.mod.main(["--project=example-project", "--mode=INSPECT_ONLY"])
        self.assertEqual(rc, 0)
        self.assertEqual(update_mock.call_args.kwargs["enforcement_mode"], "INSPECT_ONLY")

    def test_get_auth_headers_sets_user_project_when_provided(self):
        fake_creds = mock.Mock(valid=True, token="tok-123")
        with mock.patch.object(self.mod.google.auth, "default", return_value=(fake_creds, None), create=True):
            headers = self.mod.get_auth_headers("example-project")
        self.assertEqual(headers["Authorization"], "Bearer tok-123")
        self.assertEqual(headers["X-Goog-User-Project"], "example-project")

    def test_get_auth_headers_omits_user_project_when_unset(self):
        fake_creds = mock.Mock(valid=True, token="tok-123")
        with (
            mock.patch.object(self.mod.google.auth, "default", return_value=(fake_creds, None), create=True),
            mock.patch.dict("os.environ", {}, clear=True),
        ):
            headers = self.mod.get_auth_headers()
        self.assertNotIn("X-Goog-User-Project", headers)


if __name__ == "__main__":
    unittest.main()
