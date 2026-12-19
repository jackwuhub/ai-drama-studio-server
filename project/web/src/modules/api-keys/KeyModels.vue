<script setup lang="ts">
import { computed, ref, useId, watch } from 'vue'
import { ApiError, formatPoints, validPoints, type ApiClient } from '../../api/client'
import type { Model } from '../../api/types'
import KeyModelInfo from './KeyModelInfo.vue'
import KeyModelPicker from './KeyModelPicker.vue'
import { keyModelLimit, keyModelSelection } from './model-picker'

const props = defineProps<{
  api: Pick<ApiClient, 'keyModels' | 'updateKeyModels' | 'hasSession'>
  ownerId: string
  keyId: string
  alias: string
  pointsLimit: string | null
  revoked: boolean
  models: readonly Model[]
  catalogLoaded: boolean
  catalogBusy: boolean
}>()
const emit = defineEmits<{ 'reload-catalog': []; saved: [keyId: string, count: number, pointsLimit: string | undefined] }>()

const attempt = ref(0)
const status = ref<'loading' | 'ready' | 'error'>('loading')
const saved = ref<string[]>([])
const editOpen = ref(false)
const draft = ref<string[]>([])
const limit = ref('')
const originalLimit = ref('')
const limitId = useId()
const saving = ref(false)
const saveError = ref('')
let controller: AbortController | undefined

const catalog = computed(() => keyModelSelection(props.models, [], 'all', '').available)
const modelById = computed(() => new Map(catalog.value.map(model => [model.offering_id, model])))
const draftSet = computed(() => new Set(draft.value))
const editable = computed(() => status.value === 'ready' && !props.revoked)
const modelsChanged = computed(() => saved.value.length !== draft.value.length || saved.value.some(id => !draftSet.value.has(id)))
const trimmedLimit = computed(() => limit.value.trim())
const limitError = computed(() => trimmedLimit.value && (!validPoints(trimmedLimit.value) || trimmedLimit.value.split('.')[0].length > 14) ? '请输入有效的正数积分（最多 14 位整数、6 位小数）。' : '')
const changedLimit = computed(() => formatPoints(trimmedLimit.value) === originalLimit.value ? undefined : trimmedLimit.value)
const missingDraftModels = computed(() => draft.value.filter(id => !modelById.value.has(id) && !saved.value.includes(id)))
const canSave = computed(() => editOpen.value && editable.value && !saving.value && !props.catalogBusy && !limitError.value &&
  (modelsChanged.value || changedLimit.value !== undefined) && draft.value.length >= 1 && draft.value.length <= keyModelLimit && !missingDraftModels.value.length)

watch(() => [props.api, props.ownerId, props.keyId, props.revoked, attempt.value] as const, async ([api, ownerId, keyId, revoked], _, onCleanup) => {
  const request = new AbortController()
  controller = request
  onCleanup(() => request.abort())
  const isCurrent = () => !request.signal.aborted && props.api === api && props.ownerId === ownerId && props.keyId === keyId && props.revoked === revoked
  status.value = 'loading'
  saved.value = []
  editOpen.value = false
  saving.value = false
  saveError.value = ''
  try {
    const result = await api.keyModels(keyId, request.signal)
    if (!isCurrent()) return
    const ids = result?.allowed_offering_ids
    if (!api.hasSession() || !Array.isArray(ids) || ids.some(id => typeof id !== 'string' || !id)) {
      status.value = 'error'
      return
    }
    saved.value = [...new Set(ids)]
    status.value = 'ready'
  } catch {
    if (isCurrent()) status.value = 'error'
  }
}, { immediate: true })

function openEdit() {
  if (!editable.value || !props.api.hasSession()) return
  draft.value = [...saved.value]
  originalLimit.value = formatPoints(props.pointsLimit ?? '')
  limit.value = originalLimit.value
  saveError.value = ''
  editOpen.value = true
}

function closeEdit() {
  if (!saving.value) editOpen.value = false
}

async function save() {
  if (!canSave.value || !controller || controller.signal.aborted) return
  const { api, ownerId, keyId } = props
  const { signal } = controller
  const isCurrent = () => !signal.aborted && props.api === api && props.ownerId === ownerId && props.keyId === keyId && !props.revoked
  const ids = [...draft.value]
  const pointsLimit = changedLimit.value
  saving.value = true
  saveError.value = ''
  try {
    await api.updateKeyModels(keyId, ids, signal, pointsLimit)
    if (!isCurrent() || !api.hasSession()) return
    saved.value = ids
    emit('saved', keyId, ids.length, pointsLimit)
    editOpen.value = false
  } catch (error) {
    if (!isCurrent()) return
    saveError.value = error instanceof ApiError ? `${error.message}${error.requestId ? `（请求编号：${error.requestId}）` : ''}` : '暂时无法保存 Key 设置，请重试。'
  } finally {
    if (isCurrent()) saving.value = false
  }
}
</script>

<template>
  <section class="key-models" aria-label="模型白名单">
    <div class="heading"><h3>模型白名单</h3><a-button v-if="editable" size="small" @click="openEdit">编辑 Key</a-button></div>
    <p v-if="status === 'loading'" role="status">正在加载模型白名单…</p>
    <a-alert v-else-if="status === 'error'" type="error" show-icon message="暂时无法加载模型白名单。">
      <template #action><a-button size="small" @click="attempt++">重试</a-button></template>
    </a-alert>
    <template v-else>
      <p v-if="revoked" class="hint">此 Key 已删除，白名单仅供查看，不可修改。</p>
      <ul v-if="saved.length" class="models" aria-label="已授权模型">
        <li v-for="id in saved" :key="id" class="model-row">
          <KeyModelInfo v-if="modelById.get(id)" :model="modelById.get(id)!" />
          <code v-else>{{ id }}</code>
        </li>
      </ul>
      <p v-else class="hint">无已授权模型。</p>
    </template>
  </section>
  <a-modal :open="editOpen" title="编辑 API Key" :footer="null" width="960px" :z-index="1100" :mask-closable="false" :closable="!saving" :keyboard="!saving" @cancel="closeEdit">
    <a-form v-if="editOpen" layout="vertical" :disabled="saving" @submit.prevent="save">
      <div class="key-settings">
        <a-form-item label="别名" :html-for="`${limitId}-alias`"><a-input :id="`${limitId}-alias`" :value="alias" readonly /></a-form-item>
        <a-form-item label="累计积分上限（选填）" :html-for="limitId" :validate-status="limitError ? 'error' : undefined" :help="limitError || undefined" extra="留空则此 Key 不限额，仍从账号钱包扣费。">
          <a-input :id="limitId" v-model:value="limit" inputmode="decimal" placeholder="留空不限额" aria-label="累计积分上限" />
        </a-form-item>
      </div>
      <h3 class="picker-title">模型白名单</h3>
      <p class="hint">此 Key 只能调用已加入的模型，至少选择 1 个。</p>
      <a-skeleton v-if="catalogBusy && !catalogLoaded" active :paragraph="{ rows: 2 }" />
      <a-alert v-else-if="!catalogLoaded" type="warning" show-icon message="可用模型未加载成功，可重试，或仅修改积分限额。">
        <template #action><a-button size="small" @click="emit('reload-catalog')">重试</a-button></template>
      </a-alert>
      <KeyModelPicker v-else v-model="draft" :models="models" :disabled="saving || catalogBusy" />
      <a-alert v-if="missingDraftModels.length" class="feedback" type="warning" show-icon message="部分待新增模型已经不可用，请移除后再保存。" />
      <a-alert v-if="saveError" class="feedback" type="error" show-icon :message="saveError" />
      <div class="edit-footer">
        <span class="hint">保存后，原 Key、历史任务和用量均保留。</span>
        <a-space><a-button :disabled="saving" @click="closeEdit">取消</a-button><a-button type="primary" html-type="submit" :loading="saving" :disabled="!canSave">保存修改</a-button></a-space>
      </div>
    </a-form>
  </a-modal>
</template>

<style scoped>
.key-models { display: grid; gap: 8px; }
.heading, .edit-footer { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 10px; }
h3 { margin: 8px 0 0; font-size: 14px; font-weight: 600; }
.picker-title { margin: 0 0 4px; font-size: 15px; }
.hint { margin: 0; color: var(--pro-muted); font-size: 13px; }
.models { max-height: 260px; overflow: auto; list-style: none; margin: 0; padding: 0 12px; border: 1px solid var(--pro-line); border-radius: 8px; }
.model-row { padding: 9px 0; overflow-wrap: anywhere; }
.model-row + .model-row { border-top: 1px solid var(--pro-line); }
.key-settings { display: grid; grid-template-columns: 1fr 1fr; gap: 12px; }
.key-settings :deep(.ant-form-item) { min-width: 0; margin-bottom: 14px; }
.feedback { margin-top: 12px; }
.edit-footer { margin-top: 16px; padding-top: 14px; border-top: 1px solid var(--pro-line); }
@media (max-width: 640px) {
  .key-settings { grid-template-columns: minmax(0, 1fr); gap: 0; }
}
</style>
