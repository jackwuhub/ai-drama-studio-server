import assert from 'node:assert/strict'
import test from 'node:test'
import { init } from 'echarts'
import { planChartUpdate } from '../src/components/chart-update.ts'
import { aiPressureChart, businessQueueChart } from '../src/modules/admin-overview/charts.ts'

const queue = value => ({
  animation: true, xAxis: { type: 'value' }, yAxis: { type: 'category', data: ['处理中'] },
  series: [{ id: 'queue', type: 'bar', data: [value], tooltip: { valueFormatter: () => `${value} 项` } }],
})

test('updates retain matched ECharts series and animate only changed data when allowed', () => {
  const first = planChartUpdate(queue(0), undefined, true)
  assert.equal(first.animation, false)
  assert.deepEqual(first.merge, { notMerge: true })
  const changed = planChartUpdate(queue(5), first.current, true)
  assert.equal(changed.animation, true)
  assert.deepEqual(changed.merge, { replaceMerge: ['series'] })
  assert.equal(planChartUpdate(queue(5), changed.current, true).animation, false)
  assert.equal(planChartUpdate(queue(5), first.current, false).animation, false)
  assert.equal(planChartUpdate({ ...queue(5), animation: false }, first.current, true).animation, false)
  const pie = planChartUpdate({ series: [{ id: 'rank', type: 'pie', data: [2] }] }, changed.current, true)
  assert.equal(pie.animation, false)
  assert.deepEqual(pie.merge, { notMerge: true })
})

test('ECharts removes vanished series and clears the idle queue axis limit on merge', () => {
  const chart = init(null, null, { renderer: 'svg', ssr: true, width: 480, height: 220 })
  let previous
  function update(option) {
    const { current, animation, merge } = planChartUpdate(option, previous, true)
    chart.setOption({ ...option, animation }, merge)
    previous = current
  }
  try {
    update(businessQueueChart({ flow_running: 0 }))
    assert.equal(chart.getOption().xAxis[0].max, 1)
    update(businessQueueChart({ flow_running: 8 }))
    assert.equal(chart.getOption().xAxis[0].max, null)

    const now = '2026-12-22T02:50:00Z'
    const sample = { trend: [{ time: now, requests: 4 }] }
    update(aiPressureChart({ sampled_at: now, downstream: sample, upstream: sample }))
    assert.equal(chart.getOption().series.filter(Boolean).length, 2)
    update(aiPressureChart({ sampled_at: now, downstream: sample }))
    assert.equal(chart.getOption().series.filter(Boolean).length, 1)
    assert.match(chart.renderToSVGString(), /<svg/)
  } finally {
    chart.dispose()
  }
})
