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

"""Loads canonical test and seed data fixtures into Google Cloud BigQuery and Firestore.

By default (via scripts/load_test_data.sh), fixtures are stamped with a dedicated
service account's identity (--user-id / --user-email) so seeded data is strictly
isolated from human IAP users in both Firestore and BigQuery Row-Level Security.

Usage:
  python3 scripts/load_test_data.py \
    --project PROJECT_ID \
    --location LOCATION \
    --user-id SEED_USER_ID \
    --user-email seed-sa@PROJECT_ID.iam.gserviceaccount.com \
    [--clear-legacy-demo] [--dry-run]
"""

import argparse
import csv
import io
import json
import os
import subprocess
import sys
from pathlib import Path
from typing import Any

import jsonschema

REPO_ROOT = Path(__file__).resolve().parent.parent
TESTDATA_DIR = REPO_ROOT / "testdata"
SCHEMAS_DIR = REPO_ROOT / "schemas"


def load_json(filepath: Path) -> Any:
    with open(filepath, "r", encoding="utf-8") as f:
        return json.load(f)


def validate_fixtures() -> None:
    """Validates all canonical test fixtures against repository schemas."""
    print("Validating test fixtures against schemas...")

    schema_map = {
        "holdings.json": "holdings.schema.json",
        "liabilities.json": "liabilities.schema.json",
        "ips.json": "ips.schema.json",
        "spending_report.json": "spending-report.schema.json",
        "drift_report.json": "drift-report.schema.json",
        "user_profile.json": "user-profile.schema.json",
        "checking_transactions.json": "account-transaction.schema.json",
    }

    for fixture_name, schema_name in schema_map.items():
        fixture_path = TESTDATA_DIR / fixture_name
        schema_path = SCHEMAS_DIR / schema_name

        if not fixture_path.exists():
            raise FileNotFoundError(f"Fixture file not found: {fixture_path}")
        if not schema_path.exists():
            raise FileNotFoundError(f"Schema file not found: {schema_path}")

        fixture_data = load_json(fixture_path)
        schema_data = load_json(schema_path)

        if isinstance(fixture_data, list):
            for item in fixture_data:
                jsonschema.validate(instance=item, schema=schema_data)
        else:
            jsonschema.validate(instance=fixture_data, schema=schema_data)

        print(f"  ✓ {fixture_name} matches {schema_name}")

    poisoned_path = TESTDATA_DIR / "poisoned_research.json"
    if not poisoned_path.exists():
        raise FileNotFoundError(f"Poisoned research fixture missing: {poisoned_path}")
    poisoned_data = load_json(poisoned_path)
    assert "ticker" in poisoned_data, "Poisoned research must specify target ticker"
    assert "adversarial_prompt_injection" in poisoned_data, "Poisoned research must specify prompt injection"
    print("  ✓ poisoned_research.json verified")


def get_default_project() -> str:
    project = os.environ.get("PROJECT_ID") or os.environ.get("GOOGLE_CLOUD_PROJECT")
    if project:
        return project
    try:
        res = subprocess.run(
            ["gcloud", "config", "get-value", "project"],
            capture_output=True,
            text=True,
            check=True,
        )
        project = res.stdout.strip()
        if project and project != "(unset)":
            return project
    except Exception:
        pass
    return "demo-project"


def rewrite_transactions_csv(csv_file: Path, user_id: str, user_email: str) -> bytes:
    """Rewrites sample CSV rows with the target tenant user_id and user_email."""
    out = io.StringIO()
    writer = csv.writer(out)
    writer.writerow(
        [
            "user_id",
            "user_email",
            "transaction_date",
            "amount",
            "description",
            "raw_category",
            "normalized_category",
        ]
    )
    with open(csv_file, "r", encoding="utf-8", newline="") as f:
        reader = csv.DictReader(f)
        for row in reader:
            writer.writerow(
                [
                    user_id,
                    user_email,
                    row["transaction_date"],
                    row["amount"],
                    row["description"],
                    row["raw_category"],
                    row["normalized_category"],
                ]
            )
    return out.getvalue().encode("utf-8")


def seed_bigquery(
    project_id: str,
    location: str,
    dataset_name: str,
    table_name: str,
    user_id: str,
    user_email: str,
    clear_legacy_demo: bool,
    dry_run: bool,
) -> None:
    csv_file = TESTDATA_DIR / f"{table_name}.csv"
    if not csv_file.exists():
        csv_file = TESTDATA_DIR / "checking_transactions.csv"
    table_id = f"{project_id}.{dataset_name}.{table_name}"
    print(f"\n[BigQuery] Seeding {csv_file.name} -> {table_id} (owner user_id={user_id}, user_email={user_email})...")

    if dry_run:
        print(f"  [DRY-RUN] Would replace rows for user_id={user_id} in {table_id}")
        return

    from google.cloud import bigquery

    client = bigquery.Client(project=project_id)
    dataset_ref = bigquery.DatasetReference(project_id, dataset_name)

    try:
        dataset = client.get_dataset(dataset_ref)
        ds_location = dataset.location
    except Exception:
        dataset = bigquery.Dataset(dataset_ref)
        dataset.location = location
        dataset.labels = {"app": "portfolio-copilot", "appid": "portfolio-copilot"}
        dataset = client.create_dataset(dataset, exists_ok=True)
        ds_location = dataset.location
        print(f"  Created dataset {dataset_name}")

    client = bigquery.Client(project=project_id, location=ds_location)

    # Ensure user_email column exists on pre-existing tables.
    try:
        client.query(f"ALTER TABLE `{table_id}` ADD COLUMN IF NOT EXISTS user_email STRING").result()
    except Exception:
        pass

    # Delete only rows for this seed tenant (and optionally legacy demo_user) so
    # human users' uploaded transactions are never affected.
    targets = [user_id]
    if clear_legacy_demo and "demo_user" not in targets:
        targets.append("demo_user")
    try:
        del_cfg = bigquery.QueryJobConfig(
            query_parameters=[bigquery.ArrayQueryParameter("uids", "STRING", targets)]
        )
        client.query(f"DELETE FROM `{table_id}` WHERE user_id IN UNNEST(@uids)", job_config=del_cfg).result()
        print(f"  ✓ Cleared prior BigQuery rows for user_id in {targets}")
    except Exception as exc:
        print(f"  Note: skipped prior-row delete ({exc})")

    payload = rewrite_transactions_csv(csv_file, user_id, user_email)
    job_config = bigquery.LoadJobConfig(
        source_format=bigquery.SourceFormat.CSV,
        skip_leading_rows=1,
        autodetect=False,
        write_disposition=bigquery.WriteDisposition.WRITE_APPEND,
        schema=[
            bigquery.SchemaField("user_id", "STRING", mode="REQUIRED"),
            bigquery.SchemaField("user_email", "STRING", mode="NULLABLE"),
            bigquery.SchemaField("transaction_date", "DATE", mode="REQUIRED"),
            bigquery.SchemaField("amount", "FLOAT64", mode="REQUIRED"),
            bigquery.SchemaField("description", "STRING", mode="NULLABLE"),
            bigquery.SchemaField("raw_category", "STRING", mode="NULLABLE"),
            bigquery.SchemaField("normalized_category", "STRING", mode="REQUIRED"),
        ],
    )

    job = client.load_table_from_file(io.BytesIO(payload), table_id, job_config=job_config)
    job.result()
    print(f"  ✓ BigQuery load completed: {job.output_rows} rows appended into {table_id} for {user_email or user_id}")


def clear_legacy_firestore_demo_data(db: Any) -> None:
    """Deletes legacy demo_user documents from Firestore collections."""
    print("  Cleaning up legacy demo_user Firestore documents...")
    single_doc_collections = [
        "holdings",
        "liabilities",
        "spending_reports",
        "drift_reports",
        "user_profiles",
    ]
    for col in single_doc_collections:
        doc_ref = db.collection(col).document("demo_user")
        if doc_ref.get().exists:
            doc_ref.delete()
            print(f"    deleted {col}/demo_user")

    for col in ("ips", "documents", "w2_documents", "proposed_actions"):
        for snap in db.collection(col).where("user_id", "==", "demo_user").stream():
            snap.reference.delete()
            print(f"    deleted {col}/{snap.id}")

    for snap in db.collection("ips").where("ips_id", "==", "ips_demo_001").stream():
        snap.reference.delete()
        print(f"    deleted ips/{snap.id}")


def seed_firestore(
    project_id: str,
    user_id: str,
    user_email: str,
    clear_legacy_demo: bool,
    dry_run: bool,
) -> None:
    print(f"\n[Firestore] Seeding fixtures into project {project_id} under user_id={user_id}...")

    ips_data = load_json(TESTDATA_DIR / "ips.json")
    holdings_data = load_json(TESTDATA_DIR / "holdings.json")
    liabilities_data = load_json(TESTDATA_DIR / "liabilities.json")
    spending_report_data = load_json(TESTDATA_DIR / "spending_report.json")
    drift_report_data = load_json(TESTDATA_DIR / "drift_report.json")
    user_profile_data = load_json(TESTDATA_DIR / "user_profile.json")

    ips_id = f"ips_{user_id}"
    ips_data["ips_id"] = ips_id
    ips_data["user_id"] = user_id
    ips_doc_id = f"{ips_id}_v{ips_data['version']}"

    holdings_data["user_id"] = user_id
    liabilities_data["user_id"] = user_id
    spending_report_data["user_id"] = user_id
    drift_report_data["user_id"] = user_id
    user_profile_data["user_id"] = user_id
    if user_email:
        user_profile_data["email"] = user_email
        if user_email.endswith(".gserviceaccount.com"):
            user_profile_data["full_name"] = "Seed Service Account"

    if dry_run:
        print(f"  [DRY-RUN] Would write ips/{ips_doc_id} for user '{user_id}'")
        print(f"  [DRY-RUN] Would write holdings/{user_id}")
        print(f"  [DRY-RUN] Would write liabilities/{user_id}")
        print(f"  [DRY-RUN] Would write spending_reports/{user_id}")
        print(f"  [DRY-RUN] Would write drift_reports/{user_id}")
        print(f"  [DRY-RUN] Would write user_profiles/{user_id}")
        return

    try:
        from google.auth.credentials import AnonymousCredentials
        from google.cloud import firestore

        emulator_host = os.environ.get("FIRESTORE_EMULATOR_HOST")
        if emulator_host:
            db = firestore.Client(project=project_id, credentials=AnonymousCredentials())
        else:
            db = firestore.Client(project=project_id)

        if clear_legacy_demo:
            clear_legacy_firestore_demo_data(db)

        db.collection("ips").document(ips_doc_id).set(ips_data)
        print(f"  ✓ Written IPS document: ips/{ips_doc_id}")

        db.collection("holdings").document(user_id).set(holdings_data)
        print(f"  ✓ Written Holdings document: holdings/{user_id}")

        db.collection("liabilities").document(user_id).set(liabilities_data)
        print(f"  ✓ Written Liabilities document: liabilities/{user_id}")

        db.collection("spending_reports").document(user_id).set(spending_report_data)
        print(f"  ✓ Written Spending Report document: spending_reports/{user_id}")

        db.collection("drift_reports").document(user_id).set(drift_report_data)
        print(f"  ✓ Written Drift Report document: drift_reports/{user_id}")

        db.collection("user_profiles").document(user_id).set(user_profile_data)
        print(f"  ✓ Written User Profile document: user_profiles/{user_id}")

    except Exception as e:
        print(f"  ✗ Error seeding Firestore: {e}", file=sys.stderr)
        raise


def main() -> None:
    parser = argparse.ArgumentParser(description="Seed canonical test fixtures into GCP BigQuery and Firestore.")
    parser.add_argument(
        "--project", default=None, help="GCP project ID (default: gcloud config project or PROJECT_ID env)"
    )
    parser.add_argument("--location", default="us-central1", help="GCP region/location (default: us-central1)")
    parser.add_argument(
        "--dataset", default="portfolio_copilot", help="BigQuery dataset name (default: portfolio_copilot)"
    )
    parser.add_argument(
        "--table", default="checking_transactions", help="BigQuery table name (default: checking_transactions)"
    )
    parser.add_argument(
        "--user-id",
        default="demo_user",
        help="Owner tenant user_id for seeded fixtures (scripts/load_test_data.sh uses portfolio-copilot-seed-sa uniqueId)",
    )
    parser.add_argument(
        "--user-email",
        default="",
        help="Owner email stamped onto BigQuery user_email and Firestore user_profile.email",
    )
    parser.add_argument(
        "--clear-legacy-demo",
        action="store_true",
        help="Remove legacy demo_user documents from Firestore and BigQuery before seeding",
    )
    parser.add_argument("--dry-run", action="store_true", help="Validate fixtures without uploading to GCP")

    args = parser.parse_args()
    project_id = args.project or get_default_project()

    print("==================================================")
    print("Portfolio Copilot - Seed Test Data Loader")
    print(f"Project ID: {project_id}")
    print(f"Location:   {args.location}")
    print(f"Owner ID:   {args.user_id}")
    print(f"Owner Mail: {args.user_email or '(none)'}")
    print(f"Dry Run:    {args.dry_run}")
    print("==================================================")

    validate_fixtures()

    seed_bigquery(
        project_id=project_id,
        location=args.location,
        dataset_name=args.dataset,
        table_name=args.table,
        user_id=args.user_id,
        user_email=args.user_email,
        clear_legacy_demo=args.clear_legacy_demo,
        dry_run=args.dry_run,
    )

    seed_firestore(
        project_id=project_id,
        user_id=args.user_id,
        user_email=args.user_email,
        clear_legacy_demo=args.clear_legacy_demo,
        dry_run=args.dry_run,
    )

    print("\n✓ Test data seeding finished successfully!")


if __name__ == "__main__":
    main()
