<script setup lang="ts">
import { computed } from 'vue'
import type { Generation, GenerationDetails, PixelSize } from '../../api/types'

const props = defineProps<{ type: Generation['type']; details?: GenerationDetails }>()
const integer = new Intl.NumberFormat('zh-CN')
const decimal = new Intl.NumberFormat('zh-CN', { maximumFractionDigits: 3 })
const pixels = (size: PixelSize | undefined) => size ? `${size.width} × ${size.height} 像素` : undefined
const count = (value?: number) => value == null ? undefined : integer.format(value)
const requestRows = computed(() => {
  const d = props.details ?? {}
  const aspect = { label: '宽高比', value: d.requested_aspect_ratio }
  const images = { label: '参考图片数量', value: count(d.reference_image_count) }
  if (props.type === 'image') return [
    { label: '尺寸', value: d.requested_image_size },
    aspect,
    { label: '图片数量', value: count(d.requested_image_count) },
    { label: '画质', value: d.requested_quality },
    { label: '输出格式', value: d.requested_image_format?.toUpperCase() },
    images,
  ].filter(row => row.value != null)
  if (props.type === 'video') return [
    { label: '时长', value: d.requested_seconds == null ? undefined : `${integer.format(d.requested_seconds)} 秒` },
    { label: '分辨率', value: d.requested_resolution },
    aspect,
    { label: '帧率', value: d.requested_fps == null ? undefined : `${integer.format(d.requested_fps)} FPS` },
    images,
    { label: '参考视频数量', value: count(d.reference_video_count) },
    { label: '参考音频数量', value: count(d.reference_audio_count) },
  ].filter(row => row.value != null)
  return []
})
const observedRows = computed(() => {
  const d = props.details ?? {}
  if (props.type === 'text') return [
    { label: '输入 Token', value: d.input_tokens == null ? undefined : integer.format(d.input_tokens) },
    { label: '输出 Token', value: d.output_tokens == null ? undefined : integer.format(d.output_tokens) },
  ]
  if (props.type === 'image') return [
    { label: '实际图片尺寸', value: pixels(d.image_size) },
  ]
  return [
    { label: '实际视频时长', value: d.actual_seconds == null ? undefined : d.actual_seconds < .001 ? '<0.001 秒' : `${decimal.format(d.actual_seconds)} 秒` },
    { label: '实际视频分辨率', value: pixels(d.video_resolution) },
  ]
})
</script>

<template>
  <template v-if="type !== 'text'">
    <a-descriptions v-if="requestRows.length" title="请求参数" class="request-settings" size="small" bordered :column="1">
      <a-descriptions-item v-for="row in requestRows" :key="row.label" :label="row.label">{{ row.value }}</a-descriptions-item>
    </a-descriptions>
    <p v-else class="muted">暂无已记录的请求参数</p>
  </template>
  <a-descriptions size="small" bordered :column="1">
    <a-descriptions-item v-for="row in observedRows" :key="row.label" :label="row.label">
      <span v-if="row.value != null">{{ row.value }}</span>
      <span v-else class="muted">暂无记录</span>
    </a-descriptions-item>
  </a-descriptions>
</template>

<style scoped>
.request-settings { margin-bottom: 12px; }
</style>
