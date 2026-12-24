<script setup lang="ts">
import { computed, ref } from 'vue'
import type { PublicModel } from '../../api/types'
import { formatBusinessNumber } from '../../shared/business-number'
import { guideBaseURL, guideConnection, guideModel, PUBLIC_GATEWAY } from './guide-examples'
import { supplierCopy } from './presentation'

const props = defineProps<{ model: PublicModel; publicId?: string }>()
const copyStatus = ref<{ field: string; message: string }>()
const activeRoute = ref('')
const routes = computed(() => guideModel(props.model, text =>
  supplierCopy.test(text) || /https?:\/\/|\bbearer\b|ads_sk_|\bsk-/i.test(text) ? '' : text.slice(0, 80)).routes.map(route => ({
    ...route,
    key: `${route.protocol}:${route.endpoint}:${route.files?.length || route.inlineImage ? 'upload' : 'no-upload'}`,
    title: route.label.replace('（推荐）', '') + (route.files?.some(file => file.field === 'image') || route.inlineImage ? '（图生图）'
      : route.protocol === 'openai_images' || route.protocol === 'gemini_generate_content' && props.model.capability.startsWith('image_') ? '（文生图）'
        : route.endpoint.includes(':streamGenerateContent') ? '（流式）' : ''),
    baseURL: guideBaseURL(route.protocol, PUBLIC_GATEWAY),
    connection: guideConnection(route, props.publicId ?? '', PUBLIC_GATEWAY),
  })))
const selected = computed(() => routes.value.find(route => route.key === activeRoute.value) ?? routes.value[0])
const numericFields = new Set(['n', 'seconds', 'fps'])
const pairLabel = (field: string, value: string) => numericFields.has(field) ? formatBusinessNumber(value) : value
async function copy(field: string, value: string) {
  try {
    await navigator.clipboard.writeText(value)
    copyStatus.value = { field, message: `已复制 ${field}。` }
  } catch { copyStatus.value = { field, message: '无法访问剪贴板，请手动复制。' } }
}
</script>

<template>
  <section class="model-guide">
    <h3>API 使用文档</h3>
    <template v-if="selected">
      <p>先选择接入协议，再把下面的配置填到第三方 AI 平台或 SDK。</p>
      <a-radio-group v-if="routes.length > 1" :value="selected.key" aria-label="调用接口"
        @update:value="activeRoute = $event; copyStatus = undefined">
        <a-radio-button v-for="route in routes" :key="route.key" :value="route.key">{{ route.title }}</a-radio-button>
      </a-radio-group>
      <div v-else><strong>{{ selected.title }}</strong></div>
      <div class="connection-settings">
        <div class="example-heading">
          <h4>Base URL（接口基础地址）</h4>
          <a-button size="small" @click="copy('Base URL', selected.baseURL)">复制 Base URL</a-button>
        </div>
        <code>{{ selected.baseURL }}</code>
        <span v-if="copyStatus?.field === 'Base URL'" role="status">{{ copyStatus.message }}</span>
        <p>只通过证书校验通过的 HTTPS 连接发送 API Key。</p>
        <p>只把上面的地址填到 Base URL，不要附加完整请求路径。<template v-if="selected.baseURL !== PUBLIC_GATEWAY">若平台会自动添加 <code>/v1</code>，请填 <code>{{ PUBLIC_GATEWAY }}</code>，避免重复。</template></p>
        <p v-if="publicId">模型 ID：<code>{{ publicId }}</code></p>
        <p>API Key：填写已授权该模型的<strong>平台 API Key</strong>。</p>
      </div>
      <div v-if="selected.connection">
        <h4>完整请求地址（直接发送请求时使用）</h4>
        <code>POST {{ selected.connection.url }}</code>
        <p>认证头：<code>{{ selected.auth }}</code></p>
      </div>
      <div>
        <h4>支持字段</h4>
        <dl v-if="selected.fields.length" class="guide-fields">
          <div v-for="field in selected.fields" :key="field.key">
            <dt><code>{{ field.key }}</code></dt>
            <dd>{{ field.purpose }} <small v-if="field.condition">{{ field.condition }}</small></dd>
          </div>
        </dl>
        <p v-if="model.flexible_video">时长、分辨率及画幅可按请求填写。参考素材会转发至上游，实际支持情况和扣费以原单结果为准。</p>
        <p v-for="note in selected.notes" :key="note">{{ note }}</p>
        <p v-for="pair in selected.pairs" :key="pair.fields.join(':')">
          允许的参数组合：<code>{{ pair.fields.join(' + ') }}</code> · {{ pair.pairs.map(values => values.map((value, i) => pairLabel(pair.fields[i], value)).join(' + ')).join('、') }}
        </p>
      </div>
      <div v-if="selected.connection?.json">
        <div class="example-heading">
          <h4>{{ selected.connection.requiredFiles?.length ? '表单字段示例（JSON 表示）' : 'JSON 请求示例' }}</h4>
          <a-button size="small" @click="copy('JSON', selected.connection.json)">复制 JSON</a-button>
        </div>
        <p v-if="selected.connection.requiredFiles?.length">此接口用 <code>multipart/form-data</code>，不是直接发送 JSON；逐项填写以下字段，并上传：{{ selected.connection.requiredFiles.map(file => file.field).join('、') }}。</p>
        <p v-if="selected.connection.inlineImage">将 <code>REPLACE_WITH_IMAGE_BASE64</code> 替换为实际图片编码。</p>
        <pre><code>{{ selected.connection.json }}</code></pre>
        <span v-if="copyStatus?.field === 'JSON'" role="status">{{ copyStatus.message }}</span>
      </div>
    </template>
    <p v-else>该模型暂未公布调用接口。</p>
  </section>
</template>

<style scoped>
.model-guide { display:grid; gap:12px; padding:12px 15px; background:var(--pro-subtle); border:1px solid var(--pro-line); border-radius:12px; overflow-wrap:anywhere; }
.model-guide h3, .model-guide h4 { margin:0; }
.model-guide p { margin:4px 0 0; color:var(--pro-muted); }
.connection-settings { display:grid; gap:4px; padding:10px 12px; background:var(--pro-surface); border:1px solid var(--pro-line); border-radius:8px; }
.guide-fields { display:grid; gap:0; margin:4px 0 0; }
.guide-fields > div { display:grid; grid-template-columns:minmax(100px, 1fr) minmax(0, 2fr); gap:8px; padding:5px 0; border-top:1px solid var(--pro-line); }
.guide-fields dt, .guide-fields dd { margin:0; min-width:0; }
.guide-fields small { color:var(--pro-muted); }
.example-heading { display:flex; align-items:center; justify-content:space-between; gap:8px; }
pre { overflow:auto; max-width:100%; margin:6px 0 0; padding:10px; border:1px solid var(--pro-line); border-radius:6px; }
@media (max-width:540px) { .guide-fields > div { grid-template-columns:1fr; gap:2px; } }
</style>
