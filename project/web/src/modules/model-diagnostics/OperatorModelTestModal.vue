<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { ApiError } from '../../api/client'
import type { CapabilityTemplate, ModelCapability } from '../../api/model-templates'
import type { OperatorConfiguredTestMode, OperatorModelTest, OperatorModelTestOptions, OperatorModelTestRequest } from '../../api/types'
import CapabilityFields from '../../components/capabilities/CapabilityFields.vue'
import SmoothProgress from '../../components/SmoothProgress.vue'
import type { WorkspaceState } from '../../workspace/use-workspace'
import { formatBusinessNumber, formatBusinessPercent } from '../../shared/business-number'
import { randomUUID } from '../../shared/uuid'
import { canStartAnotherTest, configuredModeLabels, editingTestForms, modeLabels, operatorTestIssue, operatorTestProgress, pollOperatorTest, readOperatorTestAttempt, statusLabels, testInputIssue, testMediaType, type OperatorTestAttempt } from './operator-test'
import { withoutTextImageFields } from './text-model-fields'
import { xiaoxiaoVideoTestInputIssue, type XiaoxiaoVideoContract } from './xiaoxiao-catalog'

const props = defineProps<{ state: WorkspaceState; modelId: string; legacyModelId?: string; blocker: string; preferredMode?: 'text_to_image' | 'image_to_image'; draftRevision?: number; editingTemplate?: CapabilityTemplate; currentOnly?: boolean; candidateChannel?: string; xiaoxiao?: boolean; nonStreamingOnly?: boolean; videoContract?: XiaoxiaoVideoContract; embedded?: boolean }>()
const emit = defineEmits<{ useSaved: [] }>()
const preferred = computed(() => props.preferredMode === 'text_to_image' ? 'image_generation' : props.preferredMode === 'image_to_image' ? 'image_edit' : undefined)
const capabilities = ref<ModelCapability[]>([])
const modes = computed(() => capabilities.value.map(capability => capability.id))
const mode = ref<OperatorConfiguredTestMode>()
const capability = computed(() => capabilities.value.find(candidate => candidate.id === mode.value))
const stream = ref(!props.xiaoxiao)
const streamRequested = computed(() => !props.nonStreamingOnly && stream.value)
const textMode = computed(() => mode.value !== undefined && testMediaType(mode.value) === null)
const routes = ref<OperatorModelTestOptions['routes']>()
const selectedRoute = computed(() => {
  const route = mode.value ? routes.value?.[mode.value] : undefined
  if (!route || mode.value !== 'text_gemini' || streamRequested.value) return route
  return { ...route, path: route.path.replace(/:streamGenerateContent\?alt=sse$/, ':generateContent') }
})
const templateVersion = ref<number>()
const optionsRevision = ref(0)
const formRevision = ref(0)
const values = ref<Record<string, unknown>>({})
const files = ref<Record<string, File[]>>({})
const inputError = ref('')
const test = ref<OperatorModelTest | null>(null)
const attempt = ref<OperatorTestAttempt | null>(null)
const recovering = ref(false)
const busy = ref(false)
const mounted = ref(false)
const checkingModes = ref(false)
const storageBlocked = ref(false)
const error = ref('')
const errorDetails = ref('')
const optionsError = ref('')
const pollPaused = ref(false)
const mediaUrl = ref('')
const mediaError = ref('')
const mediaLoading = ref(false)
const mediaType = computed(() => test.value ? testMediaType(test.value.mode) : null)
const canRetest = computed(() => !!attempt.value && !props.blocker && (pollPaused.value || canStartAnotherTest(test.value)))
const showStart = computed(() => !props.blocker && !attempt.value)
const startDisabled = computed(() => busy.value || checkingModes.value || storageBlocked.value || !capability.value)
const showReload = computed(() => showStart.value && !checkingModes.value && !capability.value)
const retestDisabled = computed(() => busy.value || mediaLoading.value || storageBlocked.value)
function reloadOptions() { optionsRevision.value++ }
const hasAttempt = computed(() => !!attempt.value)
defineExpose({ hasAttempt, showStart, startDisabled, showReload, canRetest, retestDisabled, startTest, prepareAnother, reloadOptions })
const needsStatus = computed(() => !!attempt.value && !pollPaused.value && (!test.value || pollOperatorTest(test.value)))
const isRunning = computed(() => !!attempt.value && !pollPaused.value && !error.value &&
  (!test.value || ['submitting', 'running', 'reconciling'].includes(test.value.status)))
const progress = computed(() => attempt.value ? operatorTestProgress(attempt.value.mode, test.value, busy.value) : null)
const issue = computed(() => operatorTestIssue(test.value))
const lifecycle = new AbortController()
const modelStorageKey = (model: string) => `drama-studio:operator-model-test:${JSON.stringify([false, props.state.profile?.id ?? props.state.profile?.account, model, ...(props.candidateChannel ? [props.candidateChannel] : [])])}`
let storageKey = modelStorageKey(props.modelId)
let receiptModelId = props.modelId
let pollTimer: ReturnType<typeof setTimeout> | undefined
let pollDeadline = 0
const pollWindow = 15 * 60_000 // Covers the server's bounded background observation window.

function persist(next: OperatorTestAttempt | null) {
  if (next) window.sessionStorage.setItem(storageKey, JSON.stringify(next))
  else {
    window.sessionStorage.removeItem(storageKey)
    storageKey = modelStorageKey(props.modelId)
    receiptModelId = props.modelId
  }
  attempt.value = next
}

function clearTimer() { clearTimeout(pollTimer); pollTimer = undefined }
function clearMedia() {
  mediaUrl.value = ''
  mediaError.value = ''
}

function mediaPreviewFailed() {
  mediaUrl.value = ''
  mediaError.value = '暂时无法加载测试结果，请重新读取。'
}

onBeforeUnmount(() => { lifecycle.abort(); clearTimer(); clearMedia() })

onMounted(() => {
  try {
    attempt.value = readOperatorTestAttempt(window.sessionStorage, storageKey)
    if (!attempt.value && props.legacyModelId && props.legacyModelId !== props.modelId) {
      const oldKey = modelStorageKey(props.legacyModelId)
      const oldAttempt = readOperatorTestAttempt(window.sessionStorage, oldKey)
      if (oldAttempt) {
        storageKey = oldKey
        receiptModelId = props.legacyModelId
        attempt.value = oldAttempt
      }
    }
    if (attempt.value) { recovering.value = !!props.currentOnly; pollDeadline = Date.now() + pollWindow; void checkTest() }
  } catch {
    storageBlocked.value = true
    error.value = '无法读取原测试编号；为避免重复提交，本次不能发起新测试。'
  }
  mounted.value = true
})

function requestSignal(timeout = 15_000) { return AbortSignal.any([lifecycle.signal, AbortSignal.timeout(timeout)]) }

function apiErrorDetails(failure: unknown) {
	if (!(failure instanceof ApiError)) return ''
	if (messageOnlyInputError(failure)) return ''
	return [failure.status ? `平台 HTTP ${failure.status}` : '', failure.code ? `错误码：${failure.code}` : ''].filter(Boolean).join(' · ')
}

function messageOnlyInputError(failure: unknown): boolean {
  return failure instanceof ApiError && (failure.status === 413 || failure.code === 'MODEL_TEST_INPUT_INVALID')
}

function resetForm() {
  values.value = Object.fromEntries((capability.value?.parameters ?? []).filter(field => field.default !== undefined).map(field => [field.name, field.default]))
  files.value = {}
  inputError.value = ''
  formRevision.value++
}
function setValue(name: string, value: unknown) {
  const resolved = value ?? capability.value?.parameters.find(field => field.name === name)?.default
  if (resolved === undefined) delete values.value[name]
  else values.value[name] = resolved
  inputError.value = ''
}
function setFiles(name: string, selected: File[]) {
  files.value[name] = selected
  inputError.value = ''
}
watch(capability, resetForm, { flush: 'sync' })
watch(() => [mounted.value, props.blocker, props.draftRevision, optionsRevision.value, props.editingTemplate] as const, async ([ready, blocker, , , editing], _, onCleanup) => {
  if (!ready) return
  const request = new AbortController()
  onCleanup(() => request.abort())
  capabilities.value = []
  mode.value = undefined
  routes.value = undefined
  templateVersion.value = undefined
  optionsError.value = ''
  checkingModes.value = !blocker
  if (blocker) return
  if (editing) {
    checkingModes.value = false
    if (editing.model_id !== props.modelId) { optionsError.value = '当前配置与测试模型不一致。'; return }
    capabilities.value = editingTestForms(editing, props.xiaoxiao)
    mode.value = preferred.value && modes.value.includes(preferred.value) ? preferred.value : modes.value[0]
    return
  }
  try {
    const options = await props.state.api.operatorModelTestOptions(props.modelId, AbortSignal.any([request.signal, requestSignal(8_000)]))
    if (lifecycle.signal.aborted || request.signal.aborted) return
    if (!Number.isSafeInteger(options?.template_version) || options.template_version <= 0 || !Array.isArray(options.capabilities) || !Array.isArray(options.modes)) {
      throw new Error('服务端未返回可用的能力配置版本，请保存能力配置后重试。')
    }
    const seen = new Set<string>()
    capabilities.value = options.capabilities.flatMap(item => {
      if (!item || !options.modes.includes(item.id) || !Object.hasOwn(configuredModeLabels, item.id) || seen.has(item.id) ||
          (preferred.value && !['image_generation', 'image_edit'].includes(item.id))) return []
      if (!(item.parameters === null || Array.isArray(item.parameters)) || !(item.inputs === null || Array.isArray(item.inputs))) return []
      seen.add(item.id)
      const entry = { ...item, parameters: item.parameters ?? [], inputs: item.inputs ?? [], rules: item.rules ?? [] }
      return [props.xiaoxiao ? entry : withoutTextImageFields(entry)]
    })
    routes.value = options.routes
    templateVersion.value = options.template_version
    mode.value = preferred.value && modes.value.includes(preferred.value) ? preferred.value : modes.value[0]
  } catch (failure) {
    if (lifecycle.signal.aborted || request.signal.aborted) return
    optionsError.value = props.state.explain(failure)
  } finally {
    if (!request.signal.aborted) checkingModes.value = false
  }
}, { flush: 'sync' })

function scheduleCheck() {
  clearTimer()
  if (lifecycle.signal.aborted || !needsStatus.value) return
  if (Date.now() >= pollDeadline) { pollPaused.value = true; return }
  const delay = !test.value || ['reconciling', 'submit_unknown', 'succeeded', 'failed'].includes(test.value.status)
    ? 4_000 : mediaType.value === null ? 750 : 2_000
  pollTimer = setTimeout(() => { void checkTest() }, delay)
}

async function loadMedia() {
  const current = test.value
  const type = mediaType.value
  if (!current?.media_ready || !type || mediaLoading.value || mediaUrl.value) return
  mediaLoading.value = true
  mediaError.value = ''
  try {
    const { url } = await props.state.api.operatorModelTestURL(current.id, requestSignal(90_000))
    if (lifecycle.signal.aborted || test.value?.id !== current.id) return
    mediaUrl.value = url
  } catch (failure) {
    if (!lifecycle.signal.aborted && test.value?.id === current.id) mediaError.value = props.state.explain(failure)
  } finally {
    mediaLoading.value = false
  }
}

function recordResult(result: OperatorModelTest, current: OperatorTestAttempt) {
  if (!result?.id || result.model_id !== receiptModelId || result.mode !== current.mode ||
    result.price_version_id !== current.priceVersionId ||
    !!result.unsaved_configuration !== !!current.unsavedConfiguration ||
    !!result.skill_applied !== !!current.skillApplied ||
    (current.skillApplied && (result.media_ready || result.text || result.input?.prompt || result.connectivity_status)) ||
    (current.stream !== undefined && result.stream !== current.stream) ||
    (current.templateVersion !== undefined && result.template_version !== current.templateVersion) ||
    (current.id && current.id !== result.id) || !Object.hasOwn(statusLabels, result.status) ||
    typeof result.media_ready !== 'boolean' || !['pending', 'matched', 'unavailable'].includes(result.billing?.status)) {
    throw new Error('服务端未返回可核对的测试记录。')
  }
  if (recovering.value && ['succeeded', 'failed'].includes(result.status) && !pollOperatorTest(result)) {
    persist(null)
    recovering.value = false
    test.value = null
    return
  }
  // Once an unfinished receipt is found, keep its eventual outcome visible.
  recovering.value = false
  test.value = result
  if (!current.id) {
    try { persist({ ...current, id: result.id }) }
    catch { attempt.value = { ...current, id: result.id } } // The persisted key remains enough for recovery.
  }
  if (result.media_ready && !mediaError.value && !recovering.value) void loadMedia()
}

async function checkTest() {
  const current = attempt.value
  if (!current || busy.value || lifecycle.signal.aborted) return
  clearTimer()
  busy.value = true
  let continuePolling = true
  try {
    const signal = requestSignal()
    const result = current.id ? await props.state.api.operatorModelTest(current.id, signal) : await props.state.api.operatorModelTestAttempt(current.key, signal)
    if (lifecycle.signal.aborted) return
    recordResult(result, current)
    error.value = ''
    errorDetails.value = ''
  } catch (failure) {
    if (lifecycle.signal.aborted) return
    errorDetails.value = apiErrorDetails(failure)
    if (failure instanceof ApiError && failure.status === 404) {
      error.value = '暂未找到测试回执，无法确认上游是否已接收。'
      if (current.id) { continuePolling = false; pollPaused.value = true }
    } else {
      error.value = props.state.explain(failure)
      if (failure instanceof ApiError && [401, 403].includes(failure.status)) { continuePolling = false; pollPaused.value = true }
    }
  } finally {
    busy.value = false
    if (continuePolling) scheduleCheck()
  }
}

async function startTest() {
  const selected = capability.value
  const version = templateVersion.value
  const editing = props.editingTemplate
  if (attempt.value || props.blocker || busy.value || checkingModes.value || storageBlocked.value || !selected || (!editing && !version)) return
  inputError.value = testInputIssue(selected, values.value, files.value) ||
    (props.videoContract ? xiaoxiaoVideoTestInputIssue(props.videoContract, selected, values.value) : '')
  if (inputError.value) return
  clearMedia()
  error.value = ''
  errorDetails.value = ''
  const streamChoice = textMode.value ? { stream: streamRequested.value } : {}
  const current: OperatorTestAttempt = { key: randomUUID(), mode: selected.id, ...streamChoice,
    ...(editing ? { unsavedConfiguration: true } : { templateVersion: version }) }
  const request: OperatorModelTestRequest = { model_id: props.modelId, mode: selected.id, parameters: { ...values.value }, ...streamChoice,
    ...(editing ? { template: editing, candidate_channel: props.candidateChannel } : { template_version: version! }) }
  const selectedFiles = { ...files.value }
  try { persist(current) }
  catch { storageBlocked.value = true; error.value = '无法保存测试编号；未提交本次测试。'; return }
  busy.value = true
  try {
    const result = await props.state.api.startOperatorModelTest(request, selectedFiles, current.key, requestSignal(120_000))
    if (lifecycle.signal.aborted) return
    recordResult(result, current)
  } catch (failure) {
    if (lifecycle.signal.aborted) return
    const definitelyRejected = failure instanceof ApiError && ([400, 401, 403, 404, 405, 413, 415, 422].includes(failure.status) || ['MODEL_TEST_BUSY', 'MODEL_TEST_TEMPLATE_UNAVAILABLE', 'MODEL_TEST_VISIBILITY_UNAVAILABLE'].includes(failure.code ?? ''))
    if (definitelyRejected) {
      // The form is unmounted while a receipt is pending; never retain files
      // after its native file inputs have been replaced.
      files.value = {}
      formRevision.value++
      try { persist(null) } catch { storageBlocked.value = true }
    }
    if (failure instanceof ApiError && failure.code === 'MODEL_TEST_TEMPLATE_UNAVAILABLE') optionsRevision.value++
    const message = failure instanceof ApiError && messageOnlyInputError(failure) ? failure.message : props.state.explain(failure)
    error.value = definitelyRejected ? message : `${message}。正在自动确认本次测试，未再次提交。`
    errorDetails.value = apiErrorDetails(failure)
  } finally {
    busy.value = false
    pollDeadline = Date.now() + pollWindow
    scheduleCheck()
  }
}

function prepareAnother() {
  if (!canRetest.value || busy.value || mediaLoading.value || storageBlocked.value) return
  try { persist(null) }
  catch { storageBlocked.value = true; error.value = '无法更新测试编号，未清除原测试。'; return }
  clearTimer()
  clearMedia()
  resetForm()
  test.value = null
  recovering.value = false
  pollPaused.value = false
  error.value = ''
  errorDetails.value = ''
}
</script>

<template>
  <div class="test-layout">
    <div class="operator-test">
      <a-alert v-if="!currentOnly && !attempt && !blocker" type="info" show-icon
        :message="editingTemplate ? '本次仅测试进入表单时的配置，不会保存配置或改变上架状态。' : '使用最新已保存的能力配置测试，结果不改变模型上架状态。'" />
      <a-button v-if="editingTemplate && !attempt && !currentOnly" size="small" @click="emit('useSaved')">改用已保存配置</a-button>
      <a-alert v-if="recovering && attempt" type="info" show-icon message="上一笔请求仍在确认，确认前不会重复提交。" />
      <a-descriptions v-if="attempt && !currentOnly" size="small" :column="1">
        <a-descriptions-item label="测试方式">{{ modeLabels[attempt.mode] }}</a-descriptions-item>
        <a-descriptions-item v-if="(test?.stream ?? attempt.stream) !== undefined" label="响应方式">{{ (test?.stream ?? attempt.stream) ? '流式' : '非流式' }}</a-descriptions-item>
        <a-descriptions-item v-if="test?.template_version" label="能力配置版本">v{{ test.template_version }}</a-descriptions-item>
        <a-descriptions-item v-else-if="attempt.unsavedConfiguration" label="能力配置版本">当前编辑（仅诊断）</a-descriptions-item>
        <a-descriptions-item v-if="attempt.skillApplied" label="历史受限测试">{{ test?.skill_applied ? '已应用（仅诊断）' : '已选择，待确认' }}</a-descriptions-item>
        <a-descriptions-item v-if="test?.route" label="实际测试接口"><code>{{ test.route.method }} {{ test.route.path }}</code></a-descriptions-item>
        <a-descriptions-item v-if="test" label="测试任务编号">{{ test.id }}</a-descriptions-item>
      </a-descriptions>

      <p v-else-if="!currentOnly && !blocker && !attempt">开始测试会发起真实上游请求，可能产生计费，不改变模型上架状态。</p>
      <a-alert v-if="blocker" type="info" show-icon :message="blocker" />
      <a-alert v-if="error" type="error" show-icon :message="error" :description="errorDetails || undefined" />
      <a-alert v-if="optionsError && !attempt" type="warning" show-icon :message="optionsError" />
      <a-alert v-if="!blocker && !error && !optionsError && !modes.length && !attempt && !checkingModes" type="info" show-icon
        message="当前没有可用的测试方式，请先检查并保存能力配置。" />
      <div v-if="checkingModes && !attempt" role="status">正在检查可用的测试方式…</div>

      <div v-if="!blocker && !attempt && modes.length > 1" class="test-mode">
        <label for="operator-model-test-mode">测试方式</label>
        <a-select :dropdown-match-select-width="false" id="operator-model-test-mode" v-model:value="mode" :disabled="checkingModes || storageBlocked"
          :options="capabilities.map(item => ({ value: item.id, label: item.label || configuredModeLabels[item.id] }))" />
      </div>
      <p v-if="!blocker && !attempt && selectedRoute">将测试的接口：<code>{{ selectedRoute.method }} {{ selectedRoute.path }}</code></p>

      <div v-if="!blocker && !attempt && capability" class="test-form">
        <section class="test-input-panel" aria-label="测试输入">
        <h3>{{ editingTemplate ? '测试输入 · 当前编辑' : `测试输入 · 能力配置 v${templateVersion}` }}</h3>
        <p v-if="textMode && nonStreamingOnly" class="muted">此渠道仅支持非流式输出。</p>
        <div v-else-if="textMode" class="test-mode">
          <label for="operator-model-test-stream">流式输出</label>
          <a-switch id="operator-model-test-stream" v-model:checked="stream" :disabled="busy || storageBlocked" aria-label="流式输出" />
        </div>
        <CapabilityFields :key="formRevision" :capability="capability" :values="values" :disabled="busy || storageBlocked" @value="setValue" @files="setFiles" />
        </section>
        <a-alert v-if="inputError" class="test-input-error" type="warning" show-icon :message="inputError" />
      </div>
      <section v-else-if="!currentOnly && (test?.input?.prompt || test?.input?.image || test?.input?.video)" aria-label="原测试输入">
        <strong>原测试输入</strong>
        <pre v-if="test?.input?.prompt">{{ test.input.prompt }}</pre>
        <p v-if="test?.input?.image">包含图片素材</p>
        <p v-if="test?.input?.video">包含视频素材</p>
      </section>

      <div v-if="progress" class="test-stage" role="status">
         <span><strong>测试进度：</strong>{{ progress.label }}<template v-if="progress.percent !== undefined">（上游 {{ formatBusinessPercent(progress.percent) }}）</template></span>
        <SmoothProgress v-if="isRunning || test?.status === 'succeeded'" class="test-progress" :percent="test?.status === 'succeeded' ? 100 : progress.percent" label="模型测试进度" />
      </div>
      <template v-if="test && !recovering">
        <a-alert v-if="issue" :type="issue.type" show-icon :message="issue.message" :description="issue.description || undefined" />
        <p v-if="test.skill_applied">为保护历史私有内容，此测试不显示生成内容。</p>
        <section v-if="!test.skill_applied && mediaType === null && test.text" aria-label="文字生成结果">
          <strong>文字生成结果</strong>
          <pre>{{ test.text }}</pre>
        </section>
        <section v-if="!test.skill_applied && (test.media_ready || test.status === 'succeeded') && mediaType" aria-label="媒体生成结果">
          <strong>生成结果</strong>
          <img v-if="mediaUrl && mediaType === 'image'" :src="mediaUrl" alt="测试模型生成的图片" @error="mediaPreviewFailed" />
          <video v-if="mediaUrl && mediaType === 'video'" :src="mediaUrl" controls playsinline preload="metadata" aria-label="测试模型生成的视频" @error="mediaPreviewFailed" />
          <p v-if="mediaLoading" aria-live="polite">正在读取生成结果…</p>
          <p v-if="!test.media_ready">服务端未提供可预览的结果，文件可能已过期。</p>
          <div v-if="mediaError" class="test-media-feedback">
            <a-alert type="warning" show-icon :message="mediaError" />
            <a-button size="small" @click="loadMedia">重新读取结果</a-button>
          </div>
        </section>
      </template>
       <div v-if="embedded && (showStart || canRetest)" class="test-actions">
        <a-button v-if="showReload" @click="reloadOptions">重新读取能力配置</a-button>
        <a-button v-if="showStart" type="primary" :disabled="startDisabled" @click="startTest">开始测试</a-button>
        <a-button v-if="canRetest" type="primary" :disabled="retestDisabled" @click="prepareAnother">再次测试</a-button>
      </div>
       <a-alert v-if="pollPaused" type="info" show-icon message="已停止等待本次结果。旧请求可能仍在处理；再次测试只返回表单，不会自动提交。" />
    </div>
  </div>
</template>

<style scoped>
.test-layout { min-width: 0; }
.test-actions { display:flex; flex-wrap:wrap; gap:8px; justify-content:flex-start; }
.operator-test { display: grid; gap: 14px; min-width: 0; container-type: inline-size; }
.operator-test section { min-width: 0; }
.test-media-feedback { display: grid; justify-items: start; gap: 14px; }
.operator-test p { margin: 6px 0; }
.operator-test pre { white-space: pre-wrap; overflow-wrap: anywhere; margin: 6px 0; padding: 8px; background: var(--pro-subtle); }
.operator-test section > img, .operator-test section > video { display: block; max-width: 100%; max-height: 380px; margin: 6px auto; }
.test-mode { display: flex; align-items: center; gap: 12px; }
.test-mode :deep(.ant-select) { min-width: 150px; }
.test-form { display: grid; align-items: start; gap: 12px; }
.test-input-panel { display: grid; gap: 10px; padding: 12px 14px; border: 1px solid var(--pro-line); border-radius: 8px; }
.test-input-panel h3 { margin: 0; font-size: 14px; }
.test-input-error { grid-column: 1 / -1; }
.test-stage { display: grid; gap: 4px; min-height: 24px; }
.test-progress { --progress-height: 12px; }
</style>
