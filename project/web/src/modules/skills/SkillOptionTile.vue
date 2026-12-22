<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref } from 'vue'
import type { ApiClient } from '../../api/client'

const props = defineProps<{ item: { id: string; label: string; preview_url?: string }; name: string; selected: boolean; api: Pick<ApiClient, 'skillCatalogPreview'> }>()
defineEmits<{ select: [id: string] }>()
const tile = ref<HTMLElement>()
const url = ref('')
let observer: IntersectionObserver | undefined
const request = new AbortController()
async function load() {
  if (!props.item.preview_url) return
  try {
    const blob = await props.api.skillCatalogPreview(props.item.preview_url, request.signal)
    if (!request.signal.aborted) url.value = URL.createObjectURL(blob)
  } catch { /* A missing illustration does not prevent selection. */ }
}
onMounted(() => {
  if (!tile.value || !props.item.preview_url) return
  if (typeof IntersectionObserver === 'undefined') { void load(); return }
  observer = new IntersectionObserver(entries => {
    if (entries.some(entry => entry.isIntersecting)) { observer?.disconnect(); void load() }
  }, { rootMargin: '120px' })
  observer.observe(tile.value)
})
onBeforeUnmount(() => {
  request.abort()
  observer?.disconnect()
  if (url.value) URL.revokeObjectURL(url.value)
})
</script>

<template>
  <label ref="tile" class="option-tile" :class="{ selected }">
    <input type="radio" :name="name" :checked="selected" @change="$emit('select', item.id)">
    <span class="option-cover" aria-hidden="true"><img v-if="url" :src="url" alt="" loading="lazy" decoding="async" @error="($event.target as HTMLImageElement).hidden = true"></span>
    <span>{{ item.label }}</span>
  </label>
</template>

<style scoped>
.option-tile { display: grid; gap: 6px; align-content: start; min-width: 0; position: relative; padding: 5px; border: 1px solid var(--pro-control-line); border-radius: 8px; color: var(--pro-text); background: var(--pro-surface); cursor: pointer; overflow-wrap: anywhere; }
.option-tile.selected { border-color: var(--pro-primary); box-shadow: inset 0 0 0 1px var(--pro-primary); }
.option-tile:focus-within { outline: 2px solid var(--pro-primary); outline-offset: 2px; }
.option-tile input { position: absolute; inset: 0; opacity: 0; cursor: pointer; }
.option-cover { display: block; aspect-ratio: 4 / 5; border-radius: 4px; background: var(--pro-subtle); overflow: hidden; }
.option-cover img { width: 100%; height: 100%; object-fit: cover; }
</style>
