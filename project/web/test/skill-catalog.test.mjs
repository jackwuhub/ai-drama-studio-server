import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import ts from 'typescript'
import { createRenderer, h, nextTick } from 'vue'
import { compileScript, parse } from 'vue/compiler-sfc'
import { ApiClient, ApiError } from '../src/api/client.ts'
import { renderManualMarkdown } from '../src/modules/skills/manual-markdown.ts'
import { recordedSkillOptions, skillOptionIndex } from '../src/modules/skills/run-options.ts'
import { loadWorkspace } from './fixtures/load-workspace.mjs'
import { createMockApi } from './fixtures/mock.ts'

const read = file => readFileSync(new URL(file, import.meta.url), 'utf8')
const tsUrl = file => new URL(`../src/${file}.ts`, import.meta.url).href
const toModule = source => `data:text/javascript,${encodeURIComponent(source)}`
const transpile = source => ts.transpileModule(source, { compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 } }).outputText
const roots = ['art', 'era', 'cinema', 'story', 'video_profile', 'workflow']
const preview = '/api/v1/admin/skill-catalog/previews/art.mock_landscape'
const customInput = { kind: 'art', label: '自定义插画', suggestion: '观察色块', markdown: '# 手册\n\n<script>bad()</script>' }

test('operator catalog and protected previews use GET, existing authorization and the configured API prefix', async () => {
  const { categories } = await signedInMock().skillCatalog()
  const requests = []
  const client = new ApiClient('admin', async (url, opts) => {
    requests.push({ url, ...opts, headers: new Headers(opts.headers) })
    if (url.endsWith(preview)) return new Response('png', { headers: { 'Content-Type': 'image/png' } })
    return Response.json({ categories })
  }, '/gateway')
  await assert.rejects(client.skillCatalog(), { status: 401 })
  await assert.rejects(client.skillCatalogPreview(preview), { status: 401 })
  assert.equal(requests.length, 0)
  client.setToken('operator')
  assert.deepEqual(await client.skillCatalog(), { categories })
  const signal = new AbortController().signal
  assert.equal((await client.skillCatalogPreview(preview, signal)).type, 'image/png')
  assert.deepEqual(requests.map(({ url, method, body, headers }) => [url, method, body, headers.get('authorization'), headers.has('idempotency-key')]), [
    ['/gateway/api/v1/admin/skill-catalog', 'GET', undefined, 'Bearer operator', false],
    [`/gateway${preview}`, 'GET', undefined, 'Bearer operator', false],
  ])
  assert.equal(requests[1].credentials, 'same-origin')
  assert.equal(requests[1].mode, 'same-origin')
  assert.equal(requests[1].redirect, 'error')
  assert.equal(requests[1].signal, signal)
})

test('preview never fetches other paths, query strings, traversal or revoked requests and rejects non-image responses', async () => {
  let count = 0
  let response = new Response('<svg />', { headers: { 'Content-Type': 'image/svg+xml' } })
  const client = new ApiClient('admin', async () => { count++; return response })
  client.setToken('operator')
  for (const url of [
    `https://external.test${preview}`, `//external.test${preview}`, `${preview}?x=y`, `${preview}#fragment`, `${preview}/child`, `${preview}\n`,
    '/api/v1/admin/skill-catalog/previews/..', '/api/v1/admin/skill-catalog/previews/%2f', '/api/v1/admin/skill-catalog/previews/', '/api/v1/admin/users',
  ]) await assert.rejects(client.skillCatalogPreview(url), /地址无效/)
  await assert.rejects(client.skillCatalogPreview(preview, AbortSignal.abort()), { name: 'AbortError' })
  assert.equal(count, 0)
  await assert.rejects(client.skillCatalogPreview(preview), /未返回有效的图片/)
  response = new Response(null, { headers: { 'Content-Type': 'image/png' } })
  await assert.rejects(client.skillCatalogPreview(preview), /未返回有效的图片/)
  response = Response.json({ error: { message: 'not found' } }, { status: 404 })
  await assert.rejects(client.skillCatalogPreview(preview), error => error instanceof ApiError && error.status === 404)
})

test('operator manual, upload, edit and removal use the protected item routes and JSON contract', async () => {
  const requests = []
  const id = 'custom.00000000-0000-4000-8000-000000000001'
  const body = { ...customInput, stages: ['asset_prompt'], preview_base64: 'aGVsbG8=' }
  const edited = { label: '修改名称', suggestion: '新的使用场景', stages: ['asset_prompt'] }
  const manual = { manual_key: 'art/opaque.md', version: 'opaque-token', markdown: '# 新版手册' }
  const items = [{ name: '手册', available: true, condition: '资产图提示词', ...manual, markdown: body.markdown, editable: true }]
  const client = new ApiClient('admin', async (url, opts) => {
    requests.push({ url, ...opts, headers: new Headers(opts.headers) })
    if (opts.method === 'POST') return Response.json({ id }, { status: 201 })
    if (['PATCH', 'PUT', 'DELETE'].includes(opts.method)) return new Response(null, { status: 204 })
    return Response.json({ items })
  }, '/gateway')
  await assert.rejects(client.skillCatalogDetail(id), { status: 401 })
  await assert.rejects(client.createSkillCatalogItem(body), { status: 401 })
  await assert.rejects(client.updateSkillCatalogItem(id, edited), { status: 401 })
  await assert.rejects(client.updateSkillManual(id, manual), { status: 401 })
  await assert.rejects(client.deleteSkillCatalogItem(id), { status: 401 })
  assert.equal(requests.length, 0)
  client.setToken('operator')
  for (const badId of ['..', 'art/foo', 'art%2ffoo', 'art.foo\n']) {
    await assert.rejects(client.skillCatalogDetail(badId), /编号无效/)
    await assert.rejects(client.updateSkillCatalogItem(badId, edited), /编号无效/)
    await assert.rejects(client.updateSkillManual(badId, manual), /编号无效/)
    await assert.rejects(client.deleteSkillCatalogItem(badId), /编号无效/)
  }
  const signal = new AbortController().signal
  assert.deepEqual(await client.skillCatalogDetail(id, signal), { items })
  assert.deepEqual(await client.createSkillCatalogItem(body), { id })
  assert.equal(await client.updateSkillCatalogItem(id, edited), undefined)
  assert.equal(await client.updateSkillManual(id, manual, signal), undefined)
  await client.deleteSkillCatalogItem(id)
  const base = '/gateway/api/v1/admin/skill-catalog'
  assert.deepEqual(requests.map(({ url, method, body, headers }) => [url, method, body, headers.get('authorization'), headers.has('idempotency-key')]), [
    [`${base}/${id}`, 'GET', undefined, 'Bearer operator', false],
    [base, 'POST', JSON.stringify(body), 'Bearer operator', true],
    [`${base}/${id}`, 'PATCH', JSON.stringify(edited), 'Bearer operator', true],
    [`${base}/${id}/manual`, 'PUT', JSON.stringify(manual), 'Bearer operator', true],
    [`${base}/${id}`, 'DELETE', undefined, 'Bearer operator', true],
  ])
  assert.equal(requests[0].signal, signal)
  assert.equal(requests[2].headers.get('content-type'), 'application/json')
  assert.equal(requests[3].headers.get('content-type'), 'application/json')
  assert.equal(requests[3].signal, signal)
})

function signedInMock(domain = 'admin') {
  const api = createMockApi(domain)
  api.setToken('session')
  return api
}

test('mock catalog has six ordered categories, text-only and previewed cards, availability and admin-only reads', async () => {
  const publicClient = signedInMock('user')
  for (const api of [createMockApi('admin'), publicClient]) {
    await assert.rejects(api.skillCatalog(), { status: 401 })
    await assert.rejects(api.skillCatalogPreview(preview), { status: 401 })
  }
  const api = signedInMock()
  const { categories } = await api.skillCatalog()
  assert.deepEqual(categories.map(({ id }) => id), roots)
  const items = categories.flatMap(({ items }) => items)
  assert.ok(items.every(item => item.suggestion && item.stages.length))
  assert.ok(items.some(item => !item.preview_url))
  assert.ok(categories.slice(0, -1).every(category => category.items.every(item => item.editable === true)))
  assert.ok(categories.at(-1).items.every(item => item.editable !== true))
  assert.ok(categories.at(-1).items.some(item => item.stages.some(stage => !stage.available)))
  assert.ok(categories.at(-1).items.some(item => item.stages.some(stage => stage.available)))
  const png = await api.skillCatalogPreview(items.find(item => item.preview_url).preview_url)
  assert.equal(png.type, 'image/png')
  assert.equal(Buffer.from(await png.arrayBuffer()).subarray(0, 8).toString('hex'), '89504e470d0a1a0a')
  await assert.rejects(api.skillCatalogPreview(`${preview}-missing`), { status: 404 })
})

test('mock custom upload and deletion preserve built-ins, unavailable manuals and the call history', async () => {
  const user = signedInMock('user')
  await assert.rejects(user.skillCatalogDetail('art.mock_landscape'), { status: 401 })
  await assert.rejects(user.createSkillCatalogItem(customInput), { status: 401 })
  await assert.rejects(user.deleteSkillCatalogItem('art.mock_landscape'), { status: 401 })
  const api = signedInMock()
  const builtIn = (await api.skillCatalogDetail('art.mock_landscape')).items
  assert.ok(builtIn[0].markdown)
  const [unavailable] = (await api.skillCatalogDetail('art.mock_realistic')).items
  assert.equal(unavailable.available, false)
  assert.equal(unavailable.markdown, undefined)
  await assert.rejects(api.deleteSkillCatalogItem('art.mock_landscape'), { status: 409, code: 'BUILTIN_SKILL' })
  await assert.rejects(api.createSkillCatalogItem({ ...customInput, kind: 'workflow' }), { status: 422 })
  await assert.rejects(api.createSkillCatalogItem({ ...customInput, markdown: '中'.repeat(90_000) }), { status: 422 })
  await assert.rejects(api.createSkillCatalogItem({ ...customInput, preview_base64: btoa('<svg/>') }), { status: 422 })
  const history = await api.skillRuns()
  const sample = await api.skillCatalogPreview(preview)
  const { id } = await api.createSkillCatalogItem({ ...customInput, preview_base64: Buffer.from(await sample.arrayBuffer()).toString('base64') })
  assert.match(id, /^custom\.[a-f\d-]{36}$/)
  await assert.rejects(api.createSkillCatalogItem(customInput), { status: 409, code: 'SKILL_NAME_EXISTS' })
  const item = (await api.skillCatalog()).categories[0].items.find(item => item.id === id)
  assert.equal(item.custom, true)
  assert.equal(item.editable, true)
  assert.deepEqual(item.stages.map(stage => stage.id), ['asset_prompt'])
  assert.equal((await api.skillCatalogDetail(id)).items[0].markdown, customInput.markdown)
  assert.equal((await api.skillCatalogPreview(item.preview_url)).type, 'image/png')
  await api.deleteSkillCatalogItem(id)
  assert.ok(!(await api.skillCatalog()).categories[0].items.some(item => item.id === id))
  await assert.rejects(api.skillCatalogDetail(id), { status: 404 })
  await assert.rejects(api.skillCatalogPreview(item.preview_url), { status: 404 })
  assert.deepEqual(await api.skillRuns(), history)
  assert.deepEqual((await api.skillCatalogDetail('art.mock_landscape')).items, builtIn)
})

test('mock custom uploads expose only selected stages and default to all stages when omitted', async () => {
  const api = signedInMock()
  const story = { ...customInput, kind: 'story' }
  for (const stages of [[], ['asset_prompt'], ['script', 'missing'], ['script', 'script'], 'script']) {
    await assert.rejects(api.createSkillCatalogItem({ ...story, stages }), { status: 422, code: 'INVALID_INPUT' })
  }
  const selected = await api.createSkillCatalogItem({ ...story, stages: ['video_prompt', 'script'] })
  const legacy = await api.createSkillCatalogItem({ ...story, label: '旧客户端' })
  const { categories } = await api.skillCatalog()
  const { items } = categories.find(category => category.id === 'story')
  const stageIds = ({ id }) => items.find(item => item.id === id).stages.map(stage => stage.id)
  assert.deepEqual(stageIds(selected), ['script', 'video_prompt'])
  assert.deepEqual(stageIds(legacy), ['outline', 'script', 'storyboard', 'video_prompt'])
})

test('mock editing validates metadata and stages for built-ins and custom skills without editing fixed workflows', async () => {
  const api = signedInMock()
  const input = { label: '  新题材  ', suggestion: '  新场景  ', stages: ['video_prompt', 'script'] }
  const builtIn = 'story.mock_adventure'
  for (const client of [createMockApi('admin'), signedInMock('user')]) {
    await assert.rejects(client.updateSkillCatalogItem(builtIn, input), { status: 401 })
  }
  await assert.rejects(api.updateSkillCatalogItem('missing', input), { status: 404 })
  await assert.rejects(api.updateSkillCatalogItem('workflow.mock_storyboard', input), { status: 409, code: 'SKILL_NOT_EDITABLE' })
  for (const invalid of [{ label: '中'.repeat(54) }, { suggestion: '中'.repeat(342) }, { suggestion: '含\n控制字符' }, { stages: undefined }, { stages: [] }, { stages: ['asset_prompt'] }, { stages: ['script', 'script'] }]) {
    await assert.rejects(api.updateSkillCatalogItem(builtIn, { ...input, ...invalid }), { status: 422, code: 'INVALID_INPUT' })
  }

  const { id } = await api.createSkillCatalogItem({ ...customInput, kind: 'story', label: '另一题材', stages: ['outline'] })
  const readItem = async id => (await api.skillCatalog()).categories.find(category => category.id === 'story').items.find(item => item.id === id)
  const originalManuals = await api.skillCatalogDetail(builtIn)
  await api.updateSkillCatalogItem(builtIn, input)
  const item = await readItem(builtIn)
  assert.equal(item.label, '新题材')
  assert.equal(item.suggestion, '新场景')
  assert.deepEqual(item.stages.map(stage => [stage.id, stage.available]), [['script', true], ['video_prompt', true]])
  assert.deepEqual(await api.skillCatalogDetail(builtIn), originalManuals)
  await assert.rejects(api.updateSkillCatalogItem(id, input), { status: 409, code: 'SKILL_NAME_EXISTS' })
  await assert.rejects(api.createSkillCatalogItem({ ...customInput, kind: 'story', label: item.label }), { status: 409, code: 'SKILL_NAME_EXISTS' })
  await api.updateSkillCatalogItem(id, { ...input, label: '修改自定义题材' })
  const edited = await readItem(id)
  assert.equal(edited.custom, true)
  assert.equal(edited.editable, true)
  assert.deepEqual(edited.stages.map(stage => [stage.id, stage.available]), [['script', true], ['video_prompt', true]])
  assert.equal((await api.skillCatalogDetail(id)).items[0].markdown, customInput.markdown)
  assert.notEqual((await signedInMock().skillCatalog()).categories.find(category => category.id === 'story').items[0].label, item.label)
})

test('mock manual writes are versioned, scoped to configured manuals and leave catalog metadata unchanged', async () => {
  const api = signedInMock()
  const workflow = 'workflow.mock_storyboard'
  const before = await api.skillCatalog()
  const { id: custom } = await api.createSkillCatalogItem({ ...customInput, kind: 'story' })
  const [original] = (await api.skillCatalogDetail(workflow)).items
  const [customManual] = (await api.skillCatalogDetail(custom)).items
  const [unavailable] = (await api.skillCatalogDetail('art.mock_realistic')).items
  assert.equal(original.editable, true)
  assert.equal(customManual.shared, true)
  assert.equal(unavailable.manual_key, undefined)
  assert.notEqual(unavailable.editable, true)
  const manual = { manual_key: original.manual_key, version: original.version, markdown: '# 最新手册' }
  await assert.rejects(signedInMock('user').updateSkillManual(workflow, manual), { status: 401 })
  await assert.rejects(api.updateSkillManual(custom, manual), { status: 404 })
  await assert.rejects(api.updateSkillManual(workflow, manual, AbortSignal.abort()), { name: 'AbortError' })
  for (const markdown of ['  \n ', '正文\u0000', '中'.repeat(87_382)]) {
    await assert.rejects(api.updateSkillManual(workflow, { ...manual, markdown }), { status: 422 })
  }
  await api.updateSkillManual(workflow, manual)
  await assert.rejects(api.updateSkillManual(workflow, manual), { status: 409, code: 'CONFLICT' })
  const [updated] = (await api.skillCatalogDetail(workflow)).items
  assert.equal(updated.markdown, manual.markdown)
  assert.notEqual(updated.version, original.version)
  assert.deepEqual((await api.skillCatalog()).categories.at(-1), before.categories.at(-1))
  await api.updateSkillManual(custom, { manual_key: customManual.manual_key, version: customManual.version, markdown: '中'.repeat(87_381) + '!' })
  assert.match((await api.skillCatalogDetail(custom)).items[0].markdown, /!$/)
})

test('workbench presents project configuration and uses read-only scene rehearsal', () => {
  const { descriptor } = parse(read('../src/modules/skills/SkillCatalogView.vue'))
  const compiled = compileScript(descriptor, { id: 'skill-manual-test', inlineTemplate: true }).content
  assert.match(compiled, /项目配置/)
  assert.match(compiled, /skillSceneOptions\(/)
  assert.match(compiled, /skillRehearsal\(/)
  assert.doesNotMatch(compiled, /updateSkillManual|上传自定义 Skill|removeSkillCatalogItem/)
})

test('Skill preview uses flat sections with the shared one-time entrance and no inner scrolling', () => {
  const { descriptor } = parse(read('../src/modules/skills/SkillCatalogView.vue'))
  const template = descriptor.template.content
  assert.match(template, /aria-labelledby="skill-project-heading" data-workspace-reveal="collection-block" :data-workspace-surface-pending=/)
  assert.match(template, /aria-labelledby="skill-scene-heading" data-workspace-reveal="collection-block"/)
  assert.doesNotMatch(template, /<a-card\b/)
  assert.match(template, /class="choice-group" data-workspace-reveal="content"/)
  const choiceGrid = descriptor.styles[0].content.match(/\.choice-grid\s*\{([^}]+)\}/)[1]
  assert.doesNotMatch(choiceGrid, /max-height|overflow/)
  assert.match(descriptor.styles[0].content, /\.preview-fields\s*\{[^}]*minmax\(min\(100%, 220px\), 280px\)/)
})

test('recorded Skills are visible by name with available catalog artwork and historical ID fallback', () => {
  const workbench = read('../src/modules/skills/index.vue')
  assert.match(workbench, /key="runs" tab="调用记录"[\s\S]*key="catalog" tab="配置与预览"/)
  const view = read('../src/modules/skills/SkillRunsView.vue')
  assert.match(view, /title="调用的 Skill"[\s\S]*v-for="option in skillOptions\(record\)"[\s\S]*<SkillRunThumbnail :preview="option.preview"[\s\S]*option.label[\s\S]*<details v-if="record.manuals\?\.length"/)
  const thumbnail = read('../src/modules/skills/SkillRunThumbnail.vue')
  assert.match(thumbnail, /<img v-if="url"[^>]*@error="url = ''">\s*<AppstoreOutlined v-else/)
  assert.match(thumbnail, /if \(!preview\) return/)
  assert.match(thumbnail, /skillCatalogPreview\(preview, request.signal\)/)
  assert.match(thumbnail, /URL\.revokeObjectURL\(objectUrl\)/)
  const catalog = skillOptionIndex({ categories: [{ items: [
    { id: 'art.mock_landscape', label: '风景插画', preview_url: preview },
    { id: 'story.drama', label: '剧情' },
  ] }] })
  const run = { option_ids: ['art.mock_landscape', 'story.drama', 'art.deleted', 'art.mock_landscape'] }
  assert.deepEqual(recordedSkillOptions(run, catalog), [
    { id: 'art.mock_landscape', label: '风景插画', preview },
    { id: 'story.drama', label: '剧情', preview: undefined },
    { id: 'art.deleted', label: 'art.deleted', preview: undefined },
  ])
  assert.deepEqual(recordedSkillOptions({ option_ids: [] }, skillOptionIndex(null)), [])
})

test('Skill call records show one server-side pager with page boundaries', () => {
  const { descriptor } = parse(read('../src/modules/skills/SkillRunsView.vue'))
  assert.match(descriptor.template.content, /:data-source="state\.skillRunPage\?\.items \?\? \[\]"[\s\S]*:pagination="false"/)
  assert.match(descriptor.template.content, /aria-label="调用记录分页"[\s\S]*:disabled="state.busy \|\| !state.skillRunOffset"[^>]*>上一页[\s\S]*:disabled="state.busy \|\| !state.skillRunPage.has_more"[^>]*>下一页/)
})

test('manual formatting keeps tables and lists without executing or fetching embedded content', () => {
  const html = renderManualMarkdown('# 标题\n\n- **重点**\n\n|功能|说明|\n|---|---|\n|分镜|构图|\n\n<script>alert(1)</script>\n\n[站外](https://example.com) ![示例](https://example.com/a.jpg) ![<img onerror=bad>](relative.png)\n\n[恶意](javascript:bad)')
  assert.match(html, /<h1>标题<\/h1>/)
  assert.match(html, /<strong>重点<\/strong>/)
  assert.match(html, /<table>/)
  assert.match(html, /站外 示例 &lt;img/)
  assert.doesNotMatch(html, /<(script|img|a)\b|\s(?:src|href)=/i)
})

async function loadSkillComponent(name) {
  const { descriptor } = parse(read(`../src/modules/skills/${name}.vue`))
  const compiled = compileScript(descriptor, { id: `${name}-test`, inlineTemplate: true }).content
  const modules = {
    vue: import.meta.resolve('vue'), '../../api/types': tsUrl('api/types'), '../../api/client': tsUrl('api/client'),
    '../../components/feedback/notify': notificationMock, './manual-markdown': tsUrl('modules/skills/manual-markdown'),
    '../../shared/business-number.ts': tsUrl('shared/business-number'),
    './SkillCatalogCard.vue': toModule(`import { h } from '${import.meta.resolve('vue')}'; export default { render() { return h('skill-card') } }`),
    './SkillCatalogEditModal.vue': toModule('export default {}'), './SkillCatalogUploadModal.vue': toModule('export default {}'),
    './SkillLibraryModal.vue': toModule('export default {}'), './SkillRehearsalModal.vue': toModule('export default {}'),
    './SkillOptionTile.vue': toModule('export default { render() { return null } }'),
    './wails-video-profile.ts': tsUrl('modules/skills/wails-video-profile'),
  }
  const { default: component } = await import(toModule(transpile(compiled).replace(/from ['"]([^'"]+)['"]/g, (_, name) => `from ${JSON.stringify(modules[name])}`)))
  return component
}

const notificationMock = toModule('export const feedback = []; export const notify = (...args) => feedback.push(args)')

function node(tag, text = '') { return { tag, text, props: {}, children: [] } }
function skillRenderer() {
  return createRenderer({
    createElement: node, createText: text => node('#text', text), createComment: text => node('#comment', text),
    patchProp(el, key, _previous, value) { el.props[key] = value },
    setText(el, text) { el.text = text },
    setElementText(el, text) { el.text = text },
    insert(el, parent, anchor) { el.parent = parent; parent.children.splice(anchor ? parent.children.indexOf(anchor) : parent.children.length, 0, el) },
    remove(el) { const i = el.parent?.children.indexOf(el) ?? -1; if (i !== -1) el.parent.children.splice(i, 1) },
    parentNode: el => el.parent ?? null,
    nextSibling: el => el.parent?.children[el.parent.children.indexOf(el) + 1] ?? null,
  })
}
const find = (el, match) => match(el) ? el : el.children.map(child => find(child, match)).find(Boolean)

test('scene preview holds project choices independently and only passes applicable options', async () => {
  const component = await loadSkillComponent('SkillCatalogView')
  const requests = []
  const art = { id: 'art.photoreal-filmic', kind: 'art', label: '电影写实' }
  const cinema = { id: 'cinema.nolan-imax', kind: 'cinema', label: '诺兰摄影' }
  const app = skillRenderer().createApp(component, { state: {
    skillCatalog: { categories: [{ id: 'art', items: [art] }, { id: 'cinema', items: [cinema] }] },
    api: {
      skillSceneOptions: async scope => ({ items: scope.asset_kind === 'scene' ? [art, cinema] : scope.asset_kind === 'character' ? [art] : [] }),
      skillRehearsal: async input => { requests.push(input); return { manuals: [], assembled_bytes: 0 } },
    },
  } })
  for (const tag of ['card', 'button', 'form', 'form-item', 'select', 'input', 'input-number', 'skeleton', 'alert', 'tag', 'space']) {
    app.component(`a-${tag}`, { setup: (_, { slots }) => () => h(`ant-${tag}`, slots.default?.()) })
  }
  const root = node('root')
  app.mount(root)
  const text = el => [el.text, ...el.children.map(text)].join(' ')
  const byText = (name, label) => find(root, el => el.tag === name && text(el).trim() === label)
  const choose = value => find(root, el => el.props.id === 'skill-preview-scene').props['onUpdate:value'](value)
  try {
    for (const selected of ['scene', 'character', 'scene']) {
      choose(selected)
      await nextTick()
      await Promise.resolve()
      await nextTick()
      await byText('ant-button', '预览手册引用').props.onClick()
    }
    assert.deepEqual(requests.map(input => input.option_ids), [[art.id, cinema.id], [art.id], [art.id, cinema.id]])
    assert.doesNotMatch(text(root), /上传自定义|编辑 Markdown|保存手册/)
  } finally { app.unmount() }
})

test('edit modal prefills current stages regardless of availability, validates edits, and keeps failed entries open for retry', async () => {
  const component = await loadSkillComponent('SkillCatalogEditModal')
  const { categories } = await signedInMock().skillCatalog()
  const item = categories.find(category => category.id === 'cinema').items[0]
  const submissions = [], events = []
  const app = skillRenderer().createApp(component, {
    item, kind: 'cinema',
    submit: async (id, input) => {
      submissions.push([id, input])
      if (submissions.length === 1) throw new Error('同分类已有同名 Skill')
      return true
    },
    onClose: () => events.push('closed'),
  })
  for (const tag of ['modal', 'form', 'form-item', 'checkbox-group', 'input', 'alert']) {
    app.component(`a-${tag}`, { setup: (_, { slots }) => () => h(`ant-${tag}`, slots.default?.()) })
  }
  const root = node('root')
  app.mount(root)
  const get = tag => find(root, el => el.tag === tag).props
  const field = id => find(root, el => el.props.id === `skill-edit-${id}`).props
  const update = (props, value) => props['onUpdate:value'](value)
  const group = () => get('ant-checkbox-group')
  const save = () => get('ant-modal').onOk()
  try {
    assert.equal(field('label').value, item.label)
    assert.equal(field('suggestion').value, item.suggestion)
    assert.deepEqual(group().options.map(({ value }) => value), ['storyboard', 'video_prompt'])
    assert.deepEqual(group().value, ['storyboard'])
    update(group(), [])
    await save()
    await nextTick()
    assert.equal(get('ant-alert').message, '请至少选择一项适用功能')
    assert.deepEqual(submissions, [])
    update(group(), ['video_prompt'])
    update(field('label'), '中'.repeat(54))
    await save()
    await nextTick()
    assert.match(get('ant-alert').message, /160 个 UTF-8 字节/)
    update(field('label'), ' 修改摄影风格 ')
    update(field('suggestion'), ' 新使用场景 ')
    await save()
    await nextTick()
    assert.equal(get('ant-alert').message, '同分类已有同名 Skill')
    assert.deepEqual(events, [])
    await save()
    assert.deepEqual(submissions, Array(2).fill([item.id, { label: '修改摄影风格', suggestion: '新使用场景', stages: ['video_prompt'] }]))
    assert.deepEqual(events, ['closed'])
  } finally { app.unmount() }
})
