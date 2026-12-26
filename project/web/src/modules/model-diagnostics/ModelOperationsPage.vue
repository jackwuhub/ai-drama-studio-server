<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { ApiError } from '../../api/client'
import { AICOST_PRIMARY_SCOPE } from '../../api/types'
import type { PricingRule, UpstreamCatalogModel, UpstreamChannel, UpstreamModelType, UpstreamOffering } from '../../api/types'
import type { CapabilitySaveStatus, CapabilityTemplate, CreateOperatorModelResult, NewOperatorModelSelection, OperatorModelConfiguration } from '../../api/model-templates'
import type { ChannelMapping } from '../../api/model-templates'
import { mergeChannelMapping, xiaoxiaoMappingDefaults } from './channel-mapping-defaults'
import type { XiaoxiaoPriceEvidence, XiaoxiaoPriceFollow } from '../../api/xiaoxiao-price-follow'
import ModelIcon from '../../components/ModelIcon.vue'
import { formatBusinessNumber, formatBusinessPercent, formatPriceEstimate } from '../../shared/business-number'
import type { WorkspaceState } from '../../workspace/use-workspace'
import CapabilityTemplateModal from './CapabilityTemplateModal.vue'
import OperatorModelTestModal from './OperatorModelTestModal.vue'
import PlatformPriceEditor from './PlatformPriceEditor.vue'
import { hasImageBatch, imagePricePerRequest } from './image-price-unit'
import { availablePriceFields, currentModelPriceEstimate, displayPriceRate, newModelPriceEstimate, priceFieldLabels, validMarkup } from './pricing'
import { isXiaoxiaoChannel, XIAOXIAO_SCOPE } from './xiaoxiao-pilot'
import { xiaoxiaoVideoContract } from './xiaoxiao-catalog'
import { previewXiaoxiaoRate, uncoveredXiaoxiaoAdvertisedRates, validXiaoxiaoMarkup, xiaoxiaoMarkupChange, xiaoxiaoMarkupReference, xiaoxiaoPriceFields, xiaoxiaoPriceRows, xiaoxiaoStatementEstimate, xiaoxiaoMatchIssueLabel } from './xiaoxiao-price-follow'

const props = defineProps<{ state: WorkspaceState; modelId: string; modelType: UpstreamModelType; snapshotId?: string; importModelId?: string; catalogModel?: UpstreamCatalogModel; icon?: unknown;
  blocker: string; offering?: UpstreamOffering; upstreamDescription?: string; preferredMode?: 'text_to_image' | 'image_to_image';
  newModel?: NewOperatorModelSelection; initialTab?: 'configuration' | 'price' }>()
const emit = defineEmits<{ close: []; busy: [value: boolean]; configurationSaved: [status: CapabilitySaveStatus]; publicDescriptionSaved: [id: string, description: string]; created: [result: CreateOperatorModelResult] }>()
const editor = ref<InstanceType<typeof CapabilityTemplateModal>>()
const priceEditor = ref<InstanceType<typeof PlatformPriceEditor>>()
const priceMode = ref<'fixed' | 'follow'>('fixed')
const fixedRule = ref<PricingRule>({ unit: 'request', per_request: '' })
const fixedPriceTouched = ref(false)
const referenceRule = ref<PricingRule>({ unit: 'request', per_request: '' })
const priceTouched = ref(false)
const priceDraft = computed({ get: () => priceMode.value === 'fixed' ? fixedRule.value : referenceRule.value,
  set: (rule: PricingRule) => { if (priceMode.value === 'fixed') fixedRule.value = rule; else referenceRule.value = rule; priceTouched.value = true } })
function acceptPriceSuggestion(rule: PricingRule) {
  if (priceMode.value === 'fixed') fixedRule.value = rule
  else referenceRule.value = rule
}
function changePriceMode(mode: 'fixed' | 'follow') { priceMode.value = mode; priceTouched.value = true }
function normalizedPrice(rule: PricingRule): PricingRule {
  if (rule.additive_prices?.dimensions.some(d => d.field === 'quality')) {
    const dimensions = rule.additive_prices.dimensions.filter(d => d.field !== 'quality')
    rule = { ...rule, additive_prices: dimensions.length ? { dimensions } : undefined }
  }
  if (rule.unit !== 'token' || rule.per_1000_uncached_input === undefined) return rule
  return { ...rule, per_1000_cache_read: rule.per_1000_cache_read || rule.per_1000_uncached_input,
    per_1000_cache_write: rule.per_1000_cache_write || rule.per_1000_uncached_input }
}
const legacyImageBatch = computed(() => hasImageBatch(current.value?.template))
function editorPrice(rule: PricingRule): PricingRule {
  return props.modelType === 'image' ? imagePricePerRequest(rule, legacyImageBatch.value) : { ...rule }
}
function savedImageConversion() {
  const configuration = current.value
  if (props.modelType !== 'image' || !configuration || legacyImageBatch.value) return {}
  const policy = configuration.xiaoxiao_price_policy
  if (policy?.mode === 'follow' && configuration.reference_rule?.unit === 'image' && validXiaoxiaoMarkup(policy.markup_percent ?? ''))
    return { price_mode: 'follow' as const, pricing_rule: imagePricePerRequest(configuration.reference_rule, false), markup_percent: policy.markup_percent }
  if (policy?.mode !== 'follow' && configuration.pricing_rule?.unit === 'image')
    return { price_mode: 'fixed' as const, pricing_rule: imagePricePerRequest(configuration.pricing_rule, false) }
  return {}
}
const priceDraftValid = computed(() => {
  const rule = priceDraft.value
  const rates = rule.media_prices ? rule.media_prices.rows.map(row => row.rate)
    : rule.unit === 'token' ? (rule.per_1000_uncached_input !== undefined
      ? [rule.per_1000_uncached_input, rule.per_1000_output, rule.per_1000_cache_read || rule.per_1000_uncached_input, rule.per_1000_cache_write || rule.per_1000_uncached_input]
      : [rule.per_1000000_input, rule.per_1000000_output])
    : [rule.unit === 'second' ? rule.per_second : rule.unit === 'image' ? rule.per_image : rule.per_request]
  const validRate = (v?: string) => !!v && (rule.unit === 'token' && rule.per_1000_uncached_input === undefined
    ? /^(0|[1-9][0-9]{0,13})(\.[0-9]{1,14})?$/.test(v)
    : /^(0|[1-9][0-9]*)(\.[0-9]{1,6})?$/.test(v))
  const media = rule.media_prices
  const keys = media?.rows.map(row => JSON.stringify(media.fields.map(field => row.values[field])))
  const additionsValid = !rule.additive_prices || rule.additive_prices.dimensions.every(d =>
    d.field === 'reference_video_seconds' ? validRate(d.rate || '0') && !!d.rate
      : !!d.rates && Object.keys(d.rates).length > 0 && Object.values(d.rates).every(v => !!v &&
        /^(0|[1-9][0-9]*)(\.[0-9]{1,6})?$/.test(v)))
  return rates.length > 0 && rates.every(validRate) && (!media || media.fields.length > 0 &&
    media.rows.every(row => media.fields.every(field => !!row.values[field]?.trim())) && new Set(keys).size === keys?.length) &&
    additionsValid &&
    (priceMode.value !== 'follow' || validXiaoxiaoMarkup(markupInput.value.trim()))
})
const mappingText = ref('{"version": 1}')
const mappingValid = computed(() => {
  try {
    const value = JSON.parse(mappingText.value)
    return value !== null && typeof value === 'object' && !Array.isArray(value) && value.version === 1
  } catch { return false }
})
function withMapping(template: CapabilityTemplate): CapabilityTemplate {
  if (!mappingValid.value) throw new Error('渠道映射必须是 version 为 1 的 JSON 对象。')
  return { ...template, platform_owned: true, channel_mapping: JSON.parse(mappingText.value) }
}
const fixedPriceFields = computed(() => fixedRule.value.unit === 'token'
  ? (fixedRule.value.per_1000_uncached_input !== undefined
    ? ['per_1000_uncached_input', 'per_1000_output', 'per_1000_cache_read', 'per_1000_cache_write'] as const
    : ['per_1000000_input', 'per_1000000_output'] as const)
  : fixedRule.value.unit === 'second' ? ['per_second'] as const : ['per_request'] as const)
const fixedLabels: Record<string, string> = {
  per_request: '每次积分', per_second: '每秒积分', per_1000000_input: '每百万输入 Token 积分',
  per_1000000_output: '每百万输出 Token 积分', per_1000_uncached_input: '每千未缓存输入 Token 积分',
  per_1000_output: '每千输出 Token 积分', per_1000_cache_read: '每千缓存读取 Token 积分',
  per_1000_cache_write: '每千缓存写入 Token 积分',
}
const fixedPriceValid = computed(() => fixedPriceFields.value.every(field =>
  new RegExp(`^(0|[1-9][0-9]*)(\\.[0-9]{1,${field.startsWith('per_1000000') ? 14 : 6}})?$`).test(fixedRule.value[field] ?? '')))
function modelTypeRule(): PricingRule {
  if (props.modelType === 'text') return { unit: 'token', per_1000000_input: '', per_1000000_output: '' }
  if (props.modelType === 'video') return { unit: 'second', per_second: '' }
  return { unit: 'request', per_request: '' }
}
const editingFixedPrice = computed(() => xiaoxiao.value && (!!current.value || !!props.newModel) && priceMode.value === 'fixed')
const newStatementEstimate = computed(() => xiaoxiao.value && !!props.newModel && !props.newModel.existingOffering && !current.value && priceMode.value === 'follow')
function setFixedUnit(unit: 'second' | 'request') {
  fixedRule.value = unit === 'second' ? { unit, per_second: '' } : { unit, per_request: '' }
  fixedPriceTouched.value = true
}
function setTextFixedUnit(unit: 'token' | 'request') {
  fixedRule.value = unit === 'token' ? modelTypeRule() : { unit, per_request: '' }
  fixedPriceTouched.value = true
}
const draftBusy = ref(false)
watch(draftBusy, value => emit('busy', value), { immediate: true })
const evidenceLoading = ref(false)
const evidenceFailed = ref(false)
const staleEvidence = ref(false)
const priceReloadConflict = ref(false)
const evidence = ref<XiaoxiaoPriceEvidence>()
const evidenceSequence = ref<number>()
const priceSnapshotId = ref(props.newModel?.snapshotId)
const refreshedPolicy = ref<XiaoxiaoPriceFollow>()
const testTemplate = ref<CapabilityTemplate>()
const testControls = ref<InstanceType<typeof OperatorModelTestModal>>()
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
function suggestedMapping(saved?: ChannelMapping) {
  const defaults = xiaoxiao.value
    ? xiaoxiaoMappingDefaults(props.modelType, props.newModel?.requestProtocol ?? current.value?.request_protocol ?? props.offering?.request_protocol)
    : { version: 1 }
  return mergeChannelMapping(defaults, saved)
}
watch(() => [xiaoxiao.value, props.modelType, props.newModel?.requestProtocol, current.value?.request_protocol], () => {
  mappingText.value = JSON.stringify(suggestedMapping(current.value?.template.channel_mapping), null, 2)
}, { immediate: true })
const pilotModelId = computed(() => xiaoxiao.value ? props.newModel?.modelId ?? current.value?.upstream_model_id ?? props.offering?.model_id : undefined)
const localCatalog = ref<{ id: string; row?: UpstreamCatalogModel }>()
const findCatalogModel = (catalog: WorkspaceState['upstreamCatalog'], id?: string) =>
  [catalog?.text, catalog?.image, catalog?.video, catalog?.other].flatMap(items => items ?? []).find(item => item.model_id === id)
const useWorkspaceCatalog = computed(() => props.state.upstreamSnapshot?.source_scope === XIAOXIAO_SCOPE &&
  ((current.value?.model_type ?? props.modelType) !== 'image' || !props.snapshotId || props.snapshotId === props.state.upstreamSnapshot.id))
const activeCatalog = computed(() => props.newModel?.catalogModel ?? props.catalogModel ?? (xiaoxiao.value
  ? (useWorkspaceCatalog.value ? findCatalogModel(props.state.upstreamCatalog, pilotModelId.value) : undefined)
    ?? (localCatalog.value?.id === pilotModelId.value ? localCatalog.value?.row : undefined) : undefined))
const upstreamParameters = computed(() => activeCatalog.value?.upstream_spec.parameters)
const upstreamParameterText = computed(() => upstreamParameters.value == null ? '' :
  typeof upstreamParameters.value === 'string' ? upstreamParameters.value : JSON.stringify(upstreamParameters.value, null, 2))
const currentBillingLabel = computed(() => ({ token: '按 Token', request: '每次', second: '每秒', image: '每张', tiered: '阶梯计费' }[current.value?.pricing_rule?.unit ?? fixedRule.value.unit]))
watch(pilotModelId, async id => {
  if (!id || !xiaoxiao.value || activeCatalog.value || localCatalog.value?.id === id) return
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
  if (props.initialTab === 'price') activeTab.value = 'pricing'
  if (props.newModel) {
    if (!props.newModel.existingOffering) {
      fixedRule.value = modelTypeRule()
      referenceRule.value = modelTypeRule()
      if (xiaoxiao.value) priceMode.value = 'follow'
    }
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
const footerPriceSummary = computed(() => xiaoxiao.value
  ? priceEditor.value?.footerSummary ?? '暂无价格汇总'
  : priceEstimate.value.map(row => `${priceFieldLabels[row.field]} ${formatPriceEstimate(displayPriceRate(row.field, row.estimated))}`).join('，') || '暂无价格汇总')
const readOnlyReason = computed(() => current.value && !canEdit.value ? '此历史模型没有可编辑的当前配置，不能在此处改写。' : '')
const saveBlocked = computed(() => !canEdit.value || !mappingValid.value || priceReloadConflict.value ||
  (xiaoxiao.value ? priceTouched.value && !priceDraftValid.value
    : !markupValid.value) || descriptionLength.value > 1000)
watch(() => props.offering?.offering_id, () => {
  if (props.newModel || current.value) return
  savedDescription.value = props.offering?.public_description ?? ''
  publicDescriptionInput.value = savedDescription.value
}, { immediate: true })
function applyConfiguration(configuration: OperatorModelConfiguration) {
  refreshedPolicy.value = undefined
  current.value = configuration
  mappingText.value = JSON.stringify(suggestedMapping(configuration.template.channel_mapping), null, 2)
  // Start with manual upstream pricing when there is no saved platform reference.
  // Opening the editor alone never changes the active tariff.
  priceMode.value = xiaoxiao.value && !configuration.reference_rule ? 'follow'
    : configuration.xiaoxiao_price_policy?.mode === 'follow' ? 'follow' : 'fixed'
  fixedRule.value = configuration.pricing_rule ? editorPrice(configuration.pricing_rule) : modelTypeRule()
  fixedPriceTouched.value = false
  priceTouched.value = false
  const savedPolicy = configuration.xiaoxiao_price_policy
  referenceRule.value = configuration.reference_rule ? editorPrice(configuration.reference_rule) : modelTypeRule()
  // Only the platform's saved reference is editable. Catalog prices are never copied here.
  markupInput.value = xiaoxiao.value ? savedPolicy?.markup_percent ?? '' : configuration.markup_percent ?? ''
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
      legacy_price_version_id: configuration.legacy_price_version_id, template: withMapping(template),
      ...(xiaoxiao.value && priceTouched.value
        ? priceMode.value === 'fixed' ? { price_mode: 'fixed' as const, pricing_rule: normalizedPrice(fixedRule.value) }
          : { price_mode: 'follow' as const, pricing_rule: normalizedPrice(referenceRule.value), markup_percent: markup }
        : xiaoxiao.value && Object.keys(savedImageConversion()).length ? savedImageConversion()
          : { markup_percent: xiaoxiao.value ? xiaoxiaoMarkupToSave.value : supportsMarkup.value && markup !== configuration.markup_percent ? markup : undefined,
            expected_catalog_sequence: expectedPriceSequence.value }),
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
    snapshot_id: xiaoxiao.value ? priceSnapshotId.value : snapshotId, template: withMapping(template), public_description: descriptionChange.value,
    ...(xiaoxiao.value ? !priceTouched.value ? savedImageConversion() : priceMode.value === 'fixed'
      ? { price_mode: 'fixed' as const, pricing_rule: normalizedPrice(fixedRule.value) }
      : { price_mode: 'follow' as const, pricing_rule: normalizedPrice(referenceRule.value), markup_percent: enteredMarkup.value } : {}),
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
function prepareTest() {
  if (draftBusy.value || testBlocker.value || testControls.value?.hasAttempt) return
  const template = editor.value?.currentTestTemplate()
  if (!template) return
  const next = { ...template, model_id: props.newModel?.modelId ?? props.offering?.offering_id ?? props.modelId }
  if (JSON.stringify(next) !== JSON.stringify(testTemplate.value)) testTemplate.value = next
}
const activeTab = ref('description')
watch(activeTab, tab => { if (tab === 'test') prepareTest() })
const footerMessage = computed(() => editor.value?.error || readOnlyReason.value ||
  (!markupValid.value ? '请检查计费配置。' : '') ||
  (descriptionLength.value > 1000 ? '下游说明不能超过 1000 字。' : '') || editor.value?.success || '')
defineExpose({ save: () => editor.value?.save(), canSave: computed(() => !!editor.value?.canSave && !saveBlocked.value),
  busy: draftBusy, message: footerMessage, priceSummary: footerPriceSummary })
const popupContainer = () => document.body
</script>

<template>
  <main class="operations-page">
    <a-config-provider :get-popup-container="popupContainer">
      <div class="operations-workspace">
        <div class="operations-identity">
          <div class="operations-identity-main">
          <ModelIcon :model-id="offering?.model_id || modelId" :upstream="xiaoxiao ? undefined : newModel?.icon ?? icon" />
          <div class="operations-model">
            <strong>{{ modelName }}</strong>
            <div class="operations-model-meta">
              <span v-if="modelId !== modelName">模型 ID：<code>{{ modelId }}</code></span>
              <span>渠道：{{ channelName }}</span>
            </div>
          </div>
          </div>
          <div v-if="$slots.actions && !newModel" class="operations-actions">
            <slot v-if="!newModel" name="actions" />
          </div>
        </div>
        <a-tabs v-model:active-key="activeTab" class="operations-tabs">
          <a-tab-pane key="description" tab="说明" force-render>
        <section id="model-description" class="operations-section">
          <section class="model-copy" aria-label="平台说明">
            <label for="model-downstream-description">平台下游说明</label>
            <a-textarea id="model-downstream-description" v-model:value="publicDescriptionInput" :rows="5" :disabled="!canEdit || draftBusy"
            />
            <span :class="descriptionLength > 1000 ? 'inline-warning' : 'muted'">{{ formatBusinessNumber(descriptionLength) }} / {{ formatBusinessNumber(1000) }} 字</span>
          </section>
        </section>
          </a-tab-pane>
          <a-tab-pane key="configuration" tab="模型配置" force-render>
        <section id="model-capabilities" class="operations-section capability-section">
            <CapabilityTemplateModal ref="editor" class="operations-capability-editor" embedded platform-configured :api="state.api" :model-id="modelId" :model-type="modelType" :snapshot-id="snapshotId || newModel?.snapshotId" :import-model-id="importModelId"
              :published="offering?.status === 'published'" :load-configuration="!newModel || newModel.existingOffering ? loadConfiguration : undefined" :save-configuration="newModel ? undefined : saveConfiguration"
              :create-configuration="newModel ? createConfiguration : undefined" :initial-protocol="newModel?.requestProtocol" :save-blocked="saveBlocked" :xiaoxiao-model-id="pilotModelId"
              :catalog-model="activeCatalog"
              @busy="draftBusy = $event" @saved="configurationSaved" @created="emit('created', $event)" />
        </section>
          </a-tab-pane>
          <a-tab-pane key="pricing" tab="价格配置" force-render>
        <section id="model-pricing" class="operations-section">
          <p v-if="!xiaoxiao" class="muted">当前计费规则：{{ currentBillingLabel }}。保存配置后生效。</p>
            <section class="description-pane" aria-label="平台售价">
              <div v-if="xiaoxiao" class="xiaoxiao-pricing">
                <p v-if="current && !priceTouched && priceMode === 'follow' && current.xiaoxiao_price_policy?.mode !== 'follow'" class="muted">当前生效的是原固定价格。填写上游价格和加价并保存后切换为账单加价。</p>
                <PlatformPriceEditor ref="priceEditor" :active="activeTab === 'pricing'" :show-errors="priceTouched" :capabilities="editor?.pricingTemplate?.capabilities ?? []" :model-type="modelType" :mode="priceMode" :rule="priceDraft" :markup="markupInput"
                  :disabled="draftBusy || !canEdit" @suggest="acceptPriceSuggestion" @update:mode="changePriceMode" @update:rule="priceDraft = $event"
                  @update:markup="markupInput = $event; priceTouched = true" />
              </div>
              <div v-else class="model-copy">
                <p v-if="newModel" class="muted">{{ newModel.existingOffering ? '重新配置接口不会改变已保存的售价或加价。' : '平台售价由运营配置。' }}</p>
                <p v-else-if="!current" class="muted">等待读取当前报价。</p>
                 <p v-if="current?.legacy_price_conversion" class="muted">此版本仍用旧换算。保存时按 1 元 = 1 积分重算，不改历史任务。</p>
                <label v-if="supportsMarkup" for="model-price-markup">加价百分比</label>
                 <a-input v-if="supportsMarkup" id="model-price-markup" v-model:value="markupInput" class="markup-control" inputmode="decimal" suffix="%" :disabled="draftBusy"
                  :status="markupValid ? undefined : 'error'" aria-describedby="model-price-markup-help" />
                <p v-if="supportsMarkup" id="model-price-markup-help" :class="markupValid ? 'muted' : 'inline-warning'">
                  {{ markupValid ? '与模型能力和下游说明一起保存。已保存的价源不会因调整加价而替换。' : '请输入有效的非负加价百分比。' }}
                </p>
                  <p v-else-if="current" class="muted">{{ current.markup_percent != null ? `当前加价 ${formatBusinessPercent(current.markup_percent)}；` : '' }}当前价源不支持修改加价。</p>
                <p v-if="!supportsMarkup && !current" class="muted">请在模型配置中保存平台售价。</p>
              </div>
            </section>
        </section>
          </a-tab-pane>
          <a-tab-pane key="test" tab="配置测试" force-render>
            <section class="operations-section">
              <OperatorModelTestModal v-if="testTemplate" ref="testControls" :state="state" :model-id="testTemplate.model_id"
                :legacy-model-id="offering?.public_model_id" :blocker="testBlocker" :preferred-mode="preferredMode"
                :candidate-channel="newModel?.channel.id" :editing-template="testTemplate" :video-contract="videoContract" :xiaoxiao="xiaoxiao" embedded current-only />
              <a-alert v-else type="info" show-icon :message="testBlocker || '请先完成有效的模型配置。'" />
            </section>
          </a-tab-pane>
        </a-tabs>
      </div>
    </a-config-provider>
  </main>

</template>

<style scoped>
.operations-page, .operations-workspace { display:grid; gap:20px; min-width:0 }
.operations-section-nav { display:flex; align-items:center; flex-wrap:wrap; gap:14px }
.operations-section h3, .operations-section p { margin:0 }
.operations-section { display:grid; gap:16px; min-width:0; padding:20px; border:1px solid var(--pro-line); border-radius:var(--pro-radius, 8px); background:var(--pro-surface, transparent); scroll-margin-top:16px }
.operations-section-nav { padding:8px 20px; border-bottom:1px solid var(--pro-line) }
.operations-capability-editor { height:auto }
.operations-capability-editor :deep(.editor-scroll) { overflow:visible; scrollbar-gutter:auto; overscroll-behavior:auto }
.operations-section .description-pane { height:auto; overflow:visible; padding:0 }
.operations-section :deep(.test-skill-panel),
.operations-section :deep(.addition-summary),
.operations-section :deep(.operator-test pre) { background:transparent }
.operations-identity { min-width:0 }
.operations-footer { position:sticky; bottom:0; background:var(--pro-elevated, var(--pro-surface)); }
.operations-identity { display:flex; flex-wrap:wrap; align-items:center; gap:8px; padding:0 20px 4px; overflow-wrap:anywhere }
.operations-identity-main { display:flex; align-items:center; gap:8px; flex:1 1 260px; min-width:0 }
.operations-model { min-width:0; display:grid; gap:2px }
.operations-model-meta { display:flex; flex-wrap:wrap; gap:2px 12px; color:var(--pro-muted); font-size:12px }
.operations-actions { margin-inline-start:auto; display:flex; flex-wrap:wrap; align-items:center; gap:8px }
.description-pane { height:100%; overflow:auto; padding:16px 20px }
.model-copy { display:grid; gap:8px; max-width:760px; }
.comparison-columns { display:grid; grid-template-columns:repeat(2, minmax(0, 1fr)); gap:20px }
.model-copy h4, .model-copy label { font-size:14px; font-weight:600; margin:0 }
.model-copy p { margin:0 }
.model-copy details { min-width:0 }
.model-copy summary { cursor:pointer; color:var(--pro-muted) }
.model-copy pre { margin:8px 0 0; font:inherit }
.markup-control { width:10rem; max-width:100%; justify-self:start }
.xiaoxiao-pricing, .xiaoxiao-price-form { display:grid; gap:14px; max-width:1100px; overflow-wrap:anywhere }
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
@media (max-width:760px) { .comparison-columns { grid-template-columns:minmax(0, 1fr) } .operations-section { padding:14px } }
</style>
