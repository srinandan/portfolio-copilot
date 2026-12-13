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
  <div class="flex flex-col gap-lg w-full">
    <header class="flex flex-col gap-1">
      <h1 class="font-display text-page-title font-medium text-on-background">Spending Analysis</h1>
      <p class="font-sans text-body text-on-surface-variant max-w-[65ch]">
        Analysis of transaction data, monthly spending breakdown, savings rate metrics, and liquidity reserves.
      </p>
    </header>

    <SpendingSummaryCard v-if="report" :report="report" />

    <AnomalyAlertCard
      v-if="report && report.anomalies.length > 0"
      :anomalies="report.anomalies"
      :narrative-summary="report.narrative_summary"
    />

    <CategoryBreakdownTable
      v-if="report && report.category_breakdown"
      :categories="report.category_breakdown"
    />
  </div>
</template>

<script setup lang="ts">
import { ref, onMounted } from 'vue';
import type { SpendingReport } from '../types';
import { apiService } from '../services/api';
import SpendingSummaryCard from '../components/spending/SpendingSummaryCard.vue';
import CategoryBreakdownTable from '../components/spending/CategoryBreakdownTable.vue';
import AnomalyAlertCard from '../components/spending/AnomalyAlertCard.vue';

const report = ref<SpendingReport>({
  user_id: '',
  total_income_usd: 0,
  total_outflow_usd: 0,
  savings_rate: 0,
  reserve_months: 0,
  category_breakdown: [],
  anomalies: [],
  narrative_summary: ''
});

onMounted(async () => {
  try {
    const data = await apiService.getSpendingReport();
    report.value = data;
  } catch {
    // Default fallback
  }
});
</script>
