import type { PricingRule, PricingUnit, UpstreamCatalogModel, UpstreamChannelPrice, UpstreamOffering } from '../../api/types'
import type { NewOperatorModelSelection, OperatorModelConfiguration } from '../../api/model-templates'
import { buildTieredPreview, tieredPriceGroups } from './tiered-preview.ts'

export type PriceField = Exclude<keyof PricingRule, 'unit'>
export const priceFields: Record<PricingUnit, PriceField[]> = {
  request: ['per_request'], image: ['per_image'], second: ['per_second'],
  token: ['per_1000_uncached_input', 'per_1000_output', 'per_1000_cache_read', 'per_1000_cache_write'],
  tiered: [],
}

type DisplayPriceField = PriceField | 'tiered_sample'
export const priceFieldLabels: Record<DisplayPriceField, string> = {
  per_request: '每次', per_image: '每张', per_second: '每秒',
  per_1000_uncached_input: '未缓存输入 / 百万 Token', per_1000_output: '输出 / 百万 Token',
  per_1000_cache_read: '缓存读取 / 百万 Token', per_1000_cache_write: '缓存写入 / 百万 Token',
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
  const manual = selection.price.operator_declared
  const model = selection.catalogModel
  const unit = manual?.billing_unit ?? model?.billing_unit
  const makeRow = (field: PriceField | 'tiered_sample', upstream: number | undefined) => {
    const estimated = estimateMarkedRate(upstream, factor)
    return upstream !== undefined && estimated !== undefined ? [{ field, upstream, estimated }] : []
  }
  if (manual) return unit && manual.upstream_usd ? makeRow(unit === 'second' ? 'per_second' : 'per_request', nonnegativeRate(manual.upstream_usd)) : []
  if (!model || !unit || selection.price.catalog_price?.ledger_only) return []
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

export function savedMarkupComparison(offering: UpstreamOffering, markup: string) {
  const rule = offering.pricing_rule
  const actualLedgerOnly = !!(offering.ledger_only || rule?.unit === 'tiered' ||
    offering.api?.some(route => route.mode === 'video_upscale') ||
    offering.published_capability?.modes.includes('video_upscale') ||
    ['火山-超分-720p', '火山-超分-1080p'].includes(offering.model_id))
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

export function listingPriceSummary(offering: UpstreamOffering, model?: UpstreamCatalogModel) {
  // Distributor data is a suggestion only. Never overlay it onto a stored
  // current rule (a later sync might change what the operator sees).
  if (offering.current_configuration_revision) model = undefined
  const billing = offering.aicost_billing
  const markup = billing?.markup_percent ?? billing?.channel_markups?.[offering.group ?? '']
  const factor = markup === undefined ? undefined : markupFactor(markup)
  const points = nonnegativeRate(billing?.points_per_usd)
  const unit = offering.pricing_rule?.unit
  const rates: { label: string; upstream: number; marked: number; reference?: boolean; saved?: boolean; pinned?: boolean }[] = []
  const listingLabels: Partial<Record<DisplayPriceField, string>> = { per_request: '/次', per_image: '/张', per_second: '/秒', tiered_sample: '/百万 Token 示例' }
  const addRate = (field: DisplayPriceField, upstream: number, marked: number, flags?: Pick<(typeof rates)[number], 'reference' | 'saved' | 'pinned'>) => {
    upstream = displayPriceRate(field, upstream)
    marked = displayPriceRate(field, marked)
    if (Number.isFinite(upstream) && Number.isFinite(marked)) {
      rates.push({ label: listingLabels[field] ?? priceFieldLabels[field], upstream, marked, ...flags })
    }
  }
  if (offering.price_preview && markup !== undefined) {
    const preview = currentModelPriceEstimate({ supports_markup_edit: true, price_preview: offering.price_preview }, markup)
    if (preview.length) {
      const legacy = points !== undefined && points !== 1
      for (const row of preview) {
        // Keep a saved legacy tariff distinct from the new 1:1 estimate in the editor.
        let marked = row.estimated
        if (legacy) {
          if (row.field === 'tiered_sample') continue
          marked = nonnegativeRate(offering.pricing_rule?.[row.field])
        }
        if (row.upstream !== undefined && marked !== undefined) addRate(row.field, row.upstream, marked, { pinned: true })
      }
      return { markup, rates }
    }
  }
  if (factor === undefined || offering.ledger_only || !unit) return { markup, rates }
  if (unit === 'tiered') {
    const expression = model?.upstream_spec.billing_expr
    if (model && typeof expression === 'string') {
      const preview = buildTieredPreview(expression, tieredPriceGroups(model).filter(group => group.known))
      const lowest = preview?.rows.reduce<number>((min, row) => Math.min(min, row.example.total), Infinity)
      if (lowest !== undefined) addRate('tiered_sample', lowest, lowest * factor, { reference: true })
    }
    return { markup, rates }
  }
  if (savedMarkupComparison(offering, markup!).actualLedgerOnly) return { markup, rates }
  const fields = priceFields[unit]
  const required = unit === 'token' ? fields.slice(0, 2) : fields
  const channels = model?.billing_unit === unit ? model.channel_prices?.filter(channel => required.every(field => channelRate(channel, field) !== undefined)) : undefined
  const first = required[0]
  const lowest = first ? channels?.reduce<UpstreamChannelPrice | undefined>((best, channel) => !best || channelRate(channel, first)! < channelRate(best, first)! ? channel : best, undefined) : undefined
  for (const field of required) {
    const saved = nonnegativeRate(offering.pricing_rule?.[field])
    const upstream = lowest ? channelRate(lowest, field) : saved === undefined || !points ? undefined : saved / factor / points
    const marked = lowest ? estimateMarkedRate(upstream, factor) : saved
    if (upstream === undefined || marked === undefined) return { markup, rates: [] }
    addRate(field, upstream, marked, !lowest ? { saved: true } : undefined)
  }
  return { markup, rates }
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
  if (!offering?.pricing_rule) return '请先保存平台售价。'
  if ((!offering.current_configuration_revision && !offering.price_version_id) || offering.price_ready !== true) return '平台售价未就绪，请核对并重新保存平台售价。'
  return offering.can_publish === true ? '' : offering.publication_issue || '服务端尚未确认可上架，请刷新后核对。'
}

export function modelTestBlocker(offering?: UpstreamOffering) {
  return offering?.status === 'retired' ? '已退役模型不能发起测试。' : ''
}
