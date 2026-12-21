<script setup lang="ts">
import { computed } from 'vue'
import { formatBusinessNumber } from '../../shared/business-number.ts'
import { generationStatusOptions, inProgressCount } from './status'

const props = defineProps<{ status: string; counts: Record<string, number> | null; busy: boolean; showInProgress?: boolean }>()
const emit = defineEmits<{ select: [status: string] }>()
const total = computed(() => props.counts && Object.values(props.counts).reduce((sum, count) => sum + count, 0))
const options = computed(() => props.showInProgress
  ? [generationStatusOptions[0], { value: 'in_progress', label: '进行中' }, ...generationStatusOptions.slice(1)]
  : generationStatusOptions)

function statusCount(status: string) {
  const { counts } = props
  if (counts === null) return null
  if (!status) return total.value
  return status === 'in_progress' ? inProgressCount(counts) : counts[status] ?? 0
}
</script>

<template>
  <div class="status-cards" role="group" aria-label="按任务状态筛选" :aria-busy="busy">
    <button v-for="option in options" :key="option.value" type="button"
      class="status-card" :aria-pressed="status === option.value" :disabled="busy" @click="emit('select', option.value)">
      <span>{{ option.label }}</span>
      <strong>{{ formatBusinessNumber(statusCount(option.value)) }}</strong>
    </button>
  </div>
</template>

<style scoped>
.status-cards { display: grid; grid-template-columns: repeat(auto-fit, minmax(105px, 1fr)); gap: 10px; margin-bottom: var(--pro-section-gap, 20px); }
.status-card { display: flex; flex-direction: column; align-items: flex-start; gap: 4px; min-height: 68px; padding: 10px 12px; border: 1px solid var(--pro-line); border-radius: 10px; background: var(--pro-surface); color: var(--pro-muted); text-align: left; font: inherit; cursor: pointer; }
.status-card strong { font-size: 21px; line-height: 1.2; font-variant-numeric: tabular-nums; color: var(--pro-text); }
.status-card:hover:not(:disabled), .status-card[aria-pressed='true'] { border-color: var(--pro-primary); background: var(--pro-tint); color: var(--pro-primary); }
.status-card[aria-pressed='true'] strong { color: var(--pro-primary); }
.status-card:focus-visible { outline: 2px solid var(--pro-primary); outline-offset: 2px; }
.status-card:disabled { cursor: wait; }
</style>
