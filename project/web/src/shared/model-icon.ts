const brands: [RegExp, string][] = [
  [/^gpt-image-mj(?:[-.]|$)|^midjourney(?:[-.\s]|$)/i, 'midjourney'],
  [/^(gpt(?:[-.]|\d)|openai[-.]|o[134](?:[-.]|$))/i, 'openai'],
  [/^(claude|anthropic)(?:[-.]|$)/i, 'claude-color'],
  [/^deepseek(?:[-.]|$)/i, 'deepseek-color'],
  [/^(gemini|nano-banana)(?:[-.]|$)/i, 'gemini-color'],
  [/^(glm|zhipu)(?:[-.]|$)/i, 'zhipu-color'],
  [/^(kimi|moonshot)(?:[-.]|$)/i, 'moonshot'],
  [/^grok(?:[-.]|$)/i, 'grok'],
  [/^kling(?:[-.]|$)/i, 'kling-color'],
  [/^minimax(?:[-.]|$)|^hailuo(?:[-.]|$)/i, 'minimax-color'],
  [/^(seedance|seedream)\b|^(seedance|seedream)\d|^jimeng(?:[-.]|$)/i, 'jimeng-color'],
  [/^wan(?:[-.]|\d)|^vt-happywan(?:[-.]|$)/i, 'wan'],
  [/^(kl-)?magi(?:[-.]|$)/i, 'magi'],
  [/^火山|^volcengine(?:[-.]|$)/i, 'volcengine-color'],
]

const knownIcons: Readonly<Record<string, string>> = {
  openai: 'openai', claude: 'claude-color', deepseek: 'deepseek-color', gemini: 'gemini-color',
  glm: 'zhipu-color', zhipu: 'zhipu-color', moonshot: 'moonshot', kimi: 'kimi-color', grok: 'grok', xai: 'xai',
  kling: 'kling-color', minimax: 'minimax-color', jimeng: 'jimeng-color', volcengine: 'volcengine-color',
  midjourney: 'midjourney', wan: 'wan', magi: 'magi',
}

export function modelBrandIcon(id: string): string {
  return brands.find(([pattern]) => pattern.test(id))?.[1] ?? 'model-generic'
}

// Unknown icon names are never turned into CDN URLs. Only approved icon
// tokens or HTTPS URLs on the actual AiCost origin can take precedence.
export function aicostModelIcon(value: unknown): { local?: string; remote?: string } {
  if (typeof value !== 'string' || !value.trim()) return {}
  const icon = value.trim()
  const key = icon.toLowerCase().replace(/\.color$/, '')
  if (Object.hasOwn(knownIcons, key)) return { local: knownIcons[key] }
  try {
    if (icon.startsWith('//') || !(icon.startsWith('/') || icon.startsWith('https://'))) return {}
    const url = new URL(icon, 'https://www.aicost.me')
    if (url.origin === 'https://www.aicost.me' && !url.username && !url.password && !url.search && !url.hash && /\.(svg|png|webp|jpe?g|ico)$/i.test(url.pathname)) return { remote: url.href }
  } catch { /* not an icon URL */ }
  return {}
}
