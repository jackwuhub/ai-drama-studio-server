import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import ts from 'typescript'
import { ApiClient, ApiError } from '../src/api/client.ts'

test('operator Skill records use an authenticated read-only offset and stage request', async () => {
  const page = {
    items: [{
      job_id: 'job-1', stage: 'storyboard', option_ids: ['story.wuxia'], recognition: { combat_hint: true },
      manuals: [{ path: 'h3/h3-storyboard/SKILL.md', source: 'builtin', revision: 3 }],
      created_at: '2026-12-18T00:00:00Z',
    }],
    has_more: true,
  }
  const requests = []
  const client = new ApiClient('admin', async (url, { method, headers, body }) => {
    requests.push({ url, method, authorization: headers.Authorization, body })
    return Response.json(page)
  })
  await assert.rejects(client.skillRuns(), error => error instanceof ApiError && error.status === 401)
  client.setToken('operator-session')
  assert.deepEqual(await client.skillRuns(), page)
  assert.deepEqual(await client.skillRuns(20, 'storyboard'), page)
  assert.deepEqual(requests, [
    { url: '/api/v1/admin/skill-runs?limit=20&offset=0', method: 'GET', authorization: 'Bearer operator-session', body: undefined },
    { url: '/api/v1/admin/skill-runs?limit=20&offset=20&stage=storyboard', method: 'GET', authorization: 'Bearer operator-session', body: undefined },
  ])
})

test('mock Skill records apply pagination after stage filtering and return only record metadata', async () => {
  const source = readFileSync(new URL('../src/api/mock.ts', import.meta.url), 'utf8')
  const js = ts.transpileModule(source, { compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 } }).outputText
  const linked = js.replace(/from ['"]\.\/(client|types|mock-activation-export|mock-usage)(?:\.ts)?['"]/g, (_, name) => `from ${JSON.stringify(new URL(`../src/api/${name}.ts`, import.meta.url).href)}`)
  const { createMockApi } = await import(`data:text/javascript,${encodeURIComponent(linked)}`)
  const api = createMockApi('admin')
  await assert.rejects(api.skillRuns(), { status: 401 })
  api.setToken('operator-session')
  const first = await api.skillRuns()
  const last = await api.skillRuns(20)
  assert.equal(first.items.length, 20)
  assert.equal(first.has_more, true)
  assert.equal(last.has_more, false)
  assert.ok(last.items.length > 0)
  assert.ok(last.items.every(row => !first.items.some(item => item.job_id === row.job_id)))
  const filtered = await api.skillRuns(0, 'asset_prompt')
  const expected = [...first.items, ...last.items].filter(row => row.stage === 'asset_prompt')
  assert.ok(expected.length > 0)
  assert.deepEqual(filtered, { items: expected, has_more: false })
  assert.deepEqual(await api.skillRuns(20, 'asset_prompt'), { items: [], has_more: false })
  assert.deepEqual(Object.keys(filtered.items[0]).sort(), ['asset_kind', 'created_at', 'job_id', 'manuals', 'option_ids', 'recognition', 'stage'])
  assert.deepEqual(Object.keys(filtered.items[0].manuals[0]).sort(), ['path', 'revision', 'source'])
  const userApi = createMockApi('user')
  userApi.setToken('user-session')
  await assert.rejects(userApi.skillRuns(), { status: 401 })
})
