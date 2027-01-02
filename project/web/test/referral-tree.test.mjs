import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import ts from 'typescript'
import { createRenderer, h, nextTick, reactive } from 'vue'
import { compileScript, parse } from 'vue/compiler-sfc'
import { readReferralTreePage, referralTreeNode } from '../src/modules/admin-referrals/referral-tree.ts'
import { createReferralMap, fitReferralView, layoutReferralMap, MAX_SCALE, mergeReferralEdges, MIN_SCALE, zoomReferralView } from '../src/modules/admin-referrals/referral-map.ts'

const edge = (parent, child) => ({ upstream_user_id: parent, upstream_account: `acct-${parent}`, downstream_user_id: child, downstream_account: `acct-${child}`, bound_at: '2026-12-20T01:00:00Z' })
const explain = error => error.message

test('referral tree loads only the requested branch, paginates independently, and guards against cycles and duplicate edges', async () => {
  const root = referralTreeNode('a', 'acct-a')
  const signal = new AbortController().signal
  const calls = []
  const read = async (account, cursor, requestSignal) => {
    assert.equal(requestSignal, signal)
    calls.push([account, cursor])
    if (account === 'acct-b') return { items: [edge('b', 'a'), edge('b', 'd'), edge('another-account', 'e')] }
    if (cursor) return { items: [edge('a', 'b'), edge('a', 'c')] }
    return { items: [edge('a', 'b'), edge('a', 'a')], next_cursor: 'next-root' }
  }
  await readReferralTreePage(root, read, signal, explain)
  const [branch] = root.children
  assert.equal(branch.expanded, false)
  assert.equal(branch.loaded, false)
  assert.deepEqual(calls, [['acct-a', '']])

  await readReferralTreePage(branch, read, signal, explain)
  assert.deepEqual(branch.children.map(child => child.id), ['d'])
  assert.equal(branch.children[0].boundAt, edge('b', 'd').bound_at)
  assert.equal(root.cursor, 'next-root')

  await readReferralTreePage(root, read, signal, explain)
  await readReferralTreePage(root, read, signal, explain)
  assert.deepEqual(root.children.map(child => child.id), ['b', 'c'])
  assert.deepEqual(calls, [['acct-a', ''], ['acct-b', ''], ['acct-a', 'next-root']])
})

test('branch prevents concurrent reads and retries a failed page without losing loaded children or cursor', async () => {
  const root = referralTreeNode('a', 'acct-a')
  const signal = new AbortController().signal
  let resolvePage
  let calls = 0
  const readFirst = () => { calls++; return new Promise(resolve => { resolvePage = resolve }) }
  const pending = readReferralTreePage(root, readFirst, signal, explain)
  await readReferralTreePage(root, readFirst, signal, explain)
  assert.equal(calls, 1)
  resolvePage({ items: [edge('a', 'b')], next_cursor: 'page-2' })
  await pending
  await readReferralTreePage(root, async () => { throw new Error('读取失败') }, signal, explain)
  assert.equal(root.error, '读取失败')
  assert.equal(root.loading, false)
  assert.equal(root.cursor, 'page-2')
  assert.deepEqual(root.children.map(child => child.id), ['b'])
  await readReferralTreePage(root, async (_account, cursor) => {
    assert.equal(cursor, 'page-2')
    return { items: [edge('a', 'c')] }
  }, signal, explain)
  assert.equal(root.error, '')
  assert.deepEqual(root.children.map(child => child.id), ['b', 'c'])
})

test('aborting the graph discards late results, and a successful empty read marks a leaf', async () => {
  const root = referralTreeNode('a', 'acct-a')
  const controller = new AbortController()
  await readReferralTreePage(root, async () => {
    controller.abort()
    return { items: [edge('a', 'b')] }
  }, controller.signal, explain)
  assert.deepEqual(root.children, [])
  assert.equal(root.loaded, false)

  const leaf = referralTreeNode('leaf', 'acct-leaf')
  await readReferralTreePage(leaf, async () => ({ items: [] }), new AbortController().signal, explain)
  assert.equal(leaf.loaded, true)
  assert.deepEqual(leaf.children, [])
  assert.equal(leaf.error, '')
})

test('relation canvas uses submitted dates and resets on a successful query or exit', () => {
  const view = readFileSync(new URL('../src/modules/admin-referrals/index.vue', import.meta.url), 'utf8')
  const map = readFileSync(new URL('../src/modules/admin-referrals/ReferralMap.vue', import.meta.url), 'utf8')
  const layout = readFileSync(new URL('../src/layouts/WorkspaceLayout.vue', import.meta.url), 'utf8')
  const workspace = readFileSync(new URL('../src/workspace/use-workspace.ts', import.meta.url), 'utf8')
  assert.match(layout, /'workspace-canvas': canvasPage/)
  assert.match(view, /<ReferralMap :key="state.adminReferralQueryRevision"/)
  assert.match(view, /function resetTree\(\) \{\s+treeRequest\.abort\(\)/)
  assert.match(view, /onBeforeUnmount\(\(\) => treeRequest\.abort\(\)\)/)
  assert.match(view, /<a-card class="referral-filters" title="邀请关系筛选" data-workspace-reveal="surface">\s*<a-form layout="vertical" class="filter-form"/)
  assert.match(view, /<div class="referral-map-surface" data-workspace-reveal="surface" :data-workspace-surface-pending=[^>]+>\s*<ReferralMap :key="state.adminReferralQueryRevision"/)
  assert.match(view, /<a-row :gutter="12" align="bottom">/)
  assert.match(view, /padding-block: var\(--workspace-content-top\);\s*padding-inline: var\(--workspace-content-inline\)/)
  assert.match(map, /<a-card class="map"[^>]*>\s*<div class="map-toolbar"[\s\S]*?<div ref="viewport"[\s\S]*?<\/a-card>/)
  assert.match(map, /grid-template: "toolbar" auto "viewport" minmax\(0, 1fr\) \/ minmax\(0, 1fr\);\s*row-gap: 16px;/)
  assert.match(map, /\.map-toolbar \{\s*grid-area: toolbar;/)
  assert.match(map, /\.map-viewport \{\s*grid-area: viewport;/)
  assert.match(layout, /canvasPage \? '禹创工坊' : sectionLabel/)
  assert.match(map, /@wheel\.prevent="onWheel" @pointerdown="startPan" @pointermove="movePan"/)
  assert.match(map, /@keydown\.self="onKey"/)
  assert.match(map, /:aria-expanded="node.expanded"/)
  assert.match(workspace, /function readAdminReferralBranch[\s\S]+?const \{ from, to \} = submittedReferralFilters\.value\s+return api.adminReferrals\(\{ upstream_username: account, from, to \}, cursor, signal\)/)
  assert.match(workspace, /submittedReferralFilters\.value = filters[\s\S]+?adminReferralQueryRevision.value\+\+/)
})

test('canvas merges overlapping pages and displays only expanded branches without duplicate nodes or cycles', () => {
  const graph = createReferralMap()
  mergeReferralEdges(graph, [edge('a', 'b'), edge('x', 'y')])
  mergeReferralEdges(graph, [edge('b', 'c'), edge('a', 'b'), edge('c', 'a'), edge('z', 'b'), edge('c', 'c')])
  assert.deepEqual([...graph.nodes.keys()], ['a', 'b', 'x', 'y', 'c'])
  const roots = [...graph.nodes.values()].filter(node => !graph.parents.has(node.id))
  assert.deepEqual(roots.map(node => node.id), ['a', 'x'])
  graph.nodes.get('a').expanded = true
  let layout = layoutReferralMap(roots)
  assert.deepEqual(layout.nodes.map(({ node }) => node.id), ['a', 'b', 'x'])
  assert.deepEqual(layout.edges.map(({ id }) => id), ['b'])
  graph.nodes.get('b').expanded = true
  layout = layoutReferralMap(roots)
  assert.deepEqual(layout.nodes.map(({ node }) => node.id), ['a', 'b', 'c', 'x'])
  assert.ok(layout.nodes[2].y > layout.nodes[1].y)
  assert.ok(layout.nodes[3].x > layout.nodes[2].x)
  graph.nodes.get('a').expanded = false
  assert.deepEqual(layoutReferralMap(roots).nodes.map(({ node }) => node.id), ['a', 'x'])
  assert.equal(graph.nodes.get('b').expanded, true)
})

test('canvas fits the visible forest and zoom preserves the world point under the cursor', () => {
  const layout = layoutReferralMap(Array.from({ length: 20 }, (_, i) => referralTreeNode(String(i), `acct-${i}`)))
  const fit = fitReferralView(layout, 390, 600)
  assert.ok(fit.x >= 23.99 && fit.x + layout.width * fit.scale <= 366.01)
  const readable = fitReferralView(layout, 390, 600, true)
  assert.equal(readable.scale, 1)
  assert.equal(readable.x + layout.nodes[0].x, 195)
  const zoomed = zoomReferralView(readable, 100, 120, 80)
  assert.equal(zoomed.scale, MAX_SCALE)
  assert.equal((120 - zoomed.x) / zoomed.scale, (120 - readable.x) / readable.scale)
  assert.equal((80 - zoomed.y) / zoomed.scale, (80 - readable.y) / readable.scale)
  assert.equal(zoomReferralView(zoomed, 0, 0, 0).scale, MIN_SCALE)
})

test('the virtual platform root connects all visible tree roots without changing invitation data', () => {
  const graph = createReferralMap()
  mergeReferralEdges(graph, [edge('a', 'b'), edge('x', 'y')])
  graph.nodes.get('a').expanded = true
  const layout = layoutReferralMap([graph.nodes.get('a'), graph.nodes.get('x')], true)
  assert.deepEqual(layout.platform, { x: layout.width / 2, y: 0 })
  assert.deepEqual(layout.nodes.map(({ node }) => node.id), ['a', 'b', 'x'])
  assert.ok(layout.nodes.every(node => node.y > layout.platform.y))
  assert.deepEqual(layout.edges.map(({ id }) => id), ['b', 'a', 'x'])
  assert.deepEqual([...graph.parents], [['b', 'a'], ['y', 'x']])
  assert.equal(layoutReferralMap([], true).platform, undefined)
})

test('canvas interactions keep account detail recharge reads scoped and cancellable', async () => {
  const url = new URL('../src/modules/admin-referrals/ReferralMap.vue', import.meta.url)
  const { descriptor } = parse(readFileSync(url, 'utf8'))
  const { content } = compileScript(descriptor, { id: 'referral-map-test', inlineTemplate: true })
  const { outputText } = ts.transpileModule(content, { compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 } })
  const code = outputText.replace(/from ['"]([^'"]+)['"]/g, (_, specifier) => `from '${specifier.startsWith('.') ? new URL(`${specifier}.ts`, url).href : import.meta.resolve(specifier)}'`)
  const { default: ReferralMap } = await import(`data:text/javascript,${encodeURIComponent(code)}`)
  const element = tag => ({ tag, children: [], props: {}, clientWidth: 800, clientHeight: 600,
    getBoundingClientRect: () => ({ left: 0, top: 0, width: 800, height: 600 }), setPointerCapture() {} })
  const renderer = createRenderer({
    createElement: element, createText: text => ({ ...element('#text'), text }), createComment: () => element('#comment'),
    setText: (node, text) => { node.text = text }, setElementText: (node, text) => { node.text = text },
    patchProp: (node, key, _, value) => { node.props[key] = value },
    insert(node, parent, anchor) {
      node.parent = parent
      parent.children.splice(anchor ? parent.children.indexOf(anchor) : parent.children.length, 0, node)
    },
    remove(node) { node.parent.children.splice(node.parent.children.indexOf(node), 1) },
    parentNode: node => node.parent,
    nextSibling: node => node.parent.children[node.parent.children.indexOf(node) + 1],
  })
  const graph = reactive(createReferralMap())
  mergeReferralEdges(graph, [edge('a', 'b')])
  const opened = []
  const recharges = []
  const app = renderer.createApp({ render: () => h(ReferralMap, { graph, busy: false, error: false, hasMore: false, complete: true,
    formatTime: value => value,
    readRechargedPoints: (id, signal) => new Promise((resolve, reject) => recharges.push({ id, signal, resolve, reject })),
    onToggle: node => { node.expanded = !node.expanded }, onOpenUser: id => opened.push(id) }) })
  for (const name of ['card', 'button', 'space', 'modal', 'descriptions', 'descriptions-item', 'spin', 'empty']) {
    app.component(`a-${name}`, { render() { return h(name, [this.$slots.default?.(), ...(name === 'modal' ? [this.$slots.footer?.()] : [])]) } })
  }
  const root = element('root')
  const search = (node, predicate) => predicate(node) ? node : node.children.map(child => search(child, predicate)).find(Boolean)
  const byClass = name => search(root, node => String(node.props.class).split(' ').includes(name))
  const byLabel = label => search(root, node => node.props['aria-label'] === label)
  const hasText = text => search(root, node => node.text === text)
  try {
    app.mount(root)
    await nextTick()
    assert.ok(hasText('禹创工坊'))
    assert.equal(recharges.length, 0, 'the platform root is not an account')
    assert.equal(byLabel('查看账号 acct-b 的详情'), undefined)
    const canvas = byClass('map-viewport')
    const world = byClass('map-world')
    const start = world.props.style.transform
    canvas.props.onPointerdown({ button: 0, pointerId: 1, clientX: 10, clientY: 20, target: { closest: () => null } })
    canvas.props.onPointermove({ pointerId: 1, clientX: 50, clientY: 70 })
    canvas.props.onPointerup({ pointerId: 1 })
    await nextTick()
    assert.notEqual(world.props.style.transform, start)
    canvas.props.onWheel({ deltaMode: 0, deltaY: -100, clientX: 150, clientY: 150, preventDefault() {} })
    await nextTick()
    assert.match(world.props.style.transform, /scale\(1\.22/)
    byLabel('展开 acct-a 的下游').props.onClick()
    await nextTick()
    assert.equal(recharges.length, 0)
    byLabel('查看账号 acct-a 的详情').props.onClick()
    await nextTick()
    byLabel('查看账号 acct-b 的详情').props.onClick()
    await nextTick()
    assert.deepEqual(recharges.map(({ id, signal }) => [id, signal.aborted]), [['a', true], ['b', false]])
    recharges[0].resolve('999')
    recharges[1].reject(new Error('temporarily offline'))
    await Promise.resolve()
    await nextTick()
    assert.equal(hasText('999'), undefined)
    hasText('读取失败，重试').parent.props.onClick()
    await nextTick()
    assert.equal(recharges[2].id, 'b')
    recharges[2].resolve('0')
    await Promise.resolve()
    await nextTick()
    assert.ok(hasText('0'))
    assert.equal(search(root, node => node.tag === 'modal').props.open, true)
    search(root, node => node.tag === 'button' && node.children.some(child => child.text === '在用户管理中查看')).props.onClick()
    assert.deepEqual(opened, ['b'])
    byLabel('折叠 acct-a 的下游').props.onClick()
    await nextTick()
    assert.equal(byLabel('查看账号 acct-b 的详情'), undefined)
  } finally {
    app.unmount()
  }
})
