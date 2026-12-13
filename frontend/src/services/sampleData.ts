/**
 * Copyright 2026 Google LLC
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

export interface SampleFixtureLink {
  label: string;
  filename: string;
  documentType: string;
  rawUrl: string;
}

export const GITHUB_TESTDATA_DIR_URL =
  'https://github.com/srinandan/portfolio-copilot/tree/main/testdata';

const RAW_BASE =
  'https://raw.githubusercontent.com/srinandan/portfolio-copilot/main/testdata';

export const SAMPLE_DATA_LINKS: SampleFixtureLink[] = [
  {
    label: 'Holdings snapshot',
    filename: 'holdings.json',
    documentType: 'Holdings (JSON)',
    rawUrl: `${RAW_BASE}/holdings.json`
  },
  {
    label: 'Investment Policy Statement',
    filename: 'ips.json',
    documentType: 'IPS (JSON)',
    rawUrl: `${RAW_BASE}/ips.json`
  },
  {
    label: 'Liabilities snapshot',
    filename: 'liabilities.json',
    documentType: 'Liabilities (JSON)',
    rawUrl: `${RAW_BASE}/liabilities.json`
  },
  {
    label: 'Checking transactions',
    filename: 'checking_transactions.csv',
    documentType: 'Transactions (CSV)',
    rawUrl: `${RAW_BASE}/checking_transactions.csv`
  }
];
