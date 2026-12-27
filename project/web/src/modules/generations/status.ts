import type { GenerationProgress, TaskDeliveryStatus, TaskSettlementStatus, TaskSettlementWireStatus } from '../../api/types'

const statuses: Readonly<Record<string, string>> = {
  completed: '已完成', unknown: '提交待确认', in_progress: '处理中', reserved: '已预占', submitting: '提交中', queued: '排队中', running: '处理中',
  succeeded: '已完成', failed: '失败', submit_unknown: '提交待确认',
  settlement_pending: '待结算', expired: '已过期',
}

export const generationStatusOptions = [
  { value: '', label: '全部任务' },
  ...Object.entries(statuses).map(([value, label]) => ({ value, label })),
]

export const inProgressStatuses = ['reserved', 'submitting', 'queued', 'running', 'settlement_pending', 'in_progress']
export function inProgressCount(counts: Record<string, number>) {
  return inProgressStatuses.reduce((sum, status) => sum + (counts[status] ?? 0), 0)
}

export function generationStatusLabel(status: string) {
  if (Object.hasOwn(statuses, status)) return statuses[status]
  return ['pending', 'processing', 'in_progress'].includes(status) ? statuses.running : '状态暂不可用'
}

const settlementLabels: Record<TaskSettlementStatus, string> = {
  not_applicable: '—', processing: '待结算', awaiting_evidence: '待结算', awaiting_bill: '待结算', pending: '待结算', settled: '已结算', failed: '已终止',
}
const legacySettlements: Partial<Record<TaskSettlementWireStatus, TaskSettlementStatus>> = {
  charged: 'settled', not_charged: 'not_applicable', response_incomplete: 'awaiting_evidence',
}
export const settlementStatusOptions = [
  { value: '', label: '全部账务状态' },
  ...(['processing', 'settled', 'failed'] as const).map(value => ({ value, label: settlementLabels[value] })),
]
export function taskSettlementReason(status?: TaskSettlementWireStatus) {
  if (status === 'not_applicable' || status === 'not_charged') return '无需结算，未扣积分'
  if (status === 'failed') return '人工结束结算，未扣积分；上游费用未核实'
  if (status === 'awaiting_bill') return '等待上游账单'
  if (status === 'pending') return '金额已确认，尚未入账'
  if (status === 'awaiting_evidence' || status === 'response_incomplete') return '等待核实用量或计费依据'
  return ''
}

// due_points can remain as the settlement target after posting. Only show it
// as an amount awaiting charge while the ledger explicitly reports pending.
export function showPendingCharge(task: { settlement_status?: TaskSettlementWireStatus; due_points?: string | null }) {
  return task.settlement_status === 'pending' && task.due_points != null
}
export function taskSettlementLabel(task: { status?: string; status_reason?: string; settlement_status?: TaskSettlementWireStatus; actual_charged_points?: string | null; due_points?: string | null }) {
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

type DeliveryTask = { status: string; delivery_status?: TaskDeliveryStatus; progress?: GenerationProgress }

export function isCachingResult(progress?: GenerationProgress) {
  return progress?.stage === 'caching' || progress?.stage === 'retrying' || progress?.stage === 'caching_result' || (progress?.stage === 'fetching_result' && progress.cache_required === true)
}

export function taskDeliveryProgressLabel(task: DeliveryTask, delivered = task.delivery_status === 'delivered') {
  if (delivered) return taskDeliveryLabel('delivered')
  if (task.delivery_status === 'closed' || task.delivery_status === 'failed') return taskDeliveryLabel(task.delivery_status)
  if (task.progress?.stage === 'retrying') return '正在重试缓存'
  if (task.progress?.stage === 'fetching') return '正在获取结果'
  if (task.status === 'submit_unknown') return generationStatusLabel(task.status)
  if (task.delivery_status === 'unconfirmed') return taskDeliveryLabel('unconfirmed')
  if (task.status === 'failed' || task.status === 'expired') return generationStatusLabel(task.status)
  if (isCachingResult(task.progress)) return '正在缓存结果'
  if (task.status === 'settlement_pending' || (task.status === 'succeeded' &&
    (task.delivery_status === 'pending' || task.progress?.cache_required === true))) return taskDeliveryLabel('pending')
  if (task.status === 'running' || task.status === 'queued' || task.status === 'in_progress') {
    if (task.progress?.stage === 'reconciling') return '正在确认结果'
    if (task.progress?.stage === 'fetching_result') return '正在获取结果'
    if (task.progress?.stage === 'generating') return '正在生成'
    if (task.progress?.stage === 'queued') return generationStatusLabel('running')
  }
  if (task.status === 'queued') return generationStatusLabel('running')
  if (task.status === 'reserved') return generationStatusLabel('submitting')
  return generationStatusLabel(task.status)
}

export function upstreamQueueNote(task: { status: string; delivery_status?: TaskDeliveryStatus; progress?: { stage?: string } }) {
  return (!task.delivery_status || task.delivery_status === 'pending') &&
    (task.status === 'queued' || (task.status === 'running' && task.progress?.stage === 'queued')) ? '上游排队中' : ''
}
