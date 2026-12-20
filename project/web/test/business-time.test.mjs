import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { test } from 'node:test'
import { businessFilterISO, formatBusinessTime, parseBusinessWallTime } from '../src/shared/business-time.ts'

test('UTC+8 display and picker input agree across browser timezones, including a DST gap', () => {
  const module = new URL('../src/shared/business-time.ts', import.meta.url).href
  const program = `import { businessFilterISO, formatBusinessTime } from ${JSON.stringify(module)};
    process.stdout.write(JSON.stringify([
      formatBusinessTime('2026-12-31T16:00:00Z'),
      businessFilterISO('2027-01-01T00:00'),
      businessFilterISO('2026-03-08T02:30:00'),
    ]));`
  for (const TZ of ['UTC', 'Asia/Shanghai', 'America/New_York']) {
    const result = spawnSync(process.execPath, ['--input-type=module', '-e', program], { env: { ...process.env, TZ }, encoding: 'utf8' })
    assert.equal(result.status, 0, result.stderr)
    assert.deepEqual(JSON.parse(result.stdout), ['2027-01-01 00:00:00', '2026-12-31T16:00:00.000Z', '2026-03-07T18:30:00.000Z'], TZ)
  }
})

test('explicit RFC3339 offsets are not added twice and invalid picker dates are rejected', () => {
  assert.equal(formatBusinessTime('2027-01-01T00:00:01.123456+08:00'), '2027-01-01 00:00:01')
  assert.equal(businessFilterISO('2027-01-01T00:00:01+08:00'), '2026-12-31T16:00:01.000Z')
  assert.equal(formatBusinessTime(null), '—')
  assert.equal(formatBusinessTime('not a timestamp'), '—')
  for (const value of ['2026-02-29T12:00', '2026-03-01T24:00', '2026-02-01', '2026-01-02T12:60']) {
    assert.ok(Number.isNaN(parseBusinessWallTime(value)), value)
    assert.throws(() => businessFilterISO(value), /日期时间无效/)
  }
})
