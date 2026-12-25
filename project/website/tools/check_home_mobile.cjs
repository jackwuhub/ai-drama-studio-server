// Run with Playwright against the local website.
const assert = require('node:assert/strict')
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || 'playwright')

;(async () => {
  const browser = await chromium.launch({
    ...(process.env.CHROME_PATH ? { executablePath: process.env.CHROME_PATH } : {})
  })
  try {
    for (const [width, height, reducedMotion] of [
      [320, 568, 'no-preference'], [390, 844, 'no-preference'],
      [599, 1036, 'no-preference'], [768, 1024, 'no-preference'],
      [844, 390, 'no-preference'], [960, 1440, 'no-preference'],
      [1024, 1366, 'no-preference'], [390, 844, 'reduce'], [1280, 800, 'no-preference']
    ]) {
      const page = await browser.newPage({
        viewport: { width, height }, reducedMotion, isMobile: width < 851, hasTouch: width < 851
      })
      const errors = []
      page.on('pageerror', error => errors.push(error.message))
      await page.goto(process.env.WEBSITE_URL || 'http://127.0.0.1:4173/', { waitUntil: 'networkidle' })
      if (width <= 1100 && height > width && height >= 680 && reducedMotion !== 'reduce') {
        const handoff = await page.evaluate(async () => {
          const section = document.querySelector('.creation-story')
          scrollTo({ top: section.getBoundingClientRect().top + scrollY + 2, behavior: 'instant' })
          await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)))
          const cinema = getComputedStyle(document.querySelector('.cinema-reveal > img'))
          const arrival = getComputedStyle(document.querySelector('.creation-arrival'))
          const stage = document.querySelector('.creation-stage').getBoundingClientRect()
          return { cinema: cinema.objectPosition, arrival: arrival.objectPosition, height: stage.height }
        })
        assert.equal(handoff.arrival, handoff.cinema, 'Handoff crop must match')
        assert(Math.abs(handoff.height - height) < 2, 'Handoff must fill the viewport')
      }
      const overflow = await page.evaluate(async () => {
        const max = document.documentElement.scrollHeight - innerHeight
        for (const direction of [1, -1]) {
          for (let i = 0; i <= 32; i++) {
            scrollTo({ top: max * (direction === 1 ? i : 32 - i) / 32, behavior: 'instant' })
            await new Promise(resolve => requestAnimationFrame(resolve))
            if (document.documentElement.scrollWidth > innerWidth) return true
          }
        }
        return false
      })
      assert.equal(overflow, false, 'Horizontal overflow')
      assert.deepEqual(errors, [])
      await page.close()
      console.log(`${width} × ${height} (${reducedMotion}) passed`)
    }
  } finally {
    await browser.close()
  }
})().catch(error => { console.error(error); process.exitCode = 1 })
