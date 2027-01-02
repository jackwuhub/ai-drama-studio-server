// Run against a local built website with Playwright and Chrome installed.
const assert = require('node:assert/strict')
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || 'playwright')

;(async () => {
  const browser = await chromium.launch(process.env.CHROME_PATH ? { executablePath: process.env.CHROME_PATH } : {})
  try {
    for (const width of [390, 1280]) {
      const page = await browser.newPage({ viewport: { width, height: 850 } })
      await page.addInitScript(() => {
        Object.defineProperty(navigator, 'userAgentData', { value: {
          platform: 'Windows', getHighEntropyValues: async () => ({ architecture: 'arm', bitness: '64' })
        } })
      })
      await page.route('**/api/v1/public/client-releases', route => route.fulfill({ json: { items: [
        { id: 'arm', architecture: 'arm64', version: '1.0.1', notes: 'ARM 更新', size_bytes: 1048576, sha256: 'b'.repeat(64), published_at: '2026-12-25T20:00:00Z', download_url: 'https://static.yuchuangworks.com/api/v1/public/client-releases/arm/download' },
        { id: 'x64', architecture: 'amd64', version: '1.0.0', notes: 'x64 更新', size_bytes: 1048576, sha256: 'a'.repeat(64) }
      ] } }))
      await page.goto((process.env.WEBSITE_URL || 'http://127.0.0.1:4173') + '/downloads.html')
      await page.getByText('推荐下载', { exact: true }).waitFor()
      assert.equal(await page.locator('.download-card').count(), 2)
      assert.match(await page.locator('.download-card h3').first().innerText(), /x64/)
      const notes = page.locator('.release-notes')
      assert.equal(await notes.first().getAttribute('open'), null)
      await notes.first().locator('summary').click()
      assert.equal(await notes.first().locator('p').innerText(), 'x64 更新')
      assert.equal(await notes.last().getAttribute('open'), null)
      await notes.last().locator('summary').click()
      assert.equal(await notes.last().locator('p').innerText(), 'ARM 更新')
      assert.equal(await page.locator('.download-card').filter({ hasText: '推荐下载' }).locator('a').getAttribute('href'), 'https://static.yuchuangworks.com/api/v1/public/client-releases/arm/download')
      assert.equal(await page.locator('time').first().getAttribute('datetime'), '2026-12-25T20:00:00Z')
      assert.match(await page.locator('time').first().innerText(), /2026.*12.*26/)
      assert.match(await page.locator('.architecture-guide').innerText(), /Intel.*AMD/s)
      assert.equal(await page.locator('link[rel=icon]').count(), 1)
      assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true)
      await page.close()
    }
    const page = await browser.newPage()
    await page.addInitScript(() => Object.defineProperty(navigator, 'userAgentData', { value: undefined }))
    await page.route('**/api/v1/public/client-releases', route => route.fulfill({ json: { items: [
      { id: 'x64', architecture: 'amd64', version: '1.0.0', size_bytes: 1024, sha256: 'a'.repeat(64) }
    ] } }))
    await page.goto((process.env.WEBSITE_URL || 'http://127.0.0.1:4173') + '/downloads.html')
    await page.getByText('下载 x64（AMD64）').waitFor()
    assert.equal(await page.locator('.download-badge').count(), 0)
    assert.equal(await page.locator('[data-recommendation]').count(), 0)
    await page.close()
    console.log('Download page checks passed at 390 and 1280 px')
  } finally { await browser.close() }
})().catch(error => { console.error(error); process.exitCode = 1 })
