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
import { render, screen, fireEvent, waitFor } from '@testing-library/vue';
import DashboardView from '../views/DashboardView.vue';
import { apiService } from '../services/api';
import { resetUserIdentity } from '../services/userIdentity';

describe('DashboardView.vue', () => {
  beforeEach(() => {
    vi.restoreAllMocks();
    resetUserIdentity();
    vi.spyOn(apiService, 'getMe').mockResolvedValue({
      first_name: 'Alex',
      full_name: 'Alex Mercer',
      email: 'alex@example.com',
      source: 'profile'
    });
    vi.spyOn(apiService, 'getHoldings').mockResolvedValue({
      total_value_usd: 1248500.0,
      cash_usd: 62400.0,
      as_of: '2023-10-24',
      positions: [
        {
          ticker: 'AAPL',
          name: 'Apple Inc.',
          asset_class: 'Equities (US)',
          quantity: 120,
          current_price_usd: 170.41,
          current_value_usd: 20449.2,
          change_percent: 1.2
        }
      ]
    });
    vi.spyOn(apiService, 'consumeAuthResume').mockResolvedValue(null);
    vi.spyOn(apiService, 'getAlpacaBrokerStatus').mockResolvedValue({
      connected: true,
      provider: 'alpaca_paper',
      key_hint: 'PK••••1234',
      encryption_configured: true
    });
  });

  afterEach(() => {
    window.localStorage.clear();
    window.history.replaceState({}, '', '/');
  });

  it('renders an authorization card on auth_required and saves pending resume state', async () => {
    vi.spyOn(apiService, 'streamPlan').mockImplementation(async (_req, onEvent) => {
      onEvent({
        kind: 'auth_required',
        session_id: 'sess-oauth-1',
        server_name: 'portfolio_copilot_advisory_mcp',
        consent_url: 'https://accounts.google.com/o/oauth2/v2/auth?state=xyz',
        message: 'Authorization is required to access portfolio_copilot_advisory_mcp.'
      });
    });

    render(DashboardView);
    const input = screen.getByPlaceholderText(/Ask Copilot/i);
    await fireEvent.update(input, 'Analyze my portfolio drift');
    await fireEvent.click(screen.getByTestId('btn-trigger-plan'));

    await waitFor(() => {
      expect(screen.getByTestId('auth-required-card')).toBeDefined();
    });
    const authLink = screen.getByTestId('btn-authorize-mcp') as HTMLAnchorElement;
    expect(authLink.getAttribute('href')).toBe('https://accounts.google.com/o/oauth2/v2/auth?state=xyz');

    const stored = JSON.parse(window.localStorage.getItem('pc_pending_auth_resume') || '{}');
    expect(stored.user_id).toBe('demo_user');
    expect(stored.prompt).toBe('Analyze my portfolio drift');
    expect(stored.session_id).toBe('sess-oauth-1');
    expect(stored.server_name).toBe('portfolio_copilot_advisory_mcp');
  });

  it('automatically resumes the saved prompt when returning with ?auth_finalized=1', async () => {
    window.localStorage.setItem(
      'pc_pending_auth_resume',
      JSON.stringify({
        user_id: 'demo_user',
        prompt: 'Analyze my portfolio drift',
        session_id: 'sess-oauth-1',
        server_name: 'portfolio_copilot_advisory_mcp',
        expires_at: Date.now() + 60_000
      })
    );
    window.history.replaceState({}, '', '/?auth_finalized=1&server=portfolio_copilot_advisory_mcp');

    const streamPlanSpy = vi.spyOn(apiService, 'streamPlan').mockImplementation(async (_req, onEvent) => {
      onEvent({
        session_id: 'sess-oauth-1',
        content: { parts: [{ text: 'Your portfolio drift is 3.2%.' }] }
      });
    });

    render(DashboardView);

    await waitFor(() => {
      expect(streamPlanSpy).toHaveBeenCalledWith(
        expect.objectContaining({
          user_id: 'demo_user',
          message: 'Analyze my portfolio drift',
          session_id: 'sess-oauth-1'
        }),
        expect.any(Function),
        expect.any(Function)
      );
      expect(screen.getByText(/Your portfolio drift is 3\.2%\./)).toBeDefined();
    });
    expect(window.location.search).toBe('');
    expect(window.localStorage.getItem('pc_pending_auth_resume')).toBeNull();
  });

  it('ignores localStorage auth resume entry belonging to another user after identity resolves', async () => {
    let resolveMe: (v: any) => void = () => {};
    vi.spyOn(apiService, 'getMe').mockImplementation(
      () =>
        new Promise((resolve) => {
          resolveMe = resolve;
        })
    );
    window.localStorage.setItem(
      'pc_pending_auth_resume',
      JSON.stringify({
        user_id: 'user_a',
        prompt: 'Secret prompt from user A',
        session_id: 'sess-user-a',
        server_name: 'portfolio_copilot_advisory_mcp',
        expires_at: Date.now() + 60_000
      })
    );
    window.history.replaceState({}, '', '/?auth_finalized=1&server=portfolio_copilot_advisory_mcp');

    const streamPlanSpy = vi.spyOn(apiService, 'streamPlan').mockResolvedValue();

    render(DashboardView);

    // Resolve identity as a different user (user_b) asynchronously.
    resolveMe({
      user_id: 'user_b',
      first_name: 'Blake',
      full_name: 'Blake Stone',
      email: 'blake@example.com',
      source: 'iap'
    });

    await waitFor(() => {
      expect(screen.getByTestId('welcome-heading').textContent).toContain('Welcome back, Blake');
      expect(window.localStorage.getItem('pc_pending_auth_resume')).toBeNull();
    });
    expect(streamPlanSpy).not.toHaveBeenCalled();
  });

  it('ignores unscoped localStorage auth resume entry missing user_id', async () => {
    window.localStorage.setItem(
      'pc_pending_auth_resume',
      JSON.stringify({
        prompt: 'Legacy unscoped prompt',
        session_id: 'sess-legacy',
        expires_at: Date.now() + 60_000
      })
    );
    window.history.replaceState({}, '', '/?auth_finalized=1');

    const streamPlanSpy = vi.spyOn(apiService, 'streamPlan').mockResolvedValue();

    render(DashboardView);

    await waitFor(() => {
      expect(window.location.search).toBe('');
      expect(window.localStorage.getItem('pc_pending_auth_resume')).toBeNull();
    });
    expect(streamPlanSpy).not.toHaveBeenCalled();
  });

  it('resumes via server auth cookie when returning on a different Cloud Run origin alias', async () => {
    vi.spyOn(apiService, 'consumeAuthResume').mockResolvedValue({
      prompt: 'Should I buy more AAPL?',
      session_id: 'sess-oauth-cross-origin',
      server_name: 'portfolio_copilot_advisory_mcp'
    });
    window.history.replaceState({}, '', '/?auth_finalized=1&server=portfolio_copilot_advisory_mcp');

    const streamPlanSpy = vi.spyOn(apiService, 'streamPlan').mockImplementation(async (_req, onEvent) => {
      onEvent({
        session_id: 'sess-oauth-cross-origin',
        content: { parts: [{ text: 'AAPL is currently overweight.' }] }
      });
    });

    render(DashboardView);

    await waitFor(() => {
      expect(streamPlanSpy).toHaveBeenCalledWith(
        expect.objectContaining({
          user_id: 'demo_user',
          message: 'Should I buy more AAPL?',
          session_id: 'sess-oauth-cross-origin'
        }),
        expect.any(Function),
        expect.any(Function)
      );
      expect(screen.getByText(/AAPL is currently overweight\./)).toBeDefined();
    });
    expect(window.location.search).toBe('');
  });

  it('renders prompt trigger, personalized empty state, and compact portfolio summary bar', async () => {
    render(DashboardView);
    expect(screen.getByTestId('btn-trigger-plan')).toBeDefined();
    expect(screen.getByTestId('portfolio-summary-bar')).toBeDefined();
    expect(screen.getByText('Total net worth')).toBeDefined();
    expect(screen.getByText('Asset allocation')).toBeDefined();

    // Before any turn runs, the dashboard shows a personalized empty state — no fake
    // demo message. The approval card only appears when a real HITL event arrives.
    expect(screen.getByTestId('dashboard-empty-state')).toBeDefined();
    expect(screen.queryByTestId('approval-card')).toBeNull();
    expect(screen.getAllByTestId('example-prompt').length).toBeGreaterThan(0);

    await waitFor(() => {
      expect(screen.getByTestId('welcome-heading').textContent).toContain('Welcome back, Alex');
    });
  });

  it('triggers live plan, streams SSE events, and renders new HITL approval card', async () => {
    const streamPlanSpy = vi.spyOn(apiService, 'streamPlan').mockImplementation(async (_req, onEvent) => {
      onEvent({
        id: 'int_live_123',
        invocation_id: 'inv_live_456',
        session_id: 'sess_live_789',
        kind: 'hitl_approval_request',
        action: {
          action_id: 'act_rebal_999',
          session_id: 'sess_live_789',
          type: 'TRADE',
          ticker: 'MSFT',
          side: 'BUY',
          quantity: 20,
          rationale: 'Add MSFT per tech allocation band',
          status: 'DRAFTED'
        },
        reviewer_verdict: {
          verdict_id: 'verd_999',
          action_id: 'act_rebal_999',
          overall_pass: true,
          requires_human_approval: true,
          rule_results: [
            { rule_id: 'rule_target', description: 'Moves closer to IPS target', passed: true }
          ]
        }
      });
    });

    render(DashboardView);
    const input = screen.getByPlaceholderText(/Ask Copilot/i);
    await fireEvent.update(input, 'Rebalance my portfolio now');

    const triggerBtn = screen.getByTestId('btn-trigger-plan');
    await fireEvent.click(triggerBtn);

    expect(streamPlanSpy).toHaveBeenCalledWith(
      expect.objectContaining({
        user_id: 'demo_user',
        message: 'Rebalance my portfolio now'
      }),
      expect.any(Function),
      expect.any(Function)
    );

    await waitFor(() => {
      expect(screen.getByText('Action ID: act_rebal_999')).toBeDefined();
      expect(screen.getByText('MSFT')).toBeDefined();
    });
  });

  it('renders the live progress stepper while an analysis is streaming, then clears it', async () => {
    // Regression: progress events arrive asynchronously over the SSE stream,
    // in ticks AFTER the initial render has settled. Mutating the raw agent
    // message object at that point does not trigger a Vue re-render, so the
    // stepper must be driven through the reactive array element. Delivering the
    // events in later ticks (below) is what exposes the bug; the pending promise
    // keeps the stream open so the stepper is asserted DURING streaming.
    let resolveStream: () => void = () => {};
    const tick = () => new Promise<void>((r) => setTimeout(r, 0));
    vi.spyOn(apiService, 'streamPlan').mockImplementation(async (_req, onEvent) => {
      await tick();
      onEvent({ kind: 'progress', stage: 'discovery', status: 'running', label: 'Discovering authorized skills' });
      await tick();
      onEvent({
        kind: 'progress',
        stage: 'discovery',
        status: 'done',
        label: 'Discovering authorized skills',
        detail: '5 authorized skill(s)'
      });
      onEvent({ kind: 'progress', stage: 'spending-analysis', status: 'running', label: 'Analyzing spending' });
      await new Promise<void>((r) => {
        resolveStream = r;
      });
    });

    render(DashboardView);
    await fireEvent.click(screen.getAllByTestId('example-prompt')[0]);

    // Wait until all asynchronously-delivered stages have rendered. That the
    // stepper appears at all from events fired in later ticks is the crux: the
    // raw-object binding never re-renders here.
    await waitFor(() => {
      expect(screen.getByTestId('analysis-progress')).toBeDefined();
      // discovery (upserted running -> done in place) + spending-analysis
      expect(screen.getAllByTestId('progress-stage').length).toBe(2);
    });
    const rows = screen.getAllByTestId('progress-stage');
    const byStage = (s: string) => rows.find((r) => r.getAttribute('data-stage') === s);
    expect(byStage('discovery')?.getAttribute('data-status')).toBe('done');
    expect(byStage('spending-analysis')?.getAttribute('data-status')).toBe('running');
    expect(screen.getByText('5 authorized skill(s)')).toBeDefined();

    // Completing the run clears the stepper so the final output can replace it.
    resolveStream();
    await waitFor(() => {
      expect(screen.queryByTestId('analysis-progress')).toBeNull();
    });
  });

  it('keeps suggestion prompts after a turn and renders responses as prose (not raw JSON)', async () => {
    vi.spyOn(apiService, 'streamPlan').mockImplementation(async (_req, onEvent) => {
      onEvent({
        author: 'portfolio_copilot_planner',
        output: ["spending-analysis_result: {'narrative_summary': 'You saved 40% of income this quarter.'}"]
      });
    });

    render(DashboardView);
    const prompts = screen.getAllByTestId('example-prompt');
    await fireEvent.click(prompts[0]);

    await waitFor(() => {
      // Empty state is gone once a conversation starts...
      expect(screen.queryByTestId('dashboard-empty-state')).toBeNull();
      // ...but the suggestion chips persist so users can keep asking.
      expect(screen.getAllByTestId('example-prompt').length).toBeGreaterThan(0);
      // The agent reply is rendered as prose, not a raw JSON blob.
      expect(screen.getByText(/You saved 40% of income this quarter\./)).toBeDefined();
      expect(screen.queryByText(/narrative_summary/)).toBeNull();
    });
  });

  it('preserves multi-turn history and resets cleanly on New chat', async () => {
    let callCount = 0;
    vi.spyOn(apiService, 'streamPlan').mockImplementation(async (_req, onEvent) => {
      callCount += 1;
      onEvent({
        session_id: 'sess-multi-1',
        author: 'portfolio_copilot_planner',
        output: [`Turn ${callCount} response`]
      });
    });

    render(DashboardView);
    const prompts = screen.getAllByTestId('example-prompt');

    // Turn 1
    await fireEvent.click(prompts[0]);
    await waitFor(() => {
      expect(screen.getByText(/Turn 1 response/)).toBeDefined();
    });

    // User turn label uses resolved first name
    const senders = screen.getAllByTestId('message-sender');
    expect(senders[0].textContent?.trim()).toBe('Alex');

    // Turn 2: appends alongside Turn 1 in a multi-turn thread
    const followUpPrompts = screen.getAllByTestId('example-prompt');
    await fireEvent.click(followUpPrompts[1]);
    await waitFor(() => {
      expect(screen.getByText(/Turn 1 response/)).toBeDefined();
      expect(screen.getByText(/Turn 2 response/)).toBeDefined();
    });

    // Clicking New chat resets back to the empty state
    await fireEvent.click(screen.getByTestId('btn-new-chat'));
    await waitFor(() => {
      expect(screen.getByTestId('dashboard-empty-state')).toBeDefined();
      expect(screen.queryByText(/Turn 1 response/)).toBeNull();
    });
  });

  it('preserves streamed agent prose above an HITL approval card', async () => {
    vi.spyOn(apiService, 'streamPlan').mockImplementation(async (_req, onEvent) => {
      onEvent({
        session_id: 'sess_prose_hitl',
        content: { parts: [{ text: 'Your US equities are 6.4% underweight relative to your IPS band.' }] }
      });
      onEvent({
        id: 'int_prose_1',
        invocation_id: 'inv_prose_1',
        session_id: 'sess_prose_hitl',
        kind: 'hitl_approval_request',
        action: {
          action_id: 'act_prose_1',
          session_id: 'sess_prose_hitl',
          type: 'trade',
          ticker: 'VTI',
          side: 'buy',
          quantity: 15,
          rationale: 'Rebalance US equities toward 55% IPS target',
          status: 'pending_approval'
        },
        reviewer_verdict: {
          verdict_id: 'verd_prose_1',
          action_id: 'act_prose_1',
          overall_pass: true,
          requires_human_approval: true,
          rule_results: [{ rule_id: 'ips_band', description: 'Moves closer to IPS target', passed: true }]
        }
      });
    });

    render(DashboardView);
    await fireEvent.click(screen.getAllByTestId('example-prompt')[2]);

    await waitFor(() => {
      expect(screen.getByText(/Your US equities are 6\.4% underweight/)).toBeDefined();
      expect(screen.getByTestId('approval-card')).toBeDefined();
      expect(screen.getByText('Independent Reviewer Verdict')).toBeDefined();
    });
  });

  it('renders the ApprovalCard from an ADK adk_request_input function-call event', async () => {
    // The real HITL request arrives as a function-call whose args.message holds
    // the payload — not as event.output/kind. The card must still render.
    vi.spyOn(apiService, 'streamPlan').mockImplementation(async (_req, onEvent) => {
      onEvent({
        id: 'evt_1',
        invocation_id: 'inv_1',
        content: {
          parts: [
            {
              function_call: {
                id: 'int_fc_1',
                name: 'adk_request_input',
                args: {
                  interruptId: 'int_fc_1',
                  message: JSON.stringify({
                    kind: 'hitl_approval_request',
                    action: {
                      action_id: 'act_fc_1',
                      ticker: 'VTI',
                      side: 'sell',
                      quantity: 25,
                      status: 'drafted',
                      rationale: '{"rationale":"Trim VTI back toward its target band.","supporting_research_refs":[]}'
                    },
                    reviewer_verdict: {
                      verdict_id: 'v_fc_1',
                      overall_pass: true,
                      requires_human_approval: true,
                      rule_results: []
                    }
                  })
                }
              }
            }
          ]
        }
      });
    });

    render(DashboardView);
    await fireEvent.click(screen.getAllByTestId('example-prompt')[0]);

    await waitFor(() => {
      expect(screen.getByTestId('approval-card')).toBeDefined();
      expect(screen.getByText('Action ID: act_fc_1')).toBeDefined();
      expect(screen.getByText('VTI')).toBeDefined();
      // The JSON-encoded rationale is unwrapped to its inner text, not shown raw.
      expect(screen.getByText(/Trim VTI back toward its target band\./)).toBeDefined();
      expect(screen.queryByText(/supporting_research_refs/)).toBeNull();
    });
  });

  // Helper: mock streamPlan to synchronously deliver a HITL approval request
  // and then trigger a plan run so the ApprovalCard is on screen.
  const seedApprovalCard = async (rationale = 'Rebalance rationale') => {
    vi.spyOn(apiService, 'streamPlan').mockImplementation(async (_req, onEvent) => {
      onEvent({
        id: 'int_seed_1',
        invocation_id: 'inv_seed_1',
        session_id: 'sess_seed_1',
        kind: 'hitl_approval_request',
        action: {
          action_id: 'act_seed_1',
          session_id: 'sess_seed_1',
          type: 'trade',
          ticker: 'MSFT',
          side: 'buy',
          quantity: 20,
          rationale,
          status: 'drafted'
        },
        reviewer_verdict: {
          verdict_id: 'verd_seed_1',
          action_id: 'act_seed_1',
          overall_pass: true,
          requires_human_approval: true,
          rule_results: []
        }
      });
    });
    render(DashboardView);
    const prompts = screen.getAllByTestId('example-prompt');
    await fireEvent.click(prompts[0]);
    await waitFor(() => {
      expect(screen.getByTestId('approval-card')).toBeDefined();
    });
  };

  it('allows approving actions and resumes plan via apiService.streamPlanResume', async () => {
    const resumeSpy = vi.spyOn(apiService, 'streamPlanResume').mockResolvedValue();
    await seedApprovalCard();

    const approveBtn = screen.getByTestId('btn-approve');
    await fireEvent.click(approveBtn);

    expect(resumeSpy).toHaveBeenCalledWith(
      expect.objectContaining({
        user_id: 'demo_user',
        payload: { decision: 'approve', user_id: 'demo_user' }
      }),
      expect.any(Function),
      expect.any(Function)
    );

    expect(screen.getByText(/APPROVED: Execution Triggered/i)).toBeDefined();
  });

  it('allows rejecting actions and resumes plan via apiService.streamPlanResume', async () => {
    const resumeSpy = vi.spyOn(apiService, 'streamPlanResume').mockResolvedValue();
    await seedApprovalCard();

    const rejectBtn = screen.getByTestId('btn-reject');
    await fireEvent.click(rejectBtn);

    expect(resumeSpy).toHaveBeenCalledWith(
      expect.objectContaining({
        user_id: 'demo_user',
        payload: {
          decision: 'reject',
          reason: 'User rejected proposed trade',
          user_id: 'demo_user'
        }
      }),
      expect.any(Function),
      expect.any(Function)
    );

    expect(screen.getByText(/REJECTED: Trade Aborted/i)).toBeDefined();
  });

  it('allows editing actions and saves changes via apiService.streamPlanResume', async () => {
    const resumeSpy = vi.spyOn(apiService, 'streamPlanResume').mockResolvedValue();
    await seedApprovalCard('Original rationale');

    const editBtn = screen.getByTestId('btn-edit');
    await fireEvent.click(editBtn);

    const qtyInput = screen.getByTestId('edit-quantity-input');
    await fireEvent.update(qtyInput, '30');

    const saveBtn = screen.getByText('Save Changes');
    await fireEvent.click(saveBtn);

    expect(resumeSpy).toHaveBeenCalledWith(
      expect.objectContaining({
        user_id: 'demo_user',
        payload: {
          decision: 'edit',
          changes: {
            quantity: 30,
            rationale: 'Original rationale'
          },
          user_id: 'demo_user'
        }
      }),
      expect.any(Function),
      expect.any(Function)
    );
  });

  it('reverts status and surfaces error when approve streamPlanResume rejects', async () => {
    vi.spyOn(apiService, 'streamPlanResume').mockRejectedValue(new Error('HTTP 503: upstream unavailable'));
    await seedApprovalCard();

    await fireEvent.click(screen.getByTestId('btn-approve'));

    await waitFor(() => {
      expect(screen.getByText(/\[Action Failed\]: HTTP 503: upstream unavailable/)).toBeDefined();
    });
    // Action status reverted to pending so approval buttons remain available and no false APPROVED banner appears.
    expect(screen.getByTestId('btn-approve')).toBeDefined();
    expect(screen.queryByText(/APPROVED: Execution Triggered/i)).toBeNull();
    expect(screen.queryByText(/\[Approval Recorded\]/)).toBeNull();
  });

  it('reverts status and surfaces error when reject streamPlanResume rejects or emits SSE error', async () => {
    vi.spyOn(apiService, 'streamPlanResume').mockRejectedValue(new Error('Network timeout'));
    await seedApprovalCard();

    await fireEvent.click(screen.getByTestId('btn-reject'));

    await waitFor(() => {
      expect(screen.getByText(/\[Action Failed\]: Network timeout/)).toBeDefined();
    });
    expect(screen.getByTestId('btn-reject')).toBeDefined();
    expect(screen.queryByText(/REJECTED: Trade Aborted/i)).toBeNull();
    expect(screen.queryByText(/\[Rejection Recorded\]/)).toBeNull();

    // Also verify SSE stream error reverts status on reject.
    vi.spyOn(apiService, 'streamPlanResume').mockImplementation(async (_req, onEvent) => {
      onEvent({ error_message: 'Action ownership mismatch' });
    });
    await fireEvent.click(screen.getByTestId('btn-reject'));

    await waitFor(() => {
      expect(screen.getByText(/\[Error\]: Action ownership mismatch/)).toBeDefined();
    });
    expect(screen.getByTestId('btn-reject')).toBeDefined();
    expect(screen.queryByText(/REJECTED: Trade Aborted/i)).toBeNull();
  });

  it('reverts edited action fields and surfaces error when edit streamPlanResume rejects', async () => {
    vi.spyOn(apiService, 'streamPlanResume').mockRejectedValue(new Error('HTTP 500: internal server error'));
    await seedApprovalCard('Original rationale');

    await fireEvent.click(screen.getByTestId('btn-edit'));
    await fireEvent.update(screen.getByTestId('edit-quantity-input'), '99');
    await fireEvent.update(screen.getByTestId('edit-rationale-input'), 'Edited rationale');
    await fireEvent.click(screen.getByText('Save Changes'));

    await waitFor(() => {
      expect(screen.getByText(/\[Action Failed\]: HTTP 500: internal server error/)).toBeDefined();
    });
    // Action quantity and rationale reverted to original values.
    expect(screen.getByText('20')).toBeDefined();
    expect(screen.getByText('Original rationale')).toBeDefined();
    expect(screen.queryByText('Edited rationale')).toBeNull();
    expect(screen.queryByText(/\[Edit Saved\]/)).toBeNull();
  });
});
