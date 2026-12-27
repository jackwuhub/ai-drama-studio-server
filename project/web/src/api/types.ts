export type Domain = 'user' | 'admin'

export interface Profile { id?: string; account?: string; username?: string; created_at?: string; status?: string; invite_code?: string; [field: string]: unknown }
export interface LoginResult { access_token: string; expires_in?: number; refresh_token?: string; browser_session?: string; user?: Profile; operator?: Profile }
export interface Page<T> { items: T[]; next_cursor?: string }
export interface GenerationSummary { all: number; in_progress: number; download_available: number; unfinished: number }
export interface GenerationListOptions { includeSummary?: boolean; apiKeyId?: string }
export interface GenerationPage<T> extends Page<T> { status_counts: Record<string, number>; summary?: GenerationSummary }
export type OverviewRange = 7 | 30
export interface UserOverviewDay {
  date: string
  text: number
  image: number
  video: number
  charged_points: string
  refunded_points: string
  net_points: string
}
export interface UserOverview { days: UserOverviewDay[] }
export type UsageWindow = '24h' | '7d'
export interface UsageMetrics { calls: number; charged_points: string; refunded_points: string; net_points: string }
export interface UsageSeries { model_id: string | null; model_name: string; other: boolean; model_filter?: string }
export interface UsageBucket {
  start: string; end: string; source: 'snapshot' | 'live' | 'missing'
  metrics: UsageMetrics | null
  api_calls: number | null
  key_calls?: { key_id: string; alias: string; calls: number }[] | null
  series: { model_id: string | null; metrics: UsageMetrics }[]
}
export interface UsagePeriod {
  start: string; end: string; complete: boolean; totals: UsageMetrics | null; api: UsageMetrics | null
  model_count?: number | null
  trend: UsageBucket[]
  models: { model_id: string; model_name: string; metrics: UsageMetrics }[]
  keys: { key_id: string; alias: string; metrics: UsageMetrics }[]
}
export interface UsageDashboard {
  timezone: string; window: UsageWindow; as_of: string; series: UsageSeries[]
  key_options: { key_id: string; alias: string; status: string }[]
  current: UsagePeriod; previous: UsagePeriod
}
export type UsageDetailKind = 'calls' | 'points'
export interface UsageDetailFilter {
  kind: UsageDetailKind
  start: string
  end: string
  model_id?: string
  model_filter?: string
  key_id?: string
}
export interface UsageDetailItem {
  kind: UsageDetailKind
  job_id?: string
  occurred_at: string
  model_id?: string
  model?: string
  key_alias?: string
  type?: string
  status?: string
  entry_type?: 'charge' | 'refund'
  points?: string
}
export interface InviteCode { id: string; prefix: string; note?: string; status: string; created_at: string; invited_count: number }
export interface CreatedInviteCode extends InviteCode { secret: string }
export interface Referral { user_id: string; account: string; bound_at: string }
export interface AdminReferral { upstream_user_id: string; upstream_account: string; downstream_user_id: string; downstream_account: string; bound_at: string }
export interface AdminReferralFilters { upstream_username?: string; from?: string; to?: string }
export interface Wallet { available_points: string; reserved_points: string; version: number }
export type TaskSettlementStatus = 'not_applicable' | 'processing' | 'awaiting_evidence' | 'awaiting_bill' | 'pending' | 'settled' | 'failed'
export type TaskSettlementWireStatus = TaskSettlementStatus | 'charged' | 'not_charged' | 'unknown' | 'response_incomplete'
export type AdminBillingStage = 'awaiting_calculation' | 'awaiting_accounting' | 'settled' | 'failed' | 'not_applicable'
export type TaskDeliveryStatus = 'pending' | 'delivered' | 'unconfirmed' | 'failed' | 'closed'
export interface TaskBilling { settlement_status?: TaskSettlementWireStatus; actual_charged_points: string | null; reserved_points: string; due_points: string | null }
export interface ConsumptionBilling {
  mode: string
  matched_tier?: string
  usage: { label: string; value: string }[]
  tiers: { label: string; condition?: string; matched: boolean; rates: { label: string; points: string; unit: string }[] }[]
}
export interface Consumption extends TaskBilling { job_id: string; model: string; icon?: string; type: string; status: string; delivery_status?: TaskDeliveryStatus; called_at: string; key_alias?: string; stream?: boolean | null; input_tokens?: number | null; output_tokens?: number | null; cache_read?: number | null; task_seconds?: number | null; request_mode?: '流式' | '非流式' | '同步' | '异步'; media_usage?: { images?: number; billable_seconds?: number; video_seconds?: number; resolution?: string }; charged_points: string; refunded_points: string; billing_unit?: string; prepaid_points?: string; billing_details?: ConsumptionBilling }
export interface ConsumptionPage extends Page<Consumption> { available_points: string; reserved_points?: string; total_recharged_points: string; total_consumed_points: string; usage_by_type?: { text: string; image: string; video: string }; usage_by_model?: { type: string; model: string; points: string }[]; model_filters?: { offering_id: string; model: string }[] }
export interface Membership { active: boolean; expires_at: string | null; redeemed_count: number }
export interface Redemption { ID: string; CodeID: string; CodePrefix: string; Duration: string; QueuePosition: number; RedeemedAt: string; EffectiveAt: string; ExpiresAt: string }
export interface ActivationCode { id: string; code: string; prefix: string; duration: string }
export interface OperatorCode { ID: string; Prefix: string; Code?: string; Duration: string; Status: string; IntendedUserID: string | null; RedeemedUserID: string | null; RedeemedAt: string | null; CreatedAt: string }
export type ModelAccessMode = 'all' | 'allowlist'
export interface KeySummary { key_id: string; alias: string; prefix: string; points_limit: string | null; consumed_points: string; reserved_points: string; consumed_this_month: string; status: string; expires_at: string | null; created_at: string; allowed_models_count: number; model_access_mode: ModelAccessMode }
export interface AdminUserKeys { items: KeySummary[]; can_reveal: boolean }
export interface CreatedKey extends KeySummary { secret: string }
export interface KeyModels { allowed_offering_ids: string[]; model_access_mode: ModelAccessMode }
export interface Model { id?: string; offering_id?: string; public_model_id?: string; name?: string; icon?: string; capability?: string; modes?: string[] }
export interface TieredPriceEstimate { points: string; input_tokens_per_request: number; output_tokens_per_request: number; requests: number }
export interface PublicModel { id: string; offering_id?: string; name: string; description?: string; icon?: string; capability: string; flexible_video?: boolean; callable?: boolean; unavailable_reason?: string; modes?: string[]; api?: ModelProtocol[]; max_output_tokens?: number; parameters: Record<string, unknown>; parameter_pairs?: { fields: string[]; pairs: (string | number)[][] }[]; price: { unit: string; rule: string; provisional?: boolean; starting_points?: string; max_points?: string; tiered_estimate?: TieredPriceEstimate } }
export interface QuoteParameter { minimum?: number; maximum?: number; values?: string[] }
export interface QuoteParameters { parameters: Record<string, QuoteParameter>; video_reference_image?: boolean }
export interface QuoteInput { model_id: string; parameters: Record<string, number | string> }
export interface Quote { id: string; model_id: string; quoted_points: string; max_points?: string; provisional?: boolean; reserve_points?: string; catalog_estimated_points?: string; expires_at: string }
export interface MediaGenerationInput {
  model_id: string
  capability: 'image_generation' | 'image_edit' | 'video_generation'
  quote_id: string
  body: Record<string, unknown>
}
export interface TextGenerationInput {
  model_id: string
  capability: 'text'
  body: Record<string, unknown> & { stream: true }
  skill?: { stage: string }
}
export interface GenerationSubmission { job_id: string }
export interface ModelUsage { offering_id: string; public_model_id: string; jobs: number; charged_points: string; refunded_points: string }
export interface KeyJob { id: string; public_model_id: string; type: string; status: string; created_at: string; charged_points: string; refunded_points: string }
export interface RechargeResult { ID: string; UserID: string; Points: string; AvailableAfter: string; Replayed: boolean }
export interface ReverseResult { ID: string; RechargeID: string; RecoveredPoints: string; UnrecoveredPoints: string; AvailableAfter: string; Replayed: boolean }
export interface AdminUser { id: string; username: string; status: string; available_points: string; reserved_points?: string; effective_keys?: number; remaining_effective_keys: number; redeemed_activation_codes: number; created_at: string }
export interface AdminUserDetail extends AdminUser { total_recharged_points?: string }
export interface AdminRecharge { id: string; user_id: string; username: string; points: string; reference_amount: string; reference_amount_is_payment: false; source: string; reason: string; external_reference?: string; created_at: string; reversal?: { recovered_points: string; unrecovered_points: string; created_at: string } | null }
export interface UserRechargeResult { id: string; user_id: string; points: string; available_after: string; replayed: boolean }
export interface AdminRedemption { ID: string; CodeID: string; CodePrefix: string; Duration: string; QueuePosition: number; RedeemedAt: string; EffectiveAt: string; ExpiresAt: string }
export interface BoundActivation { code: ActivationCode; redemption: AdminRedemption }
export interface RechargeFilters { username?: string; from?: string; to?: string; amount_min?: string; amount_max?: string; source?: 'manual' | 'manual_recharge' | 'self' | ''; order_no?: string; status?: 'credited' | 'reversed' }
export const SKILL_RUN_PAGE_SIZE = 20
export interface SkillRun {
  job_id: string
  stage: string
  option_ids: string[]
  asset_kind?: string
  recognition: { combat_hint: boolean }
  manuals: { path: string; source: string; revision: number; part?: string }[]
  created_at: string
}
export interface SkillRunPage { items: SkillRun[]; has_more: boolean }
export interface SkillCatalogStage { id: string; label: string; available: boolean }
export interface SkillCatalogItem { id: string; label: string; suggestion: string; stages: SkillCatalogStage[]; preview_url?: string; custom?: boolean; editable?: boolean }
export interface SkillCatalogCategory { id: string; label: string; description: string; items: SkillCatalogItem[] }
export interface SkillCatalog { categories: SkillCatalogCategory[] }
export const SKILL_CUSTOM_KINDS = ['art', 'era', 'cinema', 'story', 'video_profile'] as const
type SkillCustomKind = typeof SKILL_CUSTOM_KINDS[number]
const SKILL_CUSTOM_STAGE_OPTIONS: { value: string; label: string; kinds: SkillCustomKind[] }[] = [
  { value: 'outline', label: '故事大纲', kinds: ['story'] },
  { value: 'script', label: '剧本', kinds: ['story'] },
  { value: 'storyboard', label: '分镜', kinds: ['story', 'cinema'] },
  { value: 'asset_prompt', label: '资产图提示词', kinds: ['art', 'era'] },
  { value: 'video_prompt', label: '视频提示词精修', kinds: ['story', 'cinema', 'video_profile'] },
]
export function skillCustomStageOptions(kind: SkillCustomKind) {
  return SKILL_CUSTOM_STAGE_OPTIONS.filter(({ kinds }) => kinds.includes(kind)).map(({ value, label }) => ({ value, label }))
}
export const SKILL_LABEL_LIMIT = 160
export const SKILL_SUGGESTION_LIMIT = 1024
export const SKILL_MARKDOWN_LIMIT = 256 * 1024
export const SKILL_PREVIEW_LIMIT = 8 * 1024 * 1024
export interface SkillManual {
  name: string
  condition: string
  available: boolean
  markdown?: string
  manual_key?: string
  version?: string
  editable?: boolean
  shared?: boolean
}
export interface SkillCatalogDetail { items: SkillManual[] }
export interface SkillManualUpdate { manual_key: string; version: string; markdown: string }
export interface SkillCatalogUpload {
  kind: SkillCustomKind
  label: string
  suggestion: string
  markdown: string
  stages?: string[] // Omit for the category defaults; an explicit selection must be nonempty.
  preview_base64?: string
}
export interface SkillCatalogUpdate {
  label: string
  suggestion: string
  stages: string[]
}
export interface PixelSize { width: number; height: number }
export interface GenerationDetails {
  parameters?: { name: string; label: string; value: string }[]
  input_tokens?: number
  output_tokens?: number
  requested_seconds?: number
  actual_seconds?: number
  requested_image_size?: string
  requested_resolution?: string
  requested_aspect_ratio?: string
  requested_image_count?: number
  requested_quality?: string
  requested_image_format?: string
  requested_fps?: number
  reference_image_count?: number
  reference_video_count?: number
  reference_audio_count?: number
  image_size?: PixelSize
  video_resolution?: PixelSize
}
export interface GenerationProgress { percent?: number; stage?: string; cache_required?: boolean; updated_at?: string }
export interface GenerationResultMeta { result_state?: 'pending' | 'available' | 'expired' | 'unavailable'; result_expires_at?: string; delivered_at?: string }
export interface Generation extends TaskBilling, GenerationResultMeta { id: string; type: 'text' | 'image' | 'video'; model: string; model_id?: string; icon?: string; status: string; status_reason?: string; delivery_status?: TaskDeliveryStatus; charged_points: string; refunded_points?: string; created_at: string; updated_at: string; download_available: boolean; details?: GenerationDetails; progress?: GenerationProgress }
export interface AdminGeneration extends TaskBilling, GenerationResultMeta { id: string; username: string; type: 'text' | 'image' | 'video'; model: string; model_id?: string; icon?: string; status: string; status_reason?: string; delivery_status?: TaskDeliveryStatus; billing_stage?: AdminBillingStage; review_reason?: string | null; charged_points: string; refunded_points: string; refundable: boolean; created_at: string; upstream_consume_raw: string | null; upstream_refund_raw: string | null; upstream_net_usd?: string | null }
export interface AdminGenerationBillingDetails {
  current_pricing_mode?: string
  current_billing_basis?: 'original_statement' | 'response_usage' | 'provider_ledger'
  pricing_mode?: string
  billing_basis?: 'original_statement' | 'response_usage' | 'provider_ledger'
  usage_source?: 'response' | 'statement'
  input_tokens?: number | null
  output_tokens?: number | null
  total_tokens?: number | null
  matched_tier?: string
  statement_confirmed?: boolean
}
export type AdminGenerationSettlementReason = 'missing_request_id' | 'awaiting_statement' | 'awaiting_charge' | 'awaiting_evidence' | 'awaiting_final_verification'
export interface AdminMediaDetail extends GenerationResultMeta { id: string; type: 'text' | 'image' | 'video'; details?: GenerationDetails; billing_details?: AdminGenerationBillingDetails; billing_stage?: AdminBillingStage; settlement_status?: TaskSettlementWireStatus; settlement_reason?: AdminGenerationSettlementReason; upstream_request_id?: string; can_close?: boolean; can_manually_settle?: boolean; status?: string; delivery_status?: TaskDeliveryStatus; status_reason?: string; review_reason?: string }
export interface GenerationRefund { id: string; refunded_points: string; refund_amount: string; replayed: boolean }
export interface AdminGenerationClose { id: string; status: 'expired'; status_reason: 'operator_closed'; replayed: boolean }
export interface AdminGenerationFilters { username?: string; model_id?: string; offering_id?: string; type?: 'text' | 'image' | 'video' | ''; status?: string; from?: string; to?: string; settlement_status?: TaskSettlementStatus | 'awaiting_calculation' | 'awaiting_accounting' | ''; needs_review?: boolean }
export interface AdminOverview {
  stats: AdminOverviewStats | null
  host: AdminOverviewHost | null
  queue: AdminOverviewQueue | null
  runtime?: AdminOverviewRuntime | null
  stats_unavailable?: boolean
}
export type AdminOverviewLive = Pick<AdminOverview, 'host' | 'queue' | 'runtime'> & {
  queue_snapshot?: { sampled_at: string | null; stale: boolean }
}
export type AdminOverviewHistory = Pick<AdminOverview, 'stats' | 'stats_unavailable'>
export interface AdminOverviewPressureSample {
  scope: 'local_process'
  sampled_at: string
  active: { text: number; image: number; video: number; total: number }
  peak: number
  requests: number
  p95_ms?: number
  timeout_rate?: number
  trend: { time: string; active: number; requests?: number }[]
}
export interface AdminOverviewAiPressure extends AdminOverviewPressureSample {
  downstream?: AdminOverviewPressureSample
  upstream?: AdminOverviewPressureSample
}
type AdminOverviewWorkerState = 'idle' | 'busy' | 'stale' | 'restarting' | 'not_configured'
interface AdminOverviewWorkerStatus {
  scope: 'local_api'
  state: AdminOverviewWorkerState
  heartbeat_at?: string | null
  active: number
  last_error?: { code: string; occurred_at: string; recovered_at?: string } | null
}
export type AdminOverviewWorkerLaneKind = 'generation_dispatch' | 'delivery_query' | 'delivery_deadline' | 'regular_settlement' | 'ledger_audit'

export interface AdminOverviewRuntime {
  model_stability?: { from: string; to: string; finished: number; models: { offering_id?: string; model_id?: string; model_name: string; failed: number; finished: number }[] } | null
  worker?: AdminOverviewWorkerStatus & {
    kind: 'reconciliation'
    control_available?: boolean
    restarting?: boolean
    lanes?: (AdminOverviewWorkerStatus & { kind: AdminOverviewWorkerLaneKind })[]
  } | null
  queue_timing?: {
    reserved_points?: string
    available_points?: string
    reserved_jobs?: number
    observed_pending?: number
    oldest_waiting_at?: string | null
    submit_p95_seconds?: number | null
    submit_samples: number
  } | null
}
export type AdminOverviewTaskFilter = 'all' | 'failed' | 'settlement_pending' | 'submit_unknown'
export interface AdminOverviewTask {
  id: string
  offering_id?: string
  model_id?: string
  model_name: string
  capability: string
  status: string
  settlement_status: TaskSettlementWireStatus
  created_at: string
  submitted_at?: string | null
  completed_at?: string | null
  elapsed_seconds?: number | null
  charged_points?: string | null
  reserved_points?: string | null
  prepaid_points?: string | null
}
export interface AdminOverviewStats {
  generated_at: string | null
  days: number
  timezone: string
  trend: AdminOverviewDay[]
  models: AdminOverviewModel[]
  model_rankings?: Record<AdminOverviewRankMetric, AdminOverviewModel[]>
  finance: AdminOverviewFinanceTotals
  queue: AdminOverviewQueue | null
}
export type AdminOverviewRankMetric = 'calls' | 'failed' | 'net_points'
export interface AdminOverviewModel {
  offering_id?: string
  model_id?: string
  model_name: string
  capability: string
  calls: number
  jobs?: number
  succeeded?: number
  failed?: number
  net_points?: string
}
// Additive fields remain optional while old aggregators/HTTP processes are deployed.
export interface AdminOverviewDay extends Partial<AdminOverviewFinance> {
  date: string
  jobs: number
  calls: number
  succeeded: number
  failed: number
  submit_unknown: number
  settlement_pending: number
  net_points: string
  active_users?: number
  calls_by_type?: Record<string, number> | null
}
export interface AdminOverviewFinanceTotals {
  net_points: string
  matched_upstream_usd: string | null
  verified_difference_usd: string | null
}
export interface AdminOverviewFinance extends AdminOverviewFinanceTotals {
  charged_points?: string
  refunded_points?: string
  matched_points_usd: string | null
  coverage_ratio: number | null
}
export interface AdminOverviewQueue {
  reserved: number
  submitting: number
  queued: number
  running: number
  submit_unknown: number
  settlement_pending: number
  submit_unknown_stale: number
  settlement_pending_stale: number
  oldest_submit_unknown_at: string | null
  oldest_settlement_pending_at: string | null
  flow_billing_ready?: number
  flow_settling?: number
  flow_submitting?: number
  flow_running?: number
  flow_failed?: number
  flow_failed_from_submitting?: number
  flow_failed_from_running?: number
  flow_failed_from_submit_unknown?: number
  completed_unsettled?: number
  flow_submit_unknown?: number
  billing_awaiting_bill?: number
  billing_awaiting_bill_stale?: number
  billing_awaiting_evidence?: number
  billing_pending?: number
  billing_mismatch?: number
  delivery_review?: number
  submit_timeout_24h?: number
}
export interface AdminOverviewHost {
  scope: string
  sampled_at?: string | null
  cpu_percent?: number | null
  memory_total_bytes?: number | null
  memory_used_bytes?: number | null
  disk_percent?: number | null
  disk_total_bytes?: number | null
  disk_used_bytes?: number | null
  memory_percent?: number | null
}
export interface ModelReviewGap { offering_id: string; public_model_id: string; status: string; listed_only?: boolean; missing: string[]; price_version_id?: string; capability_ids?: string[]; test_ids?: string[] }
export type ModelTestImport = {
  source_snapshot_id: string
  tested_at: string
  upstream_request_id: string
  source_reference: string
  evidence_summary: string
  parameters_summary: Record<string, unknown>
  usage_reconciled: boolean
  result_verified: boolean
  token_upper_bound_reference?: string
} & ({ capability_id: string } | { capability: {
  endpoint_type: string
  request_schema: Record<string, unknown>
  response_schema: Record<string, unknown>
  constraints_json: Record<string, unknown>
  reviewed_public_parameters: Record<string, unknown>
  contract_passed: boolean
} })
export interface ModelTestEvidence { capability_id: string; test_id: string }
export interface DraftModelProbePlan {
  enabled: boolean
  offering_id: string
  price_version_id: string
  snapshot_id: string
  model_id: string
  estimated_usd: string | number
  existing_attempt?: { key: string; price_version_id: string; receipt: DraftModelProbeResult } | null
  group: string
  prompt: string
}
export interface DraftModelProbeResult {
  status: 'running' | 'verified' | 'needs_review' | 'unknown' | 'failed'
  test_id?: string
  request_id?: string
}
export interface PendingModelSnapshot { id: string; catalog_version: string; sha256: string; model_count: number; offering_count: number; fetched_at: string }
export const AICOST_PRIMARY_SCOPE = 'primary-token'
export const XIAOXIAO_SCOPE = 'channel:xiaoxiao'
export interface UpstreamModelSnapshot { id: string; catalog_version: string; source_scope: string; sha256: string; model_count: number; fetched_at: string }
export type UpstreamSyncExit = 'text' | 'image' | 'video' | 'xiaoxiao'
export interface UpstreamSyncResult { snapshot_id?: string; catalog_version?: string; model_count: number; added_ids?: string[]; removed_ids?: string[]; published_automatically: false }

export type PricingUnit = 'request' | 'image' | 'second' | 'token' | 'tiered'
export interface PricingRule {
  unit: PricingUnit
  per_request?: string
  per_image?: string
  per_second?: string
  per_1000_uncached_input?: string
  per_1000_output?: string
  per_1000_cache_read?: string
  per_1000_cache_write?: string
  per_1000000_input?: string
  per_1000000_output?: string
  media_prices?: { fields: string[]; rows: { values: Record<string, string>; rate: string }[] }
  additive_prices?: { dimensions: { field: string; unit: PricingUnit; rates?: Record<string, string>; rate?: string }[] }
}
export type UpstreamModelType = 'text' | 'video' | 'image' | 'other'
export type OperatorConfiguredTestMode = import('./model-templates').ModelCapability['id']
export type OperatorModelTestMode = OperatorConfiguredTestMode | 'text' | 'text_to_image' | 'image_to_image' | 'text_to_video' | 'image_to_video'
export interface OperatorModelTestRoute { method: string; path: string }
export interface OperatorModelTestOptions {
  modes: OperatorConfiguredTestMode[]
  template_version: number
  capabilities: import('./model-templates').ModelCapability[]
  routes?: Partial<Record<OperatorConfiguredTestMode, OperatorModelTestRoute>>
}
export interface OperatorModelTestSkill {
  stage: string
  option_ids?: string[]
  asset_kind?: string
  source_mode?: 'script'
}
export interface OperatorModelTestSkillOptions {
  stages: { id: string; label: string; option_kinds: string[]; asset_kinds?: string[] }[]
  options: { id: string; kind: string; label: string }[]
}
export type OperatorModelTestRequest = {
  model_id: string
  mode: OperatorConfiguredTestMode
  parameters: Record<string, unknown>
  stream?: boolean
  skill?: OperatorModelTestSkill
} & ({ template_version: number; template?: never; candidate_channel?: never } | { template: import('./model-templates').CapabilityTemplate; template_version?: never; candidate_channel?: string })
export interface OperatorModelTest {
  unsaved_configuration?: boolean
  skill_applied?: boolean
  id: string
  model_id: string
  mode: OperatorModelTestMode
  status: 'submitting' | 'running' | 'reconciling' | 'succeeded' | 'failed' | 'submit_unknown' | 'observation_pending'
  // Retained for receipt recovery from tests submitted by older clients.
  price_version_id?: string
  template_version?: number
  route?: OperatorModelTestRoute
  stream?: boolean
  connectivity_status?: 'pending' | 'passed' | 'failed' | 'unavailable'
  input?: { prompt?: string; image?: boolean; video?: boolean }
  text?: string
  media_ready: boolean
  message?: string
  upstream_status?: string
  media_stage?: 'submitting' | 'queued' | 'generating' | 'fetching_result'
  progress_percent?: number
  diagnostic?: { code: string; upstream_http_status?: number; upstream_code?: string }
  billing: { status: 'pending' | 'matched' | 'unavailable'; consume_usd?: string; refund_usd?: string; net_usd?: string }
}
export interface UpstreamChannelPrice {
  group: string
  group_ratio?: string
  fixed_override?: boolean
  usd_rates?: Partial<Record<Exclude<keyof PricingRule, 'unit' | 'media_prices' | 'additive_prices'>, string>>
}
export interface UpstreamCatalogModel {
  model_id: string
  billing_unit?: PricingUnit
  capability?: string
  catalog_category_override?: boolean
  support_issue?: string
  advertised_modes?: string[]
  configured_modes?: string[]
  advertised_protocols?: string[]
  configured_api?: ModelProtocol[]
  ledger_only_available?: boolean
  channel_prices?: UpstreamChannelPrice[]
  lowest_group?: string
  upstream_spec: Record<string, unknown>
}
export interface ModelProtocol {
  protocol: string
  endpoint: string
  mode: 'native' | 'text_subset' | 'adapted' | 'video_upscale'
  streaming: boolean
  image_input?: boolean
  async: boolean
  media_inputs?: Record<string, number>
  image_upload?: PublishedModelInput
  video_uploads?: Record<string, PublishedModelInput>
  video_prompt?: 'required' | 'optional' | 'disabled'
  temperature?: { minimum?: number; maximum?: number; required?: boolean; default?: number }
}
export interface PublishedModelInput { name: string; required: boolean; max_count: number; max_bytes: number; mime_types: string[] }
export type NativeTextWire = 'openai_responses' | 'gemini_generate_content'
export interface UpstreamCatalogChanges {
  current_snapshot_id: string | null
  previous_snapshot_id: string | null
  sync_notices?: {
    id: string
    source_scope: string
    kind: 'sync_failed' | 'coverage_unverified' | 'sync_recovered'
    observed_at: string
  }[]
  changes: {
    source_scope?: string
    id?: string
    snapshot_id?: string
    observed_at?: string
    before_pricing?: UpstreamChangePricing
    after_pricing?: UpstreamChangePricing
    current_pricing?: UpstreamChangePricing
    kind: 'added' | 'changed' | 'removed'
    model_id: string
    fields: { field: string; before: unknown; after: unknown }[]
  }[]
}
export interface UpstreamChangePricing {
  billing_unit?: PricingUnit
  channel_prices: UpstreamChannelPrice[]
}
export type UpstreamCatalog = Record<Exclude<UpstreamModelType, 'other'>, UpstreamCatalogModel[]> & {
  other?: UpstreamCatalogModel[]
  default_price_multiplier?: string
  default_markup_percent?: string
  cny_per_usd?: string
}
export interface UpstreamMarkup { markup_percent: string; price_multiplier: string }
export interface UpstreamOffering {
  reference_price_rule?: PricingRule
  markup_percent?: string
  published_tiered_estimate?: TieredPriceEstimate
  published_capability?: { modes: string[]; parameters: Record<string, unknown>; max_output_tokens?: number; parameter_pairs?: { fields: string[]; pairs: (string | number)[][] }[] }
  public_description?: string
  upstream_description?: string
  configuration_version?: number
  current_configuration_revision?: number
  price_preview?: import('./model-templates').OperatorPricePreview
  previously_published?: boolean
  offering_id: string
  credential_scope?: string
  manual_source?: boolean
  source_snapshot_id: string
  public_model_id: string
  call_name?: string
  model_id: string
  display_name: string
  capability: string
  status: string
  available: boolean
  listed_only?: boolean
  version: number
  pricing_rule?: PricingRule
  price_version_id?: string
  price_ready?: boolean
  connectivity_status?: 'untested' | 'pending' | 'passed' | 'failed' | 'stale'
  request_protocol?: import('./model-templates').OperatorRequestProtocol
  can_publish?: boolean
  publication_issue?: string
  xiaoxiao_markup_percent?: string
  xiaoxiao_provisional_price?: boolean
  xiaoxiao_catalog_rate_estimates?: { tier: string; dimension: string; unit: string; threshold?: string; qualifier?: string; points: string }[]
  xiaoxiao_catalog_price_stale?: boolean
  xiaoxiao_catalog_details?: {
    protocols: string[]
    endpoints: { method: string; path: string }[]
    parameters: { name: string; type: string; required?: boolean; default?: unknown; options?: string[]; examples?: string[]; minimum?: number; maximum?: number; step?: number }[]
    media: { kind: string; role?: string; max_count?: number; max_mb?: number; max_total_mb?: number }[]
    raw_price?: string
    rates?: { tier: string; dimension: string; unit: string; threshold?: string; qualifier?: string; rate: string }[]
  }
  aicost_billing?: AICostBilling
  group?: string
  fixed_group?: string
  execution_group?: string
  price_multiplier?: string
  ledger_only?: boolean
  text_wire_protocol?: NativeTextWire
  api?: ModelProtocol[]
  test_passed: number
  test_total: number
  user_invocation_verified?: boolean
}

export interface UpstreamChannel {
  id: string
  name: string
  adapter: string
  credential_scope: string
  configured?: boolean
}
export interface PriceDraftInput {
  reuse_price_source?: boolean
  apply_to_published?: boolean
  media_input_transport?: 'multipart' | 'url'
  snapshot_id: string
  model_id: string
  group?: string
  capability?: string
  expected_version: number
  markup_percent?: string
  ledger_only?: boolean
  text_wire_protocol?: NativeTextWire
  pricing_rule?: PricingRule
  aicost_billing?: AICostBilling
}
export interface ManualAICostModelInput {
  model_id: string
  protocol: string
  billing_group: string
  markup_percent: string
  upstream_usd?: string
  billing_unit?: 'request' | 'second'
}
export interface AICostBilling {
  group?: string
  points_per_usd: string
  quota_per_usd: number
  evidence_reference: string
  markup_percent?: string
  channel_markups?: Record<string, string>
}
export interface PriceDraftResult {
  offering_id: string
  public_model_id: string
  display_name: string
  capability: string
  version: number
  pricing_rule: PricingRule
  price_version_id?: string
  created_at?: string
  upstream_reference: { snapshot_id?: string; catalog_version?: string; model_id?: string; group: string; price_multiplier?: string; aicost_billing?: AICostBilling }
}
