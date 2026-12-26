<script setup lang="ts">
import { computed } from 'vue'
import type { UpstreamModelType } from '../../api/types'

type Mapping = { request_fields?: Record<string, string>; submit_path?: string; task_path?: string;
  submit_fields?: Record<string, string>; task_fields?: Record<string, string>; statuses?: Record<string, string> }
const props = defineProps<{ modelType: UpstreamModelType; protocol?: string; mapping?: Mapping }>()
const defaultRoute = computed(() => props.modelType === 'image'
  ? props.protocol === 'openai_image_edit' ? '/v1/images/edits' : '/v1/images/generations'
  : props.modelType === 'video' ? '/v1/videos' : '/v1/chat/completions')
const route = computed(() => props.mapping?.submit_path || defaultRoute.value)
const taskRoute = computed(() => props.mapping?.task_path || '/v1/videos/{id}')
const requestFields = computed(() => props.modelType === 'text' ? ['model', 'messages', 'stream']
  : props.modelType === 'image' ? ['model', 'prompt', 'size', 'quality', 'n',
    ...(props.protocol === 'openai_image_edit' ? ['image'] : [])]
  : ['model', 'prompt', 'seconds', 'resolution', 'size', 'aspect_ratio', 'reference_images', 'reference_videos', 'reference_audios'])
const requestRows = computed(() => [...new Set([...requestFields.value, ...Object.keys(props.mapping?.request_fields ?? {})])]
  .map(field => ({ field, target: props.mapping?.request_fields?.[field] || field,
    source: props.mapping?.request_fields?.[field] ? '自定义' : '适配器默认' })))
const defaults = computed((): Record<string, string> => props.modelType === 'text'
  ? { request_id: '响应请求编号', choices: 'choices', usage: 'usage' }
  : props.modelType === 'image' ? { request_id: '响应请求编号', task_id: 'task_id（可选）', data: 'data[].url / data[].b64_json' }
  : { id: 'id', request_id: 'request_id（可选）', status: 'status', progress: 'progress（可选）',
    error: 'error（可选）', outputs: 'outputs[].download_url / metadata（成功时）' })
function responseRows(overrides?: Record<string, string>) {
  return [...new Set([...Object.keys(defaults.value), ...Object.keys(overrides ?? {})])].map(field => ({
    field, target: overrides?.[field] || defaults.value[field], source: overrides?.[field] ? 'JSON Pointer' : '适配器默认'
  }))
}
const submitRows = computed(() => responseRows(props.mapping?.submit_fields))
const taskRows = computed(() => responseRows(props.mapping?.task_fields))
const statuses = computed(() => Object.entries(props.mapping?.statuses ?? {}).map(([from, to]) => ({ from, to })))
</script>

<template>
  <div class="integration-details">
    <p class="muted">展示适配器默认解析及当前填写的覆盖项。默认解析支持可选字段和多种响应形式。</p>
    <h4>请求映射</h4>
    <p>POST <code>{{ route }}</code></p>
    <a-table :data-source="requestRows" row-key="field" :pagination="false" size="small">
      <a-table-column title="请求字段" data-index="field" />
      <a-table-column title="渠道字段" data-index="target" />
      <a-table-column title="来源" data-index="source" />
    </a-table>
    <h4>提交响应</h4>
    <a-table :data-source="submitRows" row-key="field" :pagination="false" size="small">
      <a-table-column title="标准字段" data-index="field" />
      <a-table-column title="响应路径" data-index="target" />
      <a-table-column title="来源" data-index="source" />
    </a-table>
    <template v-if="modelType === 'video' || Object.keys(mapping?.task_fields ?? {}).length">
      <h4>任务查询</h4>
      <p>GET <code>{{ taskRoute }}</code></p>
      <a-table :data-source="taskRows" row-key="field" :pagination="false" size="small">
        <a-table-column title="标准字段" data-index="field" />
        <a-table-column title="响应路径" data-index="target" />
        <a-table-column title="来源" data-index="source" />
      </a-table>
    </template>
    <template v-if="modelType === 'video'">
      <h4>状态映射</h4>
      <p class="muted">默认识别 queued / pending、running / processing、success / completed、failed / error 等状态。</p>
      <a-table v-if="statuses.length" :data-source="statuses" row-key="from" :pagination="false" size="small">
        <a-table-column title="渠道状态" data-index="from" /><a-table-column title="平台状态" data-index="to" />
      </a-table>
    </template>
    <h4>素材与交付</h4>
    <p>图片和视频交付 URL。可用的上游链接经校验后使用，已支持的 Base64 图片存为临时链接。</p>
    <p v-if="modelType === 'image'">笑笑图片编辑使用文件上传，平台先获取并校验图片素材。请求字段重命名仅支持 JSON 请求。</p>
    <p v-else-if="modelType === 'video'">参考素材使用 HTTPS 链接，平台上传的素材先暂存并生成临时链接。</p>
  </div>
</template>

<style scoped>
.integration-details { display:grid; gap:14px; min-width:0; overflow-wrap:anywhere }
.integration-details p, .integration-details h4 { margin:0 }
.integration-details h4 { font-weight:600 }
</style>
