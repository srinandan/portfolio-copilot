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
