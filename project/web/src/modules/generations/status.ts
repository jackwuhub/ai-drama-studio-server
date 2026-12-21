const statuses: Readonly<Record<string, string>> = {
  reserved: '已预占', submitting: '提交中', queued: '排队中', running: '处理中',
  succeeded: '已完成', failed: '失败', submit_unknown: '提交待确认',
  settlement_pending: '待结算', expired: '已过期',
}

export const generationStatusOptions = [
  { value: '', label: '全部任务' },
  ...Object.entries(statuses).map(([value, label]) => ({ value, label })),
]

export const inProgressStatuses = ['reserved', 'submitting', 'queued', 'running', 'settlement_pending']
export function inProgressCount(counts: Record<string, number>) {
  return inProgressStatuses.reduce((sum, status) => sum + (counts[status] ?? 0), 0)
}

export function generationStatusLabel(status: string) {
  return Object.hasOwn(statuses, status) ? statuses[status] : status
}

export function taskSettlementLabel(task: { settlement_status?: string; actual_charged_points?: string | null; due_points?: string | null }) {
  if (task.settlement_status === 'charged' || (task.settlement_status == null && task.actual_charged_points != null)) return '已结算'
  if (task.settlement_status === 'pending' || (task.settlement_status == null && task.due_points != null)) return '待结算'
  return '—'
}
