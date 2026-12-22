import type { AdminReferral, Page } from '../../api/types'

export interface ReferralTreeNode {
  id: string
  account: string
  boundAt?: string
  ancestors: readonly string[]
  expanded: boolean
  loading: boolean
  loaded: boolean
  error: string
  cursor: string
  children: ReferralTreeNode[]
}

type ReadBranch = (account: string, cursor: string, signal: AbortSignal) => Promise<Page<AdminReferral>>

export function referralTreeNode(id: string, account: string, ancestors: readonly string[] = [], boundAt?: string): ReferralTreeNode {
  return { id, account, boundAt, ancestors, expanded: false, loading: false, loaded: false, error: '', cursor: '', children: [] }
}

export async function readReferralTreePage(node: ReferralTreeNode, read: ReadBranch, signal: AbortSignal, explain: (error: unknown) => string, merge?: (items: AdminReferral[]) => void) {
  if (signal.aborted || node.loading || (node.loaded && !node.cursor)) return
  node.loading = true
  node.error = ''
  try {
    const cursor = node.cursor
    const page = await read(node.account, cursor, signal)
    if (signal.aborted) return
    if (cursor && page.next_cursor === cursor) throw new Error('分页未推进，请重试。')
    const items = page.items.filter(item => item.upstream_user_id === node.id)
    if (merge) merge(items)
    else {
      const ancestors = [...node.ancestors, node.id]
      const seen = new Set([...ancestors, ...node.children.map(child => child.id)])
      for (const item of items) {
        if (seen.has(item.downstream_user_id)) continue
        seen.add(item.downstream_user_id)
        node.children.push(referralTreeNode(item.downstream_user_id, item.downstream_account, ancestors, item.bound_at))
      }
    }
    node.cursor = page.next_cursor || ''
    node.loaded = true
  } catch (error) {
    if (!signal.aborted) node.error = explain(error) || '无法读取直属下游，请重试。'
  } finally {
    if (!signal.aborted) node.loading = false
  }
}
