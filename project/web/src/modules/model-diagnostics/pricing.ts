import type { PricingRule, PricingUnit, UpstreamCatalogModel, UpstreamChannelPrice, UpstreamOffering } from '../../api/types'
import type { NewOperatorModelSelection, OperatorModelConfiguration } from '../../api/model-templates'
import { buildTieredPreview, tieredPriceGroups } from './tiered-preview.ts'
import { publicPriceView } from '../public-models/presentation.ts'

// Show the lowest available saved rate, not a workload average or a cache rate.
export function textListingPrice(offering: UpstreamOffering) {
  const rule = offering.pricing_rule
  const tiered = offering.published_tiered_estimate
  const saved = rule?.unit === 'token' && !tiered
    ? (rule.per_1000000_uncached_input !== undefined ? millionCachePriceFields.slice(0, 2) : isInputOutputPrice(rule) ? inputOutputPriceFields : priceFields.token.slice(0, 2))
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
export const millionCachePriceFields = ['per_1000000_uncached_input', 'per_1000000_output', 'per_1000000_cache_read', 'per_1000000_cache_write'] as const
export const inputOutputPriceFields = ['per_1000000_input', 'per_1000000_output'] as const
export const priceFields: Record<PricingUnit, PriceField[]> = {
  request: ['per_request'], image: ['per_image'], second: ['per_second'],
  token: ['per_1000_uncached_input', 'per_1000_output', 'per_1000_cache_read', 'per_1000_cache_write'],
  tiered: [],
}

export function isInputOutputPrice(rule?: PricingRule) {
  return rule?.unit === 'token' && rule.per_1000000_uncached_input === undefined && inputOutputPriceFields.every(field => rule[field] !== undefined) &&
    priceFields.token.every(field => rule[field] === undefined)
}

export function availablePriceFields(rule?: PricingRule): readonly PriceField[] {
  if (!rule) return []
  if (rule.per_1000000_uncached_input !== undefined) return millionCachePriceFields.filter(field => rule[field] !== undefined)
  return isInputOutputPrice(rule) ? inputOutputPriceFields : (priceFields[rule.unit] ?? []).filter(field => rule[field] !== undefined)
}

type DisplayPriceField = PriceField | 'tiered_sample'
export const priceFieldLabels: Record<DisplayPriceField, string> = {
  per_request: '每次', per_image: '每张', per_second: '每秒',
  per_1000_uncached_input: '未缓存输入 / 百万 Token', per_1000_output: '输出 / 百万 Token',
  per_1000_cache_read: '缓存读取 / 百万 Token', per_1000_cache_write: '缓存写入 / 百万 Token',
  per_1000000_uncached_input: '未缓存输入 / 百万 Token', per_1000000_cache_read: '缓存读取 / 百万 Token', per_1000000_cache_write: '缓存写入 / 百万 Token',
  per_1000000_input: '输入（含缓存） / 百万 Token', per_1000000_output: '输出 / 百万 Token',
  tiered_sample: '每百万 Token 示例',
}
const tokenPriceFields = new Set<DisplayPriceField>(priceFields.token.filter(field => field !== 'per_1000000_output'))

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
  if (preview) {
    const makeRow = (field: PriceField | 'tiered_sample', raw?: string) => {
      const upstream = nonnegativeRate(raw)
      const estimated = estimateMarkedRate(upstream, factor)
      return upstream !== undefined && estimated !== undefined ? [{ field, upstream, estimated }] : []
    }
    if (preview.tiered_sample) return makeRow('tiered_sample', preview.tiered_sample.points)
    const rule = preview.upstream_rates
    if (rule?.per_1000000_uncached_input !== undefined) return millionCachePriceFields.flatMap(field => makeRow(field, rule[field]))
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
    const upstream = currentRate !== undefined && previousFactor !== undefined
      ? currentRate / previousFactor : undefined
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
  // Only the saved platform sale is used in the listing.
  const rule = offering.pricing_rule
  const rates: { label: string; points: string }[] = []
  if (rule?.unit === 'tiered' || offering.status === 'published' && offering.published_tiered_estimate) {
    const { unitLabel, rates, note } = publicPriceView({ unit: 'tiered', rule: '',
      tiered_estimate: offering.status === 'published' ? offering.published_tiered_estimate : undefined })
    return { unitLabel, rates, note }
  }
  if (!rule || !Object.hasOwn(priceFields, rule.unit)) return { rates, unitLabel: '', note: '暂无平台售价' }
  const { unit } = rule
  const unitLabel = { request: '积分 / 次', image: '积分 / 张', second: '积分 / 秒', token: '积分 / 百万 Token', tiered: '' }[unit]
  if (isVideoUpscale(offering)) {
    return { rates, unitLabel: '', note: '按实际用量结算' }
  }
  if (rule.additive_prices && unit !== 'token') {
    const base = unit === 'second' ? rule.per_second : unit === 'image' ? rule.per_image : rule.per_request
    const micros = (s?: string): bigint | undefined => {
      if (!s || !/^\d+(?:\.\d{1,6})?$/.test(s)) return undefined
      const [whole, fraction = ''] = s.split('.')
      return BigInt(whole) * 1000000n + BigInt(fraction.padEnd(6, '0'))
    }
    let low = micros(base), high = low
    if (low !== undefined && high !== undefined) {
      for (const dimension of rule.additive_prices.dimensions) {
        if (dimension.field === 'reference_video_seconds') {
          const rate = micros(dimension.rate)
          if (rate === undefined) return { rates: [], unitLabel, note: '价格配置未完成' }
          high += rate * 120n
        } else {
          const values = Object.values(dimension.rates ?? {}).map(micros)
          if (!values.length || values.some(value => value === undefined)) return { rates: [], unitLabel, note: '价格配置未完成' }
          const valid = values as bigint[]
          low += valid.reduce((a, b) => a < b ? a : b)
          high += valid.reduce((a, b) => a > b ? a : b)
        }
      }
      const decimal = (n: bigint) => (n / 1000000n).toString() + '.' + (n % 1000000n).toString().padStart(6, '0')
      return { rates: [{ label: '最低档', points: decimal(low).replace(/\.?0+$/, '') || '0' }],
        unitLabel, note: low === high ? '按参数累计' : '按参数累计，最高 ' + decimal(high) }
    }
  }
  for (const field of availablePriceFields(rule)) {
    const raw = rule[field]
    if (typeof raw !== 'string' || !(isInputOutputPrice(rule) ? /^\d{1,14}(?:\.\d{1,14})?$/ : /^\d+(?:\.\d{1,6})?$/).test(raw)) continue
    const points = displayPriceRate(field, raw)
    if (points !== undefined) rates.push({ label: unit === 'token' ? priceFieldLabels[field].replace(' / 百万 Token', '') : '参考价', points })
  }
  return rates.length ? { rates, unitLabel, note: '' }
    : { rates, unitLabel, note: '按实际用量结算；暂无法提供价格预估' }
}

// Format saved tariffs without rounding away small prices. Dynamic tariffs
// without a known upper bound retain their existing starting-price display.
export function listingPriceRange(offering: UpstreamOffering) {
  const summary = listingPriceSummary(offering)
  const rule = offering.pricing_rule
  if (!rule || !summary.unitLabel || rule.unit === 'tiered' || offering.published_tiered_estimate && offering.status === 'published')
    return { ...summary, range: undefined }
  const scale = 10n ** 14n
  function parse(value?: string): bigint | undefined {
    if (typeof value !== 'string' || !/^\d+(?:\.\d{1,14})?$/.test(value)) return
    const [whole, fraction = ''] = value.split('.')
    return BigInt(whole!) * scale + BigInt(fraction.padEnd(14, '0'))
  }
  function format(value: bigint) {
    const fraction = (value % scale).toString().padStart(14, '0').replace(/0+$/, '')
    return (value / scale).toString() + (fraction ? '.' + fraction : '')
  }
  function result(low: bigint, high: bigint) {
    return { ...summary, range: format(low) + (low === high ? '' : '–' + format(high)) }
  }
  const bounds = (values: (bigint | undefined)[]) => {
    if (!values.length || values.some(value => value === undefined)) return
    const valid = values as bigint[]
    return [valid.reduce((a, b) => a < b ? a : b), valid.reduce((a, b) => a > b ? a : b)] as const
  }
  if (rule.media_prices?.rows.length) {
    const pair = bounds(rule.media_prices.rows.map(row => parse(row.rate)))
    return pair ? result(...pair) : { ...summary, range: undefined }
  }
  if (rule.additive_prices && rule.unit !== 'token') {
    const base = parse(rule.unit === 'second' ? rule.per_second : rule.unit === 'image' ? rule.per_image : rule.per_request)
    if (base === undefined) return { ...summary, range: undefined }
    let low = base, high = base
    for (const dimension of rule.additive_prices.dimensions) {
      if (dimension.field === 'reference_video_seconds') {
        const rate = parse(dimension.rate)
        if (rate === undefined) return { ...summary, range: undefined }
        high += rate * 120n
      } else {
        const pair = bounds(Object.values(dimension.rates ?? {}).map(parse))
        if (!pair) return { ...summary, range: undefined }
        low += pair[0]
        high += pair[1]
      }
    }
    return result(low, high)
  }
  const pair = bounds(summary.rates.map(rate => parse(rate.points)))
  return pair ? result(...pair) : { ...summary, range: undefined }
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
  if (!offering?.pricing_rule) return '请先保存平台售价。'
  if ((!offering.current_configuration_revision && !offering.price_version_id) || offering.price_ready !== true) return '平台售价未就绪，请核对并重新保存平台售价。'
  return offering.publication_issue || '服务端尚未确认可上架，请刷新后核对。'
}

export function modelTestBlocker(offering?: UpstreamOffering) {
  return offering?.status === 'retired' ? '已退役模型不能发起测试。' : ''
}
