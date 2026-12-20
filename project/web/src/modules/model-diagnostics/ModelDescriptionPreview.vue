<script setup lang="ts">
defineProps<{ text?: string; empty: string }>()
</script>

<template>
  <a-tooltip v-if="text" :trigger="['hover', 'focus']" placement="topLeft" :overlay-style="{ maxWidth: 'min(420px, calc(100vw - 32px))' }">
    <template #title><div class="description-tooltip">{{ text }}</div></template>
    <span class="description-preview" tabindex="0">{{ text }}</span>
  </a-tooltip>
  <span v-else class="description-preview muted">{{ empty }}</span>
</template>

<style scoped>
.description-preview { display:block; overflow:hidden; white-space:nowrap; text-overflow:ellipsis; }
.description-tooltip { white-space:pre-wrap; overflow-wrap:anywhere; max-height: min(280px, 45vh); overflow-y:auto; }
</style>
