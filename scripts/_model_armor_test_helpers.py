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

"""Shared loader helper for offline Model Armor script unit tests."""

import importlib.util
import pathlib
import sys
import types
from unittest import mock


def load_model_armor_module(module_name: str) -> types.ModuleType:
    """Loads scripts/<module_name>.py with minimal stubs for optional HTTP/auth deps."""
    script_path = pathlib.Path(__file__).resolve().parent / f"{module_name}.py"
    stubs: dict[str, types.ModuleType] = {}
    if "google.auth" not in sys.modules:
        google_mod = types.ModuleType("google")
        auth_mod = types.ModuleType("google.auth")
        transport_mod = types.ModuleType("google.auth.transport")
        requests_mod = types.ModuleType("google.auth.transport.requests")
        requests_mod.Request = object  # type: ignore[attr-defined]
        auth_mod.transport = transport_mod  # type: ignore[attr-defined]
        google_mod.auth = auth_mod  # type: ignore[attr-defined]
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
        spec = importlib.util.spec_from_file_location(module_name, script_path)
        assert spec is not None and spec.loader is not None
        mod = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(mod)
        return mod
