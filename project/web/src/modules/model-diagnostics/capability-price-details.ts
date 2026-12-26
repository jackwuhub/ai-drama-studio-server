import type { UpstreamOffering } from '../../api/types.ts'
import { availablePriceFields, displayPriceRate, priceFieldLabels } from './pricing.ts'

const units: Record<string, string> = { request: '次', image: '张', second: '秒', token: '百万 Token', tiered: '动态计费' }
const fields: Record<string, string> = { resolution: '分辨率', size: '尺寸', aspect_ratio: '比例', duration_seconds: '时长',
  first_frame: '首帧', last_frame: '尾帧', reference_image: '参考图片', reference_audio: '参考音频', reference_video: '参考视频' }
export interface PriceDetail { label: string; value: string }

export function platformPriceDetails(offering?: UpstreamOffering): PriceDetail[] {
  if (!offering) return []
  const rule = offering.pricing_rule
  if (!rule) return []
  if (rule.unit === 'tiered') {
    const sample = offering.status === 'published' ? offering.published_tiered_estimate : undefined
    return [{ label: '计费方式', value: '动态计费' }, ...(sample ? [{ label: '示例参考价', value: `${sample.points} 积分 / 百万 Token` }] : [])]
  }
  const result: PriceDetail[] = [{ label: '计费单位', value: `积分 / ${units[rule.unit]}` }]
  if (rule.media_prices) {
    for (const row of rule.media_prices.rows) {
      const label = rule.media_prices.fields.map(field => `${fields[field] ?? field} ${row.values[field] ?? '—'}`).join(' · ')
      result.push({ label, value: `${row.rate} 积分 / ${units[rule.unit]}` })
    }
  } else {
    for (const field of availablePriceFields(rule)) {
      const rate = displayPriceRate(field, rule[field])
      if (rate !== undefined) result.push({ label: priceFieldLabels[field], value: `${rate} 积分` })
    }
    for (const dimension of rule.additive_prices?.dimensions ?? []) {
      const label = fields[dimension.field] ?? dimension.field
      if (dimension.rate !== undefined) result.push({ label, value: `${dimension.rate} 积分 / ${units[dimension.unit]}` })
      for (const [option, rate] of Object.entries(dimension.rates ?? {})) {
        result.push({ label: `${label} ${option}`, value: `${rate} 积分 / ${units[dimension.unit]}` })
      }
    }
  }
  return result
}
