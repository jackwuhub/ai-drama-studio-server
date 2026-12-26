import type { PricingRule, PricingUnit, UpstreamCatalogModel, UpstreamChannelPrice, UpstreamOffering } from '../../api/types'
import type { NewOperatorModelSelection, OperatorModelConfiguration } from '../../api/model-templates'
import { buildTieredPreview, tieredPriceGroups } from './tiered-preview.ts'
import { publicPriceView } from '../public-models/presentation.ts'

// Show the lowest available saved rate, not a workload average or a cache rate.
export function textListingPrice(offering: UpstreamOffering) {
  const rule = offering.pricing_rule
  const tiered = offering.published_tiered_estimate
  const saved = rule?.unit === 'token' && !tiered
    ? (isInputOutputPrice(rule) ? inputOutputPriceFields : priceFields.token.slice(0, 2))
      .map(field => nonnegativeRate(displayPriceRate(field, rule[field])))
    : (offering.status === 'published' && tiered && publicPriceView({ unit: 'tiered', rule: '', tiered_estimate: tiered }).rates.length
      ? [nonnegativeRate(tiered.points)] : [])
  const available = saved.filter((value): value is number => value !== undefined)
  const downstream = available.length ? Math.min(...available) : undefined
  const { markup, factor } = savedTextListingMarkup(offering, Boolean(tiered))
  return { downstream, upstream: downstream !== undefined && factor !== undefined ? downstream / factor : undefined, markup }
}

function savedTextListingMarkup(offering: UpstreamOffering, tiered: boolean) {
  const billing = offering.aicost_billing
  const groups = billing?.channel_markups ?? {}
  const uniform = billing?.markup_percent
  if (uniform && validMarkup(uniform) && !Object.keys(groups).length) return { markup: uniform, factor: markupFactor(uniform) }
  if (uniform) return {}

  // A legacy tiered reference with per-group markup uses its locked execution
  // group. A token tariff uses the group saved with the price version instead.
  const group = tiered ? offering.execution_group : offering.group
  if (group && Object.hasOwn(groups, group)) {
    const markup = groups[group]!
    return validMarkup(markup) ? { markup, factor: markupFactor(markup) } : {}
  }
  if (!group && Object.keys(groups).length) return {}

  // Older price versions store a factor (1.25), not a percent (25).
  const factor = nonnegativeRate(offering.price_multiplier)
  if (factor === undefined || factor <= 0) return {}
  const markup = ((factor - 1) * 100).toFixed(8).replace(/\.?0+$/, '')
  return { markup, factor }
}

export type PriceField = Exclude<keyof PricingRule, 'unit' | 'media_prices' | 'additive_prices'>
export const inputOutputPriceFields = ['per_1000000_input', 'per_1000000_output'] as const
export const priceFields: Record<PricingUnit, PriceField[]> = {
  request: ['per_request'], image: ['per_image'], second: ['per_second'],
  token: ['per_1000_uncached_input', 'per_1000_output', 'per_1000_cache_read', 'per_1000_cache_write'],
  tiered: [],
}

export function isInputOutputPrice(rule?: PricingRule) {
  return rule?.unit === 'token' && inputOutputPriceFields.every(field => rule[field] !== undefined) &&
    priceFields.token.every(field => rule[field] === undefined)
}

export function availablePriceFields(rule?: PricingRule): readonly PriceField[] {
  if (!rule) return []
  return isInputOutputPrice(rule) ? inputOutputPriceFields : (priceFields[rule.unit] ?? []).filter(field => rule[field] !== undefined)
}

type DisplayPriceField = PriceField | 'tiered_sample'
export const priceFieldLabels: Record<DisplayPriceField, string> = {
  per_request: '每次', per_image: '每张', per_second: '每秒',
  per_1000_uncached_input: '未缓存输入 / 百万 Token', per_1000_output: '输出 / 百万 Token',
  per_1000_cache_read: '缓存读取 / 百万 Token', per_1000_cache_write: '缓存写入 / 百万 Token',
  per_1000000_input: '输入（含缓存） / 百万 Token', per_1000000_output: '输出 / 百万 Token',
  tiered_sample: '每百万 Token 示例',
}
const tokenPriceFields = new Set<DisplayPriceField>(priceFields.token)

// Only change the display basis. Saved rules and upstream rates stay per 1,000 Token.
export function displayPriceRate(field: DisplayPriceField, value: number): number
export function displayPriceRate(field: DisplayPriceField, value: string | undefined): string | undefined
export function displayPriceRate(field: DisplayPriceField, value: number | undefined): number | undefined
export function displayPriceRate(field: DisplayPriceField, value: string | number | undefined) {
  if (value === undefined || !tokenPriceFields.has(field)) return value
  if (typeof value === 'number') return value * 1_000
  // Shift raw decimal strings without losing precision in saved prices or change comparisons.
  const match = /^(\d+)(?:\.(\d+))?$/.exec(value)
  if (!match) return undefined
  const fraction = match[2] ?? ''
  const whole = (match[1] + fraction.slice(0, 3).padEnd(3, '0')).replace(/^0+(?=\d)/, '')
  const remainder = fraction.slice(3).replace(/0+$/, '')
  return remainder ? `${whole}.${remainder}` : whole
}

export const validMarkup = (value: string) => value.length <= 60 && /^(0|[1-9]\d*)(\.\d+)?$/.test(value)

export function markupFactor(value: string) {
  return validMarkup(value) ? 1 + Number(value) / 100 : undefined
}

function nonnegativeRate(raw: unknown) {
  if (typeof raw !== 'string' || !/^(0|[1-9]\d*)(\.\d+)?$/.test(raw)) return undefined
  const rate = Number(raw)
  return Number.isFinite(rate) && (rate > 0 || !/[1-9]/.test(raw)) ? rate : undefined
}

export function channelRate(channel: UpstreamChannelPrice, field: PriceField) {
  // AICost's legacy field name says USD; the amount is already yuan.
  return nonnegativeRate(channel.usd_rates?.[field])
}

function estimateMarkedRate(upstream: number | undefined, factor: number | undefined) {
  if (upstream === undefined || factor === undefined) return undefined
  const estimate = upstream * factor // AICost: 1 yuan = 1 point before markup.
  return Number.isFinite(estimate) ? estimate : undefined
}

export function newModelPriceEstimate(selection: NewOperatorModelSelection, markup: string) {
  const factor = markupFactor(markup)
  if (factor === undefined) return []
  const model = selection.catalogModel
  const unit = model?.billing_unit
  const makeRow = (field: PriceField | 'tiered_sample', upstream: number | undefined) => {
    const estimated = estimateMarkedRate(upstream, factor)
    return upstream !== undefined && estimated !== undefined ? [{ field, upstream, estimated }] : []
  }
  if (!model || !unit) return []
  if (unit === 'tiered') {
    const expression = model.upstream_spec.billing_expr
    if (typeof expression !== 'string') return []
    const preview = buildTieredPreview(expression, tieredPriceGroups(model).filter(group => group.known))
    const lowest = preview?.rows.reduce((min, row) => Math.min(min, row.example.total), Infinity)
    return lowest !== undefined && Number.isFinite(lowest) ? makeRow('tiered_sample', lowest) : []
  }
  const required = unit === 'token' ? priceFields.token.slice(0, 2) : priceFields[unit]
  const first = required[0]!
  const channel = pricedChannels(model).filter(row => required.every(field => channelRate(row, field) !== undefined))
    .sort((a, b) => channelRate(a, first)! - channelRate(b, first)! || a.group.localeCompare(b.group))[0]
  return channel ? priceFields[unit].flatMap(field => makeRow(field, channelRate(channel, field))) : []
}

export function currentModelPriceEstimate(configuration: Pick<OperatorModelConfiguration, 'supports_markup_edit' | 'price_preview' | 'markup_percent' | 'pricing_rule'>, markup: string, offering?: UpstreamOffering) {
  const factor = markupFactor(markup)
  if (factor === undefined || !configuration.supports_markup_edit) return []
  const preview = configuration.price_preview
  if (preview && nonnegativeRate(preview.points_per_yuan) === 1) {
    const makeRow = (field: PriceField | 'tiered_sample', raw?: string) => {
      const upstream = nonnegativeRate(raw)
      const estimated = estimateMarkedRate(upstream, factor)
      return upstream !== undefined && estimated !== undefined ? [{ field, upstream, estimated }] : []
    }
    if (preview.tiered_sample) return makeRow('tiered_sample', preview.tiered_sample.points)
    const rule = preview.upstream_rates
    if (rule) return priceFields[rule.unit].flatMap(field => makeRow(field, rule[field]))
  }
  if (!offering || !configuration.markup_percent) return []
  return savedMarkupComparison({ ...offering, pricing_rule: configuration.pricing_rule,
    aicost_billing: offering.aicost_billing && { ...offering.aicost_billing, markup_percent: configuration.markup_percent } }, markup).rates
    .filter(row => row.current !== undefined && row.upstream !== undefined && row.estimated !== undefined)
}

function isVideoUpscale(offering: UpstreamOffering) {
  return offering.api?.some(route => route.mode === 'video_upscale') ||
    offering.published_capability?.modes.includes('video_upscale') ||
    ['火山-超分-720p', '火山-超分-1080p'].includes(offering.model_id)
}

export function savedMarkupComparison(offering: UpstreamOffering, markup: string) {
  const rule = offering.pricing_rule
  const actualLedgerOnly = !!(offering.ledger_only || rule?.unit === 'tiered' || isVideoUpscale(offering))
  if (actualLedgerOnly || !rule) return { actualLedgerOnly, rates: [] }

  const billing = offering.aicost_billing
  const savedPointsPerYuan = nonnegativeRate(billing?.points_per_usd)
  // The listing exposes the saved rule, not the frozen upstream price source.
  // Only reverse a known uniform markup; a different markup per group can
  // change the reference group when the draft is saved with uniform markup.
  const previousFactor = billing?.markup_percent === undefined || Object.keys(billing.channel_markups ?? {}).length
    ? undefined : markupFactor(billing.markup_percent)
  const nextFactor = markupFactor(markup)
  const rates = (priceFields[rule.unit] ?? []).map(field => {
    const current = rule[field]
    const currentRate = nonnegativeRate(current)
    // The backend rounds estimated prices up to six decimal places. Reversing
    // the conversion provides a reference estimate, not the exact upstream rate.
    const upstream = currentRate !== undefined && previousFactor !== undefined && savedPointsPerYuan
      ? currentRate / previousFactor / savedPointsPerYuan : undefined
    return {
      field,
      current: currentRate === undefined ? undefined : current,
      upstream: upstream !== undefined && Number.isFinite(upstream) ? upstream : undefined,
      estimated: estimateMarkedRate(upstream, nextFactor),
    }
  })
  return { actualLedgerOnly, rates }
}

type ChannelPricing = Pick<UpstreamCatalogModel, 'billing_unit' | 'channel_prices'>

export function pricedChannels(pricing?: ChannelPricing | null) {
  const fields = pricing?.billing_unit ? priceFields[pricing.billing_unit] : undefined
  return fields ? (pricing?.channel_prices ?? []).filter(channel =>
    fields.some(field => channelRate(channel, field) !== undefined)) : []
}

export function lowestPricedChannel(pricing?: ChannelPricing | null) {
  const fields = pricing?.billing_unit ? priceFields[pricing.billing_unit] : undefined
  if (!fields) return undefined
  const complete = pricedChannels(pricing).filter(channel =>
    fields.every(field => channelRate(channel, field) !== undefined))
  const primaryField = fields[0]!
  return complete.sort((a, b) => channelRate(a, primaryField)! - channelRate(b, primaryField)! ||
    (a.group < b.group ? -1 : Number(a.group > b.group)))[0]
}

export function listingPriceSummary(offering: UpstreamOffering) {
  // A followed text model may have catalog tariffs before a platform price is
  // published. Keep one tier together and label it as a reference.
  if (offering.credential_scope === 'channel:xiaoxiao' && offering.capability === 'text' &&
      offering.xiaoxiao_markup_percent != null && !offering.pricing_rule &&
      offering.xiaoxiao_catalog_rate_estimates?.length) {
    const candidates = offering.xiaoxiao_catalog_rate_estimates.filter(row => row.unit === 'per_1m_tokens' &&
      ['input', 'output'].includes(row.dimension) && nonnegativeRate(row.points) !== undefined)
    const tier = candidates[0]?.tier
    const rates = candidates.filter(row => row.tier === tier).map(row => ({
      label: row.dimension === 'input' ? '输入（含缓存）' : '输出', points: row.points,
    }))
    if (rates.length) return { rates, unitLabel: '积分 / 百万 Token', note: '仅为目录档位参考。', provisional: true }
  }
  // The public catalogue projects these same persisted platform rates. Never
  // recalculate them from draft markup, catalog groups, or an editor preview.
  const rule = offering.pricing_rule
  const rates: { label: string; points: string }[] = []
  if (offering.xiaoxiao_provisional_price && offering.capability !== 'text') {
    const starting = catalogStartingPrice(offering)
    if (starting) return starting
  }
  if (rule?.unit === 'tiered' || offering.status === 'published' && offering.published_tiered_estimate) {
    const { unitLabel, rates, note } = publicPriceView({ unit: 'tiered', rule: '',
      tiered_estimate: offering.status === 'published' ? offering.published_tiered_estimate : undefined })
    return { unitLabel, rates, note }
  }
  if (!rule || !Object.hasOwn(priceFields, rule.unit)) return catalogStartingPrice(offering) ?? { rates, unitLabel: '', note: '暂无平台售价' }
  const { unit } = rule
  const unitLabel = { request: '积分 / 次', image: '积分 / 张', second: '积分 / 秒', token: '积分 / 百万 Token', tiered: '' }[unit]
  if (isVideoUpscale(offering)) {
    return { rates, unitLabel: '', note: '按实际用量结算' }
  }
  for (const field of availablePriceFields(rule)) {
    const raw = rule[field]
    if (typeof raw !== 'string' || !(isInputOutputPrice(rule) ? /^\d{1,14}(?:\.\d{1,14})?$/ : /^\d+(?:\.\d{1,6})?$/).test(raw)) continue
    const points = displayPriceRate(field, raw)
    if (points !== undefined) rates.push({ label: unit === 'token' ? priceFieldLabels[field].replace(' / 百万 Token', '') : '参考价', points })
  }
  return rates.length ? { rates, unitLabel, note: '' }
    : catalogStartingPrice(offering) ?? { rates, unitLabel, note: '按实际用量结算；暂无法提供价格预估' }
}

function catalogStartingPrice(offering: UpstreamOffering) {
  if (!offering.xiaoxiao_catalog_rate_estimates?.length) return
  const starting = xiaoxiaoCatalogStartingRate(offering)
  return starting ? { rates: [{ label: '最低档', points: starting.points }], unitLabel: starting.unitLabel,
    note: '仅为目录最低档参考，不代表已生效售价或本次扣费。', provisional: true, historical: offering.xiaoxiao_catalog_price_stale === true }
    : undefined
}

function xiaoxiaoCatalogStartingRate(offering: UpstreamOffering) {
  if (offering.credential_scope !== 'channel:xiaoxiao' || offering.capability === 'text' ||
      !offering.xiaoxiao_markup_percent || !offering.xiaoxiao_catalog_rate_estimates?.length) return
  const video = offering.capability === 'video_generation'
  const candidates = offering.xiaoxiao_catalog_rate_estimates.filter(row =>
    (video ? row.dimension === 'generation' && ['per_second', 'per_request'].includes(row.unit)
      : (row.dimension === 'image_output' && row.unit === 'per_image') || (row.dimension === 'generation' && row.unit === 'per_request')) &&
    row.points !== undefined && /^(?:0|[1-9]\d{0,17})(?:\.\d{1,20})?$/.test(row.points) &&
    /[1-9]/.test(row.points))
  if (!candidates.length) return
  // Compare prices only within the same unit. Fixed request fees and
  // per-second generation rates are separate components.
  const unit = candidates.some(row => row.unit === 'per_second') ? 'per_second'
    : candidates.some(row => row.unit === 'per_request') ? 'per_request' : 'per_image'
  const comparable = candidates.filter(row => row.unit === unit)
  const points = comparable.reduce((lowest, row) => decimalCompare(row.points, lowest) < 0 ? row.points : lowest, comparable[0]!.points)
  return { points, unitLabel: `积分 / ${unit === 'per_second' ? '秒' : unit === 'per_request' ? '次' : '张'}` }
}

function decimalCompare(left: string, right: string) {
  const [leftWhole, leftFraction = ''] = left.split('.')
  const [rightWhole, rightFraction = ''] = right.split('.')
  const a = BigInt(leftWhole!) * 10n ** BigInt(Math.max(leftFraction.length, rightFraction.length)) + BigInt(leftFraction.padEnd(Math.max(leftFraction.length, rightFraction.length), '0') || '0')
  const b = BigInt(rightWhole!) * 10n ** BigInt(Math.max(leftFraction.length, rightFraction.length)) + BigInt(rightFraction.padEnd(Math.max(leftFraction.length, rightFraction.length), '0') || '0')
  return a < b ? -1 : a > b ? 1 : 0
}

export function compareChannelPrices(before?: ChannelPricing | null, after?: ChannelPricing | null) {
  const rates = new Map<string, { group: string; field: PriceField; before?: string; after?: string }>()
  for (const [side, pricing] of [['before', before], ['after', after]] as const) {
    if (!pricing?.billing_unit) continue
    for (const channel of pricedChannels(pricing)) {
      for (const field of priceFields[pricing.billing_unit]) {
        const raw = channel.usd_rates?.[field]
        if (typeof raw !== 'string' || channelRate(channel, field) === undefined) continue
        const value = raw.includes('.') ? raw.replace(/0+$/, '').replace(/\.$/, '') : raw
        const key = JSON.stringify([channel.group, field])
        const rate = rates.get(key) ?? { group: channel.group, field }
        rate[side] = value
        rates.set(key, rate)
      }
    }
  }
  return [...rates.values()].filter(rate => rate.before !== rate.after)
}

export function priceEditBlocker(
  hasPrimaryCatalog: boolean,
  offerings: UpstreamOffering[] | null,
  catalog: UpstreamCatalogModel | undefined,
  publicId: string,
  offering?: UpstreamOffering,
) {
  if (offering?.status === 'published') return '已上架模型请从「售价查看/修改」调整加价，避免变更正在使用的价源。'
  if (offering && !['draft', 'unpublished'].includes(offering.status)) return '当前状态不支持修改售价。'
  if (!offerings) return '平台型号加载失败，请刷新后重试。'
  if (!hasPrimaryCatalog) return '上游目录尚未加载，请刷新后重试。'
  if (!catalog) return '模型已移出当前上游目录，无法重新计价。'
  const unit = catalog.ledger_only_available ? 'tiered' : catalog.billing_unit
  if (!catalog.capability || !unit || !Object.hasOwn(priceFields, unit)) return '当前上游计费方式暂不支持，请核对目录中的计费配置。'
  const required = unit === 'token' ? priceFields.token.slice(0, 2) : priceFields[unit]
  if (unit !== 'tiered' && !catalog.channel_prices?.some(channel => required.every(field => channelRate(channel, field) !== undefined))) {
    return '缺少计费维度完整的渠道价格，请核对上游报价。'
  }
  if (!offering && (!publicId || new TextEncoder().encode(publicId).length > 160 || /[\s\u0000-\u0020\u007f]/u.test(publicId))) {
    return '模型 ID 不符合平台要求，无法创建报价。'
  }
  if (!offering && offerings.some(item => item.public_model_id === publicId)) return '该对外模型 ID 已被占用。'
  return ''
}

export function publicationBlocker(offering?: UpstreamOffering) {
  if (offering?.status === 'retired') return '已退役模型无法上架。'
  if (offering?.credential_scope === 'channel:xiaoxiao' && ['draft', 'unpublished'].includes(offering.status)) return ''
  if (offering?.can_publish === true) return ''
  if (offering?.can_publish === false && offering.publication_issue?.trim()) return offering.publication_issue
  if (offering?.xiaoxiao_markup_percent != null && !availablePriceFields(offering.pricing_rule).length) {
    return '加价已保存，尚无可用于上架的售价；请刷新后核对上架状态。'
  }
  if (!offering?.pricing_rule) return '请先保存平台售价。'
  if ((!offering.current_configuration_revision && !offering.price_version_id) || offering.price_ready !== true) return '平台售价未就绪，请核对并重新保存平台售价。'
  return offering.publication_issue || '服务端尚未确认可上架，请刷新后核对。'
}

export function modelTestBlocker(offering?: UpstreamOffering) {
  return offering?.status === 'retired' ? '已退役模型不能发起测试。' : ''
}
