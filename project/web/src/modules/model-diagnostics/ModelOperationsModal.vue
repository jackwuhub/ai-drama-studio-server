<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { AICOST_PRIMARY_SCOPE } from '../../api/types'
import type { UpstreamChannel, UpstreamModelType, UpstreamOffering } from '../../api/types'
import type { CapabilitySaveStatus, CapabilityTemplate, CreateOperatorModelResult, NewOperatorModelSelection, OperatorModelConfiguration } from '../../api/model-templates'
import ModelIcon from '../../components/ModelIcon.vue'
import { formatBusinessNumber, formatBusinessPercent, formatPriceEstimate } from '../../shared/business-number'
import type { WorkspaceState } from '../../workspace/use-workspace'
import CapabilityTemplateModal from './CapabilityTemplateModal.vue'
import OperatorModelTestModal from './OperatorModelTestModal.vue'
import { currentModelPriceEstimate, displayPriceRate, newModelPriceEstimate, priceFieldLabels, priceFields, validMarkup } from './pricing'

const props = defineProps<{ state: WorkspaceState; modelId: string; modelType: UpstreamModelType; snapshotId?: string; importModelId?: string; icon?: unknown;
  blocker: string; offering?: UpstreamOffering; upstreamDescription?: string; preferredMode?: 'text_to_image' | 'image_to_image';
  newModel?: NewOperatorModelSelection; initialTab?: 'configuration' | 'price' }>()
const emit = defineEmits<{ close: []; configurationSaved: [status: CapabilitySaveStatus]; publicDescriptionSaved: [id: string, description: string]; created: [result: CreateOperatorModelResult] }>()
const editor = ref<InstanceType<typeof CapabilityTemplateModal>>()
const draftBusy = ref(false)
const activeTab = ref<'configuration' | 'price' | 'description'>(props.initialTab ?? 'configuration')
const testTemplate = ref<CapabilityTemplate>()
const publicDescriptionInput = ref('')
const savedDescription = ref('')
const current = ref<OperatorModelConfiguration>()
const markupInput = ref('')
const priceUnitLabels = { request: '按次', image: '按张', second: '按秒', token: '按 Token', tiered: '按实际用量 / 账单核对' }
const channels = ref<UpstreamChannel[]>([])
const modelName = computed(() => props.newModel?.displayName?.trim() || props.offering?.display_name?.trim() || props.offering?.model_id || props.importModelId || props.modelId)
const channelName = computed(() => {
  if (props.newModel) return props.newModel.channel.name || props.newModel.channel.id
  const scope = props.offering?.credential_scope
  if (!scope) return props.offering ? '未记录' : '未绑定'
  if (scope === AICOST_PRIMARY_SCOPE) return 'AICost 主渠道'
  return channels.value.find(channel => channel.credential_scope === scope)?.name || scope.replace(/^channel:/, '')
})
onMounted(async () => {
  if (props.newModel) {
    if (!markupInput.value && !props.newModel.existingOffering && props.newModel.catalogModel?.billing_unit) {
      try {
        const defaults = await props.state.api.upstreamMarkup()
        if (!markupInput.value) markupInput.value = defaults.markup_percent
      } catch { /* Keep the explicit markup field available. */ }
    }
    return
  }
  try { channels.value = (await props.state.api.upstreamChannels()).items }
  catch { /* Keep the bound channel identifier visible if names cannot load. */ }
})
const descriptionLength = computed(() => Array.from(publicDescriptionInput.value.trim()).length)
const descriptionChange = computed(() => publicDescriptionInput.value.trim() !== savedDescription.value ? publicDescriptionInput.value.trim() : undefined)
const testBlocker = computed(() => props.blocker || (!props.newModel && !props.offering ? '请先选择模型和渠道。' : !editor.value?.canTest ? '请先检查当前配置并启用至少一项能力。' : ''))
const supportsMarkup = computed(() => props.newModel ? !props.newModel.existingOffering && !!props.newModel.catalogModel?.billing_unit : current.value?.supports_markup_edit === true)
const priceUnit = computed(() => current.value?.billing_unit ?? current.value?.pricing_rule?.unit ?? props.newModel?.catalogModel?.billing_unit)
const priceRows = computed(() => {
  const rule = current.value?.pricing_rule
  return rule ? priceFields[rule.unit].flatMap(field => rule[field] === undefined ? [] : [{ field, value: rule[field] }]) : []
})
const priceEstimate = computed(() => {
  if (props.newModel && !props.newModel.existingOffering) return newModelPriceEstimate(props.newModel, markupInput.value.trim())
  return current.value ? currentModelPriceEstimate(current.value, markupInput.value.trim(), props.offering) : []
})
const markupValid = computed(() => !supportsMarkup.value || (!!props.newModel && !markupInput.value.trim()) || validMarkup(markupInput.value.trim()))
const canEdit = computed(() => !!props.newModel || !!current.value && (current.value.revision > 0 || !!current.value.legacy_price_version_id))
const readOnlyReason = computed(() => current.value && !canEdit.value ? '此历史模型没有可编辑的当前配置，不能在此处改写。' : '')
const saveBlocked = computed(() => !canEdit.value || !markupValid.value || descriptionLength.value > 1000)
watch(() => props.offering?.offering_id, () => {
  if (props.newModel || current.value) return
  savedDescription.value = props.offering?.public_description ?? ''
  publicDescriptionInput.value = savedDescription.value
}, { immediate: true })
function applyConfiguration(configuration: OperatorModelConfiguration) {
  current.value = configuration
  markupInput.value = configuration.markup_percent ?? ''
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
  const saved = await props.state.api.saveModelConfiguration(configuration.offering_id || props.modelId, {
    expected_revision: configuration.revision, expected_status: configuration.status,
    ...(configuration.config_token ? { expected_config_token: configuration.config_token } : {}),
    legacy_price_version_id: configuration.legacy_price_version_id, template,
    markup_percent: configuration.supports_markup_edit && markup !== configuration.markup_percent ? markup : undefined,
    public_description: descriptionChange.value,
  })
  applyConfiguration(saved)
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
  return props.state.api.createModelConfiguration({ model_id: modelId, request_protocol: requestProtocol,
    snapshot_id: snapshotId, template, public_description: descriptionChange.value,
    ...(existingOffering ? { expected_revision: current.value?.revision, expected_config_token: current.value?.config_token ?? current.value?.legacy_price_version_id,
      ...(removed?.length ? { removed_request_protocols: removed } : {}) }
      : { markup_percent: markupInput.value.trim() || undefined }) }, channel.id)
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
          <ModelIcon :model-id="offering?.model_id || modelId" :upstream="newModel?.icon ?? icon" />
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
              :create-configuration="newModel ? createConfiguration : undefined" :initial-protocol="newModel?.requestProtocol" :save-blocked="saveBlocked"
              @busy="draftBusy = $event" @saved="configurationSaved" @created="emit('created', $event)" />
          </a-tab-pane>
          <a-tab-pane key="price" tab="平台售价">
            <section class="description-pane" aria-label="平台售价">
              <div class="model-copy">
                <p v-if="newModel" class="muted">{{ newModel.existingOffering ? '重新配置接口不会改变已保存的售价或加价。' : '使用可核实的目录参考价。缺少有效报价时仍可保存未上架配置。' }}</p>
                <p v-else-if="!current" class="muted">等待读取当前报价。</p>
                <dl v-if="priceUnit || priceRows.length" class="price-facts">
                  <div v-if="priceUnit"><dt>计费方式</dt><dd>{{ priceUnitLabels[priceUnit] }}</dd></div>
                    <div v-for="row in priceRows" :key="row.field"><dt>{{ current?.legacy_price_conversion ? '旧换算 · ' : current?.legacy_price_version_id ? '待保存 · ' : newModel ? '' : '已保存 · ' }}{{ priceFieldLabels[row.field] }}（积分）</dt><dd>{{ formatBusinessNumber(displayPriceRate(row.field, row.value)) }}</dd></div>
                 </dl>
                 <p v-if="current?.legacy_price_conversion" class="muted">此版本仍用旧换算。保存时按 1 元 = 1 积分重算，不改历史任务。</p>
                <label v-if="supportsMarkup" for="model-price-markup">加价百分比</label>
                <a-input v-if="supportsMarkup" id="model-price-markup" v-model:value="markupInput" inputmode="decimal" suffix="%" :disabled="draftBusy"
                  :status="markupValid ? undefined : 'error'" aria-describedby="model-price-markup-help" />
                <p v-if="supportsMarkup" id="model-price-markup-help" :class="markupValid ? 'muted' : 'inline-warning'">
                  {{ markupValid ? '与模型能力和下游说明一起保存。已保存的价源不会因调整加价而替换。' : '请输入有效的非负加价百分比。' }}
                </p>
                  <p v-else-if="current" class="muted">{{ current.markup_percent != null ? `当前加价 ${formatBusinessPercent(current.markup_percent)}；` : '' }}当前价源不支持修改加价。</p>
                <table v-if="priceEstimate.length" class="price-estimate">
                  <caption>参考估算（AiCost 标注的 $ 按人民币元计，1 元 = 1 积分，不换汇；不代表实际结算）</caption>
                  <thead><tr><th scope="col">计费维度</th><th scope="col">上游参考成本（元）</th><th scope="col">新平台预估（积分）</th></tr></thead>
                  <tbody><tr v-for="row in priceEstimate" :key="row.field">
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
                <p class="upstream-copy" :class="{ muted: !(newModel?.upstreamDescription || upstreamDescription) }">{{ newModel?.upstreamDescription || upstreamDescription || '上游未提供说明' }}</p>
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
          <div class="save-status" aria-live="polite">
            <span v-if="activeTab !== 'configuration' && editor?.error" class="inline-warning">{{ editor.error }}</span>
            <span v-else-if="readOnlyReason">{{ readOnlyReason }}</span>
            <span v-else-if="!markupValid" class="inline-warning">请检查「平台售价」中的加价百分比。</span>
            <span v-else-if="descriptionLength > 1000" class="inline-warning">下游说明不能超过 1000 字。</span>
            <span v-else-if="activeTab !== 'configuration' && editor?.success">{{ editor.success }}</span>
          </div>
          <a-button :disabled="draftBusy" @click="close">关闭</a-button>
          <a-button type="primary" :loading="draftBusy" :disabled="!editor?.canSave || saveBlocked" @click="editor?.save()">保存配置</a-button>
        </footer>
      </div>
    </a-config-provider>
  </a-modal>
  <a-modal v-if="testTemplate" open centered title="连通性测试" width="min(980px, calc(100vw - 24px))" :footer="null" :mask-closable="false" @cancel="testTemplate = undefined">
    <OperatorModelTestModal :state="state" :model-id="testTemplate.model_id" :legacy-model-id="offering?.public_model_id" :blocker="blocker" :preferred-mode="preferredMode" :candidate-channel="newModel?.channel.id"
      :editing-template="testTemplate" current-only />
  </a-modal>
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
.upstream-copy { white-space:pre-wrap; overflow-wrap:anywhere }
.price-facts { display:flex; flex-wrap:wrap; gap:8px 20px; margin:0 }
.price-facts div { min-width:100px }
.price-facts dt { color:var(--pro-muted) }
.price-facts dd { margin:0; overflow-wrap:anywhere }
.price-estimate { border-collapse:collapse; text-align:start; overflow-wrap:anywhere }
.price-estimate caption { color:var(--pro-muted); text-align:start; caption-side:top }
.price-estimate :is(th,td) { padding:4px; border-bottom:1px solid var(--pro-line); text-align:start }
.operations-footer { display:flex; align-items:center; justify-content:flex-end; gap:8px; border-top:1px solid var(--pro-line); padding:10px 20px }
.save-status { margin-inline-end:auto; overflow-wrap:anywhere }
@media (max-width:680px) { .operations-identity, .operations-tabs :deep(.ant-tabs-nav), .description-pane, .operations-footer { padding-inline:12px } }
</style>
