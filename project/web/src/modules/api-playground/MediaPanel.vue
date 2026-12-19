<script setup lang="ts">
import { computed, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { GatewayError, gatewayRequest, type PlaygroundModel } from './common'
import {
  buildMediaRequest, imageAccept, mediaFixedParameters, mediaLabels, mediaOptions, mediaParameterOptions, mediaTaskPath, parseMediaResult,
  readMediaBlob, validMediaTaskId, videoDuration, type ImageField, type MediaOption, type MediaResult,
} from './media'

const props = defineProps<{ model: PlaygroundModel; apiKey: string }>()
const options = computed(() => mediaOptions(props.model))
const activeIndex = ref(0)
const option = computed(() => options.value[activeIndex.value])
const isVideo = computed(() => option.value?.endpoint === '/v1/videos')
const isGemini = computed(() => option.value?.endpoint === '/v1beta/models/{id}:generateContent')
const duration = computed(() => isVideo.value ? videoDuration(props.model) : undefined)
const fixedParams = computed(() => option.value ? mediaFixedParameters(props.model, option.value) : {})
const selectableParams = computed(() => option.value ? mediaParameterOptions(props.model, option.value).filter(setting => setting.values.length > 1) : [])
const settings = ref<Record<string, string>>({})
const prompt = ref('')
const seconds = ref<number>()
const files = shallowRef<Partial<Record<ImageField, File[]>>>({})
const taskId = ref('')
const idempotencyKey = ref('')
const result = shallowRef<MediaResult>()
const error = ref('')
const objectURL = ref('')
const objectType = ref('')
const busy = ref(false)
const polling = ref(false)
const statusLabels = {
  queued: '排队中', processing: '处理中', submit_unknown: '提交状态待确认', succeeded: '已完成', failed: '失败',
}
const canCheck = computed(() => !!taskId.value && result.value?.status !== 'failed' && (result.value?.status !== 'succeeded' || !objectURL.value))
const canSubmit = computed(() => !!option.value && !!props.apiKey.trim() && !busy.value && !taskId.value && !idempotencyKey.value)
const downloadName = computed(() => {
  const extension = objectType.value.split('/')[1] || (isVideo.value ? 'mp4' : 'png')
  return `media-${taskId.value}.${extension === 'jpeg' ? 'jpg' : extension}`
})

let running: AbortController | undefined
let timer: ReturnType<typeof setTimeout> | undefined
let pollUntil = 0

function haltPolling() {
  polling.value = false
  if (timer !== undefined) clearTimeout(timer)
  timer = undefined
}

function clearPreview() {
  if (objectURL.value) URL.revokeObjectURL(objectURL.value)
  objectURL.value = ''
  objectType.value = ''
}

function clearRun() {
  haltPolling()
  running?.abort()
  running = undefined
  busy.value = false
  taskId.value = ''
  idempotencyKey.value = ''
  result.value = undefined
  error.value = ''
  clearPreview()
}

watch(() => [props.model.id, props.apiKey], () => {
  clearRun()
  activeIndex.value = 0
  prompt.value = ''
  seconds.value = undefined
  settings.value = {}
  files.value = {}
}, { flush: 'sync' })
watch(activeIndex, () => {
  clearRun()
  seconds.value = undefined
  settings.value = {}
  files.value = {}
}, { flush: 'sync' })
onBeforeUnmount(clearRun)

function updateFiles(field: ImageField, event: Event) {
  const input = event.target as HTMLInputElement
  files.value = { ...files.value, [field]: Array.from(input.files ?? []) }
}

function scheduleCheck(selected: MediaOption) {
  if (!selected.async || !polling.value || !canCheck.value) return
  if (Date.now() >= pollUntil) {
    haltPolling()
    error.value = '已停止自动查询；可使用原任务 ID 手动查询，无需重复提交。'
    return
  }
  timer = setTimeout(() => {
    timer = undefined
    void checkTask()
  }, 3000)
}

async function acceptResponse(selected: MediaOption, response: Response, controller: AbortController, key: string, expected?: string) {
  // Preserve the ID on a malformed response so the same paid task can be checked.
  const header = response.headers.get('X-Generation-Job-Id')
  if (!controller.signal.aborted && !expected && validMediaTaskId(header)) taskId.value = header
  const update = await parseMediaResult(selected, response, expected)
  if (controller.signal.aborted) return
  taskId.value = update.id
  result.value = update
  if (update.status === 'failed') {
    haltPolling()
    error.value = '网关报告任务失败。实际扣费请以消费记录为准。'
  } else if (update.status === 'succeeded') {
    haltPolling()
    let blob = update.inline
    if (update.contentPath) {
      blob = await readMediaBlob(selected, await gatewayRequest(update.contentPath, key, { signal: controller.signal }))
    }
    if (blob && !controller.signal.aborted) {
      clearPreview()
      objectURL.value = URL.createObjectURL(blob)
      objectType.value = blob.type
    } else if (!controller.signal.aborted) {
      error.value = '任务已完成，但网关没有提供可下载的媒体。'
    }
  } else if (selected.async) {
    scheduleCheck(selected)
  }
}

function handleError(cause: unknown, controller: AbortController, submitting: boolean) {
  if (controller.signal.aborted) return
  haltPolling()
  if (!taskId.value && cause instanceof GatewayError && validMediaTaskId(cause.jobId)) taskId.value = cause.jobId
  const message = cause instanceof Error ? cause.message : '媒体请求未能完成。'
  error.value = submitting && idempotencyKey.value
    ? `${message} 请先核对原任务或消费记录，不要为确认状态而重复提交。`
    : message
}

function startOperation() {
  const controller = new AbortController()
  running = controller
  busy.value = true
  error.value = ''
  return controller
}

function finishOperation(controller: AbortController) {
  if (running !== controller) return
  running = undefined
  busy.value = false
}

async function submit() {
  const selected = option.value
  if (!canSubmit.value || !selected) return
  const key = props.apiKey
  const controller = startOperation()
  try {
    const request = await buildMediaRequest(props.model, selected, { prompt: prompt.value, seconds: seconds.value, files: files.value, settings: settings.value })
    if (controller.signal.aborted) return
    idempotencyKey.value = `playground_${Array.from(crypto.getRandomValues(new Uint8Array(16)), byte => byte.toString(16).padStart(2, '0')).join('')}`
    const headers = new Headers(request.headers)
    headers.set('Idempotency-Key', idempotencyKey.value)
    const response = await gatewayRequest(request.path, key, { method: 'POST', body: request.body, headers, signal: controller.signal })
    if (controller.signal.aborted) return
    polling.value = selected.async
    pollUntil = Date.now() + 5 * 60_000
    await acceptResponse(selected, response, controller, key)
  } catch (cause) {
    handleError(cause, controller, true)
  } finally {
    finishOperation(controller)
  }
}

async function checkTask() {
  const selected = option.value
  if (busy.value || !selected || !canCheck.value || !props.apiKey) return
  if (timer !== undefined) clearTimeout(timer)
  timer = undefined
  const id = taskId.value
  const key = props.apiKey
  const controller = startOperation()
  try {
    const response = await gatewayRequest(mediaTaskPath(selected, id), key, { signal: controller.signal })
    await acceptResponse(selected, response, controller, key, id)
  } catch (cause) {
    handleError(cause, controller, false)
  } finally {
    finishOperation(controller)
  }
}
</script>

<template>
  <section class="panel media-panel" aria-label="媒体试玩">
    <template v-if="option">
      <form class="media-form" @submit.prevent="submit">
        <div v-if="options.length > 1" class="media-field">
          <label for="playground-media-mode">生成方式</label>
          <select id="playground-media-mode" v-model.number="activeIndex" :disabled="busy || !!idempotencyKey">
            <option v-for="(item, index) in options" :key="item.mode + item.endpoint" :value="index">
              {{ mediaLabels[item.mode] }}{{ item.endpoint.startsWith('/v1beta/') ? ' · Gemini' : '' }}
            </option>
          </select>
        </div>
        <p v-else class="media-mode">{{ mediaLabels[option.mode] }}</p>

        <div class="media-field">
          <label for="playground-media-prompt">提示词</label>
          <textarea id="playground-media-prompt" v-model="prompt" rows="5" required :disabled="busy || !!idempotencyKey" />
        </div>

        <div v-if="duration && (duration.required || duration.minimum || duration.maximum)" class="media-field">
          <label for="playground-media-seconds">时长（秒）</label>
          <output v-if="duration.fixed" id="playground-media-seconds">{{ duration.fixed }}（固定）</output>
          <input v-else id="playground-media-seconds" type="number" :min="duration.minimum ?? 1" :max="duration.maximum" step="1"
            :value="seconds" :required="duration.required" :disabled="busy || !!idempotencyKey"
            @input="seconds = ($event.target as HTMLInputElement).valueAsNumber || undefined" />
          <small v-if="!duration.required" class="media-hint">留空按接口默认时长。</small>
        </div>

        <div v-for="setting in selectableParams" :key="setting.name" class="media-field">
          <label :for="`playground-setting-${setting.name}`">{{ setting.label }}</label>
          <select :id="`playground-setting-${setting.name}`" v-model="settings[setting.name]" :required="setting.required" :disabled="busy || !!idempotencyKey">
            <option value="" :disabled="setting.required">{{ setting.required ? '请选择' : '按接口默认' }}</option>
            <option v-for="value in setting.values" :key="value" :value="String(value)">{{ value }}</option>
          </select>
          <small v-if="setting.gatewayOnly" class="media-hint">网关可提交这些值，但该型号没有公布专属取值；不确定时请保留接口默认。</small>
        </div>
        <template v-if="option.imageFields.length">
          <div v-for="{ field, maximum } in option.imageFields" :key="option.mode + option.endpoint + field" class="media-field">
            <label :for="'playground-media-' + field">{{ field }}（最多 {{ maximum }} 张）</label>
            <input :id="'playground-media-' + field" type="file" :multiple="maximum > 1" :accept="imageAccept"
              :disabled="busy || !!idempotencyKey" @change="updateFiles(field, $event)" />
          </div>
          <p class="media-hint">
            支持 PNG、JPEG、WebP。
            {{ isVideo ? '单张不超过 20 MiB，整个表单不超过 24 MiB；普通参考图不能与首尾帧混传。' : '单张不超过 764 KiB。' }}
            {{ isGemini ? 'Gemini 以 JSON 内联源图。' : '源图使用 multipart 文件上传。' }}
          </p>
        </template>

        <p v-if="isGemini" class="media-hint">输出规格：1K · 1:1</p>
        <dl v-else-if="Object.keys(fixedParams).length" class="media-specs" aria-label="目录固定参数">
          <div v-for="(value, name) in fixedParams" :key="name"><dt>{{ name }}</dt><dd>{{ value }}（固定）</dd></div>
        </dl>
        <p v-if="!isVideo && !selectableParams.length" class="media-hint">这个图片模型当前没有开放可切换的输出参数；固定规格会随请求发送。</p>
        <div class="media-actions">
          <button type="submit" class="primary" :disabled="!canSubmit">{{ busy && !taskId ? '提交中…' : '提交生成（可能扣费）' }}</button>
          <button v-if="idempotencyKey" type="button" :disabled="busy" @click="clearRun">开始新任务</button>
        </div>
      </form>

      <div v-if="error" class="media-error" role="alert">{{ error }}</div>
      <div v-if="idempotencyKey || taskId" class="media-result" aria-live="polite">
        <p v-if="taskId">任务 ID：<code>{{ taskId }}</code></p>
        <p v-if="idempotencyKey">幂等键：<code>{{ idempotencyKey }}</code></p>
        <p v-if="result">状态：{{ statusLabels[result.status] }}；扣费以消费记录为准。</p>
        <div v-if="canCheck" class="media-actions">
          <button type="button" :disabled="busy" @click="checkTask">查询状态</button>
          <button v-if="polling" type="button" @click="haltPolling">停止自动查询</button>
        </div>
        <template v-if="objectURL">
          <video v-if="isVideo" :src="objectURL" controls preload="metadata" />
          <img v-else :src="objectURL" alt="生成结果" />
          <a :href="objectURL" :download="downloadName">下载{{ isVideo ? '视频' : '图片' }}</a>
        </template>
      </div>
    </template>
    <p v-else class="media-hint">所选模型未提供此工作台支持的媒体接口。</p>
  </section>
</template>

<style scoped>
.media-panel, .media-form, .media-result { display: grid; gap: 14px; min-width: 0; }
.media-field { display: grid; gap: 6px; }
.media-field > label, .media-mode { font-weight: 600; }
.media-field > select, .media-field > textarea, .media-field > input[type='number'] {
  padding: 8px 12px; border: 1px solid var(--border-color, #8886); border-radius: 8px; background: transparent; color: inherit;
}
.media-field > select, .media-field > input[type='number'] { width: fit-content; max-width: 100%; }
.media-field > textarea { resize: vertical; }
.media-panel p, .media-specs, .media-specs dd { margin: 0; }
.media-hint { opacity: .8; font-size: .875em; }
.media-error { color: var(--danger-color, #d33); }
.media-specs, .media-actions { display: flex; align-items: center; flex-wrap: wrap; gap: 10px; }
.media-specs > div { display: flex; gap: 5px; border: 1px solid var(--border-color, #8886); border-radius: 6px; padding: 2px 7px; }
.media-result { padding-block-start: 14px; border-block-start: 1px solid var(--border-color, #8886); overflow-wrap: anywhere; }
.media-result > img, .media-result > video { display: block; width: auto; max-width: 100%; max-height: 32rem; border-radius: 8px; }
.media-result > a { width: fit-content; }
</style>
