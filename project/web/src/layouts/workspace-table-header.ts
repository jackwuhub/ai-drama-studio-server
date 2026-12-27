import { watchPostEffect, type Ref } from 'vue'

const isolatedTable = '.ant-modal, .ant-drawer, .ant-popover, .ant-table-expanded-row, [data-local-table-scroll]'

function tableViewport(table: HTMLTableElement, content: HTMLElement) {
  for (let node = table.parentElement; node && node !== content; node = node.parentElement) {
    if (/^(auto|scroll)$/.test(getComputedStyle(node).overflowX)) return node
  }
  return table.closest<HTMLElement>('.ant-table-content, .ant-table-container') ?? table
}

export function useWorkspaceTableHeader(contentRef: Ref<HTMLElement | null>, slotRef: Ref<HTMLElement | null>) {
  watchPostEffect(onCleanup => {
    const content = contentRef.value
    const slot = slotRef.value
    const header = slot?.parentElement
    if (!content || !slot || !header) return

    let frame = 0
    let source: HTMLTableElement | undefined
    let mirror: HTMLTableElement | undefined
    let rail: HTMLDivElement | undefined
    let dirty = true
    let tables: HTMLTableElement[] = []
    let scan = true

    const clear = () => {
      header.removeAttribute('data-workspace-columns-docked')
      source?.removeAttribute('data-columns-mirrored')
      if (mirror) slot.replaceChildren()
      source = mirror = undefined
      rail = undefined
    }
    const update = () => {
      frame = 0
      if (scan) {
        tables = [...content.querySelectorAll<HTMLTableElement>('table')].filter(table =>
          !table.closest(isolatedTable) && !table.parentElement?.closest('table'))
        scan = false
      }
      const bounds = header.getBoundingClientRect()
      let active: HTMLTableElement | undefined
      for (const table of tables) {
        const head = table.tHead?.getBoundingClientRect()
        const body = table.tBodies[0]?.getBoundingClientRect()
        if (head?.width && head.height && head.height <= bounds.height && head.top <= bounds.bottom && body && body.bottom > bounds.bottom) {
          active = table
          break
        }
      }
      if (!active?.tHead) { clear(); return }

      const viewport = tableViewport(active, content)
      const rect = viewport.getBoundingClientRect()
      const tableRect = active.getBoundingClientRect()
      // Align to the visible horizontal window, not the scrolled table origin.
      const start = rect.left + viewport.clientLeft
      const end = start + viewport.clientWidth
      const visibleStart = Math.max(start, tableRect.left)
      const width = Math.min(end, tableRect.right) - visibleStart
      if (width <= 0) { clear(); return }
      if (dirty || active !== source || !rail || !mirror) {
        // Rebuilding the labels in place must not replay the dock animation.
        if (active !== source) source?.removeAttribute('data-columns-mirrored')
        const wrapper = active.closest<HTMLElement>('.ant-table-wrapper')?.cloneNode(false) as HTMLElement | undefined
        const surface = active.closest<HTMLElement>('.ant-table')?.cloneNode(false) as HTMLElement | undefined
        rail = document.createElement('div')
        rail.className = 'workspace-column-rail'
        mirror = active.cloneNode(false) as HTMLTableElement
        mirror.removeAttribute('id')
        const columns = active.querySelector(':scope > colgroup')?.cloneNode(true)
        if (columns) mirror.append(columns)
        mirror.append(active.tHead.cloneNode(true))
        mirror.querySelectorAll('[id]').forEach(node => node.removeAttribute('id'))
        // Page-scoped fixed-column backgrounds can also match the cloned header.
        // The dock uses the navigation surface for every cell.
        mirror.querySelectorAll<HTMLElement>('th, td').forEach(cell => { cell.style.background = 'transparent' })
        rail.append(mirror)
        if (wrapper && surface) { surface.append(rail); wrapper.append(surface); slot.replaceChildren(wrapper) }
        else slot.replaceChildren(rail)
        source = active
        dirty = false
      }
      const direction = getComputedStyle(active).direction
      rail.style.direction = direction
      mirror.style.width = `${tableRect.width}px`
      const originalCells = [...active.tHead.rows].flatMap(row => [...row.cells])
      const cells = [...mirror.tHead!.rows].flatMap(row => [...row.cells])
      // Widths come from the laid-out table, including auto-sized columns.
      const widths = originalCells.map(cell => cell.getBoundingClientRect().width)
      if (active.tHead.rows.length === 1 && originalCells.every(cell => cell.colSpan === 1)) {
        let columns = mirror.querySelector('colgroup')
        if (!columns || columns.children.length !== widths.length) {
          columns?.remove()
          columns = document.createElement('colgroup')
          columns.append(...widths.map(() => document.createElement('col')))
          mirror.prepend(columns)
        }
        Array.from(columns.querySelectorAll('col')).forEach((column, index) => { column.style.width = `${widths[index]}px` })
      }
      slot.style.left = `${visibleStart - bounds.left - header.clientLeft}px`
      slot.style.width = `${width}px`
      header.setAttribute('data-workspace-columns-docked', '')
      active.setAttribute('data-columns-mirrored', '')
      rail.scrollLeft = Math.max(0, visibleStart - tableRect.left)
      const mobileToggle = header.querySelector<HTMLElement>('.pro-mobile-toggle')
      // Clip the labels beneath the menu control, without moving the columns.
      const mobileInset = mobileToggle?.offsetWidth ? Math.max(0, mobileToggle.getBoundingClientRect().right + 6 - visibleStart) : 0
      slot.style.setProperty('--workspace-mobile-dock-inset', `${mobileInset}px`)
      const fixed = cells.filter(cell => cell.classList.contains('ant-table-cell-fix-right') || cell.classList.contains('ant-table-cell-fix-left'))
      const left = Math.max(visibleStart, ...fixed.filter(cell => cell.classList.contains('ant-table-cell-fix-left')).map(cell => cell.getBoundingClientRect().right))
      const right = Math.min(visibleStart + width, ...fixed.filter(cell => cell.classList.contains('ant-table-cell-fix-right')).map(cell => cell.getBoundingClientRect().left))
      for (const cell of cells) {
        if (fixed.includes(cell)) continue
        const box = cell.getBoundingClientRect()
        cell.style.clipPath = `inset(0 ${Math.max(0, box.right - right)}px 0 ${Math.max(0, left - box.left)}px)`
      }
    }
    const schedule = () => { if (!frame) frame = requestAnimationFrame(update) }
    const refresh = () => { dirty = true; schedule() }
    const mutations = new MutationObserver(records => {
      if (records.some(record => record.type === 'childList')) scan = true
      if (source && records.some(record => source?.tHead?.contains(record.target) || record.target === source)) dirty = true
      schedule()
    })
    mutations.observe(content, { subtree: true, childList: true, characterData: true, attributes: true, attributeFilter: ['class', 'style', 'hidden', 'open'] })
    const resize = typeof ResizeObserver === 'function' ? new ResizeObserver(refresh) : undefined
    resize?.observe(content)
    resize?.observe(header)
    window.addEventListener('resize', refresh)
    window.addEventListener('scroll', schedule, { passive: true })
    content.addEventListener('scroll', schedule, { capture: true, passive: true })
    schedule()
    onCleanup(() => {
      mutations.disconnect()
      resize?.disconnect()
      window.removeEventListener('resize', refresh)
      window.removeEventListener('scroll', schedule)
      content.removeEventListener('scroll', schedule, true)
      cancelAnimationFrame(frame)
      clear()
    })
  })
}
