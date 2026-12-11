<template>
  <section
    class="bg-surface-container-lowest rounded-xl border border-outline-variant shadow-sheet overflow-hidden"
    aria-label="Portfolio summary"
    data-testid="portfolio-summary-bar"
  >
    <!-- Compact Top Strip -->
    <div class="px-md py-3 flex flex-col lg:flex-row lg:items-center justify-between gap-md">
      <!-- Primary Metrics + Inline Allocation Mix -->
      <div class="flex flex-col sm:flex-row sm:items-center gap-md lg:gap-lg min-w-0 flex-1">
        <!-- Net Worth -->
        <div class="flex flex-col shrink-0">
          <span class="font-sans text-meta text-on-surface-variant">Total Net Worth</span>
          <span
            class="font-display text-[1.5rem] leading-tight font-medium text-on-surface tabular-nums tracking-tight"
            data-testid="summary-net-worth"
          >
            {{ formattedNetWorth }}
          </span>
        </div>

        <span class="hidden sm:block w-px h-8 bg-outline-variant shrink-0" aria-hidden="true"></span>

        <!-- Cash -->
        <div class="flex flex-col shrink-0">
          <span class="font-sans text-meta text-on-surface-variant">Cash</span>
          <span
            class="font-sans text-body font-semibold text-on-surface tabular-nums"
            data-testid="summary-cash"
          >
            {{ formattedCash }}
          </span>
        </div>

        <span class="hidden lg:block w-px h-8 bg-outline-variant shrink-0" aria-hidden="true"></span>

        <!-- Compact Allocation Bar & Inline Legend -->
        <div class="flex flex-col gap-1.5 min-w-0 flex-1 lg:max-w-md">
          <div class="flex items-baseline justify-between gap-sm">
            <span class="font-sans text-meta text-on-surface-variant">Asset Allocation</span>
            <span class="font-sans text-meta text-on-surface-variant tabular-nums">
              {{ hasLiveHoldings ? 'Current mix' : 'No holdings yet' }}
            </span>
          </div>
          <div
            class="h-2 w-full flex rounded-full overflow-hidden bg-surface-container-low gap-[2px]"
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
          <div v-if="allocations.length > 0" class="flex flex-wrap items-center gap-x-3 gap-y-0.5 tabular-nums">
            <span
              v-for="item in allocations.slice(0, 4)"
              :key="item.label"
              class="inline-flex items-center gap-1.5 font-sans text-meta text-on-surface-variant"
            >
              <span :class="['w-2 h-2 rounded-sm shrink-0', item.colorClass]" aria-hidden="true"></span>
              <span class="truncate max-w-[14ch]">{{ item.label }}</span>
              <span class="font-medium text-on-surface">{{ item.percent }}%</span>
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
      </div>

      <!-- Strip Actions: Collapsible Holdings Drawer + Full Portfolio Link -->
      <div class="flex items-center justify-between sm:justify-end gap-3 shrink-0 pt-2 lg:pt-0 border-t lg:border-t-0 border-outline-variant/60">
        <button
          type="button"
          class="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-md border border-outline-variant bg-surface-container-lowest hover:bg-surface-container-low font-sans text-meta font-medium text-on-surface transition-colors duration-150 ease-desk"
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
    buckets['Cash/Equiv'] = (buckets['Cash/Equiv'] || 0) + props.holdings.cash_usd;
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
