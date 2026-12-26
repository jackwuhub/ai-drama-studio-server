<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import type { ChannelMapping } from '../../api/model-templates'
import type { UpstreamCatalogModel, UpstreamModelType, UpstreamOffering } from '../../api/types'
import type { WorkspaceState } from '../../workspace/use-workspace'
import { XIAOXIAO_SCOPE } from '../../api/types'
import { DialogHost } from '../../components/dialog-presence'
import XiaoxiaoIntegrationDetails from './XiaoxiaoIntegrationDetails.vue'

const props = defineProps<{ open: boolean; state: WorkspaceState; channelName: string; scope?: string; modelId: string
  modelType?: UpstreamModelType; offering?: UpstreamOffering; catalog?: UpstreamCatalogModel; protocol?: string }>()
const emit = defineEmits<{ close: [] }>()
const mapping = ref<ChannelMapping>()
const protocol = ref<string>()
const loading = ref(false)
const unavailable = ref(false)
watch(() => [props.open, props.offering?.offering_id] as const, async ([open, id], _, onCleanup) => {
  mapping.value = undefined
  protocol.value = props.protocol ?? props.offering?.request_protocol
  unavailable.value = false
  loading.value = false
  if (!open || !id) return
  let cancelled = false
  onCleanup(() => { cancelled = true })
  loading.value = true
  try {
    const config = await props.state.api.modelConfiguration(id)
    if (!cancelled) { mapping.value = config.template.channel_mapping; protocol.value = config.request_protocol ?? protocol.value }
  } catch { if (!cancelled) unavailable.value = true }
  finally { if (!cancelled) loading.value = false }
}, { immediate: true })
const xiaoxiao = computed(() => props.scope === XIAOXIAO_SCOPE)
const type = computed<UpstreamModelType>(() => props.modelType ??
  (props.offering?.capability === 'text' ? 'text' : props.offering?.capability === 'video_generation' ? 'video' : props.offering ? 'image' : 'other'))
const spec = computed(() => props.catalog?.upstream_spec ?? {})
const description = computed(() => typeof spec.value.description === 'string' ? spec.value.description : props.offering?.upstream_description)
const parameters = computed(() => {
  if (props.offering?.xiaoxiao_catalog_details?.parameters?.length) return props.offering.xiaoxiao_catalog_details.parameters
  return spec.value.parameters
})
const endpoints = computed(() => props.offering?.xiaoxiao_catalog_details?.endpoints ?? [])
const raw = (value: unknown) => typeof value === 'string' ? value : JSON.stringify(value, null, 2)
const knownBilling = computed(() => [spec.value.billing_mode, spec.value.video_billing_unit, spec.value.billing_expr]
  .some(value => value != null && value !== ''))
</script>

<template>
  <DialogHost :open="open">
    <a-modal :open="open" centered title="渠道参考信息" width="min(900px, calc(100vw - 32px))" :footer="null" @cancel="emit('close')">
      <div class="channel-reference">
        <a-descriptions bordered size="small" :column="{xs:1, sm:2}">
          <a-descriptions-item label="渠道">{{ channelName }}</a-descriptions-item>
          <a-descriptions-item label="模型 ID"><code>{{ modelId }}</code></a-descriptions-item>
        </a-descriptions>
        <section>
          <h3>模型说明</h3>
          <p class="reference-text">{{ description || '暂无已保存的上游说明。' }}</p>
        </section>
        <section>
          <h3>模型参数</h3>
          <pre v-if="parameters && (typeof parameters !== 'object' || Object.keys(parameters).length)">{{ raw(parameters) }}</pre>
          <p v-else class="muted">暂无已保存的模型参数资料。</p>
        </section>
        <section>
          <h3>模型接口与计费资料</h3>
          <p v-for="endpoint in endpoints" :key="endpoint.method + endpoint.path"><code>{{ endpoint.method }} {{ endpoint.path }}</code></p>
          <pre v-if="spec.endpoint">{{ raw(spec.endpoint) }}</pre>
          <pre v-if="knownBilling">{{ raw({ billing_mode: spec.billing_mode, video_billing_unit: spec.video_billing_unit, billing_expr: spec.billing_expr }) }}</pre>
          <p v-if="!endpoints.length && !spec.endpoint && !knownBilling" class="muted">暂无已保存的模型专属接口或计费资料。</p>
        </section>
        <section v-if="xiaoxiao">
          <h3>渠道适配器参考</h3>
          <p class="muted">以下是平台已实现的适配器规则，具体模型支持范围以模型资料为准。</p>
          <XiaoxiaoIntegrationDetails v-if="type !== 'other'" :model-type="type" :protocol="protocol" :mapping="mapping" />
          <p v-else class="muted">模型类型未确认，暂不展示请求字段。</p>
          <h4>账单核对</h4>
          <p><code>GET /api/log/self</code></p>
          <p>按原请求 ID 和模型 ID 匹配消费及退款，使用核实额度换算净消费。加价比例由平台配置。</p>
        </section>
        <p v-if="loading" role="status">正在读取已保存的映射…</p>
        <a-alert v-if="unavailable" type="warning" show-icon message="未能读取已保存的映射，当前显示适配器参考。" />
        <div class="reference-actions"><a-button @click="emit('close')">关闭</a-button></div>
      </div>
    </a-modal>
  </DialogHost>
</template>

<style scoped>
.channel-reference, .channel-reference section { display:grid; gap:12px; min-width:0; overflow-wrap:anywhere }
.channel-reference h3, .channel-reference h4, .channel-reference p, .channel-reference pre { margin:0 }
.channel-reference pre, .reference-text { white-space:pre-wrap; overflow-wrap:anywhere }
.channel-reference pre { background:var(--pro-subtle); padding:10px; }
.reference-actions { display:flex; justify-content:flex-end }
</style>
