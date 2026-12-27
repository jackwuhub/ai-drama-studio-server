<script setup lang="ts">
import TableAction from '../../components/TableAction.vue'
defineProps<{ published: boolean; disabled?: boolean; publicationBlocker?: string; removable?: boolean; modelName: string; configurationOnly?: boolean }>()
const emit = defineEmits<{ toggleListing: []; configure: []; remove: [] }>()
</script>

<template>
  <div class="model-row-actions" role="group" :aria-label="`${modelName} 操作`">
    <TableAction :label="configurationOnly ? '配置' : '配置 / 测试'" text="配置" tone="primary" :disabled="disabled" @click="emit('configure')" />
    <TableAction v-if="!published && publicationBlocker" label="上架" tone="primary" :hint="publicationBlocker" disabled />
    <a-popconfirm v-else :title="published ? '确认下架该模型？' : configurationOnly ? '确认按当前配置和售价上架？上架不会启用 AICost 生成。' : '确认按当前售价上架？模板和测试结果不影响上架。'"
      :disabled="disabled" :ok-button-props="{ danger: published }" @confirm="emit('toggleListing')">
      <TableAction :label="published ? '下架' : '上架'" :tone="published ? 'danger' : 'primary'" :disabled="disabled" />
    </a-popconfirm>
    <TableAction v-if="removable" label="移除模型" text="移除" tone="danger" :disabled="disabled" @click="emit('remove')" />
  </div>
</template>

<style scoped>
.model-row-actions { display: flex; flex-wrap: wrap; align-items: center; gap: 4px; white-space: nowrap; }
.model-row-actions > * { flex: none; }
</style>
