<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { ApiError } from '../../api/client'
import { AICOST_PRIMARY_SCOPE } from '../../api/types'
import type { UpstreamCatalogModel, UpstreamChannel, UpstreamModelType, UpstreamOffering } from '../../api/types'
import type { CapabilitySaveStatus, CapabilityTemplate, CreateOperatorModelResult, NewOperatorModelSelection, OperatorModelConfiguration } from '../../api/model-templates'
import type { XiaoxiaoPriceEvidence, XiaoxiaoPriceFollow } from '../../api/xiaoxiao-price-follow'
import ModelIcon from '../../components/ModelIcon.vue'
import { formatBusinessNumber, formatBusinessPercent, formatPriceEstimate } from '../../shared/business-number'
import type { WorkspaceState } from '../../workspace/use-workspace'
import CapabilityTemplateModal from './CapabilityTemplateModal.vue'
import OperatorModelTestDialog from './OperatorModelTestDialog.vue'
import XiaoxiaoAdvertisedPrice from './XiaoxiaoAdvertisedPrice.vue'
import { availablePriceFields, currentModelPriceEstimate, displayPriceRate, newModelPriceEstimate, priceFieldLabels, validMarkup } from './pricing'
import { isXiaoxiaoChannel, XIAOXIAO_SCOPE } from './xiaoxiao-pilot'
import { xiaoxiaoVideoContract } from './xiaoxiao-catalog'
import { previewXiaoxiaoRate, uncoveredXiaoxiaoAdvertisedRates, validXiaoxiaoMarkup, xiaoxiaoMarkupChange, xiaoxiaoMarkupReference, xiaoxiaoPriceFields, xiaoxiaoPriceRows, xiaoxiaoStatementEstimate, xiaoxiaoMatchIssueLabel } from './xiaoxiao-price-follow'

const props = defineProps<{ state: WorkspaceState; modelId: string; modelType: UpstreamModelType; snapshotId?: string; importModelId?: string; catalogModel?: UpstreamCatalogModel; icon?: unknown;
  blocker: string; offering?: UpstreamOffering; upstreamDescription?: string; preferredMode?: 'text_to_image' | 'image_to_image';
  newModel?: NewOperatorModelSelection; initialTab?: 'configuration' | 'price' }>()
const emit = defineEmits<{ close: []; configurationSaved: [status: CapabilitySaveStatus]; publicDescriptionSaved: [id: string, description: string]; created: [result: CreateOperatorModelResult] }>()
const editor = ref<InstanceType<typeof CapabilityTemplateModal>>()
const draftBusy = ref(false)
const evidenceLoading = ref(false)
const evidenceFailed = ref(false)
const staleEvidence = ref(false)
const priceReloadConflict = ref(false)
const evidence = ref<XiaoxiaoPriceEvidence>()
const evidenceSequence = ref<number>()
const priceSnapshotId = ref(props.newModel?.snapshotId)
const refreshedPolicy = ref<XiaoxiaoPriceFollow>()
const activeTab = ref<'configuration' | 'price' | 'description'>(props.initialTab ?? 'configuration')
const testTemplate = ref<CapabilityTemplate>()
const publicDescriptionInput = ref('')
const savedDescription = ref('')
const current = ref<OperatorModelConfiguration>()
const markupInput = ref('')
const channels = ref<UpstreamChannel[]>([])
const modelName = computed(() => props.newModel?.displayName?.trim() || props.offering?.display_name?.trim() || props.offering?.model_id || props.importModelId || props.modelId)
const channelName = computed(() => {
  if (props.newModel) return props.newModel.channel.name || props.newModel.channel.id
  const scope = props.offering?.credential_scope
  if (!scope) return props.offering ? '未记录' : '未绑定'
  if (scope === AICOST_PRIMARY_SCOPE) return '历史渠道（已停用）'
  if (scope === XIAOXIAO_SCOPE) return '笑笑'
  return channels.value.find(channel => channel.credential_scope === scope)?.name || scope.replace(/^channel:/, '')
})
const xiaoxiao = computed(() => props.newModel ? isXiaoxiaoChannel(props.newModel.channel) : props.offering?.credential_scope === XIAOXIAO_SCOPE)
const pilotModelId = computed(() => xiaoxiao.value ? props.newModel?.modelId ?? current.value?.upstream_model_id ?? props.offering?.model_id : undefined)
const localCatalog = ref<{ id: string; row?: UpstreamCatalogModel }>()
const findCatalogModel = (catalog: WorkspaceState['upstreamCatalog'], id?: string) =>
  [catalog?.text, catalog?.image, catalog?.video, catalog?.other].flatMap(items => items ?? []).find(item => item.model_id === id)
const useWorkspaceCatalog = computed(() => props.state.upstreamSnapshot?.source_scope === XIAOXIAO_SCOPE &&
  ((current.value?.model_type ?? props.modelType) !== 'image' || !props.snapshotId || props.snapshotId === props.state.upstreamSnapshot.id))
const activeCatalog = computed(() => props.newModel?.catalogModel ?? props.catalogModel ?? (xiaoxiao.value
  ? (useWorkspaceCatalog.value ? findCatalogModel(props.state.upstreamCatalog, pilotModelId.value) : undefined)
    ?? (localCatalog.value?.id === pilotModelId.value ? localCatalog.value?.row : undefined) : undefined))
watch([activeTab, pilotModelId, () => current.value?.model_type ?? props.modelType], async ([tab, id, type]) => {
  const needsCatalogFields = type === 'image' || type === 'video'
  if (!id || !xiaoxiao.value || activeCatalog.value || localCatalog.value?.id === id ||
      tab !== 'description' && !needsCatalogFields) return
  localCatalog.value = { id }
  try {
    const snapshot = props.newModel?.snapshotId ?? props.snapshotId ?? props.state.upstreamSnapshots?.find(item => item.source_scope === XIAOXIAO_SCOPE)?.id ??
      (await props.state.api.upstreamModels()).items.find(item => item.source_scope === XIAOXIAO_SCOPE)?.id
    if (!snapshot || snapshot === props.state.upstreamSnapshot?.id && props.state.upstreamCatalog) return
    const catalog = await props.state.api.upstreamModelCatalog(snapshot)
    if (pilotModelId.value === id) localCatalog.value = { id, row: findCatalogModel(catalog, id) }
  } catch { /* Missing evidence does not block access to previously saved fields. */ }
}, { immediate: true })
const policy = computed(() => refreshedPolicy.value ?? current.value?.xiaoxiao_price_policy)
const matchIssue = computed(() => current.value
  ? xiaoxiaoMatchIssueLabel(policy.value?.reason) || xiaoxiaoMatchIssueLabel(policy.value?.match_issue) || xiaoxiaoMatchIssueLabel(policy.value?.evidence_reason)
  : xiaoxiaoMatchIssueLabel(evidence.value?.match_issue) || xiaoxiaoMatchIssueLabel(evidence.value?.reason))
const videoContract = computed(() => xiaoxiaoVideoContract(activeCatalog.value, pilotModelId.value, props.newModel?.requestProtocol ?? current.value?.request_protocol))
const existingOffering = computed(() => props.newModel?.existingOffering ?? props.offering)
const savedMarkup = computed(() => policy.value?.markup_percent ?? existingOffering.value?.xiaoxiao_markup_percent)
const publicationIssue = computed(() => {
  const offering = existingOffering.value
  if (current.value?.status === 'published' || offering?.status === 'published') return undefined
  return offering?.can_publish === false ? offering.publication_issue : undefined
})
const draftStatementEstimate = computed(() => props.newModel ? xiaoxiaoStatementEstimate(evidence.value, props.newModel.requestProtocol) : undefined)
const compositePricing = computed(() => current.value ? !!policy.value?.composite_video :
  evidence.value?.basis === 'composite_video' && evidence.value?.statement_protocol === props.newModel?.requestProtocol &&
    evidence.value?.execution_protocol === props.newModel?.requestProtocol)
const canApplyMarkup = computed(() => current.value
  ? (policy.value?.can_apply_markup ?? !!policy.value?.cost_reference) && (!props.newModel || props.newModel.requestProtocol === current.value.request_protocol)
  : !!props.newModel && (compositePricing.value || !!(draftStatementEstimate.value ?? (!evidence.value?.statement_protocol &&
    xiaoxiaoMarkupReference(evidence.value, props.newModel.requestProtocol)))))
const savedStatement = computed(() => policy.value?.provisional_price === true)
const statementEstimate = computed(() => !current.value ? draftStatementEstimate.value : canApplyMarkup.value
  ? (savedStatement.value || policy.value?.provisional_base_rule ? policy.value?.cost_reference ?? policy.value?.provisional_base_rule : undefined)
  : undefined)
const statementPricing = computed(() => savedStatement.value || !!statementEstimate.value || compositePricing.value)
const compositeComponents = computed(() => current.value ? policy.value?.components : evidence.value?.components)
const executableCost = computed(() => canApplyMarkup.value && !statementPricing.value
  ? current.value ? policy.value?.cost_reference : evidence.value?.base_rule : undefined)
const advertisedRates = computed(() => uncoveredXiaoxiaoAdvertisedRates(
  (current.value ? policy.value?.advertised_rates : evidence.value?.catalog_rates ?? evidence.value?.advertised_rates) ?? [], executableCost.value))
const reportedCost = computed(() => statementEstimate.value ?? executableCost.value ?? (advertisedRates.value.length ? undefined
  : current.value ? policy.value?.advertised_base_rule ?? policy.value?.cost_reference : evidence.value?.base_rule ?? evidence.value?.advertised_base_rule))
const resolutionRows = computed(() => (current.value ? policy.value?.resolution_rates : evidence.value?.resolution_rates) ?? [])
const rawPrice = computed(() => (current.value ? policy.value?.raw_price : evidence.value?.raw_price)?.trim())
const componentLabels: Record<string, string> = { output_seconds: '成片秒数', reference_video_seconds: '参考视频秒数',
  output_and_reference_seconds: '成片与参考视频合计秒数', request: '请求次数' }
async function loadPriceEvidence() {
  if (evidenceLoading.value) return
  evidenceLoading.value = true
  evidenceFailed.value = false
  try {
    if (current.value) {
      const freshConfig = current.value.revision === 0 ? await props.state.api.modelConfiguration(current.value.offering_id) : undefined
      const fresh = freshConfig ? freshConfig.xiaoxiao_price_policy : await props.state.api.xiaoxiaoPriceFollow(current.value.offering_id)
      if (!fresh) { evidenceFailed.value = true; return }
      // A price-only reload must not silently rebase a configuration draft.
      if (fresh.revision !== current.value.revision || (freshConfig
        ? freshConfig.status !== current.value.status || freshConfig.legacy_price_version_id !== current.value.legacy_price_version_id
        : fresh.config_token !== (current.value.config_token ?? ''))) {
        priceReloadConflict.value = true
        return
      }
      refreshedPolicy.value = fresh
      if (props.newModel && fresh.catalog_snapshot_id) priceSnapshotId.value = fresh.catalog_snapshot_id
    } else if (props.newModel) {
      const snapshot = staleEvidence.value
        ? (await props.state.api.upstreamModels()).items.find(item => item.source_scope === XIAOXIAO_SCOPE)?.id
        : priceSnapshotId.value
      if (!snapshot) { evidenceFailed.value = staleEvidence.value; return }
      const result = await props.state.api.xiaoxiaoCatalogPriceEvidence(snapshot)
      priceSnapshotId.value = snapshot
      // The scoped endpoint returns an empty, unsequenced response when a
      // concurrent synchronization supersedes the receipt between reads.
      if (staleEvidence.value && !result.catalog_sequence) { evidenceFailed.value = true; return }
      evidence.value = result.items[props.newModel.modelId]
      evidenceSequence.value = result.catalog_sequence
    }
    if (staleEvidence.value) editor.value?.clearError()
    staleEvidence.value = false
  } catch { evidenceFailed.value = true }
  finally { evidenceLoading.value = false }
}
onMounted(async () => {
  if (props.newModel) {
    if (xiaoxiao.value && !props.newModel.existingOffering) await loadPriceEvidence()
    return
  }
  try { channels.value = (await props.state.api.upstreamChannels()).items }
  catch { /* Keep the bound channel identifier visible if names cannot load. */ }
})
const descriptionLength = computed(() => Array.from(publicDescriptionInput.value.trim()).length)
const descriptionChange = computed(() => publicDescriptionInput.value.trim() !== savedDescription.value ? publicDescriptionInput.value.trim() : undefined)
const testBlocker = computed(() => props.blocker || (!props.newModel && !props.offering ? '请先选择模型和渠道。' : !editor.value?.canTest ? '请先检查当前配置并启用至少一项能力。' : ''))
const canEdit = computed(() => !!props.newModel && !props.newModel.existingOffering || !!current.value && (!!props.newModel || current.value.revision > 0 || !!current.value.legacy_price_version_id))
const supportsMarkup = computed(() => xiaoxiao.value
  ? canEdit.value && (!current.value || current.value.supports_markup_edit === true && policy.value?.can_set_markup !== false)
  : current.value ? current.value.supports_markup_edit === true : !!props.newModel && !props.newModel.existingOffering && !!props.newModel.catalogModel?.billing_unit)
const enteredMarkup = computed(() => markupInput.value.trim())
const liveRule = computed(() => current.value?.pricing_rule)
const changedDimensions = computed(() => !!reportedCost.value && !!liveRule.value && (reportedCost.value.unit !== liveRule.value.unit ||
  xiaoxiaoPriceFields(reportedCost.value).join(',') !== xiaoxiaoPriceFields(liveRule.value).join(',')))
const xiaoxiaoMarkupToSave = computed(() => xiaoxiao.value && supportsMarkup.value
  ? xiaoxiaoMarkupChange(changedDimensions.value && canApplyMarkup.value ? undefined : policy.value, enteredMarkup.value) : undefined)
const expectedPriceSequence = computed(() => xiaoxiaoMarkupToSave.value ? policy.value?.catalog_sequence ?? evidenceSequence.value : undefined)
const markupValid = computed(() => xiaoxiao.value
  ? !supportsMarkup.value || !enteredMarkup.value || validXiaoxiaoMarkup(enteredMarkup.value)
  : !supportsMarkup.value || (!!props.newModel && !enteredMarkup.value) || validMarkup(enteredMarkup.value))
const previewMarkup = computed(() => markupValid.value && !staleEvidence.value && !evidenceFailed.value
  ? (supportsMarkup.value ? enteredMarkup.value : policy.value?.markup_percent) || '0' : undefined)
const xiaoxiaoRows = computed(() => xiaoxiaoPriceRows({
  cost_reference: reportedCost.value, pricing_rule: changedDimensions.value ? undefined : liveRule.value,
}, xiaoxiaoPriceFields(reportedCost.value ?? (advertisedRates.value.length ? undefined : liveRule.value)), previewMarkup.value, !canApplyMarkup.value))
const previousPriceRows = computed(() => liveRule.value && (statementPricing.value || changedDimensions.value || advertisedRates.value.length && !executableCost.value)
  ? xiaoxiaoPriceRows({ pricing_rule: liveRule.value }, availablePriceFields(liveRule.value), undefined) : [])
const resolutionPrices = computed(() => advertisedRates.value.length ? [] : resolutionRows.value.map(row => ({ ...row,
  preview: previewMarkup.value === undefined ? undefined : previewXiaoxiaoRate(row.per_second, previewMarkup.value, 'per_second', true),
})))
const pendingPrice = computed(() => !canApplyMarkup.value || xiaoxiaoRows.value.some(row => row.preview === undefined))
const pendingPriceNote = computed(() => {
  if (!supportsMarkup.value) return '此报价暂不能用于计费。'
  if (policy.value?.mode === 'follow' && !xiaoxiaoMarkupToSave.value) return liveRule.value
    ? '加价已保存，暂未用于计费，当前售价不变。' : '加价已保存，暂未用于计费。'
  return liveRule.value ? '此报价暂不能用于计费，保存加价不会改变当前售价。' : '此报价暂不能用于计费，可以先保存加价。'
})
const noEffectiveTariff = computed(() => !!current.value && !availablePriceFields(liveRule.value).length && !statementPricing.value)
const priceEstimate = computed(() => {
  if (xiaoxiao.value) return []
  if (props.newModel && !props.newModel.existingOffering) return newModelPriceEstimate(props.newModel, markupInput.value.trim())
  return current.value ? currentModelPriceEstimate(current.value, markupInput.value.trim(), props.offering) : []
})
const readOnlyReason = computed(() => current.value && !canEdit.value ? '此历史模型没有可编辑的当前配置，不能在此处改写。' : '')
const saveBlocked = computed(() => !canEdit.value || priceReloadConflict.value || !markupValid.value || !!xiaoxiaoMarkupToSave.value && (staleEvidence.value || evidenceLoading.value || evidenceFailed.value) || descriptionLength.value > 1000)
watch(() => props.offering?.offering_id, () => {
  if (props.newModel || current.value) return
  savedDescription.value = props.offering?.public_description ?? ''
  publicDescriptionInput.value = savedDescription.value
}, { immediate: true })
function applyConfiguration(configuration: OperatorModelConfiguration) {
  refreshedPolicy.value = undefined
  current.value = configuration
  // A new billing basis requires an explicit operator decision, never a prefilled save.
  markupInput.value = xiaoxiao.value ? (policy.value?.mode === 'follow' && policy.value.reason !== 'follow_operator_inactive' && !(changedDimensions.value && canApplyMarkup.value) ? policy.value.markup_percent ?? '' : '') : configuration.markup_percent ?? ''
  publicDescriptionInput.value = configuration.public_description
}
async function loadConfiguration() {
  const configuration = await props.state.api.modelConfiguration(props.newModel?.existingOffering?.offering_id ?? props.offering?.offering_id ?? props.modelId)
  applyConfiguration(configuration)
  savedDescription.value = configuration.public_description
  return configuration
}
async function saveConfiguration(template: CapabilityTemplate) {
  const configuration = current.value
  if (!configuration || saveBlocked.value) throw new Error('当前配置不可保存。')
  const markup = markupInput.value.trim()
  try {
    const saved = await props.state.api.saveModelConfiguration(configuration.offering_id || props.modelId, {
      expected_revision: configuration.revision, expected_status: configuration.status,
      ...(configuration.config_token ? { expected_config_token: configuration.config_token } : {}),
      legacy_price_version_id: configuration.legacy_price_version_id, template,
      markup_percent: xiaoxiao.value ? xiaoxiaoMarkupToSave.value : supportsMarkup.value && markup !== configuration.markup_percent ? markup : undefined,
      expected_catalog_sequence: expectedPriceSequence.value,
      public_description: descriptionChange.value,
    })
    applyConfiguration(saved)
    return saved
  } catch (error) {
    if (xiaoxiao.value && error instanceof ApiError && error.code === 'CATALOG_SNAPSHOT_STALE') staleEvidence.value = true
    throw error
  }
}
async function createConfiguration(template: CapabilityTemplate) {
  if (!props.newModel || saveBlocked.value) throw new Error('请检查新模型的配置和售价。')
  const { modelId, requestProtocol, snapshotId, channel, existingOffering } = props.newModel
  if (existingOffering && !current.value) throw new Error('请先读取原有模型配置。')
  const adapterProtocols = { openai_chat: 'openai_chat', openai_responses: 'openai_responses', claude_messages: 'anthropic_messages', gemini_text: 'gemini_generate_content', aicost_video: 'openai_videos' } as const
  const kept = new Set<string>([requestProtocol])
  for (const capability of template.capabilities) {
    if (Object.hasOwn(adapterProtocols, capability.adapter)) kept.add(adapterProtocols[capability.adapter as keyof typeof adapterProtocols])
    if (capability.adapter === 'openai_image' || capability.adapter === 'gemini_image') {
      const images = capability.inputs.find(input => input.name === 'images')
      if (!images?.required && capability.id !== 'image_edit') kept.add(capability.adapter === 'openai_image' ? 'openai_images' : 'gemini_image')
      if (images || capability.id === 'image_edit') kept.add(capability.adapter === 'openai_image' ? 'openai_image_edit' : 'gemini_image_edit')
    }
  }
  const removed = current.value?.request_protocols?.filter(protocol => !kept.has(protocol))
  try { return await props.state.api.createModelConfiguration({ model_id: modelId, request_protocol: requestProtocol,
    snapshot_id: xiaoxiao.value ? priceSnapshotId.value : snapshotId, template, public_description: descriptionChange.value,
    ...(xiaoxiao.value ? { markup_percent: xiaoxiaoMarkupToSave.value,
      expected_catalog_sequence: expectedPriceSequence.value } : {}),
    ...(existingOffering ? { expected_revision: current.value?.revision, expected_config_token: current.value?.config_token ?? current.value?.legacy_price_version_id,
       ...(removed?.length ? { removed_request_protocols: removed } : {}) }
      : xiaoxiao.value ? {} : { markup_percent: enteredMarkup.value || undefined }) }, channel.id)
  } catch (error) {
    if (xiaoxiao.value && error instanceof ApiError && error.code === 'CATALOG_SNAPSHOT_STALE') staleEvidence.value = true
    throw error
  }
}
function configurationSaved(status: CapabilitySaveStatus, description?: string) {
  if (description !== undefined && description !== savedDescription.value) {
    savedDescription.value = publicDescriptionInput.value = description
    const offeringId = current.value?.offering_id ?? props.offering?.offering_id
    if (offeringId) emit('publicDescriptionSaved', offeringId, description)
  }
  emit('configurationSaved', status)
}
function close() { if (!draftBusy.value) emit('close') }
function openTest() {
  if (draftBusy.value || testBlocker.value) return
  const template = editor.value?.currentTestTemplate()
  if (template) testTemplate.value = { ...template, model_id: props.newModel?.modelId ?? props.offering?.offering_id ?? props.modelId }
}
const popupContainer = (trigger?: HTMLElement) => trigger?.closest<HTMLElement>('.ant-modal-content') ?? document.body
</script>

<template>
  <a-modal :open="true" centered :title="newModel ? '添加模型 · 配置' : '模型测试与配置'" width="min(1120px, calc(100vw - 24px))" wrap-class-name="model-operations-wrap"
    :footer="null" :mask-closable="false" :closable="!draftBusy" :keyboard="!draftBusy" @cancel="close">
    <a-config-provider :get-popup-container="popupContainer">
      <div class="operations-workspace">
        <div class="operations-identity">
          <ModelIcon :model-id="offering?.model_id || modelId" :upstream="xiaoxiao ? undefined : newModel?.icon ?? icon" />
          <div class="operations-model">
            <strong>{{ modelName }}</strong>
            <div class="operations-model-meta">
              <span v-if="modelId !== modelName">模型 ID：<code>{{ modelId }}</code></span>
              <span>渠道：{{ channelName }}</span>
            </div>
          </div>
          <div class="operations-actions">
            <slot v-if="!newModel" name="actions" />
            <a-tooltip :title="testBlocker || undefined"><span><a-button :disabled="draftBusy || !!testBlocker" @click="openTest">连通性测试</a-button></span></a-tooltip>
          </div>
        </div>
        <a-tabs class="operations-tabs" v-model:active-key="activeTab" :destroy-inactive-tab-pane="false">
          <a-tab-pane key="configuration" tab="模型配置" force-render>
            <CapabilityTemplateModal ref="editor" embedded :api="state.api" :model-id="modelId" :model-type="modelType" :snapshot-id="snapshotId || newModel?.snapshotId" :import-model-id="importModelId"
              :published="offering?.status === 'published'" :load-configuration="!newModel || newModel.existingOffering ? loadConfiguration : undefined" :save-configuration="newModel ? undefined : saveConfiguration"
              :create-configuration="newModel ? createConfiguration : undefined" :initial-protocol="newModel?.requestProtocol" :save-blocked="saveBlocked" :xiaoxiao-model-id="pilotModelId"
              :catalog-model="activeCatalog"
              @busy="draftBusy = $event" @saved="configurationSaved" @created="emit('created', $event)" />
          </a-tab-pane>
          <a-tab-pane key="price" tab="平台售价">
            <section class="description-pane" aria-label="平台售价">
                <div v-if="xiaoxiao" class="xiaoxiao-pricing">
                  <p v-if="modelType === 'video'" class="muted">支持弹性视频请求的配置会转发时长、分辨率和参考素材，实际支持情况由上游确认。保存后可生效。</p>
                  <p v-if="savedMarkup != null" :title="`${savedMarkup}%`">已保存加价：{{ formatBusinessPercent(savedMarkup) }}</p>
                  <p v-if="noEffectiveTariff" class="muted">暂无可用于计费的平台售价。</p>
                  <a-alert v-if="publicationIssue" type="warning" show-icon message="暂不可上架" :description="publicationIssue" />
                  <a-form v-if="supportsMarkup" layout="vertical" class="xiaoxiao-price-form" @submit.prevent="editor?.save()">
                   <a-form-item label="加价百分比" html-for="model-price-markup" :validate-status="markupValid ? undefined : 'error'"
                     :help="!markupValid ? '请输入 0–10000，最多 6 位小数。0% 也需明确填写。' : undefined">
                      <a-input id="model-price-markup" v-model:value="markupInput" class="markup-control" inputmode="decimal" suffix="%"
                        :disabled="draftBusy" />
                    </a-form-item>
                  </a-form>
                 <p v-if="evidenceLoading" class="muted" role="status">正在读取目录报价…</p>
                  <a-alert v-if="evidenceFailed" type="warning" show-icon message="无法读取目录报价。请重试后保存加价，或留空仅保存其他配置。" />
                 <a-button v-if="evidenceFailed" class="retry-evidence" :disabled="draftBusy" @click="loadPriceEvidence">重试读取</a-button>
                 <a-alert v-else-if="priceReloadConflict" type="warning" show-icon message="模型配置已变化，请重新打开窗口后再编辑。" />
                 <a-button v-else-if="staleEvidence" class="retry-evidence" :disabled="draftBusy || evidenceLoading" @click="loadPriceEvidence">重新读取参考成本</a-button>
                  <p v-if="changedDimensions && supportsMarkup && canApplyMarkup && !statementPricing" class="muted">目录计费维度已变更。填写并保存加价百分比可采用新报价；留空保留现价。</p>
                  <p v-else-if="!statementPricing && !evidenceLoading && !evidenceFailed && !staleEvidence && (newModel || current) && pendingPrice" class="muted">{{ matchIssue || pendingPriceNote }}</p>
                  <p v-else-if="supportsMarkup && policy?.status === 'held'" class="muted">{{ matchIssue || (statementPricing ? '价格跟随已暂停，已保存的参考价不变。' : '自动调价已暂停，当前售价不变。') }}</p>
                  <p v-if="savedStatement && !statementEstimate && !evidenceLoading" class="muted">当前没有可用于更新参考价的目录报价。</p>
                    <table v-if="!statementPricing && (xiaoxiaoRows.length || (!advertisedRates.length && !resolutionPrices.length && (newModel || current) && !evidenceLoading))" class="price-estimate" aria-label="价格参考估算">
                   <thead><tr><th scope="col">计费维度</th><th scope="col">目录报价（元）</th><th v-if="liveRule && !changedDimensions" scope="col">当前售价（积分）</th><th scope="col">预估售价（积分）</th></tr></thead>
                   <tbody v-if="xiaoxiaoRows.length"><tr v-for="row in xiaoxiaoRows" :key="row.field">
                     <th scope="row">{{ priceFieldLabels[row.field] }}</th><td>{{ displayPriceRate(row.field, row.cost) ?? '—' }}</td><td v-if="liveRule && !changedDimensions">{{ displayPriceRate(row.field, row.current) ?? '—' }}</td><td>{{ displayPriceRate(row.field, row.preview) ?? '—' }}</td>
                   </tr></tbody>
                   <tbody v-else><tr><th scope="row">暂无可计算费率</th><td>—</td><td>—</td></tr></tbody>
                 </table>
                  <p v-if="rawPrice && !advertisedRates.length && !resolutionPrices.length && (!reportedCost || xiaoxiaoRows.some(row => row.cost === undefined))" class="muted">{{ policy?.evidence_reason === 'catalog_not_current' ? '上次同步原始报价' : '同步原始报价' }}：{{ rawPrice }}</p>
                  <div v-if="compositePricing && compositeComponents?.length" class="muted">
                    <p>目录计费组成参考，实际扣费以核实账单为准。</p>
                    <p v-for="(component, index) in compositeComponents" :key="index">{{ component.resolution ? `${component.resolution} · ` : '' }}{{ componentLabels[component.quantity] ?? component.quantity }} · ¥{{ component.rate }}/{{ component.unit === 'second' ? '秒' : '次' }} · 预估 {{ previewXiaoxiaoRate(component.rate, previewMarkup ?? '') ?? '—' }} 积分/{{ component.unit === 'second' ? '秒' : '次' }}</p>
                  </div>
                  <a-descriptions v-if="!savedStatement && previousPriceRows.length" title="当前售价（积分）" :column="{ xs: 1, sm: 2 }">
                  <a-descriptions-item v-for="row in previousPriceRows" :key="row.field" :label="priceFieldLabels[row.field]">{{ displayPriceRate(row.field, row.current) ?? '—' }}</a-descriptions-item>
                </a-descriptions>
                  <XiaoxiaoAdvertisedPrice v-if="advertisedRates.length" :rates="advertisedRates" :markup="previewMarkup" :raw-price="rawPrice"
                    :historical="policy?.evidence_reason === 'catalog_not_current'" />
                   <section v-else-if="resolutionPrices.length" class="resolution-pricing" aria-labelledby="resolution-price-heading">
                    <h3 id="resolution-price-heading">{{ policy?.evidence_reason === 'catalog_not_current' ? '上次分辨率报价' : '上游分辨率报价' }}</h3>
                    <p class="muted">{{ policy?.evidence_reason === 'catalog_not_current' ? '目录已失效，以下为上次报价及加价预估。' : '分档报价仅供参考，不代表生效售价。' }}</p>
                    <p v-if="videoContract?.billing_unit === 'second' && !canApplyMarkup" class="muted">如所选分辨率的单价不同，请在模型配置中只保留价格相同的选项，再保存配置和加价。</p>
                   <a-table row-key="resolution" :data-source="resolutionPrices" :pagination="false">
                     <a-table-column key="resolution" data-index="resolution" title="分辨率" />
                     <a-table-column key="per_second" data-index="per_second" title="目录单价（元/秒）" align="right" />
                     <a-table-column key="preview" title="加价预览（积分/秒）" align="right">
                       <template #default="{ record }">{{ record.preview ?? '—' }}</template>
                     </a-table-column>
                  </a-table>
                </section>
              </div>
              <div v-else class="model-copy">
                <p v-if="newModel" class="muted">{{ newModel.existingOffering ? '重新配置接口不会改变已保存的售价或加价。' : '使用可核实的目录参考价。缺少有效报价时仍可保存未上架配置。' }}</p>
                <p v-else-if="!current" class="muted">等待读取当前报价。</p>
                 <p v-if="current?.legacy_price_conversion" class="muted">此版本仍用旧换算。保存时按 1 元 = 1 积分重算，不改历史任务。</p>
                <label v-if="supportsMarkup" for="model-price-markup">加价百分比</label>
                 <a-input v-if="supportsMarkup" id="model-price-markup" v-model:value="markupInput" class="markup-control" inputmode="decimal" suffix="%" :disabled="draftBusy"
                  :status="markupValid ? undefined : 'error'" aria-describedby="model-price-markup-help" />
                <p v-if="supportsMarkup" id="model-price-markup-help" :class="markupValid ? 'muted' : 'inline-warning'">
                  {{ markupValid ? '与模型能力和下游说明一起保存。已保存的价源不会因调整加价而替换。' : '请输入有效的非负加价百分比。' }}
                </p>
                  <p v-else-if="current" class="muted">{{ current.markup_percent != null ? `当前加价 ${formatBusinessPercent(current.markup_percent)}；` : '' }}当前价源不支持修改加价。</p>
                <table v-if="priceEstimate.length" class="price-estimate" aria-label="价格参考估算">
                  <thead><tr><th scope="col">计费维度</th><th scope="col">上游参考成本（元）</th><th scope="col">新平台预估（积分）</th></tr></thead>
                  <tbody><tr v-for="row in priceEstimate" :key="row.field" data-workspace-data-row>
                      <th scope="row">{{ priceFieldLabels[row.field] }}</th><td>{{ formatPriceEstimate(displayPriceRate(row.field, row.upstream)) }}</td><td>{{ formatPriceEstimate(displayPriceRate(row.field, row.estimated)) }}</td>
                  </tr></tbody>
                </table>
                 <p v-if="priceEstimate.length && current?.price_preview?.tiered_sample" class="muted">示例按 {{ formatBusinessNumber(current.price_preview.tiered_sample.requests) }} 次请求计算，每次输入 {{ formatBusinessNumber(current.price_preview.tiered_sample.input_tokens_per_request) }} Token、输出 {{ formatBusinessNumber(current.price_preview.tiered_sample.output_tokens_per_request) }} Token，不计缓存。</p>
                <p v-else-if="!priceEstimate.length && (newModel || current) && markupValid" class="muted">当前价源没有足够的可核实费率，暂无法预估；不代表免费。</p>
              </div>
            </section>
          </a-tab-pane>
          <a-tab-pane key="description" tab="下游说明">
            <div class="description-pane">
              <section class="model-copy" aria-label="模型说明">
                <h3>上游说明</h3>
                <p class="upstream-copy" :class="{ muted: !(newModel?.upstreamDescription || upstreamDescription || activeCatalog?.upstream_spec.description) }">{{ newModel?.upstreamDescription || upstreamDescription || activeCatalog?.upstream_spec.description || '上游未提供说明' }}</p>
                <label for="model-downstream-description">下游说明</label>
                <p class="muted" id="model-downstream-description-help">用于用户端模型卡片和详情。点击「保存配置」一并更新；留空则清除。</p>
                <a-textarea id="model-downstream-description" v-model:value="publicDescriptionInput" :rows="5" :disabled="!canEdit || draftBusy"
                  aria-describedby="model-downstream-description-help" placeholder="例如：适合长文摘要、中文写作和代码解释。" />
                 <span :class="descriptionLength > 1000 ? 'inline-warning' : 'muted'">{{ formatBusinessNumber(descriptionLength) }} / {{ formatBusinessNumber(1000) }} 字</span>
              </section>
            </div>
          </a-tab-pane>
        </a-tabs>
        <footer class="operations-footer">
           <div v-if="(activeTab !== 'configuration' && (editor?.error || editor?.success)) || readOnlyReason || !markupValid || descriptionLength > 1000" class="save-status" aria-live="polite">
            <span v-if="activeTab !== 'configuration' && editor?.error" class="inline-warning">{{ editor.error }}</span>
            <span v-else-if="readOnlyReason">{{ readOnlyReason }}</span>
             <span v-else-if="!markupValid" class="inline-warning">请检查「平台售价」中的加价百分比。</span>
            <span v-else-if="descriptionLength > 1000" class="inline-warning">下游说明不能超过 1000 字。</span>
            <span v-else-if="activeTab !== 'configuration' && editor?.success">{{ editor.success }}</span>
          </div>
          <a-space class="operations-save-actions" wrap><a-button :disabled="draftBusy" @click="close">关闭</a-button>
            <a-button type="primary" :loading="draftBusy" :disabled="!editor?.canSave || saveBlocked" @click="editor?.save()">保存配置</a-button></a-space>
        </footer>
      </div>
    </a-config-provider>
  </a-modal>
  <DialogHost :open="!!(testTemplate)">
    <OperatorModelTestDialog v-if="testTemplate" :state="state" :model-id="testTemplate.model_id" :legacy-model-id="offering?.public_model_id"
    :blocker="blocker" :preferred-mode="preferredMode" :candidate-channel="newModel?.channel.id"
    :editing-template="testTemplate" :video-contract="videoContract" :xiaoxiao="xiaoxiao" @cancel="testTemplate = undefined" />
    </DialogHost>
</template>

<style scoped>
:global(.model-operations-wrap .ant-modal) { max-width:calc(100vw - 24px); margin-block:0; padding-bottom:0 }
:global(.model-operations-wrap .ant-modal-content) { overflow:hidden; padding:0 }
:global(.model-operations-wrap .ant-modal-header) { margin:0; padding:14px 48px 8px 20px }
:global(.model-operations-wrap .ant-modal-close) { top:10px; right:12px }
.operations-workspace { height:min(700px, calc(100dvh - 76px)); display:flex; flex-direction:column; min-width:0 }
.operations-identity { display:flex; flex-wrap:wrap; align-items:center; gap:8px; padding:0 20px 4px; overflow-wrap:anywhere }
.operations-model { min-width:0; display:grid; gap:2px }
.operations-model-meta { display:flex; flex-wrap:wrap; gap:2px 12px; color:var(--pro-muted); font-size:12px }
.operations-actions { margin-inline-start:auto; display:flex; flex-wrap:wrap; align-items:center; gap:8px }
.operations-tabs { flex:1; min-height:0 }
.operations-tabs :deep(.ant-tabs-nav) { margin-bottom:0; padding-inline:20px }
.operations-tabs :deep(.ant-tabs-content-holder) { flex:1; min-height:0; overflow:hidden }
.operations-tabs :deep(.ant-tabs-content), .operations-tabs :deep(.ant-tabs-tabpane) { min-height:0; height:100% }
.description-pane { height:100%; overflow:auto; padding:16px 20px }
.model-copy { display:grid; gap:8px; max-width:760px; }
.model-copy h3, .model-copy label { font-size:14px; font-weight:600; margin:0 }
.model-copy p { margin:0 }
.markup-control { width:10rem; max-width:100%; justify-self:start }
.xiaoxiao-pricing, .xiaoxiao-price-form { display:grid; gap:14px; max-width:760px; overflow-wrap:anywhere }
.resolution-pricing { display:grid; gap:14px; min-width:0 }
.xiaoxiao-pricing p, .xiaoxiao-price-form :deep(.ant-form-item), .resolution-pricing h3 { margin:0; min-width:0 }
.retry-evidence { justify-self:start }
.upstream-copy { white-space:pre-wrap; overflow-wrap:anywhere }
.price-estimate { border-collapse:collapse; text-align:start; overflow-wrap:anywhere }
.price-estimate :is(th,td) { padding:4px; border-bottom:1px solid var(--pro-line); text-align:start }
.xiaoxiao-pricing .price-estimate :is(td, thead th:not(:first-child)) { text-align:end; font-variant-numeric:tabular-nums }
.operations-footer { display:grid; gap:14px; flex:none; border-top:1px solid var(--pro-line); padding:10px 20px }
.operations-save-actions { justify-self:end }
.save-status { min-width:0; overflow-wrap:anywhere }
@media (max-width:680px) { .operations-identity, .operations-tabs :deep(.ant-tabs-nav), .description-pane, .operations-footer { padding-inline:12px } }
</style>
