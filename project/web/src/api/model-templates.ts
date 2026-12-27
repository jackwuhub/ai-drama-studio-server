import type { ModelProtocol, PricingRule, PricingUnit, UpstreamCatalogModel, UpstreamChannel, UpstreamModelType, UpstreamOffering } from './types'
import type { XiaoxiaoPriceFollow } from './xiaoxiao-price-follow'

export interface CapabilityField {
  name: string; label: string; type: 'text' | 'integer' | 'number' | 'enum' | 'boolean'; required: boolean
  default?: string | number | boolean
  options?: string[]; allowed_values?: number[]; minimum?: number; maximum?: number; step?: number
}
export interface CapabilityInput {
  name: string; label: string; required: boolean; max_count: number; max_bytes: number; mime_types: string[]
}
export interface CapabilityRule { type: 'exclusive' | 'requires' | 'allowed_pairs'; fields: string[]; pairs?: string[][] }
export interface ModelCapability {
  id: 'text_chat' | 'text_responses' | 'text_claude' | 'text_gemini' | 'image_generation' | 'image_edit' | 'video_generation' | 'video_image_to_video' | 'video_to_video' | 'video_upscale'; label: string
  adapter: 'openai_chat' | 'openai_responses' | 'claude_messages' | 'gemini_text' | 'openai_image' | 'gemini_image' | 'aicost_video'
  media_input_transport?: 'multipart' | 'url'
  field_order?: string[]
  parameters: CapabilityField[]; inputs: CapabilityInput[]; rules: CapabilityRule[]
}
export interface ChannelMapping {
  version: number
  request_fields?: Record<string, string>
  submit_path?: string
  task_path?: string
  submit_fields?: Record<string, string>
  task_fields?: Record<string, string>
  statuses?: Record<string, string>
}
export interface CapabilityTemplate { schema_version: number; model_id: string; capabilities: ModelCapability[]; platform_owned?: boolean; channel_mapping?: ChannelMapping }
export type CapabilitySaveStatus = 'draft' | 'published'
export interface CapabilityDraft {
  version: number; status: CapabilitySaveStatus; model_type?: UpstreamModelType; template: CapabilityTemplate; updated_at: string
  source: 'saved' | 'catalog' | 'empty'; catalog_default?: CapabilitySuggestion; public_description?: string
}
export type OperatorModelStatus = CapabilitySaveStatus | 'unpublished'
export type OperatorConfigurationScope = 'channel:xiaoxiao' | 'channel:aicost'
export interface OperatorPricePreview {
  upstream_rates?: PricingRule
  tiered_sample?: { points: string; input_tokens_per_request: number; output_tokens_per_request: number; requests: number }
  points_per_yuan: string
}
export interface OperatorModelConfiguration {
  public_model_id: string
  offering_id: string
  upstream_model_id: string
  channel_scope?: OperatorConfigurationScope
  model_type: UpstreamModelType
  status: OperatorModelStatus
  revision: number
  config_token?: string
  template: CapabilityTemplate
  public_description: string
  billing_unit?: PricingUnit
  pricing_rule?: PricingRule
  reference_rule?: PricingRule
  price_preview?: OperatorPricePreview
  legacy_price_conversion?: boolean
  markup_percent?: string
  supports_markup_edit: boolean
  publication_ready?: boolean
  xiaoxiao_price_policy?: XiaoxiaoPriceFollow
  legacy_price_version_id?: string
  request_protocol?: OperatorRequestProtocol
  request_protocols?: OperatorRequestProtocol[]
  text_features?: ModelProtocol[]
  updated_at?: string
}
export interface UpdateOperatorModelInput {
  expected_revision: number
  expected_config_token?: string
  expected_status: OperatorModelStatus
  legacy_price_version_id?: string
  template: CapabilityTemplate
  markup_percent?: string
  price_mode?: 'fixed' | 'follow' | 'platform_manual'
  pricing_rule?: PricingRule
  expected_catalog_sequence?: number
  public_description?: string
}
export type OperatorRequestProtocol = 'openai_chat' | 'openai_responses' | 'anthropic_messages' | 'gemini_generate_content' | 'openai_images' | 'openai_image_edit' | 'openai_videos'
export interface CreateOperatorModelInput {
  model_id: string; request_protocol: OperatorRequestProtocol; snapshot_id?: string; markup_percent?: string
  channel_scope?: OperatorConfigurationScope
  price_mode?: 'fixed' | 'follow' | 'platform_manual'; pricing_rule?: PricingRule
  expected_catalog_sequence?: number
  expected_revision?: number; expected_config_token?: string
  removed_request_protocols?: OperatorRequestProtocol[]
  template: CapabilityTemplate; public_description?: string
}
export type CreateOperatorModelResult = OperatorModelConfiguration & { status: 'unpublished' }
export interface NewOperatorModelSelection {
  channel: UpstreamChannel
  requestProtocol: OperatorRequestProtocol
  existingOffering?: UpstreamOffering
  catalogModel?: UpstreamCatalogModel
  modelId: string
  modelType: UpstreamModelType
  snapshotId?: string
  displayName?: string
  upstreamDescription?: string
  icon?: unknown
}
export interface CapabilitySuggestionBinding {
  template_id: string; source: string; status: string; path: string
  required: string[]; optional: string[]; content_types: string[]; capability_ids: ModelCapability['id'][]
}
export interface CapabilitySuggestion {
  snapshot_id: string; catalog_version: string; parser_version: string
  model_type?: UpstreamModelType
  capabilities: ModelCapability[]; bindings: CapabilitySuggestionBinding[]; issues: string[]
  description?: string; parameter_hints?: Record<string, string[]>
  official_specs?: { source: string; scope: string; detail: string }[]
}
export interface CapabilityValues {
  capability: string; parameters: Record<string, unknown>; files: { field: string; mime: string; bytes: number }[]
}
export interface CapabilityCheck {
  valid: boolean; paid_request_sent: false; parameters: Record<string, unknown>; route: { method: string; path: string }
}
