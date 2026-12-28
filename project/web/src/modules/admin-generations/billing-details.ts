import type { AdminBillingStage, AdminGeneration, AdminGenerationBillingDetails, AdminGenerationSettlementReason } from '../../api/types'
import { taskSettlementLabel } from '../generations/status.ts'

export const adminBillingOptions = [
  { value: '', label: '全部账务状态' },
  { value: 'awaiting_calculation', label: '待计费' },
  { value: 'awaiting_accounting', label: '待核实' },
  { value: 'settled', label: '已完成' },
  { value: 'failed', label: '已终止' },
] as const

export function adminBillingLabel(task: Pick<AdminGeneration, 'billing_stage' | 'settlement_status' | 'delivery_status'>) {
  if (task.billing_stage === 'not_applicable' && task.delivery_status === 'failed') return '已终止'
  const labels: Record<AdminBillingStage, string> = {
    awaiting_calculation: '待计费', awaiting_accounting: '待核实', settled: '已完成', failed: '已终止', not_applicable: '—',
  }
  return task.billing_stage ? labels[task.billing_stage] ?? '—' : taskSettlementLabel(task)
}

const pricingLabels = { request: '按次计费', image: '按张计费', second: '按秒计费', token: '按 Token 计费', tiered: '分阶梯计费' }
const billingBasisLabels = { original_statement: '核实结算', response_usage: '回传计费', provider_ledger: '上游消费记录' }
const reasonLabels = {
  missing_request_id: '缺少上游请求 ID，无法自动匹配账单',
  awaiting_statement: '等待核对上游账单',
  awaiting_charge: '账单已核对，尚未扣款',
  awaiting_evidence: '等待核实用量或计费依据',
  awaiting_final_verification: '积分已入账，尚未完成原单核实结算',
}
const tokenFormat = new Intl.NumberFormat('zh-CN')

function knownLabel(labels: Readonly<Record<string, string>>, key?: string) {
  return key && Object.hasOwn(labels, key) ? labels[key] : undefined
}

export function operatorSettlementReason(reason?: AdminGenerationSettlementReason) {
  return knownLabel(reasonLabels, reason)
}

export function hasUpstreamRefund(value?: string | null) {
  return value != null && Number.isFinite(Number(value)) && Number(value) > 0
}

function count(value?: number | null) {
  if (value == null || !Number.isSafeInteger(value) || value < 0) return '未记录'
  return tokenFormat.format(value)
}

export function operatorBillingRows(type: AdminGeneration['type'], detail?: AdminGenerationBillingDetails) {
  if (!detail && type !== 'text') return []
  const rows: { label: string; value: string }[] = []
  const currentMode = knownLabel(pricingLabels, detail?.current_pricing_mode)
  const currentBasis = knownLabel(billingBasisLabels, detail?.current_billing_basis)
  const taskMode = knownLabel(pricingLabels, detail?.pricing_mode)
  const billingBasis = knownLabel(billingBasisLabels, detail?.billing_basis)
  if (currentMode && taskMode && currentMode !== taskMode) rows.push({ label: '当前模型计费方式', value: currentMode })
  if (currentBasis && billingBasis && currentBasis !== billingBasis) rows.push({ label: '当前模型计费依据', value: currentBasis })
  rows.push({ label: currentMode && taskMode && currentMode !== taskMode ? '任务计费方式' : '计费方式', value: taskMode ?? '未记录' })
  if (billingBasis) rows.push({ label: '结算依据', value: billingBasis })
  if (detail?.statement_confirmed) rows.push({ label: '原单账单', value: '已核对' })
  if (detail?.matched_tier) rows.push({ label: '命中阶梯', value: detail.matched_tier })
  if (type === 'text' && detail?.usage_source) {
    rows.push({ label: 'Token 来源', value: detail.usage_source === 'statement' ? '已核对的上游账单' : '生成回传' })
  }
  if (type === 'text') {
    rows.push(
      { label: '输入 Token', value: count(detail?.input_tokens) },
      { label: '输出 Token', value: count(detail?.output_tokens) },
      { label: '总 Token', value: count(detail?.total_tokens) },
    )
  }
  return rows
}
