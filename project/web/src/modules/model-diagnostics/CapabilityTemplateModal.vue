<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import type { ApiClient } from '../../api/client'
import type { CapabilityField, CapabilityInput, CapabilityRule, CapabilityTemplate, ModelCapability } from '../../api/model-templates'
import CapabilityFields from '../../components/capabilities/CapabilityFields.vue'

const props = defineProps<{ api: Pick<ApiClient, 'capabilityDraft' | 'capabilityPresets' | 'saveCapabilityDraft' | 'validateCapabilityDraft'>; modelId: string }>()
const emit = defineEmits<{ close: [] }>()
const template = ref<CapabilityTemplate>({ schema_version: 1, model_id: props.modelId, capabilities: [] })
const version = ref(0), selected = ref(''), busy = ref(false), error = ref(''), success = ref(''), activeTab = ref('edit')
const presets = ref<ModelCapability[]>([])
const loaded = ref(false)
const previewValues = ref<Record<string, unknown>>({})
const previewFiles = ref<Record<string, File[]>>({})
const newField = ref('resolution'), newInput = ref('images')
const typeLabels: Record<string, string> = { text: '文本', enum: '选项', integer: '整数', number: '数值', boolean: '开关' }
const parameterOptions = [
  ['prompt', '提示词', 'text'], ['duration_seconds', '时长（秒）', 'integer'],
  ['resolution', '分辨率', 'enum'], ['aspect_ratio', '比例', 'enum'], ['size', '尺寸', 'enum'],
  ['count', '生成数量', 'integer'], ['quality', '质量', 'enum'], ['output_format', '输出格式', 'enum'], ['fps', '帧率', 'integer'],
] as const
const inputLabels: Record<string, string> = { images: '参考图片', videos: '参考视频', audios: '参考音频', start_frame: '首帧', end_frame: '尾帧' }
const current = computed(() => template.value.capabilities.find(c => c.id === selected.value))
const route = computed(() => {
  const c = current.value
  if (!c) return ''
  if (c.adapter === 'gemini_image') return '/v1beta/models/' + encodeURIComponent(props.modelId) + ':generateContent'
  if (c.adapter === 'aicost_video') return '/v1/videos'
  return c.id === 'image_edit' ? '/v1/images/edits' : '/v1/images/generations'
})
const fieldOptions = computed(() => [...(current.value?.parameters ?? []), ...(current.value?.inputs ?? [])].map(x => ({ value: x.name, label: x.label })))
const numeric = (field: CapabilityField) => field.type === 'number' || field.type === 'integer'
async function run(action: () => Promise<void>) {
  if (busy.value) return
  busy.value = true; error.value = ''; success.value = ''
  try { await action() } catch (e) { error.value = e instanceof Error ? e.message : '操作失败' }
  finally { busy.value = false }
}
onMounted(() => run(async () => {
  const [initial, choices] = await Promise.all([props.api.capabilityDraft(props.modelId), props.api.capabilityPresets()])
  template.value = initial.template; version.value = initial.version; presets.value = choices.items
  selected.value = initial.template.capabilities[0]?.id ?? ''
  loaded.value = true
}))
function add(id: string) {
  const preset = presets.value.find(p => p.id === id)
  if (!preset || template.value.capabilities.some(c => c.id === id)) return
  template.value.capabilities.push(JSON.parse(JSON.stringify(preset))); selected.value = id
}
function removeCapability() {
  template.value.capabilities = template.value.capabilities.filter(c => c.id !== selected.value)
  selected.value = template.value.capabilities[0]?.id ?? ''
}
function addParameter() {
  const c = current.value, preset = parameterOptions.find(x => x[0] === newField.value)
  if (!c || !preset || c.parameters.some(x => x.name === preset[0])) return
  c.parameters.push({ name: preset[0], label: preset[1], type: preset[2], required: false, ...(preset[2] === 'enum' ? { options: [] } : {}) })
}
function changeType(field: CapabilityField) {
  delete field.default; delete field.minimum; delete field.maximum; delete field.step; delete field.allowed_values
  field.options = field.type === 'enum' ? [] : undefined
}
function numericChoices(field: CapabilityField, text: string) {
  const values = text.split(/[,，]/).map(value => value.trim()).filter(Boolean).map(Number)
  if (values.some(value => !Number.isFinite(value))) { error.value = '数值选项请用逗号分隔有效数字'; return }
  field.allowed_values = values.length ? values : undefined
}
function ruleTypeChanged(rule: CapabilityRule) {
  if (rule.type === 'allowed_pairs') rule.pairs = []
  else delete rule.pairs
}
function optionsFor(name: string) { return current.value?.parameters.find(f => f.name === name)?.options?.map(value => ({ value, label:value })) ?? [] }
function addInput() {
  const c = current.value, name = newInput.value
  if (!c || c.inputs.some(x => x.name === name)) return
  const value: CapabilityInput = { name, label: inputLabels[name], required: false, max_count: 1, max_bytes: 8 * 1024 * 1024,
    mime_types: name === 'videos' ? ['video/mp4'] : name === 'audios' ? ['audio/mpeg'] : ['image/png', 'image/jpeg'] }
  c.inputs.push(value)
}
function preview() {
  previewValues.value = {}; previewFiles.value = {}
  for (const f of current.value?.parameters ?? []) if (f.default !== undefined) previewValues.value[f.name] = f.default
  activeTab.value = 'preview'
}
function setValue(name: string, value: unknown) {
  if (value === undefined || value === null) delete previewValues.value[name]
  else previewValues.value[name] = value
}
async function save() {
  await run(async () => {
    const saved = await props.api.saveCapabilityDraft(props.modelId, version.value, template.value)
    template.value = saved.template; version.value = saved.version
    success.value = '已保存草稿版本 ' + saved.version + '，尚未应用到客户端或实际调用。'
  })
}
async function validatePreview() {
  await run(async () => {
    const c = current.value
    if (!c) return
    const result = await props.api.validateCapabilityDraft(props.modelId, template.value, {
      capability: c.id, parameters: previewValues.value,
      files: Object.entries(previewFiles.value).flatMap(([field, files]) => files.map(f => ({ field, mime: f.type, bytes: f.size }))),
    })
    success.value = '参数与文件信息校验通过。对应 POST ' + result.route.path + '。未发送文件内容或付费请求。'
  })
}
function fileTypes(name: string) {
  return name === 'videos' ? ['video/mp4', 'video/quicktime', 'video/webm'] : name === 'audios' ? ['audio/mpeg', 'audio/wav', 'audio/mp4', 'audio/ogg'] : ['image/png', 'image/jpeg', 'image/webp']
}
</script>
<template>
  <a-modal :open="true" title="模型能力配置" width="min(1120px, 96vw)" :footer="null" :mask-closable="!busy" :closable="!busy" @cancel="emit('close')">
    <p><strong>{{ modelId }}</strong> <a-tag>草稿版本 {{ version }}</a-tag></p>
    <a-alert type="info" show-icon message="当前保存为配置草稿。模板初始值需要按型号核对；发布及正式生成接入将在下一步完成。" style="margin-bottom:16px" />
    <a-alert v-if="error" type="error" show-icon :message="error" style="margin-bottom:16px" />
    <a-alert v-if="success" type="success" show-icon :message="success" style="margin-bottom:16px" />
    <a-space wrap style="margin-bottom:16px">
      <a-dropdown :disabled="busy || !presets.length">
        <a-button>添加能力</a-button>
        <template #overlay><a-menu @click="({ key }: { key: string | number }) => add(String(key))"><a-menu-item v-for="preset in presets" :key="preset.id" :disabled="template.capabilities.some(c => c.id === preset.id)">{{ preset.label }}</a-menu-item></a-menu></template>
      </a-dropdown>
      <a-select v-model:value="selected" :disabled="busy" style="min-width:160px" :options="template.capabilities.map(c => ({ value: c.id, label: c.label }))" @change="activeTab = 'edit'" />
      <a-button v-if="current" :disabled="busy" @click="preview">预览选项表单</a-button>
      <a-button type="primary" :loading="busy" :disabled="!loaded" @click="save">保存草稿</a-button>
    </a-space>
    <a-empty v-if="!current" description="添加此模型支持的能力，再配置参数与素材要求" />
    <a-tabs v-else v-model:active-key="activeTab">
      <a-tab-pane key="edit" tab="能力与参数">
        <a-form layout="vertical" :disabled="busy">
          <a-space wrap align="end">
            <a-form-item label="能力名称"><a-input v-model:value="current.label" /></a-form-item>
            <a-form-item label="请求适配器">
              <a-select v-model:value="current.adapter" style="width:180px" :options="current.id.startsWith('image_') ? [{ value:'openai_image', label:'OpenAI 图片' },{ value:'gemini_image', label:'Gemini 图片' }] : [{ value:'aicost_video', label:'AICost 视频' }]" />
            </a-form-item>
            <a-form-item label="对应接口"><span>{{ route }}</span></a-form-item>
            <a-form-item><a-button danger @click="removeCapability">移除此能力</a-button></a-form-item>
          </a-space>
          <a-divider orientation="left">生成参数</a-divider>
          <div v-for="(field, index) in current.parameters" :key="field.name" class="template-row">
            <a-space wrap align="start">
              <a-form-item :label="field.name"><a-input v-model:value="field.label" placeholder="显示名称" style="width:130px" /></a-form-item>
              <a-form-item label="类型"><a-select v-model:value="field.type" style="width:110px" :options="Object.entries(typeLabels).map(([value,label]) => ({ value,label }))" @change="changeType(field)" /></a-form-item>
              <a-form-item label="必填"><a-switch v-model:checked="field.required" /></a-form-item>
              <template v-if="numeric(field)">
                <a-form-item label="最小值"><a-input-number v-model:value="field.minimum" style="width:95px" /></a-form-item>
                <a-form-item label="最大值"><a-input-number v-model:value="field.maximum" style="width:95px" /></a-form-item>
                <a-form-item label="步长"><a-input-number v-model:value="field.step" :min="0.001" style="width:95px" /></a-form-item>
                <a-form-item label="指定数值（可选）"><a-input :value="field.allowed_values?.join(',')" placeholder="例如 5,10,15" style="width:160px" @update:value="(value: string) => numericChoices(field, value)" /></a-form-item>
              </template>
              <a-form-item v-if="field.type === 'enum'" label="允许值"><a-select v-model:value="field.options" mode="tags" :token-separators="[',','，']" placeholder="输入选项后回车" style="min-width:240px" /></a-form-item>
              <a-form-item label="默认值">
                <a-select v-if="field.type === 'enum'" v-model:value="field.default" allow-clear style="min-width:100px" :options="field.options?.map(value => ({ value, label:value }))" />
                <a-input-number v-else-if="numeric(field)" :value="field.default as number | undefined" style="width:95px" @change="(value: number | string | null) => field.default = value === null ? undefined : Number(value)" />
                <a-select v-else-if="field.type === 'boolean'" :value="field.default === undefined ? undefined : String(field.default)" allow-clear style="width:95px" :options="[{ value:'true', label:'开启' },{ value:'false', label:'关闭' }]" @change="(value: string | undefined) => field.default = value === undefined ? undefined : value === 'true'" />
                <a-input v-else :value="field.default as string | undefined" style="width:130px" @update:value="(value: string) => field.default = value" />
              </a-form-item>
              <a-button type="text" @click="delete field.default">清除默认值</a-button>
              <a-button type="text" danger @click="current.parameters.splice(index, 1)">删除</a-button>
            </a-space>
          </div>
          <a-space><a-select v-model:value="newField" style="width:160px" :options="parameterOptions.filter(p => !current?.parameters.some(f => f.name === p[0])).map(p => ({ value:p[0], label:p[1] }))" /><a-button @click="addParameter">添加参数</a-button></a-space>
          <a-divider orientation="left">本地素材</a-divider>
          <div v-for="(input, index) in current.inputs" :key="input.name" class="template-row">
            <a-space wrap align="start">
              <a-form-item :label="input.name"><a-input v-model:value="input.label" style="width:120px" /></a-form-item>
              <a-form-item label="必填"><a-switch v-model:checked="input.required" /></a-form-item>
              <a-form-item label="最多数量"><a-input-number v-model:value="input.max_count" :min="1" :max="100" :precision="0" style="width:90px" /></a-form-item>
              <a-form-item label="单文件上限（MiB）"><a-input-number :value="input.max_bytes / 1024 / 1024" :min="0.01" :max="1024" @change="(value: number | string | null) => input.max_bytes = Math.round(Number(value) * 1024 * 1024)" /></a-form-item>
              <a-form-item label="文件格式"><a-select v-model:value="input.mime_types" mode="multiple" style="min-width:220px" :options="fileTypes(input.name).map(value => ({ value, label:value }))" /></a-form-item>
              <a-button type="text" danger @click="current.inputs.splice(index, 1)">删除</a-button>
            </a-space>
          </div>
          <a-space><a-select v-model:value="newInput" style="width:160px" :options="Object.entries(inputLabels).filter(([name]) => !current?.inputs.some(i => i.name === name)).map(([value,label]) => ({ value,label }))" /><a-button @click="addInput">添加素材类型</a-button></a-space>
          <a-divider orientation="left">组合规则</a-divider>
          <a-space v-for="(rule, index) in current.rules" :key="index" wrap style="display:flex;margin-bottom:12px">
            <a-select v-model:value="rule.fields[0]" :options="fieldOptions" style="width:150px" placeholder="字段" />
            <a-select v-model:value="rule.type" style="width:170px" :options="[{ value:'requires',label:'需要同时提供' },{ value:'exclusive',label:'不能同时提供' },{ value:'allowed_pairs',label:'仅允许以下组合' }]" @change="ruleTypeChanged(rule)" />
            <a-select v-model:value="rule.fields[1]" :options="fieldOptions" style="width:150px" placeholder="字段" />
            <a-button danger type="text" @click="current.rules.splice(index, 1)">删除规则</a-button>
            <template v-if="rule.type === 'allowed_pairs'">
              <a-space v-for="(pair, pairIndex) in rule.pairs" :key="pairIndex">
                <a-select v-model:value="pair[0]" :options="optionsFor(rule.fields[0])" style="width:140px" />
                <a-select v-model:value="pair[1]" :options="optionsFor(rule.fields[1])" style="width:140px" />
                <a-button type="text" danger @click="rule.pairs?.splice(pairIndex, 1)">移除组合</a-button>
              </a-space>
              <a-button @click="(rule.pairs ??= []).push(['',''])">添加允许组合</a-button>
            </template>
          </a-space>
          <a-button @click="current.rules.push({ type:'requires', fields:['',''] })">添加组合规则</a-button>
        </a-form>
      </a-tab-pane>
      <a-tab-pane key="preview" tab="选项预览">
        <CapabilityFields :key="selected" :capability="current" :values="previewValues" :disabled="busy" @value="setValue" @files="(name, files) => previewFiles[name] = files" />
        <a-button type="primary" :loading="busy" @click="validatePreview">校验参数与文件信息</a-button>
        <p class="muted">此预览仅发送文件类型、大小和数量进行校验，文件内容不会上传，也不会发起生成。</p>
      </a-tab-pane>
    </a-tabs>
  </a-modal>
</template>
<style scoped>
.template-row { border-bottom:1px solid #edf0f0; margin-bottom:12px; padding-top:8px }
.template-row :deep(.ant-form-item) { margin-bottom:12px }
</style>
