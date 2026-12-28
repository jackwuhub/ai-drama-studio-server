import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { ApiClient } from '../src/api/client.ts'

test('operator task ID search sends the exact ID with other filters', async () => {
  let requested
  const api = new ApiClient('admin', async url => {
    requested = new URL(url, 'http://localhost')
    return Response.json({ items: [], status_counts: {} })
  }, '', undefined, false)
  api.setToken('test')
  const id = '00000000-0000-4000-8000-000000000123'
  await api.adminGenerations({ task_id: id, username: 'example' })
  assert.equal(requested.searchParams.get('task_id'), id)
  assert.equal(requested.searchParams.get('username'), 'example')
  const page = readFileSync(new URL('../src/modules/admin-generations/index.vue', import.meta.url), 'utf8')
  assert.match(page, /label="任务 ID"><a-input v-model:value="state\.adminGenerationFilters\.task_id"/)
})
