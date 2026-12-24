// PLAYWRIGHT_MODULE=/absolute/path/to/playwright CHROME_BIN=/absolute/path/to/chromium node test/browser-data-motion.mjs
import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import { createRequire } from 'node:module'
import ts from 'typescript'

const { PLAYWRIGHT_MODULE = 'playwright', CHROME_BIN } = process.env
const { chromium } = createRequire(import.meta.url)(PLAYWRIGHT_MODULE)
const source = await readFile(new URL('../src/layouts/workspace-data-motion.ts', import.meta.url), 'utf8')
const js = ts.transpileModule(source.replace('export function', 'function'), { compilerOptions: { target: ts.ScriptTarget.ES2022 } }).outputText
const browser = await chromium.launch({ executablePath: CHROME_BIN })
try {
  for (const width of [1280, 390]) {
    const page = await browser.newPage({ viewport: { width, height: 600 }, reducedMotion: 'reduce' })
    await page.setContent(`
      <style>
        [data-workspace-data-waiting]:not(:focus-within) { opacity: 0; }
        [aria-hidden="true"] { display: none; }
        th, td { height: 50px }
      </style>
      <div style="height: 850px"></div>
      <div id="card" data-workspace-reveal-waiting>
        <section id="a" class="ant-tabs-tabpane" role="tabpanel" aria-hidden="false">
          <div id="loading" class="ant-spin-blur"><table>
            <thead><tr id="header"><th>任务</th></tr></thead>
            <tbody class="ant-table-tbody">
              <tr id="r1" class="ant-table-row" data-row-key="1"><td>初始 1</td></tr>
              <tr id="r2" class="ant-table-row" data-row-key="2"><td>初始 2</td></tr>
              <tr id="r3" class="ant-table-row" data-row-key="3"><td><button>进入记录</button></td></tr>
            </tbody>
          </table></div>
        </section>
        <section id="b" class="ant-tabs-tabpane" role="tabpanel" aria-hidden="true">
          <table><tbody><tr id="native" data-workspace-data-row><td>原生数据表</td></tr></tbody></table>
          <table><tbody><tr id="static"><td>静态表格</td></tr></tbody></table>
        </section>
      </div>`)
    await page.addScriptTag({ content: `${js}
      const animate = Element.prototype.animate;
      window.plays = [];
      Element.prototype.animate = function (frames, timing) {
        if (this.id) window.plays.push([this.id, timing.delay]);
        return animate.call(this, frames, timing);
      };
      window.stopMotion = observeWorkspaceDataMotion(document.body);` })
    await page.waitForFunction(() => document.getElementById('r1').hasAttribute('data-workspace-data-waiting'))
    const plays = () => page.evaluate(() => window.plays)
    assert.deepEqual(await plays(), [])
    await page.locator('#header').scrollIntoViewIfNeeded()
    await page.evaluate(() => document.getElementById('card').removeAttribute('data-workspace-reveal-waiting'))
    await page.waitForFunction(() => window.plays.length === 1)
    assert.deepEqual(await plays(), [['a', 0]], 'load mask still prevents row playback')
    await page.evaluate(() => document.getElementById('loading').className = '')
    await page.waitForFunction(() => window.plays.length === 4)
    assert.deepEqual(await plays(), [['a', 0], ['r1', 0], ['r2', 65], ['r3', 130]])
    await page.locator('#r3 button').focus()
    assert.equal(await page.locator('#r3').evaluate(row => getComputedStyle(row).opacity), '1')
    // Replace cell content on a poll, then insert one genuinely new row.
    await page.evaluate(() => {
      document.querySelector('#r1 td').textContent = '轮询更新'
      const next = document.getElementById('r1').cloneNode(true)
      next.id = 'r0'
      next.setAttribute('data-row-key', '0')
      document.getElementById('r1').before(next)
    })
    await page.waitForFunction(() => window.plays.length === 5)
    assert.deepEqual((await plays()).slice(4), [['r0', 0]])
    await page.evaluate(() => {
      document.getElementById('a').setAttribute('aria-hidden', 'true')
      document.getElementById('b').setAttribute('aria-hidden', 'false')
    })
    await page.waitForFunction(() => window.plays.length === 7)
    assert.deepEqual((await plays()).slice(5), [['b', 0], ['native', 0]])
    await page.evaluate(() => window.stopMotion())
    assert.equal(await page.locator('[data-workspace-data-waiting]').count(), 0)
    await page.close()
    console.log(`Shared table and tab motion passed at ${width}px`)
  }
} finally {
  await browser.close()
}
