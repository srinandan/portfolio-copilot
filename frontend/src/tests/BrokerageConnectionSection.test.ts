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

import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, fireEvent, waitFor, cleanup } from '@testing-library/vue';
import BrokerageConnectionSection from '../components/profile/BrokerageConnectionSection.vue';
import { apiService } from '../services/api';

describe('BrokerageConnectionSection.vue', () => {
  beforeEach(() => {
    vi.restoreAllMocks();
  });

  afterEach(() => {
    cleanup();
  });

  it('renders optional not-connected state and connects a verified Alpaca paper key', async () => {
    vi.spyOn(apiService, 'getAlpacaBrokerStatus').mockResolvedValue({
      connected: false,
      provider: 'alpaca_paper',
      encryption_configured: true
    });
    const saveSpy = vi.spyOn(apiService, 'saveAlpacaBrokerCredentials').mockResolvedValue({
      connected: true,
      provider: 'alpaca_paper',
      key_hint: 'PK••••5678',
      account_number: 'PA3X9999',
      account_status: 'ACTIVE',
      updated_at: '2026-12-12T22:00:00Z',
      encryption_configured: true
    });

    render(BrokerageConnectionSection);

    await waitFor(() => {
      expect(screen.getByTestId('badge-broker-status').textContent).toContain('Not connected');
    });

    await fireEvent.update(screen.getByTestId('input-alpaca-key-id'), 'PK12345678');
    await fireEvent.update(screen.getByTestId('input-alpaca-secret'), 'paper-secret-value');
    await fireEvent.click(screen.getByTestId('btn-connect-broker'));

    await waitFor(() => {
      expect(saveSpy).toHaveBeenCalledWith('PK12345678', 'paper-secret-value');
      expect(screen.getByTestId('badge-broker-status').textContent).toContain('Connected');
      expect(screen.getByTestId('broker-key-hint').textContent).toContain('PK••••5678');
      expect(screen.getByTestId('broker-account-number').textContent).toContain('PA3X9999');
    });

    // Inputs are cleared after saving so raw secrets do not linger in the DOM.
    expect((screen.getByTestId('input-alpaca-key-id') as HTMLInputElement).value).toBe('');
    expect((screen.getByTestId('input-alpaca-secret') as HTMLInputElement).value).toBe('');
  });

  it('surfaces verification error when Alpaca rejects a live or invalid key', async () => {
    vi.spyOn(apiService, 'getAlpacaBrokerStatus').mockResolvedValue({
      connected: false,
      provider: 'alpaca_paper',
      encryption_configured: true
    });
    vi.spyOn(apiService, 'saveAlpacaBrokerCredentials').mockRejectedValue(
      new Error('Alpaca paper API rejected these credentials (status 401)')
    );

    render(BrokerageConnectionSection);
    await waitFor(() => {
      expect(screen.getByTestId('badge-broker-status')).toBeDefined();
    });

    await fireEvent.update(screen.getByTestId('input-alpaca-key-id'), 'AKLIVE0000');
    await fireEvent.update(screen.getByTestId('input-alpaca-secret'), 'bad-secret');
    await fireEvent.click(screen.getByTestId('btn-connect-broker'));

    await waitFor(() => {
      expect(screen.getByTestId('broker-save-error').textContent).toContain('rejected these credentials');
    });
  });

  it('disconnects an existing paper account connection', async () => {
    vi.spyOn(apiService, 'getAlpacaBrokerStatus').mockResolvedValue({
      connected: true,
      provider: 'alpaca_paper',
      key_hint: 'PK••••5678',
      account_number: 'PA3X9999',
      account_status: 'ACTIVE',
      encryption_configured: true
    });
    const deleteSpy = vi.spyOn(apiService, 'deleteAlpacaBrokerCredentials').mockResolvedValue({
      connected: false,
      provider: 'alpaca_paper',
      encryption_configured: true
    });

    render(BrokerageConnectionSection);
    await waitFor(() => {
      expect(screen.getByTestId('broker-connected-card')).toBeDefined();
    });

    await fireEvent.click(screen.getByTestId('btn-disconnect-broker'));

    await waitFor(() => {
      expect(deleteSpy).toHaveBeenCalledTimes(1);
      expect(screen.queryByTestId('broker-connected-card')).toBeNull();
      expect(screen.getByTestId('badge-broker-status').textContent).toContain('Not connected');
    });
  });
});
