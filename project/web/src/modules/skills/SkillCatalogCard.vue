<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref } from 'vue'
import type { ApiClient } from '../../api/client'
import type { SkillCatalogItem } from '../../api/types'

const props = defineProps<{ item: SkillCatalogItem; api: Pick<ApiClient, 'skillCatalogPreview'>; busy?: boolean }>()
defineEmits<{ manual: []; edit: []; remove: [] }>()
const card = ref<HTMLElement>()
const imageUrl = ref('')
const previewFailed = ref(false)
const previewOpen = ref(false)
let observer: IntersectionObserver | undefined
let request: AbortController | undefined

async function loadPreview() {
  if (!props.item.preview_url || request) return
  const controller = request = new AbortController()
  try {
    const blob = await props.api.skillCatalogPreview(props.item.preview_url, controller.signal)
    if (!controller.signal.aborted) imageUrl.value = URL.createObjectURL(blob)
  } catch {
    if (!controller.signal.aborted) previewFailed.value = true
  }
}
function releaseImage() {
  if (imageUrl.value) URL.revokeObjectURL(imageUrl.value)
  imageUrl.value = ''
  previewOpen.value = false
}
function imageFailed() {
  releaseImage()
  previewFailed.value = true
}

onMounted(() => {
  if (!props.item.preview_url || !card.value) return
  if (typeof IntersectionObserver === 'undefined') { void loadPreview(); return }
  observer = new IntersectionObserver(entries => {
    if (!entries.some(entry => entry.isIntersecting)) return
    observer?.disconnect()
    void loadPreview()
  }, { rootMargin: '120px' })
  observer.observe(card.value)
})
onBeforeUnmount(() => {
  observer?.disconnect()
  request?.abort()
  releaseImage()
})
</script>

<template>
  <article ref="card" class="catalog-card">
    <h3 data-workspace-reveal="content">{{ item.label }} <a-tag v-if="item.custom === true">自定义</a-tag></h3>
    <div v-if="item.preview_url" class="catalog-preview" data-workspace-reveal="content">
      <button v-if="imageUrl" type="button" class="catalog-thumbnail" :aria-label="`查看 ${item.label} 大图`" @click="previewOpen = true">
        <img :src="imageUrl" :alt="`${item.label}示例图`" @error="imageFailed" />
      </button>
      <p v-else-if="previewFailed" class="catalog-fallback">图片预览暂不可用</p>
    </div>
    <dl class="catalog-details" data-workspace-reveal="content">
      <dt>推荐使用场景</dt>
      <dd>{{ item.suggestion || '暂无推荐使用场景' }}</dd>
      <dt>适用功能</dt>
      <dd v-if="item.stages.length" class="catalog-statuses">
        <a-tag v-for="stage in item.stages" :key="stage.id" :color="stage.available ? 'green' : 'default'">
          {{ stage.label }} · {{ stage.available ? '可用' : '待配置' }}
        </a-tag>
      </dd>
      <dd v-else>暂无适用功能</dd>
    </dl>
    <div class="catalog-actions" data-workspace-reveal="content">
      <a-button size="small" :disabled="busy" @click="$emit('manual')">查看手册</a-button>
      <a-button v-if="item.editable === true" type="primary" size="small" :disabled="busy" @click="$emit('edit')">编辑</a-button>
      <a-popconfirm v-if="item.custom === true" :title="`确认删除自定义 Skill「${item.label}」？`" description="历史调用记录不会删除。" ok-text="删除" cancel-text="取消" :ok-button-props="{ danger: true }" @confirm="$emit('remove')">
        <a-button size="small" danger :disabled="busy">删除</a-button>
      </a-popconfirm>
    </div>
    <a-modal v-if="imageUrl" :open="previewOpen" :title="`${item.label} · 图片预览`" :footer="null" width="min(880px, calc(100vw - 32px))" @cancel="previewOpen = false">
      <img v-if="previewOpen" class="catalog-full-image" :src="imageUrl" :alt="`${item.label}示例图`" @error="imageFailed" />
    </a-modal>
  </article>
</template>

<style scoped>
.catalog-card { height: 100%; padding: 16px; border: 1px solid var(--pro-line); border-radius: 10px; overflow-wrap: anywhere; }
.catalog-card h3 { margin: 0 0 12px; font-size: 16px; }
.catalog-details { display: grid; gap: 4px; margin: 0; }
.catalog-details dt { font-weight: 600; }
.catalog-details dd { margin: 0 0 8px; color: var(--pro-muted); }
.catalog-details dd:last-child { margin-bottom: 0; }
.catalog-statuses { display: flex; flex-wrap: wrap; gap: 6px; }
.catalog-statuses :deep(.ant-tag) { max-width: 100%; margin: 0; white-space: normal; }
.catalog-preview { aspect-ratio: 16 / 9; display: grid; align-items: center; margin-bottom: 12px; border-radius: 6px; background: var(--pro-raised); }
.catalog-thumbnail { display: block; width: 100%; padding: 0; border: 0; border-radius: 6px; background: var(--pro-raised); overflow: hidden; cursor: zoom-in; }
.catalog-thumbnail:focus-visible { outline: 2px solid var(--pro-primary); outline-offset: 2px; }
.catalog-thumbnail img { display: block; width: 100%; aspect-ratio: 16 / 9; object-fit: contain; }
.catalog-full-image { display: block; max-width: 100%; max-height: 70vh; margin: 0 auto; object-fit: contain; }
.catalog-fallback { margin: 0; padding: 8px; text-align: center; color: var(--pro-muted); font-size: 12px; }
.catalog-actions { display: flex; flex-wrap: wrap; gap: 8px; margin-top: 12px; }
</style>
