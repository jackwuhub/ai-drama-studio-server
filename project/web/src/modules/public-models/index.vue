<script setup lang="ts">
import { computed, onBeforeUnmount, ref, shallowRef } from 'vue'
import { SearchOutlined } from '@ant-design/icons-vue'
import { ApiError } from '../../api/client'
import type { PublicModel } from '../../api/types'
import type { WorkspaceState } from '../../workspace/use-workspace'
import ModelIcon from '../../components/ModelIcon.vue'
import { formatBusinessNumber } from '../../shared/business-number'
import ModelPrice from './ModelPrice.vue'
import PublicModelCard from './PublicModelCard.vue'
import ModelGuide from './ModelGuide.vue'
import { publicModes, publicProtocols, publicTextFeatures, supplierCopy } from './presentation'

const props = defineProps<{ state: WorkspaceState }>()
const category = ref('all')
const search = ref('')
const selectedId = ref('')
const selectedModel = shallowRef<PublicModel>()
const detailLoading = ref(false)
const detailError = ref('')
let detailRequest: AbortController | undefined
const categories = [{ value: 'all', label: '全部模型' }, { value: 'text', label: '文本' }, { value: 'image', label: '图片' }, { value: 'video', label: '视频' }]
function modelCategory(capability: string) {
  if (capability === 'image_generation' || capability === 'image_edit') return 'image'
  if (capability === 'video_generation') return 'video'
  return capability
}
function publicId(model: PublicModel) {
  return model.id.startsWith('directory:') || supplierCopy.test(model.id) ? '' : props.state.publicText(model.id, 160)
}
function modelName(model: PublicModel) {
  const name = !supplierCopy.test(model.name) && props.state.publicText(model.name, 120).trim()
  return name && name !== '平台模型' ? name : publicId(model) || '平台模型'
}
function publicDescription(value: unknown, limit = 240) {
  if (typeof value !== 'string' || !value.trim() || supplierCopy.test(value)) return '暂无公开说明'
  return `${props.state.publicText(value, limit)}${value.length > limit ? '…' : ''}`
}
const categoryCounts = computed(() => {
  const counts = new Map([['all', props.state.publicModels.length]])
  for (const model of props.state.publicModels) {
    const key = modelCategory(model.capability)
    if (key !== 'all') counts.set(key, (counts.get(key) ?? 0) + 1)
  }
  return counts
})
const cards = computed(() => {
  const term = search.value.trim().toLowerCase()
  return props.state.publicModels.flatMap(model => {
    if (category.value !== 'all' && modelCategory(model.capability) !== category.value) return []
    const protocols = publicProtocols(model.api)
    const modes = publicModes(model)
    if (term && ![publicId(model), modelName(model), ...modes, ...publicTextFeatures(model), ...protocols.map(item => item.label)].some(value => value.toLowerCase().includes(term))) return []
    return [model]
  })
})
async function openModel(id: string) {
  detailRequest?.abort()
  const request = new AbortController()
  detailRequest = request
  selectedId.value = id
  selectedModel.value = undefined
  detailLoading.value = true
  detailError.value = ''
  try {
    const model = await props.state.api.publicModel(id, request.signal)
    if (request.signal.aborted) return
    const expected = props.state.publicModels.find(item => item.id === id)
    if (!model?.id || (model.id !== id && (!expected?.offering_id || model.offering_id !== expected.offering_id))) throw new Error('服务端未返回对应模型的公开配置')
    selectedModel.value = model
  } catch (error) {
    if (request.signal.aborted) return
    detailError.value = error instanceof ApiError && error.status === 404 ? '该模型当前未上架或已下架。' : props.state.explain(error)
  } finally {
    if (!request.signal.aborted) detailLoading.value = false
  }
}
function closeModel() {
  detailRequest?.abort()
  selectedId.value = ''
  selectedModel.value = undefined
}
onBeforeUnmount(() => detailRequest?.abort())
</script>

<template>
  <div class="model-page public-catalog" data-workspace-collection :data-workspace-collection-settled="state.publicModelsLoaded || state.publicModelsError ? '' : undefined">
    <section class="catalog-controls" data-workspace-reveal="surface" aria-label="模型目录筛选">
      <div class="catalog-controls-title" data-workspace-reveal="content">
        <div><span class="catalog-kicker">MODEL CATALOG</span><h2>按能力探索模型</h2></div>
        <a-input v-model:value="search" allow-clear placeholder="搜索模型、ID 或协议" aria-label="搜索模型、ID 或协议" class="public-model-search"><template #prefix><SearchOutlined /></template></a-input>
      </div>
      <div class="model-toolbar" data-workspace-reveal="content">
        <a-radio-group v-model:value="category" button-style="solid" aria-label="按模型类型筛选"><a-radio-button v-for="item in categories" :key="item.value" :value="item.value">{{ item.label }} <span class="category-count">{{ formatBusinessNumber(categoryCounts.get(item.value) ?? 0) }}</span></a-radio-button></a-radio-group>
        <span class="muted" aria-live="polite">显示 {{ formatBusinessNumber(cards.length) }} / {{ formatBusinessNumber(state.publicModels.length) }} 个模型</span>
        <a-button :loading="state.publicModelsLoading" @click="state.loadTab()">刷新目录</a-button>
      </div>
    </section>
    <a-alert v-if="state.publicModelsError" :message="state.publicModelsError" type="error" show-icon />
    <div v-if="cards.length" class="catalog-grid" aria-label="已发布模型" :aria-busy="state.publicModelsLoading">
      <PublicModelCard v-for="model in cards" :key="model.id" :model="model" :public-text="state.publicText" @details="openModel" />
    </div>
    <a-skeleton v-else-if="state.publicModelsLoading" active :paragraph="{ rows: 4 }" />
    <a-empty v-else-if="state.publicModelsError" description="目录加载失败，请重试" />
    <a-empty v-else-if="state.publicModelsLoaded && !state.publicModels.length" description="当前暂无上架模型" />
    <a-empty v-else-if="state.publicModels.length" :description="search.trim() ? '没有匹配的模型' : '当前分类没有已发布模型'" />
    <a-empty v-else description="目录尚未加载；请刷新查看已发布模型" />
    <p v-if="cards.length" class="catalog-note muted">已上架模型均在此显示；暂不可调用的模型不提供调用示例。售价仅供参考，实际扣费以「积分消耗记录」为准。</p>
    <details v-if="cards.some(model => model.price?.unit === 'token')" class="token-pricing-example">
      <summary>如何理解每 100 万 Token 的参考价？</summary>
      <p>计算示例（非实际报价）：若未缓存输入和输出每 100 万 Token 分别为 10 和 40 积分，使用 80 万输入及 20 万输出、且无缓存，参考消耗为 16 积分。</p>
    </details>
    <a-drawer :open="!!selectedId" title="模型详情" width="min(620px, 100vw)" @close="closeModel">
      <template #extra><a-button :disabled="detailLoading" @click="openModel(selectedId)">刷新详情</a-button></template>
      <a-skeleton v-if="detailLoading" active aria-label="正在读取当前上架配置" />
      <a-alert v-else-if="detailError" :message="detailError" type="warning" show-icon />
      <template v-else-if="selectedModel">
        <header class="detail-header">
          <h2><ModelIcon :model-id="selectedModel.id" :upstream="selectedModel.icon" />{{ modelName(selectedModel) }}</h2>
          <p v-if="publicId(selectedModel)" class="detail-id">{{ selectedModel.callable === false ? '模型 ID：' : 'API 调用名：' }}<code>{{ publicId(selectedModel) }}</code></p>
          <div class="model-tags"><span v-for="mode in publicModes(selectedModel)" :key="mode" class="capability-tag">{{ mode }}</span><span v-for="feature in publicTextFeatures(selectedModel)" :key="feature" class="capability-tag secondary">{{ feature }}</span><a-tag v-if="selectedModel.callable === false">暂不可调用</a-tag></div>
          <p class="full-description">{{ publicDescription(selectedModel.description, 4096) }}</p>
        </header>
        <a-alert v-if="selectedModel.callable === false && selectedModel.unavailable_reason" class="availability-notice" type="warning" show-icon :message="selectedModel.unavailable_reason" />
        <ModelPrice :price="selectedModel.price" />
        <ModelGuide v-if="selectedModel.callable !== false" :key="selectedModel.id" :model="selectedModel" :public-id="publicId(selectedModel)" />
      </template>
    </a-drawer>
  </div>
</template>

<style scoped>
.availability-notice { margin-block: 14px; }
.catalog-controls { display: grid; gap: 16px; padding: 18px 20px; border: 1px solid var(--pro-line); border-radius: 14px; background: linear-gradient(120deg, var(--pro-tint), var(--pro-surface) 67%); }
.catalog-controls-title { display: flex; flex-wrap: wrap; gap: 12px; justify-content: space-between; align-items: center; }
.catalog-kicker { color: var(--pro-primary); font-weight: 700; font-size: 10px; letter-spacing: .16em; }
.catalog-controls h2, .detail-header h2 { margin: 3px 0 0; font-size: 20px; color: var(--pro-text); }
.public-model-search { width: min(100%, 268px); }
.category-count { margin-left: 3px; font-size: 11px; font-variant-numeric: tabular-nums; }
.catalog-grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(min(100%, 310px), 1fr)); gap: 16px; }
.detail-header h2 { display: flex; gap: 10px; align-items: flex-start; }
.detail-id { color: var(--pro-muted); }
.model-tags { display: flex; flex-wrap: wrap; gap: 6px; }
.capability-tag { border-radius: 6px; padding: 2px 7px; background: var(--pro-tint); color: var(--pro-primary); font-size: 12px; }
.capability-tag.secondary { background: var(--pro-subtle); color: var(--pro-muted); }
.catalog-note { margin: 0; font-size: 12px; }
.detail-header { overflow-wrap: anywhere; }
.full-description { white-space: pre-wrap; }
.detail-id { margin: 6px 0 10px; }
.public-detail-section { border-top: 1px solid var(--pro-line); margin-top: 12px; padding-top: 14px; }
.public-detail-section h3 { font-size: 15px; margin: 0 0 8px; }
.protocol-list { display: grid; gap: 8px; list-style: none; padding: 0; margin: 0; overflow-wrap: anywhere; }
.protocol-list li { display: grid; gap: 3px; padding: 10px 12px; background: var(--pro-subtle); border-radius: 8px; }
.parameter-list { display: grid; grid-template-columns: minmax(72px, 1fr) 2fr; gap: 6px 10px; margin: 0; }
.parameter-list dd { margin: 0; overflow-wrap: anywhere; }
.full-description { margin: 12px 0; }
.token-pricing-example summary { cursor: pointer; }
.token-pricing-example p { margin: 8px 0 0; }
</style>
