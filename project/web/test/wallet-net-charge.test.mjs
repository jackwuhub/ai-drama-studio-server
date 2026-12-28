import assert from 'node:assert/strict'
import { test } from 'node:test'
import { createRenderer, nextTick } from 'vue'
import { loadWorkspace } from './fixtures/load-workspace.mjs'

test('wallet refreshes posted net amounts after reconciliation without replacing loaded pages', async () => {
  const useWorkspace = await loadWorkspace()
  const oldWindow = globalThis.window
  const oldDocument = globalThis.document
  let tick
  globalThis.window = {
    location: { hash: '' }, addEventListener() {}, removeEventListener() {},
    setInterval(callback, delay) { if (delay === 5000) tick = callback; return 1 },
    clearInterval() {}, setTimeout, clearTimeout,
  }
  globalThis.document = { visibilityState: 'visible', addEventListener() {}, removeEventListener() {} }
  const renderer = createRenderer({ createComment: () => ({}), insert() {}, remove() {} })
  let state
  const app = renderer.createApp({ setup() {
    state = useWorkspace('user')
    state.api.me = async () => ({ id: 'owner' })
    return () => null
  } })
  try {
    app.mount({})
    await nextTick()
    await new Promise(resolve => setImmediate(resolve))
    state.profile.value = { id: 'owner' }
    state.currentTab.value = '积分钱包'
    state.consumptionItems.value = [
      { job_id: 'one', settlement_status: 'awaiting_bill', net_charged_points: '0.289952' },
      { job_id: 'older', settlement_status: 'settled', net_charged_points: '1' },
    ]
    state.consumptionCursor.value = 'next'
    let calls = 0
    state.api.consumption = async () => {
      calls++
      return { items: [{ job_id: 'one', settlement_status: 'settled', net_charged_points: '0.000907' }], next_cursor: 'new' }
    }
    tick()
    await new Promise(resolve => setImmediate(resolve))
    assert.equal(calls, 1)
    assert.equal(state.consumptionItems.value[0].net_charged_points, '0.000907')
    assert.equal(state.consumptionItems.value[1].job_id, 'older')
    assert.equal(state.consumptionCursor.value, 'next')
    tick()
    await new Promise(resolve => setImmediate(resolve))
    assert.equal(calls, 1)
  } finally {
    app.unmount()
    globalThis.window = oldWindow
    globalThis.document = oldDocument
  }
})
