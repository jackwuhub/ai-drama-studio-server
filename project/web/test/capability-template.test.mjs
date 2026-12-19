import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import ts from 'typescript'
import { compileScript, parse } from 'vue/compiler-sfc'
import { createRenderer, defineComponent, h, nextTick } from 'vue'
import { ApiClient } from '../src/api/client.ts'

test('capability client saves expected version and keeps draft validation on operator API', async () => {
  const calls = []
  const api = new ApiClient('admin', async (path, init) => {
    calls.push({ path, init })
    return Response.json({ status:'draft', version:2 })
  }, '', undefined, false)
  api.setToken('operator-test-session')
  const template = { schema_version:1, model_id:'model#1', capabilities:[] }
  await api.saveCapabilityDraft(template.model_id, 1, template)
  await api.validateCapabilityDraft(template.model_id, template, { capability:'image_edit', parameters:{ prompt:'scene' }, files:[] })
  assert.equal(calls[0].path, '/api/v1/admin/model-capability-templates/model%231')
  assert.equal(calls[0].init.method, 'PUT')
  assert.deepEqual(JSON.parse(calls[0].init.body), { expected_version:1, template })
  assert.equal(calls[1].path, '/api/v1/admin/model-capability-templates/model%231/validate')
  assert.equal(new Headers(calls[1].init.headers).get('Authorization'), 'Bearer operator-test-session')
  assert.equal(JSON.parse(calls[1].init.body).values.capability, 'image_edit')
})

async function mountFields(capability) {
  const source = readFileSync(new URL('../src/components/capabilities/CapabilityFields.vue', import.meta.url), 'utf8')
  const compiled = compileScript(parse(source, { filename:'CapabilityFields.vue' }).descriptor, { id:'capability-fields', inlineTemplate:true })
  const linked = compiled.content.replace(/from ['"]vue['"]/g, 'from ' + JSON.stringify(import.meta.resolve('vue')))
  const js = ts.transpileModule(linked, { compilerOptions:{ module:ts.ModuleKind.ESNext, target:ts.ScriptTarget.ES2022 } }).outputText
  const component = (await import('data:text/javascript,' + encodeURIComponent(js))).default
  const make = (type, text) => ({ type, text, props:{}, children:[] })
  const renderer = createRenderer({
    createElement:make, createText:text=>make('#text',text), createComment:()=>make('#comment'),
    setElementText:(node,text)=>{ node.text=text }, setText:(node,text)=>{ node.text=text },
    patchProp:(node,key,_,value)=>{ node.props[key]=value },
    insert:(node,parent)=>{ node.parent=parent; parent.children.push(node) },
    remove:node=>{ node.parent.children=node.parent.children.filter(child=>child!==node) },
    parentNode:node=>node.parent, nextSibling:()=>null,
  })
  const events = []
  const app = renderer.createApp(component, { capability, values:{ duration_seconds:10 }, onValue:(...args)=>events.push(args), onFiles:(...args)=>events.push(args) })
  for (const name of ['a-form','a-form-item','a-select','a-input-number','a-switch','a-textarea']) {
    app.component(name, defineComponent({ inheritAttrs:false, setup(_,ctx) { return () => h(name, ctx.attrs, ctx.slots.default?.()) } }))
  }
  const root = make('root')
  app.mount(root); await nextTick()
  const all = node => [node,...node.children.flatMap(all)]
  return { nodes:all(root), events, app }
}

test('shared capability form renders declared values and emits local files without URL controls', async () => {
  const { nodes, events, app } = await mountFields({
    id:'video_generation', label:'视频',
    parameters:[
      { name:'duration_seconds',label:'时长',type:'integer',allowed_values:[5,10,15],required:true },
      { name:'resolution',label:'分辨率',type:'enum',options:['720p','1080p'] },
    ],
    inputs:[{ name:'images',label:'参考图',required:false,max_count:3,max_bytes:1024,mime_types:['image/png','image/jpeg'] }],
  })
  const selects = nodes.filter(node=>node.type==='a-select')
  assert.deepEqual(selects[0].props.options.map(o=>o.value), [5,10,15])
  assert.deepEqual(selects[1].props.options.map(o=>o.value), ['720p','1080p'])
  selects[0].props.onChange(15)
  assert.deepEqual(events[0], ['duration_seconds',15])
  const input = nodes.find(node=>node.type==='input')
  assert.equal(input.props.type,'file')
  assert.equal(input.props.multiple,true)
  assert.equal(input.props.accept,'image/png,image/jpeg')
  const file = new File(['bytes'],'reference.png',{ type:'image/png' })
  input.props.onChange({ target:{ files:[file] } })
  assert.deepEqual(events[1], ['images',[file]])
  assert.equal(nodes.some(node=>node.props.type==='url'),false)
  app.unmount()
})
