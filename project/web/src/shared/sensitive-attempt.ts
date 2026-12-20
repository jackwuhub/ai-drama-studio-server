// Preserve one idempotency key for one exact sensitive operation. A transport
// failure is not proof the server rolled back: retry the same payload/key or
// inspect records, never silently create a fresh attempt.
import { randomUUID } from './uuid.ts'

export class SensitiveAttempt {
  private pending: { fingerprint: string; key: string } | null = null

  keyFor(payload: unknown): string {
    const fingerprint = JSON.stringify(payload)
    if (this.pending && this.pending.fingerprint !== fingerprint) {
      throw new Error('上一次操作结果尚未确认；请先查询记录，不要修改参数重新提交')
    }
    if (!this.pending) this.pending = { fingerprint, key: randomUUID() }
    return this.pending.key
  }

  clear() { this.pending = null }
  get uncertain() { return this.pending !== null }
}
