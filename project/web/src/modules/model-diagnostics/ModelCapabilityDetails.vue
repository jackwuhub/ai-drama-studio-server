<script setup lang="ts">
import type { UpstreamOffering } from '../../api/types'
import { formatBusinessNumber } from '../../shared/business-number'
import { modelModeLabels } from '../../shared/model-catalog'
import { computed } from 'vue'
import { platformPriceDetails } from './capability-price-details'

const props = defineProps<{ offering?: UpstreamOffering }>()
const prices = computed(() => platformPriceDetails(props.offering))
const visibleParameters = computed(() => Object.entries(props.offering?.published_capability?.parameters ?? {}).filter(([name, value]) => name !== 'temperature' && (name !== 'stream' || value !== false)))

function show(value: unknown): string {
  if (value == null || typeof value === 'number') return formatBusinessNumber(value)
  if (Array.isArray(value)) return value.map(show).join('、')
  return typeof value === 'object' ? JSON.stringify(value) : String(value)
}
const modeLabel = (mode: string) => (modelModeLabels as Record<string, string>)[mode] ?? mode
const parameterFields = { required: '必填', default: '默认', values: '可选值', options: '可选值', allowed_values: '允许值', minimum: '最小', maximum: '最大', step: '步长' }
function parameterSummary(spec: unknown) {
  if (typeof spec === 'boolean') return spec ? '支持' : '不支持'
  if (!spec || typeof spec !== 'object' || Array.isArray(spec)) return show(spec)
  const entries = Object.entries(spec).filter(([key, value]) => value != null && Object.hasOwn(parameterFields, key))
  return entries.map(([key, value]) => key === 'required' ? (value ? '必填' : '选填') : `${parameterFields[key as keyof typeof parameterFields]}：${show(value)}`).join(' · ') || '未提供参数限制'
}
</script>

<template>
  <section class="cap-details">
    <div v-if="offering?.available && offering.published_capability" class="cap-tables">
      <a-descriptions v-if="offering.published_capability" title="平台生效能力与参数" bordered size="small" :column="{ xs: 1, sm: 2 }">
        <a-descriptions-item v-if="offering.published_capability.modes.length" label="公开能力">{{ offering.published_capability.modes.map(modeLabel).join('、') }}</a-descriptions-item>
        <a-descriptions-item v-if="offering.published_capability.max_output_tokens" label="最大输出 Token">{{ formatBusinessNumber(offering.published_capability.max_output_tokens) }}</a-descriptions-item>
        <a-descriptions-item v-for="[name, spec] in visibleParameters" :key="name">
          <template #label><template v-if="name === 'stream'">流式输出</template><template v-else-if="name === 'image_input'">图片输入</template><code v-else>{{ name }}</code></template>
          {{ parameterSummary(spec) }}
        </a-descriptions-item>
        <a-descriptions-item v-if="!visibleParameters.length" label="参数限制">未公布额外限制</a-descriptions-item>
        <a-descriptions-item v-for="pair in offering.published_capability.parameter_pairs ?? []" :key="pair.fields.join(':')" :span="2">
          <template #label>允许的组合（{{ pair.fields.join(' + ') }}）</template>
          {{ pair.pairs.map(values => values.map(show).join(' + ')).join('；') }}
        </a-descriptions-item>
      </a-descriptions>
    </div>
    <p v-else class="muted">{{ offering?.available ? '当前服务未返回公开能力详情。' : '暂无生效的公开能力。' }}</p>
    <div v-if="prices.length" class="cap-tables">
      <a-descriptions title="平台价格参数" bordered size="small" :column="{ xs: 1, sm: 2 }">
        <a-descriptions-item v-for="(price, index) in prices" :key="index" :label="price.label">{{ price.value }}</a-descriptions-item>
      </a-descriptions>
    </div>
  </section>
</template>

<style scoped>
.cap-details { margin-block: 16px; }
.cap-tables { display: grid; gap: 16px; min-width: 0; overflow-wrap: anywhere; }
</style>
