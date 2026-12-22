import type { AdminReferral } from '../../api/types'
import { referralTreeNode, type ReferralTreeNode } from './referral-tree.ts'

export function createReferralMap() {
  return { nodes: new Map<string, ReferralTreeNode>(), parents: new Map<string, string>() }
}

export function mergeReferralEdges(map: ReturnType<typeof createReferralMap>, records: readonly AdminReferral[]) {
  const createdParents = new Set<string>()
  for (const edge of records) {
    const parentId = edge.upstream_user_id, childId = edge.downstream_user_id
    if (parentId === childId || map.parents.has(childId)) continue
    // Existing data represents a forest. Never allow a page to introduce a cycle.
    let ancestor: string | undefined = parentId
    while (ancestor && ancestor !== childId) ancestor = map.parents.get(ancestor)
    if (ancestor) continue

    if (!map.nodes.has(parentId)) map.nodes.set(parentId, referralTreeNode(parentId, edge.upstream_account))
    if (!map.nodes.has(childId)) map.nodes.set(childId, referralTreeNode(childId, edge.downstream_account))
    const parent = map.nodes.get(parentId)!, child = map.nodes.get(childId)!
    if (!parent.children.length) createdParents.add(parentId)
    child.boundAt = edge.bound_at
    parent.children.push(child)
    map.parents.set(childId, parentId)
  }
  return createdParents
}

export const CARD_WIDTH = 190
export const CARD_HEIGHT = 70
export const MIN_SCALE = .02
export const MAX_SCALE = 2.5
const ROW = CARD_HEIGHT + 64
const COLUMN = CARD_WIDTH + 28

type PlacedNode = { node: ReferralTreeNode; x: number; y: number; root: boolean; color: number }

export function layoutReferralMap(roots: readonly ReferralTreeNode[], includePlatform = false) {
  const nodes: PlacedNode[] = [], edges: { id: string; color: number; path: string }[] = []
  let slot = 0, height = 0

  function place(node: ReferralTreeNode, depth: number, color: number): number {
    const y = depth * ROW
    const children = node.expanded ? node.children : []
    const entry = { node, x: 0, y, root: depth === 0, color }
    nodes.push(entry)
    height = Math.max(height, y + CARD_HEIGHT)
    if (!children.length) return entry.x = slot++ * COLUMN + CARD_WIDTH / 2

    const centers = children.map(child => place(child, depth + 1, color))
    entry.x = (centers[0]! + centers[centers.length - 1]!) / 2
    for (let i = 0; i < centers.length; i++) {
      const x = centers[i]!, start = y + CARD_HEIGHT, middle = (start + y + ROW) / 2
      edges.push({ id: children[i]!.id, color, path: `M${entry.x},${start} C${entry.x},${middle} ${x},${middle} ${x},${y + ROW}` })
    }
    return entry.x
  }

  const rootCenters = roots.map((root, index) => {
    if (index) slot += .28
    let hash = 0
    for (const char of root.id) hash = (hash * 31 + char.charCodeAt(0)) >>> 0
    const color = hash % 5
    return { id: root.id, x: place(root, includePlatform ? 1 : 0, color), color }
  })
  const width = Math.max(0, slot * COLUMN - (COLUMN - CARD_WIDTH))
  const platform = includePlatform && rootCenters.length ? { x: width / 2, y: 0 } : undefined
  if (platform) {
    const middle = (CARD_HEIGHT + ROW) / 2
    for (const { id, x, color } of rootCenters) {
      edges.push({ id, color, path: `M${platform.x},${CARD_HEIGHT} C${platform.x},${middle} ${x},${middle} ${x},${ROW}` })
    }
  }
  return { nodes, edges, width, height, platform }
}

export function zoomReferralView(view: { x: number; y: number; scale: number }, next: number, anchorX: number, anchorY: number) {
  const scale = Math.max(MIN_SCALE, Math.min(MAX_SCALE, next))
  const ratio = scale / view.scale
  return { x: anchorX - (anchorX - view.x) * ratio, y: anchorY - (anchorY - view.y) * ratio, scale }
}

export function fitReferralView(layout: ReturnType<typeof layoutReferralMap>, width: number, height: number, readable = false) {
  if (!layout.nodes.length) return { x: 0, y: 0, scale: 1 }
  const padding = 24
  const fitted = Math.min((width - padding * 2) / layout.width, (height - padding * 2) / layout.height, 1)
  if (readable && fitted < .8) {
    const scale = Math.max(MIN_SCALE, Math.min(1, (width - padding * 2) / CARD_WIDTH))
    const first = layout.platform ?? layout.nodes[0]!
    return { x: width / 2 - first.x * scale, y: padding, scale }
  }
  const scale = Math.max(MIN_SCALE, fitted)
  return { x: (width - layout.width * scale) / 2, y: (height - layout.height * scale) / 2, scale }
}
