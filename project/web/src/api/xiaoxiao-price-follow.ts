import type { PricingRule } from './types'

export type XiaoxiaoPriceMode = 'fixed' | 'follow'
export interface XiaoxiaoResolutionRate {
  resolution: string
  per_second: string
}
export interface XiaoxiaoAdvertisedRate {
  tier: string
  dimension: string
  unit: string
  rate: string
  threshold?: string
  qualifier?: string
}
export type XiaoxiaoCatalogRateEstimate = Omit<XiaoxiaoAdvertisedRate, 'rate'> & { points: string }
export interface XiaoxiaoPriceFollow {
  composite_video?: boolean
  components?: XiaoxiaoPriceEvidence['components']
  match_issue?: string
  mode: XiaoxiaoPriceMode
  markup_percent?: string
  can_set_markup?: boolean
  can_apply_markup?: boolean
  status: 'fixed' | 'waiting' | 'held' | 'applied' | 'unchanged'
  reason?: string
  evidence_reason?: string
  catalog_snapshot_id?: string
  catalog_sequence?: number
  raw_price?: string
  resolution_rates?: readonly XiaoxiaoResolutionRate[]
  advertised_rates?: readonly XiaoxiaoAdvertisedRate[]
  catalog_rate_estimates?: readonly XiaoxiaoCatalogRateEstimate[]
  advertised_base_rule?: PricingRule
  provisional_base_rule?: PricingRule
  provisional_price?: boolean
  cost_reference?: PricingRule
  pinned_cost_reference?: PricingRule
  pinned_catalog_snapshot_id?: string
  pinned_catalog_sequence?: number
  pricing_rule?: PricingRule
  revision: number
  config_token: string
}

export interface XiaoxiaoPriceEvidence {
  match_issue?: string
  raw_price: string
  type: string
  basis?: string
  protocol?: string
  execution_protocol?: string
  statement_protocol?: string
  reason?: string
  base_rule?: PricingRule
  advertised_base_rule?: PricingRule
  provisional_base_rule?: PricingRule
  resolution_rates?: readonly XiaoxiaoResolutionRate[]
  advertised_rates?: readonly XiaoxiaoAdvertisedRate[]
  catalog_rates?: readonly XiaoxiaoAdvertisedRate[]
  components?: readonly { resolution?: string; quantity: string; unit: string; rate: string }[]
}

export interface UpdateXiaoxiaoPriceFollow {
  markup_percent: string
  expected_revision: number
  expected_config_token: string
  expected_catalog_sequence?: number
}
