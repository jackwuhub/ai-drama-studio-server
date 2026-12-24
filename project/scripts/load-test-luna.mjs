// Node.js 24. No network unless --execute is supplied.
import { randomUUID } from 'node:crypto'
import { pathToFileURL } from 'node:url'
import { setTimeout as sleep } from 'node:timers/promises'

const origin = 'https://api.yuchuangworks.com'
const model = 'gpt-6-luna'
const requests = 1000
const sendWindowMs = 3000
const batchIntervalMs = 100
const timeoutMs = 45000
const payload = JSON.stringify({ model, stream: true, messages: [{ role: 'user', content: '你好' }] })
const plan = { origin, model, requests, sendWindowMs, batchIntervalMs, timeoutMs, stream: true, message: '你好' }

async function checkAccess(send, headers) {
  const get = async path => {
    const response = await send(origin + path, { headers, redirect: 'error', signal: AbortSignal.timeout(8000) })
    if (!response.ok) {
      await response.body?.cancel()
      throw new Error(`模型预检失败：${path} 返回 HTTP ${response.status}`)
    }
    return response.json()
  }
  const catalog = await get('/v1/models')
  if (!catalog.data?.some(item => item.id === model)) throw new Error(`当前 Key 可见的模型目录未列出 ${model}，未发送生成请求`)
  const detail = await get(`/v1/models/${model}`)
  if (!detail.api?.some(item => item.endpoint === '/v1/chat/completions' && item.streaming === true)) {
    throw new Error(`${model} 未声明支持 Chat SSE，未发送生成请求`)
  }
}

async function consumeStream(body, onText) {
  let buffer = '', done = false, event = '', data = []
  for await (const chunk of body.pipeThrough(new TextDecoderStream())) {
    buffer += chunk
    for (let end; (end = buffer.indexOf('\n')) >= 0;) {
      const line = buffer.slice(0, end).replace(/\r$/, '')
      buffer = buffer.slice(end + 1)
      if (line.startsWith('data:')) data.push(line.slice(5).replace(/^ /, ''))
      else if (line.startsWith('event:')) event = line.slice(6).trim()
      else if (line === '') {
        if (event === 'error') return 'stream_error'
        if (data.length) {
          if (done) return 'incomplete_stream'
          const value = data.join('\n')
          if (value === '[DONE]') done = true
          else {
            let json
            try { json = JSON.parse(value) } catch { return 'invalid_stream' }
            if (json?.error) return 'stream_error'
            const text = json?.choices?.[0]?.delta?.content
            if (typeof text === 'string' && text.length > 0) onText()
          }
        }
        data = []
        event = ''
      }
    }
  }
  return done && !buffer && !data.length && !event ? 'complete' : 'incomplete_stream'
}

export async function run({ key, send = fetch, clock = () => performance.now(), wait = sleep }) {
  const headers = { Authorization: `Bearer ${key}` }
  await checkAccess(send, headers)
  const beganAt = new Date().toISOString()
  const start = clock()
  const jobs = []
  let lastLaunchMs = 0
  const batchCount = sendWindowMs / batchIntervalMs
  for (let b = 0; b < batchCount; b++) {
    const delay = b * batchIntervalMs - (clock() - start)
    if (delay > 0) await wait(delay)
    const size = Math.floor((b + 1) * requests / batchCount) - Math.floor(b * requests / batchCount)
    for (let i = 0; i < size; i++) {
      const launched = clock()
      if (launched - start >= sendWindowMs) break // Never catch up after the send window closes.
      lastLaunchMs = launched - start
      jobs.push((async () => {
        const signal = AbortSignal.timeout(timeoutMs)
        const row = { status: null, code: null, retryAfter: null, firstTextMs: null, outcome: 'transport_error', totalMs: null }
        try {
          const response = await send(`${origin}/v1/chat/completions`, {
            method: 'POST', redirect: 'error', signal, body: payload,
            headers: { ...headers, Accept: 'text/event-stream', 'Content-Type': 'application/json', 'Idempotency-Key': randomUUID() },
          })
          row.status = response.status
          if (!response.ok) {
            row.outcome = 'http_error'
            if (response.status === 429 && response.headers.has('retry-after')) row.retryAfter = true
            try {
              const problem = await response.json()
              const code = problem?.error?.code ?? problem?.code
              if (typeof code === 'string' && /^[a-z0-9_-]{1,80}$/i.test(code)) row.code = code
            } catch { /* HTTP status already captured. */ }
          } else if (!response.body || !/^text\/event-stream(?:\s*;|$)/i.test(response.headers.get('content-type') ?? '')) {
            row.outcome = 'invalid_stream'
            await response.body?.cancel()
          } else {
            row.outcome = 'incomplete_stream'
            row.outcome = await consumeStream(response.body, () => { row.firstTextMs ??= clock() - launched })
            if (row.outcome === 'complete' && row.firstTextMs === null) row.outcome = 'no_text'
          }
        } catch { /* Keep the observed status and stream stage. */ }
        if (signal.aborted) row.outcome = row.status === null ? 'timeout_before_headers' : 'timeout_after_headers'
        row.totalMs = clock() - launched
        return row
      })())
    }
  }
  const rows = await Promise.all(jobs)
  const tally = values => Object.fromEntries([...new Set(values)].map(value => [value, values.filter(item => item === value).length]))
  const stats = values => {
    const sorted = values.filter(value => value !== null).sort((a, b) => a - b)
    return sorted.length ? Object.fromEntries([50, 95, 99].map(p => [`p${p}`, Math.round(sorted[Math.ceil(sorted.length * p / 100) - 1])])) : null
  }
  return {
    ...plan, beganAt, started: rows.length, notStarted: requests - rows.length, lastLaunchMs: Math.round(lastLaunchMs),
    elapsedMs: Math.round(clock() - start), outcomes: tally(rows.map(row => row.outcome)),
    statuses: tally(rows.map(row => row.status ?? 'no_headers')), codes: tally(rows.map(row => row.code).filter(Boolean)),
    http429WithRetryAfter: rows.filter(row => row.retryAfter).length,
    firstTextMs: stats(rows.map(row => row.firstTextMs)),
    completeMs: stats(rows.filter(row => row.outcome === 'complete').map(row => row.totalMs)),
  }
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const args = process.argv.slice(2)
  try {
    if (!args.length || (args.length === 1 && args[0] === '--dry-run')) {
      console.log(JSON.stringify({ ...plan, dryRun: true, networkRequests: 0 }, null, 2))
    } else if (args.length === 1 && args[0] === '--execute') {
      const key = process.env.PLATFORM_API_KEY?.trim()
      if (!key) throw new Error('请先配置 PLATFORM_API_KEY')
      const report = await run({ key })
      console.log(JSON.stringify(report, null, 2))
      if (report.outcomes.complete !== requests) process.exitCode = 1
    } else throw new Error('用法：node project/scripts/load-test-luna.mjs [--dry-run | --execute]')
  } catch (err) {
    console.error(err.message)
    process.exitCode = 2
  }
}
