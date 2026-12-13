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
  <div
    :class="[
      'bg-surface-container-lowest rounded-xl border border-outline-variant border-l-4 shadow-sheet p-md md:p-lg flex flex-col gap-md transition-colors duration-200 ease-desk',
      accentBorderClass
    ]"
    data-testid="approval-card"
  >
    <!-- Header -->
    <div class="flex items-start sm:items-center justify-between gap-sm border-b border-outline-variant/80 pb-3 flex-wrap">
      <div class="flex items-center gap-2.5 min-w-0">
        <span :class="['material-symbols-outlined text-[20px] shrink-0', headerIconColorClass]" aria-hidden="true">
          {{ headerIcon }}
        </span>
        <div class="min-w-0">
          <h3 class="font-sans text-body font-semibold text-on-surface leading-snug">
            {{ headerTitle }}
          </h3>
          <span class="font-sans text-meta text-on-surface-variant tabular-nums block truncate">
            Action ID: {{ action.action_id }}
          </span>
        </div>
      </div>

      <div class="flex items-center gap-2 shrink-0">
        <StatusPill :status="currentStatusBadge" />
        <button
          v-if="!isPending"
          type="button"
          class="inline-flex items-center gap-1 px-2.5 py-1 rounded-md border border-outline-variant bg-surface-container-lowest hover:bg-surface-container-low font-sans text-meta font-medium text-on-surface-variant hover:text-on-surface transition-colors duration-150 ease-desk"
          :aria-expanded="showCompletedDetails"
          data-testid="btn-toggle-completed-details"
          @click="showCompletedDetails = !showCompletedDetails"
        >
          <span>{{ showCompletedDetails ? 'Hide details' : 'Details' }}</span>
          <span
            class="material-symbols-outlined text-[16px] transition-transform duration-150 ease-desk"
            :class="{ 'rotate-180': showCompletedDetails }"
            aria-hidden="true"
          >
            expand_more
          </span>
        </button>
      </div>
    </div>

    <!-- Compact Completed Summary Strip (when collapsed) -->
    <div
      v-if="!isPending && !showCompletedDetails"
      class="flex flex-wrap items-center justify-between gap-sm rounded-lg border border-outline-variant/70 bg-surface-container-low/40 px-3.5 py-2.5 tabular-nums"
      data-testid="completed-compact-summary"
    >
      <div class="flex flex-wrap items-center gap-2 font-sans text-body">
        <span
          :class="[
            'font-semibold uppercase',
            isBuySide ? 'text-on-tertiary-container' : 'text-error'
          ]"
        >
          {{ action.side || 'buy' }}
        </span>
        <span class="font-semibold text-on-surface">{{ action.quantity || 0 }}</span>
        <span class="font-semibold text-on-surface">{{ action.ticker || 'N/A' }}</span>
        <span v-if="formattedOrderType" class="text-meta text-on-surface-variant">
          · {{ formattedOrderType }}
        </span>
        <span v-if="formattedEstimatedValue" class="text-meta text-on-surface-variant">
          · Est. {{ formattedEstimatedValue }}
        </span>
      </div>
      <span v-if="verdict" class="font-sans text-meta text-on-surface-variant">
        {{ verdictSummaryText }}
      </span>
    </div>

    <!-- Full Card Body (always visible when pending, or when completed card is expanded) -->
    <template v-if="isPending || showCompletedDetails">
      <!-- Hero Trade Ticket Grid -->
      <div
        v-if="!isEditing"
        :class="[
          'grid divide-y sm:divide-y-0 sm:divide-x divide-outline-variant rounded-lg border border-outline-variant bg-surface-container-low/40 tabular-nums overflow-hidden',
          ticketGridClass
        ]"
        data-testid="trade-ticket-grid"
      >
        <div class="p-3.5">
          <span class="font-sans text-meta text-on-surface-variant block mb-0.5">Ticker</span>
          <span class="font-sans text-heading font-semibold text-on-surface">{{ action.ticker || 'N/A' }}</span>
        </div>
        <div class="p-3.5">
          <span class="font-sans text-meta text-on-surface-variant block mb-0.5">Side</span>
          <span
            :class="[
              'font-sans text-heading font-semibold uppercase',
              isBuySide ? 'text-on-tertiary-container' : 'text-error'
            ]"
          >
            {{ action.side || 'buy' }}
          </span>
        </div>
        <div class="p-3.5">
          <span class="font-sans text-meta text-on-surface-variant block mb-0.5">Quantity</span>
          <span class="font-sans text-heading font-semibold text-on-surface">{{ action.quantity || 0 }}</span>
        </div>
        <div v-if="formattedOrderType" class="p-3.5">
          <span class="font-sans text-meta text-on-surface-variant block mb-0.5">Order type</span>
          <span class="font-sans text-body font-semibold text-on-surface">{{ formattedOrderType }}</span>
        </div>
        <div v-if="formattedEstimatedValue" class="p-3.5">
          <span class="font-sans text-meta text-on-surface-variant block mb-0.5">Estimated value</span>
          <span class="font-sans text-body font-semibold text-on-surface block">{{ formattedEstimatedValue }}</span>
          <span v-if="formattedEstimatedPrice" class="font-sans text-meta text-on-surface-variant">
            @ {{ formattedEstimatedPrice }}
          </span>
        </div>
      </div>

      <!-- Edit Form State -->
      <div
        v-else
        class="flex flex-col gap-3 bg-surface-container-low/60 p-md rounded-lg border border-outline-variant/80"
        data-testid="edit-form"
      >
        <div class="flex flex-col gap-1">
          <label class="font-sans text-meta font-medium text-on-surface-variant">Quantity</label>
          <input
            v-model.number="editQuantity"
            type="number"
            class="w-full px-3 py-2 rounded-md bg-surface-container-lowest border border-outline-variant font-sans text-body text-on-surface tabular-nums"
            data-testid="edit-quantity-input"
          />
        </div>
        <div class="flex flex-col gap-1">
          <label class="font-sans text-meta font-medium text-on-surface-variant">Rationale</label>
          <textarea
            v-model="editRationale"
            rows="3"
            class="w-full px-3 py-2 rounded-md bg-surface-container-lowest border border-outline-variant font-sans text-body text-on-surface"
            data-testid="edit-rationale-input"
          ></textarea>
        </div>
        <div class="flex items-center gap-2 pt-1">
          <Button variant="primary" @click="saveEdit">Save Changes</Button>
          <Button variant="secondary" @click="cancelEdit">Cancel</Button>
        </div>
      </div>

      <!-- Rationale -->
      <div v-if="action.rationale && !isEditing" class="flex flex-col gap-1">
        <span class="font-sans text-meta font-semibold text-on-surface">Trade rationale</span>
        <p class="font-sans text-body text-on-surface-variant max-w-[65ch]">
          {{ action.rationale }}
        </p>
      </div>

      <!-- Independent Reviewer Verdict & IPS Policy Checklist -->
      <div
        v-if="verdict"
        class="rounded-lg border border-outline-variant bg-surface-container-low/35 overflow-hidden"
        data-testid="reviewer-verdict-section"
      >
        <div class="px-md py-3 bg-surface-container-low/70 border-b border-outline-variant/80 flex items-center justify-between gap-sm flex-wrap">
          <div class="flex items-center gap-2 min-w-0">
            <span
              :class="[
                'material-symbols-outlined text-[18px] shrink-0',
                verdict.overall_pass ? 'text-on-tertiary-container' : 'text-error'
              ]"
              aria-hidden="true"
            >
              {{ verdict.overall_pass ? 'fact_check' : 'gpp_maybe' }}
            </span>
            <div class="min-w-0">
              <span class="font-sans text-meta font-semibold text-on-surface block">
                Independent Reviewer Verdict
              </span>
              <span class="font-sans text-meta text-on-surface-variant block">
                {{ verdictSummaryText }}
                <template v-if="verdict.ips_version_checked_against?.version">
                  · IPS v{{ verdict.ips_version_checked_against.version }}
                </template>
              </span>
            </div>
          </div>
          <StatusPill
            :status="verdict.overall_pass ? 'PASS' : 'VIOLATION'"
            :label="verdict.overall_pass ? 'PASS' : 'FAIL'"
          />
        </div>

        <div
          v-if="verdict.rule_results && verdict.rule_results.length > 0"
          class="px-md py-2 divide-y divide-outline-variant/60 bg-surface-container-lowest"
        >
          <div
            v-for="rule in verdict.rule_results"
            :key="rule.rule_id"
            class="flex items-start justify-between gap-md py-2.5"
            data-testid="rule-item"
          >
            <div class="min-w-0">
              <span class="font-sans text-meta font-medium text-on-surface block">{{ rule.description }}</span>
              <span v-if="rule.detail" class="font-sans text-meta text-on-surface-variant block mt-0.5">
                {{ rule.detail }}
              </span>
            </div>
            <StatusPill
              class="shrink-0"
              :status="rule.passed ? 'PASS' : 'VIOLATION'"
              :label="rule.passed ? 'PASS' : 'FAIL'"
            />
          </div>
        </div>
      </div>
    </template>

    <!-- Optional Brokerage Guidance (when user has not connected their own Alpaca paper key) -->
    <div
      v-if="isPending && brokerConnected === false"
      class="rounded-lg border border-secondary-fixed-dim bg-secondary-fixed/50 px-md py-3 flex flex-col sm:flex-row sm:items-center justify-between gap-2.5"
      data-testid="broker-not-connected-banner"
    >
      <div class="flex items-start gap-2.5">
        <span class="material-symbols-outlined text-on-secondary-fixed text-[18px] shrink-0 mt-0.5" aria-hidden="true">
          account_balance
        </span>
        <p class="font-sans text-meta text-on-secondary-fixed">
          Connect your Alpaca paper API key to execute trades — analysis and IPS review work without it.
        </p>
      </div>
      <a
        href="/profile?tab=brokerage"
        class="inline-flex items-center gap-1 font-sans text-meta font-semibold text-primary hover:text-primary-fixed underline underline-offset-2 shrink-0"
        data-testid="link-connect-broker"
      >
        <span>Connect in Profile</span>
        <span class="material-symbols-outlined text-[15px]" aria-hidden="true">arrow_forward</span>
      </a>
    </div>

    <!-- Footer Actions (Pending State) -->
    <div
      v-if="isPending"
      class="flex flex-col sm:flex-row sm:items-center justify-between gap-3 pt-3 border-t border-outline-variant/80"
      data-testid="action-buttons"
    >
      <span class="font-sans text-meta text-on-surface-variant">
        {{
          !canApprove
            ? 'Approval is blocked until IPS compliance checks pass — edit or reject this trade.'
            : brokerConnected === false
              ? 'Connect your Alpaca paper key in Profile to enable execution, or reject this trade.'
              : 'Human confirmation is required before paper order execution.'
        }}
      </span>
      <div class="flex flex-wrap items-center justify-end gap-2">
        <Button variant="secondary" icon="edit" data-testid="btn-edit" @click="startEdit">
          Edit
        </Button>
        <Button variant="danger" icon="close" data-testid="btn-reject" @click="onReject">
          Reject
        </Button>
        <Button
          variant="approval"
          icon="check"
          :disabled="!canApprove || brokerConnected === false"
          data-testid="btn-approve"
          @click="onApprove"
        >
          Approve Trade
        </Button>
      </div>
    </div>

    <!-- Completed State Banner -->
    <div
      v-else
      :class="[
        'px-3.5 py-2.5 rounded-md border flex items-center justify-between font-sans text-meta font-semibold',
        isApproved
          ? 'bg-tertiary-fixed/60 border-tertiary-fixed-dim text-on-tertiary-fixed'
          : 'bg-error-container/70 border-error/25 text-on-error-container'
      ]"
      data-testid="completed-banner"
    >
      <span>Status: {{ isApproved ? 'APPROVED: Execution Triggered' : 'REJECTED: Trade Aborted' }}</span>
      <span class="material-symbols-outlined text-[18px]" aria-hidden="true">
        {{ isApproved ? 'done_all' : 'block' }}
      </span>
    </div>
  </div>
</template>

<script setup lang="ts">
import { ref, computed, watch } from 'vue';
import type { ProposedAction, ReviewerVerdict } from '../../types';
import StatusPill from '../common/StatusPill.vue';
import Button from '../common/Button.vue';

const props = withDefaults(
  defineProps<{
    action: ProposedAction;
    verdict?: ReviewerVerdict;
    brokerConnected?: boolean | null;
  }>(),
  {
    brokerConnected: null
  }
);

const emit = defineEmits<{
  (e: 'approve', action: ProposedAction): void;
  (e: 'reject', action: ProposedAction): void;
  (e: 'update', action: ProposedAction): void;
}>();

const isEditing = ref(false);
const editQuantity = ref(props.action.quantity || 0);
const editRationale = ref(props.action.rationale || '');
const showCompletedDetails = ref(false);

const isPending = computed(() => {
  const s = (props.action.status || '').toLowerCase();
  return (
    s === 'drafted' ||
    s === 'pending' ||
    s === 'pending_approval' ||
    s === 'reviewed_pass'
  );
});

watch(isPending, (pending, prevPending) => {
  if (prevPending && !pending) {
    showCompletedDetails.value = false;
    isEditing.value = false;
  }
});

const isApproved = computed(() => {
  const s = (props.action.status || '').toLowerCase();
  return s === 'approved' || s === 'executed';
});

const canApprove = computed(() => {
  if (props.verdict && !props.verdict.overall_pass) {
    return false;
  }
  if (props.action.review_overall_pass === false) {
    return false;
  }
  return true;
});

const isBuySide = computed(() => (props.action.side || '').toLowerCase() === 'buy');

const currentStatusBadge = computed(() => {
  const s = (props.action.status || '').toLowerCase();
  if (s === 'approved' || s === 'executed') return 'APPROVED';
  if (s === 'rejected' || s === 'reviewed_fail' || s === 'failed') return 'REJECTED';
  return 'PENDING';
});

const accentBorderClass = computed(() => {
  if (!isPending.value) {
    return isApproved.value ? 'border-l-tertiary' : 'border-l-error';
  }
  if (props.verdict && !props.verdict.overall_pass) {
    return 'border-l-error';
  }
  return 'border-l-primary';
});

const headerIcon = computed(() => {
  if (!isPending.value) {
    return isApproved.value ? 'task_alt' : 'cancel';
  }
  return 'verified_user';
});

const headerIconColorClass = computed(() => {
  if (!isPending.value) {
    return isApproved.value ? 'text-on-tertiary-container' : 'text-error';
  }
  return props.verdict && !props.verdict.overall_pass ? 'text-error' : 'text-primary';
});

const headerTitle = computed(() => {
  if (!isPending.value) {
    return isApproved.value ? 'Trade approved' : 'Trade rejected';
  }
  return 'Proposed trade awaiting approval';
});

const formattedOrderType = computed(() => {
  const raw = (props.action.order_type || '').trim();
  if (!raw) return '';
  return raw.charAt(0).toUpperCase() + raw.slice(1).toLowerCase();
});

const estimatedValueNumber = computed<number | null>(() => {
  if (typeof props.action.estimated_value_usd === 'number' && props.action.estimated_value_usd > 0) {
    return props.action.estimated_value_usd;
  }
  if (
    typeof props.action.estimated_price_usd === 'number' &&
    props.action.estimated_price_usd > 0 &&
    typeof props.action.quantity === 'number' &&
    props.action.quantity > 0
  ) {
    return props.action.estimated_price_usd * props.action.quantity;
  }
  return null;
});

const formattedEstimatedValue = computed(() => {
  if (estimatedValueNumber.value === null) return '';
  return `$${estimatedValueNumber.value.toLocaleString('en-US', {
    minimumFractionDigits: 2,
    maximumFractionDigits: 2
  })}`;
});

const formattedEstimatedPrice = computed(() => {
  if (typeof props.action.estimated_price_usd !== 'number' || props.action.estimated_price_usd <= 0) {
    return '';
  }
  return `$${props.action.estimated_price_usd.toLocaleString('en-US', {
    minimumFractionDigits: 2,
    maximumFractionDigits: 2
  })}`;
});

const ticketGridClass = computed(() => {
  const cols = 3 + (formattedOrderType.value ? 1 : 0) + (formattedEstimatedValue.value ? 1 : 0);
  if (cols >= 5) return 'grid-cols-2 sm:grid-cols-5';
  if (cols === 4) return 'grid-cols-2 sm:grid-cols-4';
  return 'grid-cols-3';
});

const verdictSummaryText = computed(() => {
  const v = props.verdict;
  if (!v) return '';
  const rules = v.rule_results || [];
  const total = rules.length;
  const failed = rules.filter((r) => !r.passed).length;
  if (total === 0) {
    return v.overall_pass ? 'Compliance audit passed' : 'Compliance audit flagged an issue';
  }
  if (v.overall_pass && failed === 0) {
    return `${total} of ${total} IPS policy checks passed`;
  }
  return `${failed} of ${total} IPS policy checks failed`;
});

function startEdit() {
  editQuantity.value = props.action.quantity || 0;
  editRationale.value = props.action.rationale || '';
  isEditing.value = true;
}

function saveEdit() {
  isEditing.value = false;
  const updatedAction: ProposedAction = {
    ...props.action,
    quantity: editQuantity.value,
    rationale: editRationale.value
  };
  emit('update', updatedAction);
}

function cancelEdit() {
  isEditing.value = false;
}

function onApprove() {
  if (!canApprove.value || props.brokerConnected === false) {
    return;
  }
  emit('approve', { ...props.action, status: 'approved' });
}

function onReject() {
  emit('reject', { ...props.action, status: 'rejected' });
}
</script>
