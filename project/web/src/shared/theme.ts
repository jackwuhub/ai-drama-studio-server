import { computed, ref, watch } from 'vue'

export type ThemePreference = 'system' | 'light' | 'dark'
export const themeKey = 'drama-studio:appearance'
export const themeOptions = [
  { value: 'system', label: '跟随系统' },
  { value: 'light', label: '浅色' },
  { value: 'dark', label: '深色' },
] as const

export function normalizeTheme(value: unknown): ThemePreference {
  return value === 'system' || value === 'light' ? value : 'dark'
}

export function resolveTheme(preference: ThemePreference, prefersDark: boolean): 'light' | 'dark' {
  return preference === 'system' ? (prefersDark ? 'dark' : 'light') : preference
}

export function useAppearance(win: Window = window) {
  const media = win.matchMedia?.('(prefers-color-scheme: dark)')
  const systemDark = ref(media?.matches ?? true)
  const preference = ref<ThemePreference>('dark')
  let storage: Storage | undefined
  try { storage = win.localStorage; preference.value = normalizeTheme(storage.getItem(themeKey)) } catch { /* optional persistence */ }
  const resolved = computed(() => resolveTheme(preference.value, systemDark.value))
  const onMedia = (event: MediaQueryListEvent) => { systemDark.value = event.matches }
  const onStorage = (event: StorageEvent) => {
    if (event.storageArea && event.storageArea !== storage) return
    if (event.key === themeKey || event.key === null) preference.value = normalizeTheme(event.newValue)
  }
  if (media?.addEventListener) media.addEventListener('change', onMedia)
  else media?.addListener?.(onMedia)
  win.addEventListener('storage', onStorage)
  const stop = watch(resolved, value => { win.document.documentElement.dataset.theme = value }, { immediate: true, flush: 'sync' })
  return {
    preference, resolved,
    select(value: unknown) {
      preference.value = normalizeTheme(value)
      try { storage?.setItem(themeKey, preference.value) } catch { /* current tab still updates */ }
    },
    dispose() {
      stop()
      if (media?.removeEventListener) media.removeEventListener('change', onMedia)
      else media?.removeListener?.(onMedia)
      win.removeEventListener('storage', onStorage)
    },
  }
}
