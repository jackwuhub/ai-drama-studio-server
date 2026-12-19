import type { PricingRule, PricingUnit, UpstreamCatalogModel, UpstreamChannelPrice, UpstreamOffering } from '../../api/types'

export type PriceField = Exclude<keyof PricingRule, 'unit'>
export const priceFields: Record<PricingUnit, PriceField[]> = {
  request: ['per_request'], image: ['per_image'], second: ['per_second'],
  token: ['per_1000_uncached_input', 'per_1000_output', 'per_1000_cache_read', 'per_1000_cache_write'],
  tiered: [],
}

export const validMarkup = (value: string) => value.length <= 60 && /^(0|[1-9]\d*)(\.\d+)?$/.test(value)

export function channelRate(channel: UpstreamChannelPrice, field: PriceField) {
  const raw = channel.usd_rates?.[field]
  if (typeof raw !== 'string' || !/^(0|[1-9]\d*)(\.\d+)?$/.test(raw)) return undefined
  const rate = Number(raw)
  return Number.isFinite(rate) && rate >= 0 ? rate : undefined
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
  if (offering?.status === 'published') return '上架期间售价只读。需要停售并调整价格时，可单独执行下架。'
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
  return ''
}

export function modelTestBlocker(offering?: UpstreamOffering) {
  if (offering?.text_wire_protocol) return '该配置使用独立原生协议，请使用平台 API Key 联调。'
  switch (offering?.status) {
    case 'published':
      return offering.available ? '' : '该模型已上架，但暂不可测试。'
    case 'draft':
    case 'unpublished':
      return '模型上架后可测试；测试结果不是上架条件。'
    case 'retired':
      return '已退役模型不能发起测试。'
    default:
      return '仅可测试已上架且可调用的模型。'
  }
}
