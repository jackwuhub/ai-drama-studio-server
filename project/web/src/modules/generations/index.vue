<script setup lang="ts">
import { defineAsyncComponent } from 'vue'
import type { WorkspaceState } from '../../workspace/use-workspace'
const props = defineProps<{ state: WorkspaceState }>()
const View = defineAsyncComponent(() => import(props.state.admin ? '../admin-generations/index.vue' : '../user-generations/index.vue'))
</script>
<template><View :state="state" /></template>
