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
    class="bg-surface-container-lowest rounded-xl border border-outline-variant shadow-sheet overflow-hidden"
    aria-label="Portfolio summary"
    data-testid="portfolio-summary-bar"
  >
    <!-- Compact Architectural Summary Ribbon -->
    <div class="flex flex-col lg:flex-row lg:items-stretch divide-y lg:divide-y-0 lg:divide-x divide-outline-variant">
      <!-- Primary Monetary Figures: Net Worth & Cash -->
      <div class="grid grid-cols-2 divide-x divide-outline-variant lg:flex lg:items-stretch lg:shrink-0">
        <!-- Net Worth -->
        <div class="px-md sm:px-lg py-3.5 flex flex-col justify-center gap-0.5 lg:min-w-[12.5rem]">
          <span class="font-sans text-meta text-on-surface-variant whitespace-nowrap">Total net worth</span>
          <span
            class="font-display text-[1.625rem] leading-tight font-medium text-on-surface tabular-nums tracking-tight whitespace-nowrap"
            data-testid="summary-net-worth"
          >
            {{ formattedNetWorth }}
          </span>
        </div>

        <!-- Cash -->
        <div class="px-md sm:px-lg py-3.5 flex flex-col justify-center gap-0.5 lg:min-w-[9.5rem]">
          <span class="font-sans text-meta text-on-surface-variant whitespace-nowrap">Cash</span>
          <span
            class="font-sans text-heading font-semibold text-on-surface tabular-nums whitespace-nowrap"
            data-testid="summary-cash"
          >
            {{ formattedCash }}
          </span>
        </div>
      </div>

      <!-- Center Flexible Track: Segmented Asset Allocation Bar & Legend -->
      <div class="px-md sm:px-lg py-3.5 flex flex-col justify-center gap-2 min-w-0 flex-1">
        <div class="flex items-baseline justify-between gap-md">
          <span class="font-sans text-meta text-on-surface-variant whitespace-nowrap">Asset allocation</span>
          <span class="font-sans text-meta text-on-surface-variant tabular-nums whitespace-nowrap">
            {{ hasLiveHoldings ? (formattedAsOf || 'Current mix') : 'No holdings yet' }}
          </span>
        </div>
        <div
          class="h-2.5 w-full flex rounded-full overflow-hidden bg-surface-container-low gap-[2px]"
          role="img"
          aria-label="Asset allocation breakdown"
        >
          <div
            v-for="item in allocations"
            :key="item.label"
            :class="[item.colorClass, 'h-full transition-[width] duration-200 ease-desk first:rounded-l-full last:rounded-r-full']"
            :style="{ width: `${item.percent}%` }"
            :title="`${item.label}: ${item.percent}%`"
          ></div>
        </div>
        <div v-if="allocations.length > 0" class="flex flex-wrap items-center gap-x-5 gap-y-1 tabular-nums">
          <span
            v-for="item in allocations.slice(0, 4)"
            :key="item.label"
            class="inline-flex items-center gap-1.5 font-sans text-meta text-on-surface-variant whitespace-nowrap"
          >
            <span :class="['w-2.5 h-2.5 rounded-sm shrink-0', item.colorClass]" aria-hidden="true"></span>
            <span>{{ item.label }}</span>
            <span class="font-semibold text-on-surface">{{ item.percent }}%</span>
          </span>
        </div>
        <p v-else class="font-sans text-meta text-on-surface-variant">
          Upload holdings on
          <a
            href="/documents"
            class="font-medium text-primary hover:text-primary-fixed underline underline-offset-2"
            @click="navigateTo($event, '/documents')"
          >Documents</a>
          to populate your portfolio.
        </p>
      </div>

      <!-- Right Actions: Collapsible Holdings Drawer + Full Portfolio Link -->
      <div class="px-md sm:px-lg py-3 lg:py-3.5 flex items-center justify-between lg:justify-end gap-4 shrink-0 bg-surface-container-low/25 lg:bg-transparent">
        <button
          type="button"
          class="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-md border border-outline-variant bg-surface-container-lowest hover:bg-surface-container-low font-sans text-meta font-medium text-on-surface transition-colors duration-150 ease-desk whitespace-nowrap"
          :aria-expanded="isExpanded"
          data-testid="btn-toggle-holdings"
          @click="isExpanded = !isExpanded"
        >
          <span>Holdings{{ positionCount > 0 ? ` (${positionCount})` : '' }}</span>
          <span
            class="material-symbols-outlined text-[16px] text-on-surface-variant transition-transform duration-150 ease-desk"
            :class="{ 'rotate-180': isExpanded }"
            aria-hidden="true"
          >
            expand_more
          </span>
        </button>

        <a
          href="/portfolio"
          class="inline-flex items-center gap-1 font-sans text-meta font-medium text-primary hover:text-primary-fixed transition-colors duration-150 ease-desk whitespace-nowrap"
          data-testid="link-full-portfolio"
          @click="navigateToPortfolio"
        >
          <span>Full portfolio</span>
          <span class="material-symbols-outlined text-[15px]" aria-hidden="true">arrow_forward</span>
        </a>
      </div>
    </div>

    <!-- Collapsible Quick-Peek Holdings Drawer -->
    <div
      v-if="isExpanded"
      class="border-t border-outline-variant bg-surface-container-low/30"
      data-testid="holdings-drawer"
    >
      <div v-if="sortedPositions.length > 0" class="overflow-x-auto">
        <table class="w-full text-left border-collapse">
          <thead>
            <tr class="border-b border-outline-variant bg-surface-container-low/60 font-sans text-meta font-medium text-on-surface-variant">
              <th scope="col" class="py-2.5 px-md">Holding</th>
              <th scope="col" class="py-2.5 px-md">Asset class</th>
              <th scope="col" class="py-2.5 px-md text-right">Shares</th>
              <th scope="col" class="py-2.5 px-md text-right">Market value</th>
            </tr>
          </thead>
          <tbody class="divide-y divide-outline-variant/60 bg-surface-container-lowest">
            <tr
              v-for="pos in sortedPositions"
              :key="pos.ticker"
              class="hover:bg-surface-container-low/40 transition-colors duration-150 ease-desk"
              data-testid="drawer-holding-row"
            >
              <td class="py-2.5 px-md">
                <div class="flex items-center gap-2.5">
                  <span class="w-7 h-7 rounded-md bg-surface-container-low border border-outline-variant/80 flex items-center justify-center font-sans text-meta font-semibold text-primary shrink-0">
                    {{ pos.ticker.slice(0, 3) }}
                  </span>
                  <div class="min-w-0">
                    <span class="font-sans text-meta font-semibold text-on-surface block truncate">{{ pos.ticker }}</span>
                    <span v-if="pos.name" class="font-sans text-meta text-on-surface-variant block truncate max-w-[26ch]">
                      {{ pos.name }}
                    </span>
                  </div>
                </div>
              </td>
              <td class="py-2.5 px-md font-sans text-meta text-on-surface-variant whitespace-nowrap">
                {{ pos.asset_class || 'Other' }}
              </td>
              <td class="py-2.5 px-md text-right font-sans text-meta text-on-surface tabular-nums whitespace-nowrap">
                {{ pos.quantity.toLocaleString('en-US') }}
              </td>
              <td class="py-2.5 px-md text-right font-sans text-meta font-semibold text-on-surface tabular-nums whitespace-nowrap">
                ${{ formatCurrency(positionValue(pos)) }}
              </td>
            </tr>
          </tbody>
        </table>
      </div>
      <div v-else class="px-md py-4 font-sans text-meta text-on-surface-variant flex flex-col gap-1.5">
        <p>
          No holdings loaded yet for your account. Upload a holdings snapshot on
          <a
            href="/documents"
            class="font-medium text-primary hover:text-primary-fixed underline underline-offset-2"
            @click="navigateTo($event, '/documents')"
          >Documents</a>
          or grab ready-to-use sample files from
          <a
            :href="githubTestdataDirUrl"
            target="_blank"
            rel="noopener noreferrer"
            class="font-medium text-primary hover:text-primary-fixed underline underline-offset-2"
          >GitHub testdata</a>.
        </p>
      </div>
      <div class="px-md py-2 border-t border-outline-variant/60 flex items-center justify-between gap-sm font-sans text-meta text-on-surface-variant">
        <span class="tabular-nums">{{ formattedAsOf || 'Live snapshot' }}</span>
        <a
          href="/portfolio"
          class="font-medium text-primary hover:text-primary-fixed transition-colors duration-150 ease-desk"
          @click="navigateToPortfolio"
        >
          Drift bands & equity research →
        </a>
      </div>
    </div>
  </section>
</template>

<script setup lang="ts">
import { ref, computed, inject } from 'vue';
import { routerKey } from 'vue-router';
import type { HoldingsSnapshot, Position } from '../../types';
import { GITHUB_TESTDATA_DIR_URL } from '../../services/sampleData';

const props = defineProps<{
  holdings: HoldingsSnapshot;
}>();

const router = inject(routerKey, null);
const isExpanded = ref(false);
const githubTestdataDirUrl = GITHUB_TESTDATA_DIR_URL;

const seriesColors = [
  'bg-primary',
  'bg-primary-fixed',
  'bg-on-tertiary-container',
  'bg-outline',
  'bg-secondary'
];

function positionValue(pos: Position): number {
  return pos.current_value_usd ?? pos.market_value_usd ?? pos.quantity * (pos.current_price_usd ?? 0);
}

function formatCurrency(val: number): string {
  return val.toLocaleString('en-US', {
    minimumFractionDigits: 2,
    maximumFractionDigits: 2
  });
}

const formattedNetWorth = computed(() => `$${formatCurrency(props.holdings.total_value_usd || 0)}`);
const formattedCash = computed(() => `$${formatCurrency(props.holdings.cash_usd || 0)}`);

const formattedAsOf = computed(() => {
  if (!props.holdings.as_of) return '';
  const d = new Date(props.holdings.as_of);
  if (Number.isNaN(d.getTime())) return `As of ${props.holdings.as_of}`;
  return `As of ${d.toLocaleDateString('en-US', { month: 'short', day: 'numeric', year: 'numeric' })}`;
});

const positionCount = computed(() => props.holdings.positions?.length || 0);

const sortedPositions = computed(() => {
  return [...(props.holdings.positions || [])].sort((a, b) => positionValue(b) - positionValue(a));
});

const hasLiveHoldings = computed(() => {
  return positionCount.value > 0 && (props.holdings.total_value_usd || 0) > 0;
});

const allocations = computed(() => {
  if (!hasLiveHoldings.value) {
    return [];
  }

  const buckets: Record<string, number> = {};
  for (const pos of props.holdings.positions) {
    const cls = pos.asset_class || 'Other';
    buckets[cls] = (buckets[cls] || 0) + positionValue(pos);
  }
  if (props.holdings.cash_usd > 0) {
    buckets['Cash'] = (buckets['Cash'] || 0) + props.holdings.cash_usd;
  }

  const total = Object.values(buckets).reduce((sum, v) => sum + v, 0);
  if (total <= 0) return [];

  return Object.entries(buckets)
    .sort((a, b) => b[1] - a[1])
    .map(([label, val], idx) => ({
      label,
      percent: Math.round((val / total) * 100),
      colorClass: seriesColors[idx % seriesColors.length]
    }));
});

function navigateTo(event: MouseEvent, path: string) {
  if (router) {
    event.preventDefault();
    void router.push(path);
  }
}

function navigateToPortfolio(event: MouseEvent) {
  navigateTo(event, '/portfolio');
}
</script>
