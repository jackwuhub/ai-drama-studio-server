<script setup lang="ts">
import { computed } from 'vue'
import { ApiOutlined } from '@ant-design/icons-vue'
import type { PublicModel } from '../../api/types'
import ModelIcon from '../../components/ModelIcon.vue'
import ModelPrice from './ModelPrice.vue'
import { publicConnectivity, publicModes, publicProtocols, supplierCopy } from './presentation'

const props = defineProps<{ model: PublicModel; publicText: (value: string, limit?: number) => string }>()
const emit = defineEmits<{ details: [id: string] }>()
const id = computed(() => supplierCopy.test(props.model.id) ? '' : props.publicText(props.model.id, 160))
const name = computed(() => {
  const value = !supplierCopy.test(props.model.name) && props.publicText(props.model.name, 120).trim()
  return value && value !== '平台模型' ? value : id.value || '平台模型'
})
const description = computed(() => {
  const value = props.model.description
  return value?.trim() && !supplierCopy.test(value) ? `${props.publicText(value, 240)}${value.length > 240 ? '…' : ''}` : '暂无公开说明'
})
const modes = computed(() => publicModes(props.model))
const protocols = computed(() => publicProtocols(props.model.api))
const connectivity = computed(() => publicConnectivity(props.model))
</script>

<template>
  <article class="catalog-card">
    <header class="model-header" data-workspace-reveal="content">
      <ModelIcon :model-id="model.id" :upstream="model.icon" />
      <div class="model-identity"><h3>{{ name }}</h3><code v-if="id && id !== name">{{ id }}</code></div>
    </header>
    <div class="model-tags"><span v-for="mode in modes" :key="mode" class="capability-tag">{{ mode }}</span><span v-if="protocols.some(item => item.streaming)" class="capability-tag secondary">SSE</span><span v-if="protocols.some(item => item.async)" class="capability-tag secondary">异步</span></div>
    <p class="model-description" data-workspace-reveal="content">{{ description }}</p>
    <p class="model-protocols"><ApiOutlined aria-hidden="true" /> <span>{{ protocols.map(item => item.label).join(' · ') || '暂无公开协议说明' }}</span></p>
    <ModelPrice :price="model.price" listing data-workspace-reveal="content" />
    <footer class="model-footer" data-workspace-reveal="content">
      <div class="connectivity">
        <span class="muted">连通率<span v-if="connectivity?.window"> · {{ connectivity.window }}</span></span>
        <div v-if="connectivity" class="connectivity-value"><progress :value="connectivity.rate" max="100" :style="{ '--rate-color': connectivity.color }" aria-label="连通率" /><strong>{{ connectivity.label }}</strong></div>
        <span v-else>暂无统计</span>
      </div>
      <a-button :aria-label="`查看 ${name} 的详情`" @click="emit('details', model.id)">查看详情</a-button>
    </footer>
  </article>
</template>

<style scoped>
.catalog-card { min-width:0; display:flex; flex-direction:column; gap:12px; padding:16px; background:var(--pro-surface); border:1px solid var(--pro-line); border-radius:14px; overflow-wrap:anywhere; }
.catalog-card:hover, .catalog-card:focus-within { border-color:var(--pro-accent-line); box-shadow:var(--pro-shadow); }
.model-header { display:flex; gap:10px; align-items:flex-start; }
.model-identity { min-width:0; flex:1; }
.model-identity h3 { margin:1px 0 3px; font-size:16px; line-height:1.3; }
.model-identity code { color:var(--pro-muted); }
.model-tags { display:flex; flex-wrap:wrap; gap:6px; }
.capability-tag { border-radius:6px; padding:2px 7px; background:var(--pro-tint); color:var(--pro-primary); font-size:12px; }
.capability-tag.secondary { background:var(--pro-subtle); color:var(--pro-muted); }
.model-description { margin:0; display:-webkit-box; -webkit-box-orient:vertical; -webkit-line-clamp:2; overflow:hidden; color:var(--pro-muted); }
.model-protocols { display:flex; align-items:baseline; gap:6px; margin:0; color:var(--pro-muted); font-size:12px; }
.catalog-card :deep(.price-panel) { margin-top:auto; }
.model-footer { display:flex; gap:8px 12px; flex-wrap:wrap; align-items:center; justify-content:space-between; border-top:1px solid var(--pro-line); padding-top:10px; }
.connectivity { display:grid; gap:3px; font-size:12px; }
.connectivity-value { display:flex; gap:7px; align-items:center; font-variant-numeric:tabular-nums; }
.connectivity-value progress { width:62px; height:6px; accent-color:var(--rate-color); }
</style>
