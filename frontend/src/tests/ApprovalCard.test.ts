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
import ApprovalCard from '../components/approval/ApprovalCard.vue';
import type { ProposedAction, ReviewerVerdict } from '../types';

const mockAction: ProposedAction = {
  action_id: 'act_test_001',
  session_id: 'sess_1',
  type: 'trade',
  ticker: 'AAPL',
  side: 'buy',
  quantity: 10,
  rationale: 'Rebalancing US equities per IPS target',
  status: 'drafted'
};

const mockVerdict: ReviewerVerdict = {
  verdict_id: 'verd_1',
  action_id: 'act_test_001',
  overall_pass: true,
  requires_human_approval: true,
  rule_results: [
    {
      rule_id: 'rule_1',
      description: 'Within IPS target range',
      passed: true
    }
  ]
};

describe('ApprovalCard.vue', () => {
  afterEach(() => {
    cleanup();
  });

  it('renders pending trade details and policy rules checklist with lowercase backend contracts', () => {
    render(ApprovalCard, {
      props: { action: mockAction, verdict: mockVerdict }
    });
    expect(screen.getByText('Action ID: act_test_001')).toBeDefined();
    expect(screen.getByText('AAPL')).toBeDefined();
    expect(screen.getByText('buy')).toBeDefined();
    expect(screen.getByText('10')).toBeDefined();
    expect(screen.getByText('Within IPS target range')).toBeDefined();
    expect(screen.getByTestId('action-buttons')).toBeDefined();
  });

  it('renders pending_approval and reviewed_pass statuses as pending', () => {
    const pendingAction: ProposedAction = {
      ...mockAction,
      status: 'pending_approval'
    };
    render(ApprovalCard, {
      props: { action: pendingAction, verdict: mockVerdict }
    });
    expect(screen.getByTestId('action-buttons')).toBeDefined();
    expect(screen.queryByTestId('completed-banner')).toBeNull();
  });

  it('renders sell side with error styling and correct side text', () => {
    const sellAction: ProposedAction = {
      ...mockAction,
      side: 'sell'
    };
    render(ApprovalCard, {
      props: { action: sellAction, verdict: mockVerdict }
    });
    const sideElem = screen.getByText('sell');
    expect(sideElem.className).toContain('text-error');
  });

  it('emits approve event with lowercase status when Approve Trade button is clicked', async () => {
    const { emitted } = render(ApprovalCard, {
      props: { action: mockAction, verdict: mockVerdict }
    });
    const approveBtn = screen.getByTestId('btn-approve');
    await fireEvent.click(approveBtn);
    expect(emitted().approve).toHaveLength(1);
    expect(emitted().approve[0]).toEqual([
      { ...mockAction, status: 'approved' }
    ]);
  });

  it('emits reject event with lowercase status when Reject button is clicked', async () => {
    const { emitted } = render(ApprovalCard, {
      props: { action: mockAction, verdict: mockVerdict }
    });
    const rejectBtn = screen.getByTestId('btn-reject');
    await fireEvent.click(rejectBtn);
    expect(emitted().reject).toHaveLength(1);
    expect(emitted().reject[0]).toEqual([
      { ...mockAction, status: 'rejected' }
    ]);
  });

  it('enters edit mode, allows updating quantity and rationale, and emits update', async () => {
    const { emitted } = render(ApprovalCard, {
      props: { action: mockAction, verdict: mockVerdict }
    });

    const editBtn = screen.getByTestId('btn-edit');
    await fireEvent.click(editBtn);

    expect(screen.getByTestId('edit-form')).toBeDefined();
    const qtyInput = screen.getByTestId('edit-quantity-input') as HTMLInputElement;
    const rationaleInput = screen.getByTestId('edit-rationale-input') as HTMLTextAreaElement;

    await fireEvent.update(qtyInput, '25');
    await fireEvent.update(rationaleInput, 'Updated rationale');

    const saveBtn = screen.getByText('Save Changes');
    await fireEvent.click(saveBtn);

    const updates = emitted().update as unknown[][];
    expect(updates).toHaveLength(1);
    expect(updates[0][0]).toEqual({
      ...mockAction,
      quantity: 25,
      rationale: 'Updated rationale'
    });
  });

  it('cancels edit mode without emitting update', async () => {
    const { emitted } = render(ApprovalCard, {
      props: { action: mockAction, verdict: mockVerdict }
    });

    await fireEvent.click(screen.getByTestId('btn-edit'));
    expect(screen.getByTestId('edit-form')).toBeDefined();

    const cancelBtn = screen.getByText('Cancel');
    await fireEvent.click(cancelBtn);

    expect(screen.queryByTestId('edit-form')).toBeNull();
    expect(emitted().update).toBeUndefined();
  });

  it('renders approved and executed completed state banner and hides action buttons', () => {
    const approvedAction: ProposedAction = {
      ...mockAction,
      status: 'approved'
    };
    render(ApprovalCard, {
      props: { action: approvedAction, verdict: mockVerdict }
    });

    const banner = screen.getByTestId('completed-banner');
    expect(banner.textContent).toContain('APPROVED: Execution Triggered');
    expect(screen.queryByTestId('action-buttons')).toBeNull();
  });

  it('renders rejected and failed completed state banner and hides action buttons', () => {
    const rejectedAction: ProposedAction = {
      ...mockAction,
      status: 'rejected'
    };
    render(ApprovalCard, {
      props: { action: rejectedAction, verdict: mockVerdict }
    });

    const banner = screen.getByTestId('completed-banner');
    expect(banner.textContent).toContain('REJECTED: Trade Aborted');
    expect(screen.queryByTestId('action-buttons')).toBeNull();
  });

  it('renders expanded trade ticket details and Independent Reviewer Verdict metadata when provided', () => {
    const richAction: ProposedAction = {
      ...mockAction,
      order_type: 'market',
      estimated_price_usd: 185.5,
      estimated_value_usd: 1855
    };
    const richVerdict: ReviewerVerdict = {
      ...mockVerdict,
      overall_pass: false,
      ips_version_checked_against: { ips_id: 'ips-1', version: 3 },
      rule_results: [
        {
          rule_id: 'concentration_limit',
          description: 'Single-position concentration cap',
          passed: false,
          detail: 'Post-trade AAPL weight 18.2% exceeds 15% IPS cap.'
        }
      ]
    };

    render(ApprovalCard, {
      props: { action: richAction, verdict: richVerdict }
    });

    expect(screen.getByText('Market')).toBeDefined();
    expect(screen.getByText('$1,855.00')).toBeDefined();
    expect(screen.getByText('@ $185.50')).toBeDefined();
    expect(screen.getByText('Independent Reviewer Verdict')).toBeDefined();
    expect(screen.getByText(/1 of 1 IPS policy checks failed/)).toBeDefined();
    expect(screen.getByText(/IPS v3/)).toBeDefined();
    expect(screen.getByText('Post-trade AAPL weight 18.2% exceeds 15% IPS cap.')).toBeDefined();
    expect(screen.getByTestId('approval-card').className).toContain('border-l-error');
    const approveBtn = screen.getByTestId('btn-approve') as HTMLButtonElement;
    expect(approveBtn.disabled).toBe(true);
    expect(screen.getByText(/Approval is blocked until IPS compliance checks pass/)).toBeDefined();
  });

  it('blocks approve event when verdict fails even if clicked programmatically', async () => {
    const failedVerdict: ReviewerVerdict = {
      ...mockVerdict,
      overall_pass: false
    };
    const { emitted } = render(ApprovalCard, {
      props: { action: mockAction, verdict: failedVerdict }
    });
    const approveBtn = screen.getByTestId('btn-approve') as HTMLButtonElement;
    expect(approveBtn.disabled).toBe(true);
    await fireEvent.click(approveBtn);
    expect(emitted().approve).toBeUndefined();
  });

  it('collapses completed cards to a compact summary and toggles full details on demand', async () => {
    const approvedAction: ProposedAction = {
      ...mockAction,
      order_type: 'limit',
      estimated_value_usd: 2500,
      status: 'approved'
    };

    render(ApprovalCard, {
      props: { action: approvedAction, verdict: mockVerdict }
    });

    expect(screen.getByTestId('completed-compact-summary')).toBeDefined();
    expect(screen.queryByTestId('reviewer-verdict-section')).toBeNull();

    const toggle = screen.getByTestId('btn-toggle-completed-details');
    await fireEvent.click(toggle);

    expect(screen.queryByTestId('completed-compact-summary')).toBeNull();
    expect(screen.getByTestId('reviewer-verdict-section')).toBeDefined();
    expect(screen.getByTestId('trade-ticket-grid')).toBeDefined();

    await fireEvent.click(toggle);
    expect(screen.getByTestId('completed-compact-summary')).toBeDefined();
    expect(screen.queryByTestId('reviewer-verdict-section')).toBeNull();
  });

  it('disables approve and links to Profile brokerage settings when brokerConnected is false', async () => {
    const { emitted } = render(ApprovalCard, {
      props: { action: mockAction, verdict: mockVerdict, brokerConnected: false }
    });

    expect(screen.getByTestId('broker-not-connected-banner')).toBeDefined();
    const link = screen.getByTestId('link-connect-broker') as HTMLAnchorElement;
    expect(link.getAttribute('href')).toBe('/profile?tab=brokerage');

    const approveBtn = screen.getByTestId('btn-approve') as HTMLButtonElement;
    expect(approveBtn.disabled).toBe(true);
    await fireEvent.click(approveBtn);
    expect(emitted().approve).toBeUndefined();

    // Reject and Edit remain enabled so users can still decline without connecting Alpaca.
    const rejectBtn = screen.getByTestId('btn-reject') as HTMLButtonElement;
    expect(rejectBtn.disabled).toBe(false);
    await fireEvent.click(rejectBtn);
    expect(emitted().reject).toHaveLength(1);
  });
});
