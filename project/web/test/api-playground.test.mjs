import assert from 'node:assert/strict'
import { test } from 'node:test'
import { gatewayPath, gatewayRequest, GatewayError } from '../src/modules/api-playground/common.ts'
import { readTextStream, textBody, textResult } from '../src/modules/api-playground/text.ts'

test('platform credentials are never sent to external URLs or redirects', async t => {
  for (const path of ['//evil.test/v1/models','https://evil.test/x','/v1/videos/../content','/v1/videos/x?key=secret']) assert.throws(() => gatewayPath(path))
  const requests = []
  t.mock.method(globalThis, 'fetch', async (path, init) => { requests.push([path,init]); return new Response('{}') })
  await gatewayRequest('/v1/messages','sk-test')
  await gatewayRequest('/v1/videos/job-1/content','sk-test')
  assert.equal(requests[0][1].headers.get('x-api-key'),'sk-test')
  assert.equal(requests[0][1].headers.get('anthropic-version'),'2023-06-01')
  assert.equal(requests[1][1].headers.get('authorization'),'Bearer sk-test')
  for (const [,init] of requests) { assert.equal(init.redirect, 'error'); assert.equal(init.credentials, 'omit') }
})

test('three text protocol payloads follow their own request schema', () => {
  assert.equal(textBody('openai_chat','real','hi',42,true).max_completion_tokens,42)
  assert.equal(textBody('openai_responses','real','hi',42,false).input,'hi')
  assert.equal(textBody('anthropic_messages','real','hi',42,false).max_tokens,42)
  assert.throws(() => textBody('openai_chat','real','hi',0,false))
  assert.equal(textResult('openai_responses',{output:[{type:'reasoning',content:[{type:'output_text',text:'hidden'}]},{type:'message',content:[{type:'output_text',text:'visible'}]}]}),'visible')
})

test('streams recognize valid terminals and surface truncated output', async () => {
  const response = (raw) => new Response(raw,{headers:{'Content-Type':'text/event-stream'}})
  let text=''
  await readTextStream(response('data: {"choices":[{"delta":{"content":"好"}}]}\r\n\r\ndata: [DONE]\n\n'),'openai_chat',value=>{text+=value})
  assert.equal(text,'好')
  await assert.rejects(readTextStream(response('data: {"type":"response.output_text.delta","delta":"partial"}\n\n'),'openai_responses',()=>{}),/未正常结束/)
  await readTextStream(response('event: message_stop\ndata: {"type":"message_stop"}\n\n'),'anthropic_messages',()=>{})
})

test('API failure reports the job ID for investigation', async t => {
  t.mock.method(globalThis,'fetch',async()=>new Response('{"error":{"code":"reconciliation_required","message":"pending"}}',{status:502,headers:{'X-Generation-Job-Id':'job-test'}}))
  await assert.rejects(gatewayRequest('/v1/chat/completions','sk-test'),error=>error instanceof GatewayError && error.status===502 && error.jobId==='job-test')
})
