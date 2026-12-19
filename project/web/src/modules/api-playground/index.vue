<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import MediaPanel from './MediaPanel.vue'
import SkillPanel from './SkillPanel.vue'
import { GatewayError, gatewayRequest, type PlaygroundModel } from './common'
import { readTextStream, textBody, textResult, textRoutes, type TextProtocol } from './text'

const key = ref(''), activeKey = ref(''), models = ref<PlaygroundModel[]>([]), selected = ref('')
const protocol = ref<TextProtocol>('openai_chat'), prompt = ref(''), outputLimit = ref<number | ''>(''), streaming = ref(false)
const discoveryError = ref(''), textError = ref(''), result = ref(''), raw = ref(''), jobId = ref(''), cap = ref('')
const discovering = ref(false), generating = ref(false), connected = ref(false), revision = ref(0)
const model = computed(() => models.value[Number(selected.value)] && selected.value !== '' ? models.value[Number(selected.value)] : undefined)
const selectedRoute = computed(() => textRoutes.find(item => item.protocol === protocol.value)!)
const matchedRoute = computed(() => model.value?.api.find(route => route.protocol === protocol.value && route.endpoint === selectedRoute.value.endpoint))
const submitting = computed(() => generating.value || discovering.value)
let discovery: AbortController | undefined, request: AbortController | undefined
const labels: Record<string, string> = { text:'文字', image_generation:'文生图', image_edit:'图生图', video_generation:'视频' }
function resetOutput() { result.value = ''; raw.value = ''; textError.value = ''; jobId.value = ''; cap.value = '' }
function stopOutput() { request?.abort(); request = undefined; generating.value = false; resetOutput(); streaming.value = false }
watch([selected, protocol], stopOutput, { flush: 'sync' })
watch(selected, () => {
  const first = textRoutes.find(route => model.value?.api.some(api => api.protocol === route.protocol))
  protocol.value = first?.protocol ?? 'openai_chat'
  outputLimit.value = ''
}, { flush: 'sync' })
function clear() {
  discovery?.abort(); discovery = undefined; discovering.value = false
  stopOutput(); key.value = ''; activeKey.value = ''; models.value = []; selected.value = ''; connected.value = false; discoveryError.value = ''; revision.value++
}
async function loadModels() {
  if (discovering.value || !key.value.trim()) return
  stopOutput(); selected.value = ''; models.value = []; activeKey.value = ''; connected.value = false; revision.value++
  discoveryError.value = ''; discovering.value = true
  const candidate = key.value.trim(), controller = new AbortController(); discovery = controller
  try {
    const response = await gatewayRequest('/v1/models', candidate, { signal:controller.signal })
    const data = await response.json()
    if (discovery !== controller) return
    if (!Array.isArray(data?.data)) throw new Error('网关没有返回模型目录')
    models.value = data.data.filter((entry: PlaygroundModel) => typeof entry?.id === 'string' && Array.isArray(entry.api))
    activeKey.value = candidate; connected.value = true
    if (models.value.length) selected.value = '0'
  } catch (error) { if (discovery === controller) discoveryError.value = error instanceof Error ? error.message : '读取目录失败' }
  finally { if (discovery === controller) { discovery = undefined; discovering.value = false } }
}
async function sendText() {
  if (!model.value || !matchedRoute.value || submitting.value) return
  resetOutput()
  const controller = new AbortController(), chosen = protocol.value, streamed = streaming.value
  request = controller; generating.value = true
  try {
    const body = textBody(chosen, model.value.id, prompt.value, outputLimit.value === '' ? undefined : Number(outputLimit.value), streamed)
    const response = await gatewayRequest(selectedRoute.value.endpoint, activeKey.value, { method:'POST', headers:{ 'Content-Type':'application/json','Idempotency-Key':crypto.randomUUID() }, body:JSON.stringify(body), signal:controller.signal })
    if (request !== controller) return
    jobId.value = response.headers.get('X-Generation-Job-Id') ?? ''
    cap.value = response.headers.get('X-Effective-Max-Output-Tokens') ?? ''
    if (streamed) await readTextStream(response,chosen,delta => { if (request === controller) result.value += delta })
    else {
      const payload = await response.json()
      if (request !== controller) return
      result.value = textResult(chosen, payload); raw.value = JSON.stringify(payload,null,2)
    }
  } catch (error) {
    if (request !== controller) return
    if (error instanceof GatewayError && error.jobId) jobId.value = error.jobId
    textError.value = error instanceof Error ? error.message : '测试请求失败'
  } finally { if (request === controller) { request = undefined; generating.value = false } }
}
onBeforeUnmount(() => { discovery?.abort(); request?.abort() })
</script>

<template>
  <main class="playground">
    <header class="hero"><div><p class="eyebrow">AI DRAMA STUDIO · API LAB</p><h1>API Key 测试台</h1><p>用你自己授权的模型测试文字、图片和视频。生成走真实计费，页面不会自动重试提交。</p></div><a href="/">返回用户端 →</a></header>
    <section class="panel connection" aria-labelledby="connection-title">
      <h2 id="connection-title">连接平台</h2>
      <form class="controls" @submit.prevent="loadModels">
        <label class="grow">平台 API Key<input v-model="key" type="password" autocomplete="off" spellcheck="false" placeholder="输入平台 Key" :disabled="discovering" @input="activeKey = ''; connected = false; selected = ''; models = []; revision++"></label>
        <button class="primary" :disabled="discovering || !key.trim()">{{ discovering ? '读取中…' : '获取模型' }}</button>
        <button type="button" @click="clear">清除</button>
      </form>
      <p class="note">Key 只保存在本页内存，用于当前站点的 API，刷新后清除。读取模型不会提交生成。</p>
      <p v-if="discoveryError" role="alert" class="error">{{ discoveryError }}</p>
      <label v-if="models.length" class="picker">模型 · {{ models.length }} 项
        <select v-model="selected"><option v-for="(entry, index) in models" :key="`${entry.id}:${entry.capability}`" :value="String(index)">{{ labels[entry.capability] || entry.capability }} · {{ entry.id }}</option></select>
      </label>
      <p v-else-if="connected" class="note">当前 Key 暂无可用模型，请检查授权。</p>
    </section>
    <section v-if="model?.capability === 'text'" class="panel" aria-labelledby="text-title">
      <h2 id="text-title">文字协议</h2>
      <div class="protocols"><button v-for="route in textRoutes" :key="route.protocol" type="button" :aria-pressed="protocol === route.protocol" :disabled="!model.api.some(item => item.protocol === route.protocol) || generating" @click="protocol = route.protocol">{{ route.label }}</button></div>
      <p class="note">当前入口：<code>{{ selectedRoute.endpoint }}</code>。灰色协议未对该模型开放；OpenAI Chat 是默认统一文本入口。</p>
      <form class="text-form" @submit.prevent="sendText">
        <label>提示词<textarea v-model="prompt" required maxlength="16000" rows="5" placeholder="请用一句话介绍这部短剧。" /></label>
        <div class="controls"><label>最大输出 Token<input v-model.number="outputLimit" type="number" min="1" step="1" :placeholder="model.max_output_tokens ? `平台上限 ${model.max_output_tokens}` : '默认'" /></label><label class="check"><input v-model="streaming" type="checkbox" :disabled="!matchedRoute?.streaming" /> 流式输出</label><button class="primary" :disabled="!activeKey || !matchedRoute || generating || !prompt.trim()">{{ generating ? '生成中…' : '提交测试' }}</button></div>
      </form>
      <p v-if="jobId || cap" class="note"><span v-if="jobId">任务：<code>{{ jobId }}</code>　</span><span v-if="cap">实际输出上限：{{ cap }}</span></p>
      <p v-if="textError" role="alert" class="error">{{ textError }}</p>
      <pre v-if="result" class="answer">{{ result }}</pre>
      <details v-if="raw"><summary>查看响应 JSON</summary><pre>{{ raw }}</pre></details>
    </section>
    <MediaPanel v-else-if="model && activeKey" :key="`${revision}:${selected}`" :model="model" :api-key="activeKey" />
    <section v-else class="panel empty"><h2>选择模型后开始</h2><p>文字支持 OpenAI Chat Completions、OpenAI Responses、Anthropic Messages。媒体模式和表单按所选模型的公开契约显示。</p></section>
    <SkillPanel v-if="model?.capability === 'text' && activeKey" :key="`skill:${revision}:${selected}:${activeKey}`" :api-key="activeKey" :model-id="model.id" />
  </main>
</template>

<style>
:root{font:15px/1.5 system-ui,sans-serif;color:#173634;background:#f1f6f5} *{box-sizing:border-box} body{margin:0} .playground{max-width:980px;margin:auto;padding:30px 18px;display:grid;gap:16px}.hero{display:flex;justify-content:space-between;align-items:flex-start;gap:12px;padding:24px;color:#edfffb;background:#153e39;border-radius:16px}.hero p,.hero h1{margin:4px 0}.eyebrow{font-size:12px;letter-spacing:.11em;color:#a6e0d4}.hero a{color:inherit;white-space:nowrap}.panel{min-width:0;padding:18px;border:1px solid #d5e6e2;border-radius:13px;background:white}.panel h2{margin:0 0 12px}.controls,.protocols{display:flex;align-items:flex-end;flex-wrap:wrap;gap:9px}.grow{flex:1 1 270px}.playground label{display:grid;gap:5px;font-weight:600}.playground input:not([type=checkbox]),.playground textarea,.playground select{width:100%;min-width:0;padding:8px 10px;border:1px solid #b2c9c4;border-radius:7px;background:white;color:#163832;font:inherit}.playground button{padding:8px 12px;border:1px solid #9dbcb5;border-radius:7px;background:white;color:#163832;font:inherit;cursor:pointer}.playground button:is(.primary,[aria-pressed=true]){background:#176a5d;color:white;border-color:#176a5d}.playground button:disabled{opacity:.52;cursor:not-allowed}.note,.empty p{color:#48635e}.picker{max-width:600px}.text-form{display:grid;gap:10px}.playground .check{display:flex;align-items:center;padding:8px 0}.playground pre{white-space:pre-wrap;overflow-wrap:anywhere;max-height:430px;overflow:auto;background:#edf5f2;padding:12px;border-radius:7px}.error{color:#8e2719;overflow-wrap:anywhere}@media(max-width:540px){.hero{flex-direction:column}.playground{padding:12px}.panel{padding:12px}}
</style>
