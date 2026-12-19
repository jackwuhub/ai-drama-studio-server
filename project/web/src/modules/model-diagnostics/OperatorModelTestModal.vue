<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { ApiError } from '../../api/client'
import type { OperatorModelTest, OperatorModelTestMode } from '../../api/types'
import ModelIcon from '../../components/ModelIcon.vue'
import type { WorkspaceState } from '../../workspace/use-workspace'
import { canStartAnotherTest, modeLabels, pollOperatorTest, readOperatorTestAttempt, statusLabels, testMediaType, type OperatorTestAttempt } from './operator-test'

const props = defineProps<{ state: WorkspaceState; modelId: string; icon?: unknown; blocker: string; preferredMode?: 'text_to_image' | 'image_to_image' }>()
const emit = defineEmits<{ close: [] }>()
const modes = ref<OperatorModelTestMode[]>([])
const mode = ref<OperatorModelTestMode>(props.preferredMode ?? 'text')
const test = ref<OperatorModelTest | null>(null)
const attempt = ref<OperatorTestAttempt | null>(null)
const busy = ref(false)
const checkingModes = ref(false)
const storageBlocked = ref(false)
const error = ref('')
const pollPaused = ref(false)
const mediaUrl = ref('')
const mediaError = ref('')
const mediaLoading = ref(false)
const mediaType = computed(() => testMediaType(test.value?.mode ?? mode.value))
const fixtureImage = computed(() => test.value?.input ? test.value.input.image === true : ['image_to_image', 'image_to_video'].includes(mode.value))
const canRetest = computed(() => !props.blocker && canStartAnotherTest(test.value) && modes.value.length > 0)
const needsStatus = computed(() => !!attempt.value && (!test.value || pollOperatorTest(test.value) || pollPaused.value))
const isRunning = computed(() => !!attempt.value && !pollPaused.value && !error.value &&
  (!test.value || ['submitting', 'running', 'reconciling'].includes(test.value.status)))
const lifecycle = new AbortController()
const storageKey = `drama-studio:operator-model-test:${JSON.stringify([props.state.mockMode, props.state.profile?.id ?? props.state.profile?.account, props.modelId])}`
let pollTimer: ReturnType<typeof setTimeout> | undefined
let pollDeadline = 0

function persist(next: OperatorTestAttempt | null) {
  if (next) window.sessionStorage.setItem(storageKey, JSON.stringify(next))
  else window.sessionStorage.removeItem(storageKey)
  attempt.value = next
}

function clearTimer() { clearTimeout(pollTimer); pollTimer = undefined }
function clearMedia() {
  if (mediaUrl.value) URL.revokeObjectURL(mediaUrl.value)
  mediaUrl.value = ''
  mediaError.value = ''
}

onBeforeUnmount(() => { lifecycle.abort(); clearTimer(); clearMedia() })

onMounted(async () => {
  try {
    attempt.value = readOperatorTestAttempt(window.sessionStorage, storageKey)
    if (attempt.value) {
      mode.value = attempt.value.mode
      void checkTest(true)
    }
  } catch {
    storageBlocked.value = true
    error.value = '无法读取原测试编号；为避免重复提交，本次不能发起新测试。'
  }
  if (props.blocker) return
  checkingModes.value = true
  try {
    const options = await props.state.api.operatorModelTestOptions(props.modelId, requestSignal(8_000))
    if (lifecycle.signal.aborted) return
    modes.value = Array.isArray(options.modes) ? options.modes.filter(item => Object.hasOwn(modeLabels, item) &&
      (!props.preferredMode || item === 'text_to_image' || item === 'image_to_image')) : []
    if (!attempt.value && !modes.value.includes(mode.value) && modes.value[0]) mode.value = modes.value[0]
  } catch (failure) {
    if (lifecycle.signal.aborted) return
    if (!attempt.value || (failure instanceof ApiError && failure.status === 401)) error.value = props.state.explain(failure)
  } finally {
    checkingModes.value = false
  }
})

function requestSignal(timeout = 15_000) { return AbortSignal.any([lifecycle.signal, AbortSignal.timeout(timeout)]) }

function scheduleCheck() {
  clearTimer()
  if (lifecycle.signal.aborted || !needsStatus.value) return
  if (Date.now() >= pollDeadline) { pollPaused.value = true; return }
  const delay = !test.value || ['reconciling', 'submit_unknown', 'succeeded', 'failed'].includes(test.value.status)
    ? 4_000 : test.value.mode === 'text' ? 750 : 2_000
  pollTimer = setTimeout(() => { void checkTest() }, delay)
}

async function loadMedia() {
  const current = test.value
  const type = mediaType.value
  if (!current?.media_ready || !type || mediaLoading.value || mediaUrl.value) return
  mediaLoading.value = true
  mediaError.value = ''
  try {
    const blob = await props.state.api.operatorModelTestMedia(current.id, type, requestSignal(90_000))
    if (lifecycle.signal.aborted || test.value?.id !== current.id) return
    mediaUrl.value = URL.createObjectURL(blob)
  } catch (failure) {
    if (!lifecycle.signal.aborted && test.value?.id === current.id) mediaError.value = props.state.explain(failure)
  } finally {
    mediaLoading.value = false
  }
}

function recordResult(result: OperatorModelTest, current: OperatorTestAttempt) {
  if (!result?.id || result.model_id !== props.modelId || result.mode !== current.mode ||
    (current.id && current.id !== result.id) || !Object.hasOwn(statusLabels, result.status) ||
    typeof result.media_ready !== 'boolean' || !['pending', 'matched', 'unavailable'].includes(result.billing?.status)) {
    throw new Error('服务端未返回可核对的测试记录。')
  }
  test.value = result
  if (!current.id) {
    try { persist({ ...current, id: result.id }) }
    catch { attempt.value = { ...current, id: result.id } } // The persisted key remains enough for recovery.
  }
  if (result.media_ready && !mediaError.value) void loadMedia()
}

async function checkTest(manual = false) {
  const current = attempt.value
  if (!current || busy.value || lifecycle.signal.aborted) return
  if (manual) { pollDeadline = Date.now() + 5 * 60_000; pollPaused.value = false }
  clearTimer()
  busy.value = true
  let continuePolling = true
  try {
    const signal = requestSignal()
    const result = current.id ? await props.state.api.operatorModelTest(current.id, signal) : await props.state.api.operatorModelTestAttempt(current.key, signal)
    if (lifecycle.signal.aborted) return
    recordResult(result, current)
    error.value = ''
  } catch (failure) {
    if (lifecycle.signal.aborted) return
    if (failure instanceof ApiError && failure.status === 404) {
      if (props.state.mockMode) {
        try { persist(null); error.value = '演示测试记录已重置，可重新发起模拟测试。' }
        catch { storageBlocked.value = true; error.value = '无法清除原演示测试编号。' }
        continuePolling = false
      } else {
        error.value = '暂未找到原测试凭据，无法确认上游是否已接收。请核对原测试，不要重复提交。'
        if (current.id) { continuePolling = false; pollPaused.value = true }
      }
    } else {
      error.value = `${props.state.explain(failure)}。请查询原测试状态，不要重复提交。`
      if (failure instanceof ApiError && [401, 403].includes(failure.status)) continuePolling = false
    }
  } finally {
    busy.value = false
    if (continuePolling) scheduleCheck()
  }
}

async function startTest() {
  if (attempt.value || props.blocker || busy.value || checkingModes.value || storageBlocked.value || !modes.value.includes(mode.value)) return
  clearMedia()
  error.value = ''
  const current = { key: crypto.randomUUID(), mode: mode.value }
  try { persist(current) }
  catch { storageBlocked.value = true; error.value = '无法保存测试编号；未提交本次测试。'; return }
  busy.value = true
  pollDeadline = Date.now() + 5 * 60_000
  try {
    const result = await props.state.api.startOperatorModelTest(props.modelId, current.mode, current.key, requestSignal())
    if (lifecycle.signal.aborted) return
    recordResult(result, current)
  } catch (failure) {
    if (lifecycle.signal.aborted) return
    const definitelyRejected = failure instanceof ApiError && ([400, 401, 403, 404, 405, 413, 415, 422].includes(failure.status) || failure.code === 'MODEL_TEST_BUSY')
    if (definitelyRejected) {
      try { persist(null) } catch { storageBlocked.value = true }
    }
    const message = props.state.explain(failure)
    error.value = definitelyRejected ? message : `${message}。正在查询原测试，未再次提交。`
  } finally {
    busy.value = false
    scheduleCheck()
  }
}

function prepareAnother() {
  if (!canRetest.value || busy.value || mediaLoading.value || pollPaused.value) return
  try { persist(null) }
  catch { storageBlocked.value = true; error.value = '无法更新测试编号，未清除原测试。'; return }
  clearTimer()
  clearMedia()
  if (!modes.value.includes(mode.value) && modes.value[0]) mode.value = modes.value[0]
  test.value = null
  error.value = ''
}
</script>

<template>
  <a-modal :open="true" title="模型连通性测试" width="min(660px, calc(100vw - 32px))" :footer="null" @cancel="emit('close')">
    <div class="operator-test">
      <a-descriptions size="small" :column="1">
        <a-descriptions-item label="模型 ID">
          <span class="model-identity">
            <ModelIcon :model-id="modelId" :upstream="icon" />
            <span>{{ modelId }}</span>
          </span>
        </a-descriptions-item>
        <a-descriptions-item v-if="attempt" label="测试方式">{{ modeLabels[attempt.mode] }}</a-descriptions-item>
        <a-descriptions-item v-if="test" label="测试任务编号">{{ test.id }}</a-descriptions-item>
      </a-descriptions>

      <p v-if="state.mockMode">演示模式：仅显示模拟结果，不调用上游。</p>
      <p v-else-if="!blocker && !attempt">开始测试会发起真实上游请求，不改变模型上架状态。</p>
      <a-alert v-if="blocker" type="info" show-icon :message="blocker" />
      <a-alert v-if="error" type="error" show-icon :message="error" />
      <a-alert v-if="!blocker && !error && !modes.length && !attempt && !checkingModes" type="info" show-icon message="当前模型没有可用的测试方式。" />
      <div v-if="checkingModes && !attempt" role="status">正在检查可用的测试方式…</div>

      <div v-if="!blocker && !attempt && modes.length" class="test-mode">
        <label for="operator-model-test-mode">测试方式</label>
        <a-select id="operator-model-test-mode" v-model:value="mode" :disabled="checkingModes || storageBlocked"
          :options="modes.map(value => ({ value, label: modeLabels[value] }))" />
      </div>

      <section v-if="(!blocker && !attempt && modes.length) || test?.input" aria-label="测试输入">
        <strong>测试输入</strong>
        <pre v-if="test?.input?.prompt">{{ test.input.prompt }}</pre>
        <p v-else>测试由服务端提供固定提示词，无需手工填写。</p>
        <a v-if="fixtureImage" :href="state.api.operatorModelTestImageFixtureUrl()" target="_blank" rel="noopener noreferrer">查看输入参考图（PNG）</a>
      </section>

      <div v-if="attempt" class="test-stage" role="status">
        <span><strong>测试进度：</strong>{{ test ? statusLabels[test.status] : busy ? '正在确认测试请求' : '尚未确认测试请求' }}</span>
        <progress v-if="isRunning || test?.status === 'succeeded'" :value="test?.status === 'succeeded' ? 1 : undefined" max="1" aria-label="模型测试进度" />
      </div>
      <template v-if="test">
        <a-alert v-if="test.message && (test.status === 'failed' || test.status === 'submit_unknown')" :type="test.status === 'failed' ? 'error' : 'warning'" show-icon :message="test.message" />
        <section v-if="test.mode === 'text' && test.text" aria-label="文字生成结果">
          <strong>文字生成结果</strong>
          <pre>{{ test.text }}</pre>
        </section>
        <section v-if="(test.media_ready || test.status === 'succeeded') && mediaType" aria-label="媒体生成结果">
          <strong>生成结果</strong>
          <img v-if="mediaUrl && mediaType === 'image'" :src="mediaUrl" alt="测试模型生成的图片" />
          <video v-if="mediaUrl && mediaType === 'video'" :src="mediaUrl" controls playsinline preload="metadata" aria-label="测试模型生成的视频" />
          <p v-if="mediaLoading" aria-live="polite">正在读取生成结果…</p>
          <p v-if="!test.media_ready">服务端未提供可预览的结果，文件可能已过期。</p>
          <a-alert v-if="mediaError" type="warning" show-icon :message="mediaError" />
          <a-button v-if="mediaError" size="small" @click="loadMedia">重新读取结果</a-button>
        </section>
      </template>
      <a-alert v-if="pollPaused" type="info" show-icon message="已暂停自动查询，可继续查询原测试，不会重新发起上游调用。" />
      <a-space wrap class="test-actions">
        <a-button v-if="!blocker && !attempt" type="primary" :disabled="busy || checkingModes || storageBlocked || !modes.length" @click="startTest">开始测试</a-button>
        <a-button v-if="needsStatus" :loading="busy" @click="checkTest(true)">查询原测试状态</a-button>
        <a-button v-if="canRetest && !pollPaused" :disabled="busy || mediaLoading || storageBlocked" @click="prepareAnother">准备再次测试</a-button>
        <a-button @click="emit('close')">关闭</a-button>
      </a-space>
    </div>
  </a-modal>
</template>

<style scoped>
.operator-test { display: grid; gap: 12px; }
.operator-test section { min-width: 0; }
.operator-test p { margin: 6px 0; }
.operator-test pre { max-height: 240px; overflow: auto; white-space: pre-wrap; overflow-wrap: anywhere; margin: 6px 0; padding: 8px; background: var(--pro-subtle); }
.operator-test section > img, .operator-test section > video { display: block; max-width: 100%; max-height: 380px; margin: 6px auto; }
.model-identity { display: inline-flex; align-items: center; gap: 8px; max-width: 100%; overflow-wrap: anywhere; }
.test-mode { display: flex; align-items: center; gap: 12px; }
.test-mode :deep(.ant-select) { min-width: 150px; }
.test-stage { display: grid; gap: 4px; min-height: 24px; }
.test-stage progress { width: 100%; height: 12px; accent-color: var(--pro-primary); }
.test-actions { justify-content: flex-end; }
</style>
