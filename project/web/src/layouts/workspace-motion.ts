// A surface owns one layered entrance: shorter block fly-ins start while the
// shell is settling. Neither effect changes layout.
const collectionSurfaces = '.catalog-card, .package-option, [data-workspace-reveal="tab-strip"] > .ant-tabs-nav, [data-workspace-reveal="collection-block"]'
const surfaces = `.ant-card, .ops-block, .operator-glass-flow, .summary-card, ${collectionSurfaces}, [data-workspace-reveal="surface"]`
const content = '.ant-card-head, .ant-tabs-nav, .section-heading, .filter-form, .ant-table-wrapper, [data-workspace-reveal="filters"], [data-workspace-reveal="results"], [data-workspace-reveal="content"]'
const collection = '[data-workspace-collection]'
const collectionSettled = 'data-workspace-collection-settled'
const surfacePending = 'data-workspace-surface-pending'
const excluded = '.ant-modal, .ant-drawer, .ant-popover, .ant-tooltip, .ant-table-expanded-row, [data-local-table-scroll], [data-workspace-reveal="off"]'
const waiting = 'data-workspace-reveal-waiting'
const shellMs = 320
const shellFadeMs = 80
const shellStepMs = 70
const contentMs = 220
const contentLeadMs = 90
const contentStepMs = 55
const shellOffset = '0 12px'
const contentOffset = '0 8px'
const maxContentDelay = 220
const maxShellDelay = 350
const easing = 'cubic-bezier(.4,0,.2,1)'

type Entrance = { shell: HTMLElement; blocks: HTMLElement[]; animations: Map<HTMLElement, Animation> }

export function observeWorkspaceReveal(root: HTMLElement) {
  if (typeof IntersectionObserver !== 'function' || typeof MutationObserver !== 'function' || !root.animate || !window.matchMedia) return
  const motion = window.matchMedia('(prefers-reduced-motion: no-preference)')
  if (!motion.matches) return // A preference change must not replay an already painted page.

  const active = new Map<HTMLElement, Entrance>()
  const waitingCollections = new Set([...root.querySelectorAll(collection)].filter(group => !group.closest(excluded)))
  const waitingSurfaces = new Set<HTMLElement>()
  let stopped = false

  function clear(entrance: Entrance) {
    if (active.get(entrance.shell) !== entrance) return
    observer.unobserve(entrance.shell)
    active.delete(entrance.shell)
    for (const node of [entrance.shell, ...entrance.blocks]) node.removeAttribute(waiting)
    entrance.animations.forEach(animation => animation.cancel())
    entrance.animations.clear()
    stopIfDone()
  }

  function stopIfDone() {
    if (!active.size && !waitingCollections.size && !waitingSurfaces.size) stop()
  }

  function ownedBlocks(shell: HTMLElement) {
    const blocks: HTMLElement[] = []
    const explicitShell = shell.matches('[data-workspace-reveal="surface"]')
    const owns = (node: HTMLElement) => {
      const owner = node.closest(surfaces)
      return owner === shell || (explicitShell && owner?.matches('.ant-card') && owner.parentElement?.closest(surfaces) === shell)
    }
    const add = (node: HTMLElement) => {
      if (!node.closest(excluded) && node.getClientRects().length && !blocks.some(block => block.contains(node))) blocks.push(node)
    }
    for (const node of shell.querySelectorAll<HTMLElement>(content)) {
      // A stable explicit wrapper (e.g. the referral canvas) can own the
      // contents of a nested card, but never gives it a second shell effect.
      if (owns(node)) add(node)
    }
    if (!blocks.some(node => !node.matches('.ant-card-head'))) {
      const body = [...shell.querySelectorAll<HTMLElement>('.ant-card-body')].find(owns)
      if (body) add(body)
    }
    return blocks
  }

  function scan(scope: ParentNode, group?: Element) {
    const entrances: Entrance[] = []
    for (const shell of scope.querySelectorAll<HTMLElement>(surfaces)) {
      if (active.has(shell) || shell.closest(excluded)) continue
      const owner = shell.closest(collection)
      // A Card can host the collection and still have its own entrance.
      // Only the first batch of collection items gets a separate entrance.
      if (group ? owner !== group || !shell.matches(collectionSurfaces) : owner && owner !== shell && !shell.matches('[data-workspace-reveal="surface"]')) continue
      const parent = shell.parentElement?.closest(surfaces)
      if (parent && root.contains(parent) && parent !== owner) continue
      if (shell.hasAttribute(surfacePending)) waitingSurfaces.add(shell)
      else if (shell.getClientRects().length && !shell.contains(document.activeElement)) entrances.push({ shell, blocks: ownedBlocks(shell), animations: new Map() })
    }
    // Read all layout boxes before adding any style-affecting attributes.
    for (const entrance of entrances) prepare(entrance)
  }

  function prepare(entrance: Entrance) {
    const { shell, blocks } = entrance
    active.set(shell, entrance)
    for (const node of [shell, ...blocks]) node.setAttribute(waiting, '')
    observer.observe(shell)
  }

  function checkCollection(group: Element) {
    if ([...group.querySelectorAll(collectionSurfaces)].some(node => node.closest(collection) === group && node.getClientRects().length)) {
      waitingCollections.delete(group)
      scan(group, group)
    } else if (group.hasAttribute(collectionSettled)) waitingCollections.delete(group)
  }

  function animate(entrance: Entrance, node: HTMLElement, frames: Keyframe[], delay: number, duration: number, id: string) {
    const animation = node.animate(frames, { delay, duration, fill: 'backwards' })
    animation.id = id
    entrance.animations.set(node, animation)
    // Catch cancellation and release references to detached DOM/animations.
    void animation.finished.catch(() => {}).finally(() => {
      entrance.animations.delete(node)
      if (!entrance.animations.size) clear(entrance)
    })
  }

  const observer = new IntersectionObserver((entries, source) => {
    if (stopped || source !== observer || !motion.matches) return
    let index = 0
    for (const { target, isIntersecting, boundingClientRect: bounds, rootBounds } of entries) {
      const entrance = active.get(target as HTMLElement)
      if (!entrance || entrance.animations.size) continue
      if (!root.contains(target)) { clear(entrance); continue }
      if (!isIntersecting && bounds.height && bounds.top >= (rootBounds?.bottom ?? window.innerHeight)) continue
      // A partially visible card still enters; a fully passed or hidden one
      // is released without delaying content if the visitor scrolls back.
      if (!isIntersecting || !bounds.height || target.contains(document.activeElement)) {
        clear(entrance)
        continue
      }
      const { shell, blocks } = entrance
      source.unobserve(shell)
      const group = shell.parentElement?.closest<HTMLElement>(collection)
      const parentAnimation = group && active.get(group)?.animations.get(group)
      const parentTiming = parentAnimation?.effect?.getComputedTiming()
      const parentRemaining = Math.max(0, (Number(parentTiming?.endTime) || 0) - (Number(parentAnimation?.currentTime) || 0))
      const delay = parentRemaining + Math.min(index++ * shellStepMs, maxShellDelay)
      // Get the parent's opacity to 1 before any child fades, so the two
      // opacities don't multiply even though movement and content overlap.
      animate(entrance, shell, [
        { opacity: 0, translate: shellOffset, offset: 0, easing },
        { opacity: 1, offset: shellFadeMs / shellMs },
        { opacity: 1, translate: 'none', offset: 1 },
      ], delay, shellMs, 'workspace-surface')
      blocks.forEach((block, position) => {
        if (shell.contains(block)) animate(entrance, block, [
          { opacity: 0, translate: contentOffset, easing },
          { opacity: 1, translate: 'none' },
        ], delay + contentLeadMs + Math.min(position * contentStepMs, maxContentDelay), contentMs, 'workspace-content')
      })
      // Replace the pre-paint hiding with WAAPI backwards fill in this same
      // delivery. No animation (including a delayed one) keeps a final style.
      for (const node of [shell, ...blocks]) node.removeAttribute(waiting)
    }
  })

  const mutations = new MutationObserver(records => {
    if (stopped || !motion.matches) return
    const groups = new Set<Element>()
    let removed = false
    for (const { target, addedNodes, removedNodes, type } of records) {
      removed ||= removedNodes.length > 0
      if (!(target instanceof Element)) continue
      const owner = target.closest(collection)
      if (owner && waitingCollections.has(owner) && (addedNodes.length || type === 'attributes')) groups.add(owner)
    }
    if (removed) {
      for (const group of waitingCollections) if (!root.contains(group)) waitingCollections.delete(group)
      for (const shell of waitingSurfaces) if (!root.contains(shell)) waitingSurfaces.delete(shell)
      for (const entrance of active.values()) {
        if (!root.contains(entrance.shell) || entrance.blocks.some(node => !entrance.shell.contains(node))) clear(entrance)
      }
    }
    for (const group of groups) if (waitingCollections.has(group)) checkCollection(group)
    for (const shell of waitingSurfaces) {
      if (shell.hasAttribute(surfacePending)) continue
      waitingSurfaces.delete(shell)
      // The pending shell was visible as a loading placeholder. Only hide
      // and animate when Vue has committed the first settled content.
      if (shell.getClientRects().length && !shell.contains(document.activeElement)) prepare({ shell, blocks: ownedBlocks(shell), animations: new Map() })
    }
    stopIfDone()
  })

  function onFocus(event: FocusEvent) {
    for (const entrance of active.values()) if (entrance.shell.contains(event.target as Node)) clear(entrance)
  }

  function stop() {
    if (stopped) return
    stopped = true
    observer.disconnect()
    mutations.disconnect()
    waitingCollections.clear()
    waitingSurfaces.clear()
    for (const entrance of active.values()) clear(entrance)
    motion.removeEventListener('change', stop)
    root.removeEventListener('focusin', onFocus)
  }

  root.addEventListener('focusin', onFocus)
  motion.addEventListener('change', stop)
  mutations.observe(root, { childList: true, subtree: true, attributeFilter: [collectionSettled, surfacePending] })
  scan(root)
  for (const group of waitingCollections) checkCollection(group)
  stopIfDone()
  return stop
}
