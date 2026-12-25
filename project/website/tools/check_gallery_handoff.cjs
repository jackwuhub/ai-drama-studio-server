// Run against the local website with Playwright installed.
const assert = require('node:assert/strict')
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || 'playwright')

;(async () => {
  const browser = await chromium.launch({
    ...(process.env.CHROME_PATH ? { executablePath: process.env.CHROME_PATH } : {})
  })
  try {
    for (const [width, height] of [[390, 844], [599, 1036], [768, 1024], [960, 1440], [1024, 1366]]) {
      const page = await browser.newPage({ viewport: { width, height } })
      await page.goto(process.env.WEBSITE_URL || 'http://127.0.0.1:4173/', { waitUntil: 'networkidle' })
      await page.addStyleTag({ content: '*, *::before, *::after { animation: none !important; transition: none !important; }' })
      for (const progress of [.10, .145]) {
        const pullback = await page.evaluate(async progress => {
          const gallery = document.querySelector('.style-gallery')
          const pin = gallery.querySelector('.gallery-pin')
          const header = document.querySelector('.home-header')
          scrollTo({
            top: gallery.getBoundingClientRect().top + scrollY - header.offsetHeight +
              (gallery.offsetHeight - pin.offsetHeight) * progress,
            behavior: 'instant'
          })
          await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)))
          return Number(getComputedStyle(gallery).getPropertyValue('--compact-pullback'))
        }, progress)
        assert(progress === .10 ? pullback > 0 && pullback < 1 : pullback === 1,
          `Unexpected mobile pullback at ${width}px, progress ${progress}: ${pullback}`)
      }
      for (const progress of [.025, .05, .1, .2, .4, .2, .05, .4]) {
        const clip = await page.evaluate(async progress => {
          const gallery = document.querySelector('.style-gallery')
          const pin = gallery.querySelector('.gallery-pin')
          const header = document.querySelector('.home-header')
          scrollTo({
            top: gallery.getBoundingClientRect().top + scrollY - header.offsetHeight +
              (gallery.offsetHeight - pin.offsetHeight) * progress,
            behavior: 'instant'
          })
          await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)))
          return { x: 0, y: 0, width: innerWidth, height: header.offsetHeight }
        }, progress)
        const visible = await page.screenshot({ clip })
        await page.locator('.creation-visual').evaluate(el => { el.style.opacity = '0' })
        const withoutPreviousScene = await page.screenshot({ clip })
        await page.locator('.creation-visual').evaluate(el => { el.style.removeProperty('opacity') })
        assert(visible.equals(withoutPreviousScene), `Previous scene visible behind navigation at ${width}px, progress ${progress}`)
      }
      await page.locator('[data-style="1"]').click()
      await page.waitForFunction(() => document.querySelector('[data-style="1"]').getAttribute('aria-pressed') === 'true')
      assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true)
      await page.close()
      console.log(`${width} × ${height} passed`)
    }
  } finally {
    await browser.close()
  }
})().catch(error => { console.error(error); process.exitCode = 1 })
