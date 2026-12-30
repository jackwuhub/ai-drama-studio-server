import type { Page } from './types.ts'

export interface PaymentPackageInput {
  name: string
  points: number
  basePriceFen: number
  markupBps: number
  enabled: boolean
  sort: number
}

export interface PaymentPackage extends PaymentPackageInput {
  id: string
  priceFen: number
}

export type PaymentOrderStatus = 'pending' | 'paid' | 'refunding' | 'partially_refunded' | 'refunded' | 'closed'

export type RechargeHistoryItem = { id: string; points: string; created_at: string } & (
  | { source: 'manual' | 'point_code'; status: 'credited' | 'reversed'; recovered_points?: string }
  | { source: 'wechat'; status: PaymentOrderStatus; package_name: string; paid_fen?: number; expires_at: string }
)

export interface PaymentRefund {
  id: string
  orderId: string
  amountFen: number
  points: string
  status: 'pending' | 'succeeded' | 'failed'
  createdAt: string
  updatedAt: string
}

export interface PaymentOrder {
  id: string
  username: string
  merchantOrderNo?: string
  packageId: string
  packageName: string
  points: number
  basePriceFen: number
  priceFen: number
  serviceFeeFen: number
  status: PaymentOrderStatus
  createdAt: string
  expiresAt: string
  paidAt?: string
  transactionId?: string
  codeUrl?: string
  refundedFen: number
  pendingRefundFen: number
  refundableFen: number
  canRefund: boolean
  refunds?: PaymentRefund[] | null
}

export interface PaymentOrderFilters {
  username?: string
  order_no?: string
  status?: PaymentOrderStatus | ''
  from?: string
  to?: string
  amount_min?: string
  amount_max?: string
}

export interface PaymentApi {
  rechargePackages(): Promise<Page<PaymentPackage>>
  createPaymentOrder(packageId: string, key: string, signal?: AbortSignal): Promise<PaymentOrder>
  paymentOrders(cursor?: string): Promise<Page<PaymentOrder>>
  paymentOrder(id: string, signal?: AbortSignal): Promise<PaymentOrder>
  adminPaymentPackages(cursor?: string): Promise<Page<PaymentPackage>>
  createPaymentPackage(input: PaymentPackageInput): Promise<PaymentPackage>
  updatePaymentPackage(id: string, input: PaymentPackageInput): Promise<PaymentPackage>
  deletePaymentPackage(id: string): Promise<void>
  adminPaymentOrders(filters?: PaymentOrderFilters, cursor?: string): Promise<Page<PaymentOrder>>
  adminPaymentOrder(id: string): Promise<PaymentOrder>
  refreshPaymentOrder(id: string): Promise<PaymentOrder>
  refundPaymentOrder(id: string, amountFen: number, key: string): Promise<PaymentRefund>
}
