import assert from 'node:assert/strict'
import { test } from 'node:test'
import { textCapabilitySwitches } from '../src/modules/model-diagnostics/text-capability-switches.ts'

test('text switches use saved native routes and respect channel restrictions', () => {
  const routes = [
    { protocol: 'openai_chat', mode: 'native', streaming: false, image_input: true },
    { protocol: 'openai_responses', mode: 'text_subset', streaming: true },
  ]
  assert.deepEqual(textCapabilitySwitches('text_chat', routes), { stream: false, image: true })
  assert.deepEqual(textCapabilitySwitches('text_chat', [{ ...routes[0], streaming: true }]), { stream: true, image: true })
  assert.deepEqual(textCapabilitySwitches('text_chat', undefined), { stream: true, image: true })
  assert.deepEqual(textCapabilitySwitches('image_generation', undefined), { stream: false, image: false })
})
