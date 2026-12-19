<script setup lang="ts">
import { computed, ref } from 'vue'
import { ApiOutlined, SearchOutlined } from '@ant-design/icons-vue'
import type { PublicModel } from '../../api/types'
import type { WorkspaceState } from '../../workspace/use-workspace'
import ModelIcon from '../../components/ModelIcon.vue'
import ModelPrice from './ModelPrice.vue'
import ModelGuide from './ModelGuide.vue'
import { publicConnectivity, publicModes, publicProtocols, supplierCopy } from './presentation'

const props = defineProps<{ state: WorkspaceState }>()
const category = ref('all')
const search = ref('')
const selectedId = ref('')
const categories = [{ value: 'all', label: '全部模型' }, { value: 'text', label: '文本' }, { value: 'image', label: '图片' }, { value: 'video', label: '视频' }]
function modelCategory(capability: string) {
  if (capability === 'image_generation' || capability === 'image_edit') return 'image'
  if (capability === 'video_generation') return 'video'
  return capability
}
function publicId(model: PublicModel) {
  return supplierCopy.test(model.id) ? '' : props.state.publicText(model.id, 160)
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
    if (term && ![publicId(model), modelName(model), ...modes, ...protocols.map(item => item.label)].some(value => value.toLowerCase().includes(term))) return []
    return [{ model, modes, protocols, connectivity: publicConnectivity(model) }]
  })
})
const selectedModel = computed(() => props.state.publicModels.find(model => model.id === selectedId.value))
const selectedConnectivity = computed(() => selectedModel.value ? publicConnectivity(selectedModel.value) : null)
</script>

<template>
  <div class="model-page public-catalog">
    <section class="catalog-controls" aria-label="模型目录筛选">
      <div class="catalog-controls-title">
        <div><span class="catalog-kicker">MODEL CATALOG</span><h2>按能力探索模型</h2></div>
        <a-input v-model:value="search" allow-clear placeholder="搜索模型、ID 或协议" aria-label="搜索模型、ID 或协议" class="public-model-search"><template #prefix><SearchOutlined /></template></a-input>
      </div>
      <div class="model-toolbar">
        <a-radio-group v-model:value="category" button-style="solid" aria-label="按模型类型筛选"><a-radio-button v-for="item in categories" :key="item.value" :value="item.value">{{ item.label }} <span class="category-count">{{ categoryCounts.get(item.value) ?? 0 }}</span></a-radio-button></a-radio-group>
        <span class="muted" aria-live="polite">显示 {{ cards.length }} / {{ state.publicModels.length }} 个模型</span>
      </div>
    </section>
    <ModelGuide />
    <a-alert v-if="state.publicModelsError" :message="state.publicModelsError" type="error" show-icon />
    <div v-if="cards.length" class="catalog-grid" aria-label="已发布模型">
      <article v-for="{ model, modes, protocols, connectivity } in cards" :key="model.id" class="catalog-card">
        <header class="model-header">
          <ModelIcon :model-id="model.id" :upstream="model.icon" />
          <div class="model-identity"><h3>{{ modelName(model) }}</h3><code v-if="publicId(model) && publicId(model) !== modelName(model)">{{ publicId(model) }}</code></div>
        </header>
        <div class="model-tags"><span v-for="mode in modes" :key="mode" class="capability-tag">{{ mode }}</span><span v-if="protocols.some(item => item.streaming)" class="capability-tag secondary">SSE</span><span v-if="protocols.some(item => item.async)" class="capability-tag secondary">异步</span></div>
        <p class="model-description">{{ publicDescription(model.description) }}</p>
        <p class="model-protocols"><ApiOutlined aria-hidden="true" /> <span>{{ protocols.map(item => item.label).join(' · ') || '暂无公开协议说明' }}</span></p>
        <ModelPrice :price="model.price" />
        <footer class="model-footer">
          <div class="connectivity">
            <span class="muted">连通率<span v-if="connectivity?.window"> · {{ connectivity.window }}</span></span>
            <div v-if="connectivity" class="connectivity-value"><progress :value="connectivity.rate" max="100" :style="{ '--rate-color': connectivity.color }" aria-label="连通率" /><strong>{{ connectivity.label }}</strong></div>
            <span v-else>暂无统计</span>
          </div>
          <a-button :aria-label="`查看 ${modelName(model)} 的详情`" @click="selectedId = model.id">查看详情</a-button>
        </footer>
      </article>
    </div>
    <a-skeleton v-else-if="state.publicModelsLoading" active :paragraph="{ rows: 4 }" />
    <a-empty v-else-if="state.publicModelsError" description="目录加载失败，请重试" />
    <a-empty v-else-if="state.publicModelsLoaded && !state.publicModels.length" description="当前暂无上架模型" />
    <a-empty v-else-if="state.publicModels.length" :description="search.trim() ? '没有匹配的模型' : '当前分类没有已发布模型'" />
    <a-empty v-else description="目录尚未加载；请刷新查看已发布模型" />
    <p v-if="cards.length" class="catalog-note muted">售价仅供参考，实际扣费以平台积分消耗记录为准。连通率为统计数据，不代表本次调用一定成功。</p>
    <details v-if="cards.some(({ model }) => model.price?.unit === 'token')" class="token-pricing-example">
      <summary>如何理解每 100 万 Token 的参考价？</summary>
      <p>计算示例（非实际报价）：若未缓存输入和输出每 100 万 Token 分别为 10 和 40 积分，使用 80 万输入及 20 万输出、且无缓存，参考消耗为 16 积分。</p>
    </details>
    <a-drawer :open="!!selectedModel" title="模型详情" width="min(620px, 100vw)" @close="selectedId = ''">
      <template v-if="selectedModel">
        <header class="detail-header">
          <h2><ModelIcon :model-id="selectedModel.id" :upstream="selectedModel.icon" />{{ modelName(selectedModel) }}</h2>
          <p v-if="publicId(selectedModel)" class="detail-id">公开模型 ID：<code>{{ publicId(selectedModel) }}</code></p>
          <div class="model-tags"><span v-for="mode in publicModes(selectedModel)" :key="mode" class="capability-tag">{{ mode }}</span></div>
          <p class="full-description">{{ publicDescription(selectedModel.description, 4096) }}</p>
        </header>
        <ModelPrice :price="selectedModel.price" />
        <p class="detail-connectivity muted">连通率：{{ selectedConnectivity?.label ?? '暂无统计' }}<template v-if="selectedConnectivity?.window"> · {{ selectedConnectivity.window }}</template></p>
        <ModelGuide :key="selectedModel.id" :model="selectedModel" :public-id="publicId(selectedModel)" />
      </template>
    </a-drawer>
  </div>
</template>

<style scoped>
.catalog-controls { display: grid; gap: 16px; padding: 18px 20px; border: 1px solid var(--pro-line); border-radius: 14px; background: linear-gradient(120deg, var(--pro-tint), var(--pro-surface) 67%); }
.catalog-controls-title { display: flex; flex-wrap: wrap; gap: 12px; justify-content: space-between; align-items: center; }
.catalog-kicker { color: var(--pro-primary); font-weight: 700; font-size: 10px; letter-spacing: .16em; }
.catalog-controls h2, .detail-header h2 { margin: 3px 0 0; font-size: 20px; color: var(--pro-text); }
.public-model-search { width: min(100%, 268px); }
.category-count { margin-left: 3px; font-size: 11px; font-variant-numeric: tabular-nums; }
.catalog-grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(min(100%, 310px), 1fr)); gap: 16px; }
.catalog-card { min-width: 0; display: flex; flex-direction: column; gap: 12px; padding: 16px; background: var(--pro-surface); border: 1px solid var(--pro-line); border-radius: 14px; overflow-wrap: anywhere; }
.catalog-card:hover, .catalog-card:focus-within { border-color: var(--pro-accent-line); box-shadow: var(--pro-shadow); }
.model-header, .detail-header h2 { display: flex; gap: 10px; align-items: flex-start; }
.model-identity { min-width: 0; flex: 1; }
.model-identity h3 { margin: 1px 0 3px; font-size: 16px; line-height: 1.3; }
.model-identity code, .detail-id { color: var(--pro-muted); }
.model-tags { display: flex; flex-wrap: wrap; gap: 6px; }
.capability-tag { border-radius: 6px; padding: 2px 7px; background: var(--pro-tint); color: var(--pro-primary); font-size: 12px; }
.capability-tag.secondary { background: var(--pro-subtle); color: var(--pro-muted); }
.catalog-card .model-description { margin: 0; display: -webkit-box; -webkit-box-orient: vertical; -webkit-line-clamp: 2; overflow: hidden; color: var(--pro-muted); }
.model-protocols { display: flex; align-items: baseline; gap: 6px; margin: 0; color: var(--pro-muted); font-size: 12px; }
.catalog-card :deep(.price-panel) { margin-top: auto; }
.model-footer { display: flex; gap: 8px 12px; flex-wrap: wrap; align-items: center; justify-content: space-between; border-top: 1px solid var(--pro-line); padding-top: 10px; }
.connectivity { display: grid; gap: 3px; font-size: 12px; }
.connectivity-value { display: flex; gap: 7px; align-items: center; font-variant-numeric: tabular-nums; }
.connectivity-value progress { width: 62px; height: 6px; accent-color: var(--rate-color); }
.catalog-note { margin: 0; font-size: 12px; }
.detail-header { overflow-wrap: anywhere; }
.detail-id, .detail-connectivity { margin: 6px 0 10px; }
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
