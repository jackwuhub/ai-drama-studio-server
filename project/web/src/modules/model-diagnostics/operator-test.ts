import type { OperatorModelTest, OperatorModelTestMode } from '../../api/types'

export const modeLabels: Record<OperatorModelTestMode, string> = {
  text: '文字生成', text_to_image: '文生图', image_to_image: '图生图',
  text_to_video: '文生视频', image_to_video: '图生视频',
}

export const statusLabels: Record<OperatorModelTest['status'], string> = {
  submitting: '正在提交上游', running: '上游处理中', reconciling: '正在确认结果',
  succeeded: '生成成功', failed: '生成失败', submit_unknown: '上游是否接收尚不明确',
}

export function pollOperatorTest(test: OperatorModelTest) {
  return !['succeeded', 'failed', 'submit_unknown'].includes(test.status) || test.billing.status === 'pending'
}

export function canStartAnotherTest(test: OperatorModelTest | null) {
  return !!test && ['succeeded', 'failed'].includes(test.status) && test.billing.status !== 'pending'
}

export function testMediaType(mode: OperatorModelTestMode) {
  return mode === 'text' ? null : mode.endsWith('_image') ? 'image' : 'video'
}

export interface OperatorTestAttempt { key: string; mode: OperatorModelTestMode; id?: string }

export function readOperatorTestAttempt(storage: Pick<Storage, 'getItem'>, storageKey: string): OperatorTestAttempt | null {
  const raw = storage.getItem(storageKey)
  if (raw === null) return null
  const data = JSON.parse(raw) as Partial<OperatorTestAttempt> | null
  if (!data || typeof data.key !== 'string' || !data.key || !data.mode || !Object.hasOwn(modeLabels, data.mode) ||
      (data.id !== undefined && (typeof data.id !== 'string' || !data.id))) {
    throw new Error('无法读取原测试编号；为避免重复提交，本次不能发起新测试。')
  }
  return { key: data.key, mode: data.mode, ...(data.id ? { id: data.id } : {}) }
}
