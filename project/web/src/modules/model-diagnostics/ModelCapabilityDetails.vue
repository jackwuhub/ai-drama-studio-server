<script setup lang="ts">
import { ref, watch } from 'vue'
import type { CapabilityDraft, CapabilitySuggestion } from '../../api/model-templates'
import type { UpstreamOffering } from '../../api/types'
import type { WorkspaceState } from '../../workspace/use-workspace'
import { modelModeLabels, protocolLabels } from '../../shared/model-catalog'
import { withoutTextImageFields } from './text-model-fields'

const props = defineProps<{ state: WorkspaceState; modelId: string; offering?: UpstreamOffering; snapshotId?: string; upstreamId?: string }>()
const saved = ref<CapabilityDraft>(), suggested = ref<CapabilitySuggestion>()
const loading = ref(false), failed = ref(false), suggestionFailed = ref(false)
const labels = { text: '文本', integer: '整数', number: '数字', enum: '选项', boolean: '布尔值' }
const rules = { exclusive: '互斥', requires: '依赖', allowed_pairs: '允许的组合' }
const show = (value: unknown): string => value === undefined || value === null ? '—' : Array.isArray(value) ? value.map(show).join('、') : typeof value === 'object' ? JSON.stringify(value) : String(value)
const modeLabel = (mode: string) => (modelModeLabels as Record<string, string>)[mode] ?? mode
const parameterFields = { required: '必填', default: '默认', values: '可选值', options: '可选值', allowed_values: '允许值', minimum: '最小', maximum: '最大', step: '步长' }
function parameterSummary(spec: unknown) {
  if (!spec || typeof spec !== 'object' || Array.isArray(spec)) return show(spec)
  const entries = Object.entries(spec).filter(([key]) => Object.hasOwn(parameterFields, key))
  return entries.map(([key, value]) => key === 'required' ? (value ? '必填' : '选填') : `${parameterFields[key as keyof typeof parameterFields]}：${show(value)}`).join(' · ') || '未提供参数限制'
}
watch(() => [props.modelId, props.snapshotId, props.upstreamId, props.offering?.configuration_version] as const, async ([model, snapshot, upstream], _, onCleanup) => {
  let current = true
  onCleanup(() => { current = false })
  saved.value = undefined; suggested.value = undefined; failed.value = false; suggestionFailed.value = false; loading.value = true
  const [draft, suggestion] = await Promise.allSettled([
    props.state.api.capabilityDraft(model),
    snapshot && upstream && !props.state.modelImportsDisabled ? props.state.api.capabilitySuggestion(upstream, snapshot) : Promise.resolve(undefined),
  ])
  if (!current) return
  if (draft.status === 'fulfilled') { if (draft.value.source === 'saved' && draft.value.version > 0) saved.value = draft.value }
  else failed.value = true
  if (suggestion.status === 'fulfilled') suggested.value = suggestion.value
  else suggestionFailed.value = true
  loading.value = false
}, { immediate: true })
</script>

<template>
  <section class="cap-details">
    <h4>当前已上架生效</h4>
    <template v-if="offering?.published_capability">
      <p v-if="offering.published_capability.modes.length">{{ offering.published_capability.modes.map(modeLabel).join('、') }}</p>
      <p v-if="offering.published_capability.max_output_tokens">最大输出 Token：{{ offering.published_capability.max_output_tokens }}</p>
      <dl v-if="Object.keys(offering.published_capability.parameters).length" class="cap-fields">
        <template v-for="(spec, name) in offering.published_capability.parameters" :key="name"><dt><code>{{ name }}</code></dt><dd>{{ parameterSummary(spec) }}</dd></template>
      </dl>
      <p v-else class="muted">当前合同未公布额外参数限制。</p>
      <p v-for="pair in offering.published_capability.parameter_pairs ?? []" :key="pair.fields.join(':')">允许的组合（{{ pair.fields.join(' + ') }}）：{{ pair.pairs.map(values => values.join(' + ')).join('；') }}</p>
    </template>
    <p v-else class="muted">{{ offering?.available ? '当前服务未返回生效参数详情。' : '暂无生效的公开参数。' }}</p>

    <p v-if="loading" role="status">正在读取正式配置和目录建议…</p>
    <template v-else>
      <section v-for="group in [
        { title: '已保存能力配置', capabilities: saved?.template.capabilities, note: saved ? `版本 ${saved.version}` : failed ? '正式配置读取失败' : '暂无已保存配置' },
        { title: 'AICost 目录建议', capabilities: suggested?.capabilities, note: suggestionFailed ? '目录建议读取失败' : '仅供预填参考，不代表当前可调用' },
      ]" :key="group.title">
        <h4>{{ group.title }}</h4><p class="muted">{{ group.note }}</p>
        <details v-for="cap in group.capabilities?.map(withoutTextImageFields) ?? []" :key="cap.id" class="cap-group" open>
          <summary><strong>{{ cap.label || cap.id }}</strong> · {{ protocolLabels[cap.adapter] ?? cap.adapter }}</summary>
          <p v-if="cap.media_input_transport">素材传输：{{ cap.media_input_transport === 'url' ? 'URL' : '表单上传' }}</p>
          <dl v-if="cap.parameters?.length" class="cap-fields">
            <template v-for="field in cap.parameters" :key="field.name">
              <dt>{{ field.label }} <code>{{ field.name }}</code></dt><dd>{{ labels[field.type] }} · {{ parameterSummary(field) }}</dd>
            </template>
          </dl>
          <p v-for="input in cap.inputs ?? []" :key="input.name"><strong>{{ input.label }} <code>{{ input.name }}</code></strong> · {{ input.required ? '必填' : '选填' }} · 最多 {{ input.max_count }} 个，每个 {{ input.max_bytes.toLocaleString() }} 字节 · {{ input.mime_types.join('、') }}</p>
          <p v-for="(rule, i) in cap.rules ?? []" :key="i">{{ rules[rule.type] }}（{{ rule.fields.join(' + ') }}）<template v-if="rule.pairs?.length">：{{ rule.pairs.map(values => values.join(' + ')).join('；') }}</template></p>
          <p v-if="!cap.parameters?.length && !cap.inputs?.length && !cap.rules?.length" class="muted">未声明参数或素材限制。</p>
        </details>
      </section>
      <details v-for="binding in suggested?.bindings ?? []" :key="`${binding.template_id}:${binding.path}`" class="cap-group">
        <summary>目录声明：<code>{{ binding.path }}</code></summary>
        <p>声明必填：{{ show(binding.required) || '无' }} · 声明选填：{{ show(binding.optional) || '无' }}</p>
        <p v-if="binding.content_types.length">请求格式：{{ binding.content_types.join('、') }}</p>
      </details>
      <dl v-if="suggested?.parameter_hints && Object.keys(suggested.parameter_hints).length" class="cap-fields">
        <template v-for="(values, name) in suggested.parameter_hints" :key="name"><dt><code>{{ name }}</code>（目录提示）</dt><dd>{{ show(values) }}</dd></template>
      </dl>
    </template>
  </section>
</template>

<style scoped>
.cap-details, .cap-details section { margin-block: 16px; }
.cap-group { border: 1px solid var(--pro-border, #ddd); border-radius: 6px; padding: 8px 12px; margin-block: 8px; overflow-wrap: anywhere; }
.cap-group summary { cursor: pointer; }
.cap-fields { display: grid; grid-template-columns: minmax(100px, 1fr) minmax(0, 2fr); gap: 6px 12px; margin-block: 8px; overflow-wrap: anywhere; }
.cap-fields dd { margin: 0; }
</style>
