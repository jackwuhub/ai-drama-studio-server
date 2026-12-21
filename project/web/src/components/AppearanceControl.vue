<script setup lang="ts">
import { BulbOutlined, DownOutlined } from '@ant-design/icons-vue'
import { computed, ref } from 'vue'
import { themeOptions, type ThemePreference } from '../shared/theme'
const props = defineProps<{ value: ThemePreference }>()
const emit = defineEmits<{ change: [value: ThemePreference] }>()
const description = computed(() => themeOptions.find(option => option.value === props.value)!.label)
const open = ref(false)
</script>

<template>
  <a-dropdown v-model:open="open" :trigger="['click']" placement="bottomRight" overlay-class-name="appearance-glass-popup">
    <a-button type="text" class="appearance-control" :aria-label="`外观：${description}`" aria-haspopup="menu" :aria-expanded="open" :title="`外观：${description}`">
      <BulbOutlined /><span class="appearance-label">{{ description }}</span><DownOutlined class="appearance-arrow" />
    </a-button>
    <template #overlay>
      <a-menu :selected-keys="[value]" selectable @click="({ key }: { key: string | number }) => emit('change', key as ThemePreference)">
        <a-menu-item v-for="option in themeOptions" :key="option.value">{{ option.label }}</a-menu-item>
      </a-menu>
    </template>
  </a-dropdown>
</template>

<style scoped>
.appearance-control { display: inline-flex; align-items: center; gap: 5px; }
.appearance-arrow { font-size: 10px; }
@media (max-width: 560px) {
  .appearance-label, .appearance-arrow { display: none; }
  .appearance-control { padding-inline: 8px; }
}
</style>
