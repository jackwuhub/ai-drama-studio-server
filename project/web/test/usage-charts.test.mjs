import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import ts from 'typescript'
import { createRenderer, h, nextTick, ref } from 'vue'
import { compileScript, parse } from 'vue/compiler-sfc'
import { donutArc, keyCountTrend, modelCallDonut, modelNetStack, otherColor, otherModel, usageModelColors } from '../src/modules/overview/presentation.ts'

test('donut sorts by count and model ID, keeping pre-aggregated Other outside the ranked series', () => {
  const result = modelCallDonut([
    ...Array.from({ length: 7 }, (_, i) => ({ model: `model-${i}`, label: 'Same public label', count: 8 - i })),
    { model: otherModel, label: '其他模型', count: 100 }, { model: 'ignored', count: 0 },
  ].reverse())
  assert.equal(result.total, 135)
  assert.deepEqual(result.top.map(model => model.model), ['model-0', 'model-1', 'model-2', 'model-3', 'model-4'])
  assert.deepEqual(result.slices.at(-1).members.map(item => item.model), ['model-5', 'model-6'])
  assert.equal(result.slices.at(-1).count, 105)
  assert.equal(result.slices.at(-1).start + result.slices.at(-1).length, 100)
  assert.deepEqual(modelCallDonut([{ model: 'b', count: 1 }, { model: 'a', count: 1 }]).top.map(item => item.model), ['a', 'b'])
  assert.deepEqual(modelCallDonut([{ model: 'empty', count: 0 }]).slices, [])
  assert.equal(donutArc(0, 100).match(/A/g).length, 2)
  assert.equal(donutArc(9, 20).match(/A40,40 0 0 1/g).length, 2)
  assert.equal(usageModelColors(result.top, [])(otherModel), otherColor)
})

test('key trends keep null gaps, distinguish zero and independently scale comparison data', () => {
  const data = [
    { bucket: 'a', count: 0, previousCount: 4 },
    { bucket: 'b', count: null, previousCount: 12 },
    { bucket: 'c', count: 3, previousCount: null },
    { bucket: 'd', count: 6, previousCount: 2 },
  ]
  const compared = keyCountTrend(data, true)
  assert.deepEqual(compared.current.dots.map(dot => dot.index), [0, 2, 3])
  assert.equal(compared.current.paths.length, 2)
  assert.equal(compared.previous.paths.length, 2)
  assert.equal(compared.ticks[0].label, '12')
  assert.equal(compared.current.dots[0].y, 94)
  const current = keyCountTrend(data, false)
  assert.deepEqual(current.previous.dots, [])
  assert.equal(current.ticks[0].label, '6')
  const updated = keyCountTrend(data.map(point => ({ ...point, count: point.count === 3 ? 1 : point.count })), false)
  assert.deepEqual(updated.current.pathKeys, current.current.pathKeys)
  assert.notDeepEqual(updated.current.paths, current.current.paths)
  const filled = keyCountTrend(data.map(point => ({ ...point, count: point.count ?? 0 })), false)
  assert.notDeepEqual(filled.current.pathKeys, current.current.pathKeys)
})

test('points stacks positive and negative totals separately and preserves exact axis labels', () => {
  const charge = '90071992547409.123456'
  const data = [{ bucket: 'a', incomplete: true, models: [
    { model: 'a', charge, refund: '0', net: charge },
    { model: 'b', charge: '0.000001', refund: '0', net: '0.000001' },
    { model: 'c', charge: '0', refund: '10000000000000.123456', net: '-10000000000000.123456' },
    { model: 'd', charge: '0', refund: '2.04', net: '-2.04' },
    { model: 'e', charge: '1', refund: '1', net: '0.000000' },
  ] }]
  const stack = modelNetStack(data)
  assert.deepEqual(stack.ticks.map(tick => tick.label), ['90071992547409.123457', '0', '-10000000000002.163456'])
  assert.ok(stack.bars[0].top < stack.baseline)
  assert.equal(stack.bars[2].top, stack.baseline)
  assert.ok(stack.bars[2].height > 0)
  assert.equal(stack.bars[0].charge, charge)
  assert.equal(stack.bars.length, 4)
  assert.equal(modelNetStack([]).baseline, 94)
  const negative = modelNetStack([{ bucket: 'a', models: [data[0].models[2]] }])
  assert.equal(negative.baseline, 8)
  assert.equal(negative.bars[0].height, 86)
})

test('the chart offers button and range controls as alternatives to SVG interactions', async t => {
  const source = readFileSync(new URL('../src/modules/overview/UsageCharts.vue', import.meta.url), 'utf8')
  const { content } = compileScript(parse(source, { filename: 'UsageCharts.vue' }).descriptor, { id: 'usage-charts', inlineTemplate: true })
  const individual = readFileSync(new URL('../src/modules/overview/KeyTrendChart.vue', import.meta.url), 'utf8')
  const individualModule = compileScript(parse(individual, { filename: 'KeyTrendChart.vue' }).descriptor, { id: 'individual-key-trend', inlineTemplate: true }).content
  const iconStub = `data:text/javascript,${encodeURIComponent(`import { h } from ${JSON.stringify(import.meta.resolve('vue'))}; export default { props: ['modelId', 'size'], render() { return h('model-icon', { modelId: this.modelId, size: this.size }) } }`)}`
  const specifiers = { vue: import.meta.resolve('vue'), './presentation': new URL('../src/modules/overview/presentation.ts', import.meta.url).href,
    '../../shared/business-number.ts': new URL('../src/shared/business-number.ts', import.meta.url).href, '../../components/ModelIcon.vue': iconStub }
  const moduleURL = source => {
    const linked = source.replace(/from ['"]([^'"]+)['"]/g, (original, name) => specifiers[name] ? `from ${JSON.stringify(specifiers[name])}` : original)
    const js = ts.transpileModule(linked, { compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 } }).outputText
    return `data:text/javascript,${encodeURIComponent(js)}`
  }
  specifiers['./KeyTrendChart.vue'] = moduleURL(individualModule)
  const { default: component } = await import(moduleURL(content))
  for (const name of ['Document', 'ShadowRoot']) {
    if (name in globalThis) continue
    Object.defineProperty(globalThis, name, { configurable: true, value: class {} })
    t.after(() => Reflect.deleteProperty(globalThis, name))
  }
  const make = (type, text) => ({ type, text, props: {}, children: [], options: [], tagName: String(type).toUpperCase(), addEventListener() {}, getRootNode: () => ({ activeElement: null }) })
  const renderer = createRenderer({
    createElement: make, createText: text => make('#text', text), createComment: () => make('#comment'),
    setElementText: (node, text) => { node.text = text; node.children = [] }, setText: (node, text) => { node.text = text },
    patchProp: (node, name, _, value) => { node.props[name] = value },
    insert: (node, parent, anchor) => {
      if (node.parent) node.parent.children = node.parent.children.filter(child => child !== node)
      node.parent = parent
      parent.children.splice(anchor ? parent.children.indexOf(anchor) : parent.children.length, 0, node)
    },
    remove: node => { node.parent.children = node.parent.children.filter(child => child !== node) },
    parentNode: node => node.parent, nextSibling: node => node.parent?.children[node.parent.children.indexOf(node) + 1] ?? null,
  })
  const root = make('root')
  const selected = ref(null)
  const individualKeys = ref(undefined)
  const rangeKey = ref('7d')
  const refreshing = ref(false)
  const buckets = []
  const app = renderer.createApp({ render: () => h(component, {
    modelCalls: [{ model: 'm-1', label: '模型一', count: 12345 }, { model: otherModel, count: 5 },
      ...Array.from({ length: 5 }, (_, i) => ({ model: `tail-${i}`, label: `其他示例 ${i}`, count: 1 }))],
    keyTrend: [{ bucket: 'missing', label: '12 月 17 日', count: null, previousCount: 12500 }, { bucket: 'key-start', label: '12 月 18 日', count: 0, previousCount: 2 }], keyTrends: individualKeys.value, compare: true,
    modelNet: [{ bucket: 'net-start', models: [
      { model: 'm-1', charge: '0.000001', refund: '12345.000000', net: '-12344.999999' },
      { model: otherModel, charge: '2.0', refund: '0.0', net: '2.0' },
    ] }], selectedModel: selected.value, rangeKey: rangeKey.value, loading: refreshing.value, hasData: true,
    onSelectModel: value => { selected.value = value }, onSelectBucket: value => { buckets.push(value) },
  }) })
  app.component('a-card', { props: ['loading'], render() { return h('section', this.loading ? [] : [this.$slots.extra?.(), this.$slots.default?.()]) } })
  app.component('a-empty', { render() { return h('div') } })
  app.component('a-select', {
    props: ['value'], emits: ['update:value'],
    render() { return h('div', { value: this.value, onChange: value => this.$emit('update:value', value) }, this.$slots.default?.()) },
  })
  app.component('a-select-option', { render() { return h('div', this.$slots.default?.()) } })
  app.mount(root)
  t.after(() => app.unmount())
  const collect = node => [node, ...node.children.flatMap(collect)]
  const text = node => collect(node).map(node => node.text).filter(item => typeof item === 'string').join(' ')
  const button = (value, index = 0) => collect(root).filter(node => node.type === 'button' && text(node).includes(value))[index]
  const icons = (node = root) => collect(node).filter(child => child.type === 'model-icon')
  assert.deepEqual(icons(button('模型一')).map(icon => icon.props), [{ modelId: 'm-1', size: 'small' }])
  assert.match(text(button('模型一')), /模型一.*1\.23万.*%/)
  assert.ok(collect(root).some(node => node.props.title === '-1.23万' && node.text === '-1.23万'))
  assert.deepEqual(icons(button('其他模型')), [])
  const modelOptions = collect(root).filter(node => node.props.class === 'model-option')
  assert.deepEqual(modelOptions.map(option => icons(option).map(icon => icon.props.modelId)), [['m-1'], []])
  const selector = collect(root).find(node => node.props['aria-label'] === '筛选积分模型')
  selector.props.onChange('m-1')
  await nextTick()
  assert.equal(selector.props.value, 'm-1')
  assert.equal(icons(collect(root).find(node => node.props.class === 'focused-model'))[0].props.modelId, 'm-1')
  selector.props.onChange('')
  await nextTick()
  assert.deepEqual(collect(root).filter(node => node.type === 'input').map(node => node.props['aria-valuetext']), ['12 月 18 日', 'net-start'])
  const keyTargets = collect(root).filter(node => node.props.class?.includes('key-target'))
  const tooltip = () => collect(root).find(node => node.props.class?.includes('key-tooltip') && node.props.class?.includes('plot-tooltip'))
  assert.equal(tooltip(), undefined)
  keyTargets[0].props.onPointerenter()
  await nextTick()
  assert.match(text(tooltip()), /12 月 17 日.*当前周期.*—.*前一周期.*1\.25万/)
  keyTargets[1].props.onPointerenter()
  await nextTick()
  assert.match(text(tooltip()), /12 月 18 日.*当前周期.*0.*前一周期.*2/)
  collect(root).find(node => node.props.class === 'plot-frame key-frame').props.onPointerleave()
  await nextTick()
  assert.equal(tooltip(), undefined)
  button('查看明细').props.onClick()
  assert.deepEqual(buckets.pop(), { bucket: 'key-start', source: 'key-trend' })
  keyTargets[0].props.onClick()
  await nextTick()
  assert.equal(button('查看明细').props.disabled, true)
  assert.deepEqual(buckets, [])
  button('模型一').props.onClick()
  await nextTick()
  assert.equal(selected.value, 'm-1')
  assert.equal(button('模型一').props['aria-pressed'], true)
  assert.match(text(root), /净消耗 -1\.23万.*实扣 0\.000001.*已退 1\.23万/)
  const focus = collect(root).find(node => node.props.class === 'focused-model')
  assert.equal(icons(focus)[0].props.modelId, 'm-1')
  button('查看明细', 1).props.onClick()
  assert.deepEqual(buckets.pop(), { bucket: 'net-start', model: 'm-1', source: 'model-net' })
  button('其他模型').props.onClick()
  await nextTick()
  assert.equal(selected.value, otherModel)
  assert.ok(icons(button('其他示例 4')).some(icon => icon.props.modelId === 'tail-4'))
  assert.ok(icons().every(icon => icon.props.modelId !== otherModel))
  const aggregate = collect(root).find(node => node.type === 'rect' && node.props.class?.includes('aggregate'))
  aggregate.props.onClick()
  assert.deepEqual(buckets, [])
  button('查看时段明细').props.onClick()
  assert.deepEqual(buckets, [{ bucket: 'net-start', source: 'model-net' }])
  individualKeys.value = [
    { id: 'own-a', alias: '创作测试', points: [{ bucket: 'key-start', label: '12 月 18 日', count: 12345 }] },
    { id: 'own-b', alias: '视频测试', points: [{ bucket: 'key-start', label: '12 月 18 日', count: 2 }] },
  ]
  await nextTick()
  const charts = collect(root).filter(node => node.props.class === 'key-trend')
  assert.equal(charts.length, 1)
  assert.equal(collect(charts[0]).filter(node => node.type === 'svg').length, 1)
  assert.equal(collect(charts[0]).find(node => node.props.class === 'axis top').text, '1.23万')
  const hit = collect(collect(charts[0]).find(node => node.props.class === 'hit')).find(node => typeof node.props.onPointerenter === 'function')
  hit.props.onPointerenter()
  await nextTick()
  assert.match(text(collect(charts[0]).find(node => String(node.props.class).includes('tooltip'))), /创作测试.*1\.23万 次.*视频测试.*2 次/)
  button('视频测试').props.onClick()
  await nextTick()
  hit.props.onClick()
  assert.deepEqual(buckets.at(-1), { bucket: 'key-start', source: 'key-trend', keyId: 'own-b' })
  const trendSVG = () => collect(root).find(node => node.props.class === 'key-trend').children.flatMap(collect).find(node => node.type === 'svg')
  const oldSVG = trendSVG()
  const [line, movingLine] = collect(oldSVG).filter(node => node.props.class === 'line')
  const datum = line.props.d, movingDatum = movingLine.props.d
  refreshing.value = true
  await nextTick()
  assert.equal(trendSVG(), oldSVG, 'same-range fetch keeps the chart mounted')
  individualKeys.value = individualKeys.value.map(key => key.id === 'own-b' ? { ...key, points: [{ ...key.points[0], count: 20 }] } : key)
  refreshing.value = false
  await nextTick()
  assert.equal(trendSVG(), oldSVG)
  assert.ok(collect(oldSVG).includes(line))
  assert.equal(line.props.d, datum, 'unchanged geometry does not transition')
  assert.ok(collect(oldSVG).includes(movingLine))
  assert.notEqual(movingLine.props.d, movingDatum, 'changed geometry updates the existing path')
  rangeKey.value = '24h'
  await nextTick()
  assert.notEqual(trendSVG(), oldSVG, 'new range uses a fresh SVG rather than morphing date buckets')
})
