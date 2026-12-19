<script setup lang="ts">
import type { Model } from '../../api/types'
import ModelIcon from '../../components/ModelIcon.vue'
import { modeSummary } from '../../shared/model-catalog'
import { keyModelCategory, keyModelFallback, keyModelName, keyModelPublicId } from './model-picker'

defineProps<{ model: Model }>()
const colors = { text: 'blue', image: 'purple', video: 'cyan', other: undefined }
</script>

<template>
  <div class="model-info">
    <strong class="model-label"><ModelIcon :model-id="keyModelPublicId(model) || keyModelName(model)" :upstream="model.icon" />{{ keyModelName(model) }}</strong>
    <span v-if="keyModelPublicId(model) && keyModelPublicId(model) !== keyModelName(model)" class="public-id">{{ keyModelPublicId(model) }}</span>
    <a-tag :color="colors[keyModelCategory(model)]">{{ modeSummary(model.modes, keyModelFallback(model)) }}</a-tag>
  </div>
</template>

<style scoped>
.model-info { display: grid; justify-items: start; min-width: 0; gap: 4px; overflow-wrap: anywhere; }
.model-label { display: flex; align-items: center; gap: 6px; min-width: 0; }
.public-id { font-size: 12px; color: var(--pro-muted); }
.model-info :deep(.ant-tag) { margin: 0; white-space: normal; }
</style>
