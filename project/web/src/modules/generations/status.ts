import type { GenerationQueueMeta, GenerationResultMeta, TaskDeliveryStatus, TaskSettlementStatus, TaskSettlementWireStatus } from '../../api/types'

const statuses: Readonly<Record<string, string>> = {
  reserved: '已预占', submitting: '提交中', queued: '排队中', platform_queued: '平台排队中', running: '处理中',
  succeeded: '已完成', failed: '失败', submit_unknown: '提交待确认',
  settlement_pending: '待结算', expired: '已过期',
}

export const generationStatusOptions = [
  { value: '', label: '全部任务' },
  ...Object.entries(statuses).map(([value, label]) => ({ value, label })),
]

export const inProgressStatuses = ['reserved', 'submitting', 'queued', 'platform_queued', 'running', 'settlement_pending']
export function inProgressCount(counts: Record<string, number>) {
  return inProgressStatuses.reduce((sum, status) => sum + (counts[status] ?? 0), 0)
}

export function generationStatusLabel(status: string) {
  if (Object.hasOwn(statuses, status)) return statuses[status]
  return ['pending', 'processing', 'in_progress'].includes(status) ? statuses.running : '状态暂不可用'
}

const settlementLabels: Record<TaskSettlementStatus, string> = {
  not_applicable: '已结算', processing: '结算中', awaiting_evidence: '结算中', awaiting_bill: '结算中', pending: '结算中', settled: '已结算', failed: '已结束',
}
const legacySettlements: Partial<Record<TaskSettlementWireStatus, TaskSettlementStatus>> = {
  charged: 'settled', not_charged: 'not_applicable', response_incomplete: 'awaiting_evidence',
}
export const settlementStatusOptions = [
  { value: '', label: '全部账务状态' },
  ...(['processing', 'settled', 'failed'] as const).map(value => ({ value, label: settlementLabels[value] })),
]
export function taskSettlementReason(status?: TaskSettlementWireStatus) {
  if (status === 'failed') return '人工结束结算，未扣积分；上游费用未核实'
  if (status === 'awaiting_bill') return '等待上游账单'
  if (status === 'pending') return '金额已确认，尚未入账'
  if (status === 'awaiting_evidence' || status === 'response_incomplete') return '等待核实用量或计费依据'
  return ''
}
export function taskSettlementLabel(task: GenerationQueueMeta & { status?: string; status_reason?: string; settlement_status?: TaskSettlementWireStatus; actual_charged_points?: string | null; due_points?: string | null }) {
  if (task.status === 'platform_queued' || queueFailureReason(task)) return '未计费'
  const status = task.settlement_status
  if (!status || status === 'unknown') {
    if (task.actual_charged_points != null) return settlementLabels.settled
    if (task.due_points != null) return settlementLabels.pending
    return '—'
  }
  const resolved = Object.hasOwn(legacySettlements, status) ? legacySettlements[status] : status
  return resolved && Object.hasOwn(settlementLabels, resolved) ? settlementLabels[resolved as TaskSettlementStatus] : '—'
}

const deliveryLabels: Record<TaskDeliveryStatus, string> = {
  pending: '等待交付', delivered: '已完成', unconfirmed: '交付待确认', failed: '交付失败', closed: '已关闭，未交付',
}
export function taskDeliveryLabel(status?: TaskDeliveryStatus) {
  return status && Object.hasOwn(deliveryLabels, status) ? deliveryLabels[status] : '—'
}

type DeliveryTask = GenerationQueueMeta & GenerationResultMeta & { status: string; delivery_status?: TaskDeliveryStatus; progress?: { stage?: string } }

export function taskDeliveryProgressLabel(task: DeliveryTask, delivered = task.delivery_status === 'delivered') {
  if (task.status === 'platform_queued') return generationStatusLabel(task.status)
  if (task.async_text) delivered = asyncTextDelivered(task)
  if (delivered) return taskDeliveryLabel('delivered')
  if (task.delivery_status === 'closed' || task.delivery_status === 'failed') return taskDeliveryLabel(task.delivery_status)
  if (task.status === 'submit_unknown') return generationStatusLabel(task.status)
  if (task.delivery_status === 'unconfirmed') return taskDeliveryLabel('unconfirmed')
  if (task.status === 'settlement_pending' || (task.status === 'succeeded' && task.delivery_status === 'pending')) return taskDeliveryLabel('pending')
  if (task.status === 'running' || task.status === 'queued') {
    if (task.progress?.stage === 'reconciling') return '正在确认结果'
    if (task.progress?.stage === 'fetching_result') return '正在获取结果'
    if (task.progress?.stage === 'queued') return generationStatusLabel('running')
  }
  if (task.status === 'queued') return generationStatusLabel('running')
  if (task.status === 'reserved') return generationStatusLabel('submitting')
  if (task.async_text && task.status === 'succeeded') return task.result_state === 'pending' ? '等待结果' : '正文不可读取'
  return generationStatusLabel(task.status)
}

export function asyncTextDelivered(task: GenerationResultMeta & { delivery_status?: TaskDeliveryStatus }) {
  return task.delivery_status === 'delivered' && (task.result_state === 'available' || task.result_state === 'expired')
}

const queueFailures: Readonly<Record<string, string>> = {
  ASYNC_QUEUE_TIMEOUT: '排队等待超时，未发送给上游，未扣费',
  INVALID_QUEUED_CONFIGURATION: '排队配置无效，未发送给上游，未扣费',
  QUEUE_ROUTE_CHANGED: '排队期间模型、价格或线路已变更，未发送给上游，未扣费',
  QUEUE_PAYLOAD_UNREADABLE: '无法读取排队请求，未发送给上游，未扣费',
  QUEUE_ADMISSION_CHANGED: '排队期间不再满足派发条件，未发送给上游，未扣费',
  QUEUE_INSUFFICIENT_QUOTA: '派发时账户余额或 API Key 额度不足，未发送给上游，未扣费',
}

export function queueFailureReason(task: { status?: string; status_reason?: string }) {
  const code = task.status_reason
  return task.status === 'failed' && code && Object.hasOwn(queueFailures, code) ? queueFailures[code] : ''
}

export function asyncSubmissionTimeoutNote(task: GenerationQueueMeta & { status?: string; status_reason?: string }) {
  if (!task.async_text || task.status !== 'expired' || task.status_reason?.toLowerCase() !== 'submit_timeout_unconfirmed') return ''
  return '已结束自动核对，仍无法确认上游是否受理。平台不会自动重发。'
}

export function upstreamQueueNote(task: { status: string; delivery_status?: TaskDeliveryStatus; progress?: { stage?: string } }) {
  return (!task.delivery_status || task.delivery_status === 'pending') &&
    (task.status === 'queued' || (task.status === 'running' && task.progress?.stage === 'queued')) ? '上游排队中' : ''
}
