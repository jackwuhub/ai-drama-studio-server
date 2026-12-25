<script setup lang="ts">
import { computed } from 'vue'

const props = defineProps<{ percent?: number; label: string }>()
const value = computed(() => typeof props.percent === 'number' && Number.isFinite(props.percent)
  ? Math.min(100, Math.max(0, props.percent)) : undefined)
</script>

<template>
  <div class="smooth-progress" :class="{ indeterminate: value === undefined }" role="progressbar"
    :aria-label="label" aria-valuemin="0" aria-valuemax="100" :aria-valuenow="value">
    <div class="progress-fill" :style="value === undefined ? undefined : { transform: `scaleX(${value / 100})` }" />
  </div>
</template>

<style scoped>
.smooth-progress {
  width: 100%;
  height: var(--progress-height, 7px);
  overflow: hidden;
  border-radius: 999px;
  background: var(--material-option-track, var(--pro-subtle));
  background-image: var(--material-sheen, none);
  box-shadow: inset 0 0 0 1px var(--material-edge, var(--pro-control-line)),
    inset 0 1px 2px var(--material-depth, transparent),
    inset 0 -1px var(--material-control-edge, transparent);
}
.progress-fill {
  width: 100%;
  height: 100%;
  border-radius: inherit;
  background: var(--pro-primary);
  transform-origin: left center;
  transition: transform 650ms cubic-bezier(.22, 1, .36, 1);
}
.indeterminate .progress-fill {
  width: 24%;
  animation: progress-travel 1.8s linear infinite;
  transition: none;
  will-change: transform;
}
@keyframes progress-travel {
  from { transform: translateX(-100%); }
  to { transform: translateX(417%); }
}
@media (prefers-reduced-motion: reduce) {
  .progress-fill { transition: none; }
  .indeterminate .progress-fill { animation: none; transform: translateX(158%); will-change: auto; }
}
@media (prefers-reduced-transparency: reduce) {
  .smooth-progress { background: var(--pro-subtle); box-shadow: inset 0 0 0 1px var(--pro-control-line); }
}
@media (forced-colors: active) {
  .smooth-progress { border: 1px solid CanvasText; background: Canvas; box-shadow: none; }
  .progress-fill { background: Highlight; forced-color-adjust: none; }
}
</style>
