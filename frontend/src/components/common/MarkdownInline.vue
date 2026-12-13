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
  <template v-for="(tok, idx) in tokens" :key="idx">
    <strong v-if="tok.type === 'strong'" class="font-semibold text-on-surface">
      <MarkdownInline :tokens="tok.children" />
    </strong>
    <em v-else-if="tok.type === 'em'" class="italic">
      <MarkdownInline :tokens="tok.children" />
    </em>
    <code
      v-else-if="tok.type === 'code'"
      class="px-1.5 py-0.5 rounded bg-surface-container-low font-mono text-[0.875em] text-on-surface"
    >{{ tok.text }}</code>
    <a
      v-else-if="tok.type === 'link'"
      :href="tok.href"
      target="_blank"
      rel="noopener noreferrer"
      class="text-primary underline underline-offset-2 hover:opacity-80"
    >{{ tok.label }}</a>
    <template v-else>{{ tok.text }}</template>
  </template>
</template>

<script setup lang="ts">
import type { InlineToken } from '../../services/markdown';

defineOptions({ name: 'MarkdownInline' });

defineProps<{
  tokens: InlineToken[];
}>();
</script>
