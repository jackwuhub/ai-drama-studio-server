const rowSelector = '.ant-table-tbody > tr.ant-table-row[data-row-key], tbody > tr[data-workspace-data-row]'
const paneSelector = '.ant-tabs-tabpane[role="tabpanel"], [data-workspace-tab-content]'
const targets = `${rowSelector}, ${paneSelector}`
const waiting = 'data-workspace-data-waiting'
const blocked = '.ant-spin-blur, .ant-tabs-tabpane[aria-hidden="true"], [hidden], [inert]'
const sectionMotion = new Set(['workspace-surface', 'workspace-content', 'workspace-tab-content'])

type Entrance = {
  kind: 'row' | 'tab'
  key: string | null
  phase: 'waiting' | 'playing' | 'done'
  animation?: Animation
}

// Shared by both workspaces, including tables in portalled dialogs. Stable DOM
// rows keep their state across data refreshes; a new row key or tab visit does not.
export function observeWorkspaceDataMotion(root: HTMLElement) {
  if (typeof MutationObserver !== 'function' || typeof IntersectionObserver !== 'function' || !root.animate) return
  const entries = new Map<HTMLElement, Entrance>()
  const visible = new Set<HTMLElement>()
  const ancestorAnimations = new WeakSet<Animation>()
  let frame: number | undefined
  let stopped = false

  const schedule = () => { if (!stopped && frame === undefined) frame = requestAnimationFrame(playVisible) }
  const intersection = new IntersectionObserver(records => {
    for (const { target, isIntersecting, intersectionRect } of records) {
      const node = target as HTMLElement
      if (isIntersecting && intersectionRect.width > 0 && intersectionRect.height > 0) visible.add(node)
      else visible.delete(node)
    }
    schedule()
  })

  function release(node: HTMLElement, entry: Entrance) {
    intersection.unobserve(node)
    visible.delete(node)
    node.removeAttribute(waiting)
    entry.animation?.cancel()
    entry.animation = undefined
    entry.phase = 'done'
  }

  function sync() {
    const present = new Set(root.querySelectorAll<HTMLElement>(targets))
    for (const [node, entry] of entries) {
      if (present.has(node)) continue
      release(node, entry)
      entries.delete(node)
    }
    for (const node of present) {
      const kind = node.matches(paneSelector) ? 'tab' : 'row'
      // Inactive tab panels (and their rows) re-enter on the next visit.
      const hidden = !node.getClientRects().length || !!node.closest('.ant-tabs-tabpane[aria-hidden="true"], [hidden], [inert]')
      const key = node.getAttribute(kind === 'row' ? 'data-row-key' : 'data-workspace-tab-content')
      const prior = entries.get(node)
      if (prior && (hidden || prior.key !== key)) {
        release(node, prior)
        entries.delete(node)
      }
      if (hidden || entries.has(node)) continue
      const entry: Entrance = { kind, key, phase: 'waiting' }
      entries.set(node, entry)
      if (node.matches(':focus-within')) release(node, entry)
      else {
        node.setAttribute(waiting, '')
        intersection.observe(node)
      }
    }
    schedule()
  }

  function ancestorIsEntering(node: HTMLElement) {
    for (let parent = node.parentElement; parent; parent = parent.parentElement) {
      if (parent.hasAttribute(waiting) || parent.hasAttribute('data-workspace-reveal-waiting')) return true
      for (const animation of parent.getAnimations?.() ?? []) {
        if (!sectionMotion.has(animation.id) || animation.playState !== 'running') continue
        if (!ancestorAnimations.has(animation)) {
          ancestorAnimations.add(animation)
          void animation.finished.then(schedule, schedule)
        }
        return true
      }
      if (parent === root) break
    }
    return false
  }

  function playVisible() {
    frame = undefined
    const positions = new Map<Element | null, number>()
    // Query in DOM order: a newly prepended row must animate before later rows.
    for (const node of root.querySelectorAll<HTMLElement>(targets)) {
      const entry = entries.get(node)
      if (entry?.phase !== 'waiting' || !visible.has(node) || node.closest(blocked) || ancestorIsEntering(node)) continue
      if (node.matches(':focus-within')) { release(node, entry); continue }
      const table = entry.kind === 'row' ? node.closest('table') : null
      const index = table ? positions.get(table) ?? 0 : 0
      if (table) positions.set(table, index + 1)
      const animation = node.animate([{ opacity: 0 }, { opacity: 1 }], {
        delay: Math.min(index * 65, 650), duration: entry.kind === 'row' ? 270 : 180,
        easing: 'ease-out', fill: 'backwards',
      })
      animation.id = entry.kind === 'row' ? 'workspace-table-row' : 'workspace-tab-content'
      entry.phase = 'playing'
      entry.animation = animation
      intersection.unobserve(node)
      visible.delete(node)
      node.removeAttribute(waiting)
      const complete = () => {
        if (entry.animation !== animation) return
        entry.phase = 'done'
        entry.animation = undefined
        if (entry.kind === 'tab') schedule()
      }
      void animation.finished.then(complete, complete)
    }
  }

  const mutations = new MutationObserver(records => {
    let changed = false
    for (const record of records) {
      if (record.type === 'childList') {
        for (const nodes of [record.addedNodes, record.removedNodes]) {
          if (Array.from(nodes).some(node => node instanceof Element &&
            (node.matches(`${targets}, table, tbody`) || node.querySelector(targets)))) changed = true
        }
      } else if (record.attributeName === 'data-workspace-reveal-waiting') {
        schedule()
      } else if (record.target instanceof Element &&
        (record.target.matches(targets) || record.target.querySelector(targets))) changed = true
    }
    if (changed) sync()
  })
  mutations.observe(root, { subtree: true, childList: true, attributes: true,
    attributeFilter: ['class', 'style', 'hidden', 'inert', 'open', 'aria-hidden', 'data-row-key', 'data-workspace-tab-content', 'data-workspace-reveal-waiting'],
  })
  const focus = (event: FocusEvent) => {
    if (!(event.target instanceof Element)) return
    for (const [node, entry] of entries) {
      if (entry.phase !== 'done' && node.contains(event.target)) release(node, entry)
    }
    schedule()
  }
  root.addEventListener('focusin', focus)
  sync()
  return () => {
    stopped = true
    mutations.disconnect()
    intersection.disconnect()
    root.removeEventListener('focusin', focus)
    for (const [node, entry] of entries) release(node, entry)
    entries.clear()
    if (frame !== undefined) cancelAnimationFrame(frame)
  }
}
