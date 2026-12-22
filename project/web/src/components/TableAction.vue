<script setup lang="ts">
defineOptions({ inheritAttrs: false })
defineProps<{ label: string; text?: string; tone?: 'primary' | 'danger' | 'view'; disabled?: boolean; hint?: string }>()
</script>

<template>
  <a-tooltip v-if="hint" :title="hint" :trigger="['hover', 'focus']">
    <span class="table-action" :tabindex="disabled ? 0 : undefined">
      <a-button v-bind="$attrs" html-type="button" size="small" :type="tone === 'view' ? 'default' : 'primary'"
        :danger="tone === 'danger'" :disabled="disabled" :aria-label="label">{{ text ?? label }}</a-button>
    </span>
  </a-tooltip>
  <a-button v-else v-bind="$attrs" class="table-action" html-type="button" size="small" :type="tone === 'view' ? 'default' : 'primary'"
    :danger="tone === 'danger'" :disabled="disabled" :aria-label="label">{{ text ?? label }}</a-button>
</template>

<style scoped>
.table-action { display: inline-flex; align-items: center; vertical-align: middle; white-space: nowrap; }
</style>
