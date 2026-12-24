<script setup lang="ts">
import { AppstoreOutlined } from '@ant-design/icons-vue'
import { onMounted, ref, watch } from 'vue'
import type { ApiClient } from '../../api/client'

const props = defineProps<{ preview?: string; api: Pick<ApiClient, 'skillCatalogPreview'> }>()
const frame = ref<HTMLElement>()
const url = ref('')

onMounted(() => {
  watch(() => props.preview, (preview, _, cleanup) => {
    url.value = ''
    if (!preview) return
    const request = new AbortController()
    let objectUrl = ''
    let observer: IntersectionObserver | undefined
    const load = async () => {
      try {
        const image = await props.api.skillCatalogPreview(preview, request.signal)
        if (!request.signal.aborted) url.value = objectUrl = URL.createObjectURL(image)
      } catch { /* Keep the default Skill icon when the image is unavailable. */ }
    }
    cleanup(() => {
      observer?.disconnect()
      request.abort()
      if (objectUrl) URL.revokeObjectURL(objectUrl)
    })
    if (typeof IntersectionObserver === 'undefined' || !frame.value) { void load(); return }
    observer = new IntersectionObserver(entries => {
      if (!request.signal.aborted && entries.some(entry => entry.isIntersecting)) {
        observer?.disconnect()
        void load()
      }
    }, { rootMargin: '120px' })
    observer.observe(frame.value)
  }, { immediate: true })
})
</script>

<template>
  <span ref="frame" class="run-thumbnail" aria-hidden="true">
    <img v-if="url" :src="url" alt="" decoding="async" @error="url = ''">
    <AppstoreOutlined v-else />
  </span>
</template>

<style scoped>
.run-thumbnail { display: grid; place-items: center; inline-size: 64px; block-size: 56px; max-inline-size: 100%; border-radius: 4px; overflow: hidden; background: var(--pro-subtle); color: var(--pro-muted); font-size: 22px; }
.run-thumbnail img { display: block; width: 100%; height: 100%; object-fit: cover; }
</style>
