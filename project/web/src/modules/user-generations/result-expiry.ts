export function remainingDownloadSeconds(expiresAt: string | undefined, now: number): number | undefined {
  if (!expiresAt) return undefined
  const timestamp = Date.parse(expiresAt)
  if (!Number.isFinite(timestamp)) return undefined
  return Math.max(0, Math.ceil((timestamp - now) / 1000))
}
