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

import { describe, it, expect, afterEach } from 'vitest';
import { render, screen, fireEvent, cleanup } from '@testing-library/vue';
import PortfolioSummaryBar from '../components/dashboard/PortfolioSummaryBar.vue';
import type { HoldingsSnapshot } from '../types';

const sampleHoldings: HoldingsSnapshot = {
  total_value_usd: 1248500,
  cash_usd: 62400,
  as_of: '2026-10-24',
  positions: [
    {
      ticker: 'VTI',
      name: 'Vanguard Total Stock Market ETF',
      asset_class: 'Equities (US)',
      quantity: 2500,
      current_value_usd: 750000
    },
    {
      ticker: 'BND',
      name: 'Vanguard Total Bond Market ETF',
      asset_class: 'Fixed Income',
      quantity: 3000,
      current_value_usd: 436100
    }
  ]
};

describe('PortfolioSummaryBar.vue', () => {
  afterEach(() => {
    cleanup();
  });

  it('renders net worth, cash, allocation summary, and starts with holdings drawer collapsed', () => {
    render(PortfolioSummaryBar, { props: { holdings: sampleHoldings } });

    expect(screen.getByTestId('summary-net-worth').textContent).toContain('$1,248,500.00');
    expect(screen.getByTestId('summary-cash').textContent).toContain('$62,400.00');
    expect(screen.getByText('Asset allocation')).toBeDefined();
    expect(screen.getByText(/As of Oct 24, 2026|Current mix/)).toBeDefined();
    expect(screen.getByTestId('btn-toggle-holdings').textContent).toContain('Holdings (2)');
    expect(screen.queryByTestId('holdings-drawer')).toBeNull();
  });

  it('expands and collapses the quick-peek holdings drawer sorted by market value', async () => {
    render(PortfolioSummaryBar, { props: { holdings: sampleHoldings } });

    const toggle = screen.getByTestId('btn-toggle-holdings');
    await fireEvent.click(toggle);

    expect(screen.getByTestId('holdings-drawer')).toBeDefined();
    const rows = screen.getAllByTestId('drawer-holding-row');
    expect(rows).toHaveLength(2);
    expect(rows[0].textContent).toContain('VTI');
    expect(rows[1].textContent).toContain('BND');

    await fireEvent.click(toggle);
    expect(screen.queryByTestId('holdings-drawer')).toBeNull();
  });

  it('shows honest empty state and sample data links when no holdings exist', async () => {
    render(PortfolioSummaryBar, {
      props: {
        holdings: {
          total_value_usd: 0,
          cash_usd: 0,
          as_of: '',
          positions: []
        }
      }
    });

    expect(screen.getByText('No holdings yet')).toBeDefined();
    await fireEvent.click(screen.getByTestId('btn-toggle-holdings'));
    expect(screen.getByText(/No holdings loaded yet for your account/i)).toBeDefined();
    expect(screen.getByText('GitHub testdata')).toBeDefined();
  });
});
