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
    class="bg-surface-container-lowest rounded-xl shadow-sheet border border-outline-variant overflow-hidden flex flex-col"
    data-testid="category-breakdown-table"
  >
    <div class="px-lg py-4 border-b border-outline-variant flex items-baseline justify-between gap-md">
      <h3 class="font-sans text-heading font-semibold text-on-surface">Spend by Category</h3>
      <span class="font-sans text-meta text-on-surface-variant">30-day total</span>
    </div>

    <div v-if="sortedCategories.length > 0" class="p-lg flex flex-col gap-md">
      <div
        v-for="item in sortedCategories"
        :key="item.category"
        class="flex flex-col gap-1.5"
        data-testid="category-row"
      >
        <div class="flex items-baseline justify-between gap-md">
          <span class="font-sans text-body font-medium text-on-surface capitalize">{{ item.category }}</span>
          <div class="flex items-baseline gap-lg tabular-nums shrink-0">
            <span class="font-sans text-meta text-on-surface-variant">{{ item.percent_of_total.toFixed(1) }}%</span>
            <span class="font-sans text-body font-semibold text-on-surface w-24 text-right">
              ${{ item.amount_usd.toLocaleString('en-US', { minimumFractionDigits: 2, maximumFractionDigits: 2 }) }}
            </span>
          </div>
        </div>
        <div class="h-2 w-full bg-surface-container-low rounded-full overflow-hidden">
          <div
            class="h-full bg-primary transition-[width] duration-200 ease-desk rounded-full"
            :style="{ width: `${Math.min(100, item.percent_of_total)}%` }"
          ></div>
        </div>
      </div>
    </div>

    <div v-else class="p-lg text-center font-sans text-body text-on-surface-variant">
      No category spending data available yet.
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue';
import type { CategorySpending } from '../../types';

const props = defineProps<{
  categories: CategorySpending[];
}>();

const sortedCategories = computed(() => {
  return [...props.categories].sort((a, b) => b.amount_usd - a.amount_usd);
});
</script>
