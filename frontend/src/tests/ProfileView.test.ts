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

import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/vue';
import ProfileView from '../views/ProfileView.vue';
import { router } from '../router';
import { apiService } from '../services/api';
import { resetUserIdentity } from '../services/userIdentity';

describe('ProfileView.vue', () => {
  beforeEach(() => {
    vi.restoreAllMocks();
    resetUserIdentity();
    vi.spyOn(apiService, 'getMe').mockResolvedValue({
      first_name: 'Alex',
      full_name: 'Alex Mercer',
      email: 'alex@example.com',
      source: 'profile'
    });
    vi.spyOn(apiService, 'getW2Documents').mockResolvedValue([]);
  });

  it('renders profile & policy hub with tabs and handles full save', async () => {
    const mockProfile = {
      user_id: 'demo_user',
      full_name: 'Alex Mercer',
      email: 'alex.mercer@example.com',
      date_of_birth: '1980-06-15',
      age: 46,
      marital_status: 'married',
      dependents_count: 2,
      family_members: [{ name: 'Sarah', relationship: 'spouse', age: 44 }],
      employment_status: 'employed',
      occupation: 'Engineer',
      annual_income_usd: 220000,
      target_retirement_age: 61,
      monthly_housing_payment_usd: 4200,
      risk_tolerance_notes: 'Moderate risk notes',
      financial_goals_notes: 'Retirement by 2041',
      updated_at: '2026-08-01T00:00:00Z'
    };

    const mockOnboarding = {
      has_active_ips: true,
      user_id: 'demo_user',
      version: 2,
      time_horizon_years: 15,
      risk_tolerance: 'aggressive' as const,
      goals: [
        { name: 'Retirement Compounding', target_amount_usd: 1500000, target_date: '2039-12-31' }
      ],
      target_bands: [
        { asset_class: 'Equities (US & Global)', target_percent: 85, min_percent: 75, max_percent: 95 },
        { asset_class: 'Fixed Income (Bonds)', target_percent: 10, min_percent: 0, max_percent: 20 },
        { asset_class: 'Cash & Equivalents', target_percent: 5, min_percent: 0, max_percent: 10 }
      ],
      liabilities: [
        {
          liability_id: 'liab_001',
          type: 'credit_card' as const,
          description: 'Premium Rewards Card',
          balance_usd: 4850,
          interest_rate_percent: 24.99,
          minimum_payment_usd: 150
        }
      ],
      constraints: {
        concentration_limit_percent: 15,
        excluded_tickers: ['TSLA'],
        excluded_sectors: ['tobacco'],
        account_type: 'taxable' as const,
        tax_loss_harvesting_enabled: true
      },
      approval_required_above_usd: 1000,
      approval_required_above_percent: 5
    };

    vi.spyOn(apiService, 'getUserProfile').mockResolvedValue(mockProfile);
    vi.spyOn(apiService, 'getOnboarding').mockResolvedValue(mockOnboarding);

    const updateProfileSpy = vi.spyOn(apiService, 'updateUserProfile').mockResolvedValue({
      status: 'ok',
      profile: { ...mockProfile, full_name: 'Alex Mercer Updated' }
    });

    const applyOnboardingSpy = vi.spyOn(apiService, 'applyOnboarding').mockResolvedValue({
      status: 'applied',
      ips_id: 'ips_test_1',
      version: 3,
      liabilities_count: 1
    });

    render(ProfileView, {
      global: {
        plugins: [router]
      }
    });

    await waitFor(() => {
      expect((screen.getByTestId('input-full-name') as HTMLInputElement).value).toBe('Alex Mercer');
      expect((screen.getByTestId('input-email') as HTMLInputElement).value).toBe('alex.mercer@example.com');
      expect(screen.getByTestId('badge-ips-status').textContent).toContain('Active IPS (v2)');
    });

    // Test adding and removing family members in Personal tab
    const addMemberBtn = screen.getByTestId('btn-add-family-member');
    await fireEvent.click(addMemberBtn);
    expect(screen.getAllByTestId('family-member-row').length).toBe(2);

    const removeMemberBtns = screen.getAllByTestId('btn-remove-family-member');
    await fireEvent.click(removeMemberBtns[0]);
    expect(screen.getAllByTestId('family-member-row').length).toBe(1);

    // Switch to Goals tab and verify controls
    const goalsTabBtn = screen.getByTestId('tab-goals');
    await fireEvent.click(goalsTabBtn);
    expect(screen.getByTestId('section-goals')).toBeDefined();

    const addGoalBtn = screen.getByTestId('btn-add-goal');
    await fireEvent.click(addGoalBtn);
    expect(screen.getAllByTestId('goal-item-row').length).toBe(2);

    // Switch to Risk tab and verify reaction / allocation controls
    const riskTabBtn = screen.getByTestId('tab-risk');
    await fireEvent.click(riskTabBtn);
    expect(screen.getByTestId('section-risk')).toBeDefined();

    const holdOpt = screen.getByTestId('reaction-opt-hold');
    await fireEvent.click(holdOpt);
    expect(screen.getByTestId('total-percent-display').textContent?.trim()).toBe('100%');

    // Switch to Liabilities tab
    const liabilitiesTabBtn = screen.getByTestId('tab-liabilities');
    await fireEvent.click(liabilitiesTabBtn);
    expect(screen.getByTestId('section-liabilities')).toBeDefined();
    expect(screen.getByTestId('total-liabilities-display').textContent).toContain('$4,850');

    // Switch to Policy Guardrails tab
    const policyTabBtn = screen.getByTestId('tab-policy');
    await fireEvent.click(policyTabBtn);
    expect(screen.getByTestId('section-policy')).toBeDefined();

    // Trigger save
    const saveBtn = screen.getByTestId('btn-save-profile');
    await fireEvent.click(saveBtn);

    await waitFor(() => {
      expect(updateProfileSpy).toHaveBeenCalled();
      expect(applyOnboardingSpy).toHaveBeenCalled();
      expect(screen.getByTestId('profile-save-success')).toBeDefined();
    });
  });

  it('skips applyOnboarding when only personal details are edited', async () => {
    const mockProfile = {
      user_id: 'user_123',
      full_name: '',
      email: 'investor@example.com',
      updated_at: '2026-08-01T00:00:00Z'
    };

    vi.spyOn(apiService, 'getUserProfile').mockResolvedValue(mockProfile);
    vi.spyOn(apiService, 'getOnboarding').mockResolvedValue({
      has_active_ips: false,
      user_id: 'user_123'
    });

    const updateProfileSpy = vi.spyOn(apiService, 'updateUserProfile').mockResolvedValue({
      status: 'ok',
      profile: { ...mockProfile, full_name: 'Jordan Lee' }
    });
    const applyOnboardingSpy = vi.spyOn(apiService, 'applyOnboarding').mockResolvedValue({
      status: 'applied',
      ips_id: 'should_not_be_created',
      version: 1,
      liabilities_count: 0
    });

    render(ProfileView, {
      global: {
        plugins: [router]
      }
    });

    const nameInput = await screen.findByTestId('input-full-name');
    await fireEvent.update(nameInput, 'Jordan Lee');

    const saveBtn = screen.getByTestId('btn-save-profile');
    await fireEvent.click(saveBtn);

    await waitFor(() => {
      expect(updateProfileSpy).toHaveBeenCalled();
      expect(screen.getByTestId('profile-save-success')).toBeDefined();
    });
    expect(applyOnboardingSpy).not.toHaveBeenCalled();
  });

  it('handles Income & Tax (W-2) tab with Document AI upload and 1-click sync', async () => {
    const mockProfile = {
      user_id: 'demo_user',
      full_name: 'Alex Mercer',
      email: 'alex.mercer@example.com',
      annual_income_usd: 180000,
      updated_at: '2026-08-01T00:00:00Z'
    };

    const mockW2 = {
      id: 'w2-test-999',
      user_id: 'demo_user',
      tax_year: 2024,
      status: 'SUCCESS' as const,
      employer: {
        name: 'Acme Corporation',
        ein: '12-3456789'
      },
      employee: {
        name: 'Alex Mercer',
        ssn_masked: '***-**-4589'
      },
      wages_and_compensation: {
        box1_wages_tips_other_comp_usd: 245000,
        box2_federal_income_tax_withheld_usd: 42000,
        box3_social_security_wages_usd: 168600,
        box5_medicare_wages_and_tips_usd: 245000
      },
      box12_items: [
        { code: 'D', description: '401(k) elective deferral', amount_usd: 23000 }
      ],
      uploaded_at: '2026-08-22T00:00:00Z'
    };

    vi.spyOn(apiService, 'getUserProfile').mockResolvedValue(mockProfile);
    vi.spyOn(apiService, 'getOnboarding').mockResolvedValue({
      has_active_ips: false,
      user_id: 'demo_user'
    });
    vi.spyOn(apiService, 'getW2Documents').mockResolvedValue([mockW2]);
    const uploadW2Spy = vi.spyOn(apiService, 'uploadW2').mockResolvedValue(mockW2);
    const applyW2Spy = vi.spyOn(apiService, 'applyW2ToProfile').mockResolvedValue({
      status: 'applied',
      profile: {
        ...mockProfile,
        annual_income_usd: 245000,
        occupation: 'Employee at Acme Corporation'
      }
    });

    render(ProfileView, {
      global: {
        plugins: [router]
      }
    });

    // Switch to Income & Tax tab
    const incomeTabBtn = screen.getByTestId('tab-income');
    await fireEvent.click(incomeTabBtn);
    expect(screen.getByTestId('section-income')).toBeDefined();

    // Verify W-2 card is rendered
    await waitFor(() => {
      expect(screen.getByText('Tax Year 2024')).toBeDefined();
      expect(screen.getByText('Acme Corporation')).toBeDefined();
      expect(screen.getByTestId('w2-box1-wages').textContent).toContain('$245,000');
    });

    // Test 1-click sync to profile
    const applyBtn = screen.getByTestId('btn-apply-w2');
    await fireEvent.click(applyBtn);

    await waitFor(() => {
      expect(applyW2Spy).toHaveBeenCalledWith('w2-test-999', 'demo_user');
      expect(screen.getByTestId('w2-upload-success').textContent).toContain('Successfully synchronized Box 1 wages');
    });

    // Test W-2 File Upload
    const file = new File(['%PDF-1.4 mock content'], 'w2_2024.pdf', { type: 'application/pdf' });
    const fileInput = screen.getByTestId('input-w2-file');
    await fireEvent.change(fileInput, { target: { files: [file] } });

    await waitFor(() => {
      expect(uploadW2Spy).toHaveBeenCalled();
    });
  });
});
