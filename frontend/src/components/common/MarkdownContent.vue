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
  <div class="flex flex-col gap-3 font-sans text-body text-on-surface leading-relaxed" data-testid="agent-markdown">
    <template v-for="(block, bIdx) in blocks" :key="bIdx">
      <h3
        v-if="block.type === 'heading' && block.level <= 3"
        class="font-sans text-body font-semibold text-on-surface pt-1"
      >
        <MarkdownInline :tokens="block.tokens" />
      </h3>
      <h4
        v-else-if="block.type === 'heading'"
        class="font-sans text-meta font-semibold text-on-surface pt-1"
      >
        <MarkdownInline :tokens="block.tokens" />
      </h4>

      <p v-else-if="block.type === 'paragraph'" class="text-body text-on-surface">
        <MarkdownInline :tokens="block.tokens" />
      </p>

      <hr v-else-if="block.type === 'hr'" class="border-0 border-t border-outline-variant my-1" />

      <blockquote
        v-else-if="block.type === 'blockquote'"
        class="border-l-2 border-primary/50 pl-3 text-on-surface-variant italic"
      >
        <MarkdownInline :tokens="block.tokens" />
      </blockquote>

      <pre
        v-else-if="block.type === 'code'"
        class="rounded-md bg-surface-container-low border border-outline-variant p-3 overflow-x-auto font-mono text-meta text-on-surface"
      ><code>{{ block.text }}</code></pre>

      <ol
        v-else-if="block.type === 'list' && block.ordered"
        class="list-decimal pl-5 flex flex-col gap-1.5"
      >
        <li v-for="(item, iIdx) in block.items" :key="iIdx" class="pl-0.5">
          <MarkdownInline :tokens="item.tokens" />
          <ul v-if="item.children.length" class="list-disc pl-5 mt-1.5 flex flex-col gap-1">
            <li v-for="(child, cIdx) in item.children" :key="cIdx">
              <MarkdownInline :tokens="child.tokens" />
            </li>
          </ul>
        </li>
      </ol>

      <ul
        v-else-if="block.type === 'list'"
        class="list-disc pl-5 flex flex-col gap-1.5"
      >
        <li v-for="(item, iIdx) in block.items" :key="iIdx" class="pl-0.5">
          <MarkdownInline :tokens="item.tokens" />
          <ul v-if="item.children.length" class="list-disc pl-5 mt-1.5 flex flex-col gap-1">
            <li v-for="(child, cIdx) in item.children" :key="cIdx">
              <MarkdownInline :tokens="child.tokens" />
            </li>
          </ul>
        </li>
      </ul>

      <div
        v-else-if="block.type === 'table'"
        class="overflow-x-auto rounded-lg border border-outline-variant"
      >
        <table class="w-full text-meta border-collapse tabular-nums">
          <thead class="bg-surface-container-low/70 border-b border-outline-variant">
            <tr>
              <th
                v-for="(hdr, hIdx) in block.headers"
                :key="hIdx"
                :class="['px-3 py-2 font-semibold text-on-surface whitespace-nowrap', alignClass(block.alignments[hIdx])]"
              >
                <MarkdownInline :tokens="hdr" />
              </th>
            </tr>
          </thead>
          <tbody class="divide-y divide-outline-variant/60">
            <tr v-for="(row, rIdx) in block.rows" :key="rIdx">
              <td
                v-for="(cell, cIdx) in row"
                :key="cIdx"
                :class="['px-3 py-2 text-on-surface', alignClass(block.alignments[cIdx])]"
              >
                <MarkdownInline :tokens="cell" />
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue';
import { parseMarkdown, type TableAlign } from '../../services/markdown';
import MarkdownInline from './MarkdownInline.vue';

const props = defineProps<{
  source: string;
}>();

const blocks = computed(() => parseMarkdown(props.source));

function alignClass(align?: TableAlign): string {
  if (align === 'right') return 'text-right';
  if (align === 'center') return 'text-center';
  return 'text-left';
}
</script>
