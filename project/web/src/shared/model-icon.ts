const brands: [RegExp, string][] = [
  [/^suno(?:[-.]|$)/i, 'suno-official'],
  [/^gpt-image-mj(?:[-.]|$)|^(?:castor-)?midjourney(?:[-.\s]|$)/i, 'midjourney'],
  [/^(gpt(?:[-.]|\d)|openai[-.]|o[134](?:[-.]|$))/i, 'openai'],
  [/^(claude|anthropic)(?:[-.]|$)/i, 'claude-color'],
  [/^deepseek(?:[-.]|$)/i, 'deepseek-color'],
  [/^(gemini|nano-banana)(?:[-.\s]|$)/i, 'gemini-color'],
  [/^(glm|zhipu)(?:[-.]|$)/i, 'zhipu-color'],
  [/^(kimi|moonshot)(?:[-.]|$)/i, 'moonshot'],
  [/^grok(?:[-.]|$)/i, 'grok'],
  [/^kling(?:[-.]|$)/i, 'kling-color'],
  [/^h3(?:-video(?:[-.]|$)|满血版$)|^minimax-h3(?:[-.]|$)|^hailuo(?:[-.]|$)/i, 'hailuo-official'],
  [/^minimax(?:[-.]|$)/i, 'minimax-color'],
  [/^(?:(?:achernar|denebola)-)?(?:seedance|seedream)(?:[-.]|\d|$)|^jimeng(?:[-.]|$)/i, 'dreamina-official'],
  [/^sd2\.0(?:-fast满血|满血稳定版)$/i, 'dreamina-official'],
  [/^pixverse(?:[-.]|$)/i, 'pixverse-official'],
  [/^muse-2$|^muse[-\s]video[-\s]2(?:\.0)?(?:$|[-\s])/i, 'meta-color'],
  [/^qwen(?:[-.]|\d|$)/i, 'qwen-official'],
  [/^(?:hunyuan|hy4flash)(?:[-.]|$)/i, 'hunyuan-official'],
  [/^wan(?:[-.]|\d)|^vt-happywan(?:[-.]|$)|^happywan-(?:pro|seconds)$/i, 'wan'],
  [/^(kl-)?magi(?:[-.]|$)/i, 'magi'],
  [/^火山|^volcengine(?:[-.]|$)/i, 'volcengine-color'],
]

const knownIcons: Readonly<Record<string, string>> = {
  suno: 'suno-official',
  openai: 'openai', claude: 'claude-color', deepseek: 'deepseek-color', gemini: 'gemini-color',
  glm: 'zhipu-color', zhipu: 'zhipu-color', moonshot: 'moonshot', kimi: 'kimi-color', grok: 'grok', xai: 'xai',
  kling: 'kling-color', minimax: 'minimax-color', hailuo: 'hailuo-official', jimeng: 'dreamina-official', volcengine: 'volcengine-color',
  midjourney: 'midjourney', wan: 'wan', magi: 'magi',
  meta: 'meta-color', pixverse: 'pixverse-official', qwen: 'qwen-official',
  hunyuan: 'hunyuan-official', seedance: 'dreamina-official', seedream: 'dreamina-official',
  dreamina: 'dreamina-official',
}

export function modelBrandIcon(id: string): string {
  return brands.find(([pattern]) => pattern.test(id))?.[1] ?? 'model-generic'
}

// Directory values may select known bundled icons; never make an external request.
export function catalogModelIcon(value: unknown): string | undefined {
  if (typeof value !== 'string') return undefined
  const key = value.trim().toLowerCase().replace(/\.color$/, '')
  return Object.hasOwn(knownIcons, key) ? knownIcons[key] : undefined
}
