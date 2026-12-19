<script setup lang="ts">
import { ref, watch } from 'vue'

const props = defineProps<{ value: string; label: string }>()
const copyStatus = ref<'idle' | 'copied' | 'failed'>('idle')
let version = 0
watch(() => props.value, () => { version++; copyStatus.value = 'idle' }, { flush: 'sync' })

async function copyValue() {
  const request = ++version
  try {
    await navigator.clipboard.writeText(props.value)
    if (request === version) copyStatus.value = 'copied'
  } catch {
    if (request === version) copyStatus.value = 'failed'
  }
}
</script>

<template>
  <div class="credential-value">
    <code :aria-label="label">{{ value }}</code>
    <a-button size="small" html-type="button" :aria-label="`复制${label}`" @click="copyValue">复制</a-button>
    <span v-if="copyStatus !== 'idle'" class="copy-status" role="status">{{ copyStatus === 'copied' ? '已复制' : '无法自动复制，请选中完整内容手动复制。' }}</span>
  </div>
</template>

<style scoped>
.credential-value { display: flex; flex-wrap: wrap; align-items: center; gap: 6px 8px; min-width: 0; }
.credential-value code { min-width: 0; max-width: 100%; padding: 4px 6px; border-radius: 4px; background: var(--pro-subtle); color: var(--pro-text); font-size: 13px; overflow-wrap: anywhere; user-select: all; }
.copy-status { font-size: 12px; }
</style>
