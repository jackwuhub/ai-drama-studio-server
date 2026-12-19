<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { gatewayRequest } from './common'
const props = defineProps<{ apiKey: string; modelId: string }>()
type Stage = { id: string; label: string; asset_kinds?: string[] }
type Option = { id: string; kind: string; label: string }
const stages = ref<Stage[]>([]), options = ref<Option[]>([]), stage = ref(''), choices = ref<Record<string, string>>({})
const asset = ref(''), sourceScript = ref(false), prompt = ref(''), result = ref(''), error = ref(''), status = ref('')
const loading = ref(false), busy = ref(false)
const kinds = computed(() => [...new Set(options.value.map(item => item.kind))])
const currentStage = computed(() => stages.value.find(item => item.id === stage.value))
const labels: Record<string, string> = { story: '题材', cinema: '摄影风格', art: '画风', era: '时代', video_profile: '视频协议' }
let discovery: AbortController | undefined, request: AbortController | undefined
async function loadStages() {
  discovery?.abort()
  const controller = new AbortController(); discovery = controller
  loading.value = true; error.value = ''
  try {
    const response = await gatewayRequest('/v1/skills/stages', props.apiKey, { signal: controller.signal })
    const data = await response.json()
    if (discovery !== controller) return
    if (!Array.isArray(data.items)) throw new Error('阶段目录格式无效')
    stages.value = data.items
    stage.value = stages.value[0]?.id ?? ''
  } catch (e) { if (!controller.signal.aborted) error.value = e instanceof Error ? e.message : '读取阶段失败' }
  finally { if (discovery === controller) loading.value = false }
}
watch(stage, async value => {
  discovery?.abort(); choices.value = {}; options.value = []; asset.value = ''; error.value = ''
  if (!value) return
  const controller = new AbortController(); discovery = controller; loading.value = true
  try {
    const response = await gatewayRequest(`/v1/skills/options?stage=${encodeURIComponent(value)}`, props.apiKey, { signal: controller.signal })
    const data = await response.json()
    if (discovery !== controller) return
    if (!Array.isArray(data.items)) throw new Error('选项目录格式无效')
    options.value = data.items
    asset.value = currentStage.value?.asset_kinds?.[0] ?? ''
  } catch (e) { if (!controller.signal.aborted) error.value = e instanceof Error ? e.message : '读取选项失败' }
  finally { if (discovery === controller) loading.value = false }
})
async function submit() {
  if (busy.value || loading.value || !stage.value || !prompt.value.trim()) return
  result.value = ''; error.value = ''; status.value = ''; busy.value = true
  const controller = new AbortController(); request = controller
  try {
    const response = await gatewayRequest('/v1/generations', props.apiKey, {
      method: 'POST', signal: controller.signal,
      headers: { 'Content-Type': 'application/json', 'Idempotency-Key': crypto.randomUUID() },
      body: JSON.stringify({ model_id: props.modelId, capability: 'text',
        skill: { stage: stage.value, option_ids: Object.values(choices.value).filter(Boolean),
          ...(stage.value === 'asset_prompt' ? { asset_kind: asset.value } : {}),
          ...(stage.value === 'script' && sourceScript.value ? { source_mode: 'script' } : {}) },
        body: { stream: true, messages: [{ role: 'user', content: prompt.value }] } }),
    })
    if (!response.body || !response.headers.get('Content-Type')?.includes('text/event-stream')) throw new Error('未返回文本事件流，请检查任务状态')
    const reader = response.body.getReader(), decoder = new TextDecoder()
    let buffer = '', terminal = false
    try {
      while (true) {
        const chunk = await reader.read()
        buffer += decoder.decode(chunk.value, { stream: !chunk.done })
        let match: RegExpExecArray | null
        while ((match = /\r?\n\r?\n/.exec(buffer))) {
          const frame = buffer.slice(0, match.index); buffer = buffer.slice(match.index + match[0].length)
          const lines = frame.split(/\r?\n/)
          const event = lines.find(line => line.startsWith('event:'))?.slice(6).trim()
          const data = lines.filter(line => line.startsWith('data:')).map(line => line.slice(5).trimStart()).join('\n')
          if (!data || data === '[DONE]') continue
          const payload = JSON.parse(data)
          if (event === 'error' || payload.error) throw new Error(`${payload.error?.message ?? '生成失败'}${payload.job_id ? ` · 任务 ${payload.job_id}` : ''}`)
          if (event === 'result') { terminal = true; status.value = `任务 ${payload.job_id} · ${payload.status}` }
          else for (const choice of payload.choices ?? []) if (typeof choice.delta?.content === 'string') result.value += choice.delta.content
        }
        if (terminal || chunk.done) break
        if (buffer.length > 1024 * 1024) throw new Error('事件帧过大')
      }
      if (!terminal) throw new Error('连接结束但未收到平台终态，请确认原任务状态，勿直接重复提交')
    } finally { await reader.cancel().catch(() => undefined); reader.releaseLock() }
  } catch (e) { if (!controller.signal.aborted) error.value = e instanceof Error ? e.message : 'Skill 测试失败' }
  finally { if (request === controller) { busy.value = false; request = undefined } }
}
onMounted(loadStages)
onBeforeUnmount(() => { discovery?.abort(); request?.abort() })
</script>

<template>
  <section class="panel" aria-labelledby="skill-title">
    <h2 id="skill-title">Skill 测试</h2>
    <p class="note">使用当前 Key 和文本模型 {{ modelId }}，通过 /v1/generations 应用服务端 Skill。提交会产生真实模型用量。</p>
    <form class="text-form" @submit.prevent="submit">
      <fieldset :disabled="busy" style="border:0;padding:0;margin:0;display:grid;gap:12px">
        <label>调用阶段<select v-model="stage"><option value="" disabled>请选择阶段</option><option v-for="item in stages" :key="item.id" :value="item.id">{{ item.label }} · {{ item.id }}</option></select></label>
        <p v-if="loading" role="status">正在获取 Skill 目录…</p>
        <label v-for="kind in kinds" :key="kind">{{ labels[kind] || kind }}<select v-model="choices[kind]"><option value="">不选择</option><option v-for="item in options.filter(entry => entry.kind === kind)" :key="item.id" :value="item.id">{{ item.label }} · {{ item.id }}</option></select></label>
        <label v-if="stage === 'asset_prompt'">资产类型<select v-model="asset" required><option v-for="kind in currentStage?.asset_kinds ?? ['character', 'scene', 'prop', 'character_derivative', 'scene_derivative', 'prop_derivative']" :key="kind" :value="kind">{{ kind }}</option></select></label>
        <label v-if="stage === 'script'" class="check"><input v-model="sourceScript" type="checkbox" /> 整理现成剧本</label>
        <label>创作内容<textarea v-model="prompt" required rows="5" maxlength="16000" placeholder="输入故事、剧本或需要精修的提示词" /></label>
        <button class="primary" :disabled="loading || !stage || !prompt.trim()">{{ busy ? '生成中…' : '提交 Skill 测试' }}</button>
      </fieldset>
    </form>
    <button v-if="!stages.length && !loading" type="button" @click="loadStages">重新读取阶段</button>
    <p v-if="error" class="error" role="alert">{{ error }}</p>
    <p v-if="status" class="note" role="status">{{ status }}</p>
    <pre v-if="result" class="answer">{{ result }}</pre>
  </section>
</template>
