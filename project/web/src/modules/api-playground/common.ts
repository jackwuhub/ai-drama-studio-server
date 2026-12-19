export interface PlaygroundRoute {
  protocol: string
  endpoint: string
  mode?: string
  streaming?: boolean
  async?: boolean
  media_inputs?: Record<string, number>
}

export interface PlaygroundModel {
  id: string
  name?: string
  capability: string
  max_output_tokens?: number
  parameters?: Record<string, unknown>
  api: PlaygroundRoute[]
}

export class GatewayError extends Error {
  readonly status: number
  readonly code?: string
  readonly jobId?: string
  constructor(message: string, status: number, code?: string, jobId?: string) {
    super(message); this.status = status; this.code = code; this.jobId = jobId
  }
}

// Allow exact relative gateway paths only. Never send platform credentials to
// an upstream URL supplied by a model, result, or redirect.
export function gatewayPath(path: string) {
  const safe = /^\/v1\/(?:models|chat\/completions|responses|messages|images\/edits|images\/generations(?:\/[A-Za-z0-9_-]+(?:\/content)?)?|videos(?:\/[A-Za-z0-9_-]+(?:\/content)?)?)$/.test(path)
    || /^\/v1beta\/models\/[A-Za-z0-9_.-]+:generateContent$/.test(path)
  const skill = /^\/v1\/skills\/(?:stages|options\?stage=[a-z_]+)$/.test(path) || path === '/v1/generations'
  if (!safe && !skill) throw new Error('无效的平台 API 路径')
  return path
}

export async function gatewayRequest(path: string, key: string, init: RequestInit = {}): Promise<Response> {
  path = gatewayPath(path)
  if (!key.trim()) throw new Error('请先填写平台 API Key')
  const headers = new Headers(init.headers)
  headers.delete('authorization')
  headers.delete('x-api-key')
  if (path === '/v1/messages') {
    headers.set('x-api-key', key)
    headers.set('anthropic-version', '2023-06-01')
  } else headers.set('authorization', `Bearer ${key}`)
  const response = await fetch(path, { ...init, headers, mode: 'same-origin', credentials: 'omit', redirect: 'error', cache: 'no-store', referrerPolicy: 'no-referrer' })
  if (response.ok) return response
  const jobId = response.headers.get('X-Generation-Job-Id') || undefined
  let data
  try { data = await response.json() } catch { /* A proxy may return a non-JSON error. */ }
  const error = data?.error ?? data
  const detail = typeof error?.message === 'string' ? error.message.slice(0, 500) : '网关请求失败'
  const param = typeof error?.param === 'string' ? ` · ${error.param.slice(0, 80)}` : ''
  throw new GatewayError(`HTTP ${response.status} · ${detail}${param}${jobId ? ` · 任务 ${jobId}` : ''}`, response.status, typeof error?.code === 'string' ? error.code : undefined, jobId)
}
