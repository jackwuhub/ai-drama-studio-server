type DetailTab =
  | { kind: 'task' | 'user' | 'key'; id: string }
  | { kind: 'consumption'; id: string; offering: string }

const validID = (id: string) => /^[a-zA-Z0-9_-]{1,128}$/.test(id)

export function readDetailTab(hash: string, admin: boolean): DetailTab | undefined {
  const match = /^#detail\/(task|user|key|consumption)\/([^/]+)(?:\/([^/]+))?$/.exec(hash)
  if (!match) return
  const [, kind, id, offering] = match
  if (!validID(id) || (admin ? kind !== 'user' : kind === 'user')) return
  if (kind === 'consumption') return offering && validID(offering) ? { kind, id, offering } : undefined
  if (!offering && (kind === 'task' || kind === 'user' || kind === 'key')) return { kind, id }
}

export function openDetailTab(detail: DetailTab, admin: boolean) {
  const hash = `#detail/${detail.kind}/${detail.id}${detail.kind === 'consumption' ? `/${detail.offering}` : ''}`
  if (!readDetailTab(hash, admin)) return
  const url = new URL(window.location.href)
  url.search = ''
  url.hash = hash
  window.open(url.href, '_blank', 'noopener,noreferrer')
}
