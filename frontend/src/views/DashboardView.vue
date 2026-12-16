<!--
 Copyright 2026 Google LLC

 Licensed under the Apache License, Version 2.0 (the "License");
 you may not use this file except in compliance with the License.
 You may obtain a copy of the License at

     http://www.apache.org/licenses/LICENSE-2.0

 Unless required by applicable law or agreed to in writing, software
 distributed under the License is distributed on an "AS IS" BASIS,
 WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 See the License for the specific language governing permissions and
 limitations under the License.
-->

<template>
  <div class="flex flex-col gap-md w-full">
    <h1 class="sr-only">Portfolio Copilot Workspace</h1>

    <!-- Slim Collapsible Portfolio Summary Ribbon -->
    <PortfolioSummaryBar :holdings="holdings" />

    <!-- Centered Copilot-First Multi-Turn Workspace -->
    <section
      class="w-full max-w-4xl mx-auto flex flex-col gap-md"
      aria-label="Copilot conversation"
    >
      <!-- Active Conversation Toolbar -->
      <div
        v-if="messages.length > 0"
        class="flex items-center justify-between gap-sm px-1"
      >
        <div class="flex items-baseline gap-2.5">
          <h2 class="font-sans text-heading font-semibold text-on-surface">Copilot desk</h2>
          <span class="font-sans text-meta text-on-surface-variant tabular-nums">
            {{ turnCount }} {{ turnCount === 1 ? 'turn' : 'turns' }}
          </span>
        </div>
        <Button
          variant="secondary"
          icon="add"
          :disabled="isStreaming"
          data-testid="btn-new-chat"
          @click="startNewChat"
        >
          New chat
        </Button>
      </div>

      <!-- Empty State: Personalized Greeting & Suggested Inquiry Grid -->
      <div
        v-if="messages.length === 0"
        class="flex flex-col gap-lg pt-4 md:pt-8 pb-1"
        data-testid="dashboard-empty-state"
      >
        <header class="flex flex-col gap-2">
          <h2
            class="font-display text-page-title font-medium text-on-background tracking-tight"
            data-testid="welcome-heading"
          >
            {{ welcomeHeading }}
          </h2>
          <p class="font-sans text-body text-on-surface-variant max-w-[60ch]">
            Ask Portfolio Copilot about portfolio drift, spending anomalies, or equity suitability, or draft an IPS-checked trade for review.
          </p>
          <p
            v-if="holdingsLoaded && holdings.positions.length === 0 && holdings.total_value_usd === 0"
            class="font-sans text-meta text-on-surface-variant max-w-[65ch]"
            data-testid="empty-account-hint"
          >
            Your workspace is empty. Upload your statements on
            <a href="/documents" class="font-medium text-primary hover:text-primary-fixed underline underline-offset-2">Documents</a>,
            or download ready-to-use sample files from
            <a
              :href="githubTestdataDirUrl"
              target="_blank"
              rel="noopener noreferrer"
              class="font-medium text-primary hover:text-primary-fixed underline underline-offset-2"
            >GitHub testdata</a>.
          </p>
        </header>

        <div class="flex flex-col gap-2.5">
          <span class="font-sans text-meta font-medium text-on-surface-variant">
            Suggested inquiries
          </span>
          <div class="grid grid-cols-1 sm:grid-cols-2 gap-3">
            <button
              v-for="prompt in examplePrompts"
              :key="prompt"
              type="button"
              class="group bg-surface-container-lowest rounded-xl border border-outline-variant shadow-sheet px-4 py-3.5 text-left font-sans text-body text-on-surface hover:border-primary/40 hover:text-primary flex items-center justify-between gap-3 transition-colors duration-150 ease-desk disabled:opacity-50"
              data-testid="example-prompt"
              :disabled="isStreaming"
              @click="triggerPlan(prompt)"
            >
              <span>{{ prompt }}</span>
              <span
                class="material-symbols-outlined text-[18px] text-outline group-hover:text-primary group-hover:translate-x-0.5 transition-[color,transform] duration-150 ease-desk shrink-0"
                aria-hidden="true"
              >
                arrow_forward
              </span>
            </button>
          </div>
        </div>
      </div>

      <!-- Multi-Turn Messages Stream -->
      <div v-else class="flex flex-col gap-md pb-2" data-testid="chat-stream">
        <article
          v-for="msg in messages"
          :key="msg.id"
          :class="[
            'rounded-xl border flex flex-col gap-3',
            msg.sender === 'agent'
              ? 'bg-surface-container-lowest border-outline-variant shadow-sheet p-md md:p-lg'
              : 'bg-surface-container-low/90 border-outline-variant/80 px-md py-3.5'
          ]"
          data-testid="chat-message"
        >
          <div class="flex items-baseline justify-between gap-sm text-meta">
            <span class="font-semibold text-on-surface" data-testid="message-sender">
              {{ msg.sender === 'agent' ? 'Portfolio Copilot' : userTurnLabel }}
            </span>
            <span class="text-on-surface-variant tabular-nums">{{ msg.timestamp }}</span>
          </div>

          <AnalysisProgress
            v-if="msg.sender === 'agent' && msg.progressActive && msg.progress && msg.progress.length"
            :stages="msg.progress"
            :started-at="msg.startedAt"
          />
          <MarkdownContent
            v-else-if="msg.sender === 'agent' && msg.text"
            :source="msg.text"
          />
          <p
            v-else-if="msg.sender !== 'agent'"
            class="font-sans text-body text-on-surface whitespace-pre-wrap max-w-[65ch]"
          >
            {{ msg.text }}
          </p>

          <div
            v-if="msg.authRequired"
            class="rounded-lg border border-outline-variant bg-surface-container-low/60 p-md flex flex-col gap-3"
            data-testid="auth-required-card"
          >
            <div class="flex items-start gap-2.5">
              <span class="material-symbols-outlined text-primary text-[20px] shrink-0 mt-0.5" aria-hidden="true">
                verified_user
              </span>
              <p class="font-sans text-meta text-on-surface-variant leading-relaxed">
                Sign in with Google to authorize <strong class="text-on-surface">{{ msg.authRequired.serverName }}</strong>.
                You will be returned here and your request will resume automatically.
              </p>
            </div>
            <div class="flex flex-wrap items-center gap-2">
              <a
                v-if="isSafeConsentUrl(msg.authRequired.consentUrl)"
                :href="msg.authRequired.consentUrl"
                class="inline-flex items-center justify-center gap-1.5 px-3.5 py-2 rounded-md bg-primary text-on-primary font-sans text-meta font-semibold hover:bg-primary-container transition-colors duration-150 ease-desk"
                data-testid="btn-authorize-mcp"
              >
                <span>Authorize {{ msg.authRequired.serverName }}</span>
                <span class="material-symbols-outlined text-[16px]" aria-hidden="true">arrow_forward</span>
              </a>
              <Button
                variant="secondary"
                :disabled="isStreaming"
                data-testid="btn-retry-after-auth"
                @click="triggerPlan(lastPrompt)"
              >
                Retry now
              </Button>
            </div>
          </div>

          <ApprovalCard
            v-if="msg.action"
            :action="msg.action"
            :verdict="msg.verdict"
            :broker-connected="brokerConnected"
            @approve="onApproveAction(msg)"
            @reject="onRejectAction(msg)"
            @update="onUpdateAction(msg, $event)"
          />
        </article>
        <div ref="streamEndEl" aria-hidden="true"></div>
      </div>

      <!-- Prompt Composer (sits below inquiries/messages; sticks to bottom on long threads) -->
      <div class="sticky bottom-4 z-20 pt-2">
        <div class="bg-surface-container-lowest rounded-xl border border-outline-variant shadow-nav-scrolled p-3.5 flex flex-col gap-2.5">
          <!-- Compact Follow-up Suggestions Bar (only shown once conversation is active) -->
          <div
            v-if="messages.length > 0"
            class="flex items-center gap-2 overflow-x-auto pb-1 border-b border-outline-variant/60"
            aria-label="Follow-up suggestions"
          >
            <span class="font-sans text-meta text-on-surface-variant shrink-0">Try:</span>
            <button
              v-for="prompt in examplePrompts"
              :key="prompt"
              type="button"
              class="shrink-0 px-2.5 py-1 rounded-md border border-outline-variant bg-surface-container-low/50 hover:bg-surface-container-low hover:text-primary font-sans text-meta text-on-surface transition-colors duration-150 ease-desk disabled:opacity-50"
              data-testid="example-prompt"
              :disabled="isStreaming"
              @click="triggerPlan(prompt)"
            >
              {{ prompt }}
            </button>
          </div>

          <textarea
            v-model="inputPrompt"
            rows="2"
            placeholder="Ask Copilot (e.g. Analyze portfolio drift)..."
            class="w-full px-3.5 py-2.5 text-body rounded-md bg-surface border border-outline-variant font-sans text-on-surface placeholder:text-on-surface-variant/70 resize-y min-h-[68px] transition-colors duration-200 ease-desk focus:border-primary-fixed focus:bg-surface-container-lowest"
            :disabled="isStreaming"
            @keydown.enter.exact.prevent="triggerPlan(inputPrompt)"
          ></textarea>

          <div class="flex items-center justify-between gap-sm">
            <span class="font-sans text-meta text-on-surface-variant hidden sm:inline">
              Enter to run · Shift+Enter for a new line
            </span>
            <Button
              variant="primary"
              class="w-full sm:w-auto sm:ml-auto"
              :disabled="isStreaming"
              data-testid="btn-trigger-plan"
              @click="triggerPlan(inputPrompt)"
            >
              {{ isStreaming ? 'Running...' : 'Run' }}
            </Button>
          </div>
        </div>
      </div>
    </section>
  </div>
</template>

<script setup lang="ts">
import { ref, computed, nextTick, onMounted } from 'vue';
import type { HoldingsSnapshot, ChatMessage, ProposedAction, ReviewerVerdict, ProgressStage } from '../types';
import { apiService } from '../services/api';
import { userIdentity, loadUserIdentity } from '../services/userIdentity';
import PortfolioSummaryBar from '../components/dashboard/PortfolioSummaryBar.vue';
import AnalysisProgress from '../components/dashboard/AnalysisProgress.vue';
import ApprovalCard from '../components/approval/ApprovalCard.vue';
import Button from '../components/common/Button.vue';
import MarkdownContent from '../components/common/MarkdownContent.vue';
import { formatAgentResponse, unwrapRationale } from '../services/agentResponse';
import { startSpan, runWithSpan } from '../services/tracing';
import { GITHUB_TESTDATA_DIR_URL } from '../services/sampleData';

const githubTestdataDirUrl = GITHUB_TESTDATA_DIR_URL;
const holdingsLoaded = ref(false);
const brokerConnected = ref<boolean | null>(null);
const holdings = ref<HoldingsSnapshot>({
  total_value_usd: 0,
  cash_usd: 0,
  as_of: '',
  positions: []
});

const inputPrompt = ref('');
const lastPrompt = ref('');
const isStreaming = ref(false);
const currentSessionId = ref<string | undefined>(undefined);
const currentUserId = computed(() => (userIdentity.value?.user_id || '').trim() || 'demo_user');
const streamEndEl = ref<HTMLElement | null>(null);

const PENDING_AUTH_STORAGE_KEY = 'pc_pending_auth_resume';
const PENDING_AUTH_TTL_MS = 15 * 60 * 1000;
const DEFAULT_STATUS_TEXT = 'Analyzing portfolio and discovering authorized skills...';

interface PendingAuthResume {
  user_id?: string;
  prompt: string;
  session_id?: string;
  server_name?: string;
  expires_at: number;
}

const messages = ref<ChatMessage[]>([]);

const examplePrompts = [
  'Analyze my portfolio drift',
  'Check my spending anomalies',
  'Suggest a rebalance',
  'Should I buy more AAPL?',
  'Is NVDA overvalued?',
  'Should I sell some TSLA?'
];

const userFirstName = computed(() => (userIdentity.value?.first_name || '').trim());
const welcomeHeading = computed(() =>
  userFirstName.value ? `Welcome back, ${userFirstName.value}` : 'Welcome back'
);
const userTurnLabel = computed(() => userFirstName.value || 'You');
const turnCount = computed(() => messages.value.filter((m) => m.sender === 'user').length);

function scrollToBottom() {
  void nextTick(() => {
    if (streamEndEl.value && typeof streamEndEl.value.scrollIntoView === 'function') {
      streamEndEl.value.scrollIntoView({ behavior: 'smooth', block: 'end' });
    }
  });
}

function startNewChat() {
  if (isStreaming.value) return;
  messages.value = [];
  currentSessionId.value = undefined;
  inputPrompt.value = '';
  lastPrompt.value = '';
}

const ALLOWED_CONSENT_HOSTS = new Set([
  'accounts.google.com',
  'agentidentitycredentials.googleapis.com'
]);

function isSafeConsentUrl(raw: string): boolean {
  try {
    const parsed = new URL(raw);
    if (parsed.protocol === 'https:') {
      return ALLOWED_CONSENT_HOSTS.has(parsed.hostname.toLowerCase());
    }
    return import.meta.env.DEV && parsed.protocol === 'http:' && (parsed.hostname === 'localhost' || parsed.hostname === '127.0.0.1');
  } catch {
    return false;
  }
}

function savePendingAuthResume(entry: PendingAuthResume) {
  try {
    const scoped: PendingAuthResume = {
      ...entry,
      user_id: entry.user_id || currentUserId.value
    };
    window.localStorage.setItem(PENDING_AUTH_STORAGE_KEY, JSON.stringify(scoped));
  } catch {
    // Ignore storage quota / private-browsing errors
  }
}

function consumePendingAuthResume(expectedUserId: string): PendingAuthResume | null {
  try {
    const raw = window.localStorage.getItem(PENDING_AUTH_STORAGE_KEY);
    if (!raw) return null;
    window.localStorage.removeItem(PENDING_AUTH_STORAGE_KEY);
    const parsed = JSON.parse(raw) as PendingAuthResume;
    if (!parsed?.prompt || (parsed.expires_at && Date.now() > parsed.expires_at)) {
      return null;
    }
    const expected = expectedUserId.trim();
    const entryUserId = (parsed.user_id || '').trim();
    if (!expected || !entryUserId || entryUserId !== expected) {
      return null;
    }
    return parsed;
  } catch {
    return null;
  }
}

onMounted(async () => {
  const identityPromise = loadUserIdentity();
  void apiService
    .getAlpacaBrokerStatus()
    .then((st) => {
      brokerConnected.value = Boolean(st?.connected);
    })
    .catch(() => {
      // Leave null if unavailable (e.g. offline tests); backend still enforces fail-closed.
    });
  try {
    const data = await apiService.getHoldings();
    holdings.value = data;
  } catch {
    // Fallback initialized above
  } finally {
    holdingsLoaded.value = true;
  }

  const params = new URLSearchParams(window.location.search);
  if (params.get('auth_finalized') === '1') {
    window.history.replaceState({}, '', window.location.pathname);
    await identityPromise;
    const localPending = consumePendingAuthResume(currentUserId.value);
    const serverPending = await apiService.consumeAuthResume().catch(() => null);
    const pending = serverPending?.prompt ? serverPending : localPending;
    if (pending) {
      if (pending.session_id) {
        currentSessionId.value = pending.session_id;
      }
      await triggerPlan(pending.prompt, 'Authorization complete — resuming your request...');
    }
  }
});

function formatTime(): string {
  const now = new Date();
  return now.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
}

function asHitlRequest(v: any): any {
  if (!v) return null;
  if (typeof v === 'string') {
    try {
      const parsed = JSON.parse(v);
      return parsed?.kind === 'hitl_approval_request' ? parsed : null;
    } catch {
      return null;
    }
  }
  if (typeof v === 'object' && v.kind === 'hitl_approval_request') return v;
  return null;
}

function extractHITLPayload(event: Record<string, any>): {
  action: ProposedAction;
  verdict?: ReviewerVerdict;
  interruptId?: string;
} | null {
  let raw: any = null;
  let interruptId: string | undefined;

  if (event.kind === 'hitl_approval_request') {
    raw = event;
  } else {
    raw = asHitlRequest(event.output);
  }

  if (!raw && event.content?.parts) {
    for (const part of event.content.parts) {
      raw = asHitlRequest(part.text);
      if (raw) break;
      const fc = part.function_call;
      if (fc?.args) {
        raw = asHitlRequest(fc.args.message) || asHitlRequest(fc.args);
        if (raw) {
          interruptId = fc.id || fc.args.interruptId || fc.args.interrupt_id;
          break;
        }
      }
    }
  }

  if (!raw && event.actions?.requested_tool_confirmations) {
    for (const val of Object.values(event.actions.requested_tool_confirmations) as any[]) {
      if (val?.kind === 'hitl_approval_request') {
        raw = val;
        break;
      }
    }
  }

  if (raw && raw.action) {
    const action = { ...raw.action };
    if (action.rationale !== undefined && action.rationale !== null) {
      action.rationale = unwrapRationale(action.rationale);
    }
    return {
      action,
      verdict: raw.reviewer_verdict,
      interruptId
    };
  }
  return null;
}

function upsertProgress(msg: ChatMessage, event: Record<string, any>) {
  const incoming: ProgressStage = {
    stage: String(event.stage ?? ''),
    label: String(event.label ?? event.stage ?? ''),
    status: event.status,
    detail: event.detail
  };
  const existing = msg.progress ? [...msg.progress] : [];
  const idx = existing.findIndex((s) => s.stage === incoming.stage);
  if (idx >= 0) existing[idx] = incoming;
  else existing.push(incoming);
  msg.progress = existing;
  msg.progressActive = true;
  if (!msg.startedAt) msg.startedAt = Date.now();
}

function isPlaceholderStatus(text: string): boolean {
  const trimmed = text.trim();
  return (
    trimmed === '' ||
    trimmed === DEFAULT_STATUS_TEXT ||
    trimmed === 'Authorization complete — resuming your request...'
  );
}

function handleStreamEvent(event: Record<string, any>, currentMsg: ChatMessage) {
  if (event.session_id) {
    currentMsg.session_id = event.session_id;
    currentSessionId.value = event.session_id;
  }

  if (event.kind === 'progress' && event.stage) {
    upsertProgress(currentMsg, event);
    return;
  }

  if (event.kind === 'auth_required') {
    const serverName = String(event.server_name || 'the connected service');
    const consentUrl = String(event.consent_url || '');
    currentMsg.progressActive = false;
    currentMsg.text = String(event.message || `Authorization is required to access ${serverName}.`);
    currentMsg.authRequired = { serverName, consentUrl };
    if (lastPrompt.value) {
      savePendingAuthResume({
        user_id: currentUserId.value,
        prompt: lastPrompt.value,
        session_id: event.session_id || currentSessionId.value,
        server_name: serverName,
        expires_at: Date.now() + PENDING_AUTH_TTL_MS
      });
    }
    scrollToBottom();
    return;
  }

  if (event.error || event.error_message) {
    currentMsg.text += `\n[Error]: ${event.error_message || event.error}`;
    return;
  }

  const hitl = extractHITLPayload(event);
  if (hitl) {
    currentMsg.progressActive = false;
    currentMsg.action = hitl.action;
    currentMsg.verdict = hitl.verdict;
    currentMsg.invocation_id = event.invocation_id;
    currentMsg.interrupt_id = hitl.interruptId || event.id;
    if (event.session_id) {
      currentMsg.session_id = event.session_id;
      currentSessionId.value = event.session_id;
    }
    if (isPlaceholderStatus(currentMsg.text)) {
      currentMsg.text = `Drafted proposed action ${hitl.action.action_id} for ${hitl.action.side || 'TRADE'} ${hitl.action.ticker || ''}. Review and approve below.`;
    }
    scrollToBottom();
    return;
  }

  const isInternalNode =
    event.author === 'get_skills' ||
    event.node_info?.path?.includes('get_skills') ||
    event.author?.includes('get_skills');

  if (!isInternalNode) {
    if (event.output !== undefined && event.output !== null) {
      const formatted = formatAgentResponse(event.output);
      if (formatted) {
        currentMsg.text = formatted;
      }
    } else if (event.content?.parts) {
      const text = event.content.parts.map((p: any) => p.text || '').join('');
      if (text) {
        const formatted = formatAgentResponse(text);
        if (formatted) {
          currentMsg.text = formatted;
        }
      }
    }
  }
}

async function triggerPlan(promptText?: string, initialStatusText?: string) {
  const text = (promptText || 'Analyze my portfolio drift and suggest rebalancing').trim();
  if (!text) return;
  inputPrompt.value = '';
  lastPrompt.value = text;

  const userMsg: ChatMessage = {
    id: `msg-${Date.now()}-${messages.value.length}-user`,
    sender: 'user',
    text,
    timestamp: formatTime()
  };
  messages.value.push(userMsg);

  const newAgentMsg: ChatMessage = {
    id: `msg-${Date.now()}-${messages.value.length}-agent`,
    sender: 'agent',
    text: initialStatusText || DEFAULT_STATUS_TEXT,
    timestamp: formatTime(),
    session_id: currentSessionId.value
  };
  messages.value.push(newAgentMsg);
  const agentMsg = messages.value[messages.value.length - 1];
  scrollToBottom();

  isStreaming.value = true;
  try {
    await runWithSpan(
      startSpan('planning_turn_triggered', {
        'user.id': currentUserId.value,
        'prompt.length': text.length,
        'session.id': currentSessionId.value || ''
      }),
      () =>
        apiService.streamPlan(
          {
            user_id: currentUserId.value,
            message: text,
            session_id: currentSessionId.value
          },
          (event) => handleStreamEvent(event, agentMsg),
          (err) => {
            agentMsg.text += `\n[Stream Error]: ${err.message || err}`;
          }
        )
    );
  } catch (err: any) {
    agentMsg.text += `\n[Request Failed]: ${err.message || err}`;
  } finally {
    isStreaming.value = false;
    agentMsg.progressActive = false;
    scrollToBottom();
  }
}

async function runHitlResume(
  msg: ChatMessage,
  decision: 'approve' | 'reject' | 'edit',
  payload: Record<string, any>,
  rollback: () => void
) {
  let hadError = false;
  isStreaming.value = true;
  try {
    await runWithSpan(
      startSpan('hitl_decision_submitted', { decision, 'action.id': msg.action?.action_id || '' }),
      () =>
        apiService.streamPlanResume(
          {
            user_id: currentUserId.value,
            session_id: msg.session_id || currentSessionId.value || '',
            invocation_id: msg.invocation_id || '',
            interrupt_id: msg.interrupt_id || '',
            payload
          },
          (event) => {
            if (event.error || event.error_message) {
              hadError = true;
            }
            handleStreamEvent(event, msg);
          },
          (err) => {
            hadError = true;
            msg.text += `\n[Resume Error]: ${err.message || err}`;
          }
        )
    );
    if (hadError) {
      rollback();
    }
  } catch (err: any) {
    rollback();
    msg.text += `\n[Action Failed]: ${err?.message || err}`;
  } finally {
    isStreaming.value = false;
    msg.progressActive = false;
  }
}

async function onApproveAction(msg: ChatMessage) {
  const prevStatus = msg.action?.status;
  if (msg.action) {
    msg.action.status = 'APPROVED';
  }
  await runHitlResume(
    msg,
    'approve',
    {
      decision: 'approve',
      user_id: currentUserId.value
    },
    () => {
      if (msg.action && prevStatus !== undefined) {
        msg.action.status = prevStatus;
      }
    }
  );
}

async function onRejectAction(msg: ChatMessage) {
  const prevStatus = msg.action?.status;
  if (msg.action) {
    msg.action.status = 'REJECTED';
  }
  await runHitlResume(
    msg,
    'reject',
    {
      decision: 'reject',
      reason: 'User rejected proposed trade',
      user_id: currentUserId.value
    },
    () => {
      if (msg.action && prevStatus !== undefined) {
        msg.action.status = prevStatus;
      }
    }
  );
}

async function onUpdateAction(msg: ChatMessage, updated: ProposedAction) {
  const prevAction = msg.action ? { ...msg.action } : undefined;
  msg.action = updated;
  await runHitlResume(
    msg,
    'edit',
    {
      decision: 'edit',
      changes: {
        quantity: updated.quantity,
        rationale: updated.rationale
      },
      user_id: currentUserId.value
    },
    () => {
      msg.action = prevAction;
    }
  );
}
</script>
