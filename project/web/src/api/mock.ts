import type { Generation, GenerationListOptions, MediaGenerationInput, TextGenerationInput, Domain, AdminGenerationFilters, RechargeFilters, SkillCatalog, SkillRun, OperatorCode, KeySummary, AdminRecharge, Redemption, ReverseResult, UserRechargeResult, ModelReviewGap, ModelTestImport, PriceDraftInput, QuoteInput, QuoteParameters, UpstreamCatalog, UpstreamCatalogChanges, UpstreamOffering } from './types'
import type { AdminGeneration, AdminGenerationClose, AdminOverviewAiPressure, DraftModelProbePlan, DraftModelProbeResult, OperationLog, OperatorConfiguredTestMode, OperatorModelTest, OperatorModelTestOptions, OperatorModelTestRequest, OperatorModelTestSkillOptions } from './types'
import type { CapabilityDraft, CapabilitySaveStatus, CapabilitySuggestion, CapabilityTemplate, ModelCapability } from './model-templates'
import { randomUUID } from '../shared/uuid.ts'
import { BUSINESS_TIME_ZONE, businessFilterInstant } from '../shared/business-time.ts'
import type { Consumption, OverviewRange, PublicModel, Quote, SkillCatalogItem, SkillCatalogDetail, SkillCatalogUpdate, SkillCatalogUpload, SkillManualUpdate, UsageAlerts, UsageDetailFilter, UsageWindow, UserOverviewDay } from './types'
import { ApiClient, ApiError } from './client.ts'
import { mockActivationExport } from './mock-activation-export.ts'
import { mockUsageDetails, mockUsageReport } from './mock-usage.ts'
import { editingTestForms } from '../modules/model-diagnostics/operator-test.ts'
import { AICOST_PRIMARY_SCOPE, SKILL_CUSTOM_KINDS, SKILL_LABEL_LIMIT, SKILL_MARKDOWN_LIMIT, SKILL_PREVIEW_LIMIT, SKILL_RUN_PAGE_SIZE, SKILL_SUGGESTION_LIMIT, skillCustomStageOptions } from './types.ts'

const now = '2026-12-16T00:00:00Z'
const page = <T>(items: T[], next_cursor = '') => ({ items, next_cursor })
function generationPage<T extends { id: string; status: string; download_available?: boolean; result_state?: string }>(scope: T[], status: string, cursor: string, limit = 20, grouped = false) {
  const status_counts: Record<string, number> = {}
  for (const task of scope) status_counts[task.status] = (status_counts[task.status] ?? 0) + 1
  const matches = scope.filter(task => !status || (grouped && status === 'in_progress'
    ? !task.download_available && task.result_state !== 'expired' && ['reserved', 'submitting', 'queued', 'running', 'settlement_pending'].includes(task.status)
    : grouped && status === 'unfinished' ? ['failed', 'submit_unknown', 'expired'].includes(task.status) : task.status === status))
  const anchor = cursor ? matches.findIndex(task => task.id === cursor) : -1
  if (cursor && anchor < 0) throw new ApiError('任务分页游标无效', 422)
  const start = anchor + 1
  const items = matches.slice(start, start + limit)
  return { ...page(items, matches.length > start + items.length ? (items.at(-1)?.id ?? '') : ''), status_counts }
}
const zeroPoints = '0.000000'
const fixturePoints = { text: '0.250000', image: '1.000000', videoSecond: '0.500000' }
const fixtureVideoCount = { minimum: 1, maximum: 5 }
const browserFixtureModels = [
  {
    id: 'browser-fixture-text', name: '浏览器夹具 · 文字', capability: 'text',
    description: '模拟文字流；仅使用浏览器内的模拟积分。', parameters: { messages: {} },
    price: { unit: 'token', rule: '每次测试模拟扣除 0.25 积分', max_points: zeroPoints },
  },
  {
    id: 'browser-fixture-image-edit', name: '浏览器夹具 · 图片编辑', capability: 'image_edit',
    description: '需要参考图片；返回合成的 PNG 夹具，不发起真实调用。', parameters: {},
    price: { unit: 'request', rule: '1 模拟积分 / 次', max_points: fixturePoints.image },
  },
  {
    id: 'browser-fixture-video', name: '浏览器夹具 · 视频', capability: 'video_generation',
    description: '可选参考图片；返回合成的 MP4 夹具，不发起真实调用。', parameters: { count: fixtureVideoCount },
    price: { unit: 'second', rule: '0.5 模拟积分 / 秒', max_points: '2.500000' },
  },
] satisfies PublicModel[]

const skillPreviewUrl = '/api/v1/admin/skill-catalog/previews/art.mock_landscape'
const skillPreviewPng = 'iVBORw0KGgoAAAANSUhEUgAAAGAAAAA2CAIAAAC3LQuFAAABYUlEQVR42u3XMQrCQBAF0H8KwQOInWCv2Fjb23gMQTycl/IAFoKEBCebZObP7DLw68yfx5JssN4eM0KQBAmUQAmUQAmUQAmUQNXm/XoOk0CSjqIRWtXRMkLDOipGCZRACZRADQHtrrdvEkjS4RjVBNSjoTHVcQ8SdHyN/G/SozQcpqD/YpN0aG9u9e8GODQuTCrTQdbhGCkWAJnGmkm9ALx01I2MOmBzusgxoulmtIN1SeHJcNdZaGTdAe40s5k4HRBHp9yIWQNxaEqY+DUQUOefkUsNDMev9oduIhiZTpE3xW98z2WYUOdLl0ZYEyU07TGVr4lJOg1ITd1xPlB1UvO2UwCKz7RkLzWgsFIL19EHiiOlsoUhkCOTYn9zILKUem0ekDWTUWE2kIWUaU83IBUpQj0foPP9URhfHTZQuYssxeyM4C7DkA87anHxkkJ1LmQp1OvCkUIDLqZSaMnFQuoDLEnmlB3w1pcAAAAASUVORK5CYII='
const skillCatalogFixture: SkillCatalog = { categories: [
  { id: 'art', label: '美术风格', description: '决定画面的视觉表现。', items: [
    { id: 'art.mock_landscape', label: '插画风格（模拟）', suggestion: '希望用概括的轮廓与色块表现风景时使用。', preview_url: skillPreviewUrl, stages: [{ id: 'asset_prompt', label: '资产图提示词', available: true }] },
    { id: 'art.mock_realistic', label: '写实风格（模拟）', suggestion: '需要呈现真实材质、自然光影与空间细节时使用。', stages: [{ id: 'asset_prompt', label: '资产图提示词', available: false }] },
  ] },
  { id: 'era', label: '时代背景', description: '统一服装、建筑与道具的时代特征。', items: [
    { id: 'era.mock_modern', label: '现代（模拟）', suggestion: '故事发生于当代社会时使用。', stages: [{ id: 'asset_prompt', label: '资产图提示词', available: true }] },
  ] },
  { id: 'cinema', label: '镜头语言', description: '定义画面叙事与镜头处理。', items: [
    { id: 'cinema.mock_documentary', label: '纪实镜头（模拟）', suggestion: '需要自然、观察式的叙事视角时使用。', stages: [{ id: 'storyboard', label: '分镜', available: false }] },
  ] },
  { id: 'story', label: '故事题材', description: '定义创作的题材和叙事偏好。', items: [
    { id: 'story.mock_adventure', label: '奇遇冒险（模拟）', suggestion: '希望用探索和行动推进故事时使用。', stages: [{ id: 'outline', label: '故事大纲', available: true }] },
  ] },
  { id: 'video_profile', label: '视频配置', description: '针对视频阶段的提示词偏好。', items: [
    { id: 'video_profile.mock_dynamic', label: '动感镜头（模拟）', suggestion: '需要突出镜头运动时使用。', stages: [{ id: 'video_prompt', label: '视频提示词精修', available: false }] },
  ] },
  { id: 'workflow', label: '工作流手册', description: '查看各功能阶段是否配置了对应手册。', items: [
    { id: 'workflow.mock_storyboard', label: '分镜工作流（模拟）', suggestion: '把剧本拆分为连续镜头时参考该阶段。', stages: [{ id: 'storyboard', label: '分镜', available: true }] },
    { id: 'workflow.mock_video_prompt', label: '视频提示词精修（模拟）', suggestion: '需要补全镜头运动和时间安排时参考该阶段。', stages: [{ id: 'video_prompt', label: '视频提示词精修', available: false }] },
  ] },
] }
/** Deterministic in-memory responses used only for frontend development and acceptance. */
export function createMockApi(domain: Domain, { canRevealAdminKeys = true } = {}): ApiClient {
  const browserFlow = domain === 'user' && import.meta.env?.VITE_API_MODE === 'mock' && import.meta.env?.VITE_BROWSER_FLOW === '1'
  const customSkills = new Map<string, { kind: SkillCatalogUpload['kind']; item: SkillCatalogItem; markdown: string; preview?: Blob }>()
  const builtInSkillEdits = new Map<string, SkillCatalogItem>()
  const skillManualEdits = new Map<string, { markdown: string; version: string }>()
  function skillItemsOfKind(kind: SkillCatalogUpload['kind']) {
    const builtIn = skillCatalogFixture.categories.find(category => category.id === kind)?.items ?? []
    return [...builtIn.map(item => builtInSkillEdits.get(item.id) ?? item), ...[...customSkills.values()].filter(record => record.kind === kind).map(record => record.item)]
  }
  function skillManualContent(manual_key: string, markdown: string) {
    return { editable: true, manual_key, ...(skillManualEdits.get(manual_key) ?? { markdown, version: '1' }) }
  }
  function skillCatalogDetail(id: string): SkillCatalogDetail {
    const custom = customSkills.get(id)
    if (custom) return { items: [{ name: '上传的主手册.md', condition: '选择该选项并执行适用的文本阶段时使用。', available: true,
      ...skillManualContent(`${id}/main.md`, custom.markdown), shared: custom.item.stages.length > 1,
    }] }
    const item = skillCatalogFixture.categories.flatMap(category => category.items).find(item => item.id === id)
    if (!item) throw new ApiError('Skill 不存在', 404)
    return { items: item.stages.map(stage => ({ name: `${item.label} · ${stage.label}`, condition: stage.label, available: stage.available,
      ...(stage.available ? skillManualContent(`${id}/${stage.id}.md`, `# ${item.label}\n\n${item.suggestion}`) : {}),
    })) }
  }
  const demoUser = { id: 'demo-user', account: browserFlow ? 'browser_fixture' : 'demo_user', status: 'active', created_at: now }
  const demoAdmin = { id: 'demo-admin', account: 'demo_admin', status: 'active', created_at: now }
  const catalog: Pick<UpstreamCatalog, 'text' | 'image' | 'video'> = {
    text: [{
      model_id: 'demo-text', capability: 'text', billing_unit: 'token',
      channel_prices: [{ group: 'standard', group_ratio: '1', usd_rates: { per_1000_uncached_input: '0.004', per_1000_output: '0.012', per_1000_cache_read: '0.002', per_1000_cache_write: '0.004' } }],
      upstream_spec: { model_name: 'demo-text', model_type: 'language', quota_type: 0, model_ratio: 2, completion_ratio: 3, cache_ratio: 0.5, create_cache_ratio: 1, enable_groups: ['standard'], group_ratios: { standard: 1 } },
    }, {
      model_id: 'demo-tiered', capability: 'text', billing_unit: 'tiered',
      channel_prices: [{ group: 'standard', group_ratio: '1', usd_rates: {} }],
      upstream_spec: { model_name: 'demo-tiered', model_type: 'language', quota_type: 0, billing_mode: 'tiered_expr', billing_expr: 'p*0.5', enable_groups: ['standard'], group_ratios: { standard: 1 } },
    }],
    image: [{
      model_id: 'demo-image', capability: 'image_generation', billing_unit: 'request',
      advertised_modes: ['text_to_image', 'image_to_image'], configured_modes: ['text_to_image', 'image_to_image'],
      channel_prices: [{ group: 'backup', group_ratio: '2', usd_rates: { per_request: '1' } }, { group: 'standard', fixed_override: true, usd_rates: { per_request: '0.4' } }],
      upstream_spec: { model_name: 'demo-image', model_type: 'image', quota_type: 1, model_price: 0.5, supported_endpoint_types: ['image-generation', 'image-edit'], enable_groups: ['standard', 'backup'], group_ratios: { backup: 2 }, group_model_prices: { standard: 0.4 } },
    }, {
      model_id: 'gpt-image-2', capability: 'image_generation', billing_unit: 'request',
      advertised_modes: ['text_to_image'], configured_modes: ['text_to_image'],
      channel_prices: [{ group: 'standard', usd_rates: { per_request: '0.4' } }],
      upstream_spec: { model_name: 'gpt-image-2', model_type: 'image' },
    }],
    video: [{
      model_id: 'demo-video', capability: 'video_generation', billing_unit: 'second',
      channel_prices: [{ group: 'standard', group_ratio: '0.9', usd_rates: { per_second: '0.135' } }],
      upstream_spec: { model_name: 'demo-video', model_type: 'video', quota_type: 1, model_price: 0.15, video_billing_unit: 'second', enable_groups: ['standard'], group_ratios: { standard: 0.9 } },
    }],
  }
  let snapshotId = 'snapshot-demo'
  let upstreamMarkup = { markup_percent: '50', price_multiplier: '1.5' }
  const offerings: UpstreamOffering[] = [
    { source_snapshot_id: snapshotId, offering_id: '00000000-0000-4000-8000-000000000101', public_model_id: 'demo-text', model_id: 'demo-text', display_name: '示例文字模型', capability: 'text', status: 'draft', available: false, version: 2, group: 'standard', pricing_rule: { unit: 'token', per_1000_uncached_input: '0.01', per_1000_output: '0.02', per_1000_cache_read: '0.005', per_1000_cache_write: '0.01' }, test_passed: 4, test_total: 5 },
    { source_snapshot_id: snapshotId, offering_id: '00000000-0000-4000-8000-000000000102', public_model_id: 'demo-image', model_id: 'demo-image', display_name: '示例图片模型', capability: 'image_generation', status: 'draft', available: false, version: 1, group: 'standard', pricing_rule: { unit: 'request', per_request: '1' }, test_passed: 0, test_total: 0 },
    { source_snapshot_id: snapshotId, offering_id: '00000000-0000-4000-8000-000000000103', public_model_id: 'gpt-image-2', model_id: 'gpt-image-2', display_name: 'GPT Image 2', capability: 'image_generation', status: 'draft', available: false, version: 1, group: 'standard', pricing_rule: { unit: 'request', per_request: '0.6' }, test_passed: 0, test_total: 0 },
  ]
  const capabilityDrafts = new Map<string, CapabilityDraft>()
  const previouslyPublishedOfferings = new Set(offerings.filter(item => item.status === 'published' || item.status === 'unpublished').map(item => item.offering_id))
  const liveTemplates = new Map<string, CapabilityTemplate>()
  const capabilityPresets: ModelCapability[] = ([
    { id: 'text_chat', label: 'OpenAI Chat Completions', adapter: 'openai_chat' },
    { id: 'text_responses', label: 'OpenAI Responses', adapter: 'openai_responses' },
    { id: 'text_claude', label: 'Claude Messages', adapter: 'claude_messages' },
    { id: 'text_gemini', label: 'Gemini 文本', adapter: 'gemini_text' },
    { id: 'image_generation', label: '图片生成', adapter: 'openai_image' },
    { id: 'video_generation', label: '视频生成', adapter: 'aicost_video' },
  ] satisfies Pick<ModelCapability, 'id' | 'label' | 'adapter'>[]).map(preset => ({
    ...preset, parameters: [{ name: 'prompt', label: '提示词', type: 'text', required: true }], inputs: [], rules: [],
  }))
  function mockCapabilitySuggestion(model: string, snapshot: string): CapabilitySuggestion {
    for (const type of ['text', 'image', 'video'] as const) {
      if (!catalog[type].some(item => item.model_id === model)) continue
      const id = { text: 'text_chat', image: 'image_generation', video: 'video_generation' }[type]
      return { snapshot_id: snapshot, catalog_version: 'demo-v1', parser_version: 'demo-v1', model_type: type,
        capabilities: capabilityPresets.filter(preset => preset.id === id), bindings: [], issues: [] }
    }
    throw new ApiError('模型尚未同步或不存在', 404, 'MODEL_NOT_FOUND')
  }
  function mockCapabilityDraft(model: string): CapabilityDraft {
    requireOperator()
    const offering = offerings.find(item => item.public_model_id === model)
    if (offering?.status === 'retired') throw new ApiError('模型尚未同步或不存在', 404, 'MODEL_NOT_FOUND')
    const catalogDefault = mockCapabilitySuggestion(offering?.model_id ?? model, offering?.source_snapshot_id ?? snapshotId)
    const stored = capabilityDrafts.get(model)
    return {
      version: stored?.version ?? 0, status: offering?.status === 'published' ? 'published' : 'draft',
      source: stored ? 'saved' : 'catalog', model_type: catalogDefault.model_type, updated_at: stored?.updated_at ?? now,
      template: stored?.template ?? { schema_version: 1, model_id: model, capabilities: catalogDefault.capabilities }, catalog_default: catalogDefault,
    }
  }
  function mockPublishedCapability(model: string): UpstreamOffering['published_capability'] {
    const template = liveTemplates.get(model)
    if (!template) return
    return {
      modes: [],
      parameters: Object.fromEntries(template.capabilities.flatMap(capability => capability.parameters.map(field => [field.name, {
        required: field.required, default: field.default, values: field.options ?? field.allowed_values,
        minimum: field.minimum, maximum: field.maximum, step: field.step,
      }]))),
    }
  }
  const demoImagePrices = catalog.image[0]?.channel_prices ?? []
  const catalogChanges: UpstreamCatalogChanges['changes'] = [
    {
      id: 'demo-change-image', kind: 'changed', model_id: 'demo-image', snapshot_id: snapshotId,
      fields: [{ field: 'group_model_prices', before: { standard: 0.5 }, after: { standard: 0.4 } }],
      before_pricing: { billing_unit: 'request', channel_prices: demoImagePrices.map(channel => channel.group === 'standard'
        ? { ...channel, usd_rates: { per_request: '0.5' } } : channel) },
      after_pricing: { billing_unit: 'request', channel_prices: demoImagePrices },
    },
    {
      id: 'demo-change-video', kind: 'added', model_id: 'demo-video', snapshot_id: snapshotId, fields: [],
      after_pricing: { billing_unit: 'second', channel_prices: catalog.video[0]?.channel_prices ?? [] },
    },
  ]
  const acknowledgedChanges = new Set<string>()
  const fixedGroups = new Map(offerings.flatMap(item => item.group ? [[item.model_id, item.group] as const] : []))
  const testEvidence = new Map<string, {
    sourceSnapshotId: string; modelId: string; capability_id: string; test_id: string; requestIds: Set<string>
    offeringVersion?: number
  }>()
  testEvidence.set(offerings[0].offering_id, { sourceSnapshotId: snapshotId, modelId: offerings[0].model_id, capability_id: 'capability-demo', test_id: 'test-demo', requestIds: new Set() })
  function hasSourceModel(offering: UpstreamOffering) {
    return !!offering.manual_source || Object.values(catalog).some(models => models?.some(model => model.model_id === offering.model_id))
  }
  function matchingEvidence(offering: UpstreamOffering) {
    const evidence = testEvidence.get(offering.offering_id)
    return evidence?.sourceSnapshotId === offering.source_snapshot_id && evidence.modelId === offering.model_id && hasSourceModel(offering) &&
      (evidence.offeringVersion === undefined || evidence.offeringVersion === offering.version) ? evidence : undefined
  }
  function isAvailable(offering: UpstreamOffering) {
    return offering.status === 'published' && !!offering.pricing_rule && hasSourceModel(offering) && !offering.listed_only
  }
  function mockPriceVersionId(offering: UpstreamOffering) {
    return offering.pricing_rule ? `price-${offering.offering_id}-${offering.version}` : undefined
  }
  function modelPreflight(id: string): ModelReviewGap {
    const offering = offerings.find(item => item.offering_id === id)
    if (!offering) throw new Error('模型报价不存在')
    const evidence = matchingEvidence(offering)
    const priceVersionId = mockPriceVersionId(offering)
    const missing: string[] = []
    if (offering.status !== 'published') missing.push('publication_state')
    if (!hasSourceModel(offering)) missing.push('matching_source_snapshot')
    const capability = testEvidence.get(id)
    if (!priceVersionId) missing.push('active_platform_price')
    return {
      offering_id: id, public_model_id: offering.public_model_id, status: offering.status, listed_only: offering.listed_only,
      missing, price_version_id: priceVersionId,
      capability_ids: capability ? [capability.capability_id] : [], test_ids: evidence ? [evidence.test_id] : [],
    }
  }
  const draftProbes = new Map<string, { priceVersionId: string; receipt: DraftModelProbeResult }>()
  function draftModelProbePlan(id: string): DraftModelProbePlan {
    const offering = offerings.find(item => item.offering_id === id)
    if (domain !== 'admin' || offering?.model_id !== 'gpt-image-2' || offering.public_model_id !== 'gpt-image-2' || offering.capability !== 'image_generation' ||
      (!['draft', 'unpublished'].includes(offering.status) && !offering.listed_only) || !offering.pricing_rule || offering.source_snapshot_id !== snapshotId) {
      throw new ApiError('该报价不支持草稿诊断', 409)
    }
    return {
      enabled: true, offering_id: id, price_version_id: `price-${id}-${offering.version}`, snapshot_id: snapshotId,
      model_id: offering.model_id, estimated_usd: '0.4', group: 'standard', prompt: 'A small red cube on a plain white background.',
    }
  }
  const availableOfferings = () => offerings.filter(isAvailable)
  const keyCatalog = () => browserFlow
    ? browserFixtureModels.map((item, index) => ({ id: item.id, offering_id: `00000000-0000-4000-8000-00000000020${index + 1}`, name: item.name, capability: item.capability }))
    : availableOfferings().map(item => ({
      id: item.public_model_id, offering_id: item.offering_id, name: item.display_name, capability: item.capability,
      modes: item.capability === 'video_generation' && buildQuoteSpec(item)?.spec.video_reference_image
        ? ['text_to_video', 'image_to_video'] : undefined,
    }))
  function availableQuote(id: string) {
    const offering = availableOfferings().find(item => item.public_model_id === id)
    return offering && buildQuoteSpec(offering)
  }
  function buildQuoteSpec(offering: UpstreamOffering) {
    const price = offering.pricing_rule
    if (!price || price.unit === 'token' || price.unit === 'tiered') return undefined
    const parameters: QuoteParameters['parameters'] = price.unit === 'request' ? {} : { count: fixtureVideoCount }
    const fixedMaximum = parameters.count?.maximum ?? 1
    const value = price.unit === 'request' ? price.per_request : price.unit === 'image' ? price.per_image : price.per_second
    const rate = parsePoints(value ?? '')
    const unitLabel = { request: '次', image: '张', second: '秒' }[price.unit]
    return {
      spec: { parameters: structuredClone(parameters), ...(price.unit === 'second' ? { video_reference_image: true } : {}) },
      rate, maxPoints: formatPoints(rate * BigInt(fixedMaximum)),
      rule: `${value} 积分 / ${unitLabel}`, unit: price.unit,
    }
  }
  const keyList: KeySummary[] = [{ key_id: 'key-demo-001', alias: '桌面端示例', prefix: 'sk-demo', points_limit: '100.000000', consumed_points: '12.500000', reserved_points: '0.000000', consumed_this_month: '12.500000', status: 'active', expires_at: null, created_at: now, allowed_models_count: 1, model_access_mode: 'allowlist' }]
  const keySecrets = new Map<string, string>()
  const keyWhitelists = new Map<string, string[]>([[keyList[0].key_id, [offerings[0].offering_id]]])
  const inviteList = [{ id: 'invite-demo', prefix: 'INV-DEMO', note: '演示邀请', status: 'active', created_at: now, invited_count: 2 }]
  const exampleStages = ['storyboard', 'outline', 'asset_prompt', 'entities', 'script', 'derivatives', 'video_prompt']
  const skillRuns: SkillRun[] = Array.from({ length: 24 }, (_, index) => {
    const stage = exampleStages[index % exampleStages.length]
    return {
      job_id: `job-skill-demo-${index + 1}`, stage, option_ids: stage === 'outline' ? ['story.wuxia'] : [],
      ...(stage === 'asset_prompt' ? { asset_kind: 'character' } : {}),
      recognition: { combat_hint: stage === 'storyboard' && index % 2 === 0 },
      manuals: [{ path: 'core/00_project_contract', source: 'builtin', revision: 1 }],
      created_at: new Date(Date.parse(now) - index * 60000).toISOString(),
    }
  })
  let codeList: OperatorCode[] = [{ ID: 'code-demo', Prefix: 'ACT-DEMO', Duration: '1mo', Status: 'unused', IntendedUserID: null, RedeemedUserID: null, RedeemedAt: null, CreatedAt: now }]
  let sequence = 0
  const nextId = (prefix: string) => `${prefix}-${++sequence}`
  const parsePoints = (value: string) => {
    if (!/^\d+(?:\.\d{1,6})?$/.test(value)) throw new Error('积分格式无效')
    const [whole, fraction = ''] = value.split('.')
    return BigInt(whole) * 1000000n + BigInt(fraction.padEnd(6, '0'))
  }
  const formatPoints = (value: bigint) => `${value / 1000000n}.${(value % 1000000n).toString().padStart(6, '0')}`
  let balance = parsePoints(browserFlow ? '100.000000' : '87.500000')
  let totalRecharged = parsePoints('100.000000')
  let totalConsumed = parsePoints(browserFlow ? zeroPoints : '12.500000')
  let walletVersion = 4
  const adminUser = { id: 'demo-downstream', username: 'sample_creator', status: 'active', reserved_points: '0.000000', remaining_effective_keys: 9, created_at: now }
  const adminKeyFixture: KeySummary[] = [
    { ...keyList[0], key_id: 'admin-key-demo', alias: '用户 API Key（示例）', prefix: 'sk-mock-demo' },
    { ...keyList[0], key_id: 'admin-key-legacy', alias: '历史 API Key（示例）', prefix: 'sk-mock-old', status: 'paused' },
    { ...keyList[0], key_id: 'admin-key-revoked', alias: '已撤销 API Key（示例）', prefix: 'sk-mock-revoked', status: 'revoked' },
  ]
  const redemptionList: Redemption[] = [{ ID: 'redemption-demo', CodeID: 'code-demo', CodePrefix: 'ACT-DEMO', Duration: '1mo', QueuePosition: 0, RedeemedAt: now, EffectiveAt: now, ExpiresAt: '2027-01-16T00:00:00Z' }]
  const userSnapshot = () => ({ ...adminUser, available_points: formatPoints(balance), redeemed_activation_codes: redemptionList.length })
  const rechargeList: AdminRecharge[] = [{ id: 'recharge-demo', user_id: adminUser.id, username: adminUser.username, points: '10.000000', reference_amount: '10.00', reference_amount_is_payment: false, source: 'manual_recharge', reason: '开发 mock', created_at: now }]
  const rechargeAttempts = new Map<string, UserRechargeResult>()
  const reversals = new Map<string, ReverseResult>()
  const activationSecrets = new Map<string, string>([['ACT-DEMO-ONCE', 'code-demo']])
  function addRedemption(code: OperatorCode) {
    const effective = redemptionList.reduce((latest, item) => item.ExpiresAt > latest ? item.ExpiresAt : latest, now)
    const expiry = new Date(effective)
    if (code.Duration === '1d') expiry.setUTCDate(expiry.getUTCDate() + 1)
    else if (code.Duration === '7d') expiry.setUTCDate(expiry.getUTCDate() + 7)
    else if (code.Duration === '1mo') expiry.setUTCMonth(expiry.getUTCMonth() + 1)
    else if (code.Duration === '1y') expiry.setUTCFullYear(expiry.getUTCFullYear() + 1)
    else throw new Error('激活码期限无效')
    const redemption: Redemption = { ID: nextId('redemption'), CodeID: code.ID, CodePrefix: code.Prefix, Duration: code.Duration, QueuePosition: redemptionList.length, RedeemedAt: now, EffectiveAt: effective, ExpiresAt: expiry.toISOString() }
    code.Status = 'redeemed'; code.RedeemedUserID = adminUser.id; code.RedeemedAt = now; delete code.Code
    redemptionList.unshift(redemption)
    return { ...redemption }
  }
  const job = { id: 'job-demo-001', type: 'image' as const, model: '示例图片模型', model_id: 'demo-image', status: 'succeeded', charged_points: '1.000000', actual_charged_points: '1.000000', refunded_points: zeroPoints, reserved_points: '0.000000', due_points: '1.000000', created_at: now, updated_at: now, download_available: false }
  const unknownJob: AdminGeneration = { id: 'job-demo-unconfirmed', username: adminUser.username, type: 'text', model: '示例文字模型', model_id: 'demo-text', status: 'submit_unknown', settlement_status: 'unknown', charged_points: zeroPoints, actual_charged_points: null, refunded_points: zeroPoints, reserved_points: zeroPoints, due_points: null, refundable: false, created_at: now, upstream_consume_raw: null, upstream_refund_raw: null }
  const userJobs: Generation[] = browserFlow ? [] : [job]
  const submittedJobs = new Map<string, string>()
  const fixtureConsumption: Consumption[] = []
  const fixtureQuotes = new Map<string, { quote: Quote; parameters: QuoteInput['parameters'] }>()
  const operatorTests = new Map<string, OperatorModelTest>()
  const operatorTestInputs = new Map<string, string>()
  const mockTemplateVersion = 1
  const standardModelBinding = (offering: UpstreamOffering) => !!offering.current_configuration_revision || offering.public_model_id === offering.model_id ||
    offering.credential_scope === AICOST_PRIMARY_SCOPE && /^mdl-[0-9a-f]{32}$/.test(offering.public_model_id)
  function mockReadiness(offering: UpstreamOffering): Pick<UpstreamOffering, 'price_version_id' | 'price_ready' | 'connectivity_status' | 'can_publish'> {
    const price_version_id = mockPriceVersionId(offering)
    const price_ready = !!price_version_id && (offering.current_configuration_revision ? true : hasSourceModel(offering) && standardModelBinding(offering))
    return { price_version_id, price_ready, connectivity_status: 'untested',
       can_publish: price_ready && ['draft', 'unpublished'].includes(offering.status) }
  }
  function mockModelTestOptions(model: string): OperatorModelTestOptions {
    if (domain !== 'admin' || !session.hasSession()) throw new ApiError('请先登录运营后台', 401)
    const offering = offerings.find(item => item.offering_id === model || item.public_model_id === model)
    const catalogModel = Object.values(catalog).flat().find(item => item.model_id === (offering?.model_id ?? model))
    const modes: OperatorConfiguredTestMode[] = []
    if (offering?.status !== 'retired') {
      switch (catalogModel?.capability) {
        case 'text': modes.push('text_chat'); break
        case 'image_generation':
          modes.push('image_generation')
          if (catalogModel?.configured_modes?.includes('image_to_image')) modes.push('image_edit')
          break
        case 'image_edit': modes.push('image_edit'); break
        case 'video_generation': modes.push('video_generation'); break
      }
    }
    const labels: Partial<Record<OperatorConfiguredTestMode, string>> = { text_chat: '文字生成 · Chat', image_generation: '文生图', image_edit: '图生图', video_generation: '视频生成' }
    const capabilities = modes.map((id): ModelCapability => {
      const video = id.startsWith('video_')
      return {
        id, label: labels[id] ?? id, adapter: video ? 'aicost_video' : id === 'text_chat' ? 'openai_chat' : 'openai_image',
        parameters: [{ name: 'prompt', label: '提示词', type: 'text', required: true },
          ...(video ? [{ name: 'duration_seconds', label: '时长（秒）', type: 'integer' as const, required: true, default: 5 }] : [])],
        inputs: id === 'image_edit' || video ? [{ name: 'images', label: '参考图', required: id === 'image_edit', max_count: 2, max_bytes: 8 * 1024 * 1024, mime_types: ['image/png', 'image/jpeg'] }] : [], rules: [],
      }
    })
    const paths: Partial<Record<OperatorConfiguredTestMode, string>> = {
      text_chat: '/v1/chat/completions', image_generation: '/v1/images/generations', image_edit: '/v1/images/edits',
      video_generation: '/v1/videos',
    }
    const routes = Object.fromEntries(modes.flatMap(mode => paths[mode] ? [[mode, { method: 'POST', path: paths[mode] }]] : []))
    return { modes, template_version: mockTemplateVersion, capabilities, routes }
  }
  function mockTestReceipt(receipt?: OperatorModelTest) {
    if (domain !== 'admin' || !session.hasSession()) throw new ApiError('请先登录运营后台', 401)
    if (!receipt) throw new ApiError('未找到原测试凭据', 404)
    return structuredClone(receipt)
  }
  const session = new ApiClient(domain, fetch, browserFlow ? 'browser-fixture' : 'mock', undefined, !browserFlow)
  const operations: OperationLog[] = []
  const actor = domain === 'admin' ? demoAdmin : demoUser
  const actorType = domain === 'admin' ? 'operator' : 'user'
  function recordOperation(action: string, resourceType: string, resourceId: string) {
    operations.unshift({ id: nextId('operation'), actor_type: actorType, actor_id: actor.id, actor_account: actor.account,
      action, resource_type: resourceType, resource_id: resourceId, outcome: 'succeeded', occurred_at: new Date().toISOString() })
  }
  function requireFixtureSession() {
    if (!session.hasSession()) throw new ApiError('请先登录', 401)
  }
  function fixtureQuoteParameters(id: string): QuoteParameters {
    if (id === 'browser-fixture-image-edit') return { parameters: {} }
    if (id === 'browser-fixture-video') return { parameters: { count: { ...fixtureVideoCount } }, video_reference_image: true }
    throw new ApiError('模型报价参数不存在', 404)
  }
  function fixtureReplay(key: string, model: PublicModel) {
    const id = submittedJobs.get(key)
    if (id && !userJobs.some(item => item.id === id && item.model === model.name)) {
      throw new ApiError('幂等键已用于其他请求', 409, 'IDEMPOTENCY_CONFLICT')
    }
    return id
  }
  function completeFixtureJob(model: PublicModel, type: Generation['type'], charge: bigint, key: string) {
    if (balance < charge) throw new ApiError('模拟积分余额不足', 422)
    balance -= charge
    totalConsumed += charge
    walletVersion++
    const timestamp = new Date().toISOString()
    const points = formatPoints(charge)
    const item: Generation = {
      id: nextId(`fixture-${type}-job`), type, model: model.name, status: 'succeeded',
      charged_points: points, actual_charged_points: points, reserved_points: zeroPoints, due_points: zeroPoints,
      created_at: timestamp, updated_at: timestamp, download_available: type !== 'text',
    }
    userJobs.unshift(item)
    fixtureConsumption.unshift({
      job_id: item.id, type, model: item.model, status: item.status, called_at: timestamp,
      charged_points: points, actual_charged_points: points, reserved_points: zeroPoints, due_points: zeroPoints,
      refunded_points: zeroPoints, billing_unit: model.price.unit,
      ...(type === 'text' ? { input_tokens: 128, output_tokens: 64 } : {}),
    })
    submittedJobs.set(key, item.id)
    recordOperation('generation.submitted', 'generation_job', item.id)
    return item.id
  }
  async function fixtureContent(id: string, type: 'image' | 'video', signal?: AbortSignal) {
    requireFixtureSession()
    if (!browserFlow || !userJobs.some(item => item.id === id && item.type === type && item.download_available)) {
      throw new ApiError('暂无可下载结果', 404)
    }
    const [filename, contentType] = type === 'image' ? ['image.png', 'image/png'] : ['video.mp4', 'video/mp4']
    const response = await fetch(`/model-test-fixtures/${filename}`, { method: 'GET', mode: 'same-origin', credentials: 'omit', redirect: 'error', ...(signal ? { signal } : {}) })
    if (!response.ok) throw new ApiError('无法读取浏览器测试夹具', response.status)
    const blob = await response.blob()
    if (blob.type !== contentType || !blob.size) throw new ApiError('浏览器测试夹具格式无效', 502)
    return blob
  }
  function requireOperator() {
    if (domain !== 'admin' || !session.hasSession()) throw new ApiError('需要运营会话', 401)
  }
  const mock = {
    domain,
    admin: domain === 'admin',
    title: domain === 'admin' ? '运营后台' : '用户后台',
    hasSession: () => session.hasSession(),
    setToken: (token: string, refreshToken?: string) => session.setToken(token, refreshToken),
    clearToken: () => session.clearToken(),
    async modelConfiguration(model: string) {
      requireOperator()
      const item = offerings.find(row => row.offering_id === model || row.public_model_id === model)
      if (!item) throw new ApiError('模型不存在', 404)
      model = item.public_model_id
      const saved = capabilityDrafts.get(model) ?? mockCapabilityDraft(model)
      return {
        public_model_id: model, offering_id: item.offering_id, upstream_model_id: item.model_id,
        model_type: item.capability === 'text' ? 'text' : item.capability === 'video_generation' ? 'video' : 'image',
        status: item.status, revision: saved.version, template: { ...structuredClone(saved.template), model_id: item.offering_id }, public_description: item.public_description ?? '',
        billing_unit: item.pricing_rule?.unit, pricing_rule: item.pricing_rule, markup_percent: item.aicost_billing?.markup_percent,
        supports_markup_edit: !!item.aicost_billing && !!item.pricing_rule,
        legacy_price_version_id: saved.version ? undefined : mockPriceVersionId(item), updated_at: now,
      }
    },
    async saveModelConfiguration(model: string, input: import('./model-templates').UpdateOperatorModelInput) {
      requireOperator()
      const item = offerings.find(row => row.offering_id === model || row.public_model_id === model)
      if (!item) throw new ApiError('模型不存在', 404)
      model = item.public_model_id
      const current = capabilityDrafts.get(model) ?? mockCapabilityDraft(model)
      if (input.expected_revision !== current.version || input.expected_status !== item.status) throw new ApiError('模型配置或状态已变化', 409, 'MODEL_CONFIGURATION_CONFLICT')
      const saved = { ...current, version: current.version + 1, source: 'saved' as const, template: structuredClone(input.template), status: item.status === 'published' ? 'published' as const : 'draft' as const }
      capabilityDrafts.set(model, saved)
      item.current_configuration_revision = saved.version
      if (saved.status === 'published') liveTemplates.set(model, saved.template)
      if (input.public_description !== undefined) item.public_description = input.public_description
      if (input.markup_percent !== undefined && item.aicost_billing) {
        const oldFactor = 1 + Number(item.aicost_billing.markup_percent ?? '0') / 100
        const factor = (1 + Number(input.markup_percent) / 100) / oldFactor
        if (item.pricing_rule) item.pricing_rule = Object.fromEntries(Object.entries(item.pricing_rule).map(([key, value]) =>
          [key, key !== 'unit' && typeof value === 'string' ? (Number(value) * factor).toFixed(6) : value])) as typeof item.pricing_rule
        item.aicost_billing = { ...item.aicost_billing, markup_percent: input.markup_percent }
      }
      return this.modelConfiguration(model)
    },
    async createModelConfiguration(input: import('./model-templates').CreateOperatorModelInput, channel: string) {
      requireOperator()
      const source = input.catalog_price ?? input.operator_declared
      const scope = channel === 'aicost' ? AICOST_PRIMARY_SCOPE : channel.startsWith('channel:') ? channel : `channel:${channel}`
      const existing = source && offerings.find(item => item.model_id === source.model_id && item.credential_scope === scope)
      if (!source || existing && existing.status !== 'retired') {
        throw new ApiError('该渠道模型已有配置', 409, 'MODEL_CONFIGURATION_CONFLICT')
      }
      const id = existing?.public_model_id ?? nextId('model')
      const template = structuredClone(input.template)
      template.model_id = id
      const price = 'catalog_price' in input ? input.catalog_price : undefined
      const cap = template.capabilities[0]?.id ?? ''
      let base = (source.model_id.split(/[/\\:]/).at(-1) ?? '').toLowerCase().replace(/[^a-z0-9._㐀-鿿-]+/g, '-').replace(/^[-.]+|[-.]+$/g, '') || 'model'
      if (/^(mdl[-_]|[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$)/.test(base)) base = `model-${base}`
      const textEncoder = new TextEncoder()
      while (textEncoder.encode(base).length > 128) base = base.slice(0, -1)
      base = base.replace(/[-.]+$/g, '')
      let callName = existing?.call_name
      for (let suffix = 0; !callName; suffix++) {
        const candidate = suffix ? `${base}-backup-${String(suffix).padStart(2, '0')}` : base
        const owner = offerings.find(other => (other.call_name ?? (other.status === 'published' ? other.model_id : undefined)) === candidate)
        if (owner && (owner.status !== 'retired' || owner.model_id !== source.model_id)) continue
        if (owner) delete owner.call_name
        callName = candidate
      }
      const item: UpstreamOffering = { offering_id: existing?.offering_id ?? nextId('offering'), source_snapshot_id: snapshotId, public_model_id: id, model_id: source.model_id, display_name: source.model_id, call_name: callName,
        capability: cap.startsWith('video_') ? 'video_generation' : cap.startsWith('text_') ? 'text' : 'image_generation',
        status: 'unpublished', available: false, version: 1, credential_scope: scope,
        current_configuration_revision: 1,
        pricing_rule: price?.pricing_rule ?? { unit: 'request', per_request: '0.1' }, public_description: input.public_description,
        aicost_billing: { markup_percent: source.markup_percent ?? '0', points_per_usd: '1', quota_per_usd: 1, evidence_reference: 'mock' },
        test_passed: 0, test_total: 0,
      }
      if (existing) Object.assign(existing, item)
      else offerings.push(item)
      capabilityDrafts.set(id, { version: 1, status: 'draft', source: 'saved', template, updated_at: now, model_type: item.capability === 'text' ? 'text' : item.capability === 'video_generation' ? 'video' : 'image' })
      return this.modelConfiguration(id)
    },
    async request<T>() { return {} as T },
    async login(account: string, password: string) { if (!account || !password) throw new Error('演示登录需要填写账号和密码'); recordOperation('auth.login', actorType, actor.id); return { access_token: `mock-${domain}-token`, refresh_token: `mock-${domain}-refresh`, expires_in: 900, ...(domain === 'admin' ? { operator: demoAdmin } : { user: demoUser }) } },
    async refreshSession() { return { access_token: `mock-${domain}-renewed`, refresh_token: `mock-${domain}-refresh-renewed`, expires_in: 900 } },
    async logout() { return true }, async register() { return { id: 'demo-new-user' } },
    async me() { return { ...actor } }, async changePassword() { recordOperation('auth.password_changed', actorType, actor.id); return {} }, async rename(account: string) { demoAdmin.account = account; recordOperation('operator.renamed', 'operator', demoAdmin.id); return { ...demoAdmin } },
    async adminOperationLogs(cursor = '', account = '') {
      if (domain !== 'admin') throw new ApiError('资源不存在', 404)
      requireOperator()
      const filter = account.trim().toLowerCase()
      const matches = filter ? operations.filter(event => event.actor_account?.toLowerCase() === filter) : operations
      const start = cursor ? matches.findIndex(event => event.id === cursor) + 1 : 0
      const items = matches.slice(start, start + 20)
      return page(items, matches.length > start + items.length ? items[items.length - 1].id : '')
    },
    async wallet() { return { available_points: formatPoints(balance), reserved_points: '0.000000', version: walletVersion } },
    async consumption(cursor = '', type = '', from = '', to = '', keyId = '', offeringId = '') {
      const source: Consumption[] = browserFlow ? fixtureConsumption : [{ job_id: job.id, model: job.model, type: job.type, status: job.status, called_at: now, input_tokens: 128, output_tokens: 64, charged_points: job.charged_points, actual_charged_points: job.actual_charged_points, reserved_points: job.reserved_points, due_points: job.due_points, refunded_points: job.refunded_points }]
      const modelID = (item: Consumption) => browserFlow ? browserFixtureModels.find(model => model.name === item.model)?.id : offerings[1].offering_id
      const matches = source.filter(item => (!keyId || !browserFlow && keyId === 'key-demo-001' && item.job_id === job.id) &&
        (!offeringId || modelID(item) === offeringId) &&
        (!type || item.type === type) && (!from || Date.parse(item.called_at) >= businessFilterInstant(from)) && (!to || Date.parse(item.called_at) < businessFilterInstant(to)))
      const start = cursor && browserFlow ? matches.findIndex(item => item.job_id === cursor) + 1 : 0
      const items = matches.slice(start, start + 20)
      const usage = (category: string) => formatPoints(source.filter(item => item.type === category).reduce((sum, item) => sum + parsePoints(item.charged_points) - parsePoints(item.refunded_points), 0n))
      const modelTotals = new Map<string, { type: string; model: string; points: bigint }>()
      for (const item of source) {
        const key = JSON.stringify([item.type, item.model])
        modelTotals.set(key, { type: item.type, model: item.model, points: (modelTotals.get(key)?.points ?? 0n) + parsePoints(item.charged_points) - parsePoints(item.refunded_points) })
      }
      const usageByModel = [...modelTotals.values()].filter(item => item.points > 0n).map(item => ({ ...item, points: formatPoints(item.points) }))
      const knownModels = new Map<string, string>()
      for (const item of source) { const id = modelID(item); if (id) knownModels.set(id, item.model) }
      const modelFilters = [...knownModels].map(([offering_id, model]) => ({ offering_id, model }))
      return { ...page(items, matches.length > start + items.length ? items[items.length - 1].job_id : ''), available_points: formatPoints(balance), reserved_points: '0.000000', total_recharged_points: formatPoints(totalRecharged), total_consumed_points: formatPoints(totalConsumed), usage_by_type: { text: usage('text'), image: usage('image'), video: usage('video') }, usage_by_model: usageByModel, model_filters: modelFilters }
    },
    async createInviteCode(note: string) {
      const id = nextId('invite')
      const secret = `I${sequence.toString(36).padStart(5, '0').toUpperCase()}`
      const code = { id, prefix: '******', note, status: 'active', created_at: new Date().toISOString(), invited_count: 0 }
      inviteList.unshift(code)
      recordOperation('invite_code.created', 'invite_code', code.id)
      return { ...code, secret }
    },
    async inviteCodes(_cursor = '') { return page(inviteList) }, async referrals() { return page([{ user_id: 'demo-downstream', account: 'sample_creator', bound_at: now }]) },
    async adminReferrals() { return page([{ upstream_user_id: 'demo-parent', upstream_account: 'sample_parent', downstream_user_id: 'demo-downstream', downstream_account: 'sample_creator', bound_at: now }]) },
    async membership() { return { active: true, expires_at: redemptionList.reduce((latest, item) => item.ExpiresAt > latest ? item.ExpiresAt : latest, now), redeemed_count: redemptionList.length } },
    async redemptions(cursor = '') { return page(cursor ? [] : redemptionList.map(item => ({ ...item }))) },
    async redeem(secret: string) {
      const id = activationSecrets.get(secret.toUpperCase())
      const code = codeList.find(item => item.ID === id)
      if (!code || code.Status !== 'unused') throw new Error('激活码无效或已使用')
      addRedemption(code)
      recordOperation('activation.redeemed', 'activation_code', code.ID)
      return { success: true }
    },
    async createActivationCode(duration: string) {
      const id = nextId('code'); const secret = sequence.toString(36).padStart(10, '0').toUpperCase()
      const code: OperatorCode = { ID: id, Prefix: `${secret.slice(0, 2)}********`, Code: secret, Duration: duration, Status: 'unused', IntendedUserID: null, RedeemedUserID: null, RedeemedAt: null, CreatedAt: now }
      codeList.unshift(code); activationSecrets.set(secret, id)
      return { id, code: secret, prefix: code.Prefix, duration }
    },
    async operatorCodes(cursor = '') { return page(cursor ? [] : codeList.map(item => ({ ...item }))) },
    async exportOperatorCodes(signal?: AbortSignal) {
      signal?.throwIfAborted()
      if (domain !== 'admin' || !session.hasSession()) throw new ApiError('请先登录运营后台', 401)
      return mockActivationExport(codeList)
    },
    async adminOperatorCodes(cursor = '') { return page(cursor ? [] : codeList.map(({ Code: _secret, ...item }) => item)) },
    async bindActivation(id: string, duration: string) {
      if (id !== adminUser.id) throw new Error('用户不存在')
      const created = await mock.createActivationCode(duration)
      const code = codeList.find(item => item.ID === created.id)!
      code.IntendedUserID = id
      return { code: created, redemption: addRedemption(code) }
    },
    async adminUsers(search = '', cursor = '') { return page(!cursor && (!search || adminUser.username.includes(search)) ? [userSnapshot()] : []) },
    async adminUser(id: string) { if (id !== adminUser.id) throw new Error('用户不存在'); return userSnapshot() },
    async adminUserKeys(id: string, signal?: AbortSignal) {
      signal?.throwIfAborted()
      if (domain !== 'admin') throw new ApiError('资源不存在', 404)
      requireOperator()
      if (id !== adminUser.id) throw new ApiError('用户不存在', 404)
      return { items: adminKeyFixture.map(item => ({ ...item })), can_reveal: canRevealAdminKeys }
    },
    async adminUserKeySecret(userId: string, keyId: string, signal?: AbortSignal) {
      signal?.throwIfAborted()
      if (domain !== 'admin') throw new ApiError('资源不存在', 404)
      requireOperator()
      if (!canRevealAdminKeys) throw new ApiError('当前运营账号没有查看权限', 403, 'KEY_RECOVERY_NOT_ALLOWED')
      if (userId !== adminUser.id || keyId !== 'admin-key-demo') throw new ApiError('原文不可找回', 404)
      recordOperation('api_key.admin_revealed', 'api_key', keyId)
      return { secret: 'sk-mock-demo-not-a-live-credential' }
    },
    async adminUserActivations(id: string, cursor = '') { if (id !== adminUser.id) throw new Error('用户不存在'); return page(cursor ? [] : redemptionList.map(item => ({ ...item }))) },
    async rechargeUser(id: string, username: string, points: string, reason = '', key = '') {
      if (id !== adminUser.id || username.toLowerCase() !== adminUser.username) throw new Error('演示核对用户名不匹配')
      const previous = key ? rechargeAttempts.get(key) : undefined
      if (previous) return { ...previous, replayed: true }
      const amount = parsePoints(points); if (amount <= 0n) throw new Error('充值积分须大于零')
      balance += amount; totalRecharged += amount; walletVersion++
      const record: AdminRecharge = { id: nextId('recharge'), user_id: id, username: adminUser.username, points: formatPoints(amount), reference_amount: formatPoints(amount), reference_amount_is_payment: false, source: 'manual_recharge', reason, created_at: now }
      rechargeList.unshift(record)
      const result = { id: record.id, user_id: id, points: record.points, available_after: formatPoints(balance), replayed: false }
      if (key) rechargeAttempts.set(key, result)
      recordOperation('wallet.recharged', 'recharge', record.id)
      return { ...result }
    },
    async adminRecharges(filters: RechargeFilters = {}, cursor = '') {
      const from = filters.from ? businessFilterInstant(filters.from) : -Infinity; const to = filters.to ? businessFilterInstant(filters.to) : Infinity
      return page(cursor ? [] : rechargeList.filter(item => (!filters.username || filters.username.toLowerCase() === item.username) && Date.parse(item.created_at) >= from && Date.parse(item.created_at) < to && (!filters.amount_min || parsePoints(item.points) >= parsePoints(filters.amount_min)) && (!filters.amount_max || parsePoints(item.points) <= parsePoints(filters.amount_max)) && (!filters.source || filters.source === item.source)).map(item => ({ ...item, reversal: item.reversal ? { ...item.reversal } : null })))
    },
    async reverseRecharge(id: string, reason: string, _key = '') {
      const previous = reversals.get(id); if (previous) return { ...previous, Replayed: true }
      const record = rechargeList.find(item => item.id === id)
      if (!record) throw new Error('充值记录不存在')
      if (!reason.trim()) throw new Error('请填写冲正原因')
      const amount = parsePoints(record.points); const recovered = amount < balance ? amount : balance
      balance -= recovered; walletVersion++
      record.reversal = { recovered_points: formatPoints(recovered), unrecovered_points: formatPoints(amount - recovered), created_at: now }
      const result: ReverseResult = { ID: nextId('reverse'), RechargeID: id, RecoveredPoints: record.reversal.recovered_points, UnrecoveredPoints: record.reversal.unrecovered_points, AvailableAfter: formatPoints(balance), Replayed: false }
      reversals.set(id, result)
      recordOperation('wallet.reversed', 'recharge', id)
      return { ...result }
    },
    async skillCatalog() {
      requireOperator()
      return { categories: skillCatalogFixture.categories.map(category => {
        const kind = SKILL_CUSTOM_KINDS.find(kind => kind === category.id)
        return { ...category, items: kind ? structuredClone(skillItemsOfKind(kind).map(item => ({ ...item, editable: true }))) : structuredClone(category.items) }
      }) }
    },
    async skillCatalogDetail(id: string, signal?: AbortSignal) {
      requireOperator()
      signal?.throwIfAborted()
      return skillCatalogDetail(id)
    },
    async updateSkillManual(id: string, input: SkillManualUpdate, signal?: AbortSignal) {
      requireOperator()
      signal?.throwIfAborted()
      const { manual_key, version, markdown } = input
      if (!manual_key || !version || typeof markdown !== 'string' || !markdown.trim() || markdown.includes('\0') ||
        new TextEncoder().encode(markdown).length > SKILL_MARKDOWN_LIMIT) throw new ApiError('Markdown 手册内容无效', 422, 'INVALID_INPUT')
      const manual = skillCatalogDetail(id).items.find(manual => manual.manual_key === manual_key && manual.editable)
      if (!manual) throw new ApiError('手册不存在或不可编辑', 404)
      if (manual.version !== version) throw new ApiError('手册已被修改，请读取最新版本', 409, 'CONFLICT')
      if (markdown !== manual.markdown) skillManualEdits.set(manual_key, { markdown, version: randomUUID() })
    },
    async createSkillCatalogItem(input: SkillCatalogUpload) {
      requireOperator()
      const { kind, markdown, preview_base64 } = input
      const label = input.label.trim(), suggestion = input.suggestion.trim()
      const encoder = new TextEncoder()
      if (!SKILL_CUSTOM_KINDS.includes(kind) || !label || encoder.encode(label).length > SKILL_LABEL_LIMIT ||
        !suggestion || encoder.encode(suggestion).length > SKILL_SUGGESTION_LIMIT || /\p{Cc}/u.test(label) || /\p{Cc}/u.test(suggestion) ||
        !markdown.trim() || markdown.includes('\0') || encoder.encode(markdown).length > SKILL_MARKDOWN_LIMIT) {
        throw new ApiError('自定义 Skill 内容无效', 422, 'INVALID_INPUT')
      }
      const allowedStages = skillCustomStageOptions(kind)
      const selectedStages = input.stages === undefined ? allowedStages.map(({ value }) => value) : input.stages
      if (!Array.isArray(selectedStages) || !selectedStages.length || new Set(selectedStages).size !== selectedStages.length ||
        selectedStages.some(id => !allowedStages.some(({ value }) => value === id))) {
        throw new ApiError('自定义 Skill 的适用功能无效', 422, 'INVALID_INPUT')
      }
      if (skillItemsOfKind(kind).some(item => item.label.toLowerCase() === label.toLowerCase())) {
        throw new ApiError('同分类已有同名 Skill', 409, 'SKILL_NAME_EXISTS')
      }
      let preview: Blob | undefined
      if (preview_base64 !== undefined) {
        try {
          const bytes = Uint8Array.from(atob(preview_base64), char => char.charCodeAt(0))
          const png = bytes.length >= 8 && [137, 80, 78, 71, 13, 10, 26, 10].every((value, index) => bytes[index] === value)
          const jpeg = bytes[0] === 255 && bytes[1] === 216 && bytes[2] === 255
          if (bytes.length > SKILL_PREVIEW_LIMIT || (!png && !jpeg)) throw new Error()
          preview = new Blob([bytes], { type: png ? 'image/png' : 'image/jpeg' })
        } catch { throw new ApiError('样图必须是 8 MiB 以内的 PNG 或 JPEG', 422, 'INVALID_INPUT') }
      }
      const id = `custom.${randomUUID()}`
      const stages = allowedStages.filter(({ value }) => selectedStages.includes(value)).map(({ value: id, label }) => ({ id, label, available: true }))
      const item = { id, label, suggestion, custom: true, stages, ...(preview ? { preview_url: `/api/v1/admin/skill-catalog/previews/${id}` } : {}) }
      customSkills.set(id, { kind, item, markdown, preview })
      return { id }
    },
    async updateSkillCatalogItem(id: string, input: SkillCatalogUpdate) {
      requireOperator()
      const custom = customSkills.get(id)
      const category = skillCatalogFixture.categories.find(category => category.items.some(item => item.id === id))
      const builtIn = category?.items.find(item => item.id === id)
      const item = custom?.item ?? builtInSkillEdits.get(id) ?? builtIn
      if (!item) throw new ApiError('Skill 不存在', 404)
      const kind = custom?.kind ?? SKILL_CUSTOM_KINDS.find(kind => kind === category?.id)
      if (!kind) throw new ApiError('固定流程规则不可编辑', 409, 'SKILL_NOT_EDITABLE')
      const label = typeof input?.label === 'string' ? input.label.trim() : ''
      const suggestion = typeof input?.suggestion === 'string' ? input.suggestion.trim() : ''
      const encoder = new TextEncoder()
      if (!label || encoder.encode(label).length > SKILL_LABEL_LIMIT || !suggestion || encoder.encode(suggestion).length > SKILL_SUGGESTION_LIMIT ||
        /\p{Cc}/u.test(label) || /\p{Cc}/u.test(suggestion)) throw new ApiError('Skill 内容无效', 422, 'INVALID_INPUT')
      const allowedStages = skillCustomStageOptions(kind), selectedStages = input.stages
      if (!Array.isArray(selectedStages) || !selectedStages.length || new Set(selectedStages).size !== selectedStages.length ||
        selectedStages.some(id => !allowedStages.some(({ value }) => value === id))) throw new ApiError('Skill 的适用功能无效', 422, 'INVALID_INPUT')
      if (skillItemsOfKind(kind).some(item => item.id !== id && item.label.toLowerCase() === label.toLowerCase())) {
        throw new ApiError('同分类已有同名 Skill', 409, 'SKILL_NAME_EXISTS')
      }
      // Options with multiple stages reuse the same mock manual; bindings don't change its availability.
      const available = !!custom || (builtIn?.stages.some(stage => stage.available) ?? false)
      const stages = allowedStages.filter(({ value }) => selectedStages.includes(value)).map(({ value: id, label }) => ({ id, label, available }))
      const updated = { ...item, label, suggestion, stages }
      if (custom) custom.item = updated
      else builtInSkillEdits.set(id, updated)
    },
    async deleteSkillCatalogItem(id: string) {
      requireOperator()
      if (customSkills.delete(id)) { skillManualEdits.delete(`${id}/main.md`); return }
      if (skillCatalogFixture.categories.some(category => category.items.some(item => item.id === id))) throw new ApiError('内置 Skill 不可删除', 409, 'BUILTIN_SKILL')
      throw new ApiError('Skill 不存在', 404)
    },
    async skillCatalogPreview(url: string, signal?: AbortSignal) {
      requireOperator()
      signal?.throwIfAborted()
      const custom = [...customSkills.values()].find(record => record.item.preview_url === url)
      if (custom?.preview) return custom.preview
      if (url !== skillPreviewUrl) throw new ApiError('暂无图片预览', 404)
      return new Blob([Uint8Array.from(atob(skillPreviewPng), char => char.charCodeAt(0))], { type: 'image/png' })
    },
    async skillRuns(offset = 0, stage = '') {
      if (domain !== 'admin' || !session.hasSession()) throw new ApiError('请先登录运营账号', 401)
      const matches = stage ? skillRuns.filter(item => item.stage === stage) : skillRuns
      const end = offset + SKILL_RUN_PAGE_SIZE
      return { items: structuredClone(matches.slice(offset, end)), has_more: end < matches.length }
    },
    async keys() { return page(keyList.map(item => ({ ...item }))) },
    async keySecret(id: string, signal?: AbortSignal) {
      signal?.throwIfAborted()
      if (domain !== 'user') throw new ApiError('资源不存在', 404, 'NOT_FOUND')
      requireFixtureSession()
      const secret = keySecrets.get(id)
      if (!secret) throw new ApiError('资源不存在', 404, 'NOT_FOUND')
      return { secret }
    },
    async keyModels(id: string, signal?: AbortSignal) {
      signal?.throwIfAborted()
      if (domain !== 'user') throw new ApiError('资源不存在', 404, 'NOT_FOUND')
      requireFixtureSession()
      const allowedIds = keyWhitelists.get(id)
      const key = keyList.find(item => item.key_id === id)
      if (!key || !allowedIds) throw new ApiError('资源不存在', 404, 'NOT_FOUND')
      return { allowed_offering_ids: [...allowedIds], model_access_mode: key.model_access_mode }
    },
    async updateKeyModels(id: string, allowedIds?: readonly string[], signal?: AbortSignal, pointsLimit?: string) {
      signal?.throwIfAborted()
      if (domain !== 'user') throw new ApiError('资源不存在', 404, 'NOT_FOUND')
      requireFixtureSession()
      const key = keyList.find(item => item.key_id === id)
      const oldIds = keyWhitelists.get(id)
      if (!key || !oldIds) throw new ApiError('资源不存在', 404, 'NOT_FOUND')
      if (allowedIds === undefined ? pointsLimit === undefined : allowedIds.length > 100 || new Set(allowedIds).size !== allowedIds.length) {
        throw new ApiError('输入不符合要求', 422, 'INVALID_INPUT')
      }
      if (key.status === 'revoked') throw new ApiError('该 API Key 不可修改', 409, 'KEY_INACTIVE')
      const availableIds = new Set(keyCatalog().map(item => item.offering_id))
      if (allowedIds?.some(id => !availableIds.has(id) && !oldIds.includes(id))) throw new ApiError('模型不可用', 422, 'MODEL_UNAVAILABLE')
      if (pointsLimit !== undefined) {
        if (pointsLimit === '') key.points_limit = null
        else {
          if (typeof pointsLimit !== 'string' || pointsLimit.length > 128 || !/^\d+(?:\.\d{1,6})?$/.test(pointsLimit)) {
            throw new ApiError('输入不符合要求', 422, 'INVALID_INPUT')
          }
          const limit = parsePoints(pointsLimit)
          if (limit <= 0n || limit > 99999999999999999999n) throw new ApiError('输入不符合要求', 422, 'INVALID_INPUT')
          if (limit < parsePoints(key.consumed_points) + parsePoints(key.reserved_points)) {
            throw new ApiError('积分上限不能低于已消耗和预占积分之和', 422, 'KEY_LIMIT_BELOW_USAGE')
          }
          key.points_limit = formatPoints(limit)
        }
      }
      if (allowedIds !== undefined) {
        keyWhitelists.set(id, [...allowedIds])
        key.allowed_models_count = allowedIds.length
        key.model_access_mode = allowedIds.length ? 'allowlist' : 'all'
      }
    },
    async models() { return page(keyCatalog()) },
    async publicModels() {
      if (browserFlow) return page<PublicModel>(structuredClone(browserFixtureModels))
      return page(availableOfferings().map(item => {
        const quote = buildQuoteSpec(item)
        const price = item.pricing_rule!
        const tokenRates = [
          ['未缓存输入', price.per_1000_uncached_input], ['输出', price.per_1000_output],
          ['缓存读取', price.per_1000_cache_read], ['缓存写入', price.per_1000_cache_write],
        ].flatMap(([label, rate]) => rate === undefined ? [] : [
          `${label} ${formatPoints(parsePoints(rate) * 1000n).replace(/\.?0+$/, '')}`,
        ])
        return {
          id: item.public_model_id, name: item.display_name, capability: item.capability, description: item.public_description || undefined,
          parameters: mockPublishedCapability(item.public_model_id)?.parameters ?? (quote ? structuredClone(quote.spec.parameters) : { messages: {} }),
          price: quote ? { unit: quote.unit, rule: `${quote.rule}；按实际用量结算`, max_points: quote.maxPoints }
            : { unit: price.unit, rule: price.unit === 'token' && tokenRates.length
                ? `每 100 万 Token 参考积分：${tokenRates.join('，')}；按实际用量结算`
                : '按实际用量结算；暂无法提供价格预估' },
        }
      }))
    },
    async publicModel(id: string, signal?: AbortSignal) {
      signal?.throwIfAborted()
      const { items } = await this.publicModels()
      const model = items.find(item => item.id === id)
      if (!model) throw new ApiError('模型不存在或已下架', 404, 'NOT_FOUND')
      return model
    },
    async createKey(alias: string, allowedIds: string[] = [], points_limit: string | null = null, expires_at: string | null = null) {
      if (allowedIds.length > 100 || new Set(allowedIds).size !== allowedIds.length) throw new ApiError('输入不符合要求', 422, 'INVALID_INPUT')
      const availableIds = new Set(keyCatalog().map(item => item.offering_id))
      if (allowedIds.some(id => !availableIds.has(id))) throw new ApiError('模型不可用', 422, 'MODEL_UNAVAILABLE')
      const bytes = crypto.getRandomValues(new Uint8Array(32))
      const secret = `sk-${btoa(String.fromCharCode(...bytes)).replaceAll('+', '-').replaceAll('/', '_').replace(/=+$/, '')}`
      const created = { ...keyList[0], key_id: nextId('key'), alias, points_limit, expires_at, prefix: secret.slice(0, 15), status: 'active', consumed_points: '0.000000', reserved_points: '0.000000', consumed_this_month: '0.000000', allowed_models_count: allowedIds.length, model_access_mode: allowedIds.length ? 'allowlist' as const : 'all' as const }
      keyList.unshift(created)
      keySecrets.set(created.key_id, secret)
      keyWhitelists.set(created.key_id, [...allowedIds])
      return { ...created, secret }
    },
    async keyStatus(id: string, action: 'pause' | 'resume') { const key = keyList.find(item => item.key_id === id && item.status === (action === 'pause' ? 'active' : 'paused')); if (!key) throw new ApiError('资源不存在', 404, 'NOT_FOUND'); key.status = action === 'pause' ? 'paused' : 'active'; return {} },
    async deleteKey(id: string) {
      const key = keyList.find(item => item.key_id === id && item.status !== 'revoked')
      if (!key) throw new ApiError('资源不存在', 404, 'NOT_FOUND')
      key.status = 'revoked'
      keySecrets.delete(id)
      recordOperation('api_key.deleted', 'api_key', id)
      return {}
    },
    async keyUsage(id: string) { return page(id === 'key-demo-001' && !browserFlow ? [{ offering_id: offerings[1].offering_id, public_model_id: offerings[1].public_model_id, jobs: 1, charged_points: '1.000000', refunded_points: '0.000000' }] : []) },
    async keyJobs(_id: string, cursor = '') { return page(cursor ? [] : [{ id: job.id, public_model_id: offerings[1].public_model_id, type: 'image', status: 'succeeded', created_at: now, charged_points: '1.000000', refunded_points: '0.000000' }]) },
    async quoteParameters(id: string) {
      if (browserFlow) return fixtureQuoteParameters(id)
      const spec = availableQuote(id)
      if (!spec) throw new Error('模型报价参数不存在')
      return structuredClone(spec.spec)
    },
    async createQuote(input: QuoteInput) {
      if (browserFlow) {
        requireFixtureSession()
        const spec = fixtureQuoteParameters(input.model_id)
        const count = input.parameters.count
        const video = spec.video_reference_image === true
        if (video ? Object.keys(input.parameters).length !== 1 || typeof count !== 'number' || !Number.isSafeInteger(count) || count < fixtureVideoCount.minimum || count > fixtureVideoCount.maximum : Object.keys(input.parameters).length !== 0) {
          throw new ApiError('报价参数无效', 422)
        }
        const quote: Quote = {
          id: nextId('fixture-quote'), model_id: input.model_id,
          quoted_points: video ? formatPoints(parsePoints(fixturePoints.videoSecond) * BigInt(count)) : fixturePoints.image,
          max_points: browserFixtureModels.find(model => model.id === input.model_id)!.price.max_points,
          expires_at: new Date(Date.now() + 5 * 60000).toISOString(),
        }
        fixtureQuotes.set(quote.id, { quote, parameters: { ...input.parameters } })
        return { ...quote }
      }
      const quote = availableQuote(input.model_id)
      if (!quote) throw new Error('模型报价参数不存在')
      const { spec } = quote
      if (Object.keys(input.parameters).length !== Object.keys(spec.parameters).length) throw new Error('请填写全部报价参数')
      for (const [name, value] of Object.entries(input.parameters)) {
        const param = Object.hasOwn(spec.parameters, name) && spec.parameters[name]
        if (!param || (param.maximum !== undefined && (typeof value !== 'number' || !Number.isFinite(value) || value > param.maximum || (name === 'count' && (!Number.isInteger(value) || value < 1)))) ||
          (param.values && (typeof value !== 'string' || !param.values.includes(value)))) throw new Error('报价参数无效')
      }
      const quoted_points = formatPoints(quote.rate * BigInt(Number(input.parameters.count ?? 1)))
      return { id: nextId('quote'), model_id: input.model_id, quoted_points, max_points: quote.maxPoints, expires_at: new Date(Date.now() + 5 * 60000).toISOString() }
    },
    async submitMediaGeneration(input: MediaGenerationInput, key: string) {
      if (browserFlow) {
        requireFixtureSession()
        const model = browserFixtureModels.find(item => item.id === input.model_id && item.capability === input.capability)
        if (!model) throw new ApiError('模型不可用', 422)
        const replay = fixtureReplay(key, model)
        if (replay) return { job_id: replay }
        const fixtureQuote = fixtureQuotes.get(input.quote_id)
        if (!fixtureQuote || fixtureQuote.quote.model_id !== model.id || Date.parse(fixtureQuote.quote.expires_at) <= Date.now()) {
          throw new ApiError('请先获取有效报价', 422)
        }
        const { prompt, image, ...parameters } = input.body
        if (typeof prompt !== 'string' || !prompt.trim() || (image !== undefined && (typeof image !== 'string' || !image))) throw new ApiError('生成参数无效', 422)
        if (input.capability === 'image_edit' && image === undefined) throw new ApiError('请选择一张参考图片', 422)
        if (Object.keys(parameters).length !== Object.keys(fixtureQuote.parameters).length || Object.entries(parameters).some(([name, value]) => fixtureQuote.parameters[name] !== value)) {
          throw new ApiError('生成参数与报价不一致', 422)
        }
        const id = completeFixtureJob(model, input.capability === 'video_generation' ? 'video' : 'image', parsePoints(fixtureQuote.quote.quoted_points), key)
        fixtureQuotes.delete(input.quote_id)
        return { job_id: id }
      }
      const replay = submittedJobs.get(key)
      if (replay) return { job_id: replay }
      const offering = availableOfferings().find(item => item.public_model_id === input.model_id && item.capability === input.capability)
      if (!offering) throw new Error('模型不可用')
      const id = nextId('job')
      const timestamp = new Date().toISOString()
      userJobs.unshift({ id, type: input.capability === 'video_generation' ? 'video' : 'image', model: offering.display_name, status: 'succeeded', charged_points: '0.000000', actual_charged_points: '0.000000', reserved_points: '0.000000', due_points: '0.000000', created_at: timestamp, updated_at: timestamp, download_available: false })
      submittedJobs.set(key, id)
      recordOperation('generation.submitted', 'generation_job', id)
      return { job_id: id }
    },
    async streamTextGeneration(input: TextGenerationInput, key: string, signal?: AbortSignal) {
      signal?.throwIfAborted()
      if (browserFlow) {
        requireFixtureSession()
        const model = browserFixtureModels.find(item => item.id === input.model_id && item.capability === 'text')
        if (!model) throw new ApiError('模型不可用', 422)
        const id = fixtureReplay(key, model) ?? completeFixtureJob(model, 'text', parsePoints(fixturePoints.text), key)
        return new ReadableStream<Uint8Array>({ start(controller) {
          const encoder = new TextEncoder()
          for (const content of ['浏览器夹具：', '这是模拟文字生成结果，未调用上游。']) {
            const data = JSON.stringify({ choices: [{ delta: { content } }] })
            controller.enqueue(encoder.encode(`data: ${data}\n\n`))
          }
          controller.enqueue(encoder.encode(`event: result\ndata: ${JSON.stringify({ job_id: id, status: 'succeeded' })}\n\n`))
          controller.close()
        } })
      }
      if (!availableOfferings().some(item => item.public_model_id === input.model_id && item.capability === 'text')) throw new Error('模型不可用')
      return new ReadableStream<Uint8Array>({ start(controller) {
        const data = JSON.stringify({ choices: [{ delta: { content: '示例文字生成结果' } }] })
        controller.enqueue(new TextEncoder().encode(`data: ${data}\n\nevent: result\ndata: {}\n\n`))
        controller.close()
      } })
    },
    async operatorModelTestSkillOptions(mode: OperatorConfiguredTestMode, stage?: string, signal?: AbortSignal): Promise<OperatorModelTestSkillOptions> {
      signal?.throwIfAborted()
      requireOperator()
      const stages: OperatorModelTestSkillOptions['stages'] = [
        { id: 'outline', label: '故事大纲', option_kinds: ['story'] },
        { id: 'entities', label: '实体提取', option_kinds: [] },
        { id: 'script', label: '剧本', option_kinds: ['story', 'era', 'art', 'cinema'] },
        { id: 'storyboard', label: '分镜', option_kinds: ['story', 'cinema'] },
        { id: 'derivatives', label: '衍生资产', option_kinds: [] },
        { id: 'asset_prompt', label: '资产图提示词', option_kinds: ['art', 'era'], asset_kinds: ['character', 'scene', 'prop', 'character_derivative', 'scene_derivative', 'prop_derivative'] },
        { id: 'video_prompt', label: '视频提示词精修', option_kinds: ['video_profile', 'story', 'cinema'] },
      ].filter(item => mode.startsWith('text_') || (mode.startsWith('image_') ? item.id === 'asset_prompt' : mode !== 'video_upscale' && item.id === 'video_prompt'))
      if (stage && !stages.some(item => item.id === stage)) throw new ApiError('Skill 阶段或选项不可用', 422, 'MODEL_TEST_SKILL_INVALID')
      const options = (stages.find(item => item.id === stage)?.option_kinds ?? []).flatMap(kind =>
        skillItemsOfKind(kind as SkillCatalogUpload['kind']).filter(item => item.stages.some(entry => entry.id === stage && entry.available))
          .map(item => ({ id: item.id, kind, label: item.label })))
      return { stages, options }
    },
    async operatorModelTestOptions(model: string, signal?: AbortSignal) {
      signal?.throwIfAborted()
      return mockModelTestOptions(model)
    },
    async startOperatorModelTest(request: OperatorModelTestRequest, files: Readonly<Record<string, readonly File[]>>, key: string, signal?: AbortSignal) {
      signal?.throwIfAborted()
      requireOperator()
      const { model_id: model, mode, template_version: version, parameters, stream, skill, template, candidate_channel: candidate } = request
      const text = mode.startsWith('text_')
      if (stream !== undefined && (!text || typeof stream !== 'boolean')) throw new ApiError('测试方式或输入不符合配置', 422, 'MODEL_TEST_INPUT_INVALID')
      const signature = JSON.stringify([model, mode, version, parameters, stream === false, skill, template, candidate, Object.entries(files).map(([field, entries]) => [field, entries.map(file => [file.name, file.type, file.size, file.lastModified])])])
      const existing = operatorTests.get(key)
      if (existing) {
        if (operatorTestInputs.get(key) !== signature) throw new ApiError('幂等键已用于其他请求', 409)
        return mockTestReceipt(existing)
      }
      if (candidate && (!template || candidate !== 'aicost' || !(await this.upstreamModelVisibility()).model_ids.includes(model))) {
        throw new ApiError('所选渠道的临时模型不可测试', 422, 'MODEL_TEST_INPUT_INVALID')
      }
      const options = candidate ? undefined : mockModelTestOptions(model)
      if (!template && version !== options?.template_version) throw new ApiError('能力配置已变更，请重试', 409, 'MODEL_TEST_TEMPLATE_UNAVAILABLE')
      if (template && template.model_id !== model) throw new ApiError('能力配置与模型不符', 422, 'MODEL_TEST_INPUT_INVALID')
      const capability = (template ? editingTestForms(template) : options?.capabilities ?? []).find(item => item.id === mode)
      if (!capability || typeof parameters.prompt !== 'string' || !parameters.prompt.trim() ||
        Object.keys(parameters).some(name => !capability.parameters.some(field => field.name === name)) ||
        Object.keys(files).some(name => !capability.inputs.some(input => input.name === name)) ||
        capability.inputs.some(input => {
          const selected = files[input.name] ?? []
          return input.required && !selected.length || selected.length > input.max_count || selected.some(file => !input.mime_types.includes(file.type) || !file.size || file.size > input.max_bytes)
        })) throw new ApiError('测试方式或输入不符合配置', 422, 'MODEL_TEST_INPUT_INVALID')
      if (skill) {
        const { stages, options: skillItems } = await this.operatorModelTestSkillOptions(mode, skill.stage, signal)
        const selectedStage = stages.find(item => item.id === skill.stage)
        const kinds = (skill.option_ids ?? []).map(id => skillItems.find(item => item.id === id)?.kind)
        if (!selectedStage || kinds.some(kind => !kind) || new Set(kinds).size !== kinds.length ||
          (selectedStage.asset_kinds ? !selectedStage.asset_kinds.includes(skill.asset_kind ?? '') : !!skill.asset_kind) ||
          (skill.source_mode !== undefined && (skill.stage !== 'script' || skill.source_mode !== 'script'))) {
          throw new ApiError('Skill 阶段或选项不可用', 422, 'MODEL_TEST_SKILL_INVALID')
        }
      }
      const receipt: OperatorModelTest = {
        id: nextId('operator-model-test'), model_id: model, mode, status: 'succeeded', template_version: version,
        route: options?.routes?.[mode], ...(template ? { unsaved_configuration: true } : {}),
        ...(skill ? { skill_applied: true } : {}),
        ...(text ? { stream: stream ?? true, ...(skill ? {} : { text: '这是模拟文字结果，未调用上游。' }) } : {}),
        media_ready: !text && !skill, billing: { status: 'unavailable' },
      }
      operatorTests.set(key, receipt)
      operatorTestInputs.set(key, signature)
      return mockTestReceipt(receipt)
    },
    async operatorModelTestAttempt(key: string, signal?: AbortSignal) {
      signal?.throwIfAborted()
      return mockTestReceipt(operatorTests.get(key))
    },
    async operatorModelTest(id: string, signal?: AbortSignal) {
      signal?.throwIfAborted()
      return mockTestReceipt([...operatorTests.values()].find(test => test.id === id))
    },
    async operatorModelTestMedia(id: string, type: 'image' | 'video', signal?: AbortSignal) {
      signal?.throwIfAborted()
      const receipt = mockTestReceipt([...operatorTests.values()].find(test => test.id === id))
      if (!receipt.media_ready || !receipt.mode.startsWith(`${type}_`)) throw new ApiError('暂无可下载结果', 404)
      const [filename, contentType] = type === 'image' ? ['image.png', 'image/png'] : ['video.mp4', 'video/mp4']
      const response = await fetch(`/model-test-fixtures/${filename}`, { credentials: 'omit', redirect: 'error', signal })
      const blob = await response.blob()
      if (!response.ok || blob.type !== contentType || !blob.size) throw new ApiError('无法读取模拟结果', 502)
      return blob
    },
    async usageDashboard(window: UsageWindow, keyID = '', signal?: AbortSignal) {
      if (domain !== 'user') throw new ApiError('仅用户可查看创作概览', 403)
      requireFixtureSession(); signal?.throwIfAborted()
      if (keyID && !keyList.some(key => key.key_id === keyID)) throw new ApiError('API Key 不存在', 404)
      return mockUsageReport(window, keyID, keyList.map(key => ({ key_id: key.key_id, alias: key.alias, status: key.status })), !browserFlow)
    },
    async usageDetails(filter: UsageDetailFilter, cursor = '', signal?: AbortSignal) {
      if (domain !== 'user') throw new ApiError('仅用户可查看创作概览', 403)
      requireFixtureSession(); signal?.throwIfAborted()
      return mockUsageDetails(filter, keyList.map(key => ({ key_id: key.key_id, alias: key.alias, status: key.status })), !browserFlow, cursor)
    },
    async usageAlerts(signal?: AbortSignal): Promise<UsageAlerts> {
      if (domain !== 'user') throw new ApiError('仅用户可查看创作概览', 403)
      requireFixtureSession(); signal?.throwIfAborted()
      return { items: [], truncated: false }
    },
    async userOverview(days: OverviewRange, timezone: string, signal?: AbortSignal) {
      if (domain !== 'user') throw new ApiError('仅用户可查看创作概览', 403)
      requireFixtureSession()
      signal?.throwIfAborted()
      if (days !== 7 && days !== 30) throw new ApiError('仅支持 7 或 30 天', 422)
      let formatter: Intl.DateTimeFormat
      try { formatter = new Intl.DateTimeFormat('en', { timeZone: timezone || BUSINESS_TIME_ZONE, year: 'numeric', month: '2-digit', day: '2-digit' }) }
      catch { throw new ApiError('无效时区', 422) }
      const dateKey = (value: Date) => {
        const parts = Object.fromEntries(formatter.formatToParts(value).map(part => [part.type, part.value]))
        return `${parts.year}-${parts.month}-${parts.day}`
      }
      const today = Date.parse(dateKey(new Date()))
      const rows = new Map<string, UserOverviewDay>()
      for (let offset = days - 1; offset >= 0; offset--) {
        const date = new Date(today - offset * 86_400_000).toISOString().slice(0, 10)
        rows.set(date, { date, text: 0, image: 0, video: 0, charged_points: zeroPoints, refunded_points: zeroPoints, net_points: zeroPoints })
      }
      for (const task of userJobs) {
        const day = rows.get(dateKey(new Date(task.created_at)))
        if (!day) continue
        day[task.type]++
        const charged = parsePoints(day.charged_points) + parsePoints(task.actual_charged_points ?? zeroPoints)
        day.charged_points = day.net_points = formatPoints(charged)
      }
      return { days: [...rows.values()] }
    },
    async generations(type = '', cursor = '', status = '', downloadable = false, limit = 20, _signal?: AbortSignal, { includeSummary, apiKeyId }: GenerationListOptions = {}) {
      // Browser fixture tasks are submitted through the account session.
      const scope = userJobs.filter(item => (!apiKeyId || apiKeyId === 'none') && (!type || (type === 'media' ? item.type === 'image' || item.type === 'video' : item.type === type)))
      const result = generationPage(scope.filter(item => !downloadable || item.download_available), status, cursor, limit, true)
      if (!includeSummary && apiKeyId === undefined) return result
      return { ...result, summary: {
        all: scope.length,
        in_progress: scope.filter(item => !item.download_available && item.result_state !== 'expired' && ['reserved', 'submitting', 'queued', 'running', 'settlement_pending'].includes(item.status)).length,
        download_available: scope.filter(item => item.download_available).length,
        unfinished: scope.filter(item => ['failed', 'submit_unknown', 'expired'].includes(item.status)).length,
      } }
    },
    async generation(id: string, _signal?: AbortSignal) {
      const item = userJobs.find(item => item.id === id)
      if (!item) throw new Error('任务不存在')
      return item
    },
    generationImage: (id: string, signal?: AbortSignal) => fixtureContent(id, 'image', signal),
    generationVideo: (id: string, signal?: AbortSignal) => fixtureContent(id, 'video', signal),
    async adminOverview() {
      if (domain !== 'admin') throw new ApiError('仅运营人员可查看运营总览', 403)
      // This fixture has no aggregation worker or system sampler.
      return { stats: null, host: null, queue: null }
    },
    async adminOverviewAiPressure(signal?: AbortSignal): Promise<AdminOverviewAiPressure> {
      if (domain !== 'admin') throw new ApiError('仅运营人员可查看 AI 接口压力', 403)
      requireFixtureSession()
      signal?.throwIfAborted()
      const sampled = Date.now()
      const bucket = Math.floor(sampled / 5_000) * 5_000
      const points = [6, 4, 7, 5, 3, 6, 8, 2, 4, 3, 1]
      return {
        scope: 'local_process', sampled_at: new Date(sampled).toISOString(),
        active: { text: 3, image: 2, video: 1, total: 6 },
        peak: 8, requests: 80, p95_ms: 2_480, timeout_rate: 0.025,
        trend: Array.from({ length: 60 }, (_, index) => ({ time: new Date(bucket - (59 - index) * 5_000).toISOString(), active: points[(59 - index) % points.length] })),
      }
    },
    async triggerAdminWorker() { throw new ApiError('开发模拟数据不支持控制 Worker', 503, 'WORKER_CONTROL_UNAVAILABLE') },
    async restartAdminWorker() { throw new ApiError('开发模拟数据不支持控制 Worker', 503, 'WORKER_CONTROL_UNAVAILABLE') },
    async adminGenerations(filters: AdminGenerationFilters = {}, cursor = '') {
      const { download_available: _, updated_at: __, ...summary } = job
      const item = { ...summary, username: adminUser.username, refundable: parsePoints(job.refunded_points) < parsePoints(job.actual_charged_points), upstream_consume_raw: '0.4', upstream_refund_raw: '0' }
      const from = filters.from ? businessFilterInstant(filters.from) : -Infinity
      const to = filters.to ? businessFilterInstant(filters.to) : Infinity
      const scope = [item, { ...unknownJob }].filter(task => (!filters.username || filters.username.toLowerCase() === task.username) && (!filters.model_id || filters.model_id === task.model_id) && (!filters.type || filters.type === task.type) && Date.parse(task.created_at) >= from && Date.parse(task.created_at) < to)
      const scopedTasks = filters.status === 'expired' ? scope.filter(task => task.status === 'expired') : scope
      return generationPage(scopedTasks.map(task => task.status === 'expired' ? { ...task, status: 'failed' } : task), filters.status === 'expired' ? 'failed' : filters.status ?? '', cursor)
    },
    async adminMediaDetail(id: string, _signal?: AbortSignal) {
      if (domain !== 'admin') throw new ApiError('仅运营人员可查看运营任务', 403)
      requireFixtureSession()
      if (job.id !== id) throw new ApiError('任务不存在', 404)
      return { id, type: job.type }
    },
    async refundGeneration(id: string, reason: string) {
      if (domain !== 'admin') throw new ApiError('仅运营人员可退还积分', 403)
      requireFixtureSession()
      if (![...reason.trim()].length || [...reason.trim()].length > 256) throw new ApiError('请输入有效的退还原因', 422)
      if (job.id !== id) throw new ApiError('任务不存在', 404)
      const remaining = parsePoints(job.actual_charged_points) - parsePoints(job.refunded_points)
      if (remaining > 0n) {
        job.refunded_points = job.actual_charged_points
        balance += remaining; totalConsumed -= remaining; walletVersion++
        recordOperation('generation.refunded', 'generation_job', id)
      }
      return { id, refunded_points: job.refunded_points, refund_amount: formatPoints(remaining), replayed: remaining === 0n }
    },
    async closeGeneration(id: string, reason: string): Promise<AdminGenerationClose> {
      if (domain !== 'admin') throw new ApiError('资源不存在', 404)
      requireFixtureSession()
      const length = [...reason.trim()].length
      if (!length || length > 256) throw new ApiError('请输入有效的结束原因', 422)
      if (id === job.id) throw new ApiError('该任务当前不能结束', 409, 'GENERATION_NOT_CLOSABLE')
      if (id !== unknownJob.id) throw new ApiError('任务不存在', 404)
      const replayed = unknownJob.status_reason === 'operator_closed'
      unknownJob.status = 'expired'
      unknownJob.status_reason = 'operator_closed'
      if (!replayed) recordOperation('generation.closed', 'generation_job', id)
      return { id, status: 'expired', status_reason: 'operator_closed', replayed }
    },
    async modelReviewGaps() { return page(offerings.map(item => modelPreflight(item.offering_id)).filter(item => item.missing.length)) },
    async pendingModelSnapshots() { return page([{ id: 'snapshot-pending', catalog_version: 'demo-v1', sha256: 'mock-only', model_count: 2, offering_count: 2, fetched_at: now }]) },
    async modelPreflight(id: string) { return modelPreflight(id) },
    async draftModelProbePlan(id: string) { return draftModelProbePlan(id) },
    async draftModelProbeReceipt(id: string, key: string) {
      const previous = domain === 'admin' ? draftProbes.get(JSON.stringify([id, key])) : undefined
      if (!previous) throw new ApiError('未找到原实测凭据', 404)
      return previous.receipt
    },
    async runDraftModelProbe(id: string, priceVersionId: string, key: string) {
      if (domain !== 'admin') throw new ApiError('仅运营人员可发起草稿诊断', 403)
      const attempt = JSON.stringify([id, key])
      const previous = draftProbes.get(attempt)
      if (previous) {
        if (previous.priceVersionId !== priceVersionId) throw new ApiError('实测编号与报价版本不匹配', 409)
        return previous.receipt
      }
      const plan = draftModelProbePlan(id)
      if (priceVersionId !== plan.price_version_id) throw new ApiError('实测对应的报价已更新', 409)
      const offering = offerings.find(item => item.offering_id === id)!
      const testId = nextId('draft-test'), requestId = nextId('draft-request')
      const receipt: DraftModelProbeResult = { status: 'verified', test_id: testId, request_id: requestId }
      draftProbes.set(attempt, { priceVersionId, receipt })
      testEvidence.set(id, {
        sourceSnapshotId: plan.snapshot_id, modelId: plan.model_id, offeringVersion: offering.version,
        capability_id: nextId('capability'), test_id: testId, requestIds: new Set([requestId]),
      })
      offering.test_total++
      offering.test_passed++
      return receipt
    },
    async importModelTest(id: string, input: ModelTestImport) {
      const offering = offerings.find(item => item.offering_id === id)
      if (!offering || offering.source_snapshot_id !== input.source_snapshot_id || !hasSourceModel(offering) || !input.usage_reconciled || !input.result_verified) throw new Error('实测证据无效')
      const existing = testEvidence.get(id)
      const requestIds = testEvidence.get(id)?.requestIds ?? new Set<string>()
      const capability = 'capability_id' in input ? undefined : input.capability
      if ('capability_id' in input ? existing?.capability_id !== input.capability_id : existing || !input.capability.contract_passed) throw new Error('能力契约不匹配')
      if (!input.upstream_request_id.trim() || !input.source_reference.trim() || !input.evidence_summary.trim() ||
        !Number.isFinite(Date.parse(input.tested_at))) throw new Error('实测证据无效')
      if (requestIds.has(input.upstream_request_id)) throw new Error('上游请求已登记')
      requestIds.add(input.upstream_request_id)
      const result = { capability_id: capability ? nextId('capability') : existing!.capability_id, test_id: nextId('test') }
      testEvidence.set(id, {
        ...result, sourceSnapshotId: offering.source_snapshot_id, modelId: offering.model_id, requestIds,
      })
      offering.test_total++
      offering.test_passed++
      return result
    },
    async upstreamModels() { return page([{ id: snapshotId, catalog_version: 'demo-v1', source_scope: AICOST_PRIMARY_SCOPE, sha256: 'mock-only', model_count: 5, fetched_at: now }]) },
    async upstreamChannels() { return page([{ id: 'aicost', name: 'AICost', adapter: 'aicost', credential_scope: AICOST_PRIMARY_SCOPE }]) },
    async addChannelModel(input: PriceDraftInput, channel: string) {
      if (channel !== 'aicost' || input.expected_version !== 0) throw new ApiError('模型来源无效', 422)
      const digest = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(`aicost\u0000${AICOST_PRIMARY_SCOPE}\u0000${input.model_id}`))
      const id = 'mdl-' + Array.from(new Uint8Array(digest).subarray(0, 16), byte => byte.toString(16).padStart(2, '0')).join('')
      if (offerings.some(item => item.model_id === input.model_id && item.public_model_id !== id)) throw new ApiError('模型已有平台配置', 409)
      return mock.saveUpstreamPriceDraft(id, input)
    },
    async addOperatorDeclaredModel(input: { model_id: string; protocol: string; billing_group: string; markup_percent: string; upstream_usd?: string; billing_unit?: 'request' | 'second' }, channel: string) {
      if (channel !== 'aicost' || offerings.some(item => item.model_id === input.model_id)) throw new ApiError('模型已有平台配置或渠道无效', 409)
      const digest = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(`aicost\u0000${AICOST_PRIMARY_SCOPE}\u0000${input.model_id}`))
      const id = 'mdl-' + Array.from(new Uint8Array(digest).subarray(0, 16), byte => byte.toString(16).padStart(2, '0')).join('')
      const capability = ({ openai_images: 'image_generation', openai_image_edit: 'image_edit', openai_videos: 'video_generation' } as Record<string, string>)[input.protocol] ?? 'text'
      const price = input.upstream_usd ? Number(input.upstream_usd) * (1 + Number(input.markup_percent) / 100) : undefined
      const pricing_rule = price === undefined ? { unit: 'tiered' as const } : input.billing_unit === 'second' ? { unit: 'second' as const, per_second: price.toFixed(6) } : { unit: 'request' as const, per_request: price.toFixed(6) }
      const item: UpstreamOffering = { public_model_id: id, offering_id: nextId('offering'), model_id: input.model_id, display_name: input.model_id, capability,
        credential_scope: AICOST_PRIMARY_SCOPE, source_snapshot_id: nextId('manual-source'), manual_source: true, status: 'draft', version: 1, available: false, pricing_rule,
        ledger_only: capability === 'text', group: input.billing_group, price_multiplier: '1', test_passed: 0, test_total: 0,
        aicost_billing: { group: input.billing_group, markup_percent: input.markup_percent, quota_per_usd: 500000, points_per_usd: '1', evidence_reference: '' } }
      offerings.push(item)
      return { ...item, price_version_id: mockPriceVersionId(item), upstream_reference: { snapshot_id: item.source_snapshot_id, group: input.billing_group, price_multiplier: '1', aicost_billing: item.aicost_billing } }
    },
    async syncUpstreamModels() { snapshotId = nextId('snapshot'); return { snapshot_id: snapshotId, catalog_version: 'demo-v1', model_count: 5, published_automatically: false as const } },
    async upstreamModelCatalog(id: string) {
      if (id !== snapshotId) throw new Error('目录快照不存在')
      return { ...catalog, default_price_multiplier: upstreamMarkup.price_multiplier, default_markup_percent: upstreamMarkup.markup_percent, cny_per_usd: '1' }
    },
    async upstreamMarkup() { return upstreamMarkup },
    async saveUpstreamMarkup(markup: string) {
      if (markup.length > 60 || !/^(0|[1-9]\d*)(\.\d+)?$/.test(markup)) throw new Error('加价百分比无效')
      const [whole, fraction = ''] = markup.split('.')
      const trimmedFraction = fraction.replace(/0+$/, '')
      const divisor = 10n ** BigInt(fraction.length + 2)
      const numerator = divisor + BigInt(whole + fraction)
      const decimals = (numerator % divisor).toString().padStart(fraction.length + 2, '0').replace(/0+$/, '')
      upstreamMarkup = {
        markup_percent: trimmedFraction ? `${whole}.${trimmedFraction}` : whole,
        price_multiplier: decimals ? `${numerator / divisor}.${decimals}` : String(numerator / divisor),
      }
      return upstreamMarkup
    },
    async upstreamModelChanges() {
      const changes = catalogChanges.filter(change => !acknowledgedChanges.has(change.id!) &&
        (change.kind !== 'added' || !offerings.some(item => item.model_id === change.model_id)))
        .map(change => change.kind === 'added' ? { ...change, snapshot_id: snapshotId } : change)
      return { current_snapshot_id: snapshotId, previous_snapshot_id: 'snapshot-demo-previous', changes }
    },
    async acknowledgeModelChange(id: string) { acknowledgedChanges.add(id) },
    async upstreamModelStatistics() { return { window_minutes: 1440, models: [] } },
    async upstreamModelVisibility() { return { model_ids: [...Object.values(catalog).flat().map(model => model.model_id), 'demo-unconfirmed'] } },
    async capabilityPresets() { requireOperator(); return { schema_version: 1, items: structuredClone(capabilityPresets) } },
    async capabilitySuggestion(model: string, snapshot: string) { requireOperator(); return structuredClone(mockCapabilitySuggestion(model, snapshot)) },
    async capabilityDraft(model: string): Promise<CapabilityDraft> { return structuredClone({ ...mockCapabilityDraft(model), status: 'draft' }) },
    async saveCapabilityDraft(model: string, expectedVersion: number, template: CapabilityTemplate, expectedStatus?: CapabilitySaveStatus, publicDescription?: string): Promise<CapabilityDraft> {
      const current = mockCapabilityDraft(model)
      if (expectedVersion !== current.version || expectedStatus && expectedStatus !== current.status) {
        throw new ApiError('模板版本或上架状态已变化，请重新加载后保存。', 409, 'TEMPLATE_VERSION_CONFLICT')
      }
      if (template.model_id !== model || template.schema_version !== 1 || !template.capabilities.length) {
        throw new ApiError('请至少配置一项可用能力。', 422, 'INVALID_CAPABILITY_TEMPLATE')
      }
      const offering = offerings.find(item => item.public_model_id === model)
      const description = publicDescription?.replaceAll('\r\n', '\n').trim()
      if (description !== undefined && (!offering || Array.from(description).length > 1000)) throw new ApiError('公开说明无效', 422)
      const saved: CapabilityDraft = { ...current, version: expectedVersion + 1, source: 'saved', template: structuredClone(template) }
      capabilityDrafts.set(model, saved)
      if (saved.status === 'published') liveTemplates.set(model, saved.template)
      if (description !== undefined && offering) offering.public_description = description
      return structuredClone({ ...saved, public_description: description })
    },
    async upstreamOfferings() {
      return { items: offerings.map(item => ({
        ...item, fixed_group: item.price_multiplier ? undefined : fixedGroups.get(item.model_id),
        configuration_version: capabilityDrafts.get(item.public_model_id)?.version,
        previously_published: previouslyPublishedOfferings.has(item.offering_id),
        published_capability: item.status === 'published' ? mockPublishedCapability(item.public_model_id) : undefined,
        available: isAvailable(item), ...mockReadiness(item),
      })) }
    },
    async saveUpstreamPublicDescription(id: string, description: string) {
      const offering = offerings.find(item => item.offering_id === id && ['draft', 'unpublished', 'published'].includes(item.status))
      if (!offering) throw new ApiError('模型不存在', 404, 'NOT_FOUND')
      offering.public_description = description.replaceAll('\r\n', '\n').trim()
      recordOperation('model.public_description_updated', 'model_offering', id)
      return { public_description: offering.public_description }
    },
    async saveUpstreamPriceDraft(id: string, input: PriceDraftInput) {
      const existing = offerings.find(item => item.public_model_id === id)
      if (input.apply_to_published) {
        const billing = existing?.aicost_billing
        const oldRule = existing?.pricing_rule
        if (!existing || existing.status !== 'published' || !mockReadiness(existing).price_ready || !billing || !oldRule || !existing.price_multiplier ||
          !input.reuse_price_source || input.expected_version !== existing.version || input.snapshot_id !== existing.source_snapshot_id ||
          input.model_id !== existing.model_id || input.capability !== existing.capability || input.media_input_transport || input.pricing_rule || input.aicost_billing || input.group ||
          !!input.ledger_only !== !!existing.ledger_only || input.text_wire_protocol !== existing.text_wire_protocol) {
          throw new ApiError('模型状态、报价版本或价源不匹配，请刷新后重新打开售价。', 409, 'PRICE_DRAFT_CONFLICT')
        }
        const percent = input.markup_percent ?? ''
        const [whole, fraction = ''] = percent.split('.')
        if (percent.length > 60 || !/^(0|[1-9]\d*)(\.\d+)?$/.test(percent)) throw new Error('加价百分比无效')
        const scale = 100n * 10n ** BigInt(fraction.length)
        const factor = scale + BigInt(whole + fraction)
        const previous = billing.markup_percent ?? billing.channel_markups?.[existing.group ?? '']
        const base = previous === undefined ? parsePoints(existing.price_multiplier) : parsePoints(previous) + 100000000n
        const baseScale = previous === undefined ? 1000000n : 100000000n
        const rule = { ...oldRule }
        for (const field of Object.keys(rule) as (keyof Omit<typeof rule, 'unit'>)[]) {
          if (String(field) === 'unit' || rule[field] === undefined) continue
          const numerator = parsePoints(rule[field]!) * factor * baseScale
          const denominator = scale * base
          rule[field] = formatPoints((numerator + denominator - 1n) / denominator)
        }
        const savedBilling = { ...billing, markup_percent: percent, channel_markups: undefined }
        Object.assign(existing, { version: existing.version + 1, pricing_rule: rule, aicost_billing: savedBilling })
        return { ...existing, price_version_id: mockPriceVersionId(existing), upstream_reference: { group: existing.group, price_multiplier: existing.price_multiplier, aicost_billing: savedBilling } }
      }
      if (input.snapshot_id !== snapshotId || (existing && !['draft', 'unpublished'].includes(existing.status)) || input.expected_version !== (existing?.version ?? 0)) throw new Error('报价版本冲突，请刷新后重试')
      const model = Object.values(catalog).flat().find(model => model?.model_id === input.model_id)
      if (!model) throw new Error('模型目录中不存在该模型')
      const markup = input.markup_percent ?? (input.aicost_billing || input.pricing_rule || input.group ? undefined : upstreamMarkup.markup_percent)
      const previousBilling = existing?.aicost_billing
      const billing = markup === undefined ? input.aicost_billing : {
        points_per_usd: '1',
        quota_per_usd: previousBilling?.quota_per_usd ?? 500000,
        evidence_reference: previousBilling?.evidence_reference ?? 'demo',
        group: undefined,
        channel_markups: undefined,
      }
      const unit = model.billing_unit
      const capability = existing?.capability ?? model.capability
      if (!billing || input.pricing_rule || !capability || !unit || (id !== model.model_id && !/^mdl-[0-9a-f]{32}$/.test(id)) ||
        (existing && existing.model_id !== model.model_id) || !billing.evidence_reference.trim() ||
        (input.group && input.group !== billing.group)) {
        throw new Error('上游计费配置无效')
      }
      if (previousBilling && ((markup === undefined && billing.points_per_usd !== previousBilling.points_per_usd) || billing.quota_per_usd !== previousBilling.quota_per_usd)) {
        throw new Error('该售价已确认积分换算参数')
      }
      const points = parsePoints(billing.points_per_usd)
      if (points <= 0n) throw new Error('积分换算率须大于零')
      if (!Number.isSafeInteger(billing.quota_per_usd) || billing.quota_per_usd <= 0) throw new Error('额度换算率须为正整数')

      const rateField = { token: 'per_1000_uncached_input', request: 'per_request', second: 'per_second', image: 'per_image' } as const
      const channels = model.channel_prices ?? []
      const markups = Object.entries(billing.channel_markups ?? {})
      if (markups.some(([group, value]) => !channels.some(channel => channel.group === group) ||
        value.length > 60 || !/^(0|[1-9]\d*)(\.\d+)?$/.test(value))) throw new Error('上游分组加价无效')
      const compareGroup = (a: string, b: string) => a < b ? -1 : Number(a > b)
      const priced = unit === 'tiered' ? [] : channels.flatMap(channel => {
        const rate = channel.usd_rates?.[rateField[unit]]
        return rate === undefined ? [] : [{ channel, rate: parsePoints(rate) }]
      })
      priced.sort((a, b) => a.rate === b.rate ? compareGroup(a.channel.group, b.channel.group) : (a.rate < b.rate ? -1 : 1))
      const billingChannel = unit === 'tiered' ? [...channels].sort((a, b) => compareGroup(a.group, b.group))[0] : priced[0]?.channel
      if (!billingChannel) throw new Error('当前目录中没有可用渠道')
      const { group, usd_rates: rates = {} } = billingChannel
      const scale = 1000000n
      const percent = markup ?? markups.find(([key]) => key === group)?.[1] ?? upstreamMarkup.markup_percent
      if (percent.length > 60 || !/^(0|[1-9]\d*)(\.\d+)?$/.test(percent)) throw new Error('加价百分比无效')
      const [whole, fraction = ''] = percent.split('.')
      const percentScale = 10n ** BigInt(fraction.length)
      const factorScale = 100n * percentScale
      const factor = factorScale + BigInt(whole + fraction)
      const multiplierFraction = (factor % factorScale).toString().padStart(fraction.length + 2, '0').replace(/0+$/, '')
      const multiplier = multiplierFraction ? `${factor / factorScale}.${multiplierFraction}` : String(factor / factorScale)
      const quotaNumerator = unit === 'token' ? 500000n : 1n
      const quotaDenominator = unit === 'token' ? BigInt(billing.quota_per_usd) : 1n
      const convert = (rate: string | undefined) => {
        const numerator = parsePoints(rate ?? '') * points * factor * quotaNumerator
        const denominator = scale * factorScale * quotaDenominator
        if (numerator % denominator !== 0n) throw new Error('换算结果超出六位小数精度')
        return formatPoints(numerator / denominator)
      }
      const rule = unit === 'tiered' ? { unit } : unit === 'token' ? {
        unit, per_1000_uncached_input: convert(rates.per_1000_uncached_input),
        per_1000_output: convert(rates.per_1000_output), per_1000_cache_read: convert(rates.per_1000_cache_read),
        per_1000_cache_write: convert(rates.per_1000_cache_write),
      } : { unit, [rateField[unit]]: convert(rates[rateField[unit]]) }
      const savedBilling = {
        group, points_per_usd: billing.points_per_usd, quota_per_usd: billing.quota_per_usd, evidence_reference: billing.evidence_reference,
        ...(markups.length ? { channel_markups: Object.fromEntries(markups) } : {}),
        ...(markup !== undefined ? { markup_percent: markup } : {}),
      }
      const result: UpstreamOffering = {
        offering_id: existing?.offering_id ?? nextId('offering'), source_snapshot_id: input.snapshot_id, public_model_id: id,
        status: existing?.status ?? 'draft', available: false, version: input.expected_version + 1,
        model_id: model.model_id, display_name: model.model_id, capability, credential_scope: AICOST_PRIMARY_SCOPE,
        pricing_rule: rule, aicost_billing: savedBilling, group, price_multiplier: multiplier,
        test_passed: existing?.test_passed ?? 0, test_total: existing?.test_total ?? 0,
      }
      if (existing) Object.assign(existing, result)
      else offerings.push(result)
      return { ...result, price_version_id: mockPriceVersionId(result), upstream_reference: { group, price_multiplier: multiplier, aicost_billing: savedBilling } }
    },
    async removeUpstreamDraft(id: string) {
      requireOperator()
      const position = offerings.findIndex(item => item.offering_id === id)
      if (position < 0) throw new ApiError('模型记录不存在', 404)
      const item = offerings[position]
      if (item.status === 'retired') return
      if (!['draft', 'unpublished'].includes(item.status) || item.listed_only) throw new ApiError('无法移除该模型，请刷新并确认模型已下架。', 409, 'MODEL_DRAFT_REMOVAL_BLOCKED')
      item.status = 'retired'
      item.available = false
      delete item.current_configuration_revision
      delete item.pricing_rule
      delete item.public_description
      capabilityDrafts.delete(item.public_model_id)
      liveTemplates.delete(item.public_model_id)
    },
    async setUpstreamOfferingEnabled(id: string, enabled: boolean) {
      const offering = offerings.find(item => item.offering_id === id)
      if (!offering) throw new Error('模型报价不存在')
      if (enabled && !isAvailable(offering)) {
        if (offering.status === 'retired') throw new Error('该模型无法上架')
        if (!offering.pricing_rule) throw new Error('请先保存平台售价')
        if (!offering.current_configuration_revision && (!hasSourceModel(offering) || !standardModelBinding(offering))) throw new Error('上游目录中没有对应原始模型')
        if (!mockReadiness(offering).can_publish) throw new ApiError('请先确认售价和调用配置有效', 409, 'OFFERING_PRICE_REQUIRED')
        offering.status = 'published'
        previouslyPublishedOfferings.add(id)
        offering.listed_only = offering.manual_source && offering.capability !== 'text' && offering.pricing_rule?.unit === 'tiered'
        offering.available = !offering.listed_only
        const saved = capabilityDrafts.get(offering.public_model_id)
        if (saved) liveTemplates.set(offering.public_model_id, saved.template)
      } else if (!enabled && offering.status === 'published') {
        offering.status = 'unpublished'
        offering.available = false
        offering.listed_only = false
      }
      return {}
    },
  }
  return mock as unknown as ApiClient
}
