import type { PricingRule } from '../../api/types'

export function xiaoxiaoMatchIssueLabel(issue?: string) {
  const labels: Record<string, string> = {
    mixed_video_pricing: '包含按次和按秒等多种费用，当前仅支持单一计费单位。',
    video_contract_unconfirmed: '视频接口、时长、分辨率或文本生成能力尚未完整确认。',
    reference_billing_unconfirmed: '参考素材的请求字段或无参考素材场景尚未确认，暂不开放该组合。',
    description_price_conflict: '报价的单位或适用条件存在冲突，暂无法匹配。',
    pricing_basis_changed: '计费依据与模型配置不一致。',
    billing_mode_changed: '计费单位与执行配置不一致。',
    resolution_rate_changed: '所选分辨率缺少对应费率。',
    endpoint_changed: '目录接口与平台支持的接口不一致。',
    missing_price: '目录缺少报价。',
    malformed_price: '目录报价格式无法识别。',
    catalog_not_current: '目录证据已过期，请先同步目录。',
    configuration_not_comparable: '已保存的接口配置尚未通过执行与计费匹配，请检查请求接口、必填素材和参数。',
    price_unavailable: '当前目录缺少与所选参数匹配的有效报价。',
    model_missing: '最新目录没有此模型，已保留原配置。',
    billing_unit_mismatch: '计费单位与已保存的配置不一致。',
    video_resolution_rate_mismatch: '所选分辨率缺少对应费率。',
  }
  return issue ? labels[issue] : undefined
}
import type { XiaoxiaoAdvertisedRate, XiaoxiaoPriceEvidence, XiaoxiaoPriceFollow } from '../../api/xiaoxiao-price-follow'
import { availablePriceFields, displayPriceRate, inputOutputPriceFields, isInputOutputPrice, priceFields } from './pricing.ts'

function micros(value: string, maxWholeDigits: number): bigint | undefined {
  const match = /^(0|[1-9]\d*)(?:\.(\d{1,6}))?$/.exec(value)
  if (!match || match[1]!.length > maxWholeDigits) return
  return BigInt(match[1]! + (match[2] ?? '').padEnd(6, '0'))
}

const scale = 1_000_000n
const percentDivisor = 100n * scale
const maxRate = 100_000_000_000_000n * scale - 1n
const maxMarkup = 10_000n * scale
const percentage = (value: string) => {
  const input = micros(value, 5)
  return input !== undefined && input <= maxMarkup ? input : undefined
}
export const validXiaoxiaoMarkup = (value: string) => percentage(value) !== undefined

export function xiaoxiaoMarkupReference(evidence: XiaoxiaoPriceEvidence | undefined, protocol: string) {
  const rule = evidence?.base_rule
  if (!evidence || !rule) return undefined
  if (evidence.protocol !== protocol || evidence.execution_protocol !== protocol) return undefined
  if (protocol === 'openai_chat' && rule.unit === 'token' && (
        evidence.basis === 'token_input_output' && isInputOutputPrice(rule) ||
        evidence.basis === 'token_usage' && priceFields.token.every(field => rule[field] !== undefined) &&
          inputOutputPriceFields.every(field => rule[field] === undefined)) ||
      (evidence.basis === 'single_output_image' || evidence.basis === 'per_request') &&
        (protocol === 'openai_images' || protocol === 'openai_image_edit') && rule.unit === 'request' ||
      protocol === 'openai_videos' && (evidence.basis === 'per_request' && rule.unit === 'request' ||
        (evidence.basis === 'video_480p_seconds' || evidence.basis === 'video_output_seconds') && rule.unit === 'second')) return rule
  return undefined
}

// Statement pricing needs a matched wire protocol.
// Keep each complete rate rule together; never combine two advertised tiers.
export function xiaoxiaoStatementEstimate(evidence: XiaoxiaoPriceEvidence | undefined, protocol: string) {
  if (evidence?.statement_protocol !== protocol || evidence.protocol !== protocol) return undefined
  const units = protocol === 'openai_chat' ? ['token'] : protocol === 'openai_images' ? ['request'] : protocol === 'openai_videos' ? ['request', 'second'] : []
  return [evidence.base_rule, evidence.provisional_base_rule].find(rule => !!rule && units.includes(rule.unit))
}

export function xiaoxiaoMarkupChange(saved: Pick<XiaoxiaoPriceFollow, 'mode' | 'markup_percent' | 'reason'> | undefined, markup: string): string | undefined {
  const explicit = percentage(markup)
  if (explicit === undefined || saved?.mode === 'follow' && saved.reason !== 'follow_operator_inactive' && explicit === percentage(saved.markup_percent ?? '')) return
  return markup
}

export function previewXiaoxiaoRate(value: string | undefined, markup: string, field?: RateField, referenceOnly = false): string | undefined {
  const rate = value === undefined ? undefined : micros(value, 14)
  const factor = percentage(markup)
  if (rate === undefined || factor === undefined) return
  const product = rate * (percentDivisor + factor)
  // Match executable legacy tariff rounding, but keep advisory arithmetic and per-million rates exact.
  const exact = referenceOnly || field === 'per_1000000_input' || field === 'per_1000000_output'
  const denominator = exact ? scale * percentDivisor : scale
  const calculated = exact ? product : product / percentDivisor
  if (exact ? calculated >= 100_000_000_000_000n * denominator : calculated > maxRate) return
  const fraction = (calculated % denominator).toString().padStart(exact ? 14 : 6, '0').replace(/0+$/, '')
  return `${calculated / denominator}${fraction ? `.${fraction}` : ''}`
}

type RateField = Exclude<keyof PricingRule, 'unit' | 'media_prices' | 'additive_prices'>
export function xiaoxiaoPriceFields(rule: PricingRule | undefined): readonly RateField[] {
  if (rule?.unit === 'token' && inputOutputPriceFields.some(field => rule[field] !== undefined)) return inputOutputPriceFields
  return availablePriceFields(rule)
}

export function xiaoxiaoPriceRows(state: Pick<XiaoxiaoPriceFollow, 'cost_reference' | 'pricing_rule'>, fields: readonly RateField[], markup: string | undefined, referenceOnly = false) {
  return fields.map(field => ({
    field,
    cost: state.cost_reference?.[field],
    current: state.pricing_rule?.[field],
    preview: markup !== undefined ? previewXiaoxiaoRate(state.cost_reference?.[field], markup, field, referenceOnly) : undefined,
  }))
}

// Advisory catalogue decimals are not constrained to the settlement precision.
// Keep the source unit and multiply exactly, never by converting through Number.
export function previewXiaoxiaoAdvertisedRate(value: string, markup: string | undefined): string | undefined {
  const rate = /^(0|[1-9]\d{0,13})(?:\.(\d{1,12}))?$/.exec(value)
  const factor = markup === undefined ? undefined : percentage(markup)
  if (!rate || factor === undefined) return
  const digits = rate[2]?.length ?? 0
  const denominator = 10n ** BigInt(digits) * percentDivisor
  const result = BigInt(rate[1]! + (rate[2] ?? '')) * (percentDivisor + factor)
  const fraction = (result % denominator).toString().padStart(digits + 8, '0').replace(/0+$/, '')
  return `${result / denominator}${fraction ? `.${fraction}` : ''}`
}

const plainRateFields: Readonly<Partial<Record<string, RateField>>> = {
  'per_request:generation': 'per_request', 'per_second:generation': 'per_second',
  'per_image:image_output': 'per_image',
  'per_1m_tokens:cache_read': 'per_1000_cache_read', 'per_1m_tokens:cache_write': 'per_1000_cache_write',
}

// Suppress a plain row only when the applicable rule table displays the same
// source amount and unit. Conditions, qualifications and additional tiers stay visible.
export function uncoveredXiaoxiaoAdvertisedRates(rows: readonly XiaoxiaoAdvertisedRate[], executable?: PricingRule) {
  if (!executable) return rows
  return rows.filter(row => {
    if (row.tier !== 'base' || row.threshold || row.qualifier) return true
    const field = row.unit === 'per_1m_tokens' && row.dimension === 'input'
      ? isInputOutputPrice(executable) ? 'per_1000000_input' : 'per_1000_uncached_input'
      : row.unit === 'per_1m_tokens' && row.dimension === 'output'
        ? isInputOutputPrice(executable) ? 'per_1000000_output' : 'per_1000_output'
        : plainRateFields[`${row.unit}:${row.dimension}`]
    const shown = field ? displayPriceRate(field, executable[field]) : undefined
    const normalized = shown === undefined ? undefined : previewXiaoxiaoAdvertisedRate(shown, '0')
    return normalized === undefined || normalized !== previewXiaoxiaoAdvertisedRate(row.rate, '0')
  })
}
