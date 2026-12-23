import type { PublicModel, UpstreamOffering } from '../../api/types'
import { billingUnitLabels, modelModeLabels, protocolLabels } from '../../shared/model-catalog.ts'
import { formatBusinessNumber, formatBusinessPercent } from '../../shared/business-number.ts'

export const supplierCopy = /a[\s_.-]*i[\s_.-]*c[\s_.-]*o[\s_.-]*s[\s_.-]*t|上游|供应商|渠道(?:价|倍率|账单|计费)|实际账单|\bupstream\b|\b(?:supplier|provider|channel)\s+(?:billing|invoic\w*|costs?|rates?|prices?)\b|\b(?:billing_expr|group_ratios|group_model_prices|quota_per_usd|points_per_usd)\b/i

const capabilityModes = { text: '文本生成', image_generation: '文生图', image_edit: '图生图', video_generation: '视频生成' }
export function publicModes(model: Pick<PublicModel, 'capability' | 'modes'>) {
  const labels = [...new Set(model.modes ?? [])].filter(mode => Object.hasOwn(modelModeLabels, mode)).map(mode => modelModeLabels[mode])
  return labels.length ? labels : [capabilityModes[model.capability as keyof typeof capabilityModes] ?? '能力待确认']
}

export function publicProtocols(api: PublicModel['api']) {
  const grouped = new Map<string, { label: string; streaming: boolean; async: boolean }>()
  for (const route of api ?? []) {
    if (!Object.hasOwn(protocolLabels, route.protocol)) continue
    const entry = grouped.get(route.protocol)
    grouped.set(route.protocol, {
      label: protocolLabels[route.protocol], streaming: !!(entry?.streaming || route.streaming), async: !!(entry?.async || route.async),
    })
  }
  return [...grouped.values()]
}

const noEstimate = '按实际用量结算；暂无法提供价格预估'
const videoUpscaleRule = '仅支持先用后付；按核对后的源视频实际用量结算，不提供报价或最高扣费预估。'
const fixedUnits: Readonly<Record<string, string>> = { request: '次', image: '张', second: '秒' }
const tokenDimensions = ['未缓存输入', '输出', '缓存读取', '缓存写入']
const decimal = '\\d+(?:\\.\\d{1,6})?'
const tokenRatePattern = new RegExp(`^(${tokenDimensions.join('|')}) (${decimal})$`)
const fixedRatePattern = new RegExp(`^(?:约 )?(${decimal}) 积分 / (次|张|秒)(?:；按实际用量结算)?$`)

function scaledRate(rate: string) {
  const [whole, fraction = ''] = rate.split('.')
  return BigInt(whole + fraction.padEnd(6, '0'))
}

export function operatorPublishedPrice(offering?: Pick<UpstreamOffering, 'status' | 'published_display_price'>) {
  return publicPriceView(offering?.status === 'published' ? offering.published_display_price : undefined, true)
}

export function publicPriceView(price?: PublicModel['price'], listing = false) {
  const unit = price?.unit ?? ''
  const billing = Object.hasOwn(billingUnitLabels, unit) ? billingUnitLabels[unit] : '计费方式待确认'
  const rule = typeof price?.rule === 'string' ? price.rule.trim() : ''
  const view = { billing, unitLabel: '', rates: [] as { label: string; points: string }[], note: '' }
  if (unit === 'tiered') {
    // The operator list also shows the billing basis without a synthetic
    // workload. Keep the illustrative calculation in model detail only.
    if (listing) return { ...view, note: '按实际用量结算' }
    const sample = price?.tiered_estimate
    if (!sample || typeof sample.points !== 'string' || !/^(?:0|[1-9]\d{0,17})(?:\.\d{1,8})?$/.test(sample.points) || Number(sample.points) <= 0) return { ...view, note: noEstimate }
    const { input_tokens_per_request: input, output_tokens_per_request: output, requests } = sample
    if (![input, output, requests].every(n => Number.isSafeInteger(n) && n > 0 && n <= 1_000_000) || input !== 4 * output || (input + output) * requests !== 1_000_000) return { ...view, note: noEstimate }
    return { ...view, rates: [{ label: '计费示例', points: `${formatBusinessNumber(sample.points)} 积分 / 百万 Token` }],
      note: `短上下文、默认服务档、无缓存：${formatBusinessNumber(requests)} 次，每次 ${formatBusinessNumber(input)} 输入 + ${formatBusinessNumber(output)} 输出。仅为示例，实际按用量结算。` }
  }
  if (rule && (supplierCopy.test(rule) || /https?:\/\/|\bbearer\b|ads_sk_|\bsk-|[¥￥$]|\b(?:usd|cny)\b/i.test(rule))) return { ...view, note: noEstimate }
  if (!rule) return { ...view, note: '暂无公开售价' }
  if (unit === 'token') {
    const match = /^每 100 万 Token 参考积分：(.+)；按实际用量结算$/.exec(rule)
    if (match) {
      const rates = new Map<string, string>()
      for (const part of match[1].split('，')) {
        const rate = tokenRatePattern.exec(part)
        if (!rate || rates.has(rate[1])) return { ...view, note: noEstimate }
        rates.set(rate[1], rate[2])
      }
      const unitLabel = '积分 / 百万 Token'
      if (listing) {
        const [input, output] = tokenDimensions.slice(0, 2).map(label => rates.get(label))
        // Compare the exact published values before display rounding; cache rates are not candidates.
        const lowest = input !== undefined && output !== undefined
          ? (scaledRate(input) <= scaledRate(output) ? input : output) : input ?? output
        return lowest === undefined ? { ...view, note: noEstimate }
          : { ...view, unitLabel, rates: [{ label: '参考价', points: formatBusinessNumber(lowest) }] }
      }
      return { ...view, unitLabel, rates: tokenDimensions.flatMap(label => rates.has(label) ? [{ label, points: formatBusinessNumber(rates.get(label)!) }] : []) }
    }
  }
  const fixed = fixedRatePattern.exec(rule)
  if (fixed) return fixed[2] === fixedUnits[unit]
    ? { ...view, unitLabel: `积分 / ${fixed[2]}`, rates: [{ label: '参考价', points: formatBusinessNumber(fixed[1]) }] }
    : { ...view, note: noEstimate }
  if (unit === 'second' && rule === videoUpscaleRule) return { ...view, note: videoUpscaleRule }
  if (listing || /积分\s*起|起价/.test(rule)) return { ...view, note: noEstimate }
  // Older deployments may return a plain-text public rule. Keep it as copy,
  // never infer rates from it or from the internal preauthorization ceiling.
  return { ...view, note: rule.replace(/(?<![\w.,+-])[+-]?(?:\d{1,3}(?:,\d{3})+|\d+)(?:\.\d+)?(?:e[+-]?\d+)?(?=\s*(?:模拟)?积分)/gi,
    value => formatBusinessNumber(value.replaceAll(',', ''))).slice(0, 240) }
}

export function publicConnectivity(model: Pick<PublicModel, 'connectivity_rate' | 'connectivity_window_minutes'>) {
  const rate = model.connectivity_rate
  if (typeof rate !== 'number' || !Number.isFinite(rate) || rate < 0 || rate > 100) return null
  const minutes = model.connectivity_window_minutes
  const window = minutes && Number.isInteger(minutes) && minutes > 0
    ? (minutes % 60 === 0 ? `近 ${formatBusinessNumber(minutes / 60)} 小时` : `近 ${formatBusinessNumber(minutes)} 分钟`) : ''
  return { rate, label: formatBusinessPercent(rate), window, color: rate >= 95 ? 'var(--pro-good)' : rate >= 75 ? 'var(--pro-warning-text)' : 'var(--pro-danger)' }
}
