import type { PublicModel } from '../../api/types'
import { billingUnitLabels, modelModeLabels, protocolLabels } from '../../shared/model-catalog.ts'
import { formatBusinessNumber } from '../../shared/business-number.ts'

export const supplierCopy = /a[\s_.-]*i[\s_.-]*c[\s_.-]*o[\s_.-]*s[\s_.-]*t|上游|供应商|渠道(?:价|倍率|账单|计费)|实际账单|\bupstream\b|\b(?:supplier|provider|channel)\s+(?:billing|invoic\w*|costs?|rates?|prices?)\b|\b(?:billing_expr|group_ratios|group_model_prices|quota_per_usd|points_per_usd)\b/i

const capabilityModes = { text: '文本生成', image_generation: '文生图', image_edit: '图生图', video_generation: '视频生成' }
export function publicModes(model: Pick<PublicModel, 'capability' | 'modes'>) {
  const labels = [...new Set(model.modes ?? [])].filter(mode => Object.hasOwn(modelModeLabels, mode)).map(mode => modelModeLabels[mode])
  return labels.length ? labels : [capabilityModes[model.capability as keyof typeof capabilityModes] ?? '能力待确认']
}

export function publicTextFeatures(model: Pick<PublicModel, 'capability' | 'api'>) {
  if (model.capability !== 'text') return []
  const routes = model.api ?? []
  return [
    ...(routes.some(route => route.streaming) ? ['流式输出'] : []),
    ...(routes.some(route => route.image_input === true) ? ['图片输入'] : []),
  ]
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
const statementPrefix = '以下为起步参考价，不是报价或扣费上限；最终积分以结算为准。'
const statementNote = '仅为起步参考，不是报价或扣费上限。每次请求的积分以该请求的结算账单为准；生成结果可先交付。'
const fixedUnits: Readonly<Record<string, string>> = { request: '次', image: '张', second: '秒' }
const tokenDimensions = ['未缓存输入', '输出', '缓存读取', '缓存写入']
const decimal = '\\d+(?:\\.\\d{1,6})?'
const tokenRatePattern = new RegExp(`^(${tokenDimensions.join('|')}) (\\d{1,14}(?:\\.\\d{1,14})?)$`)
const inputOutputRatePattern = /^(输入（含缓存）|未缓存输入) (\d{1,14}(?:\.\d{1,14})?)，输出 (\d{1,14}(?:\.\d{1,14})?)$/
const fixedRatePattern = new RegExp(`^(?:约 )?(${decimal}) 积分 / (次|张|秒)(?:；按实际用量结算)?$`)
const additiveRatePattern = new RegExp(`^约 (${decimal})–(${decimal}) 积分 / (次|张|秒)基础用量；按参数累计$`)
const groupedRatePattern = new RegExp(`^约 (${decimal}) 积分 / (次|张|秒) 起；按参数分档结算$`)
const minimumVideoRatePattern = /^最低 (\d{1,14}(?:\.\d{1,14})?) 积分 \/ 秒；目录估算按所选分辨率和时长计算。$/

export function hasStartingPrice(price?: PublicModel['price']) {
  return typeof price?.starting_points === 'string' && Object.hasOwn(fixedUnits, price.unit) &&
    /^(?:0|[1-9]\d{0,17})(?:\.\d{1,20})?$/.test(price.starting_points) && Number(price.starting_points) > 0
}

export function publicPriceView(price?: PublicModel['price']): { billing: string; unitLabel: string; rates: { label: string; points: string }[]; note: string } {
  const decimalPrice = /^(?:0|[1-9]\d{0,17})(?:\.\d{1,20})?$/
  if (price && Object.hasOwn(fixedUnits, price.unit) && price.min_price !== undefined && price.max_price !== undefined &&
      decimalPrice.test(price.min_price) && decimalPrice.test(price.max_price)) {
    const low = formatBusinessNumber(price.min_price)
    const high = formatBusinessNumber(price.max_price)
    return { billing: billingUnitLabels[price.unit] ?? '按单结算', unitLabel: `积分 / ${fixedUnits[price.unit]}`,
      rates: [{ label: '参考价', points: low === high ? low : `${low}–${high}` }],
      note: price.provisional ? statementNote : '参考价格随所选参数和实际用量变化，最终以结算为准。' }
  }
  if (price?.starting_points && hasStartingPrice(price)) {
    const unitLabel = `积分 / ${fixedUnits[price.unit]}`
    return { billing: '按单结算', unitLabel, rates: [{ label: '最低档', points: `${formatBusinessNumber(price.starting_points)} 起` }],
      note: '仅为起步参考，不是本次报价或扣费上限；最终积分以原单结算为准。' }
  }
  if (price?.provisional === true) {
    const raw = typeof price.rule === 'string' ? price.rule.trim() : ''
    const rule = raw.startsWith(statementPrefix) ? raw.slice(statementPrefix.length).trim() : raw
    const videoRate = price.unit === 'second' ? minimumVideoRatePattern.exec(rule) : null
    if (videoRate) return { billing: '按单结算', unitLabel: '积分 / 秒', rates: [{ label: '最低参考价', points: videoRate[1] }],
      note: `目录估算按所选分辨率和时长计算。${statementNote}` }
    const view = publicPriceView({ ...price, provisional: false, rule: rule.startsWith('每 100 万 Token 参考积分：') && !rule.endsWith('；按实际用量结算')
      ? `${rule}；按实际用量结算` : rule })
    return { ...view, billing: '按单结算', note: view.rates.length ? statementNote : `暂无法提供价格预估。${statementNote}` }
  }
  const unit = price?.unit ?? ''
  const billing = Object.hasOwn(billingUnitLabels, unit) ? billingUnitLabels[unit] : '计费方式待确认'
  const rule = typeof price?.rule === 'string' ? price.rule.trim() : ''
  const view = { billing, unitLabel: '', rates: [] as { label: string; points: string }[], note: '' }
  if (unit === 'tiered') {
    const sample = price?.tiered_estimate
    if (!sample || typeof sample.points !== 'string' || !/^(?:0|[1-9]\d{0,17})(?:\.\d{1,8})?$/.test(sample.points) || Number(sample.points) <= 0) return { ...view, note: noEstimate }
    const { input_tokens_per_request: input, output_tokens_per_request: output, requests } = sample
    if (![input, output, requests].every(n => Number.isSafeInteger(n) && n > 0 && n <= 1_000_000) || input !== 4 * output || (input + output) * requests !== 1_000_000) return { ...view, note: noEstimate }
    return { ...view, rates: [{ label: '最低参考价', points: `${formatBusinessNumber(sample.points)} 积分 / 100 万 Token` }],
      note: `短上下文、默认服务档、无缓存：${formatBusinessNumber(requests)} 次，每次 ${formatBusinessNumber(input)} 输入 + ${formatBusinessNumber(output)} 输出。仅为示例，实际按用量结算。` }
  }
  if (rule && (supplierCopy.test(rule) || /https?:\/\/|\bbearer\b|ads_sk_|\bsk-|[¥￥$]|\b(?:usd|cny)\b/i.test(rule))) return { ...view, note: noEstimate }
  if (!rule) return { ...view, note: '暂无平台售价' }
  if (unit === 'token') {
    const match = /^每 100 万 Token 参考积分：(.+)；按实际用量结算$/.exec(rule)
    if (match) {
      const inputOutput = inputOutputRatePattern.exec(match[1])
      if (inputOutput) return { ...view, unitLabel: '积分 / 百万 Token', rates: [
        { label: inputOutput[1], points: inputOutput[2] }, { label: '输出', points: inputOutput[3] },
      ] }
      const rates = new Map<string, string>()
      for (const part of match[1].split('，')) {
        const rate = tokenRatePattern.exec(part)
        if (!rate || rates.has(rate[1])) return { ...view, note: noEstimate }
        // Keep sub-micropoint rates distinct from an explicitly free item.
        rates.set(rate[1], (rate[2].split('.')[1]?.length ?? 0) > 6 ? rate[2] : formatBusinessNumber(rate[2]))
      }
      return { ...view, unitLabel: '积分 / 百万 Token', rates: tokenDimensions.flatMap(label => rates.has(label) ? [{ label, points: rates.get(label)! }] : []) }
    }
  }
  const additive = additiveRatePattern.exec(rule)
  if (additive) return additive[3] === fixedUnits[unit]
    ? { ...view, unitLabel: `积分 / ${additive[3]}`, rates: [{ label: '参考价', points: formatBusinessNumber(additive[1]) === formatBusinessNumber(additive[2])
      ? formatBusinessNumber(additive[1]) : `${formatBusinessNumber(additive[1])}–${formatBusinessNumber(additive[2])}` }] }
    : { ...view, note: noEstimate }
  const grouped = groupedRatePattern.exec(rule)
  if (grouped) return grouped[2] === fixedUnits[unit]
    ? { ...view, unitLabel: `积分 / ${grouped[2]}`, rates: [{ label: '最低档', points: formatBusinessNumber(grouped[1]) + ' 起' }], note: '按参数分档结算。' }
    : { ...view, note: noEstimate }
  const fixed = fixedRatePattern.exec(rule)
  if (fixed) return fixed[2] === fixedUnits[unit]
    ? { ...view, unitLabel: `积分 / ${fixed[2]}`, rates: [{ label: '参考价', points: formatBusinessNumber(fixed[1]) }] }
    : { ...view, note: noEstimate }
  // Older deployments may return a plain-text public rule. Keep it as copy,
  // never infer rates from it or from the internal preauthorization ceiling.
  return { ...view, note: rule.replace(/(?<![\w.,+-])[+-]?(?:\d{1,3}(?:,\d{3})+|\d+)(?:\.\d+)?(?:e[+-]?\d+)?(?=\s*(?:模拟)?积分)/gi,
    value => formatBusinessNumber(value.replaceAll(',', ''))).slice(0, 240) }
}
