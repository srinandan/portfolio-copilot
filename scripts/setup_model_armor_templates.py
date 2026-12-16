#!/usr/bin/env python3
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

"""Google Cloud Model Armor Template Manager for Portfolio Copilot.

Provisions the self-contained **layer 2** template (`portfolio-copilot`) of the
two-layer Model Armor design. Portfolio Copilot owns this template independently
(BYO) and does not depend on `agent-harness`'s test template:

* **Layer 1 — floor settings** (`model_armor_floor_settings.py`, ADR-0025):
  the project-wide backstop covering Responsible AI, prompt-injection &
  jailbreak, malicious-URI, and basic SDP.
* **Layer 2 — this template** (per-request runtime screening):
  a single regional template (`portfolio-copilot` by default) combining
  floor-conforming RAI (`HIGH`), prompt-injection & jailbreak
  (`MEDIUM_AND_ABOVE`), and malicious-URI (`ENABLED`) filters with **advanced
  SDP** referencing a Cloud DLP (Sensitive Data Protection) inspect template
  covering both cloud secrets/credentials and financial PII, plus operation and
  sanitize audit logging and multi-language detection (`templateMetadata`).

This script provisions two resources, in order:
  1. a regional Cloud DLP inspect template (the infoType list), then
  2. the single regional Model Armor template whose `sdpSettings` references
     that inspect template via `advancedConfig`.

The agent runtime guardrail is enabled by default (`MODEL_ARMOR_ENABLED=true`;
set `MODEL_ARMOR_ENABLED=false` to disable):

    export MODEL_ARMOR_LOCATION=<location>
    export MODEL_ARMOR_TEMPLATE_ID=portfolio-copilot

Both the Model Armor template and the DLP inspect template are regional and
must share `<location>`; the runtime talks to ``modelarmor.{location}.rep.googleapis.com``.
"""

from __future__ import annotations

import argparse
import copy
import json
import os
import sys
from typing import Any, Dict, List, Optional

import google.auth
import httpx
from google.auth.transport.requests import Request

DEFAULT_LOCATION = "us-central1"
DEFAULT_TEMPLATE_ID = "portfolio-copilot"
DEFAULT_DLP_INSPECT_TEMPLATE_ID = "portfolio-copilot-pii"

# Union of cloud secrets/credentials and financial PII the layer-2 template
# inspects for. Tunable via --info-types.
DEFAULT_INFO_TYPES = [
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
DEFAULT_MIN_LIKELIHOOD = "POSSIBLE"

DEFAULT_TEMPLATE_METADATA: Dict[str, Any] = {
    "logTemplateOperations": True,
    "logSanitizeOperations": True,
    "multiLanguageDetection": {"enableMultiLanguageDetection": True},
}


def _model_armor_base_url(location: str) -> str:
    return f"https://modelarmor.{location}.rep.googleapis.com/v1"


def _dlp_base_url() -> str:
    # DLP is a global host with the location carried in the resource path.
    return "https://dlp.googleapis.com/v2"


def get_auth_headers(project_id: Optional[str] = None) -> Dict[str, str]:
    """Generates bearer authorization headers from Application Default Credentials."""
    creds, _ = google.auth.default(scopes=["https://www.googleapis.com/auth/cloud-platform"])
    if not creds.valid:
        creds.refresh(Request())
    headers = {
        "Authorization": f"Bearer {creds.token}",
        "Content-Type": "application/json",
        "Accept": "application/json",
    }
    proj = project_id or get_default_project()
    if proj:
        headers["X-Goog-User-Project"] = proj
    return headers


def get_default_project() -> str:
    """Resolves default GCP project from environment or ADC."""
    project = os.environ.get("GOOGLE_CLOUD_PROJECT") or os.environ.get("PROJECT_ID")
    if project:
        return project
    try:
        _, creds_project = google.auth.default()
        if creds_project:
            return creds_project
    except Exception:
        pass
    return ""


# --- Cloud DLP inspect template (the infoType list) --------------------------


def build_dlp_inspect_config(
    info_types: Optional[List[str]] = None,
    min_likelihood: str = DEFAULT_MIN_LIKELIHOOD,
) -> Dict[str, Any]:
    """Builds the DLP inspectConfig declaring which infoTypes to detect."""
    types = info_types or DEFAULT_INFO_TYPES
    return {
        "infoTypes": [{"name": t} for t in types],
        "minLikelihood": min_likelihood.upper(),
        # Never echo the matched value back in findings — we only need the hit.
        "includeQuote": False,
    }


def dlp_inspect_template_name(project_id: str, location: str, template_id: str) -> str:
    return f"projects/{project_id}/locations/{location}/inspectTemplates/{template_id}"


def get_dlp_inspect_template(project_id: str, location: str, template_id: str, timeout: float = 30.0) -> Dict[str, Any]:
    """Fetches a DLP inspect template, or ``{}`` if it does not exist."""
    name = dlp_inspect_template_name(project_id, location, template_id)
    url = f"{_dlp_base_url()}/{name}"
    with httpx.Client(timeout=timeout) as client:
        resp = client.get(url, headers=get_auth_headers(project_id))
        if resp.status_code == 404:
            return {}
        resp.raise_for_status()
        return resp.json()


def create_or_update_dlp_inspect_template(
    project_id: str,
    location: str,
    template_id: str,
    info_types: Optional[List[str]] = None,
    min_likelihood: str = DEFAULT_MIN_LIKELIHOOD,
    timeout: float = 30.0,
) -> Dict[str, Any]:
    """Creates the DLP inspect template, or updates its inspectConfig if present.

    Returns the template resource (its ``name`` is what the Model Armor template
    references via ``sdpSettings.advancedConfig.inspectTemplate``).
    """
    headers = get_auth_headers(project_id)
    parent = f"projects/{project_id}/locations/{location}"
    inspect_config = build_dlp_inspect_config(info_types=info_types, min_likelihood=min_likelihood)
    existing = get_dlp_inspect_template(project_id, location, template_id, timeout=timeout)
    with httpx.Client(timeout=timeout) as client:
        if existing:
            url = f"{_dlp_base_url()}/{dlp_inspect_template_name(project_id, location, template_id)}"
            body = {"inspectTemplate": {"inspectConfig": inspect_config}, "updateMask": "inspectConfig"}
            resp = client.patch(url, headers=headers, json=body)
        else:
            url = f"{_dlp_base_url()}/{parent}/inspectTemplates"
            body = {
                "templateId": template_id,
                "inspectTemplate": {
                    "displayName": "Portfolio Copilot secrets and financial PII",
                    "inspectConfig": inspect_config,
                },
            }
            resp = client.post(url, headers=headers, json=body)
        resp.raise_for_status()
        return resp.json()


# --- Model Armor template (references the DLP inspect template) --------------


def build_filter_config(
    inspect_template_name: str,
    rai_confidence: str = "HIGH",
    pi_confidence: str = "MEDIUM_AND_ABOVE",
) -> Dict[str, Any]:
    """Builds the Model Armor template filter config.

    Combines advanced SDP (referencing the DLP inspect template) with floor-conforming
    RAI, PI/jailbreak, and malicious URI filters. Model Armor validates that template
    filter settings conform to (match or exceed) active floor settings.
    """
    return {
        "raiSettings": {
            "raiFilters": [
                {"filterType": "HATE_SPEECH", "confidenceLevel": rai_confidence.upper()},
                {"filterType": "DANGEROUS", "confidenceLevel": rai_confidence.upper()},
                {"filterType": "SEXUALLY_EXPLICIT", "confidenceLevel": rai_confidence.upper()},
                {"filterType": "HARASSMENT", "confidenceLevel": rai_confidence.upper()},
            ]
        },
        "sdpSettings": {
            "advancedConfig": {
                "inspectTemplate": inspect_template_name,
            }
        },
        "piAndJailbreakFilterSettings": {
            "filterEnforcement": "ENABLED",
            "confidenceLevel": pi_confidence.upper(),
        },
        "maliciousUriFilterSettings": {
            "filterEnforcement": "ENABLED",
        },
    }


def get_template(project_id: str, location: str, template_id: str, timeout: float = 30.0) -> Dict[str, Any]:
    """Fetches a Model Armor template, or ``{}`` if it does not exist."""
    name = f"projects/{project_id}/locations/{location}/templates/{template_id}"
    url = f"{_model_armor_base_url(location)}/{name}"
    with httpx.Client(timeout=timeout) as client:
        resp = client.get(url, headers=get_auth_headers(project_id))
        if resp.status_code == 404:
            return {}
        resp.raise_for_status()
        return resp.json()


def create_or_update_template(
    project_id: str,
    location: str,
    template_id: str,
    filter_config: Dict[str, Any],
    timeout: float = 30.0,
) -> Dict[str, Any]:
    """Creates the Model Armor template, or updates its config, metadata, and labels if present."""
    headers = get_auth_headers(project_id)
    parent = f"projects/{project_id}/locations/{location}"
    name = f"{parent}/templates/{template_id}"
    payload = {
        "filterConfig": filter_config,
        "templateMetadata": copy.deepcopy(DEFAULT_TEMPLATE_METADATA),
        "labels": {"app": "portfolio-copilot", "appid": "portfolio-copilot"},
    }

    existing = get_template(project_id, location, template_id, timeout=timeout)
    with httpx.Client(timeout=timeout) as client:
        if existing:
            url = f"{_model_armor_base_url(location)}/{name}"
            resp = client.patch(
                url,
                headers=headers,
                params={"updateMask": "filterConfig,templateMetadata,labels"},
                json=payload,
            )
        else:
            url = f"{_model_armor_base_url(location)}/{parent}/templates"
            resp = client.post(url, headers=headers, params={"templateId": template_id}, json=payload)
        resp.raise_for_status()
        return resp.json()


def main(argv: Optional[list[str]] = None) -> int:
    parser = argparse.ArgumentParser(
        description="Create or inspect the Portfolio Copilot Google Cloud Model Armor template (advanced SDP)."
    )
    parser.add_argument("--project", "-p", default="", help="GCP Project ID. Defaults to GOOGLE_CLOUD_PROJECT/ADC.")
    parser.add_argument("--location", "-l", default=DEFAULT_LOCATION, help=f"Region (default: {DEFAULT_LOCATION}).")
    parser.add_argument(
        "--template-id",
        default=DEFAULT_TEMPLATE_ID,
        help=f"Model Armor template id (default: {DEFAULT_TEMPLATE_ID}).",
    )
    parser.add_argument(
        "--dlp-inspect-template-id", default=DEFAULT_DLP_INSPECT_TEMPLATE_ID, help="DLP inspect template id."
    )
    parser.add_argument(
        "--info-types",
        default=",".join(DEFAULT_INFO_TYPES),
        help="Comma-separated DLP infoTypes for the inspect template.",
    )
    parser.add_argument(
        "--min-likelihood",
        choices=["VERY_UNLIKELY", "UNLIKELY", "POSSIBLE", "LIKELY", "VERY_LIKELY"],
        default=DEFAULT_MIN_LIKELIHOOD,
        help=f"Minimum DLP match likelihood (default: {DEFAULT_MIN_LIKELIHOOD}).",
    )
    parser.add_argument("--describe", action="store_true", help="Describe templates without modifying them.")

    args = parser.parse_args(argv)
    project_id = args.project or get_default_project()
    if not project_id:
        print("Error: Project ID must be specified via --project or GOOGLE_CLOUD_PROJECT.", file=sys.stderr)
        return 1

    info_types = [t.strip() for t in args.info_types.split(",") if t.strip()]
    try:
        if args.describe:
            print(f"--- DLP inspect template: {args.dlp_inspect_template_id} ---")
            dlp = get_dlp_inspect_template(project_id, args.location, args.dlp_inspect_template_id)
            print(json.dumps(dlp, indent=2) if dlp else "(not found)")
            print(f"--- Model Armor template: {args.template_id} ---")
            template = get_template(project_id, args.location, args.template_id)
            print(json.dumps(template, indent=2) if template else "(not found)")
            return 0

        # 1. Provision the DLP inspect template (the infoType list).
        print(
            f"Configuring DLP inspect template {args.dlp_inspect_template_id} in {project_id}/{args.location} "
            f"(infoTypes={info_types}, minLikelihood={args.min_likelihood})..."
        )
        dlp_result = create_or_update_dlp_inspect_template(
            project_id,
            args.location,
            args.dlp_inspect_template_id,
            info_types=info_types,
            min_likelihood=args.min_likelihood,
        )
        inspect_template = dlp_result.get("name") or dlp_inspect_template_name(
            project_id, args.location, args.dlp_inspect_template_id
        )
        print(f"  -> {inspect_template}")

        # 2. Provision the single Model Armor template referencing it via advanced SDP.
        filter_config = build_filter_config(inspect_template)
        print(f"Configuring Model Armor template {args.template_id} in {project_id}/{args.location}...")
        result = create_or_update_template(project_id, args.location, args.template_id, filter_config)
        print(json.dumps(result, indent=2))

        print("\nDone. The guardrail is enabled by default; configure the runtime with:")
        print(f"  export MODEL_ARMOR_LOCATION={args.location}")
        print(f"  export MODEL_ARMOR_TEMPLATE_ID={args.template_id}")
        print("  # (set MODEL_ARMOR_ENABLED=false to disable)")
        return 0
    except Exception as e:
        print(f"Error managing Model Armor templates: {e}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main())
