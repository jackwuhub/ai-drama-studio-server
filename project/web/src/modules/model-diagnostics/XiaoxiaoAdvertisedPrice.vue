<script setup lang="ts">
import { computed } from 'vue'
import type { XiaoxiaoAdvertisedRate } from '../../api/xiaoxiao-price-follow'
import { previewXiaoxiaoAdvertisedRate } from './xiaoxiao-price-follow'

const props = defineProps<{ rates: readonly XiaoxiaoAdvertisedRate[]; markup?: string; rawPrice?: string; historical?: boolean }>()
const tiers = new Map([['base', '标准档'], ['long_context', '长上下文档'], ['peak', '高峰档'], ['off_peak', '低峰档']])
const dimensions = new Map([['input', '输入'], ['output', '输出'], ['cache_read', '缓存读取'], ['cache_write', '缓存写入'],
  ['generation', '生成'], ['reference_video', '参考视频'], ['image_output', '输出图片']])
const units = new Map([['per_1m_tokens', '百万 Token'], ['per_request', '次'], ['per_image', '张'], ['per_second', '秒']])
const qualifiers = new Map([['starting_at', '起价'], ['includes_reference_video', '含参考视频时长'],
  ['reference_video_surcharge', '参考视频另计'], ['starred', '上游标注 *'], ['image_request_vs_output', '上游按次 / 按张口径不一致']])
const rows = computed(() => props.rates.map(row => ({
  ...row,
  key: JSON.stringify([row.tier, row.dimension, row.threshold, row.qualifier, row.unit, row.rate]),
  tierLabel: tiers.get(row.tier) ?? row.tier,
  dimensionLabel: dimensions.get(row.dimension) ?? row.dimension,
  unitLabel: units.get(row.unit) ?? row.unit,
  condition: [row.threshold !== row.tier ? row.threshold : undefined,
    ...(row.qualifier?.split(',').map(value => qualifiers.get(value) ?? value) ?? [])].filter(Boolean).join(' · '),
  preview: previewXiaoxiaoAdvertisedRate(row.rate, props.markup),
})))
</script>

<template>
  <section class="advertised-price" :aria-label="historical ? '上次同步目录报价' : '上游目录报价'">
    <h3>{{ historical ? '上次同步目录报价' : '上游目录报价' }}</h3>
    <p class="muted">仅供参考。预览按 1 元 = 1 积分加价换算，不代表生效售价。</p>
    <a-table row-key="key" :data-source="rows" :pagination="false">
      <a-table-column key="tier" title="档位 / 条件">
        <template #default="{ record }">
          {{ record.tierLabel }}<span v-if="record.condition" class="quote-meta muted">{{ record.condition }}</span>
        </template>
      </a-table-column>
      <a-table-column key="dimension" title="维度 / 单位">
        <template #default="{ record }">
          {{ record.dimensionLabel }}<span class="quote-meta muted">每{{ record.unitLabel }}</span>
        </template>
      </a-table-column>
      <a-table-column key="rate" data-index="rate" title="目录单价（元）" align="right" class-name="quote-number" />
      <a-table-column key="preview" title="加价预览（积分）" align="right" class-name="quote-number">
        <template #default="{ record }">{{ record.preview ?? '—' }}</template>
      </a-table-column>
    </a-table>
    <details v-if="rawPrice">
      <summary>查看同步原始报价</summary>
      <p>{{ rawPrice }}</p>
    </details>
  </section>
</template>

<style scoped>
.advertised-price { display:grid; gap:14px; min-width:0; overflow-wrap:anywhere }
.advertised-price h3, .advertised-price p { margin:0 }
.advertised-price summary { cursor:pointer }
.quote-meta { display:block }
.advertised-price :deep(.quote-number) { font-variant-numeric:tabular-nums }
</style>
