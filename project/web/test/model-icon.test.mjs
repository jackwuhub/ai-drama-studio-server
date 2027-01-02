import assert from 'node:assert/strict'
import { existsSync, readFileSync } from 'node:fs'
import { test } from 'node:test'
import ts from 'typescript'
import { createSSRApp, h } from 'vue'
import { compileScript, parse } from 'vue/compiler-sfc'
import { renderToString } from 'vue/server-renderer'
import { catalogModelIcon, modelBrandIcon } from '../src/shared/model-icon.ts'

test('model IDs resolve to downloaded assets without adding any model', () => {
  const icons = new URL('../src/assets/model-icons/', import.meta.url)
  for (const id of ['gpt-image-2', 'gpt-image-mj', 'claude-opus-5', 'deepseek-v4-pro', 'gemini-nano-banana-2.1', 'glm-5.3-flash', 'kimi-k3', 'grok-4.7', 'kling-4.5-480p', 'minimax-h3-768p-930-8-22', 'Seedance2.6-mm-720p', 'seedream-5.5', 'wan3.0-1080p-4', 'VT-Happywan-Prime-480p', 'KL-magi-2-1080p-2', '火山-超分-720p']) {
    const icon = modelBrandIcon(id)
    assert.notEqual(icon, 'model-generic', id)
    assert.ok(['svg', 'png'].some(ext => existsSync(new URL(`${icon}.${ext}`, icons))), `${id}: ${icon}`)
  }
  assert.equal(modelBrandIcon('gpt-image-mj'), 'midjourney')
  assert.equal(modelBrandIcon('unknown-fixture'), 'model-generic')
})

test('Xiaoxiao directory aliases use verified local family marks without guessing unknown brands', () => {
  const icons = new URL('../src/assets/model-icons/', import.meta.url)
  const entries = {
    'suno-add-instrumental': 'suno-official.png',
    'Gemini Omni 1.2 Flash': 'gemini-color.svg', 'H3满血版': 'hailuo-official.png', 'h3-video-prism': 'hailuo-official.png',
    'achernar-seedream-5.0-pro': 'dreamina-official.png', 'denebola-seedream-5-5': 'dreamina-official.png',
    'sd2.0-fast满血': 'dreamina-official.png', 'sd2.0满血稳定版': 'dreamina-official.png',
    'happywan-pro': 'wan.png', 'happywan-seconds': 'wan.png',
    'castor-midjourney-v7': 'midjourney.svg', 'pixverse-v7': 'pixverse-official.png', 'qwen4-max': 'qwen-official.png',
    'hy4flash-free': 'hunyuan-official.png', 'Muse Video 2.0': 'meta-color.svg', 'XR-h3-video': 'model-generic.svg',
    'muse-video-2.0': 'meta-color.svg', 'muse-video-2': 'meta-color.svg',
    'sd2.0-unverified': 'model-generic.svg', 'happywan-unverified': 'model-generic.svg',
  }
  for (const [name, asset] of Object.entries(entries)) {
    assert.equal(modelBrandIcon(name), asset.replace(/\.(svg|png)$/, ''), name)
    assert.ok(existsSync(new URL(asset, icons)), asset)
  }
})

test('directory icons only use explicitly mapped local tokens', () => {
  assert.equal(catalogModelIcon('Suno'), 'suno-official')
  assert.equal(catalogModelIcon('Moonshot'), 'moonshot')
  assert.equal(catalogModelIcon('DeepSeek.Color'), 'deepseek-color')
  assert.equal(catalogModelIcon('hailuo'), 'hailuo-official')
  for (const [token, icon] of Object.entries({ meta: 'meta-color', pixverse: 'pixverse-official', qwen: 'qwen-official',
    hunyuan: 'hunyuan-official', jimeng: 'dreamina-official' })) {
    assert.equal(catalogModelIcon(token), icon)
  }
  for (const icon of ['unmapped', 'constructor', '/public/logo.png', '//www.aicost.me/icon.svg', '/\\outside.test/icon.svg', 'https://else.test/icon.svg', 'https://www.aicost.me/private.svg?secret=x', '/api/private']) {
    assert.equal(catalogModelIcon(icon), undefined, icon)
  }
})

test('compact icons use a local decorative image without exposing model identifiers as URLs', async () => {
  const source = readFileSync(new URL('../src/components/ModelIcon.vue', import.meta.url), 'utf8')
  const { content } = compileScript(parse(source, { filename: 'ModelIcon.vue' }).descriptor, { id: 'model-icon', inlineTemplate: true })
  const assets = Object.fromEntries(['suno-official.png', 'openai.svg', 'model-generic.svg', 'model-video.svg', 'dreamina-official.png', 'wan.png', 'meta-color.svg'].map(file => [`../assets/model-icons/${file}`, `/assets/${file}`]))
  const shared = new URL('../src/shared/model-icon.ts', import.meta.url).href
  const linked = content.replace(/from ['"]vue['"]/g, `from ${JSON.stringify(import.meta.resolve('vue'))}`)
    .replace(/from ['"]\.\.\/shared\/model-icon['"]/, `from ${JSON.stringify(shared)}`)
    .replace(/import\.meta\.glob\([^\n]+?\) as Record<string, string>/, JSON.stringify(assets))
  const js = ts.transpileModule(linked, { compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 } }).outputText
  const { default: ModelIcon } = await import(`data:text/javascript,${encodeURIComponent(js)}`)
  const render = props => renderToString(createSSRApp({ render: () => h(ModelIcon, props) }))
  const compact = await render({ modelId: 'gpt-image-2', upstream: 'https://untrusted.invalid/private.svg', size: 'small' })
  assert.match(compact, /class="model-icon model-icon-small" aria-hidden="true"/)
  assert.match(compact, /<img src="\/assets\/openai\.svg" alt(?:="")? width="14" height="14"/)
  assert.doesNotMatch(compact, /gpt-image-2|untrusted/)
  for (const [modelId, asset] of [['suno-add-instrumental', 'suno-official.png'], ['sd2.0-fast满血', 'dreamina-official.png'], ['sd2.0满血稳定版', 'dreamina-official.png'], ['happywan-pro', 'wan.png'], ['happywan-seconds', 'wan.png'], ['Muse Video 2.0', 'meta-color.svg']]) {
    const html = await render({ modelId })
    assert.ok(html.includes(`<img src="/assets/${asset}"`), `${modelId}: ${html}`)
  }
  assert.match(await render({ modelId: 'https://untrusted.invalid/id' }), /<img src="\/assets\/model-generic\.svg" alt(?:="")? width="19" height="19"/)
  assert.match(await render({ modelId: 'muse-2', fallback: 'video' }), /<img src="\/assets\/meta-color\.svg"/)
  assert.match(await render({ modelId: 'unknown-video-fixture', fallback: 'video' }), /<img src="\/assets\/model-video\.svg"/)
  assert.match(await render({ modelId: 'Muse Video 2.0', fallback: 'video' }), /<img src="\/assets\/meta-color\.svg"/)
})

test('overview charts and task drawers use model IDs rather than branded display copy for icon lookup', () => {
  const readModule = path => readFileSync(new URL(`../src/modules/${path}.vue`, import.meta.url), 'utf8')
  const overview = readModule('overview/index')
  const charts = readModule('overview/UsageCharts')
  assert.match(charts, /<ModelIcon v-if="slice\.model !== otherModel" :model-id="slice\.model" size="small" \/>/)
  assert.match(charts, /<ModelIcon :model-id="model\.model" size="small" \/>/)
  assert.match(overview, /<ModelIcon :model-id="record\.model_id \|\| record\.model" :upstream="record\.icon" \/>/)
  const adminTasks = readModule('admin-generations/index')
  assert.match(adminTasks, /<ModelIcon :model-id="record\.model \|\| record\.model_id" :upstream="record\.icon" \/>/)
  assert.match(adminTasks, /<a-drawer[^>]*>[^]*?<ModelIcon :model-id="inspectedTask\.model \|\| inspectedTask\.model_id \|\| ''" :upstream="inspectedTask\.icon" \/>/)
})
