<script setup lang="ts">
import type { WorkspaceState } from '../../workspace/use-workspace'
import SkillCatalogView from './SkillCatalogView.vue'
import SkillRunsView from './SkillRunsView.vue'

defineProps<{ state: WorkspaceState }>()
</script>

<template>
  <a-card class="skill-workbench-card" data-workspace-collection :data-workspace-collection-settled="state.skillCatalog || state.skillCatalogError ? '' : undefined">
    <a-tabs :active-key="state.skillTab" aria-label="Skill 工作台视图" @change="state.chooseSkillTab">
      <a-tab-pane key="runs" tab="调用记录" :disabled="state.busy && state.skillTab !== 'runs'">
        <SkillRunsView v-if="state.skillTab === 'runs'" :state="state" />
      </a-tab-pane>
      <a-tab-pane key="catalog" tab="配置与预览" :disabled="state.busy && state.skillTab !== 'catalog'">
        <SkillCatalogView v-if="state.skillTab === 'catalog'" :state="state" />
      </a-tab-pane>
    </a-tabs>
  </a-card>
</template>
