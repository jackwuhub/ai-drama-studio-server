import assert from 'node:assert/strict'
import { test } from 'node:test'
import { ApiClient, ApiError } from '../src/api/client.ts'

function mockBrowser(t) {
  const locks = new Map()
  const marker = new Map()
  const legacy = new Map([['drama-studio:session:user:', '{"refreshToken":"legacy-secret"}']])
  t.mock.method(globalThis, 'fetch', async () => { throw new Error('Unexpected global fetch') })
  const savedNavigator = Object.getOwnPropertyDescriptor(globalThis, 'navigator')
  Object.defineProperty(globalThis, 'navigator', { configurable: true, value: { locks: {
    request(name, run) {
      const pending = (locks.get(name) || Promise.resolve()).then(run)
      locks.set(name, pending.catch(() => {}))
      return pending
    },
  } } })
  globalThis.window = {
    sessionStorage: { removeItem: key => legacy.delete(key) },
    localStorage: { getItem: key => marker.get(key) || null, setItem: (key, value) => marker.set(key, value), removeItem: key => marker.delete(key) },
  }
  t.after(() => {
    delete globalThis.window
    if (savedNavigator) Object.defineProperty(globalThis, 'navigator', savedNavigator)
    else delete globalThis.navigator
  })
  return { marker, legacy }
}

const browserClient = (domain, fetcher) => new ApiClient(domain, fetcher, '', undefined, false, true)
const json = (data, status = 200, headers = {}) => new Response(JSON.stringify(data), { status, headers })
const session = (access_token, browser_session = 'family', expires_in = 900) => json({ access_token, browser_session, expires_in })

test('fresh browser tabs restore from cookie under a same-role lock, once per active client', async t => {
  const { marker, legacy } = mockBrowser(t)
  const calls = []
  let rotating = false
  let count = 0
  const fetcher = async (path, init) => {
    calls.push({ path, init })
    if (path.endsWith('/refresh')) {
      assert.equal(init.credentials, 'same-origin')
      assert.equal(init.headers['X-Drama-Browser-Session'], '1')
      assert.equal(init.body, undefined)
      assert.equal(init.headers.Authorization, undefined)
      assert.equal(rotating, false, 'a rotating cookie must not be in flight twice')
      rotating = true
      await new Promise(resolve => setImmediate(resolve))
      rotating = false
      return session(`access-${++count}`)
    }
    assert.match(init.headers.Authorization, /^Bearer access-\d+$/)
    return json({ account: 'alice' })
  }
  const first = browserClient('user', fetcher)
  const second = browserClient('user', fetcher)
  const profiles = await Promise.all([first.me(), first.me(), second.me()])
  assert.deepEqual(profiles, Array(3).fill({ account: 'alice' }))
  assert.equal(count, 2)
  assert.equal(legacy.size, 0)
  assert.equal(marker.size, 0)
  assert.ok(calls.filter(call => call.path.endsWith('/refresh')).every(call => call.path === '/api/v1/auth/browser/refresh'))
})

test('refresh retries only middleware rejection and preserves the mutation idempotency key', async t => {
  mockBrowser(t)
  const calls = []
  const replies = [session('first'), json({}, 401, { 'X-Drama-Session-Rejected': '1' }), session('second'), json({ id: 'second' }), json({ error: { message: '密码错误' } }, 401)]
  const client = browserClient('admin', async (path, init) => {
    calls.push({ path, init })
    assert.ok(replies.length)
    return replies.shift()
  })
  await client.login('admin', 'password')
  await client.rename('second')
  await assert.rejects(client.changePassword('bad current password', 'new password'), /密码错误/)
  assert.equal(client.hasSession(), true)
  assert.deepEqual(calls.map(c => c.path), ['/api/v1/admin/auth/browser/login', '/api/v1/admin/me', '/api/v1/admin/auth/browser/refresh', '/api/v1/admin/me', '/api/v1/admin/me/change-password'])
  assert.equal(calls[1].init.headers['Idempotency-Key'], calls[3].init.headers['Idempotency-Key'])
  assert.equal(calls[2].init.headers['X-Drama-Session-Id'], 'family')
  assert.equal(calls[3].init.headers.Authorization, 'Bearer second')
})

test('browser logout races neither refresh nor reload; uncertain refresh is not replayed', async t => {
  const { marker } = mockBrowser(t)
  const calls = []
  const fetcher = async (path, init) => {
    calls.push({ path, init })
    if (path.endsWith('/login')) return session('access', 'family', 1)
    if (path.endsWith('/refresh')) throw new Error('request outcome unknown')
    assert.ok(path.endsWith('/logout'))
    assert.equal(init.headers['X-Drama-Session-Id'], 'family')
    assert.equal(init.headers.Authorization, undefined)
    return new Response(null, { status: 204 })
  }
  const client = browserClient('user', fetcher)
  await client.login('alice', 'password')
  await assert.rejects(client.maintainBrowserSession(), err => err instanceof ApiError && err.status === 401)
  assert.equal(client.hasSession(), false)
  assert.deepEqual([...marker.values()], ['family'])
  await assert.rejects(browserClient('user', fetcher).me(), err => err instanceof ApiError && err.status === 401)
  assert.equal(marker.size, 0)
  assert.deepEqual(calls.map(c => c.path), ['/api/v1/auth/browser/login', '/api/v1/auth/browser/refresh', '/api/v1/auth/browser/logout'])
})
