import assert from 'node:assert/strict'

export async function assertReadableSelectPopup(page) {
  const popup = page.locator('.ant-select-dropdown:visible').last()
  await popup.waitFor()
  await page.waitForFunction(() => [...document.querySelectorAll('.ant-select-dropdown')].some(el => {
    const rect = el.getBoundingClientRect()
    return rect.width > 0 && rect.left >= -1 && rect.right <= innerWidth + 1
  }))
  const result = await popup.evaluate(el => {
    const rect = el.getBoundingClientRect()
    const options = [...el.querySelectorAll('.ant-select-item-option-content')].map(option => ({
      text: option.textContent,
      width: option.clientWidth,
      scrollWidth: option.scrollWidth,
      height: option.clientHeight,
    }))
    return { left: rect.left, right: rect.right, viewport: innerWidth, options }
  })
  assert.ok(result.left >= -1 && result.right <= result.viewport + 1, JSON.stringify(result))
  assert.ok(result.options.length > 0)
  for (const option of result.options) {
    assert.ok(option.width > 0 && option.height > 0 && option.scrollWidth <= option.width + 1, JSON.stringify(option))
  }
}
