import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import ts from 'typescript'
import { compileScript, parse } from 'vue/compiler-sfc'
import { createRenderer, defineComponent, h, nextTick } from 'vue'
import { ApiClient, ApiError } from '../src/api/client.ts'

test('capability client keeps versioned saving and compatibility validation on the operator API', async () => {
  const calls = []
  const api = new ApiClient('admin', async (path, init) => {
    calls.push({ path, init })
    return Response.json({ status:'draft', version:2 })
  }, '', undefined, false)
  api.setToken('operator-test-session')
  const template = { schema_version:1, model_id:'model#1', capabilities:[] }
  await api.saveCapabilityDraft(template.model_id, 1, template)
  await api.validateCapabilityDraft(template.model_id, template, { capability:'image_generation', parameters:{ prompt:'scene' }, files:[] })
  assert.equal(calls[0].path, '/api/v1/admin/model-capability-templates/model%231')
  assert.equal(calls[0].init.method, 'PUT')
  assert.deepEqual(JSON.parse(calls[0].init.body), { expected_version:1, template })
  assert.equal(calls[1].path, '/api/v1/admin/model-capability-templates/model%231/validate')
  assert.equal(new Headers(calls[1].init.headers).get('Authorization'), 'Bearer operator-test-session')
  assert.equal(JSON.parse(calls[1].init.body).values.capability, 'image_generation')
})

test('capability client saves live on the same versioned PUT and exposes a safe 422 message', async () => {
  const template = { schema_version:1, model_id:'model#1', capabilities:[{ id:'text_chat' }] }
  let rejectLive = false
  const api = new ApiClient('admin', async (path, init) => {
    assert.equal(path, '/api/v1/admin/model-capability-templates/model%231')
    assert.equal(init.method, 'PUT')
    assert.deepEqual(JSON.parse(init.body), { expected_version:4, expected_status:'published', template })
    if (rejectLive) return Response.json({ error:{ code:'INVALID_CAPABILITY_TEMPLATE', message:'当前售价不支持此配置。' } }, { status:422 })
    return Response.json({ status:'published', version:5, template })
  }, '', undefined, false)
  api.setToken('operator-test-session')
  assert.equal((await api.saveCapabilityDraft(template.model_id, 4, template, 'published')).status, 'published')
  rejectLive = true
  await assert.rejects(api.saveCapabilityDraft(template.model_id, 4, template, 'published'), { status:422, message:'当前售价不支持此配置。' })
})

test('capability suggestion GET encodes model path and snapshot query independently', async () => {
  const api = new ApiClient('admin', async (path, init) => {
    assert.equal(path, '/api/v1/admin/model-capability-templates/%E7%81%AB%E5%B1%B1%2Fmodel%23%3F/suggestion?snapshot_id=snap%26%2B%3F')
    assert.equal(init.method, 'GET')
    assert.equal(init.body, undefined)
    assert.equal(new Headers(init.headers).get('Authorization'), 'Bearer operator-test-session')
    return Response.json({ snapshot_id:'snap&+?', capabilities:[], bindings:[], issues:['catalog_model_missing'] })
  }, '', undefined, false)
  api.setToken('operator-test-session')
  assert.deepEqual((await api.capabilitySuggestion('火山/model#?', 'snap&+?')).issues, ['catalog_model_missing'])
})

test('operator model configuration uses versioned GET/PUT and a separate first-save POST', async () => {
  const calls = []
  const api = new ApiClient('admin', async (path, init) => {
    calls.push([path, init.method, init.body && JSON.parse(init.body)])
    assert.equal(new Headers(init.headers).get('Authorization'), 'Bearer operator-test-session')
    return Response.json({ revision: 1 })
  }, '', undefined, false)
  api.setToken('operator-test-session')
  const template = { schema_version: 1, model_id: 'model#1', capabilities: [] }
  const update = { expected_revision: 0, expected_status: 'draft', legacy_price_version_id: 'exact-price-id', template, markup_percent: '5', public_description: '' }
  const create = { catalog_price: { snapshot_id: 'snapshot', model_id: 'upstream', expected_version: 0 }, template: { ...template, model_id: '' }, public_description: '说明' }
  await api.modelConfiguration('model#1')
  await api.saveModelConfiguration('model#1', update)
  await api.createModelConfiguration(create, 'custom + image')
  await api.createModelConfiguration(create, 'aicost')
  assert.deepEqual(calls, [
    ['/api/v1/admin/model-configurations/model%231', 'GET', undefined],
    ['/api/v1/admin/model-configurations/model%231', 'PUT', update],
    ['/api/v1/admin/upstream/models/configurations?exit=custom+%2B+image', 'POST', create],
    ['/api/v1/admin/upstream/models/configurations', 'POST', create],
  ])
})

const modelId = '示例-Gemini', snapshotId = 'picked-snapshot'
const prompt = { name:'prompt', label:'提示词', type:'text', required:true }
const makeCapability = (id, adapter) => ({ id, adapter, label:id, parameters:[prompt], inputs:[], rules:[] })
const chat = makeCapability('text_chat', 'openai_chat')
const responses = makeCapability('text_responses', 'openai_responses')
const claude = makeCapability('text_claude', 'claude_messages')
const gemini = makeCapability('text_gemini', 'gemini_text')
const imageInput = { name:'images', label:'参考图片', required:true, max_count:1, max_bytes:1024, mime_types:['image/png'] }
const videoInput = { name:'videos', label:'源视频', required:true, max_count:1, max_bytes:1024, mime_types:['video/mp4'] }
const image = makeCapability('image_generation', 'openai_image')
const video = makeCapability('video_generation', 'aicost_video')
const legacyImageVideo = { ...makeCapability('video_image_to_video', 'aicost_video'), inputs:[imageInput] }
const upscale = { ...makeCapability('video_upscale', 'aicost_video'), inputs:[videoInput], parameters:[] }
const videoPreset = { ...video, inputs:[{ ...imageInput, required:false }] }
const allPresets = [chat, responses, claude, gemini, image, videoPreset, upscale]
const setupTemplate = (capabilities, id = modelId) => ({ schema_version:1, model_id:id, capabilities })
const saved = (version = 0, capabilities = [], model_type, catalog_default) => ({
  version, status:'draft', template:setupTemplate(capabilities), model_type, catalog_default,
  source: version ? 'saved' : capabilities.length && catalog_default ? 'catalog' : 'empty',
})
const suggest = (capabilities = [chat, responses, claude, gemini, image, video], overrides = {}) => ({
  snapshot_id:snapshotId, catalog_version:'catalog-v1', parser_version:'parser-v1', capabilities, bindings:[], issues:[], ...overrides,
})
const settle = async () => { await new Promise(resolve => setImmediate(resolve)); await nextTick() }
const modalSource = readFileSync(new URL('../src/modules/model-diagnostics/CapabilityTemplateModal.vue', import.meta.url), 'utf8')
async function loadComponent(source, filename, inlineTemplate = false) {
  const compiled = compileScript(parse(source, { filename }).descriptor, { id:filename, inlineTemplate })
  const linked = compiled.content.replace(/from ['"](vue|\.\/text-model-fields|\.\.\/\.\.\/shared\/business-number)['"]/g, (_, name) =>
    'from ' + JSON.stringify(name === 'vue' ? import.meta.resolve(name) : new URL(`../src/modules/model-diagnostics/${name}.ts`, import.meta.url).href))
  const js = ts.transpileModule(linked, { compilerOptions:{ module:ts.ModuleKind.ESNext, target:ts.ScriptTarget.ES2022 } }).outputText
  return (await import('data:text/javascript,' + encodeURIComponent(js))).default
}
const modalComponent = loadComponent(modalSource, 'CapabilityTemplateModal.vue')
const renderedModal = loadComponent(modalSource, 'CapabilityTemplateModal.vue', true)

function makeRenderer() {
  const make = (type, text) => ({ type, text, props:{}, children:[] })
  const renderer = createRenderer({
    createElement:make, createText:text=>make('#text',text), createComment:()=>make('#comment'),
    setElementText:(node,text)=>{ node.text=text; node.children=[] }, setText:(node,text)=>{ node.text=text },
    patchProp:(node,key,_,value)=>{ node.props[key]=value },
    insert:(node,parent,anchor)=>{
      if (node.parent) node.parent.children = node.parent.children.filter(child => child !== node)
      node.parent = parent
      const n = anchor ? parent.children.indexOf(anchor) : -1
      if (n < 0) parent.children.push(node)
      else parent.children.splice(n, 0, node)
    },
    remove:node=>{ if (node.parent) node.parent.children=node.parent.children.filter(child=>child!==node) },
    parentNode:node=>node.parent, nextSibling:node=>node.parent?.children[node.parent.children.indexOf(node) + 1] ?? null,
  })
  const root = make('root')
  const all = node => [node,...node.children.flatMap(all)]
  return { renderer, root, nodes:() => all(root) }
}
function addControlStubs(app, tags) {
  for (const name of tags) app.component(name, defineComponent({ inheritAttrs:false, setup(_,ctx) { return () => h(name, ctx.attrs, [...ctx.slots.default?.() ?? [], ...ctx.slots.description?.() ?? []]) } }))
}
const nodeText = node => [node.text, ...node.children.map(nodeText)].filter(Boolean).join('').trim()

test('legacy text image configuration does not appear in the editor, candidate test, or new save', async () => {
  const text = { ...chat, inputs: [imageInput], field_order: ['images', 'prompt'], rules: [{ type: 'requires', fields: ['prompt', 'images'] }] }
  const calls = []
  const { renderer, root } = makeRenderer()
  const component = { ...(await modalComponent), render: () => null }
  const app = renderer.createApp(component, {
    api: {
      capabilityPresets: async () => ({ items: [text, responses] }),
      capabilityDraft: async () => saved(1, [text], 'text'),
      saveCapabilityDraft: async (_id, _version, template) => { calls.push(structuredClone(JSON.parse(JSON.stringify(template)))); return saved(2, template.capabilities, 'text') },
    },
    modelId, modelType: 'text',
  })
  const editor = app.mount(root).$.setupState
  try {
    await settle()
    assert.deepEqual(editor.commonInputs, [])
    assert.equal(editor.capsules.some(item => item.kind === 'input'), false)
    assert.deepEqual(editor.currentTestTemplate().capabilities[0], { ...chat, field_order: ['prompt'] })
    await editor.save()
    assert.deepEqual(calls[0].capabilities[0], { ...chat, field_order: ['prompt'] })
    editor.selectProtocol('text_responses')
    assert.deepEqual(editor.commonInputs, [])
    assert.deepEqual(text.inputs, [imageInput], 'legacy fixture remains intact')
  } finally { app.unmount() }
})

test('first-save capability suggestions are transient; a failed POST preserves the editor for retry', async () => {
  const calls = [], created = []
  let fail = true
  const api = {
    capabilityPresets: async () => ({ items: structuredClone(allPresets) }),
    capabilitySuggestion: async (...args) => { calls.push(['suggest', ...args]); return suggest([gemini]) },
    capabilityDraft: () => assert.fail('new model must not read an existing draft'),
    saveCapabilityDraft: () => assert.fail('new model must not use the old template writer'),
  }
  const { renderer, root } = makeRenderer()
  const component = { ...(await modalComponent), render: () => null }
  const app = renderer.createApp(component, {
    api, modelId, modelType: 'text', snapshotId,
    createConfiguration: async template => {
      calls.push(['save', template])
      if (fail) throw new Error('发生冲突，请检查选择。')
      return { public_model_id: 'mdl-new', status: 'draft', revision: 1, template: { ...template, model_id: 'mdl-new' } }
    },
    onCreated: result => created.push(result.public_model_id),
    onSaved: () => assert.fail('only the created event belongs to the first save'),
  })
  const editor = app.mount(root).$.setupState
  try {
    await settle()
    assert.deepEqual(calls, [['suggest', modelId, snapshotId]])
    assert.equal(editor.canTest, false)
    assert.equal(editor.current.id, 'text_gemini')
    editor.current.parameters[0].label = '我的提示词'
    await editor.save()
    assert.equal(editor.error, '发生冲突，请检查选择。')
    assert.equal(editor.current.parameters[0].label, '我的提示词')
    assert.deepEqual(created, [])
    fail = false
    await editor.save()
    await editor.save()
    assert.deepEqual(calls.slice(1).map(([kind, template]) => [kind, template.model_id, template.capabilities[0].parameters[0].label]),
      [['save', '', '我的提示词'], ['save', '', '我的提示词']])
    assert.deepEqual(created, ['mdl-new'])
  } finally { app.unmount() }
})

test('unified editor only offers presets and input controls for the model type', async () => {
  for (const [type, initial, foreign, parameter, foreignParameter] of [
    ['text', chat, videoPreset, '最大输出 Token 数', '时长（秒）'],
    ['image', image, chat, '尺寸', '最大输出 Token 数'],
    ['video', videoPreset, image, '时长（秒）', '最大输出 Token 数'],
  ]) {
    const { renderer, root, nodes } = makeRenderer()
    const app = renderer.createApp(await renderedModal, {
      modelId, modelType: type,
      api: { capabilityPresets: async () => ({ items: allPresets }) },
      loadConfiguration: async () => ({ status: 'unpublished', revision: 1, model_type: type, template: setupTemplate([initial, foreign]) }),
      saveConfiguration: () => assert.fail('opening the editor must not save'),
    })
    addControlStubs(app, ['a-config-provider','a-tag','a-button','a-empty','a-alert','a-popconfirm','a-form','a-form-item','a-input','a-input-number','a-select','a-switch','a-space'])
    app.mount(root)
    try {
      await settle()
      assert.ok(nodes().some(node => node.props['aria-label'] === `启用${parameter}`))
      assert.equal(nodes().some(node => node.props['aria-label'] === `启用${foreignParameter}`), false)
      assert.ok(nodes().some(node => node.type === 'summary' && /历史配置/.test(nodeText(node))))
      assert.equal(nodes().some(node => node.props['aria-label'] === '文本协议'), type === 'text')
      assert.equal(nodes().some(node => node.type === 'a-button' && nodeText(node) === '移除此协议'), false)
    } finally { app.unmount() }
  }
})

test('empty existing media configuration opens directly without applying catalog suggestions', async () => {
  const calls = []
  let finishSuggestion
  const loadingSuggestion = new Promise(resolve => { finishSuggestion = resolve })
  const current = { status: 'unpublished', revision: 5, model_type: 'image', template: setupTemplate([]), public_description: '当前说明' }
  const { renderer, root } = makeRenderer()
  const component = { ...(await modalComponent), render: () => null }
  const app = renderer.createApp(component, {
    api: {
      capabilityPresets: async () => ({ items: structuredClone(allPresets) }),
      capabilitySuggestion: () => loadingSuggestion,
      capabilityDraft: () => assert.fail('use the current configuration read'),
      saveCapabilityDraft: () => assert.fail('use the current configuration writer'),
    },
    modelId, modelType: 'image', snapshotId,
    loadConfiguration: async () => current,
    saveConfiguration: async template => { calls.push(structuredClone(JSON.parse(JSON.stringify(template)))); return { ...current, template, revision: 6 } },
  })
  const editor = app.mount(root).$.setupState
  try {
    await settle()
    assert.equal(editor.current.id, 'image_generation')
    assert.deepEqual(editor.current.inputs, [])
    assert.deepEqual(editor.current.parameters, [])
    assert.equal(calls.length, 0)
    assert.equal(editor.canSave, true)
    await editor.save()
    assert.deepEqual(calls.map(template => template.capabilities.map(c => c.id)), [['image_generation']])
    finishSuggestion(suggest([image]))
    await settle()
    assert.equal(editor.catalogEvidence.snapshot_id, snapshotId)
    assert.equal(editor.current.id, 'image_generation')
    assert.deepEqual(editor.current.inputs, [])
    assert.equal(editor.unsaved, false)
  } finally { app.unmount() }
})

async function mountModal({ current = saved(), suggestionRequest = async () => suggest(), pinnedSnapshot = snapshotId, type = 'text', id = modelId, render = false, saveError, published = false, resultStatus = 'draft' } = {}) {
  const suggestions = [], saves = [], events = []
  const api = {
    capabilityDraft: async () => structuredClone(current),
    capabilityPresets: async () => ({ items:structuredClone(allPresets) }),
    capabilitySuggestion: (...args) => { suggestions.push(args); return suggestionRequest() },
    saveCapabilityDraft: async (model, expected, input, expectedStatus) => {
      const submitted = JSON.parse(JSON.stringify(input))
      saves.push({ model, expected, submitted, expectedStatus })
      if (saveError) throw saveError
      return { status:resultStatus, version:expected + 1, template:submitted }
    },
  }
  const { renderer, root, nodes } = makeRenderer()
  const component = render ? await renderedModal : { ...(await modalComponent), render:()=>null }
  const app = renderer.createApp(component, { api, modelId:id, modelType:type, snapshotId:pinnedSnapshot, published, onSaved:status=>events.push(['saved',status]), onCancel:()=>events.push('cancel') })
  addControlStubs(app, ['a-config-provider','a-tag','a-button','a-empty','a-alert','a-popconfirm','a-form','a-form-item','a-input','a-input-number','a-select','a-switch','a-space'])
  const editor = app.mount(root).$.setupState
  await settle()
  return { editor, app, nodes, suggestions, saves, events }
}

test('new videos default to optional image upload, and other media fields enable modes by presence', async () => {
  for (const [type, config, mediaLabel, textLabel] of [['image', image, '图生图', '文生图'], ['video', video, '图生视频', '文生视频']]) {
    const { editor, app, saves } = await mountModal({ type, pinnedSnapshot:null })
    try {
    assert.equal(editor.current.id, config.id)
    assert.deepEqual(editor.fieldRows.map(row => row.name), type === 'video' ? ['images'] : [])
    assert.equal(editor.unsaved, false)
    assert.equal(editor.capsules.some(item => item.name === 'fps'), false)
    assert.equal(editor.capsules.some(item => item.name === 'duration_seconds'), type === 'video')
    assert.equal(editor.capsules.some(item => item.name === 'quality'), type === 'image')
      if (type === 'image') editor.addField('images')
      assert.equal(editor.activeInput('images').required, false)
      assert.deepEqual(editor.capabilityModes(editor.current), type === 'image' ? [textLabel, mediaLabel] : [mediaLabel])
      editor.addField('prompt', 0)
      assert.equal(editor.activeField('prompt').required, false)
      assert.deepEqual(editor.capabilityModes(editor.current), [textLabel, mediaLabel])
      editor.activeInput('images').required = true
      assert.deepEqual(editor.capabilityModes(editor.current), [mediaLabel])
      editor.removeField('prompt')
      assert.equal(editor.activeField('prompt'), undefined)
      await editor.save()
      assert.equal(saves[0].expected, 0)
      assert.deepEqual(saves[0].submitted.capabilities.map(c => [c.id, c.parameters, c.inputs.map(i => i.name)]), [[config.id, [], ['images']]])
      editor.removeField('images')
      assert.deepEqual(editor.capabilityModes(editor.current), type === 'image' ? [textLabel] : [])
    } finally { app.unmount() }
  }
})

test('video configuration can add either audio input without catalog certification', async () => {
  const { editor, app, saves } = await mountModal({ type:'video', pinnedSnapshot:null })
  try {
    for (const field of ['audios', 'audio_reference']) {
      assert.ok(editor.commonInputs.includes(field))
      editor.addField(field)
      assert.deepEqual(editor.activeInput(field).mime_types, ['audio/wav', 'audio/mpeg'])
      editor.activeInput(field).max_count = 27
    }
    await editor.save()
    assert.deepEqual(saves[0].submitted.capabilities[0].inputs.filter(i => i.name.includes('audio')).map(i => [i.name,i.max_count]), [['audios',27], ['audio_reference',27]])
  } finally { app.unmount() }
})

test('image upload defaults follow model-specific catalog data and never overwrite a saved configuration', async () => {
  const capable = { ...image, inputs:[{ ...imageInput, required:false }] }
  const baseline = suggest([capable], { model_type:'image' })
  for (const [initial, expected] of [
    [saved(0, [capable], 'image', baseline), ['images']],
    [saved(0, [image], 'image', suggest([image])), []],
    [saved(4, [image], 'image', baseline), []],
    [saved(4, [video], 'video', suggest([videoPreset])), []],
  ]) {
    const { editor, app } = await mountModal({ current:initial })
    try { assert.deepEqual(editor.current.inputs.map(i => i.name), expected) }
    finally { app.unmount() }
  }
})

test('single view changes upload count and options inline and saves without a custom form', async () => {
  const duration = { name:'duration_seconds', label:'时长（秒）', type:'integer', default:5, required:false }
  const baseline = { ...videoPreset, parameters:[duration] }
  const { app, nodes, saves } = await mountModal({ current:saved(3, [baseline], 'video'), render:true })
  const find = (name, label) => nodes().find(node => node.type === name && (node.props['aria-label'] === label || nodeText(node) === label))
  try {
    assert.ok(find('section','常用配置'))
    assert.equal(find('aside','能力胶囊'), undefined)
    find('a-input-number','参考图片最多数量').props.onChange(3)
    assert.ok(find('a-button','＋ 30 秒'))
    find('a-button','＋ 10 秒').props.onClick()
    await nextTick()
    assert.deepEqual(find('a-select','时长（秒）默认值').props.options.map(option => option.value), [5,10])
    assert.equal(find('a-select','时长（秒）默认值').props.value, 5)
    assert.equal(find('a-button','＋ 10 秒'), undefined)
    find('a-switch','启用源视频').props.onChange(true)
    await nextTick()
    assert.ok(find('a-tag','视频生视频'))
    assert.equal(find('a-button','自定义表单'), undefined)
    assert.equal(find('section','表单编辑'), undefined)
    assert.deepEqual(nodes().find(node => node.props.class === 'footer-actions').children.map(nodeText), ['取消','保存'])
    assert.match(modalSource, /\.editor-scroll \{[^}]*overflow:auto/)
    assert.equal(find('a-input-number','参考图片最多数量').props.value, 3)
    await find('a-button','保存').props.onClick()
    assert.equal(saves[0].expectedStatus, 'draft')
    assert.deepEqual(saves[0].submitted.capabilities[0].field_order, ['duration_seconds','images','videos'])
    assert.equal(saves[0].submitted.capabilities[0].inputs.find(input => input.name === 'images').max_count, 3)
    assert.deepEqual(saves[0].submitted.capabilities[0].parameters[0].allowed_values, [5,10])
  } finally { app.unmount() }
})

test('published editor warns inline and saves immediately while optional tests remain separate', async () => {
  const { app, nodes, saves, events } = await mountModal({ current:saved(7, [chat], 'text'), render:true, published:true, resultStatus:'published' })
  const control = (name, value) => nodes().find(node => node.type === name && (node.props.message === value || nodeText(node) === value))
  try {
    assert.ok(control('a-alert', '此模型已上架。可直接保存不改变请求接口的配置；更换接口请先下架，再从添加模型重新配置。'))
    assert.equal(control('a-button', '测试当前配置'), undefined)
    assert.equal(saves.length, 0)
    await control('a-button', '保存模板').props.onClick()
    await nextTick()
    assert.deepEqual(saves.map(({ expected, expectedStatus }) => [expected, expectedStatus]), [[7, 'published']])
    assert.deepEqual(events, [['saved', 'published']])
    assert.ok(control('p', '模板已保存，模型保持上架。兼容的配置会用于新请求。'))
  } finally { app.unmount() }
})

test('published image editor presents reference-image mode changes as a live save', async () => {
  const { app, nodes, saves } = await mountModal({ current: saved(7, [{ ...image, inputs: [{ ...imageInput, required: false }] }], 'image'), type: 'image', render: true, published: true, resultStatus: 'published' })
  const find = (type, label) => nodes().find(node => node.type === type && (node.props['aria-label'] === label || nodeText(node) === label))
  try {
    const notice = nodes().find(node => node.type === 'a-alert' && node.props.message?.includes('此模型已上架'))
    assert.match(notice.props.message, /自动按参考图片设置.*无需下架/)
    find('a-select', '参考图片必填设置').props.onChange('required')
    await nextTick()
    assert.equal(find('a-tag', '文生图'), undefined)
    assert.ok(find('a-tag', '图生图'))
    await find('a-button', '保存模板').props.onClick()
    assert.equal(saves[0].expectedStatus, 'published')
    assert.equal(saves[0].submitted.capabilities[0].inputs[0].required, true)
  } finally { app.unmount() }
})

test('numeric and enum rows reject duplicate options; removed fields retain their values until saving', async () => {
  const { editor, app } = await mountModal({ current:saved(2, [video], 'video') })
  try {
    editor.addField('duration_seconds')
    const duration = editor.activeField('duration_seconds')
    duration.default = 7
    editor.optionEntry.duration_seconds = '4.5'
    editor.addOption(duration)
    assert.match(editor.optionErrors.duration_seconds, /有效整数/)
    editor.optionEntry.duration_seconds = '5'
    editor.addOption(duration)
    assert.equal(duration.default, undefined)
    editor.optionEntry.duration_seconds = '5'
    editor.addOption(duration)
    assert.match(editor.optionErrors.duration_seconds, /已存在/)
    assert.deepEqual(duration.allowed_values, [5])
    editor.addField('resolution')
    const resolution = editor.activeField('resolution')
    editor.optionEntry.resolution = ' 1080p '
    editor.addOption(resolution)
    resolution.default = '1080p'
    editor.removeField('resolution')
    assert.equal(editor.activeField('resolution'), undefined)
    editor.addField('resolution')
    assert.equal(editor.activeField('resolution').default, '1080p')
    editor.current.rules.push({ type:'requires', fields:['duration_seconds','prompt'] })
    editor.removeField('prompt')
    assert.ok(editor.activeField('prompt'))
    editor.current.rules.pop()
    editor.removeField('prompt')
    assert.equal(editor.activeField('prompt'), undefined)
    assert.deepEqual(editor.current.field_order, ['duration_seconds','resolution'])
  } finally { app.unmount() }
})

test('advanced media settings keep transport, image routes, and special upscale source contract', async () => {
  const { editor, app, saves } = await mountModal({ current:saved(2, [image], 'image') })
  try {
    assert.equal(editor.supportsMediaTransport(editor.current), false)
    assert.deepEqual(editor.routes.map(route => route.path), ['/v1/images/generations'])
    editor.addField('images')
    assert.deepEqual(editor.routes.map(route => route.path), ['/v1/images/generations','/v1/images/edits'])
    editor.activeInput('images').required = true
    assert.deepEqual(editor.routes.map(route => route.path), ['/v1/images/edits'])
    editor.setMediaTransport('url')
    editor.addField('moderation')
    assert.deepEqual(editor.activeField('moderation'), { name:'moderation', label:'内容审核', type:'enum', required:false, options:['auto'], default:'auto' })
    await editor.save()
    assert.equal(saves[0].submitted.capabilities[0].media_input_transport, 'url')
    editor.setAdapter('gemini_image')
    assert.equal(editor.current.media_input_transport, undefined)
    assert.deepEqual(editor.routes.map(route => route.path), [`/v1beta/models/${encodeURIComponent(modelId)}:generateContent`])
  } finally { app.unmount() }
  const fixed = await mountModal({ type:'video', id:'火山-超分-720p' })
  try {
    assert.equal(fixed.editor.current.id, 'video_upscale')
    assert.equal(fixed.editor.activeInput('videos').required, true)
    fixed.editor.removeField('videos')
    assert.ok(fixed.editor.activeInput('videos'))
    assert.equal(fixed.editor.supportsMediaTransport(fixed.editor.current), false)
    assert.match(modalSource, /视频超分固定使用临时 HTTPS 链接/)
  } finally { fixed.app.unmount() }
})

test('only text models choose multiple protocols and older null lists remain editable', async () => {
  const catalog = suggest([chat, responses, claude, gemini], { snapshot_id:'latest-primary', model_type:'text' })
  const { editor, app } = await mountModal({ type:'video', current:saved(0, [{ ...chat, inputs:null, rules:null }], 'text', catalog) })
  try {
    assert.equal(editor.modelType, 'text')
    assert.deepEqual(editor.current.inputs, [])
    assert.deepEqual(editor.current.rules, [])
    assert.deepEqual(editor.allowedPresets.map(item => item.id), [chat.id,responses.id,claude.id,gemini.id])
    for (const [cap, path] of [[chat, '/v1/chat/completions'], [responses, '/v1/responses'], [claude, '/v1/messages'], [gemini, `/v1beta/models/${encodeURIComponent(modelId)}:generateContent`]]) {
      editor.selectProtocol(cap.id)
      assert.deepEqual(editor.routes, [{ path }])
      assert.equal(editor.current.adapter, cap.adapter)
    }
    editor.selectProtocol(image.id)
    assert.equal(editor.enabledCapability(image.id), undefined)
    editor.removeCapability(claude.id)
    assert.equal(editor.enabledCapability(claude.id), undefined)
  } finally { app.unmount() }
})

test('competing snapshot evidence never replaces local edits or changes the expected save version', async () => {
  const catalog = suggest([video], { snapshot_id:'latest-primary', model_type:'video' })
  let resolveSuggestion
  const { editor, app, saves, suggestions } = await mountModal({ current:saved(2, [{ ...video, parameters:[] }], 'video', catalog),
    suggestionRequest: () => new Promise(resolve => { resolveSuggestion = resolve }) })
  try {
    assert.deepEqual(suggestions, [])
    assert.deepEqual(editor.fieldRows, [])
    const evidence = editor.loadSuggestion()
    editor.addField('videos')
    resolveSuggestion(suggest([chat], { model_type:'text' }))
    await evidence
    assert.equal(editor.modelType, 'video')
    assert.deepEqual(editor.fieldRows.map(row => row.name), ['videos'])
    assert.deepEqual(suggestions, [[modelId,snapshotId]])
    assert.deepEqual(saves, [])
    assert.equal(editor.unsaved, true)
    await editor.save()
    assert.equal(saves[0].expected, 2)
    assert.equal(editor.unsaved, false)
  } finally { app.unmount() }
})

test('text configuration omits advanced settings and catalog actions while keeping catalog evidence', async () => {
  const catalog = suggest([chat], { snapshot_id:'latest-primary', model_type:'text' })
  const { app, nodes } = await mountModal({ current:saved(2, [chat], 'text', catalog), render:true })
  try {
    const snapshotButton = nodes().find(node => node.type === 'a-button' && nodeText(node) === '查看所选快照')
    assert.ok(snapshotButton)
    await snapshotButton.props.onClick()
    await settle()
    const text = nodes().map(nodeText).join('\n')
    assert.match(text, /生成参数/)
    assert.match(text, /目录参考/)
    assert.match(text, /目录版本 catalog-v1/)
    assert.ok(text.includes(snapshotId))
    assert.doesNotMatch(text, /高级设置|组合规则|恢复目录默认|返回最新主目录/)
  } finally { app.unmount() }
})

test('keeps incompatible fields and copies missing legacy values only on explicit repair', async () => {
  const malformed = { ...video, inputs:[{ ...imageInput, name:'legacy_unknown_input' }] }
  const { editor, app, saves } = await mountModal({ current:saved(3, [malformed, legacyImageVideo], 'video') })
  try {
    assert.deepEqual(editor.template.capabilities, [malformed, legacyImageVideo])
    assert.equal(editor.invalidCapabilities.length, 2)
    await editor.save()
    assert.deepEqual(saves, [])
    editor.removeField('legacy_unknown_input')
    editor.selected = legacyImageVideo.id
    assert.match(editor.currentIssues[0], /此旧版能力不能保存/)
    assert.deepEqual(editor.capsules, [])
    editor.copyLegacyFields()
    assert.equal(editor.selected, video.id)
    assert.deepEqual(editor.activeInput('images'), imageInput)
    assert.ok(editor.enabledCapability(legacyImageVideo.id))
    editor.removeCapability(legacyImageVideo.id)
    assert.equal(editor.invalidCapabilities.length, 0)
    await editor.save()
    assert.deepEqual(saves[0].submitted.capabilities.map(c => c.id), [video.id])
  } finally { app.unmount() }
})

test('rejected live save preserves edits, version and the server’s safe reason', async () => {
  const { editor, app, events, saves } = await mountModal({ current:{ ...saved(3, [image], 'image'), status:'published' },
    saveError:new ApiError('当前售价不支持此配置。', 422, 'INVALID_CAPABILITY_TEMPLATE') })
  try {
    editor.addField('images')
    await editor.save()
    assert.equal(editor.error, '当前售价不支持此配置。')
    assert.equal(editor.unsaved, true)
    assert.equal(editor.version, 3)
    assert.equal(editor.success, '')
    assert.equal(saves[0].expectedStatus, 'published')
    assert.deepEqual(editor.fieldRows.map(row => row.name), ['prompt','images'])
    assert.deepEqual(events, [])
  } finally { app.unmount() }
})

async function mountFields(capability) {
  const source = readFileSync(new URL('../src/components/capabilities/CapabilityFields.vue', import.meta.url), 'utf8')
  const component = await loadComponent(source, 'CapabilityFields.vue', true)
  const { renderer, root, nodes } = makeRenderer()
  const events = []
  const app = renderer.createApp(component, { capability, values:{ duration_seconds:10 }, onValue:(...args)=>events.push(args), onFiles:(...args)=>events.push(args) })
  addControlStubs(app, ['a-form','a-form-item','a-select','a-input-number','a-textarea'])
  app.mount(root); await nextTick()
  return { nodes:nodes(), events, app }
}

test('shared capability form interleaves media and parameters in field_order and emits values and local files', async () => {
  const { nodes, events, app } = await mountFields({
    id:'video_generation', label:'视频', field_order:['duration_seconds','images','resolution','audio'],
    parameters:[
      { name:'duration_seconds',label:'时长',type:'integer',allowed_values:[5,10,15],required:true },
      { name:'resolution',label:'分辨率',type:'enum',options:['720p','1080p'] },
      { name:'audio',label:'生成音频',type:'boolean',required:true },
    ],
    inputs:[{ name:'images',label:'参考图',required:false,max_count:3,max_bytes:1024,mime_types:['image/png','image/jpeg'] }],
  })
  try {
    const selects = nodes.filter(node=>node.type==='a-select')
    assert.deepEqual(nodes.filter(node=>node.type==='a-form-item').map(node=>node.props.label), ['时长','参考图','分辨率','生成音频'])
    assert.deepEqual(selects[0].props.options.map(o=>o.value), [5,10,15])
    assert.deepEqual(selects[1].props.options.map(o=>o.value), ['720p','1080p'])
    assert.equal(selects[2].props.value, undefined)
    assert.deepEqual(selects[2].props.options.map(o=>o.value), ['true','false'])
    selects[0].props.onChange(15)
    assert.deepEqual(events[0], ['duration_seconds',15])
    const input = nodes.find(node=>node.type==='input')
    assert.equal(input.props.type,'file')
    assert.equal(input.props.multiple,true)
    assert.equal(input.props.accept,'image/png,image/jpeg')
    const file = new File(['bytes'],'reference.png',{ type:'image/png' })
    input.props.onChange({ target:{ files:[file] } })
    assert.deepEqual(events[1], ['images',[file]])
    selects[2].props.onChange('false')
    selects[2].props.onChange(undefined)
    assert.deepEqual(events.slice(2), [['audio',false],['audio',undefined]])
    assert.equal(nodes.some(node=>node.props.type==='url'),false)
  } finally { app.unmount() }
})
