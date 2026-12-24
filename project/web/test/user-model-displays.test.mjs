import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'

const readModule = (path) => readFileSync(new URL(`../src/modules/${path}.vue`, import.meta.url), 'utf8')

test('task type choices omit text while wallet consumption still offers it', () => {
  const tasks = readModule('user-generations/index')
  const select = tasks.match(/<a-select\b[^>]*id="generation-type-filter"[^>]*>(.*?)<\/a-select>/s)?.[1]
  assert.ok(select)
  assert.deepEqual([...select.matchAll(/<a-select-option value="([^"]*)">/g)].map(match => match[1]), ['', 'image', 'video'])
  assert.match(readModule('wallet/index'), /<a-select-option value="text">文本<\/a-select-option>/)
})

test('wallet uses one consumption row layout for text, image and video', () => {
  const wallet = readModule('wallet/index')
  assert.match(wallet, /title="请求方式"[\s\S]*requestMode\(record\)/)
  assert.match(wallet, /title="用量"[\s\S]*usageSummary\(record\)/)
  assert.match(wallet, /\{\{ charge\(record\) \}\}/)
  assert.doesNotMatch(wallet, /文本用量详情|用量详情|openTextDetail|GenerationParameters/)
})

test('user task, wallet and Key model labels prepend the shared icon', () => {
  const tasks = readModule('user-generations/index')
  assert.match(tasks, /<ModelIcon :model-id="record\.model_id \|\| record\.model" :upstream="record\.icon" \/><span class="task-cell-ellipsis"[^>]+>\{\{ state\.publicText\(record\.model, 120\) \}\}/)
  assert.ok(tasks.includes('<ModelIcon :model-id="state.selectedGeneration.model_id || state.selectedGeneration.model" :upstream="state.selectedGeneration.icon" />{{ state.publicText(state.selectedGeneration.model, 120) }}'))
  assert.match(readModule('wallet/index'), /<ModelIcon v-if="record\.model \|\| record\.icon" :model-id="record\.model" :upstream="record\.icon" \/>\{\{ record\.model \|\| '未命名模型' \}\}/)
  assert.match(readModule('api-keys/KeyModelInfo'), /<ModelIcon [^>]+:upstream="model\.icon" \/>\{\{ keyModelName\(model\) \}\}/)
  const keys = readModule('api-keys/index')
  assert.match(keys, /<KeyModels\s/)
  assert.match(keys, /<KeyModelPicker\s/)
  const detail = readModule('api-keys/KeyModels')
  assert.match(detail, /<KeyModelPicker\s/)
  assert.match(detail, /<KeyModelInfo\s/)
  assert.match(readModule('api-keys/KeyModelPicker'), /<KeyModelInfo :model="model" \/>/)
  assert.match(keys, /<ModelIcon v-if="record\.public_model_id" :model-id="record\.public_model_id" [^>]*\/>\{\{ usageModelName\(record\.public_model_id\) \}\}/)
  assert.doesNotMatch(keys, /本人任务摘要|state\.keyJobs/)
})

test('public catalog keeps its model icon without a per-card listing badge', () => {
  const catalog = readModule('public-models/index')
  assert.match(readModule('public-models/PublicModelCard'), /<ModelIcon :model-id="model\.id" :upstream="model\.icon" \/>[\s\S]*?<h3>\{\{ name \}\}<\/h3>/)
  assert.match(catalog, /<h2><ModelIcon :model-id="selectedModel\.id" :upstream="selectedModel\.icon" \/>\{\{ modelName\(selectedModel\) \}\}<\/h2>/)
  assert.doesNotMatch(catalog, /listed-badge|>已上架</)
})

test('public model cards and detail show the platform reference sale price from the catalog', () => {
  const catalog = readModule('public-models/index')
  assert.match(readModule('public-models/PublicModelCard'), /<ModelPrice :price="model\.price"[^>]*\/>/)
  assert.match(catalog, /<ModelPrice :price="selectedModel\.price" \/>/)
  const price = readModule('public-models/ModelPrice')
  assert.match(price, /props\.price\?\.provisional === true \|\| hasStartingPrice\(props\.price\) \? '起步参考价' : '平台参考售价'/)
  assert.match(price, /:aria-label="title"[\s\S]*<strong>\{\{ title \}\}<\/strong>/)
})

test('public model card pricing fills spare height rather than leaving a gap above it', () => {
  const card = readModule('public-models/PublicModelCard')
  assert.match(card, /\.catalog-card :deep\(\.price-panel\)\s*\{\s*flex:\s*1 0 auto;\s*\}/)
})
