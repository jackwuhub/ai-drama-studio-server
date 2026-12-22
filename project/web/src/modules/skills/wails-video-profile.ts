// Mirrors the local provider/model branch in Wails 9ad62334 vidprompt.ProfileForProvider.
// An unknown aggregator label needs desktop market metadata; do not guess that here.
export function wailsVideoProfile(provider: string, model: string): string | undefined {
  if (!provider.trim() && !model.trim()) return
  const name = model.trim().toLowerCase()
  switch (provider.trim().toLowerCase()) {
    case 'minimax': return name.includes('h3') ? 'h3' : 'hailuo'
    case 'zhipu': return 'cogvideox'
    case 'seedance': case 'seeddrama': return 'seedance'
    case 'jimeng': return 'jimeng'
    case 'wan': return 'wan'
    case 'grok': return 'grok'
    case 'kling': return 'kling'
  }
  if (/cogvideox|清影/.test(name)) return 'cogvideox'
  if (/seedance|seeddrama/.test(name)) return 'seedance'
  if (/jimeng|即梦/.test(name)) return 'jimeng'
  if (name.includes('wan') && !name.includes('waning')) return 'wan'
  if (name.includes('grok')) return 'grok'
  if (/kling|可灵|kuaishou/.test(name)) return 'kling'
  if (name.includes('h3')) return 'h3'
  if (/hailuo|minimax|海螺/.test(name)) return 'hailuo'
}
