import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { runInNewContext } from 'node:vm'
import { normalizeTheme, resolveTheme, themeKey, useAppearance } from '../src/shared/theme.ts'

test('light cards use a quieter gray surface without changing dark or accessibility fallbacks', () => {
  const css = readFileSync(new URL('../src/styles/liquid-glass.css', import.meta.url), 'utf8')
  const base = css.match(/^:root\[data-workspace-glass\]\s*\{([\s\S]*?)^\}/m)?.[1]
  const dark = css.match(/^:root\[data-workspace-glass\]\[data-theme='dark'\]\s*\{([\s\S]*?)^\}/m)?.[1]
  assert.match(base, /--material-reading-color: #e8ecf1;/)
  assert.match(base, /--material-reading-opacity: 84%;/)
  assert.match(dark, /--material-reading-color: var\(--pro-surface\);/)
  assert.match(dark, /--material-reading-opacity: 0%;/)
  assert.match(css, /--material-surface: color-mix\(in srgb, var\(--material-reading-color\) var\(--material-reading-opacity\), transparent\)/)
  assert.match(css, /@media \(prefers-reduced-transparency: reduce\), \(forced-colors: active\)/)
  assert.match(css, /--material-surface: Canvas;/)
  const luminance = hex => {
    const channels = hex.match(/[\da-f]{2}/gi).map(value => {
      const s = parseInt(value, 16) / 255
      return s <= 0.04045 ? s / 12.92 : ((s + 0.055) / 1.055) ** 2.4
    })
    return channels.reduce((sum, value, i) => sum + [0.2126, 0.7152, 0.0722][i] * value, 0)
  }
  for (const foreground of ['16253c', '475a73']) {
    assert.ok((luminance('e8ecf1') + 0.05) / (luminance(foreground) + 0.05) >= 4.5)
  }
})

test('appearance follows system and persists explicit choices across both consoles', () => {
  assert.equal(normalizeTheme('unknown'), 'dark')
  assert.equal(resolveTheme('system', true), 'dark')
  assert.equal(resolveTheme('light', true), 'light')

  const tab = new EventTarget()
  const media = Object.assign(new EventTarget(), { matches: false })
  const store = new Map()
  const dataset = {}
  const win = Object.assign(tab, {
    document: { documentElement: { dataset } },
    matchMedia: query => { assert.equal(query, '(prefers-color-scheme: dark)'); return media },
    localStorage: { getItem: key => store.get(key), setItem: (key, value) => store.set(key, value) },
  })
  const state = useAppearance(win)
  assert.equal(dataset.theme, 'dark')
  state.select('light')
  assert.equal(dataset.theme, 'light')
  assert.equal(store.get(themeKey), 'light')
  media.dispatchEvent(Object.assign(new Event('change'), { matches: false }))
  media.dispatchEvent(Object.assign(new Event('change'), { matches: true }))
  assert.equal(dataset.theme, 'light')
  tab.dispatchEvent(Object.assign(new Event('storage'), { key: themeKey, newValue: 'system' }))
  assert.equal(dataset.theme, 'dark')
  media.dispatchEvent(Object.assign(new Event('change'), { matches: false }))
  assert.equal(dataset.theme, 'light')
  state.dispose()
  media.dispatchEvent(Object.assign(new Event('change'), { matches: true }))
  assert.equal(dataset.theme, 'light')
})

test('missing system detection and inaccessible storage both fall back to dark', () => {
  for (const localStorage of [{ getItem: () => 'system' }, { getItem: () => { throw new Error('denied') } }]) {
    const dataset = {}
    const win = Object.assign(new EventTarget(), { document: { documentElement: { dataset } }, localStorage })
    const state = useAppearance(win)
    assert.equal(dataset.theme, 'dark')
    state.dispose()
  }
})

test('both entrypoints resolve the same appearance before mounting, even without storage', () => {
  for (const entry of ['index.html', 'admin/index.html']) {
    const html = readFileSync(new URL(`../${entry}`, import.meta.url), 'utf8')
    const script = html.match(/<head>[\s\S]*?<script>([\s\S]*?)<\/script>/)[1]
    for (const [stored, systemDark, denied] of [['system', true], ['system', false], ['system', undefined], ['light', true], ['dark', false], ['invalid', false], [null, false], [null, undefined, true]]) {
      const dataset = {}
      runInNewContext(script, {
        document: { documentElement: { dataset } },
        matchMedia: systemDark === undefined ? undefined : query => { assert.equal(query, '(prefers-color-scheme: dark)'); return { matches: systemDark } },
        localStorage: { getItem: key => { assert.equal(key, themeKey); if (denied) throw new Error('denied'); return stored } },
      })
      assert.equal(dataset.theme, resolveTheme(normalizeTheme(stored), systemDark ?? true))
    }
  }
})

test('text and action theme tokens meet WCAG AA contrast on their surfaces', () => {
  const css = readFileSync(new URL('../src/styles/app.css', import.meta.url), 'utf8')
  const blocks = [...css.matchAll(/^:root(?:\[data-theme='dark'\])?\s*\{([\s\S]*?)^\}/gm)]
  assert.equal(blocks.length, 2)
  const palette = text => Object.fromEntries([...text.matchAll(/--pro-([\w-]+):\s*(#[\da-f]{3}|#[\da-f]{6});/gi)].map(([, key, hex]) => [key, hex]))
  const luminance = color => color.slice(1).replace(/^(.)(.)(.)$/, '$1$1$2$2$3$3').match(/../g).reduce((sum, c, i) => {
    const s = parseInt(c, 16) / 255
    return sum + [0.2126, 0.7152, 0.0722][i] * (s <= 0.04045 ? s / 12.92 : ((s + 0.055) / 1.055) ** 2.4)
  }, 0)
  const light = palette(blocks[0][1])
  const dark = { ...light, ...palette(blocks[1][1]) }
  const pairs = [
    ...['text', 'muted', 'primary'].flatMap(fg => ['page', 'sidebar', 'surface', 'subtle', 'raised', 'elevated', 'tint'].map(bg => [fg, bg])),
    ...['accent-fill', 'accent-hover', 'accent-active', 'danger-fill'].map(bg => ['on-accent', bg]),
    ['good', 'notice-success'], ['danger', 'notice-error'], ['info-text', 'info-bg'], ['warning-text', 'warning-bg'],
  ]
  for (const [mode, colors] of Object.entries({ light, dark })) {
    for (const [fg, bg] of pairs) {
      assert.ok(colors[fg] && colors[bg], `${mode}: missing ${fg} or ${bg}`)
      const [low, high] = [luminance(colors[fg]), luminance(colors[bg])].sort((a, b) => a - b)
      const ratio = (high + 0.05) / (low + 0.05)
      assert.ok(ratio >= 4.5, `${mode}: ${fg} on ${bg} has ${ratio.toFixed(2)}:1 contrast`)
    }
  }
})

test('light drawers use a shared translucent surface in both workspaces', () => {
  const glass = readFileSync(new URL('../src/styles/liquid-glass.css', import.meta.url), 'utf8')
  const app = readFileSync(new URL('../src/styles/app.css', import.meta.url), 'utf8')
  const base = glass.match(/^:root\[data-workspace-glass\]\s*\{([\s\S]*?)^\}/m)?.[1]
  const dark = glass.match(/^:root\[data-workspace-glass\]\[data-theme='dark'\]\s*\{([\s\S]*?)^\}/m)?.[1]
  assert.match(base, /--material-drawer-opacity: 84%;/)
  assert.match(dark, /--material-drawer-opacity: 80%;/)
  assert.match(app, /--pro-elevated: #fff;/)
  assert.match(glass, /--material-drawer: color-mix\(in srgb, var\(--pro-elevated\) var\(--material-drawer-opacity\), transparent\)/)
  assert.match(glass, /\.ant-drawer-content\s*\{\s*-webkit-backdrop-filter: blur\(4\.5px\)/)
})
