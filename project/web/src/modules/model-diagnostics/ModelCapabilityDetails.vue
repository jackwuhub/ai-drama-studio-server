<script setup lang="ts">
import type { UpstreamOffering } from '../../api/types'
import { formatBusinessNumber } from '../../shared/business-number'
import { modelModeLabels, protocolLabels, protocolSummary } from '../../shared/model-catalog'

defineProps<{ offering?: UpstreamOffering }>()

function show(value: unknown): string {
  if (value == null || typeof value === 'number') return formatBusinessNumber(value)
  if (Array.isArray(value)) return value.map(show).join('、')
  return typeof value === 'object' ? JSON.stringify(value) : String(value)
}
const modeLabel = (mode: string) => (modelModeLabels as Record<string, string>)[mode] ?? mode
const rateUnits: Record<string, string> = { per_second: '秒', per_request: '次', per_image: '张', per_1m_tokens: '百万 Token' }
const rateDimensions: Record<string, string> = { generation: '生成', image_output: '图片输出', input: '输入', output: '输出',
  cache_read: '缓存读取', cache_write: '缓存写入', reference_video: '参考视频', request_fee: '附加费用' }
const parameterFields = { required: '必填', default: '默认', values: '可选值', options: '可选值', allowed_values: '允许值', minimum: '最小', maximum: '最大', step: '步长' }
function parameterSummary(spec: unknown) {
  if (!spec || typeof spec !== 'object' || Array.isArray(spec)) return show(spec)
  const entries = Object.entries(spec).filter(([key, value]) => value != null && Object.hasOwn(parameterFields, key))
  return entries.map(([key, value]) => key === 'required' ? (value ? '必填' : '选填') : `${parameterFields[key as keyof typeof parameterFields]}：${show(value)}`).join(' · ') || '未提供参数限制'
}
</script>

<template>
  <section v-if="offering?.xiaoxiao_catalog_details" class="cap-details">
    <div class="cap-tables">
      <a-descriptions title="上游参数参考" bordered size="small" :column="{ xs: 1, sm: 2 }">
        <a-descriptions-item v-for="endpoint in offering.xiaoxiao_catalog_details.endpoints" :key="endpoint.method + endpoint.path" label="接口路径">
          <code>{{ endpoint.method }} {{ endpoint.path }}</code>
        </a-descriptions-item>
        <a-descriptions-item v-for="field in offering.xiaoxiao_catalog_details.parameters" :key="field.name" :label="field.name">
          {{ parameterSummary({ ...field, options: field.options?.length ? field.options : field.examples }) }}
        </a-descriptions-item>
        <a-descriptions-item v-for="media in offering.xiaoxiao_catalog_details.media" :key="media.kind + ':' + media.role" label="素材限制">
          {{ media.role }} {{ media.kind }}<template v-if="media.max_count"> · 最多 {{ media.max_count }} 个</template>
          <template v-if="media.max_mb"> · 单个 {{ media.max_mb }} MB</template>
          <template v-if="media.max_total_mb"> · 合计 {{ media.max_total_mb }} MB</template>
        </a-descriptions-item>
      </a-descriptions>
      <a-descriptions v-if="offering.xiaoxiao_catalog_details.raw_price || offering.xiaoxiao_catalog_details.rates?.length"
        title="上游报价" bordered size="small" :column="1">
        <a-descriptions-item v-if="offering.xiaoxiao_catalog_details.raw_price" label="原始报价">{{ offering.xiaoxiao_catalog_details.raw_price }}</a-descriptions-item>
        <a-descriptions-item v-for="rate in offering.xiaoxiao_catalog_details.rates ?? []" :key="rate.tier + ':' + rate.dimension + ':' + rate.unit" :label="rate.tier">
          {{ rateDimensions[rate.dimension] ?? rate.dimension }} · ¥{{ rate.rate }} / {{ rateUnits[rate.unit] ?? rate.unit }}<template v-if="rate.threshold"> · {{ rate.threshold }}</template>
        </a-descriptions-item>
      </a-descriptions>
    </div>
  </section>
  <section class="cap-details">
    <h4>当前已上架生效</h4>
    <div v-if="offering?.available && (offering.published_capability || offering.api?.length)" class="cap-tables">
      <a-descriptions v-if="offering.published_capability" title="公开能力与参数" bordered size="small" :column="{ xs: 1, sm: 2 }">
        <a-descriptions-item v-if="offering.published_capability.modes.length" label="公开能力">{{ offering.published_capability.modes.map(modeLabel).join('、') }}</a-descriptions-item>
        <a-descriptions-item v-if="offering.published_capability.max_output_tokens" label="最大输出 Token">{{ formatBusinessNumber(offering.published_capability.max_output_tokens) }}</a-descriptions-item>
        <a-descriptions-item v-for="(spec, name) in offering.published_capability.parameters" :key="name">
          <template #label><code>{{ name }}</code></template>
          {{ parameterSummary(spec) }}
        </a-descriptions-item>
        <a-descriptions-item v-if="!Object.keys(offering.published_capability.parameters).length" label="参数限制">未公布额外限制</a-descriptions-item>
        <a-descriptions-item v-for="pair in offering.published_capability.parameter_pairs ?? []" :key="pair.fields.join(':')" :span="2">
          <template #label>允许的组合（{{ pair.fields.join(' + ') }}）</template>
          {{ pair.pairs.map(values => values.map(show).join(' + ')).join('；') }}
        </a-descriptions-item>
      </a-descriptions>
      <a-descriptions v-for="route in offering.api ?? []" :key="`${route.protocol}:${route.endpoint}`"
        :title="protocolLabels[route.protocol] ?? route.protocol" bordered size="small" :column="{ xs: 1, sm: 2 }">
        <a-descriptions-item label="调用方式">{{ protocolSummary(route) }}</a-descriptions-item>
        <a-descriptions-item label="接口路径"><code>{{ route.endpoint }}</code></a-descriptions-item>
        <a-descriptions-item v-if="route.media_inputs" label="素材" :span="2">{{ Object.entries(route.media_inputs).map(([field, count]) => `${field} × ${formatBusinessNumber(count)}`).join('、') }}</a-descriptions-item>
        <a-descriptions-item v-for="slot in [route.image_upload, ...Object.values(route.video_uploads ?? {})].filter(slot => !!slot)" :key="slot!.name" :label="slot!.name" :span="2">
          {{ slot!.required ? '必填' : '选填' }} · 最多 {{ formatBusinessNumber(slot!.max_count) }} 个，每个 {{ formatBusinessNumber(slot!.max_bytes) }} 字节 · {{ slot!.mime_types.join('、') }}
        </a-descriptions-item>
      </a-descriptions>
    </div>
    <p v-else class="muted">{{ offering?.available ? '当前服务未返回公开能力详情。' : '暂无生效的公开能力。' }}</p>
  </section>
</template>

<style scoped>
.cap-details { margin-block: 16px; }
.cap-tables { display: grid; gap: 16px; min-width: 0; overflow-wrap: anywhere; }
</style>
