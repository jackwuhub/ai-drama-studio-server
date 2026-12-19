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
  assert.match(wallet, /\{\{ taskTypes\[record\.type\] \?\? record\.type \}\}/)
  assert.match(wallet, /\{\{ formatActualCharge\(record\) \}\}/)
  assert.doesNotMatch(wallet, /文本用量详情|用量详情|openTextDetail|GenerationParameters/)
})

test('user task, wallet and Key model labels prepend the shared icon', () => {
  const tasks = readModule('user-generations/index')
  assert.match(tasks, /<ModelIcon :model-id="record\.model_id \|\| record\.model" :upstream="record\.icon" \/><span class="task-cell-ellipsis"[^>]+>\{\{ state\.publicText\(record\.model, 120\) \}\}/)
  assert.ok(tasks.includes('<ModelIcon :model-id="state.selectedGeneration.model_id || state.selectedGeneration.model" :upstream="state.selectedGeneration.icon" />{{ state.publicText(state.selectedGeneration.model, 120) }}'))
  assert.match(readModule('wallet/index'), /<ModelIcon :model-id="record\.model" :upstream="record\.icon" \/>\{\{ record\.model \}\}/)
  assert.match(readModule('api-keys/KeyModelInfo'), /<ModelIcon [^>]+:upstream="model\.icon" \/>\{\{ keyModelName\(model\) \}\}/)
  const keys = readModule('api-keys/index')
  assert.match(keys, /<KeyModels\s/)
  assert.match(keys, /<KeyModelPicker\s/)
  const detail = readModule('api-keys/KeyModels')
  assert.match(detail, /<KeyModelPicker\s/)
  assert.match(detail, /<KeyModelInfo\s/)
  assert.match(readModule('api-keys/KeyModelPicker'), /<KeyModelInfo :model="model" \/>/)
  assert.equal([...keys.matchAll(/<ModelIcon :model-id="record\.public_model_id" [^>]*\/>\{\{ record\.public_model_id \}\}/g)].length, 2)
})

test('public catalog keeps its model icon without a per-card listing badge', () => {
  const catalog = readModule('public-models/index')
  assert.match(catalog, /<ModelIcon :model-id="model\.id" :upstream="model\.icon" \/>[\s\S]*?<h3>\{\{ modelName\(model\) \}\}<\/h3>/)
  assert.match(catalog, /<h2><ModelIcon :model-id="selectedModel\.id" :upstream="selectedModel\.icon" \/>\{\{ modelName\(selectedModel\) \}\}<\/h2>/)
  assert.doesNotMatch(catalog, /listed-badge|>已上架</)
})
