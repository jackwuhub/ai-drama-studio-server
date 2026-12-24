import type { CapabilityTemplate, ModelCapability } from '../../api/model-templates'
import type { OperatorConfiguredTestMode, OperatorModelTest, OperatorModelTestMode } from '../../api/types'
import { withoutTextImageFields } from './text-model-fields.ts'

export const configuredModeLabels: Record<OperatorConfiguredTestMode, string> = {
  text_chat: '文字生成 · Chat', text_responses: '文字生成 · Responses', text_claude: '文字生成 · Claude', text_gemini: '文字生成 · Gemini',
  image_generation: '文生图', image_edit: '图生图', video_generation: '视频生成',
  video_image_to_video: '图生视频', video_to_video: '视频编辑', video_upscale: '视频超分',
}

export const modeLabels: Record<OperatorModelTestMode, string> = {
  ...configuredModeLabels,
  text: '文字生成', text_to_image: '文生图', image_to_image: '图生图',
  text_to_video: '文生视频', image_to_video: '图生视频',
}

export const statusLabels: Record<OperatorModelTest['status'], string> = {
  submitting: '正在提交上游', running: '上游处理中', reconciling: '正在确认结果',
  succeeded: '生成成功', failed: '生成失败', submit_unknown: '上游是否接收尚不明确',
  observation_pending: '上游已接收，结果待确认',
}

const mediaStageLabels = { submitting: '正在提交上游', queued: '上游排队中', generating: '上游生成中', fetching_result: '正在读取并校验上游结果' }

export function operatorTestProgress(attemptMode: OperatorModelTestMode, test: OperatorModelTest | null, busy: boolean) {
  if (!test) return { label: busy ? '正在提交测试请求' : '尚未确认测试请求', percent: undefined }
  const media = testMediaType(attemptMode) !== null
  const label = media && test.status === 'running' && test.media_stage && Object.hasOwn(mediaStageLabels, test.media_stage)
    ? mediaStageLabels[test.media_stage] : statusLabels[test.status]
  const percent = test.progress_percent
  return { label, percent: media && test.status === 'running' && (test.media_stage === 'queued' || test.media_stage === 'generating') &&
    typeof percent === 'number' && Number.isFinite(percent) && percent >= 0 && percent <= 100 ? percent : undefined }
}

const diagnosticLabels: Record<string, string> = {
  TEST_PLAN_UNAVAILABLE: '本次测试计划不可用。', SOURCE_HOSTING_FAILED: '测试素材未能上传至临时托管。',
  SUBMIT_HTTP_ERROR: '上游接口返回异常 HTTP 状态。', SUBMIT_TIMEOUT: '等待上游提交响应超时。',
  SUBMIT_TRANSPORT_ERROR: '连接上游或读取响应时发生网络错误。', SUBMIT_RESPONSE_INVALID: '上游未返回可识别的提交回执。',
  CHANNEL_CREDENTIAL_UNAVAILABLE: '当前渠道凭据不可用。', UPSTREAM_INPUT_INVALID: '请求参数或素材不符合上游接口要求。',
  PROTOCOL_CONVERSION_UNAVAILABLE: '当前渠道不支持此协议转换。', TEXT_RESPONSE_INCOMPLETE: '上游文本响应不完整或未通过校验。',
  UPSTREAM_TASK_FAILED: '上游返回了生成失败状态。', IMAGE_FORMAT_MISMATCH: '图片格式与请求不一致。',
  IMAGE_RESULT_UNVERIFIED: '未能获取或校验上游图片。', VIDEO_RESULT_INVALID: '视频文件未通过内容校验。',
  STATUS_QUERY_FAILED: '最后一次状态查询未成功。', RESULT_READ_FAILED: '未能读取上游成品。',
  OBSERVATION_TIMEOUT: '在等待期限内未确认生成结果。', OBSERVATION_INTERRUPTED: '服务停止了对原请求的查询。',
  ORIGINAL_CHANNEL_UNAVAILABLE: '原渠道连接不可用。', RESULT_STORAGE_FAILED: '未能保存已校验的成品。',
}

const upstreamCodeLabels: Record<string, string> = {
  content_policy_violation: '触发上游内容审核', content_filter: '触发上游内容审核', invalid_request_error: '请求不符合上游要求',
  invalid_parameter: '上游不接受某个请求参数', model_not_found: '渠道未找到请求的模型', insufficient_quota: '上游额度不足',
  rate_limit_exceeded: '触发上游限流', server_error: '上游服务内部错误',
}

export function operatorTestIssue(test: OperatorModelTest | null) {
  if (!test || !['failed', 'submit_unknown', 'observation_pending'].includes(test.status)) return null
  const diagnostic = test.skill_applied ? undefined : test.diagnostic
  const reason = diagnostic && Object.hasOwn(diagnosticLabels, diagnostic.code) ? `${diagnosticLabels[diagnostic.code]}（${diagnostic.code}）` : ''
  const status = diagnostic?.upstream_http_status
  const http = status !== undefined && Number.isInteger(status) && status >= 100 && status <= 599 ? `上游 HTTP ${status}` : ''
  const code = diagnostic?.upstream_code
  const provider = code && Object.hasOwn(upstreamCodeLabels, code) ? `${upstreamCodeLabels[code]}（${code}）` : ''
  return {
    type: test.status === 'failed' ? 'error' as const : 'warning' as const,
    message: (!test.skill_applied && test.message) || statusLabels[test.status],
    description: [provider, reason, http, test.status === 'observation_pending' ? '返回表单不会重新发送旧请求；另行提交新测试可能计费。' : ''].filter(Boolean).join(' · '),
  }
}

export function pollOperatorTest(test: OperatorModelTest) {
  if (test.status === 'observation_pending') return false // The bounded server-side watcher has stopped.
  return !['succeeded', 'failed', 'submit_unknown'].includes(test.status) || test.billing.status === 'pending'
}

export function canStartAnotherTest(test: OperatorModelTest | null) {
  return !!test && !pollOperatorTest(test)
}

export function testMediaType(mode: OperatorModelTestMode) {
  if (mode === 'text' || mode.startsWith('text_') && Object.hasOwn(configuredModeLabels, mode)) return null
  return mode.startsWith('image_') && mode !== 'image_to_video' || mode === 'text_to_image' ? 'image' : 'video'
}

export function testInputIssue(capability: ModelCapability, values: Record<string, unknown>, files: Readonly<Record<string, readonly File[]>>) {
  for (const field of capability.parameters) {
    const value = values[field.name] ?? field.default
    if (field.required && (value === undefined || typeof value === 'string' && !value.trim())) return `请填写${field.label}。`
  }
  for (const input of capability.inputs) {
    const selected = files[input.name] ?? []
    if (input.required && selected.length === 0) return `请上传${input.label}。`
    if (selected.length > input.max_count || selected.some(file => !input.mime_types.includes(file.type) || file.size < 1 || file.size > input.max_bytes)) {
      return `${input.label}的文件数量、格式或大小不符合限制。`
    }
  }
  return ''
}

export function editingTestForms(template: CapabilityTemplate, preserveTextImages = false): ModelCapability[] {
  const explicitEdit = template.capabilities.some(c => c.id === 'image_edit')
  return template.capabilities.flatMap(c => {
    if (c.id !== 'image_generation') return [preserveTextImages ? c : withoutTextImageFields(c)]
    const forms: ModelCapability[] = []
    if (c.parameters.some(f => f.name === 'prompt') && !c.inputs.some(i => i.required)) forms.push({ ...c, inputs: [], label: '文生图',
      field_order: c.field_order?.filter(name => name !== 'images'), rules: c.rules.filter(rule => !rule.fields.includes('images')) })
    if (!explicitEdit && c.inputs.length) forms.push({ ...c, id: 'image_edit', label: '图生图', inputs: c.inputs.map((input, i) => i === 0 ? { ...input, required: true } : input) })
    return forms
  })
}

export interface OperatorTestAttempt { key: string; mode: OperatorModelTestMode; id?: string; priceVersionId?: string; templateVersion?: number; unsavedConfiguration?: true; stream?: boolean; skillApplied?: true }

export function readOperatorTestAttempt(storage: Pick<Storage, 'getItem'>, storageKey: string): OperatorTestAttempt | null {
  const raw = storage.getItem(storageKey)
  if (raw === null) return null
  const data = JSON.parse(raw) as Partial<OperatorTestAttempt> | null
  if (!data || typeof data.key !== 'string' || !data.key || !data.mode || !Object.hasOwn(modeLabels, data.mode) ||
      (data.id !== undefined && (typeof data.id !== 'string' || !data.id)) ||
      (data.templateVersion !== undefined && (!Number.isSafeInteger(data.templateVersion) || data.templateVersion < 1)) ||
      (data.unsavedConfiguration !== undefined && (data.unsavedConfiguration !== true || data.templateVersion !== undefined || data.priceVersionId !== undefined)) ||
      (data.stream !== undefined && (typeof data.stream !== 'boolean' || data.mode === 'text' || testMediaType(data.mode) !== null)) ||
      (data.skillApplied !== undefined && data.skillApplied !== true) ||
      (data.priceVersionId !== undefined && (typeof data.priceVersionId !== 'string' || !data.priceVersionId))) {
    throw new Error('无法读取原测试编号；为避免重复提交，本次不能发起新测试。')
  }
  return { key: data.key, mode: data.mode, ...(data.id ? { id: data.id } : {}), ...(data.priceVersionId ? { priceVersionId: data.priceVersionId } : {}),
    ...(data.templateVersion ? { templateVersion: data.templateVersion } : {}), ...(data.unsavedConfiguration ? { unsavedConfiguration: true } : {}),
    ...(data.stream !== undefined ? { stream: data.stream } : {}), ...(data.skillApplied ? { skillApplied: true } : {}) }
}
