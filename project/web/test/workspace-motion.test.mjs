import assert from 'node:assert/strict'
import { test } from 'node:test'
import { observeWorkspaceReveal } from '../src/layouts/workspace-motion.ts'

const waiting = 'data-workspace-reveal-waiting'

function fixture(t, reduced = false) {
  let observer, mutations
  class Node extends EventTarget {
    constructor(selector = '', options = {}) { super(); Object.assign(this, { selector, ...options }) }
    children = []
    attributes = new Set()
    animations = []
    append(...nodes) { for (const node of nodes) { node.parentElement = this; this.children.push(node) }; return this }
    remove(node) { this.children.splice(this.children.indexOf(node), 1); node.parentElement = null }
    contains(node) { return node === this || this.children.some(child => child.contains(node)) }
    matches(selector) { return !!this.selector && selector.split(', ').includes(this.selector) }
    closest(selector) { return this.matches(selector) ? this : this.parentElement?.closest(selector) ?? null }
    querySelectorAll(selector) { return this.children.flatMap(node => [...(node.matches(selector) ? [node] : []), ...node.querySelectorAll(selector)]) }
    getClientRects() { return this.hidden ? [] : [{}] }
    setAttribute(name) { this.attributes.add(name) }
    hasAttribute(name) { return this.attributes.has(name) }
    removeAttribute(name) { this.attributes.delete(name) }
    animate(frames, timing) {
      const { promise, resolve, reject } = Promise.withResolvers()
      const effect = { frames, timing, finished: promise, finish: resolve, cancel() { effect.cancelled = true; reject(new DOMException('Cancelled', 'AbortError')) } }
      this.animations.push(effect)
      return effect
    }
  }
  const motion = Object.assign(new EventTarget(), { matches: !reduced })
  const globals = {
    Element: Node, document: { activeElement: null }, window: { matchMedia: () => motion, innerHeight: 800 },
    IntersectionObserver: class {
      targets = new Set()
      constructor(callback) { this.callback = callback; observer = this }
      observe(node) { this.targets.add(node) }
      unobserve(node) { this.targets.delete(node) }
      disconnect() { this.targets.clear() }
    },
    MutationObserver: class {
      constructor(callback) { this.callback = callback; mutations = this }
      observe() { this.active = true }
      disconnect() { this.active = false }
    },
  }
  for (const [key, value] of Object.entries(globals)) {
    const descriptor = Object.getOwnPropertyDescriptor(globalThis, key)
    Object.defineProperty(globalThis, key, { configurable: true, value })
    t.after(() => { if (descriptor) Object.defineProperty(globalThis, key, descriptor); else delete globalThis[key] })
  }
  const root = new Node()
  const enter = (...nodes) => observer.callback(nodes.map(node => {
    const { top = 100, height = 100 } = node
    return { target: node, isIntersecting: top < 800 && top + height > 0, boundingClientRect: { top, height }, rootBounds: { top: 0, bottom: 800 } }
  }), observer)
  const mutate = (target, addedNodes = [], removedNodes = []) => mutations.callback([{ target, addedNodes, removedNodes }])
  const focus = node => { const event = new Event('focusin'); Object.defineProperty(event, 'target', { value: node }); root.dispatchEvent(event) }
  const start = () => { const stop = observeWorkspaceReveal(root); t.after(() => stop?.()); return stop }
  return { root, Node, start, enter, mutate, focus, motion, get observer() { return observer }, get mutations() { return mutations } }
}

test('short inner fly-ins overlap one moving shell, without compounding opacity', t => {
  const f = fixture(t)
  const card = new f.Node('.ant-card')
  const head = new f.Node('.ant-card-head')
  const body = new f.Node('.ant-card-body')
  const filters = new f.Node('.filter-form')
  const table = new f.Node('.ant-table-wrapper')
  const nestedTable = new f.Node('.ant-table-wrapper')
  const nestedCard = new f.Node('.ant-card').append(new f.Node('.ant-table-wrapper'))
  const popup = new f.Node('.ant-modal').append(new f.Node('.ant-card'))
  const local = new f.Node('[data-local-table-scroll]').append(new f.Node('.ant-table-wrapper'))
  const other = Array.from({ length: 7 }, () => new f.Node('.ant-card').append(new f.Node('.ant-card-body')))
  f.root.append(card.append(head, body.append(filters, table.append(nestedTable), nestedCard, local)), popup, ...other)
  f.start()
  assert.deepEqual([...f.observer.targets], [card, ...other])
  for (const node of [card, head, filters, table]) assert.ok(node.attributes.has(waiting))
  for (const node of [body, nestedTable, nestedCard, ...nestedCard.children, ...local.children, ...popup.children]) assert.ok(!node.attributes.has(waiting))
  f.enter(card, ...other)
  const shell = card.animations[0]
  assert.equal(shell.id, 'workspace-surface')
  assert.deepEqual(shell.frames, [
    { opacity: 0, translate: '0 12px', offset: 0, easing: 'cubic-bezier(.4,0,.2,1)' },
    { opacity: 1, offset: .25 },
    { opacity: 1, translate: 'none', offset: 1 },
  ])
  assert.equal(shell.timing.duration, 320)
  for (const [node, position] of [[head, 0], [filters, 1], [table, 2], [other[0].children[0], 0]]) {
    assert.ok(!node.attributes.has(waiting))
    const [block] = node.animations
    assert.equal(block.id, 'workspace-content')
    assert.deepEqual(block.frames, [
      { opacity: 0, translate: '0 8px', easing: 'cubic-bezier(.4,0,.2,1)' },
      { opacity: 1, translate: 'none' },
    ])
    const parentShell = node.closest('.ant-card').animations[0]
    assert.equal(block.timing.duration, 220)
    const relativeDelay = block.timing.delay - parentShell.timing.delay
    assert.equal(relativeDelay, 90 + position * 55)
    assert.ok(relativeDelay >= parentShell.timing.duration * parentShell.frames[1].offset)
    assert.ok(relativeDelay < parentShell.timing.duration)
  }
  assert.deepEqual(other.map(node => node.animations[0]?.timing.delay), [70, 140, 210, 280, 350, 350, 350])
  assert.equal(f.observer.targets.size, 0)
})

test('offscreen reveal is once-only; focus, replacement, teardown and runtime reduced motion release all hiding', t => {
  const f = fixture(t)
  const table = new f.Node('.ant-table-wrapper')
  const card = new f.Node('.ant-card', { top: 910 }).append(table)
  const above = new f.Node('.ant-card', { top: -120 })
  const lower = new f.Node('.ant-card', { top: 1000 })
  const focused = new f.Node('.ant-card', { top: 1050 }).append(new f.Node())
  f.root.append(card, above, lower, focused)
  const stop = f.start()
  f.enter(card, above, lower, focused)
  assert.ok(card.attributes.has(waiting))
  assert.ok(!above.attributes.has(waiting))
  assert.equal(above.animations.length, 0)
  f.focus(focused.children[0])
  assert.ok(!focused.attributes.has(waiting))
  card.top = 100
  f.enter(card, focused)
  f.enter(card)
  assert.equal(card.animations.length, 1)
  assert.equal(focused.animations.length, 0)
  const replacement = new f.Node('.ant-table-wrapper')
  card.remove(table)
  card.append(replacement)
  f.mutate(card, [replacement], [table])
  assert.ok(card.animations[0].cancelled && table.animations[0].cancelled)
  assert.ok(!replacement.attributes.has(waiting))
  assert.equal(replacement.animations.length, 0)
  assert.ok(lower.attributes.has(waiting))
  f.motion.matches = false
  f.motion.dispatchEvent(new Event('change'))
  assert.equal(f.observer.targets.size, 0)
  assert.ok(!f.mutations.active && !lower.attributes.has(waiting))
  f.motion.matches = true
  f.motion.dispatchEvent(new Event('change'))
  f.enter(lower)
  assert.equal(lower.animations.length, 0)
  stop()
})

test('initial reduced motion never installs observers or hides content', t => {
  const f = fixture(t, true)
  const card = new f.Node('.ant-card')
  f.root.append(card)
  assert.equal(f.start(), undefined)
  assert.equal(f.observer, undefined)
  assert.equal(f.mutations, undefined)
  assert.equal(card.attributes.size, 0)
})

test('only the first async collection batch enters; placeholders and later card replacements do not replay', t => {
  const f = fixture(t)
  const group = new f.Node('[data-workspace-collection]')
  f.root.append(group)
  f.start()
  const empty = new f.Node()
  group.append(empty)
  f.mutate(group, [empty])
  const grid = new f.Node()
  const item = new f.Node('.catalog-card').append(new f.Node('[data-workspace-reveal="content"]'))
  grid.append(item)
  group.remove(empty)
  group.append(grid)
  f.mutate(group, [grid], [empty])
  assert.ok(item.attributes.has(waiting))
  f.enter(item)
  assert.equal(item.animations.length, 1)
  const next = new f.Node('.catalog-card')
  grid.remove(item)
  grid.append(next)
  f.mutate(grid, [next], [item])
  assert.ok(item.animations[0].cancelled)
  assert.ok(!next.attributes.has(waiting))
  f.enter(next)
  assert.equal(next.animations.length, 0)
})

test('an empty or failed initial collection response ends the entrance window', t => {
  const f = fixture(t)
  const group = new f.Node('[data-workspace-collection]')
  f.root.append(group)
  f.start()
  group.setAttribute('data-workspace-collection-settled')
  f.mutations.callback([{ target: group, type: 'attributes', addedNodes: [], removedNodes: [] }])
  assert.equal(f.mutations.active, false)
  const card = new f.Node('.package-option')
  group.append(card)
  f.mutate(group, [card])
  f.enter(card)
  assert.equal(card.animations.length, 0)
  assert.equal(card.attributes.size, 0)
})

test('an initial async surface waits for stable content and does not reenter on refresh', t => {
  const f = fixture(t)
  const pending = 'data-workspace-surface-pending'
  const shell = new f.Node('[data-workspace-reveal="surface"]')
  const loading = new f.Node('[data-workspace-reveal="content"]')
  const settled = new f.Node('[data-workspace-reveal="content"]')
  shell.setAttribute(pending)
  f.root.append(shell.append(loading))
  f.start()
  assert.ok(!shell.attributes.has(waiting) && !f.observer.targets.has(shell))
  shell.remove(loading)
  shell.append(settled)
  shell.removeAttribute(pending)
  f.mutate(shell, [settled], [loading])
  f.enter(shell)
  assert.equal(shell.animations.length, 1)
  assert.equal(settled.animations.length, 1)
  assert.equal(loading.animations.length, 0)
  const next = new f.Node('[data-workspace-reveal="content"]')
  shell.remove(settled)
  shell.append(next)
  f.mutate(shell, [next], [settled])
  f.enter(shell)
  assert.equal(shell.animations.length, 1)
  assert.equal(next.animations.length, 0)
})
