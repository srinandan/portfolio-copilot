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
