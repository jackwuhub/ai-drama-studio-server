// Run against a built local website with Playwright WebKit and Chromium installed.
const assert = require('node:assert/strict')
const { webkit, chromium } = require(process.env.PLAYWRIGHT_MODULE || 'playwright')

async function compare(page, selector, polygon) {
  const shown = await page.screenshot()
  await page.locator(selector).evaluate(el => { el.style.visibility = 'hidden' })
  const hidden = await page.screenshot()
  await page.locator(selector).evaluate(el => { el.style.removeProperty('visibility') })
  return page.evaluate(async ({ shown, hidden, polygon }) => {
    async function pixels(data) {
      const image = new Image()
      image.src = 'data:image/png;base64,' + data
      await image.decode()
      const canvas = document.createElement('canvas')
      canvas.width = image.width; canvas.height = image.height
      const ctx = canvas.getContext('2d')
      ctx.drawImage(image, 0, 0)
      return ctx.getImageData(0, 0, canvas.width, canvas.height).data
    }
    const a = await pixels(shown), b = await pixels(hidden)
    let inside = 0, outside = 0
    for (let y = 0; y < innerHeight; y += 3) for (let x = 0; x < innerWidth; x += 3) {
      let positive = false, negative = false, edge = false
      for (let i = 0; i < 4; i++) {
        const [ax, ay] = polygon[i], [bx, by] = polygon[(i + 1) % 4]
        const cross = (bx - ax) * (y - ay) - (by - ay) * (x - ax)
        if (Math.abs(cross) / (Math.hypot(bx - ax, by - ay) || 1) < 4) edge = true
        if (cross > 0) positive = true
        if (cross < 0) negative = true
      }
      const n = (y * innerWidth + x) * 4
      if (edge || Math.max(...[0, 1, 2].map(c => Math.abs(a[n+c] - b[n+c]))) < 12) continue
      if (positive && negative) outside++
      else inside++
    }
    return { inside, outside }
  }, { shown: shown.toString('base64'), hidden: hidden.toString('base64'), polygon })
}

;(async () => {
  for (const [name, engine] of [['WebKit', webkit], ['Chromium', chromium]]) {
    const browser = await engine.launch(name === 'Chromium' && process.env.CHROME_PATH
      ? { executablePath: process.env.CHROME_PATH } : {})
    try {
      for (const [width, height] of [[1024, 768], [1180, 820], [1366, 1024], [768, 1024], [1024, 1366]]) {
        const page = await browser.newPage({ viewport: { width, height } })
        const errors = []
        page.on('pageerror', error => errors.push(error.message))
        await page.goto(process.env.WEBSITE_URL || 'http://127.0.0.1:4173/', { waitUntil: 'networkidle' })
        await page.addStyleTag({ content: '*, *::before, *::after { animation:none!important; transition:none!important }' })
        for (const delta of [0, -60, 0]) {
          await page.setViewportSize({ width, height: height + delta })
          await page.evaluate(async () => {
            const gallery = document.querySelector('.style-gallery'), pin = gallery.querySelector('.gallery-pin')
            const header = document.querySelector('.home-header')
            scrollTo({ top: gallery.getBoundingClientRect().top + scrollY - header.offsetHeight +
              (gallery.offsetHeight - pin.offsetHeight) * .4, behavior: 'instant' })
            await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(() => requestAnimationFrame(resolve))))
          })
          const polygon = await page.evaluate(() => {
            const svg = document.querySelector('.gallery-monitor'), matrix = svg.getScreenCTM()
            return [[324,125],[1405,74],[1405,605],[324,582]].map(([x,y]) => {
              const p = new DOMPoint(x,y).matrixTransform(matrix)
              return [p.x,p.y]
            })
          })
          const result = await compare(page, '[data-monitor-layer]', polygon)
          assert(result.inside > 100, `${name} ${width}x${height+delta} missing screen art: ${JSON.stringify(result)}`)
          assert(result.outside < 30, `${name} ${width}x${height+delta} art outside screen: ${JSON.stringify(result)}`)
        }
        assert.deepEqual(errors, [])
        await page.close()
        console.log(name, width, height, 'passed')
      }
    } finally { await browser.close() }
  }
})().catch(error => { console.error(error); process.exitCode = 1 })
