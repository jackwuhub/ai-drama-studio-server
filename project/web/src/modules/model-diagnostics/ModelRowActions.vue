<script setup lang="ts">
defineProps<{ published: boolean; disabled?: boolean; publicationBlocker?: string; removable?: boolean; modelName: string }>()
const emit = defineEmits<{ toggleListing: []; configure: []; remove: [] }>()
</script>

<template>
  <div class="model-row-actions" role="group" :aria-label="`${modelName} 操作`">
    <a-tooltip v-if="!published && publicationBlocker" :title="publicationBlocker">
      <span tabindex="0"><a-button size="small" type="primary" disabled>上架</a-button></span>
    </a-tooltip>
    <a-popconfirm v-else :title="published ? '确认下架该模型？' : '确认按当前售价上架？模板和测试结果不影响上架。'"
      :disabled="disabled" @confirm="emit('toggleListing')">
      <a-button size="small" :type="published ? 'default' : 'primary'" :disabled="disabled">{{ published ? '下架' : '上架' }}</a-button>
    </a-popconfirm>
    <a-button size="small" :disabled="disabled" @click="emit('configure')">配置 / 测试</a-button>
    <a-button v-if="removable" size="small" danger :disabled="disabled" @click="emit('remove')">移除</a-button>
  </div>
</template>

<style scoped>
.model-row-actions { display: flex; flex-wrap: wrap; align-items: center; gap: 4px; white-space: nowrap; }
.model-row-actions > * { flex: none; }
.model-row-actions :deep(.ant-btn) { padding-inline: 6px; }
</style>
