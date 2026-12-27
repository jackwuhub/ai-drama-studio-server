<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { AICOST_CHANNEL_SCOPE, AICOST_PRIMARY_SCOPE } from '../../api/types'
import type { PricingRule, UpstreamCatalogModel, UpstreamChannel, UpstreamModelType, UpstreamOffering } from '../../api/types'
import type { CapabilitySaveStatus, CapabilityTemplate, CreateOperatorModelResult, NewOperatorModelSelection, OperatorModelConfiguration } from '../../api/model-templates'
import type { ChannelMapping } from '../../api/model-templates'
import { mergeChannelMapping, xiaoxiaoMappingDefaults } from './channel-mapping-defaults'
import ModelIcon from '../../components/ModelIcon.vue'
import { formatBusinessNumber } from '../../shared/business-number'
import type { WorkspaceState } from '../../workspace/use-workspace'
import CapabilityTemplateModal from './CapabilityTemplateModal.vue'
import OperatorModelTestModal from './OperatorModelTestModal.vue'
import PlatformPriceEditor from './PlatformPriceEditor.vue'
import { validXiaoxiaoMarkup } from './statement-price'
import { isXiaoxiaoChannel, XIAOXIAO_SCOPE } from './xiaoxiao-pilot'

const props = defineProps<{ state: WorkspaceState; modelId: string; modelType: UpstreamModelType; snapshotId?: string; importModelId?: string; catalogModel?: UpstreamCatalogModel; icon?: unknown;
  blocker: string; offering?: UpstreamOffering; upstreamDescription?: string; preferredMode?: 'text_to_image' | 'image_to_image';
  newModel?: NewOperatorModelSelection; initialTab?: 'configuration' | 'price' }>()
const emit = defineEmits<{ close: []; busy: [value: boolean]; configurationSaved: [status: CapabilitySaveStatus]; publicDescriptionSaved: [id: string, description: string]; created: [result: CreateOperatorModelResult] }>()
const editor = ref<InstanceType<typeof CapabilityTemplateModal>>()
const priceEditor = ref<InstanceType<typeof PlatformPriceEditor>>()
const fixedRule = ref<PricingRule>({ unit: 'request', per_request: '' })
const priceTouched = ref(false)
const markupInput = ref('0')
const savedMarkup = ref('0')
const priceChanged = computed(() => priceTouched.value || markupInput.value.trim() !== savedMarkup.value)
const validPercent = computed(() => validXiaoxiaoMarkup(markupInput.value.trim()))
const priceDraft = computed({ get: () => fixedRule.value,
  set: (rule: PricingRule) => { fixedRule.value = rule; priceTouched.value = true } })
function acceptPriceSuggestion(rule: PricingRule) { fixedRule.value = rule }
function normalizedPrice(rule: PricingRule): PricingRule {
  if (rule.unit !== 'token' || rule.per_1000_uncached_input === undefined) return rule
  return { ...rule, per_1000_cache_read: rule.per_1000_cache_read || rule.per_1000_uncached_input,
    per_1000_cache_write: rule.per_1000_cache_write || rule.per_1000_uncached_input }
}
function pricingInput() {
  return { price_mode: aicost.value ? 'platform_manual' as const : 'follow' as const,
    pricing_rule: normalizedPrice(fixedRule.value), markup_percent: markupInput.value.trim() }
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
    additionsValid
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
function modelTypeRule(): PricingRule {
  if (props.modelType === 'text') return { unit: 'token', per_1000000_input: '', per_1000000_output: '' }
  if (props.modelType === 'video') return { unit: 'second', per_second: '' }
  return { unit: 'request', per_request: '' }
}
const draftBusy = ref(false)
watch(draftBusy, value => emit('busy', value), { immediate: true })
const testTemplate = ref<CapabilityTemplate>()
const testControls = ref<InstanceType<typeof OperatorModelTestModal>>()
const publicDescriptionInput = ref('')
const savedDescription = ref('')
const current = ref<OperatorModelConfiguration>()
const channels = ref<UpstreamChannel[]>([])
const modelName = computed(() => props.newModel?.displayName?.trim() || props.offering?.display_name?.trim() || props.offering?.model_id || props.importModelId || props.modelId)
const channelName = computed(() => {
  if (props.newModel) return props.newModel.channel.name || props.newModel.channel.id
  const scope = props.offering?.credential_scope
  if (!scope) return props.offering ? '未记录' : '未绑定'
  if (scope === AICOST_PRIMARY_SCOPE) return '历史渠道（已停用）'
  if (scope === AICOST_CHANNEL_SCOPE) return 'AICost'
  if (scope === XIAOXIAO_SCOPE) return '笑笑'
  return channels.value.find(channel => channel.credential_scope === scope)?.name || scope.replace(/^channel:/, '')
})
const xiaoxiao = computed(() => props.newModel ? isXiaoxiaoChannel(props.newModel.channel) : props.offering?.credential_scope === XIAOXIAO_SCOPE)
const aicost = computed(() => (props.newModel?.channel.credential_scope ?? props.offering?.credential_scope) === AICOST_CHANNEL_SCOPE)
const configurationScope = computed(() => aicost.value ? AICOST_CHANNEL_SCOPE : undefined)
function suggestedMapping(saved?: ChannelMapping) {
  const defaults = xiaoxiao.value
    ? xiaoxiaoMappingDefaults(props.modelType, props.newModel?.requestProtocol ?? current.value?.request_protocol ?? props.offering?.request_protocol)
    : { version: 1 }
  return mergeChannelMapping(defaults, saved)
}
watch(() => [xiaoxiao.value, props.modelType, props.newModel?.requestProtocol, current.value?.request_protocol], () => {
  mappingText.value = JSON.stringify(suggestedMapping(current.value?.template.channel_mapping), null, 2)
}, { immediate: true })
const videoContract = computed(() => undefined)
onMounted(async () => {
  if (props.initialTab === 'price') activeTab.value = 'pricing'
  if (props.newModel) {
    if (!props.newModel.existingOffering) {
      fixedRule.value = modelTypeRule()
    }
    return
  }
  if (aicost.value) return
  try { channels.value = (await props.state.api.upstreamChannels()).items }
  catch { /* Keep the bound channel identifier visible if names cannot load. */ }
})
const descriptionLength = computed(() => Array.from(publicDescriptionInput.value.trim()).length)
const descriptionChange = computed(() => publicDescriptionInput.value.trim() !== savedDescription.value ? publicDescriptionInput.value.trim() : undefined)
const testBlocker = computed(() => aicost.value ? '当前阶段不提供 AICost 连通测试。' : props.blocker || (!props.newModel && !props.offering ? '请先选择模型和渠道。' : !editor.value?.canTest ? '请先检查当前配置并启用至少一项能力。' : ''))
const canEdit = computed(() => !!props.newModel && !props.newModel.existingOffering || !!current.value && (!!props.newModel || current.value.revision > 0 || !!current.value.legacy_price_version_id))
const footerPriceSummary = computed(() => priceEditor.value?.saleSummary ?? '暂无价格汇总')
const readOnlyReason = computed(() => current.value && !canEdit.value ? '此历史模型没有可编辑的当前配置，不能在此处改写。' : '')
const saveBlocked = computed(() => !canEdit.value || !mappingValid.value ||
  ((!current.value || priceChanged.value) && (!priceDraftValid.value || !validPercent.value)) || descriptionLength.value > 1000)
watch(() => props.offering?.offering_id, () => {
  if (props.newModel || current.value) return
  savedDescription.value = props.offering?.public_description ?? ''
  publicDescriptionInput.value = savedDescription.value
}, { immediate: true })
function displaySavedPrice(rule: PricingRule): PricingRule {
  const trimRate = (value: string) => value.includes('.') ? value.replace(/0+$/, '').replace(/\.$/, '') : value
  const result = { ...rule }
  const fields = ['per_request', 'per_image', 'per_second', 'per_1000_uncached_input', 'per_1000_output',
    'per_1000_cache_read', 'per_1000_cache_write', 'per_1000000_input', 'per_1000000_output'] as const
  for (const field of fields) if (result[field] !== undefined) result[field] = trimRate(result[field]!)
  if (rule.media_prices) result.media_prices = { ...rule.media_prices,
    rows: rule.media_prices.rows.map(row => ({ ...row, rate: trimRate(row.rate) })) }
  if (rule.additive_prices) result.additive_prices = { dimensions: rule.additive_prices.dimensions.map(d => ({
    ...d, ...(d.rate !== undefined ? { rate: trimRate(d.rate) } : {}),
    ...(d.rates ? { rates: Object.fromEntries(Object.entries(d.rates).map(([key, value]) => [key, trimRate(value)])) } : {}),
  })) }
  return result
}
function applyConfiguration(configuration: OperatorModelConfiguration, expectedOfferingId?: string) {
  if (aicost.value && (configuration.channel_scope !== AICOST_CHANNEL_SCOPE || configuration.offering_id !== expectedOfferingId)) {
    throw new Error('无法确认 AICost 模型配置的渠道和记录。')
  }
  current.value = configuration
  mappingText.value = JSON.stringify(suggestedMapping(configuration.template.channel_mapping), null, 2)
  markupInput.value = savedMarkup.value = configuration.markup_percent ?? '0'
  fixedRule.value = configuration.reference_rule ? displaySavedPrice(configuration.reference_rule) : modelTypeRule()
  priceTouched.value = false
  publicDescriptionInput.value = configuration.public_description
}
async function loadConfiguration() {
  const offeringId = props.newModel?.existingOffering?.offering_id ?? props.offering?.offering_id ?? props.modelId
  const configuration = await props.state.api.modelConfiguration(offeringId, configurationScope.value)
  applyConfiguration(configuration, offeringId)
  savedDescription.value = configuration.public_description
  return configuration
}
async function saveConfiguration(template: CapabilityTemplate) {
  const configuration = current.value
  if (!configuration || saveBlocked.value) throw new Error('当前配置不可保存。')
  const offeringId = configuration.offering_id || props.modelId
  const saved = await props.state.api.saveModelConfiguration(offeringId, {
    expected_revision: configuration.revision, expected_status: configuration.status,
    ...(configuration.config_token ? { expected_config_token: configuration.config_token } : {}),
    legacy_price_version_id: configuration.legacy_price_version_id, template: withMapping(template),
    ...(priceChanged.value ? pricingInput() : {}),
    public_description: descriptionChange.value,
  }, configurationScope.value)
  applyConfiguration(saved, offeringId)
  return saved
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
  const created = await props.state.api.createModelConfiguration({ model_id: modelId, request_protocol: requestProtocol,
    ...(aicost.value ? { channel_scope: AICOST_CHANNEL_SCOPE } : { snapshot_id: snapshotId }),
    template: withMapping(template), public_description: descriptionChange.value,
    ...(!existingOffering || priceChanged.value ? pricingInput() : {}),
    ...(existingOffering ? { expected_revision: current.value?.revision, expected_config_token: current.value?.config_token ?? current.value?.legacy_price_version_id,
       ...(removed?.length ? { removed_request_protocols: removed } : {}) }
       : {}) }, channel.id)
  if (aicost.value && created.channel_scope !== AICOST_CHANNEL_SCOPE) throw new Error('无法确认新增模型的 AICost 渠道。')
  return created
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
const activeTab = ref(aicost.value && props.initialTab === 'configuration' ? 'configuration' : 'description')
watch(activeTab, tab => { if (tab === 'test') prepareTest() })
const footerMessage = computed(() => editor.value?.error || readOnlyReason.value ||
  (!mappingValid.value ? '渠道映射必须是 version 为 1 的 JSON 对象。' : '') ||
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
              :create-configuration="newModel ? createConfiguration : undefined" :initial-protocol="newModel?.requestProtocol" :save-blocked="saveBlocked"
              :text-features="current?.text_features"
              @busy="draftBusy = $event" @saved="configurationSaved" @created="emit('created', $event)" />
        </section>
          </a-tab-pane>
          <a-tab-pane key="pricing" tab="价格配置" force-render>
        <section id="model-pricing" class="operations-section">
            <section class="description-pane" aria-label="平台售价">
              <div class="xiaoxiao-pricing">
                <p v-if="current?.pricing_rule && !current.reference_rule" class="muted">
                  此配置未记录上游参考价。已保存的平台售价仍然生效，如需修改价格，请填写参考价。
                </p>
                  <a-form-item class="markup-item" label="加价百分比" html-for="platform-price-markup">
                   <a-input id="platform-price-markup" v-model:value="markupInput" class="markup-control" inputmode="decimal" suffix="%"
                     :disabled="draftBusy || !canEdit" :status="validPercent ? undefined : 'error'" @update:value="priceTouched = true" />
                 </a-form-item>
                  <PlatformPriceEditor ref="priceEditor" :active="activeTab === 'pricing'" :show-errors="priceTouched" :capabilities="editor?.pricingTemplate?.capabilities ?? []" :model-type="modelType" :rule="priceDraft" :markup-percent="markupInput"
                    :disabled="draftBusy || !canEdit" @suggest="acceptPriceSuggestion" @update:rule="priceDraft = $event" />
                <p class="muted">运营填写上游参考价和加价比例。平台售价为参考价 ×（1 + 加价比例），渠道同步不会修改配置。</p>
              </div>
            </section>
        </section>
          </a-tab-pane>
           <a-tab-pane v-if="aicost" key="mapping" tab="渠道映射">
            <section class="operations-section" aria-label="AICost 渠道映射">
              <p id="model-channel-mapping-help" class="muted">仅转换转发字段和回执格式，不改变平台参数、售价或上架状态。不需要连通测试即可上架。</p>
              <a-form-item label="渠道映射 JSON" html-for="model-channel-mapping" :validate-status="mappingValid ? undefined : 'error'">
                <a-textarea id="model-channel-mapping" v-model:value="mappingText" :rows="8" :disabled="draftBusy || !canEdit"
                  aria-describedby="model-channel-mapping-help" :aria-invalid="!mappingValid" spellcheck="false" />
              </a-form-item>
              <a-collapse ghost>
                <a-collapse-panel key="mapping-keys" header="映射字段说明">
                  <p><code>version</code> 固定为 1。<code>request_fields</code> 将平台字段映射到上游字段；<code>submit_fields</code> 和 <code>task_fields</code> 将平台回执字段映射到上游 JSON 指针（如 <code>/data/status</code>）。</p>
                  <p><code>submit_path</code> 和 <code>task_path</code> 使用相对路径，查询路径以 <code>/{id}</code> 结尾；<code>statuses</code> 将上游状态映射为 <code>queued</code>、<code>processing</code>、<code>succeeded</code> 或 <code>failed</code>。</p>
                </a-collapse-panel>
              </a-collapse>
            </section>
           </a-tab-pane>
           <a-tab-pane v-else key="test" tab="配置测试" force-render>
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
.operations-section[aria-label="AICost 渠道映射"] { overflow-wrap:anywhere }
.operations-section[aria-label="AICost 渠道映射"] :deep(.ant-form-item) { margin:0 }
.operations-section-nav { padding:8px 20px; border-bottom:1px solid var(--pro-line) }
.operations-capability-editor { height:auto }
.operations-capability-editor :deep(.editor-scroll) { overflow:visible; scrollbar-gutter:auto; overscroll-behavior:auto }
.operations-section .description-pane { height:auto; overflow:visible; padding:0 }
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
.xiaoxiao-pricing > .markup-item { margin-block-end:0 }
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
