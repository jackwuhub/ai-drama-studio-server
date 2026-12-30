import test from 'node:test'
import assert from 'node:assert/strict'
import { readdirSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'

const root = fileURLToPath(new URL('../src', import.meta.url))
function vueFiles(dir) {
  return readdirSync(dir, { withFileTypes: true }).flatMap(entry => {
    const path = join(dir, entry.name)
    return entry.isDirectory() ? vueFiles(path) : entry.name.endsWith('.vue') ? [path] : []
  })
}

test('select popups expand to their option labels', () => {
  let count = 0
  for (const path of vueFiles(root)) {
    for (const [tag] of readFileSync(path, 'utf8').matchAll(/<a-select(?=[\s>])[^>]*>/g)) {
      count++
      assert.match(tag, /:dropdown-match-select-width="false"/, path)
    }
  }
  assert.ok(count > 20)
})
