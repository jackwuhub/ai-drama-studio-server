import type { PaymentOrder, PaymentOrderStatus } from '../../api/payment-types.ts'

export const paymentStatuses: Record<PaymentOrderStatus, { label: string; color: string }> = {
  pending: { label: '待支付', color: 'gold' },
  paid: { label: '已到账', color: 'green' },
  refunding: { label: '退款中', color: 'orange' },
  partially_refunded: { label: '部分退款', color: 'orange' },
  refunded: { label: '已退款', color: 'default' },
  closed: { label: '已关闭', color: 'default' },
}

export const paymentStatusLabel = (status: PaymentOrderStatus) => paymentStatuses[status] ?? { label: '未知状态', color: 'default' }
export const refundStatuses = { pending: '处理中', succeeded: '已退款', failed: '退款失败' }
export const hasPayment = (order: PaymentOrder) => ['paid', 'refunding', 'partially_refunded', 'refunded'].includes(order.status)

export const money = (fen: number) => Number.isSafeInteger(fen)
  ? `¥${Math.trunc(fen / 100)}.${String(fen % 100).padStart(2, '0')}` : '—'

export function parseHundredths(value: string, allowZero = false): number | null {
  const text = value.trim()
  if (!/^\d+(?:\.\d{1,2})?$/.test(text)) return null
  const [whole, fraction = ''] = text.split('.')
  const amount = Number(whole + fraction.padEnd(2, '0'))
  return Number.isSafeInteger(amount) && (allowZero || amount > 0) ? amount : null
}

export function computePackagePrice(baseFen: number, markupBps: number): number | null {
  if (!Number.isSafeInteger(baseFen) || baseFen <= 0 || !Number.isSafeInteger(markupBps) || markupBps < 0) return null
  const result = (BigInt(baseFen) * (10000n + BigInt(markupBps)) + 5000n) / 10000n
  return result <= BigInt(Number.MAX_SAFE_INTEGER) ? Number(result) : null
}

// Render only a Native WeChat payment URI, never a generic URL, and never an expired code.
export function nativePaymentCode(order: PaymentOrder, now: number): string {
  const code = order.codeUrl
  const expiry = Date.parse(order.expiresAt)
  if (order.status !== 'pending' || !(expiry > now) || !code || code.length > 1024 || !/^weixin:\/\/wxpay\/bizpayurl(?:\/up)?\?[^\s#]+$/.test(code)) return ''
  try {
    return new URL(code).searchParams.get('pr') ? code : ''
  } catch { return '' }
}
