export const textRoutes = [
  { protocol: 'openai_chat', label: 'OpenAI Chat Completions', endpoint: '/v1/chat/completions' },
  { protocol: 'openai_responses', label: 'OpenAI Responses', endpoint: '/v1/responses' },
  { protocol: 'anthropic_messages', label: 'Anthropic Messages', endpoint: '/v1/messages' },
] as const
export type TextProtocol = typeof textRoutes[number]['protocol']

export function textBody(protocol: TextProtocol, model: string, prompt: string, limit: number | undefined, stream: boolean) {
  if (!model || !prompt.trim()) throw new Error('请选择模型并填写提示词')
  if (limit !== undefined && (!Number.isSafeInteger(limit) || limit < 1)) throw new Error('最大输出 Token 必须是正整数')
  const body = { model, stream }
  if (protocol === 'openai_responses') return { ...body, input: prompt, ...(limit ? { max_output_tokens: limit } : {}) }
  const messages = [{ role: 'user', content: prompt }]
  if (protocol === 'anthropic_messages') return { ...body, messages, max_tokens: limit ?? 256 }
  return { ...body, messages, ...(limit ? { max_completion_tokens: limit } : {}), ...(stream ? { stream_options: { include_usage: true } } : {}) }
}

type TextChunk = { text?: string; done?: boolean }
export function textChunk(protocol: TextProtocol, raw: string): TextChunk {
  if (protocol === 'openai_chat' && raw === '[DONE]') return { done: true }
  const chunk = JSON.parse(raw)
  if (chunk.error || chunk.type === 'error' || chunk.type === 'response.failed') throw new Error('流式响应失败，请查询任务状态，不要直接重发')
  if (protocol === 'openai_chat') return { text: chunk.choices?.[0]?.delta?.content }
  if (protocol === 'openai_responses') return { text: chunk.type === 'response.output_text.delta' ? chunk.delta : undefined, done: ['response.completed','response.incomplete','response.done'].includes(chunk.type) }
  return { text: chunk.type === 'content_block_delta' && chunk.delta?.type === 'text_delta' ? chunk.delta.text : undefined, done: chunk.type === 'message_stop' }
}

export async function readTextStream(response: Response, protocol: TextProtocol, onText: (delta: string) => void) {
  if (!response.body || !response.headers.get('Content-Type')?.toLowerCase().startsWith('text/event-stream')) throw new Error('网关没有返回 SSE')
  const reader = response.body.getReader(), decoder = new TextDecoder()
  let buffer = '', done = false
  function consume() {
    let m: RegExpExecArray | null
    while ((m = /\r?\n\r?\n/.exec(buffer))) {
      const event = buffer.slice(0, m.index); buffer = buffer.slice(m.index + m[0].length)
      const data = event.split(/\r?\n/).flatMap(line => line.startsWith('data:') ? [line.slice(5).replace(/^ /, '')] : []).join('\n')
      if (!data || done) continue
      const next = textChunk(protocol, data)
      if (typeof next.text === 'string') onText(next.text)
      done = next.done === true
    }
  }
  try {
    while (!done) {
      const chunk = await reader.read()
      if (chunk.done) { buffer += decoder.decode(); consume(); break }
      buffer += decoder.decode(chunk.value, { stream: true }); consume()
      if (buffer.length > 10 * 1024 * 1024) throw new Error('SSE 帧过大')
    }
    if (!done) throw new Error('输出未正常结束，请查询任务状态，不要直接重发')
  } finally { await reader.cancel().catch(() => undefined); reader.releaseLock() }
}

export function textResult(protocol: TextProtocol, payload: any): string {
  if (protocol === 'openai_chat') return payload.choices?.[0]?.message?.content ?? ''
  if (protocol === 'anthropic_messages') return Array.isArray(payload.content) ? payload.content.filter((part: any) => part?.type === 'text').map((part: any) => part.text).join('') : ''
  return Array.isArray(payload.output) ? payload.output.filter((item: any) => item?.type === 'message').flatMap((item: any) => Array.isArray(item.content) ? item.content.filter((part: any) => part?.type === 'output_text').map((part: any) => part.text) : []).join('') : ''
}
