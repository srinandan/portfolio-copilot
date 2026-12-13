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
  <section
    class="bg-surface-container-lowest rounded-xl p-lg border border-outline-variant shadow-sheet flex flex-col gap-md"
    data-testid="brokerage-section"
  >
    <div class="flex flex-col sm:flex-row sm:items-center justify-between gap-3 border-b border-outline-variant pb-3">
      <div class="flex flex-col gap-0.5">
        <h2 class="font-sans text-heading font-semibold text-on-surface">
          Alpaca Paper Trading (Optional)
        </h2>
        <p class="font-sans text-meta text-on-surface-variant max-w-[65ch]">
          Only needed if you want to execute approved paper trades. Portfolio analysis, drift checks, spending insights, IPS review, and trade drafting work without connecting Alpaca.
        </p>
      </div>
      <span
        class="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-md font-sans text-meta font-semibold border shrink-0 self-start sm:self-center"
        :class="[
          status?.connected
            ? 'bg-tertiary-fixed text-on-tertiary-fixed border-tertiary-fixed-dim'
            : 'bg-surface-container-low text-on-surface-variant border-outline-variant'
        ]"
        data-testid="badge-broker-status"
      >
        <span class="material-symbols-outlined text-[16px]" aria-hidden="true">
          {{ status?.connected ? 'check_circle' : 'link_off' }}
        </span>
        <span>{{ status?.connected ? 'Connected · Paper' : 'Not connected' }}</span>
      </span>
    </div>

    <div
      v-if="feedbackSuccess"
      class="px-md py-3 rounded-lg bg-tertiary-fixed/50 border border-tertiary-fixed-dim text-on-tertiary-fixed flex items-center justify-between gap-md"
      data-testid="broker-save-success"
    >
      <div class="flex items-center gap-2.5">
        <span class="material-symbols-outlined text-on-tertiary-container text-[20px]" aria-hidden="true">check_circle</span>
        <span class="font-sans text-body font-medium">{{ feedbackSuccess }}</span>
      </div>
      <button type="button" class="font-sans text-meta font-medium hover:underline shrink-0" @click="feedbackSuccess = null">
        Dismiss
      </button>
    </div>

    <div
      v-if="feedbackError"
      class="px-md py-3 rounded-lg bg-error-container border border-error/30 text-on-error-container flex items-center justify-between gap-md"
      data-testid="broker-save-error"
    >
      <div class="flex items-center gap-2.5">
        <span class="material-symbols-outlined text-error text-[20px]" aria-hidden="true">error</span>
        <span class="font-sans text-body font-medium">{{ feedbackError }}</span>
      </div>
      <button type="button" class="font-sans text-meta font-medium hover:underline shrink-0" @click="feedbackError = null">
        Dismiss
      </button>
    </div>

    <div
      v-if="status && !status.encryption_configured"
      class="px-md py-3 rounded-lg bg-secondary-fixed/60 border border-secondary-fixed-dim text-on-secondary-fixed font-sans text-meta"
      data-testid="broker-encryption-warning"
    >
      Per-user brokerage credential encryption is not configured on this server. Trade execution is disabled until an administrator sets <code class="font-mono">BROKER_KMS_KEY_NAME</code>.
    </div>

    <!-- Connected Account Summary -->
    <div
      v-if="status?.connected"
      class="rounded-lg border border-outline-variant bg-surface-container-low/40 p-md flex flex-col sm:flex-row sm:items-center justify-between gap-md"
      data-testid="broker-connected-card"
    >
      <div class="grid grid-cols-1 sm:grid-cols-3 gap-md flex-1 tabular-nums">
        <div class="flex flex-col gap-0.5">
          <span class="font-sans text-meta text-on-surface-variant">Paper API Key</span>
          <span class="font-sans text-body font-semibold text-on-surface" data-testid="broker-key-hint">
            {{ status.key_hint || '••••' }}
          </span>
        </div>
        <div v-if="status.account_number" class="flex flex-col gap-0.5">
          <span class="font-sans text-meta text-on-surface-variant">Paper Account</span>
          <span class="font-sans text-body font-semibold text-on-surface" data-testid="broker-account-number">
            {{ status.account_number }}
          </span>
        </div>
        <div v-if="status.account_status" class="flex flex-col gap-0.5">
          <span class="font-sans text-meta text-on-surface-variant">Status</span>
          <span class="font-sans text-body font-semibold text-on-tertiary-container">
            {{ status.account_status }}
          </span>
        </div>
      </div>

      <button
        type="button"
        class="px-3.5 py-2 rounded-md border border-error/40 text-error hover:bg-error-container/60 font-sans text-meta font-medium transition-colors duration-150 ease-desk inline-flex items-center gap-1.5 self-start sm:self-center disabled:opacity-50"
        :disabled="isSubmitting"
        data-testid="btn-disconnect-broker"
        @click="handleDisconnect"
      >
        <span class="material-symbols-outlined text-[16px]" aria-hidden="true">link_off</span>
        <span>Disconnect</span>
      </button>
    </div>

    <!-- Connect / Rotate Key Form -->
    <div class="flex flex-col gap-md">
      <p class="font-sans text-meta text-on-surface-variant">
        Generate a free Paper Trading API key from your
        <a
          href="https://app.alpaca.markets/paper/dashboard/overview"
          target="_blank"
          rel="noopener noreferrer"
          class="font-medium text-primary hover:text-primary-fixed underline underline-offset-2"
        >Alpaca Paper Dashboard</a>.
        Keys are verified against <code class="font-mono text-[0.8em]">paper-api.alpaca.markets</code> (live trading keys are rejected) and encrypted per user with Cloud KMS before base64 storage in Firestore. Neither AI agent can access your key.
      </p>

      <div class="grid grid-cols-1 md:grid-cols-2 gap-md">
        <div class="flex flex-col gap-1.5">
          <label for="alpaca-key-id" class="font-sans text-meta font-medium text-on-surface">
            Alpaca Paper API Key ID
          </label>
          <input
            id="alpaca-key-id"
            v-model="apiKeyId"
            type="text"
            autocomplete="off"
            spellcheck="false"
            placeholder="PK..."
            class="w-full px-3 py-2 rounded-md bg-surface border border-outline-variant font-sans text-body text-on-surface focus:border-primary-fixed focus:bg-surface-container-lowest"
            :disabled="isSubmitting || (status !== null && !status.encryption_configured)"
            data-testid="input-alpaca-key-id"
          />
        </div>

        <div class="flex flex-col gap-1.5">
          <label for="alpaca-key-secret" class="font-sans text-meta font-medium text-on-surface">
            Alpaca Paper API Secret
          </label>
          <input
            id="alpaca-key-secret"
            v-model="apiSecret"
            type="password"
            autocomplete="new-password"
            spellcheck="false"
            placeholder="Enter paper API secret"
            class="w-full px-3 py-2 rounded-md bg-surface border border-outline-variant font-sans text-body text-on-surface focus:border-primary-fixed focus:bg-surface-container-lowest"
            :disabled="isSubmitting || (status !== null && !status.encryption_configured)"
            data-testid="input-alpaca-secret"
          />
        </div>
      </div>

      <div class="flex items-center justify-end gap-3">
        <button
          type="button"
          class="px-4 py-2.5 font-sans text-body font-medium bg-primary text-on-primary hover:bg-primary-container rounded-md transition-colors duration-150 ease-desk inline-flex items-center gap-2 disabled:opacity-50"
          :disabled="isSubmitting || !apiKeyId.trim() || !apiSecret.trim() || (status !== null && !status.encryption_configured)"
          data-testid="btn-connect-broker"
          @click="handleConnect"
        >
          <span v-if="isSubmitting" class="material-symbols-outlined animate-spin text-[18px]" aria-hidden="true">
            progress_activity
          </span>
          <span v-else class="material-symbols-outlined text-[18px]" aria-hidden="true">verified_user</span>
          <span>{{ isSubmitting ? 'Verifying paper key...' : (status?.connected ? 'Verify & Update Paper Key' : 'Verify & Connect Paper Account') }}</span>
        </button>
      </div>
    </div>
  </section>
</template>

<script setup lang="ts">
import { ref, onMounted } from 'vue';
import type { BrokerConnectionStatus } from '../../types';
import { apiService } from '../../services/api';

const status = ref<BrokerConnectionStatus | null>(null);
const apiKeyId = ref('');
const apiSecret = ref('');
const isSubmitting = ref(false);
const feedbackSuccess = ref<string | null>(null);
const feedbackError = ref<string | null>(null);

async function loadStatus() {
  try {
    status.value = await apiService.getAlpacaBrokerStatus();
  } catch {
    status.value = null;
  }
}

async function handleConnect() {
  if (!apiKeyId.value.trim() || !apiSecret.value.trim()) return;
  isSubmitting.value = true;
  feedbackSuccess.value = null;
  feedbackError.value = null;
  try {
    const res = await apiService.saveAlpacaBrokerCredentials(apiKeyId.value.trim(), apiSecret.value.trim());
    status.value = res;
    apiKeyId.value = '';
    apiSecret.value = '';
    feedbackSuccess.value = res.account_number
      ? `Verified and connected Alpaca paper account ${res.account_number}.`
      : 'Verified and connected your Alpaca paper trading account.';
  } catch (err: any) {
    feedbackError.value = err?.message || 'Unable to verify Alpaca paper credentials.';
  } finally {
    isSubmitting.value = false;
  }
}

async function handleDisconnect() {
  isSubmitting.value = true;
  feedbackSuccess.value = null;
  feedbackError.value = null;
  try {
    status.value = await apiService.deleteAlpacaBrokerCredentials();
    feedbackSuccess.value = 'Disconnected your Alpaca paper trading key.';
  } catch (err: any) {
    feedbackError.value = err?.message || 'Unable to disconnect Alpaca paper credentials.';
  } finally {
    isSubmitting.value = false;
  }
}

onMounted(() => {
  void loadStatus();
});
</script>
