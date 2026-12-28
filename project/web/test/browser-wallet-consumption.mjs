// Set PLAYWRIGHT_MODULE and CHROME_BIN to run with an installed Chromium.
import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
import { fileURLToPath } from 'node:url'
import { createServer } from 'vite'
import vue from '@vitejs/plugin-vue'

const { chromium } = createRequire(import.meta.url)(process.env.PLAYWRIGHT_MODULE ?? 'playwright')
const root = fileURLToPath(new URL('..', import.meta.url))
const fixture = `
  import { createApp, h } from 'vue'
  import Antd, { ConfigProvider, theme } from 'ant-design-vue'
  import 'ant-design-vue/dist/reset.css'
  import '/src/styles/app.css'
  import '/src/styles/liquid-glass.css'
  import Page from '/src/modules/wallet/index.vue'
  const dark = new URL(location.href).searchParams.get('theme') === 'dark'
  document.documentElement.setAttribute('data-workspace-glass', '')
  document.documentElement.setAttribute('data-theme', dark ? 'dark' : 'light')
  const state = { busy: false, consumption: {}, consumptionItems: [
    { job_id: 'job-1', model: '公开模型', type: 'text', key_alias: '测试密钥', stream: false,
      input_tokens: 1200, output_tokens: 32, cache_read: 100, task_seconds: 2.5,
      actual_charged_points: '0.000006', net_charged_points: '0.000006', refunded_points: '0', status: 'succeeded', settlement_status: 'settled',
      called_at: '2026-12-24T10:00:00Z', billing_unit: 'token',
      billing_details: { mode: '动态计费', matched_tier: '标准档', usage: [{ label: '输入 Token', value: '1200' }],
        tiers: [{ label: '标准档', matched: true, rates: [{ label: '输入', points: '0.22', unit: '百万 Token' }] },
          { label: '长上下文档', matched: false, rates: [{ label: '输入', points: '0.44', unit: '百万 Token' }] }] } },
    { job_id: 'job-2', model: '图片模型', type: 'image_generation', request_mode: '同步', media_parameters: { size: '1024x1536', aspect_ratio: '2:3' },
      actual_charged_points: null, refunded_points: '0', status: 'running', called_at: '2026-12-24T10:00:00Z' },
    { job_id: 'job-3', model: '视频模型', type: 'video_generation', request_mode: '异步', media_parameters: { seconds: 4, resolution: '480p', aspect_ratio: '16:9' },
      actual_charged_points: null, net_charged_points: '0.000907', refunded_points: '0.289045', status: 'succeeded', settlement_status: 'pending', called_at: '2026-12-24T10:00:00Z' },
    { job_id: 'job-4', model: '历史图片', type: 'image_generation',
      actual_charged_points: null, refunded_points: '0', status: 'running', called_at: '2026-12-24T10:00:00Z' }
  ], formatTime: () => '2026-12-24 18:00:00', formatPoints: value => value ?? '—' }
  createApp({ render: () => h(ConfigProvider, { componentSize: 'small',
    theme: { algorithm: dark ? theme.darkAlgorithm : theme.defaultAlgorithm } }, () => h(Page, { state })) })
    .use(Antd).mount('#app')`
const html = '<!doctype html><html lang="zh-CN"><meta name="viewport" content="width=device-width,initial-scale=1"><main id="app"></main><script type="module" src="/wallet-fixture.js"></script></html>'
let server, browser
try {
  server = await createServer({ root, configFile: false, envFile: false, logLevel: 'error', plugins: [vue(), {
    name: 'wallet-fixture', configureServer(server) {
      server.middlewares.use((req, res, next) => {
        if (req.url?.split('?')[0] !== '/wallet-test') return next()
        res.setHeader('Content-Type', 'text/html; charset=utf-8')
        res.end(html)
      })
    }, resolveId(id) { if (id === '/wallet-fixture.js') return id }, load(id) { if (id === '/wallet-fixture.js') return fixture },
  }], server: { host: '127.0.0.1', port: 0, hmr: false } })
  await server.listen()
  const origin = `http://127.0.0.1:${server.httpServer.address().port}`
  browser = await chromium.launch({ executablePath: process.env.CHROME_BIN })
  for (const width of [1280, 390]) {
    const page = await browser.newPage({ viewport: { width, height: 800 }, reducedMotion: 'reduce' })
    for (const appearance of ['light', 'dark']) {
      await page.goto(`${origin}/wallet-test?theme=${appearance}`)
      await page.getByRole('columnheader', { name: '令牌' }).waitFor()
      await page.getByRole('columnheader', { name: '任务状态' }).waitFor()
      await page.getByRole('row').filter({ hasText: '公开模型' }).getByText('已完成', { exact: true }).waitFor()
      await page.getByRole('row').filter({ hasText: '图片模型' }).getByText('处理中', { exact: true }).waitFor()
      await page.getByRole('columnheader', { name: '请求方式' }).waitFor()
      await page.getByText('1024 × 1536 · 2:3', { exact: true }).waitFor()
      await page.getByText('480p · 16:9 · 4 秒', { exact: true }).waitFor()
      await page.getByText('0.000907', { exact: true }).waitFor()
      await page.getByRole('button', { name: '查看积分消耗详情' }).first().click()
      const drawer = page.locator('.ant-drawer-content')
      await drawer.getByText('job-1', { exact: true }).waitFor()
      await drawer.getByText('0.000006', { exact: true }).waitFor()
      await drawer.getByText('已命中', { exact: true }).waitFor()
      await drawer.getByText('0.22 积分 / 百万 Token', { exact: true }).waitFor()
      assert.ok((await drawer.getByText('1200', { exact: true }).count()) > 0)
      await page.keyboard.press('Escape')
      await drawer.waitFor({ state: 'hidden' })
      await page.getByRole('button', { name: '查看积分消耗详情' }).nth(1).click()
      await drawer.getByText('job-2', { exact: true }).waitFor()
      await drawer.getByText('生成参数', { exact: true }).waitFor()
      await drawer.getByText('1024 × 1536', { exact: true }).waitFor()
      assert.equal(await drawer.getByText('命中阶梯', { exact: true }).count(), 0)
      assert.equal(await drawer.getByText('平台积分费率', { exact: true }).count(), 0)
      await page.keyboard.press('Escape')
      await drawer.waitFor({ state: 'hidden' })
      await page.getByRole('button', { name: '查看积分消耗详情' }).last().click()
      await drawer.getByText('job-4', { exact: true }).waitFor()
      assert.equal(await drawer.getByText('生成参数', { exact: true }).count(), 0)
      assert.equal(await drawer.getByText('未记录', { exact: true }).count(), 0)
      await page.keyboard.press('Escape')
      await drawer.waitFor({ state: 'hidden' })
    }
    await page.close()
  }
  console.log('Wallet consumption table and drawer passed at 1280/390, light/dark')
} finally {
  await browser?.close()
  await server?.close()
}
