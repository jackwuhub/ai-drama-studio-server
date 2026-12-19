<script setup lang="ts">
import { computed, ref } from 'vue'
import { aicostModelIcon, modelBrandIcon } from '../shared/model-icon'

const props = defineProps<{ modelId: string; upstream?: unknown; size?: 'small' }>()
const imageSize = computed(() => props.size === 'small' ? 14 : 19)
const files = import.meta.glob('../assets/model-icons/*.{svg,png}', { eager: true, import: 'default', query: '?url' }) as Record<string, string>
const local = (name: string) => files[`../assets/model-icons/${name}.svg`] ?? files[`../assets/model-icons/${name}.png`]
const rejectedRemote = ref('')
const src = computed(() => {
  const upstream = aicostModelIcon(props.upstream)
  if (upstream.remote && rejectedRemote.value !== upstream.remote) return upstream.remote
  return (upstream.local && local(upstream.local)) || local(modelBrandIcon(props.modelId)) || local('model-generic')
})
function fallback() {
  const remote = aicostModelIcon(props.upstream).remote
  if (remote && src.value === remote) rejectedRemote.value = remote
}
</script>

<template>
  <span class="model-icon" :class="{ 'model-icon-small': size === 'small' }" aria-hidden="true">
    <img :src="src" alt="" :width="imageSize" :height="imageSize" loading="lazy" referrerpolicy="no-referrer" @error="fallback" />
  </span>
</template>

<style scoped>
.model-icon { --icon-frame: 28px; display: inline-grid; flex: 0 0 var(--icon-frame); place-items: center; box-sizing: border-box; width: var(--icon-frame); height: var(--icon-frame); border: 1px solid var(--pro-line); border-radius: 7px; background: var(--pro-brand-plate); vertical-align: middle; }
.model-icon-small { --icon-frame: 20px; border-radius: 5px; }
.model-icon img { display: block; object-fit: contain; }
</style>
