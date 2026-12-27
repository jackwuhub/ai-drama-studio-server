<script setup lang="ts">
import { computed } from 'vue'
import type { Generation, GenerationDetails, PixelSize } from '../../api/types'
import { formatBusinessNumber } from '../../shared/business-number.ts'

const props = defineProps<{ type: Generation['type']; details?: GenerationDetails }>()
const pixels = (size?: PixelSize) => size ? `${formatBusinessNumber(size.width)} × ${formatBusinessNumber(size.height)} 像素` : undefined
const quantity = (value: number | undefined, unit = '') =>
  value == null ? undefined : `${formatBusinessNumber(value)}${unit ? ` ${unit}` : ''}`
const requestRows = computed(() => props.details?.parameters ?? [])
const observedRows = computed(() => {
  const d = props.details ?? {}
  if (props.type === 'text') return [
    { label: '输入 Token', value: quantity(d.input_tokens) },
    { label: '输出 Token', value: quantity(d.output_tokens) },
  ]
  if (props.type === 'image') return [
    { label: '实际图片尺寸', value: pixels(d.image_size) },
  ].filter(row => row.value != null)
  return [
    { label: '实际视频时长', value: quantity(d.actual_seconds, '秒') },
    { label: '实际视频分辨率', value: pixels(d.video_resolution) },
  ].filter(row => row.value != null)
})
</script>

<template>
  <template v-if="type !== 'text' || requestRows.length">
    <a-descriptions v-if="requestRows.length" title="请求参数" class="request-settings" size="small" bordered :column="1">
      <a-descriptions-item v-for="row in requestRows" :key="row.name" :label="row.label">{{ row.value }}</a-descriptions-item>
    </a-descriptions>
    <p v-else class="muted">暂无已记录的请求参数</p>
  </template>
  <a-descriptions v-if="observedRows.length" size="small" bordered :column="1">
    <a-descriptions-item v-for="row in observedRows" :key="row.label" :label="row.label">
      <span v-if="row.value != null">{{ row.value }}</span>
      <span v-else class="muted">暂无记录</span>
    </a-descriptions-item>
  </a-descriptions>
</template>

<style scoped>
.request-settings { margin-bottom: 12px; }
</style>
