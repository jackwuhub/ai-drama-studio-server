<script setup lang="ts">
import { computed } from 'vue'
import type { Generation, GenerationDetails, PixelSize } from '../../api/types'

const props = defineProps<{ type: Generation['type']; details?: GenerationDetails }>()
const integer = new Intl.NumberFormat('zh-CN')
const decimal = new Intl.NumberFormat('zh-CN', { maximumFractionDigits: 3 })
const pixels = (size: PixelSize | undefined) => size ? `${size.width} × ${size.height} 像素` : undefined
const rows = computed(() => {
  const d = props.details ?? {}
  if (props.type === 'text') return [
    { label: '输入 Token', value: d.input_tokens == null ? undefined : integer.format(d.input_tokens) },
    { label: '输出 Token', value: d.output_tokens == null ? undefined : integer.format(d.output_tokens) },
  ]
  if (props.type === 'image') return [
    { label: '请求尺寸', value: d.requested_image_size },
    { label: '实际图片尺寸', value: pixels(d.image_size) },
  ]
  return [
    { label: '请求时长', value: d.requested_seconds == null ? undefined : `${integer.format(d.requested_seconds)} 秒` },
    { label: '实际视频时长', value: d.actual_seconds == null ? undefined : d.actual_seconds < .001 ? '<0.001 秒' : `${decimal.format(d.actual_seconds)} 秒` },
    { label: '请求分辨率', value: d.requested_resolution },
    { label: '实际视频分辨率', value: pixels(d.video_resolution) },
  ]
})
</script>

<template>
  <a-descriptions size="small" bordered :column="1">
    <a-descriptions-item v-for="row in rows" :key="row.label" :label="row.label">
      <span v-if="row.value != null">{{ row.value }}</span>
      <span v-else class="muted">暂无记录</span>
    </a-descriptions-item>
  </a-descriptions>
</template>
