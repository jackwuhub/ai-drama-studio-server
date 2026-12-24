<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import type { ApiClient } from '../../api/client'
import { renderManualMarkdown } from './manual-markdown'

const props = defineProps<{ api: Pick<ApiClient, 'skillLibrary' | 'skillLibraryDocument'>; initialPath?: string }>()
defineEmits<{ close: [] }>()
type Index = Awaited<ReturnType<ApiClient['skillLibrary']>>
type Document = Awaited<ReturnType<ApiClient['skillLibraryDocument']>>
const items = ref<Index['items']>([])
const doc = ref<Document>()
const selected = ref<string>()
const loading = ref(false)
const error = ref('')
const options = computed(() => items.value.map(item => ({ value: item.path, label: `${item.title} · ${item.path}` })))
const html = computed(() => doc.value?.format === 'markdown' ? renderManualMarkdown(doc.value.body) : '')
let request: AbortController | undefined

async function load(path?: string) {
  request?.abort()
  const { signal } = request = new AbortController()
  selected.value = path
  doc.value = undefined
  error.value = ''
  loading.value = true
  try {
    if (path) {
      const current = await props.api.skillLibraryDocument(path, signal)
      if (!signal.aborted) doc.value = current
    } else {
      const result = await props.api.skillLibrary(signal)
      if (!signal.aborted) items.value = result.items
    }
  } catch (cause) {
    if (!signal.aborted) error.value = cause instanceof Error ? cause.message : '暂时无法读取手册'
  } finally {
    if (!signal.aborted) loading.value = false
  }
}
function select(value: unknown) {
  if (typeof value === 'string') void load(value)
}
onMounted(async () => {
  await load()
  if (props.initialPath && request && !request.signal.aborted) await load(props.initialPath)
})
onBeforeUnmount(() => request?.abort())
</script>

<template>
  <a-modal :open="true" title="全部手册" :footer="null" width="min(920px, calc(100vw - 32px))" @cancel="$emit('close')">
    <div class="library-body">
      <p>手册库 · {{ items.length }} 份。这里按文件查阅，不等同于客户端可选 Skill。</p>
      <a-select :value="selected" :options="options" :loading="loading && !selected" show-search option-filter-prop="label" placeholder="按标题或路径查找手册" aria-label="按标题或路径查找手册" @select="select" />
      <a-alert v-if="error" :message="error" type="error" show-icon><template #action><a-button @click="load(selected)">重试</a-button></template></a-alert>
      <a-skeleton v-else-if="loading" active />
      <section v-else-if="doc" class="library-document" :aria-label="doc.title">
        <p>{{ doc.path }} · {{ doc.source === 'override' ? '运营覆盖' : '内置' }} · 修订 {{ doc.revision }}</p>
        <div v-if="doc.format === 'markdown'" v-html="html" />
        <pre v-else>{{ doc.body }}</pre>
      </section>
    </div>
  </a-modal>
</template>

<style scoped>
.library-body { display: grid; gap: 16px; }
.library-body p { margin: 0; }
.library-document { display: grid; gap: 16px; max-height: 60vh; overflow: auto; overflow-wrap: anywhere; }
.library-document :deep(pre) { white-space: pre-wrap; }
</style>
