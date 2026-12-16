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

import importlib.util
import pathlib
import sys
import types
import unittest
from unittest import mock


def _load_module():
    script_path = pathlib.Path(__file__).resolve().parent / "model_armor_floor_settings.py"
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
        spec = importlib.util.spec_from_file_location("model_armor_floor_settings", script_path)
        assert spec is not None and spec.loader is not None
        mod = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(mod)
        return mod


class BuildFloorSettingPayloadTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.mod = _load_module()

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


if __name__ == "__main__":
    unittest.main()
